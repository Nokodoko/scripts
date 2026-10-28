package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestSeedSkillsNote covers the states of the project memory file: absent
// (created with a header), present without the marker (appended to, original
// bytes preserved), present with the marker on its own line (left
// byte-identical), and present with the marker only quoted inside other text
// (still seeded).
func TestSeedSkillsNote(t *testing.T) {
	type step struct {
		existing *string // nil: no rules.md at all
		want     string  // expected file content afterwards
		wantOut  string  // substring expected in the narration
	}
	tt := []struct {
		name  string
		steps []step
	}{
		{
			name: "missing file is created with header and body",
			steps: []step{{
				existing: nil,
				want:     "## RULES\n\n" + skillsNoteBody,
				wantOut:  "icky: wrote ",
			}},
		},
		{
			name: "existing file without marker is appended to",
			steps: []step{{
				existing: sp("## RULES\n\n- host rule one\n"),
				want:     "## RULES\n\n- host rule one\n" + "\n" + skillsNoteBody,
				wantOut:  "icky: appended to ",
			}},
		},
		{
			name: "existing file with marker is untouched",
			steps: []step{{
				existing: sp("## RULES\n\n" + skillsNoteBody + "\n- something added later\n"),
				want:     "## RULES\n\n" + skillsNoteBody + "\n- something added later\n",
				wantOut:  "icky: skills note already in ",
			}},
		},
		{
			name: "marker only quoted inside other text still gets seeded",
			steps: []step{{
				existing: sp("## RULES\n\n- document the marker " + skillsNoteMarker + " in your rules\n"),
				want:     "## RULES\n\n- document the marker " + skillsNoteMarker + " in your rules\n" + "\n" + skillsNoteBody,
				wantOut:  "icky: appended to ",
			}},
		},
		{
			name: "indented marker line counts as seeded",
			steps: []step{{
				existing: sp("## RULES\n\n  " + skillsNoteMarker + "  \n"),
				want:     "## RULES\n\n  " + skillsNoteMarker + "  \n",
				wantOut:  "icky: skills note already in ",
			}},
		},
		{
			name: "second run is a no-op",
			steps: []step{
				{existing: nil, want: "## RULES\n\n" + skillsNoteBody, wantOut: "icky: wrote "},
				{want: "## RULES\n\n" + skillsNoteBody, wantOut: "icky: skills note already in "},
			},
		},
	}
	for _, test := range tt {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			path := rulesFilePath(root)
			for i, step := range test.steps {
				if i == 0 {
					if err := os.RemoveAll(filepath.Dir(path)); err != nil {
						t.Fatalf("step %d: reset: %v", i, err)
					}
				}
				if step.existing != nil {
					if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
						t.Fatalf("step %d: mkdir: %v", i, err)
					}
					if err := os.WriteFile(path, []byte(*step.existing), 0o644); err != nil {
						t.Fatalf("step %d: seed: %v", i, err)
					}
				}

				var out bytes.Buffer
				seedSkillsNote(&fileOps{out: &out}, root)

				got, err := os.ReadFile(path)
				if err != nil {
					t.Fatalf("step %d: read back: %v\noutput:\n%s", i, err, out.String())
				}
				if string(got) != step.want {
					t.Fatalf("step %d: file content =\n%q\nwant\n%q", i, got, step.want)
				}
				if !strings.Contains(out.String(), step.wantOut) {
					t.Fatalf("step %d: narration %q missing %q", i, out.String(), step.wantOut)
				}
			}
		})
	}
}

