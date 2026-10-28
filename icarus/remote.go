// Remote dispatch: cd into a project on one host and provision its
// icarus-serve instance on another (--remote-host). Local mode is
// untouched by this file — bootstrap only reaches runRemote when
// --remote-host is set, and returns before any local ledger, unit, or
// browser work would otherwise happen.
package main

import (
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

// remoteDefaultDir is the project tree's parent on the remote host — the
// same path the icarus_gateway cutover already rsyncs every project under
// (scripts/cutover/demote-lewis.sh, monty-icky-fleet.sh). It is a default,
// not a requirement: --remote-dir overrides it.
const remoteDefaultDir = "/data/icarus/projects"

// defaultRsyncExcludes mirrors demote-lewis.sh's project-tree sync: these
// are never worth shipping across hosts.
var defaultRsyncExcludes = []string{"node_modules", "__pycache__", ".venv"}

// runRemote provisions root's icarus-serve instance on o.remoteHost instead
// of locally: it rsyncs root to <remoteDir>/<basename(root)> ONLY the first
// time that project tree is seen there, then runs icky over ssh with the
// equivalent flags every time. It never fails trying to guess the remote
// bind address: unless the caller passes --remote-bind explicitly, the
// remote icky derives its own default from whatever template already lives
// on that host (effectiveBind) — the same host-table-free rule --bind
// follows locally.
func runRemote(out io.Writer, ops *fileOps, o options, root string) error {
	remoteDir := o.remoteDir
	if remoteDir == "" {
		remoteDir = remoteDefaultDir
	}
	remoteRoot := path.Join(remoteDir, filepath.Base(root))

	env := remoteEnvWithDerivedStateHome(out, o.remoteHost, o.remoteEnv)
	narrateRemoteBind(out, o.remoteHost, o.remoteBind)

	exists, err := remoteDirExists(o.remoteHost, remoteRoot)
	if err != nil {
		return fmt.Errorf("checking whether %s:%s already exists: %w", o.remoteHost, remoteRoot, err)
	}

	switch {
	case !exists:
		// First time this project is seen on the remote host: a full
		// initial copy. --delete is harmless here (there is nothing on
		// the other end yet to delete) and matches the cutover scripts'
		// own first-provision shape.
		fmt.Fprintf(out, "icky: remote %s: %s does not exist yet; initial sync %s -> %s:%s\n",
			o.remoteHost, remoteRoot, root, o.remoteHost, remoteRoot)
		if err := ops.run("rsync", rsyncArgs(root, o.remoteHost, remoteDir, o.rsyncExclude, false, true)...); err != nil {
			return err
		}
	case o.sync:
		fmt.Fprintf(out, "icky: remote %s: %s already exists; --sync pushing %s -> %s:%s (delete=%v)\n",
			o.remoteHost, remoteRoot, root, o.remoteHost, remoteRoot, o.syncDelete)
		if err := ops.run("rsync", rsyncArgs(root, o.remoteHost, remoteDir, o.rsyncExclude, !o.syncDelete, o.syncDelete)...); err != nil {
			return err
		}
	default:
		// The project tree is already there. Never touch it again on an
		// ordinary run — only --sync (or --sync --delete) pushes local
		// files a second time; a plain re-run only has to make sure the
		// unit is enabled and the ledger row exists, which the remote
		// icky invocation below does on its own.
		fmt.Fprintf(out, "icky: remote %s: %s already exists; skipping rsync (pass --sync to push again, --sync --delete to mirror exactly)\n",
			o.remoteHost, remoteRoot)
		if o.dryRun {
			warnRemoteDrift(out, o.remoteHost, root, remoteDir, o.rsyncExclude)
		}
	}

	icky := o.remoteIcky
	if icky == "" {
		icky = "icky"
	}
	cmd := remoteShellCommand(env, remoteIckyArgs(icky, remoteRoot, o))
	if err := ops.run("ssh", o.remoteHost, "--", "sh", "-c", cmd); err != nil {
		return err
	}

	fmt.Fprintf(out, "icky: remote: %s's own icky activates the instance under %s; "+
		"Vimium-C exclusion rules are not applied from here — add them by hand against that bind address if your browser needs them.\n",
		o.remoteHost, remoteRoot)
	return nil
}

// hasEnvKey reports whether env already carries a KEY=... entry for key, so
// an explicit --remote-env the caller passed is never overridden by a
// derived default.
func hasEnvKey(env []string, key string) bool {
	prefix := key + "="
	for _, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			return true
		}
	}
	return false
}

