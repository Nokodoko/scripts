package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	icarusBin         = "/usr/local/bin/icarus"
	templateName      = "icarus-serve@.service"
	dropInName        = "override.conf"
	legacyDropIn      = "overide.conf"
	systemUnit        = "icarus-serve.service"
	httpProbeWait     = 5 * time.Second
	defaultBind       = "127.0.0.1"
	templateDropInDir = "icarus-serve@.service.d"
	bindDropInName    = "wg-bind.conf"
)

// renderTemplateUnit deviates from the spec deliberately: Restart=always
// (the Ctrl-K Shift-R restart tail relies on restart after a clean exit),
// RestartSec=3, and an optional user-readable EnvironmentFile because the
// user manager cannot read root-only /etc/icarus/serve.env.
//
// bind is the literal address icarus serve binds to; callers must validate
// it (validateBindAddr) before rendering. The default, "127.0.0.1", renders
// byte-identical to icky's original hardcoded template.
func renderTemplateUnit(bind string) string {
	return fmt.Sprintf(`[Unit]
Description=icarus serve on port %%i
After=graphical-session.target

[Service]
ExecStart=/usr/local/bin/icarus serve --addr %s:%%i
EnvironmentFile=-%%h/.config/icarus/serve.env
Restart=always
RestartSec=3

[Install]
WantedBy=default.target
`, bind)
}

// validateBindAddr reports an error unless addr is an IP literal.
func validateBindAddr(addr string) error {
	if net.ParseIP(addr) == nil {
		return fmt.Errorf("%q is not an IP literal", addr)
	}
	return nil
}

// templateAddrRE extracts the --addr HOST from a rendered
// icarus-serve@.service template's ExecStart= line.
var templateAddrRE = regexp.MustCompile(`--addr\s+(\S+):%i`)

// templateBind reads the bind host the on-disk template currently renders.
// It returns "" when the template is absent, unreadable, or not in the
// shape icky renders — a hand-edited template is left alone, including for
// this read: icky never infers a bind address that is not spelled out as
// "--addr HOST:%i".
func templateBind(unitDir string) string {
	data, err := os.ReadFile(filepath.Join(unitDir, templateName))
	if err != nil {
		return ""
	}
	m := templateAddrRE.FindSubmatch(data)
	if m == nil {
		return ""
	}
	return string(m[1])
}

// effectiveBind is the address live instances are actually reachable on
// right now: the existing template's --addr host, or defaultBind when no
// template exists yet (so a fresh install still renders byte-identical to
// icky's original hardcoded template). Every probe (listening, httpProbe,
// --list) and the no-flag --bind default share this one source of truth
// instead of each hardcoding loopback or a per-host table.
func effectiveBind(unitDir string) string {
	if b := templateBind(unitDir); b != "" {
		return b
	}
	return defaultBind
}

// bindDropInContent renders the [Service] fragment that resets ExecStart=
// and re-issues it with the given bind address, for the TEMPLATE-level drop-in
// (icarus-serve@.service.d/, applies to every %i instance).
func bindDropInContent(bind string) string {
	return fmt.Sprintf("[Service]\nExecStart=\nExecStart=%s serve --addr %s:%%i\n", icarusBin, bind)
}

var dropInDirRE = regexp.MustCompile(`^icarus-serve@(\d+)\.service\.d$`)

// dropIn is one icarus-serve@<PORT>.service.d instance found on disk.
type dropIn struct {
	Port int
	Dir  string // WorkingDirectory value, normalized and symlink-resolved
	File string // the .conf that supplied it
}

// themeEnvPrefix is the per-instance theme override icarus reads at config
// resolution; it wins over [ui].theme for this one serve process
// (DECIDE-T5-PERINSTANCE).
const themeEnvPrefix = "Environment=ICARUS_UI_THEME="

