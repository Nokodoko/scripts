// Command icky bootstraps a per-project `icarus serve` systemd user unit.
//
// It resolves the project root from the current directory, assigns the
// project a stable loopback port recorded in a persistent ledger, writes the
// icarus-serve@.service template plus a per-instance WorkingDirectory
// drop-in, and enables icarus-serve@<PORT>.service.
//
// Registration then runs four side-effects, each with an opt-out: the
// project is linked into the meta root's Projects/ view, Vimium-C gets
// exclusion rules for the new port, the instance is assigned a UI theme no
// other instance is wearing, and the icarus binary's builtin skills are
// seeded into the project's memory rules.md. None of them can fail an init
// whose unit and ledger work already succeeded — an operational failure is
// narrated as a notice. Usage errors (an unusable --meta-root) are validated
// up front, before anything is written.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"
	"time"
)

const basePort = 7654

type options struct {
	dir            string
	port           int
	bind           string
	metaRoot       string
	dryRun         bool
	force          bool
	noEnable       bool
	noSymlink      bool
	noVimium       bool
	noTheme        bool
	noSkillsNote   bool
	skillsNoteOnly bool
	theme          string
	list           bool
	genBindDropIn  bool

	// Remote-dispatch (--remote-host, or $ICKY_REMOTE_HOST): provision this
	// project's icarus-serve on another host instead of locally. See
	// remote.go. local forces local mode even when $ICKY_REMOTE_HOST is set.
	remoteHost     string
	remoteDir      string
	remoteIcky     string
	remoteMetaRoot string
	remoteBind     string
	rsyncExclude   stringList
	remoteEnv      stringList
	local          bool

	// sync and syncDelete gate re-syncing an ALREADY-provisioned remote
	// project tree (runRemote only ever does the initial copy on its own;
	// see remote.go). syncDelete requires sync.
	sync       bool
	syncDelete bool
}

// stringList is a flag.Value collecting repeated occurrences of one flag,
// in the order given, for --rsync-exclude and --remote-env.
type stringList []string

func (s *stringList) String() string { return strings.Join(*s, ",") }
func (s *stringList) Set(v string) error {
	*s = append(*s, v)
	return nil
}

// paths collects the XDG-derived locations icky reads and writes.
type paths struct {
	home     string
	stateDir string
	ledger   string
	lock     string
	unitDir  string
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "icky: %v\n", err)
		os.Exit(1)
	}
}

func usage(flags *flag.FlagSet) func() {
	return func() {
		w := flags.Output()
		fmt.Fprint(w, `icky - per-project icarus server bootstrapper

Resolves the project root from the current directory, assigns it a stable
loopback port, writes the icarus-serve@.service template plus a per-instance
WorkingDirectory drop-in, and enables icarus-serve@<PORT>.service. It then
links the project into the meta root's Projects/ view, adds Vimium-C exclusion
rules for the new port, and assigns the instance an unused UI theme.

USAGE
  icky [flags]

FLAGS
`)
		flags.PrintDefaults()
		fmt.Fprint(w, `
EXAMPLES
  cd ~/Programs/ai/myproj && icky      # allocate a port, write units, enable --now, verify
  icky --dry-run                       # show every file and command; change nothing
  icky --no-enable                     # write files + ledger only (no systemctl, no HTTP)
  icky --port 7700                     # pin an explicit port for this project
  icky --dir ~/Programs/ai/other       # act on another project without cd
  icky --list                          # print the port ledger
  icky --no-symlink                    # skip the <meta-root>/Projects/ symlink side-effect
  icky --skills-note --dir /data/icarus/projects/petra   # seed only the builtin-skills note
  icky --theme nord                    # pin this instance's UI theme
  icky --no-vimium --no-theme          # port + units + symlink only
  icky --meta-root ~/Programs/ai/icarus
                                        # pin the repo whose Projects/ receives the symlink
  icky --bind 0.0.0.0                  # render the template's --addr as 0.0.0.0:%i (new instances)
  icky --bind 10.0.0.4 --gen-bind-dropin
                                        # write a template-level drop-in binding EVERY existing
                                        # instance to 10.0.0.4; prints the restart commands to run
  icky                                 # with $ICKY_REMOTE_HOST=monty set: provisions on monty,
                                        # deriving its ledger state dir over ssh automatically
  icky --local                         # force local mode even if $ICKY_REMOTE_HOST is set
  icky --remote-host monty --remote-env XDG_STATE_HOME=/data/icarus/home/.local/state
                                        # rsync this project to monty:/data/icarus/projects/<name>
                                        # and run icky there over ssh instead of locally
  icky --remote-host monty             # (later run, project already synced) ensures the unit and
                                        # ledger row exist; does NOT rsync again
  icky --remote-host monty --sync      # push this project's files to monty again (rsync --update,
                                        # never deletes anything there)
  icky --remote-host monty --sync --delete
                                        # mirror this project onto monty exactly (rsync --delete)

ENVIRONMENT
  ICKY_REMOTE_HOST   default for --remote-host when it is not passed explicitly; --local ignores it

FILES
  ${XDG_STATE_HOME:-~/.local/state}/icky/ports.json                port ledger (XDG_STATE_HOME unset: derived
                                                                    from icarus-gateway.service when the host runs one)
  ${XDG_CONFIG_HOME:-~/.config}/systemd/user/icarus-serve@.service  template unit
  ${XDG_CONFIG_HOME:-~/.config}/systemd/user/icarus-serve@<PORT>.service.d/override.conf
  ${XDG_CONFIG_HOME:-~/.config}/systemd/user/icarus-serve@.service.d/wg-bind.conf
                                        # written only by --gen-bind-dropin; applies to every %i
  <meta-root>/Projects/<name>            # symlink to this project root (--no-symlink to skip)
  <project-root>/.icarus/memory/rules.md  # builtin-skills note seeded here (--no-skills-note to skip)
`)
	}
}