// remoteEnvWithDerivedStateHome resolves the env this invocation's remote
// icky should run under: the caller's --remote-env entries, plus an
// automatically-derived XDG_STATE_HOME when the caller did not already set
// one. Without this, remote icky's ledger write follows ITS OWN default
// ($HOME/.local/state under the ssh session's ordinary login env) while the
// icarus-gateway/icarus-serve units on that host read a DIFFERENT
// XDG_STATE_HOME (set only inside their systemd unit's [Service] section,
// e.g. /data/icarus/home/.local/state) — the two-ledger trap README.md
// documents. Deriving it from the host's own icarus-gateway.service over
// ssh means a project registered on any such host lands in the SAME ledger
// the gateway's `instance -> new project` picker reads, without hardcoding
// monty's path here. A host running no icarus-gateway.service (or one this
// invocation cannot reach) is not an error: it just means there is nothing
// to derive, and remote icky falls back to its own ordinary default, which
// is correct for a plain remote host outside the gateway cutover.
func remoteEnvWithDerivedStateHome(out io.Writer, host string, explicit stringList) []string {
	env := []string(explicit)
	if hasEnvKey(env, "XDG_STATE_HOME") {
		return env
	}
	derived, err := deriveRemoteStateHome(host)
	if err != nil {
		fmt.Fprintf(out, "icky: remote %s: notice: could not derive XDG_STATE_HOME from icarus-gateway.service (%v); "+
			"remote icky will use its own default ledger location\n", host, err)
		return env
	}
	if derived == "" {
		return env
	}
	fmt.Fprintf(out, "icky: remote %s: derived XDG_STATE_HOME=%s from icarus-gateway.service's own environment\n", host, derived)
	return append([]string{"XDG_STATE_HOME=" + derived}, env...)
}

// deriveRemoteStateHome asks host, over ssh, for the XDG_STATE_HOME its own
// icarus-gateway.service runs under. It always actually runs — even under
// --dry-run — because it is read-only and --dry-run's whole job is to
// narrate the truth, not a guess. ("", nil) means host has no reachable
// icarus-gateway.service; a non-nil error means ssh itself could not reach
// host at all.
//
// It is a package var, not a plain func: TestRunRemote* substitutes a fake
// here so the sync-decision and dry-run-narration tests exercise runRemote's
// actual logic without shelling out to a real ssh connection.
var deriveRemoteStateHome = func(host string) (string, error) {
	out, err := exec.Command("ssh", host, "--",
		"systemctl", "--user", "show", "icarus-gateway.service", "-p", "Environment", "--value").Output()
	if err != nil {
		if isSSHUnreachable(err) {
			return "", fmt.Errorf("ssh %s unreachable: %w", host, err)
		}
		return "", nil
	}
	return stateHomeFromEnvironment(string(out)), nil
}

// deriveLocalStateHome is deriveRemoteStateHome for THIS host: the
// XDG_STATE_HOME the local icarus-gateway.service runs under, or "" when the
// host runs no such unit (not-found, inactive, or systemctl itself failing —
// all mean "nothing to derive", never an error, so a plain host keeps the
// ordinary login default). resolvePaths calls it whenever the invocation's
// own environment carries no XDG_STATE_HOME. A package var for the same
// reason as deriveRemoteStateHome: tests substitute it.
var deriveLocalStateHome = func() string {
	out, err := exec.Command("systemctl", "--user", "show", "icarus-gateway.service",
		"-p", "Environment", "--value").Output()
	if err != nil {
		return ""
	}
	return stateHomeFromEnvironment(string(out))
}

// stateHomeFromEnvironment extracts XDG_STATE_HOME from the value of a
// systemd unit's Environment= property (`systemctl show -p Environment
// --value`: KEY=VALUE pairs separated by whitespace). "" when absent.
func stateHomeFromEnvironment(environment string) string {
	for _, field := range strings.Fields(environment) {
		if v, ok := strings.CutPrefix(field, "XDG_STATE_HOME="); ok {
			return v
		}
	}
	return ""
}

// narrateRemoteBind prints, for operator visibility only, the bind address
// the remote host's own icarus-gateway.service currently uses — it never
// feeds into remoteBind or any flag passed to the remote icky: that icky
// always derives its OWN bind authoritatively (effectiveBind), the same
// host-table-free rule --bind follows locally. This exists purely so
// --dry-run answers "what bind address will this land on" without anyone
// having to ssh over and check by hand. An explicit --remote-bind is
// printed as-is instead of probed, since that is what will actually be
// used. A host with no reachable icarus-gateway.service prints nothing.
func narrateRemoteBind(out io.Writer, host, explicitBind string) {
	if explicitBind != "" {
		fmt.Fprintf(out, "icky: remote %s: bind address %s (--remote-bind)\n", host, explicitBind)
		return
	}
	bind, err := deriveRemoteBind(host)
	if err != nil {
		fmt.Fprintf(out, "icky: remote %s: notice: could not derive the live bind address: %v\n", host, err)
		return
	}
	if bind == "" {
		return
	}
	fmt.Fprintf(out, "icky: remote %s: bind address %s (derived from icarus-gateway.service; the remote icky derives its own default the same way, never guessed from here)\n", host, bind)
}