// dropInContent renders the per-instance drop-in. An empty theme omits the
// Environment= line entirely, leaving the drop-in byte-identical to what icky
// wrote before themes existed.
func dropInContent(root, theme string) string {
	s := "[Service]\nWorkingDirectory=" + root + "\n"
	if theme != "" {
		s += themeEnvPrefix + theme + "\n"
	}
	return s
}

// ickyDropInShape reports whether data is a drop-in of exactly the shape icky
// writes — a [Service] section with one WorkingDirectory= and at most one
// ICARUS_UI_THEME — and returns those two values. A drop-in the user extended
// by hand returns ok=false, so icky leaves it alone instead of rewriting it.
func ickyDropInShape(data []byte, home string) (root, theme string, ok bool) {
	sc := bufio.NewScanner(bytes.NewReader(data))
	seenRoot := false
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		switch {
		case line == "" || line == "[Service]":
		case strings.HasPrefix(line, "WorkingDirectory="):
			if seenRoot {
				return "", "", false
			}
			root = normalizeWorkingDirectory(strings.TrimPrefix(line, "WorkingDirectory="), home)
			seenRoot = true
		case strings.HasPrefix(line, themeEnvPrefix):
			if theme != "" {
				return "", "", false
			}
			theme = strings.TrimSpace(strings.TrimPrefix(line, themeEnvPrefix))
		default:
			return "", "", false
		}
	}
	return root, theme, seenRoot
}

// dropInTheme extracts the last ICARUS_UI_THEME value from a unit fragment,
// whatever else the fragment contains. Unlike ickyDropInShape it makes no
// judgement about ownership: it answers "what theme is this instance
// actually set to", which stays true for a drop-in the user extended.
func dropInTheme(data []byte) string {
	theme := ""
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		if v, ok := strings.CutPrefix(strings.TrimSpace(sc.Text()), themeEnvPrefix); ok {
			theme = strings.TrimSpace(v)
		}
	}
	return theme
}

// currentDropInTheme returns the ICARUS_UI_THEME an instance's drop-in
// already carries, so --no-theme can leave an existing assignment untouched
// and report it truthfully.
func currentDropInTheme(unitDir string, port int) string {
	data, err := os.ReadFile(filepath.Join(unitDir, fmt.Sprintf("icarus-serve@%d.service.d", port), dropInName))
	if err != nil {
		return ""
	}
	return dropInTheme(data)
}

// fileOps performs (or, in dry-run mode, narrates) filesystem writes and
// command execution.
type fileOps struct {
	out    io.Writer
	dryRun bool
}

func (f *fileOps) write(path, content string) error {
	if f.dryRun {
		fmt.Fprintf(f.out, "[dry-run] would write %s:\n%s", path, indent(content))
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	fmt.Fprintf(f.out, "icky: wrote %s\n", path)
	return nil
}

// appendFile adds content to the end of an existing file without touching the
// bytes already in it — the write shape for append-only files such as a
// project's memory rules.md. It does not create the file. There is no partial
// write to clean up if the write fails, because the handle is an *os.File
// opened for append: the bytes either reach the file or the open/write itself
// failed.
func (f *fileOps) appendFile(path, content string) error {
	if f.dryRun {
		fmt.Fprintf(f.out, "[dry-run] would append to %s:\n%s", path, indent(content))
		return nil
	}
	h, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("append %s: %w", path, err)
	}
	if _, err := h.WriteString(content); err != nil {
		h.Close()
		return fmt.Errorf("append %s: %w", path, err)
	}
	if err := h.Close(); err != nil {
		return fmt.Errorf("append %s: %w", path, err)
	}
	fmt.Fprintf(f.out, "icky: appended to %s\n", path)
	return nil
}

// mkdirAll creates dir (and parents); in dry-run it narrates only when the
// directory is actually missing, so an existing tree stays silent.
func (f *fileOps) mkdirAll(dir string) error {
	if f.dryRun {
		if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
			fmt.Fprintf(f.out, "[dry-run] would run: mkdir -p %s\n", dir)
		}
		return nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	return nil
}