func run(args []string) error {
	flags := flag.NewFlagSet("icky", flag.ExitOnError)
	var o options
	flags.StringVar(&o.dir, "dir", "", "start directory for project-root resolution (default: cwd)")
	flags.IntVar(&o.port, "port", 0, "pin an explicit port for this project")
	flags.BoolVar(&o.dryRun, "dry-run", false, "print every file and command; write nothing, run nothing")
	flags.BoolVar(&o.force, "force", false, "overwrite differing unit files, allow remap, allow $HOME as root")
	flags.BoolVar(&o.noEnable, "no-enable", false, "write files and ledger only; skip systemctl and HTTP checks")
	flags.BoolVar(&o.list, "list", false, "print the port ledger and exit")
	flags.StringVar(&o.metaRoot, "meta-root", "", "icarus repo whose Projects/ receives the symlink (default: ledger row named \"icarus\", else the port-7654 row)")
	flags.BoolVar(&o.noSymlink, "no-symlink", false, "skip the <meta-root>/Projects/<name> symlink side-effect")
	flags.BoolVar(&o.noVimium, "no-vimium", false, "skip the Vimium-C exclusion rules for a newly allocated port")
	flags.StringVar(&o.theme, "theme", "", "pin this instance's UI theme instead of picking the first unused one")
	flags.BoolVar(&o.noTheme, "no-theme", false, "skip the theme assignment (keeps whatever the drop-in already sets)")
	flags.BoolVar(&o.noSkillsNote, "no-skills-note", false, "skip seeding the builtin-skills note into <root>/.icarus/memory/rules.md")
	flags.BoolVar(&o.skillsNoteOnly, "skills-note", false, "only seed the builtin-skills note into the resolved project root, then exit; no ledger, units or systemctl; cannot be combined with --remote-host or --no-skills-note")
	flags.StringVar(&o.bind, "bind", "", "bind address for the unit template's --addr (default: the existing template's own bind, else 127.0.0.1); must be an IP literal")
	flags.BoolVar(&o.genBindDropIn, "gen-bind-dropin", false, "write a TEMPLATE-level drop-in pinning --addr <bind>:%i for every existing instance, then print the restart commands; requires --bind")
	flags.StringVar(&o.remoteHost, "remote-host", "", "provision this project's icarus-serve on HOST instead of locally (rsyncs the project tree, then runs icky there over ssh)")
	flags.StringVar(&o.remoteDir, "remote-dir", "", "remote parent directory project trees sync under (default: /data/icarus/projects)")
	flags.StringVar(&o.remoteIcky, "remote-icky", "", "remote icky binary to invoke over ssh (default: \"icky\", resolved on the remote $PATH)")
	flags.StringVar(&o.remoteMetaRoot, "remote-meta-root", "", "--meta-root to pass the remote icky (a path on the REMOTE host; local --meta-root is never sent across)")
	flags.StringVar(&o.remoteBind, "remote-bind", "", "--bind to pass the remote icky; omitted by default so it derives its own default from its existing template")
	flags.Var(&o.rsyncExclude, "rsync-exclude", "additional rsync --exclude pattern for --remote-host (repeatable; node_modules, __pycache__, .venv are always excluded)")
	flags.Var(&o.remoteEnv, "remote-env", "KEY=VALUE exported before the remote icky runs, for --remote-host (repeatable), e.g. --remote-env XDG_STATE_HOME=/data/icarus/home/.local/state; XDG_STATE_HOME is derived automatically over ssh when not given")
	flags.BoolVar(&o.local, "local", false, "force local mode even if $ICKY_REMOTE_HOST is set")
	flags.BoolVar(&o.sync, "sync", false, "with --remote-host: push this project's files to the remote again (rsync --update, no --delete); without --sync, a remote project tree that already exists is never re-synced")
	flags.BoolVar(&o.syncDelete, "delete", false, "with --sync: mirror the remote project tree exactly (rsync --delete) instead of the default update-only push")
	flags.Usage = usage(flags)
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q (see --help)", flags.Arg(0))
	}
	if o.port < 0 || o.port > 65535 {
		return fmt.Errorf("--port %d out of range", o.port)
	}
	if o.genBindDropIn && o.bind == "" {
		return fmt.Errorf("--gen-bind-dropin requires --bind <addr>")
	}
	if o.bind != "" {
		if err := validateBindAddr(o.bind); err != nil {
			return fmt.Errorf("--bind %w", err)
		}
	}
	if err := applyRemoteDefaults(&o, os.Getenv); err != nil {
		return err
	}

	// --skills-note is a standalone mode: it resolves the project root, seeds
	// the note and stops, before resolvePaths (which may shell out to derive
	// XDG_STATE_HOME), before the ledger lock, the unit files and any
	// systemctl, so one project's memory can be refreshed with no effect on
	// port allocation.
	if o.skillsNoteOnly {
		root, err := projectRoot(os.Stdout, o, paths{})
		if err != nil {
			return err
		}
		seedSkillsNote(&fileOps{out: os.Stdout, dryRun: o.dryRun}, root)
		return nil
	}

	p, err := resolvePaths(os.Stdout)
	if err != nil {
		return err
	}
	if o.list {
		return listLedger(os.Stdout, p)
	}
	if o.genBindDropIn {
		return genBindDropIn(os.Stdout, p, o.bind, o)
	}

	// No --bind: match the address live instances already use (the
	// template on disk), not a hardcoded loopback default — a brand-new
	// host with no template yet still gets defaultBind, so a fresh
	// install's template stays byte-identical to icky's original one
	// (TestRenderTemplateUnit).
	bind := o.bind
	if bind == "" {
		bind = effectiveBind(p.unitDir)
	}
	return bootstrap(os.Stdout, p, o, bind)
}

