// Remote dispatch: cd into a project on one host and provision its
// icarus-serve instance on another (--remote-host). Local mode is
// untouched by this file — bootstrap only reaches runRemote when
// --remote-host is set, and returns before any local ledger, unit, or
// browser work would otherwise happen.
package main

import (
	"fmt"
	"io"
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
// of locally: it rsyncs root to <remoteDir>/<basename(root)>, then runs
// icky there over ssh with the equivalent flags. It never fails trying to
// guess the remote bind address: unless the caller passes --remote-bind
// explicitly, the remote icky derives its own default from whatever
// template already lives on that host (effectiveBind) — the same
// host-table-free rule --bind follows locally.
func runRemote(out io.Writer, ops *fileOps, o options, root string) error {
	remoteDir := o.remoteDir
	if remoteDir == "" {
		remoteDir = remoteDefaultDir
	}
	remoteRoot := path.Join(remoteDir, filepath.Base(root))
	fmt.Fprintf(out, "icky: remote %s: syncing %s -> %s:%s\n", o.remoteHost, root, o.remoteHost, remoteRoot)

	if err := ops.run("rsync", rsyncArgs(root, remoteDir, o.rsyncExclude)...); err != nil {
		return err
	}

	icky := o.remoteIcky
	if icky == "" {
		icky = "icky"
	}
	cmd := remoteShellCommand(o.remoteEnv, remoteIckyArgs(icky, remoteRoot, o))
	if err := ops.run("ssh", o.remoteHost, "--", "sh", "-c", cmd); err != nil {
		return err
	}

	fmt.Fprintf(out, "icky: remote: %s's own icky activates the instance under %s; "+
		"Vimium-C exclusion rules are not applied from here — add them by hand against that bind address if your browser needs them.\n",
		o.remoteHost, remoteRoot)
	return nil
}

// rsyncArgs builds the project-tree push, matching the cutover's own rsync
// shape: source without a trailing slash, so the directory itself (not
// just its contents) lands under dest.
func rsyncArgs(root, remoteDir string, extraExcludes []string) []string {
	args := []string{"-a", "--delete"}
	for _, e := range defaultRsyncExcludes {
		args = append(args, "--exclude", e)
	}
	for _, e := range extraExcludes {
		args = append(args, "--exclude", e)
	}
	args = append(args, root, remoteDir+"/")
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

// remoteShellCommand renders one POSIX sh -c command: KEY=VALUE env
// assignments followed by the icky invocation, each token shell-quoted, so
// a value containing a space or shell metacharacter survives the ssh round
// trip intact.
func remoteShellCommand(env []string, args []string) string {
	parts := make([]string, 0, len(env)+len(args))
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