func (f *fileOps) symlink(target, link string) error {
	if f.dryRun {
		fmt.Fprintf(f.out, "[dry-run] would run: ln -s %s %s\n", target, link)
		return nil
	}
	if err := os.Symlink(target, link); err != nil {
		return fmt.Errorf("symlink %s -> %s: %w", link, target, err)
	}
	fmt.Fprintf(f.out, "icky: symlinked %s -> %s\n", link, target)
	return nil
}

func (f *fileOps) rename(from, to string) error {
	if f.dryRun {
		fmt.Fprintf(f.out, "[dry-run] would rename %s -> %s\n", from, to)
		return nil
	}
	if err := os.Rename(from, to); err != nil {
		return fmt.Errorf("rename %s: %w", from, err)
	}
	fmt.Fprintf(f.out, "icky: renamed %s -> %s\n", from, to)
	return nil
}

func (f *fileOps) remove(path string) error {
	if f.dryRun {
		fmt.Fprintf(f.out, "[dry-run] would remove %s\n", path)
		return nil
	}
	if err := os.Remove(path); err != nil {
		return fmt.Errorf("remove %s: %w", path, err)
	}
	fmt.Fprintf(f.out, "icky: removed %s\n", path)
	return nil
}

func (f *fileOps) run(name string, args ...string) error {
	line := name + " " + strings.Join(args, " ")
	if f.dryRun {
		fmt.Fprintf(f.out, "[dry-run] would run: %s\n", line)
		return nil
	}
	fmt.Fprintf(f.out, "+ %s\n", line)
	cmd := exec.Command(name, args...)
	cmd.Stdout = f.out
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w", line, err)
	}
	return nil
}

func (f *fileOps) saveLedger(path string, led *ledger) error {
	if f.dryRun {
		fmt.Fprintf(f.out, "[dry-run] would write ledger %s with %d project(s)\n", path, len(led.Projects))
		return nil
	}
	if err := led.save(path); err != nil {
		return err
	}
	fmt.Fprintf(f.out, "icky: wrote ledger %s\n", path)
	return nil
}

// orNone renders an empty theme as "(none)" in narration.
func orNone(s string) string {
	if s == "" {
		return "(none)"
	}
	return s
}

func indent(s string) string {
	var b strings.Builder
	for _, line := range strings.SplitAfter(s, "\n") {
		if line == "" {
			continue
		}
		b.WriteString("    ")
		b.WriteString(line)
	}
	return b.String()
}

// scanDropIns reads every icarus-serve@<PORT>.service.d/*.conf under
// unitDir. Later .conf files override earlier ones, as systemd does.
func scanDropIns(unitDir, home string) (map[int]dropIn, error) {
	entries, err := os.ReadDir(unitDir)
	if errors.Is(err, fs.ErrNotExist) {
		return map[int]dropIn{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", unitDir, err)
	}
	res := map[int]dropIn{}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		m := dropInDirRE.FindStringSubmatch(e.Name())
		if m == nil {
			continue
		}
		port, err := strconv.Atoi(m[1])
		if err != nil {
			continue
		}
		confs, err := filepath.Glob(filepath.Join(unitDir, e.Name(), "*.conf"))
		if err != nil {
			return nil, fmt.Errorf("glob %s: %w", e.Name(), err)
		}
		d := dropIn{Port: port}
		for _, c := range confs {
			if wd, ok := workingDirectory(c, home); ok {
				d.Dir, d.File = wd, c
			}
		}
		if d.File != "" {
			res[port] = d
		}
	}
	return res, nil
}

// workingDirectory extracts the normalized WorkingDirectory= value from a
// unit fragment on disk.
func workingDirectory(path, home string) (string, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	return workingDirectoryOf(data, home)
}

