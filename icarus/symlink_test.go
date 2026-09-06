package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// newTestLedger builds a ledger from port -> root pairs, so meta-root and
// theme selection can be exercised without touching the real ports.json.
func newTestLedger(rows map[int]string) *ledger {
	l := newLedger()
	for port, root := range rows {
		l.Projects[root] = entry{Port: port, AssignedAt: time.Unix(0, 0).UTC(), Source: "icky"}
	}
	return l
}

// TestResolveMetaRoot covers the DECIDE-T3-METAROOT precedence: an explicit
// --meta-root, then the ledger row named "icarus", then the base-port row,
// then "no meta root" (a skip, never an error).
func TestResolveMetaRoot(t *testing.T) {
	dir := t.TempDir()
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	icarus := filepath.Join(dir, "icarus")
	other := filepath.Join(dir, "other")
	for _, d := range []string{icarus, other} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	tests := []struct {
		name     string
		rows     map[int]string
		override string
		want     string
		wantHow  string
		wantErr  bool
	}{
		{name: "override wins", rows: map[int]string{basePort: other}, override: icarus, want: icarus, wantHow: "--meta-root"},
		{name: "row named icarus", rows: map[int]string{7700: icarus, basePort: other}, want: icarus, wantHow: `ledger row named "icarus"`},
		{name: "base port fallback", rows: map[int]string{basePort: other}, want: other, wantHow: "ledger row on port 7654"},
		{name: "neither resolves", rows: map[int]string{7799: other}, want: ""},
		{name: "missing override errors", rows: nil, override: filepath.Join(dir, "gone"), wantErr: true},
		{name: "file override errors", rows: nil, override: writeFile(t, dir, "afile"), wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, how, err := resolveMetaRoot(newTestLedger(tc.rows), tc.override)
			if (err != nil) != tc.wantErr {
				t.Fatalf("resolveMetaRoot error = %v, wantErr %v", err, tc.wantErr)
			}
			if tc.wantErr {
				return
			}
			if got != tc.want {
				t.Fatalf("resolveMetaRoot root = %q, want %q", got, tc.want)
			}
			if tc.wantHow != "" && how != tc.wantHow {
				t.Fatalf("resolveMetaRoot how = %q, want %q", how, tc.wantHow)
			}
		})
	}
}

func writeFile(t *testing.T, dir, name string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestLinkProject walks every Projects/ entry state: created, idempotent,
// collision-suffixed, and the two paths icky must refuse to clobber.
func TestLinkProject(t *testing.T) {
	tests := []struct {
		name     string
		setup    func(t *testing.T, dir, root string) // dir is <meta>/Projects
		force    bool
		wantLink string // link basename expected to point at root ("" = none)
		wantOut  string
	}{
		{
			name:     "creates the link",
			wantLink: "proj",
			wantOut:  "symlinked",
		},
		{
			name: "idempotent when it already points here",
			setup: func(t *testing.T, dir, root string) {
				mustSymlink(t, root, filepath.Join(dir, "proj"))
			},
			wantLink: "proj",
			wantOut:  "unchanged",
		},
		{
			name: "collision with another project suffixes the port",
			setup: func(t *testing.T, dir, root string) {
				mustSymlink(t, filepath.Dir(root), filepath.Join(dir, "proj"))
			},
			wantLink: "proj-7699",
			wantOut:  "using proj-7699 instead",
		},
		{
			name: "refuses a real directory",
			setup: func(t *testing.T, dir, root string) {
				if err := os.Mkdir(filepath.Join(dir, "proj"), 0o755); err != nil {
					t.Fatal(err)
				}
			},
			wantOut: "not a symlink",
		},
		{
			name: "refuses a real file",
			setup: func(t *testing.T, dir, root string) {
				writeFile(t, dir, "proj")
			},
			wantOut: "not a symlink",
		},
		{
			name: "force rewrites a link that already points here",
			setup: func(t *testing.T, dir, root string) {
				mustSymlink(t, root, filepath.Join(dir, "proj"))
			},
			force:    true,
			wantLink: "proj",
			wantOut:  "symlinked",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			if real, err := filepath.EvalSymlinks(base); err == nil {
				base = real
			}
			meta := filepath.Join(base, "meta")
			projects := filepath.Join(meta, projectsDirName)
			root := filepath.Join(base, "work", "proj")
			if err := os.MkdirAll(projects, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(root, 0o755); err != nil {
				t.Fatal(err)
			}
			if tc.setup != nil {
				tc.setup(t, projects, root)
			}

			var buf bytes.Buffer
			ops := &fileOps{out: &buf}
			if err := linkProject(ops, meta, root, 7699, tc.force); err != nil {
				t.Fatalf("linkProject: %v", err)
			}
			if !strings.Contains(buf.String(), tc.wantOut) {
				t.Fatalf("output %q does not contain %q", buf.String(), tc.wantOut)
			}
			if tc.wantLink == "" {
				return
			}
			got, err := os.Readlink(filepath.Join(projects, tc.wantLink))
			if err != nil {
				t.Fatalf("readlink %s: %v", tc.wantLink, err)
			}
			if got != root {
				t.Fatalf("Projects/%s -> %q, want %q", tc.wantLink, got, root)
			}
		})
	}
}

// TestSymlinkProjectNeverFailsInit covers the contract the README states: by
// the time the symlink runs the unit and ledger are committed, so every
// operational failure is a notice. Here Projects/ is a regular file, so the
// Lstat below it fails with ENOTDIR rather than "not exist".
func TestSymlinkProjectNeverFailsInit(t *testing.T) {
	base := t.TempDir()
	meta := filepath.Join(base, "meta")
	root := filepath.Join(base, "proj")
	for _, d := range []string{meta, root} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(meta, projectsDirName), []byte("not a dir"), 0o644); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	symlinkProject(&fileOps{out: &buf}, meta, "test", root, 7700, false)
	if !strings.Contains(buf.String(), "notice: Projects/ symlink skipped") {
		t.Fatalf("output %q does not demote the failure to a notice", buf.String())
	}
}

