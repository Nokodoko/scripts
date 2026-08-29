package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// resolveRoot finds the project root icarus-style: nearest ancestor with
// .icarus/, else nearest ancestor with AGENTS.md/agents.md, else the git
// toplevel, else start itself. The walk never reaches $HOME or "/", and a
// git toplevel at or above $HOME is ignored (a stray ~/.git is common).
func resolveRoot(start, home string) (root, how string, err error) {
	abs, err := filepath.Abs(start)
	if err != nil {
		return "", "", fmt.Errorf("resolve %s: %w", start, err)
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		abs = real
	}
	st, err := os.Stat(abs)
	if err != nil {
		return "", "", fmt.Errorf("resolve %s: %w", start, err)
	}
	if !st.IsDir() {
		return "", "", fmt.Errorf("resolve %s: not a directory", start)
	}

	if d := nearestWith(abs, home, hasDir(".icarus")); d != "" {
		return d, ".icarus/", nil
	}
	if d := nearestWith(abs, home, hasFile("AGENTS.md", "agents.md")); d != "" {
		return d, "AGENTS.md", nil
	}
	if top := gitTopLevel(abs); top != "" && !atOrAboveHome(top, home) {
		return top, "git toplevel", nil
	}
	return abs, "cwd", nil
}

// nearestWith walks from dir upward, stopping before $HOME and "/", and
// returns the first directory satisfying pred.
func nearestWith(dir, home string, pred func(string) bool) string {
	for d := dir; ; d = filepath.Dir(d) {
		if d == home || d == "/" || d == "." {
			return ""
		}
		if pred(d) {
			return d
		}
		if filepath.Dir(d) == d {
			return ""
		}
	}
}

func hasDir(name string) func(string) bool {
	return func(d string) bool {
		st, err := os.Stat(filepath.Join(d, name))
		return err == nil && st.IsDir()
	}
}

func hasFile(names ...string) func(string) bool {
	return func(d string) bool {
		for _, n := range names {
			if st, err := os.Stat(filepath.Join(d, n)); err == nil && !st.IsDir() {
				return true
			}
		}
		return false
	}
}

func gitTopLevel(dir string) string {
	out, err := exec.Command("git", "-C", dir, "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return ""
	}
	top := strings.TrimSpace(string(out))
	if top == "" {
		return ""
	}
	if real, err := filepath.EvalSymlinks(top); err == nil {
		top = real
	}
	return top
}

// atOrAboveHome reports whether dir is $HOME, an ancestor of $HOME, or "/".
func atOrAboveHome(dir, home string) bool {
	if dir == "/" || dir == home {
		return true
	}
	return strings.HasPrefix(home+"/", dir+"/")
}