// workingDirectoryOf extracts the last WorkingDirectory= value from unit
// fragment bytes, normalized via normalizeWorkingDirectory.
func workingDirectoryOf(data []byte, home string) (string, bool) {
	var raw string
	found := false
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if v, ok := strings.CutPrefix(line, "WorkingDirectory="); ok {
			raw, found = v, true
		}
	}
	if !found {
		return "", false
	}
	wd := normalizeWorkingDirectory(raw, home)
	if wd == "" {
		return "", false
	}
	return wd, true
}

// normalizeWorkingDirectory canonicalizes a raw WorkingDirectory= value the
// way systemd reads it: strip the "-" ignore-missing prefix and surrounding
// quotes, expand a leading "~", clean, and resolve symlinks when the
// directory exists. Hand-edited drop-ins thus import and match exactly.
func normalizeWorkingDirectory(raw, home string) string {
	v := strings.TrimSpace(raw)
	v = strings.TrimPrefix(v, "-")
	v = strings.TrimSpace(strings.Trim(v, "\"'"))
	switch {
	case v == "~":
		v = home
	default:
		if rest, ok := strings.CutPrefix(v, "~/"); ok {
			v = filepath.Join(home, rest)
		}
	}
	if v == "" {
		return ""
	}
	v = filepath.Clean(v)
	if real, err := filepath.EvalSymlinks(v); err == nil {
		v = real
	}
	return v
}

// writeTemplate creates the template unit rendered for bind; an existing,
// differing template is kept (with a warning) unless force is set.
func writeTemplate(ops *fileOps, unitDir, bind string, force bool) error {
	path := filepath.Join(unitDir, templateName)
	content := renderTemplateUnit(bind)
	existing, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return ops.write(path, content)
	case err != nil:
		return fmt.Errorf("read %s: %w", path, err)
	case strings.TrimSpace(string(existing)) == strings.TrimSpace(content):
		fmt.Fprintf(ops.out, "icky: template %s unchanged\n", path)
		return nil
	case force:
		fmt.Fprintf(ops.out, "icky: template %s differs; overwriting (--force)\n", path)
		return ops.write(path, content)
	default:
		fmt.Fprintf(os.Stderr, "icky: warning: template %s differs from icky's; keeping existing (use --force to overwrite)\n", path)
		return nil
	}
}

// writeBindDropIn writes the TEMPLATE-level drop-in
// icarus-serve@.service.d/wg-bind.conf, which applies to every %i instance
// (unlike an instance-level icarus-serve@<PORT>.service.d/, which takes
// precedence over it for that one instance). Identical content is a no-op;
// differing content is an error unless force is set.
func writeBindDropIn(ops *fileOps, unitDir, bind string, force bool) error {
	dir := filepath.Join(unitDir, templateDropInDir)
	target := filepath.Join(dir, bindDropInName)
	want := bindDropInContent(bind)
	existing, err := os.ReadFile(target)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return ops.write(target, want)
	case err != nil:
		return fmt.Errorf("read %s: %w", target, err)
	case strings.TrimSpace(string(existing)) == strings.TrimSpace(want):
		fmt.Fprintf(ops.out, "icky: template drop-in %s unchanged\n", target)
		return nil
	case force:
		fmt.Fprintf(ops.out, "icky: template drop-in %s differs; overwriting (--force)\n", target)
		return ops.write(target, want)
	default:
		return fmt.Errorf("%s already exists with different content; pass --force to overwrite", target)
	}
}

// instanceExecStartOverrides scans icarus-serve@<PORT>.service.d/*.conf
// (per-instance, NOT the template-level dir) for fragments that reset
// ExecStart=. Such a fragment takes precedence over the template-level bind
// drop-in for that one instance, which is confusing (if not fatal) once both
// exist; callers use this to warn, never to delete anything.
func instanceExecStartOverrides(unitDir string) (map[int][]string, error) {
	entries, err := os.ReadDir(unitDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", unitDir, err)
	}
	res := map[int][]string{}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		m := dropInDirRE.FindStringSubmatch(e.Name())
		if m == nil {
			continue
		}
		port, err := strconv.Atoi(m[1])
		if err != nil {
			continue
		}
		confs, err := filepath.Glob(filepath.Join(unitDir, e.Name(), "*.conf"))
		if err != nil {
			return nil, fmt.Errorf("glob %s: %w", e.Name(), err)
		}
		for _, c := range confs {
			data, err := os.ReadFile(c)
			if err != nil {
				continue
			}
			if hasExecStartLine(data) {
				res[port] = append(res[port], c)
			}
		}
	}
	return res, nil
}