// projectRoot resolves the project root icky acts on, honouring --dir (cwd
// when unset) and refusing $HOME as a root unless --force was passed, and
// narrates the result to out. It is shared by bootstrap and the --skills-note
// mode so both name the resolved root in the same words.
func projectRoot(out io.Writer, o options, p paths) (string, error) {
	start := o.dir
	if start == "" {
		wd, err := os.Getwd()
		if err != nil {
			return "", fmt.Errorf("getwd: %w", err)
		}
		start = wd
	}
	root, how, err := resolveRoot(start, p.home)
	if err != nil {
		return "", err
	}
	if root == p.home && !o.force {
		return "", fmt.Errorf("refusing to use $HOME (%s) as project root; cd into a project or pass --force", root)
	}
	fmt.Fprintf(out, "icky: project root %s (via %s)\n", root, how)
	return root, nil
}

// applyRemoteDefaults resolves --local / --remote-host / $ICKY_REMOTE_HOST
// into o.remoteHost, and validates --sync/--delete. getenv is injected
// (os.Getenv in production) so a test covers the $ICKY_REMOTE_HOST default
// without mutating the real process environment via t.Setenv racing other
// parallel tests, and without needing to capture run()'s stdout.
//
// An explicit --remote-host always wins. Otherwise, unless --local forces
// local mode, $ICKY_REMOTE_HOST supplies the default — this is what lets a
// plain `icky` on a host like lewis, with ICKY_REMOTE_HOST=monty exported
// in its shell init, provision on monty with no flags at all.
func applyRemoteDefaults(o *options, getenv func(string) string) error {
	if o.local && o.remoteHost != "" {
		return fmt.Errorf("--local and --remote-host are mutually exclusive")
	}
	if !o.local && o.remoteHost == "" {
		o.remoteHost = getenv("ICKY_REMOTE_HOST")
	}
	// Checked after the $ICKY_REMOTE_HOST default resolves: --skills-note is a
	// purely local memory edit with no remote counterpart, so a host that
	// exports ICKY_REMOTE_HOST in its shell init must not have it silently
	// preferred over the note the operator just asked for.
	if o.skillsNoteOnly && o.remoteHost != "" {
		return fmt.Errorf("--skills-note cannot be combined with --remote-host (or $ICKY_REMOTE_HOST)")
	}
	if o.skillsNoteOnly && o.noSkillsNote {
		return fmt.Errorf("--skills-note cannot be combined with --no-skills-note")
	}
	if o.syncDelete && !o.sync {
		return fmt.Errorf("--delete requires --sync")
	}
	if o.sync && o.remoteHost == "" {
		return fmt.Errorf("--sync requires --remote-host (or $ICKY_REMOTE_HOST)")
	}
	return nil
}