// TestSymlinkProjectSkips covers the two non-failure skips: no meta root at
// all, and a meta root that IS this project.
func TestSymlinkProjectSkips(t *testing.T) {
	tests := []struct {
		name     string
		metaRoot string
		root     string
		want     string
	}{
		{"no meta root", "", "/p", "no meta root"},
		{"meta root is this project", "/p", "/p", "meta root is this project"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			symlinkProject(&fileOps{out: &buf}, tc.metaRoot, "test", tc.root, 7700, false)
			if !strings.Contains(buf.String(), tc.want) {
				t.Fatalf("output %q does not contain %q", buf.String(), tc.want)
			}
		})
	}
}

// TestLinkProjectDryRun proves --dry-run narrates the ln -s and writes
// nothing at all — not even the Projects/ directory.
func TestLinkProjectDryRun(t *testing.T) {
	base := t.TempDir()
	meta := filepath.Join(base, "meta")
	root := filepath.Join(base, "proj")
	for _, d := range []string{meta, root} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	var buf bytes.Buffer
	ops := &fileOps{out: &buf, dryRun: true}
	if err := linkProject(ops, meta, root, 7700, false); err != nil {
		t.Fatalf("linkProject: %v", err)
	}
	want := "[dry-run] would run: ln -s " + root + " " + filepath.Join(meta, projectsDirName, "proj")
	if !strings.Contains(buf.String(), want) {
		t.Fatalf("output %q does not contain %q", buf.String(), want)
	}
	if _, err := os.Lstat(filepath.Join(meta, projectsDirName)); err == nil {
		t.Fatalf("dry-run created %s", filepath.Join(meta, projectsDirName))
	}
}

// TestResolveLinkTarget covers the relative-target case: a link written as
// "../work/proj" must compare equal to the resolved project root.
func TestResolveLinkTarget(t *testing.T) {
	base := t.TempDir()
	if real, err := filepath.EvalSymlinks(base); err == nil {
		base = real
	}
	root := filepath.Join(base, "work", "proj")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	projects := filepath.Join(base, "meta", projectsDirName)
	if err := os.MkdirAll(projects, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(projects, "proj")
	mustSymlink(t, "../../work/proj", link)

	if got := resolveLinkTarget(link, "../../work/proj"); got != root {
		t.Fatalf("resolveLinkTarget = %q, want %q", got, root)
	}
	state, _, err := linkState(link, root)
	if err != nil {
		t.Fatal(err)
	}
	if state != pathLinkHere {
		t.Fatalf("linkState = %v, want pathLinkHere", state)
	}
}

func mustSymlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}