// hasExecStartLine reports whether a unit fragment contains a line beginning
// with "ExecStart=" (a bare reset, or a reset followed by a new value).
func hasExecStartLine(data []byte) bool {
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		if strings.HasPrefix(strings.TrimSpace(sc.Text()), "ExecStart=") {
			return true
		}
	}
	return false
}

// writeDropIn writes icarus-serve@<PORT>.service.d/override.conf, renaming a
// legacy overide.conf first. Identical content is a no-op; a drop-in of
// icky's own shape that already selects root is refreshed so its
// ICARUS_UI_THEME tracks the ledger; a hand-extended drop-in selecting root is
// kept as-is; a different WorkingDirectory is an error unless force is set.
func writeDropIn(ops *fileOps, unitDir string, port int, root, home, theme string, force bool) error {
	dir := filepath.Join(unitDir, fmt.Sprintf("icarus-serve@%d.service.d", port))
	legacy := filepath.Join(dir, legacyDropIn)
	target := filepath.Join(dir, dropInName)

	legacyData, legacyErr := os.ReadFile(legacy)
	targetData, targetErr := os.ReadFile(target)
	hasLegacy := legacyErr == nil
	hasTarget := targetErr == nil
	if hasLegacy {
		legacyWD, _ := workingDirectoryOf(legacyData, home)
		targetWD, _ := workingDirectoryOf(targetData, home)
		switch {
		case !hasTarget:
			if err := ops.rename(legacy, target); err != nil {
				return err
			}
			targetData, hasTarget = legacyData, true
		case strings.TrimSpace(string(legacyData)) == strings.TrimSpace(string(targetData)) || legacyWD == targetWD || force:
			if err := ops.remove(legacy); err != nil {
				return err
			}
		default:
			return fmt.Errorf("%s and %s both exist with different content; resolve manually or pass --force", legacy, target)
		}
	}

	want := dropInContent(root, theme)
	cur, hasCur := workingDirectoryOf(targetData, home)
	switch {
	case !hasTarget:
		return ops.write(target, want)
	case strings.TrimSpace(string(targetData)) == strings.TrimSpace(want):
		fmt.Fprintf(ops.out, "icky: drop-in %s unchanged\n", target)
		return nil
	case hasCur && cur == root:
		// The file selects root but is not byte-equal to want. Rewrite it only
		// to change the theme, and only when it is icky's own shape: a drop-in
		// that merely SPELLS the root differently (a %h or quoted form) is left
		// alone, as it always was, rather than being silently normalized under
		// cover of a theme update.
		if _, was, own := ickyDropInShape(targetData, home); own && was != theme {
			fmt.Fprintf(ops.out, "icky: drop-in %s: ICARUS_UI_THEME %s -> %s\n", target, orNone(was), orNone(theme))
			return ops.write(target, want)
		}
		fmt.Fprintf(ops.out, "icky: drop-in %s already selects %s (different syntax); keeping as-is\n", target, root)
		return nil
	case force:
		fmt.Fprintf(ops.out, "icky: drop-in %s differs; overwriting (--force)\n", target)
		return ops.write(target, want)
	default:
		return fmt.Errorf("%s already exists with WorkingDirectory=%s (want %s); pass --force to overwrite", target, cur, root)
	}
}