// deriveRemoteBind asks host, over ssh, for the --addr HOST its own
// icarus-gateway.service currently binds to. Also a package var, for the
// same reason deriveRemoteStateHome and remoteDirExists are: tests fake it
// instead of shelling out to ssh.
var deriveRemoteBind = func(host string) (string, error) {
	out, err := exec.Command("ssh", host, "--",
		"systemctl", "--user", "show", "icarus-gateway.service", "-p", "ExecStart", "--value").Output()
	if err != nil {
		if isSSHUnreachable(err) {
			return "", fmt.Errorf("ssh %s unreachable: %w", host, err)
		}
		return "", nil
	}
	m := remoteBindRE.FindStringSubmatch(string(out))
	if m == nil {
		return "", nil
	}
	return m[1], nil
}

// remoteBindRE extracts the --addr HOST from an ExecStart= line that spells
// out a literal port (e.g. "/usr/local/bin/icarus serve --addr 10.0.0.1:7654"),
// as opposed to systemd.go's templateAddrRE, which matches the template
// unit's "%i" placeholder instead of a literal port.
var remoteBindRE = regexp.MustCompile(`--addr\s+([^:\s]+):\d+`)

// remoteDirExists probes, over ssh, whether remoteRoot already exists on
// host. Like deriveRemoteStateHome, it always actually runs (the rsync
// decision IS the thing --dry-run must narrate accurately) and is a package
// var for the same testing reason.
var remoteDirExists = func(host, dir string) (bool, error) {
	err := exec.Command("ssh", host, "--", "test", "-d", dir).Run()
	if err == nil {
		return true, nil
	}
	if isSSHUnreachable(err) {
		return false, fmt.Errorf("ssh %s unreachable: %w", host, err)
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return false, nil // test's own "no such directory" exit status
	}
	return false, fmt.Errorf("ssh %s: %w", host, err)
}

// remoteRsyncDiff runs a read-only `rsync --dry-run --itemize-changes`
// against the already-provisioned remote project. Also a package var for
// testing; the real implementation never mutates anything on either side.
var remoteRsyncDiff = func(host, root, remoteDir string, extraExcludes []string) (string, error) {
	args := append([]string{"-a", "--dry-run", "--itemize-changes"}, rsyncTail(root, host, remoteDir, extraExcludes)...)
	diff, err := exec.Command("rsync", args...).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%w: %s", err, diff)
	}
	return string(diff), nil
}

// isSSHUnreachable reports whether err is ssh's own exit status 255 — "could
// not connect/authenticate" — as opposed to the REMOTE command's exit
// status, which every caller here needs to tell apart from a real
// connectivity failure.
func isSSHUnreachable(err error) bool {
	var exitErr *exec.ExitError
	return errors.As(err, &exitErr) && exitErr.ExitCode() == 255
}

// warnRemoteDrift prints what remoteRsyncDiff finds, so a plain `icky
// --dry-run` on a project that already exists remotely still answers "what
// would --sync change" instead of saying nothing. A failed probe is a
// notice, not an error: the real run below does not depend on it.
func warnRemoteDrift(out io.Writer, host, root, remoteDir string, extraExcludes []string) {
	diff, err := remoteRsyncDiff(host, root, remoteDir, extraExcludes)
	if err != nil {
		fmt.Fprintf(out, "icky: remote %s: notice: rsync --dry-run diff probe failed: %v\n", host, err)
		return
	}
	if strings.TrimSpace(diff) == "" {
		fmt.Fprintf(out, "icky: remote %s: local and remote already match (rsync --dry-run)\n", host)
		return
	}
	fmt.Fprintf(out, "icky: remote %s: local differs from remote; --sync would change:\n%s", host, diff)
}

