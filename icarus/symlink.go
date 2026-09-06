package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// projectsDirName is the human-facing symlink view inside the meta root:
// one link per registered project, named after the project's base name.
const projectsDirName = "Projects"

// pathState classifies what already occupies a Projects/ entry. It is
// derived from os.Lstat, so a symlink is never followed: icky may replace a
// link it owns, but must never touch a real file or directory.
type pathState int

const (
	pathAbsent        pathState = iota
	pathLinkHere                // a symlink already resolving to this project root
	pathLinkElsewhere           // a symlink owned by some other project
	pathReal                    // a real file or directory: off limits
)

// resolveMetaRoot picks the icarus repo whose Projects/ view receives the
// symlink: an explicit --meta-root wins, else the ledger row whose base name
// is "icarus", else the ledger row on the base port. An empty root (with a
// nil error) means none could be resolved; the caller prints a notice and
// skips the symlink rather than failing init (DECIDE-T3-METAROOT).
func resolveMetaRoot(led *ledger, override string) (root, how string, err error) {
	if override != "" {
		abs, err := filepath.Abs(override)
		if err != nil {
			return "", "", fmt.Errorf("--meta-root %s: %w", override, err)
		}
		if real, err := filepath.EvalSymlinks(abs); err == nil {
			abs = real
		}
		st, err := os.Stat(abs)
		if err != nil {
			return "", "", fmt.Errorf("--meta-root %s: %w", override, err)
		}
		if !st.IsDir() {
			return "", "", fmt.Errorf("--meta-root %s: not a directory", override)
		}
		return abs, "--meta-root", nil
	}
	roots := sortedRoots(led)
	for _, r := range roots {
		if filepath.Base(r) == "icarus" {
			return r, `ledger row named "icarus"`, nil
		}
	}
	for _, r := range roots {
		if led.Projects[r].Port == basePort {
			return r, fmt.Sprintf("ledger row on port %d", basePort), nil
		}
	}
	return "", "", nil
}

// symlinkProject maintains the meta root's Projects/ view for this project,
// taking the meta root resolveMetaRoot already validated (empty = none could
// be resolved).
//
// It returns nothing on purpose. By the time it runs, the unit files and the
// ledger are already committed and the instance is enabled, so every
// operational failure — an unreadable Projects/, an unwritable meta root, a
// link that vanished between Lstat and Readlink — is narrated as a notice
// instead of failing an init that otherwise succeeded. The one fatal case,
// an unusable --meta-root, is a usage error caught by resolveMetaRoot before
// anything is written.
func symlinkProject(ops *fileOps, metaRoot, how, root string, port int, force bool) {
	if metaRoot == "" {
		fmt.Fprintf(ops.out, "icky: notice: no meta root (no ledger row named %q and none on port %d); "+
			"skipping the Projects/ symlink (pass --meta-root DIR)\n", "icarus", basePort)
		return
	}
	if metaRoot == root {
		fmt.Fprintf(ops.out, "icky: meta root is this project; skipping the Projects/ symlink\n")
		return
	}
	fmt.Fprintf(ops.out, "icky: meta root %s (via %s)\n", metaRoot, how)
	if err := linkProject(ops, metaRoot, root, port, force); err != nil {
		fmt.Fprintf(ops.out, "icky: notice: Projects/ symlink skipped: %v\n", err)
	}
}

// linkProject creates <metaRoot>/Projects/<base(root)> -> root. A base-name
// collision with a link owned by another project falls back to the
// port-suffixed name; a real file or directory in the way is refused. The
// operation is idempotent: a link already pointing here is left alone unless
// force is set.
func linkProject(ops *fileOps, metaRoot, root string, port int, force bool) error {
	dir := filepath.Join(metaRoot, projectsDirName)
	base := filepath.Base(root)
	candidates := []string{base, fmt.Sprintf("%s-%d", base, port)}

	for i, name := range candidates {
		link := filepath.Join(dir, name)
		state, target, err := linkState(link, root)
		if err != nil {
			return err
		}
		switch state {
		case pathAbsent:
			if err := ops.mkdirAll(dir); err != nil {
				return err
			}
			return ops.symlink(root, link)
		case pathLinkHere:
			if !force {
				fmt.Fprintf(ops.out, "icky: symlink %s -> %s unchanged\n", link, root)
				return nil
			}
			if err := ops.remove(link); err != nil {
				return err
			}
			return ops.symlink(root, link)
		case pathLinkElsewhere:
			if i == len(candidates)-1 {
				fmt.Fprintf(ops.out, "icky: notice: %s links %s, not this project; skipping the Projects/ symlink\n", link, target)
				return nil
			}
			fmt.Fprintf(ops.out, "icky: notice: %s links %s; using %s-%d instead\n", link, target, base, port)
		case pathReal:
			fmt.Fprintf(ops.out, "icky: notice: %s exists and is not a symlink; refusing to replace it "+
				"(remove it yourself to get a Projects/ link)\n", link)
			return nil
		}
	}
	return nil
}

// linkState classifies link with Lstat (never following it) relative to the
// project root it should point at, returning the raw link target for
// narration.
func linkState(link, root string) (pathState, string, error) {
	fi, err := os.Lstat(link)
	if errors.Is(err, fs.ErrNotExist) {
		return pathAbsent, "", nil
	}
	if err != nil {
		return pathAbsent, "", fmt.Errorf("stat %s: %w", link, err)
	}
	if fi.Mode()&fs.ModeSymlink == 0 {
		return pathReal, "", nil
	}
	target, err := os.Readlink(link)
	if err != nil {
		return pathAbsent, "", fmt.Errorf("readlink %s: %w", link, err)
	}
	if resolveLinkTarget(link, target) == root {
		return pathLinkHere, target, nil
	}
	return pathLinkElsewhere, target, nil
}

// resolveLinkTarget makes a symlink's target absolute (a relative target is
// relative to the link's own directory), cleans it, and resolves it through
// any further symlinks, so it compares equal to an already-resolved root.
func resolveLinkTarget(link, target string) string {
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(link), target)
	}
	target = filepath.Clean(target)
	if real, err := filepath.EvalSymlinks(target); err == nil {
		target = real
	}
	return target
}