// activate reloads the user manager, enables the instance, and verifies it.
// If the port is already held by something other than the user unit, it
// prints a notice and returns nil without touching systemd. bind is the
// address the unit actually listens on (effectiveBind) — never hardcoded
// loopback, so a WireGuard-bound instance is probed where it really answers.
func activate(ops *fileOps, port int, bind string) error {
	unit := fmt.Sprintf("icarus-serve@%d.service", port)
	me := currentUser()
	if l := lingerStatus(me); l != "" && l != "yes" {
		fmt.Fprintf(ops.out, "icky: notice: Linger=%s; user units stop at logout. Enable with: loginctl enable-linger %s\n", l, me)
	}
	if _, err := os.Stat(icarusBin); err != nil {
		fmt.Fprintf(os.Stderr, "icky: warning: %s not found; the unit's ExecStart will fail until icarus is installed\n", icarusBin)
	}

	lst, err := listening(bind, port)
	if err != nil {
		return err
	}
	if lst && unitState(true, unit) != "active" {
		fmt.Fprintf(ops.out, "icky: notice: %s is already listening but %s is not active.\n", net.JoinHostPort(bind, strconv.Itoa(port)), unit)
		if unitState(false, systemUnit) == "active" {
			fmt.Fprintf(ops.out, "icky: notice: the SYSTEM unit %s holds it. To hand the port to the user unit: sudo systemctl disable --now icarus-serve && icky\n", systemUnit)
		} else {
			fmt.Fprintf(ops.out, "icky: notice: another process holds it (ss -ltnp | rg %d). Free the port and re-run icky.\n", port)
		}
		fmt.Fprintln(ops.out, "icky: skipping activation.")
		return nil
	}

	if err := ops.run("systemctl", "--user", "daemon-reload"); err != nil {
		return err
	}
	if err := ops.run("systemctl", "--user", "enable", "--now", unit); err != nil {
		return err
	}
	if ops.dryRun {
		fmt.Fprintf(ops.out, "[dry-run] would check: systemctl --user is-active %s; GET http://%s/\n", unit, net.JoinHostPort(bind, strconv.Itoa(port)))
		return nil
	}
	state := unitState(true, unit)
	fmt.Fprintf(ops.out, "icky: %s is %s\n", unit, state)
	if state != "active" {
		return fmt.Errorf("%s is %s (see: journalctl --user -u %s -n 50)", unit, state, unit)
	}
	httpProbe(ops.out, bind, port)
	return nil
}

// unitState returns `systemctl [--user] is-active <unit>` output, trimmed.
func unitState(userScope bool, unit string) string {
	args := []string{"is-active", unit}
	if userScope {
		args = append([]string{"--user"}, args...)
	}
	out, _ := exec.Command("systemctl", args...).Output()
	state := strings.TrimSpace(string(out))
	if state == "" {
		return "unknown"
	}
	return state
}

func lingerStatus(username string) string {
	out, err := exec.Command("loginctl", "show-user", username, "-p", "Linger", "--value").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func currentUser() string {
	if u, err := user.Current(); err == nil && u.Username != "" {
		return u.Username
	}
	return os.Getenv("USER")
}

// httpProbe GETs the server root at bind with retries for up to
// httpProbeWait and reports the outcome; it never fails the run. bind is
// the address the unit actually listens on (effectiveBind).
func httpProbe(out io.Writer, bind string, port int) {
	url := fmt.Sprintf("http://%s/", net.JoinHostPort(bind, strconv.Itoa(port)))
	client := &http.Client{Timeout: 1500 * time.Millisecond}
	deadline := time.Now().Add(httpProbeWait)
	for {
		resp, err := client.Get(url)
		if err == nil {
			_ = resp.Body.Close()
			fmt.Fprintf(out, "icky: GET %s -> %s\n", url, resp.Status)
			return
		}
		if time.Now().After(deadline) {
			fmt.Fprintf(out, "icky: warning: no HTTP response from %s within %s: %v\n", url, httpProbeWait, err)
			return
		}
		time.Sleep(500 * time.Millisecond)
	}
}
