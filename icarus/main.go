// Command icky bootstraps a per-project `icarus serve` systemd user unit.
//
// It resolves the project root from the current directory, assigns the
// project a stable loopback port recorded in a persistent ledger, writes the
// icarus-serve@.service template plus a per-instance WorkingDirectory
// drop-in, and enables icarus-serve@<PORT>.service.
//
// Registration then runs three side-effects, each with an opt-out: the
// project is linked into the meta root's Projects/ view, Vimium-C gets
// exclusion rules for the new port, and the instance is assigned a UI theme
// no other instance is wearing. None of them can fail an init whose unit and
// ledger work already succeeded — an operational failure is narrated as a
// notice. Usage errors (an unusable --meta-root) are validated up front,
// before anything is written.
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
)

const basePort = 7654

type options struct {
	dir           string
	port          int
	bind          string
	metaRoot      string
	dryRun        bool
	force         bool
	noEnable      bool
	noSymlink     bool
	noVimium      bool
	noTheme       bool
	theme         string
	list          bool
	genBindDropIn bool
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
  icky --theme nord                    # pin this instance's UI theme
  icky --no-vimium --no-theme          # port + units + symlink only
  icky --meta-root ~/Programs/ai/icarus
                                        # pin the repo whose Projects/ receives the symlink
  icky --bind 0.0.0.0                  # render the template's --addr as 0.0.0.0:%i (new instances)
  icky --bind 10.0.0.4 --gen-bind-dropin
                                        # write a template-level drop-in binding EVERY existing
                                        # instance to 10.0.0.4; prints the restart commands to run

FILES
  ${XDG_STATE_HOME:-~/.local/state}/icky/ports.json                port ledger
  ${XDG_CONFIG_HOME:-~/.config}/systemd/user/icarus-serve@.service  template unit
  ${XDG_CONFIG_HOME:-~/.config}/systemd/user/icarus-serve@<PORT>.service.d/override.conf
  ${XDG_CONFIG_HOME:-~/.config}/systemd/user/icarus-serve@.service.d/wg-bind.conf
                                        # written only by --gen-bind-dropin; applies to every %i
  <meta-root>/Projects/<name>            # symlink to this project root (--no-symlink to skip)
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
	flags.StringVar(&o.bind, "bind", "", "bind address for the unit template's --addr (default: 127.0.0.1); must be an IP literal")
	flags.BoolVar(&o.genBindDropIn, "gen-bind-dropin", false, "write a TEMPLATE-level drop-in pinning --addr <bind>:%i for every existing instance, then print the restart commands; requires --bind")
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
	bind := defaultBind
	if o.bind != "" {
		if err := validateBindAddr(o.bind); err != nil {
			return fmt.Errorf("--bind %w", err)
		}
		bind = o.bind
	}

	p, err := resolvePaths()
	if err != nil {
		return err
	}
	if o.list {
		return listLedger(os.Stdout, p)
	}
	if o.genBindDropIn {
		return genBindDropIn(os.Stdout, p, bind, o)
	}
	return bootstrap(os.Stdout, p, o, bind)
}

func resolvePaths() (paths, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return paths{}, fmt.Errorf("home dir: %w", err)
	}
	if real, err := filepath.EvalSymlinks(home); err == nil {
		home = real
	}
	stateHome := os.Getenv("XDG_STATE_HOME")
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
	start := o.dir
	if start == "" {
		wd, err := os.Getwd()
		if err != nil {
			return fmt.Errorf("getwd: %w", err)
		}
		start = wd
	}
	root, how, err := resolveRoot(start, p.home)
	if err != nil {
		return err
	}
	if root == p.home && !o.force {
		return fmt.Errorf("refusing to use $HOME (%s) as project root; cd into a project or pass --force", root)
	}
	fmt.Fprintf(out, "icky: project root %s (via %s)\n", root, how)

	ops := &fileOps{out: out, dryRun: o.dryRun}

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

	alloc, err := allocate(led, dropins, root, o.port, o.force)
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
	if changed || !exists {
		if err := ops.saveLedger(p.ledger, led); err != nil {
			return err
		}
	}

	if o.noEnable {
		fmt.Fprintln(out, "icky: --no-enable: skipping daemon-reload, enable --now, and HTTP checks")
	} else if err := activate(ops, port); err != nil {
		return err
	}

	if o.noSymlink {
		fmt.Fprintln(out, "icky: --no-symlink: skipping the Projects/ symlink")
	} else {
		symlinkProject(ops, metaRoot, metaHow, root, port, o.force)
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

// listLedger prints the ledger as a table, falling back to an in-memory
// import of the systemd drop-ins when no ledger exists yet.
func listLedger(out io.Writer, p paths) error {
	dropins, err := scanDropIns(p.unitDir, p.home)
	if err != nil {
		return err
	}
	led, exists, err := loadLedger(p.ledger)
	if err != nil {
		return err
	}
	if !exists {
		led.importDropIns(dropins, os.Stderr)
		fmt.Fprintf(out, "icky: ledger %s missing; showing drop-in imports from %s (not persisted)\n", p.ledger, p.unitDir)
	}
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "PORT\tPROJECT\tASSIGNED_AT\tSOURCE\tLISTENING\tUNIT")
	for _, root := range sortedRoots(led) {
		e := led.Projects[root]
		unit := fmt.Sprintf("icarus-serve@%d.service", e.Port)
		fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\t%s\n",
			e.Port, root, e.AssignedAt.Format("2006-01-02T15:04:05Z"), e.Source,
			listeningCell(e.Port), unitState(true, unit))
	}
	return tw.Flush()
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