// resolvePaths fixes the ledger, lock and unit directories for this
// invocation. The unit directory always follows the login user's
// XDG_CONFIG_HOME, because that is where `systemctl --user` loads units
// from. The ledger does NOT follow the login environment blindly: with
// XDG_STATE_HOME unset it is derived from the host's own
// icarus-gateway.service (deriveLocalStateHome), the same rule remote
// dispatch applies over ssh (remoteEnvWithDerivedStateHome). On a host
// whose serves run under a different HOME than the operator's shell (the
// gateway cutover: units carry HOME=/data/icarus/home while the shell has
// /home/n0ko), the login default would write a ledger no serve ever reads,
// so a freshly registered project never appears in the instance picker.
// An explicit XDG_STATE_HOME still wins, and a host with no reachable
// icarus-gateway.service keeps the ordinary login default.
func resolvePaths(out io.Writer) (paths, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return paths{}, fmt.Errorf("home dir: %w", err)
	}
	if real, err := filepath.EvalSymlinks(home); err == nil {
		home = real
	}
	stateHome := os.Getenv("XDG_STATE_HOME")
	if stateHome == "" {
		if derived := deriveLocalStateHome(); derived != "" {
			fmt.Fprintf(out, "icky: derived XDG_STATE_HOME=%s from icarus-gateway.service's own environment\n", derived)
			stateHome = derived
		}
	}
	if stateHome == "" {
		stateHome = filepath.Join(home, ".local", "state")
	}
	cfgHome := os.Getenv("XDG_CONFIG_HOME")
	if cfgHome == "" {
		cfgHome = filepath.Join(home, ".config")
	}
	stateDir := filepath.Join(stateHome, "icky")
	return paths{
		home:     home,
		stateDir: stateDir,
		ledger:   filepath.Join(stateDir, "ports.json"),
		lock:     filepath.Join(stateDir, "ports.json.lock"),
		unitDir:  filepath.Join(cfgHome, "systemd", "user"),
	}, nil
}