// TestSeedSkillsNotePreservesPrefix asserts the append-only property: what was
// in the memory file before is still there, byte for byte, as a prefix.
func TestSeedSkillsNotePreservesPrefix(t *testing.T) {
	const before = "# my rules\r\nno trailing newline, no banner\n"
	var out bytes.Buffer
	ops := &fileOps{out: &out}
	root := t.TempDir()
	path := rulesFilePath(root)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(before), 0o644); err != nil {
		t.Fatal(err)
	}

	seedSkillsNote(ops, root)

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(got), before) {
		t.Fatalf("original bytes not preserved as a prefix:\n%q", got)
	}
	if want := before + "\n" + skillsNoteBody; string(got) != want {
		t.Fatalf("content =\n%q\nwant\n%q", got, want)
	}
}

// TestSeedSkillsNoteDryRun asserts a dry run narrates and creates nothing.
func TestSeedSkillsNoteDryRun(t *testing.T) {
	tt := []struct {
		name     string
		existing *string
		wantOut  string
	}{
		{"missing file", nil, "[dry-run] would write "},
		{"existing file", sp("## RULES\n\n- host rule one\n"), "[dry-run] would append to "},
	}
	for _, test := range tt {
		t.Run(test.name, func(t *testing.T) {
			var out bytes.Buffer
			ops := &fileOps{out: &out, dryRun: true}
			root := t.TempDir()
			path := rulesFilePath(root)
			if test.existing != nil {
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(*test.existing), 0o644); err != nil {
					t.Fatal(err)
				}
			}

			seedSkillsNote(ops, root)

			got, err := os.ReadFile(path)
			if test.existing == nil {
				if !os.IsNotExist(err) {
					t.Fatalf("dry run created %s (err=%v):\n%s", path, err, out.String())
				}
			} else if string(got) != *test.existing {
				t.Fatalf("dry run modified the file:\n%q", got)
			}
			if !strings.Contains(out.String(), test.wantOut+path) {
				t.Fatalf("narration %q missing %q", out.String(), test.wantOut+path)
			}
			if strings.Contains(out.String(), "icky: wrote") || strings.Contains(out.String(), "icky: appended") {
				t.Fatalf("dry run claimed a real write:\n%s", out.String())
			}
		})
	}
}

// TestSkillsNoteOnlyIsHermetic drives the whole CLI the way main() does and
// asserts --skills-note touches nothing but the project's own memory file:
// XDG_STATE_HOME and XDG_CONFIG_HOME point at empty temp dirs, so a ledger, a
// lock or a unit file written anywhere under them fails the test.
func TestSkillsNoteOnlyIsHermetic(t *testing.T) {
	tmpHome := t.TempDir()
	stateHome := t.TempDir()
	cfgHome := t.TempDir()
	t.Setenv("XDG_STATE_HOME", stateHome)
	t.Setenv("XDG_CONFIG_HOME", cfgHome)

	tmpRoot := filepath.Join(tmpHome, "fizzbuzz")
	if err := os.MkdirAll(filepath.Join(tmpRoot, ".icarus"), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := run([]string{"--skills-note", "--dir", tmpRoot}); err != nil {
		t.Fatalf("run: %v", err)
	}

	data, err := os.ReadFile(rulesFilePath(tmpRoot))
	if err != nil {
		t.Fatalf("note not seeded in %s: %v", tmpRoot, err)
	}
	if want := "## RULES\n\n" + skillsNoteBody; string(data) != want {
		t.Fatalf("note =\n%q\nwant\n%q", data, want)
	}

	for _, dir := range []string{stateHome, cfgHome} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("read %s: %v", dir, err)
		}
		if len(entries) != 0 {
			t.Fatalf("%s not empty after --skills-note: %v", dir, entries)
		}
	}
}

