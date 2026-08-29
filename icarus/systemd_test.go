package main

import (
	"os"
	"path/filepath"
	"testing"
)

// TestNormalizeWorkingDirectory covers every WorkingDirectory= spelling a
// hand-edited drop-in may use; each must normalise to the resolved project
// root so the allocator reuses the instance's port instead of minting a new
// one.
func TestNormalizeWorkingDirectory(t *testing.T) {
	home := t.TempDir()
	if real, err := filepath.EvalSymlinks(home); err == nil {
		home = real
	}
	proj := filepath.Join(home, "proj")
	if err := os.Mkdir(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, "link")
	if err := os.Symlink(proj, link); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(home, "gone")

	tests := []struct {
		name string
		raw  string
		want string
	}{
		{"bare path", proj, proj},
		{"leading dash", "-" + proj, proj},
		{"double quoted", `"` + proj + `"`, proj},
		{"single quoted", `'` + proj + `'`, proj},
		{"bare tilde", "~", home},
		{"tilde sub", "~/proj", proj},
		{"trailing slash", proj + "/", proj},
		{"symlinked root", link, proj},
		{"dash and quoted", `-"` + proj + `"`, proj},
		{"surrounding whitespace", "   " + proj + "   ", proj},
		{"dash quoted tilde trailing slash", `-'~/proj/'`, proj},
		{"missing dir keeps cleaned path", missing + "/", missing},
		{"empty", "", ""},
		{"only dash", "-", ""},
		{"empty quotes", `""`, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := normalizeWorkingDirectory(tc.raw, home); got != tc.want {
				t.Fatalf("normalizeWorkingDirectory(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}