// rsyncArgs builds the project-tree push, matching the cutover's own rsync
// shape: source without a trailing slash, so the directory itself (not just
// its contents) lands under dest, and the destination addressed as
// host:remoteDir/ — never a bare local path, which would silently copy onto
// THIS host instead of reaching the remote one. update requests --update
// (never overwrite a newer file already on the remote side); del requests
// --delete (an exact mirror). The two are mutually exclusive in practice:
// the initial provisioning copy and --sync --delete want del, an ordinary
// --sync push wants update.
func rsyncArgs(root, host, remoteDir string, extraExcludes []string, update, del bool) []string {
	args := []string{"-a"}
	if update {
		args = append(args, "--update")
	}
	if del {
		args = append(args, "--delete")
	}
	args = append(args, rsyncTail(root, host, remoteDir, extraExcludes)...)
	return args
}

// rsyncTail is the part of the rsync invocation shared by every caller
// (the real sync and the read-only diff probe): the exclude list, the
// source, and the host-qualified destination.
func rsyncTail(root, host, remoteDir string, extraExcludes []string) []string {
	args := make([]string, 0, 2*(len(defaultRsyncExcludes)+len(extraExcludes))+2)
	for _, e := range defaultRsyncExcludes {
		args = append(args, "--exclude", e)
	}
	for _, e := range extraExcludes {
		args = append(args, "--exclude", e)
	}
	args = append(args, root, host+":"+remoteDir+"/")
	return args
}

// remoteIckyArgs translates this invocation's locally-meaningful flags into
// the ones the remote icky should receive. --dir is always the synced
// path. --bind is passed through only when the caller set --remote-bind
// explicitly — otherwise the remote icky resolves its own effectiveBind,
// so this host never has to know or guess another host's bind address.
// --no-vimium is always added: Vimium-C lives in a browser on THIS host,
// never the remote one, so the remote run has nothing to apply it to.
func remoteIckyArgs(icky, remoteRoot string, o options) []string {
	args := []string{icky, "--dir", remoteRoot, "--no-vimium"}
	if o.dryRun {
		args = append(args, "--dry-run")
	}
	if o.force {
		args = append(args, "--force")
	}
	if o.noEnable {
		args = append(args, "--no-enable")
	}
	if o.noSymlink {
		args = append(args, "--no-symlink")
	}
	if o.noTheme {
		args = append(args, "--no-theme")
	}
	if o.theme != "" {
		args = append(args, "--theme", o.theme)
	}
	if o.port != 0 {
		args = append(args, "--port", fmt.Sprintf("%d", o.port))
	}
	if o.remoteMetaRoot != "" {
		args = append(args, "--meta-root", o.remoteMetaRoot)
	}
	if o.remoteBind != "" {
		args = append(args, "--bind", o.remoteBind)
	}
	return args
}

// remotePathFallback is a RAW (never shellQuote'd) shell-prefix assignment,
// not a KEY=VALUE env entry: it must expand $HOME and $PATH on the REMOTE
// side, which shellQuote's single-quoting would prevent. `ssh host -- cmd`
// runs cmd through a non-interactive, non-login shell, which sources NO
// profile — not .bashrc, not .zshrc, not .profile — so a remote icky
// installed under the ordinary $HOME/.local/bin (where this project's own
// install step puts it, and where every other host in this fleet keeps its
// user-local binaries) is simply not on $PATH yet when ssh's `sh -c` looks
// it up, even though an interactive login to the same host finds it fine.
// Prepending it here, as a POSIX prefix assignment on the whole command, is
// scoped to this one invocation only — it is never exported more broadly,
// and an already-set $PATH entry for ~/.local/bin is harmlessly repeated.
const remotePathFallback = `PATH="$HOME/.local/bin:$PATH"`

// remoteShellCommand renders one POSIX sh -c command: the PATH fallback
// above, then KEY=VALUE env assignments, then the icky invocation — every
// token but the PATH fallback itself shell-quoted, so a value containing a
// space or shell metacharacter survives the ssh round trip intact.
func remoteShellCommand(env []string, args []string) string {
	parts := make([]string, 0, len(env)+len(args)+1)
	parts = append(parts, remotePathFallback)
	for _, kv := range env {
		parts = append(parts, shellQuote(kv))
	}
	for _, a := range args {
		parts = append(parts, shellQuote(a))
	}
	return strings.Join(parts, " ")
}

// shellSafeRE matches a token containing no character a POSIX shell treats
// specially, so shellQuote can leave it bare — keeping the dry-run
// narration and the real command both readable instead of quoting every
// plain flag and path.
var shellSafeRE = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./-]+$`)

// shellQuote renders s as one POSIX shell word: unquoted when every
// character is in the safe set, else single-quoted with every embedded
// single quote closed, escaped, and reopened — the standard minimal-safe
// algorithm. Stdlib has no shell-quoting helper.
func shellQuote(s string) string {
	if s != "" && shellSafeRE.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