// bootstrap is the default workflow: resolve root, allocate port, write
// unit files, persist the ledger, activate. bind is the --addr host the
// rendered template uses ("127.0.0.1" unless --bind was passed).
func bootstrap(out io.Writer, p paths, o options, bind string) error {
	root, err := projectRoot(out, o, p)
	if err != nil {
		return err
	}

	ops := &fileOps{out: out, dryRun: o.dryRun}

	if o.remoteHost != "" {
		// Everything below belongs to the LOCAL ledger, units, symlink, and
		// browser — none of which apply to a project being provisioned on
		// another host. runRemote rsyncs root across and hands the rest to
		// that host's own icky.
		return runRemote(out, ops, o, root)
	}

	if !o.dryRun {
		unlock, err := lockLedger(p)
		if err != nil {
			return err
		}
		defer unlock()
	}
	dropins, err := scanDropIns(p.unitDir, p.home)
	if err != nil {
		return err
	}
	led, exists, err := loadLedger(p.ledger)
	if err != nil {
		return err
	}
	if !exists {
		n := led.importDropIns(dropins, os.Stderr)
		fmt.Fprintf(out, "icky: ledger %s missing; imported %d assignment(s) from %s\n", p.ledger, n, p.unitDir)
	}

	// probeBind reflects what is ACTUALLY listening right now, before this
	// run writes anything: the template already on disk, or defaultBind if
	// none exists yet. allocate uses it so a port something else already
	// holds — at whatever address it really binds — is never handed out
	// again.
	probeBind := effectiveBind(p.unitDir)
	alloc, err := allocate(led, dropins, root, o.port, o.force, probeBind)
	if err != nil {
		return err
	}
	port := alloc.Port
	fmt.Fprintf(out, "icky: port %d (%s)\n", port, alloc.Reason)

	// Resolved before anything is written: an unusable --meta-root is a usage
	// error, and must not surface only after the unit and ledger are committed.
	metaRoot, metaHow := "", ""
	if !o.noSymlink {
		metaRoot, metaHow, err = resolveMetaRoot(led, o.metaRoot)
		if err != nil {
			return err
		}
	}

	theme := ""
	if o.noTheme {
		theme = currentDropInTheme(p.unitDir, port)
		fmt.Fprintf(out, "icky: --no-theme: leaving the theme as %s\n", orNone(theme))
	} else {
		var why string
		theme, why = pickTheme(led, root, o.theme)
		fmt.Fprintf(out, "icky: theme %s (%s)\n", theme, why)
		if canonicalTheme(theme) == "" {
			fmt.Fprintf(os.Stderr, "icky: warning: %q is not in icky's roster (%s); "+
				"icarus falls back to its default palette if it does not know it\n",
				theme, strings.Join(themeRoster, ", "))
		}
	}

	if err := writeTemplate(ops, p.unitDir, bind, o.force); err != nil {
		return err
	}
	if err := writeDropIn(ops, p.unitDir, port, root, p.home, theme, o.force); err != nil {
		return err
	}
	changed := led.assign(root, port)
	if led.setTheme(root, theme) {
		changed = true
	}
	if e, ok := led.Projects[root]; ok && e.ParkedAt != nil {
		fmt.Fprintf(out, "icky: un-parking %s (parked since %s)\n", root, e.ParkedAt.Format(time.RFC3339))
	}
	if led.clearParked(root) {
		changed = true
	}
	if changed || !exists {
		if err := ops.saveLedger(p.ledger, led); err != nil {
			return err
		}
	}

	if o.noEnable {
		fmt.Fprintln(out, "icky: --no-enable: skipping daemon-reload, enable --now, and HTTP checks")
	} else if err := activate(ops, port, effectiveBind(p.unitDir)); err != nil {
		// Re-read here rather than reusing probeBind: writeTemplate may have
		// just changed the on-disk template (a fresh install, or --force
		// over a different one), and the instance activate is about to
		// enable comes up on whatever the template says NOW.
		return err
	}

	if o.noSymlink {
		fmt.Fprintln(out, "icky: --no-symlink: skipping the Projects/ symlink")
	} else {
		symlinkProject(ops, metaRoot, metaHow, root, port, o.force)
	}

	if o.noSkillsNote {
		fmt.Fprintln(out, "icky: --no-skills-note: skipping the builtin-skills note")
	} else {
		seedSkillsNote(ops, root)
	}

	switch {
	case o.noVimium:
		fmt.Fprintln(out, "icky: --no-vimium: skipping the Vimium-C exclusion rules")
	case !alloc.New:
		// The rules went in when this project was first registered. Say so
		// rather than staying silent: a run that mentions Vimium-C nowhere is
		// indistinguishable from one where the feature does not exist.
		fmt.Fprintf(out, "icky: Vimium-C: port %d is already registered; its exclusion rules were installed at first registration\n", port)
	default:
		applyVimium(ops, port, newVimiumCDP(ops), &vimiumPrinter{ops: ops})
	}

	fmt.Fprintf(out, "icky: %s → http://localhost:%d/ (icarus-serve@%d.service)\n", root, port, port)
	return nil
}