// TestSkillsNoteOnlySeedsResolvedRoot asserts the --skills-note mode resolves
// the root the same way a registration does (honouring --dir, narrating the
// root) and seeds the note there, writing nothing else.
func TestSkillsNoteOnlySeedsResolvedRoot(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "fizzbuzz")
	if err := os.MkdirAll(filepath.Join(root, ".icarus"), 0o755); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if _, err := projectRoot(&out, options{dir: root}, paths{home: dir}); err != nil {
		t.Fatalf("projectRoot: %v", err)
	}
	seedSkillsNote(&fileOps{out: &out}, root)

	if want := "icky: project root " + root + " (via .icarus/)\n"; !strings.Contains(out.String(), want) {
		t.Fatalf("narration %q missing %q", out.String(), want)
	}
	data, err := os.ReadFile(rulesFilePath(root))
	if err != nil {
		t.Fatalf("note not seeded:\n%s", out.String())
	}
	if want := "## RULES\n\n" + skillsNoteBody; string(data) != want {
		t.Fatalf("note =\n%q\nwant\n%q", data, want)
	}
}

// TestSkillsNoteRejectsRemoteHost asserts --skills-note with a remote host is a
// usage error rather than a silently ignored flag.
func TestSkillsNoteRejectsRemoteHost(t *testing.T) {
	tt := []struct {
		name string
		o    options
	}{
		{"explicit --remote-host", options{skillsNoteOnly: true, remoteHost: "monty"}},
		{"$ICKY_REMOTE_HOST", options{skillsNoteOnly: true}},
	}
	for _, test := range tt {
		t.Run(test.name, func(t *testing.T) {
			getenv := func(string) string { return "" }
			if test.name != "explicit --remote-host" {
				getenv = func(k string) string {
					if k == "ICKY_REMOTE_HOST" {
						return "monty"
					}
					return ""
				}
			}
			err := applyRemoteDefaults(&test.o, getenv)
			if err == nil || !strings.Contains(err.Error(), "--skills-note") {
				t.Fatalf("applyRemoteDefaults() = %v, want a --skills-note error", err)
			}
		})
	}
}

// TestSkillsNoteRejectsNoSkillsNote asserts --skills-note together with its own
// opt-out is a usage error rather than a silently winning flag.
func TestSkillsNoteRejectsNoSkillsNote(t *testing.T) {
	o := options{skillsNoteOnly: true, noSkillsNote: true}
	err := applyRemoteDefaults(&o, func(string) string { return "" })
	if err == nil || !strings.Contains(err.Error(), "--no-skills-note") {
		t.Fatalf("applyRemoteDefaults() = %v, want a --no-skills-note error", err)
	}
}

// TestBootstrapNoSkillsNote asserts the registration side-effect honours its
// opt-out: a normal run seeds the note, --no-skills-note does not.
func TestBootstrapNoSkillsNote(t *testing.T) {
	tt := []struct {
		name         string
		noSkillsNote bool
		wantSeeded   bool
	}{
		{"registration seeds the note", false, true},
		{"--no-skills-note skips it", true, false},
	}
	for _, test := range tt {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			root := filepath.Join(dir, "fizzbuzz")
			if err := os.MkdirAll(root, 0o755); err != nil {
				t.Fatal(err)
			}
			p := paths{
				home:     dir,
				stateDir: filepath.Join(dir, "state", "icky"),
				ledger:   filepath.Join(dir, "state", "icky", "ports.json"),
				lock:     filepath.Join(dir, "state", "icky", "ports.json.lock"),
				unitDir:  filepath.Join(dir, "config", "systemd", "user"),
			}

			var out bytes.Buffer
			o := options{dir: root, noEnable: true, noSymlink: true, noVimium: true, noTheme: true, noSkillsNote: test.noSkillsNote}
			if err := bootstrap(&out, p, o, defaultBind); err != nil {
				t.Fatalf("bootstrap: %v", err)
			}
			_, err := os.Stat(rulesFilePath(root))
			if test.wantSeeded && err != nil {
				t.Fatalf("note not seeded: %v\n%s", err, out.String())
			}
			if !test.wantSeeded && !os.IsNotExist(err) {
				t.Fatalf("note seeded despite --no-skills-note: %v\n%s", err, out.String())
			}
		})
	}
}

// sp returns a pointer to v, so a table can distinguish "no file" from an
// empty one.
func sp(v string) *string { return &v }