// listLedger prints the ledger as a table. A live systemd drop-in whose
// project is missing from the ledger is always folded in — not only when
// the ledger file is absent — so a ledger written under a different
// XDG_STATE_HOME than the one live instances actually use (the two-ledger
// trap: a project's own HOME sees one file, the serve's HOME sees another)
// never silently hides those rows from --list or leaves their ports to
// collide with a fresh allocation.
func listLedger(out io.Writer, p paths) error {
	dropins, err := scanDropIns(p.unitDir, p.home)
	if err != nil {
		return err
	}
	led, exists, err := loadLedger(p.ledger)
	if err != nil {
		return err
	}
	n := led.importDropIns(dropins, os.Stderr)
	switch {
	case !exists:
		fmt.Fprintf(out, "icky: ledger %s missing; showing drop-in imports from %s (not persisted)\n", p.ledger, p.unitDir)
	case n > 0:
		fmt.Fprintf(out, "icky: ledger %s is missing %d instance(s) found in %s; showing them here (not persisted — run icky in each project to add it)\n", p.ledger, n, p.unitDir)
	}
	bind := effectiveBind(p.unitDir)
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "PORT\tPROJECT\tASSIGNED_AT\tSOURCE\tSTATE\tLISTENING\tUNIT")
	for _, root := range sortedRoots(led) {
		e := led.Projects[root]
		unit := fmt.Sprintf("icarus-serve@%d.service", e.Port)
		fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\t%s\t%s\n",
			e.Port, root, e.AssignedAt.Format("2006-01-02T15:04:05Z"), e.Source,
			stateCell(e, bind), listeningCell(bind, e.Port), unitState(true, unit))
	}
	return tw.Flush()
}

// stateCell renders a row's state: parked when parked_at is set, else
// serving when bind:port is listening, else down.
func stateCell(e entry, bind string) string {
	if e.ParkedAt != nil {
		return "parked"
	}
	lst, err := listening(bind, e.Port)
	if err != nil {
		return "error"
	}
	if lst {
		return "serving"
	}
	return "down"
}

// genBindDropIn writes the TEMPLATE-level icarus-serve@.service.d/wg-bind.conf
// drop-in so every EXISTING instance picks up bind on its next restart. It
// warns (never deletes) about any instance-level drop-in that already resets
// ExecStart=, since that takes precedence over the template-level one for
// that single instance. It may run `systemctl --user daemon-reload` (that
// only refreshes systemd's view of unit files; it does not touch running
// units) but never starts, stops, restarts, or reloads icarus-serve itself
// — the restart commands are printed for the user to run.
func genBindDropIn(out io.Writer, p paths, bind string, o options) error {
	ops := &fileOps{out: out, dryRun: o.dryRun}

	overrides, err := instanceExecStartOverrides(p.unitDir)
	if err != nil {
		return err
	}
	overridePorts := make([]int, 0, len(overrides))
	for port := range overrides {
		overridePorts = append(overridePorts, port)
	}
	sort.Ints(overridePorts)
	for _, port := range overridePorts {
		for _, f := range overrides[port] {
			fmt.Fprintf(out, "icky: warning: %s already resets ExecStart= for icarus-serve@%d.service; "+
				"the instance-level drop-in takes precedence over the template-level one for that instance. "+
				"Once the template-level drop-in covers your intent, remove it yourself: rm %s\n", f, port, f)
		}
	}

	if err := writeBindDropIn(ops, p.unitDir, bind, o.force); err != nil {
		return err
	}

	if err := ops.run("systemctl", "--user", "daemon-reload"); err != nil {
		return err
	}

	led, _, err := loadLedger(p.ledger)
	if err != nil {
		return err
	}
	ports := make([]int, 0, len(led.Projects))
	for _, e := range led.Projects {
		ports = append(ports, e.Port)
	}
	sort.Ints(ports)
	if len(ports) == 0 {
		fmt.Fprintln(out, "icky: no instances in the ledger; nothing to restart")
		return nil
	}
	fmt.Fprintf(out, "icky: bind %s written to the template-level drop-in; restart each instance yourself to pick it up:\n", bind)
	for _, port := range ports {
		fmt.Fprintf(out, "  systemctl --user restart icarus-serve@%d.service\n", port)
	}
	return nil
}
