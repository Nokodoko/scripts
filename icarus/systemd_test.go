package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// wantDefaultTemplate is icky's original hardcoded template, byte for byte.
// renderTemplateUnit(defaultBind) must still produce exactly this: the
// --bind flag is opt-in, and its absence must change nothing.
const wantDefaultTemplate = `[Unit]
Description=icarus serve on port %i
After=graphical-session.target

[Service]
ExecStart=/usr/local/bin/icarus serve --addr 127.0.0.1:%i
EnvironmentFile=-%h/.config/icarus/serve.env
Restart=always
RestartSec=3

[Install]
WantedBy=default.target
`

// TestRenderTemplateUnit locks down the two --bind behaviors that matter:
// the unset/default case renders byte-identical to icky's original
// hardcoded template, and an explicit bind substitutes into the ExecStart
// --addr host while leaving %i, %h, and every other line untouched.
func TestRenderTemplateUnit(t *testing.T) {
	tests := []struct {
		name string
		bind string
		want string
	}{
		{"default bind renders byte-identical to the original template", defaultBind, wantDefaultTemplate},
		{"explicit bind substitutes the --addr host", "0.0.0.0", "[Unit]\n" +
			"Description=icarus serve on port %i\n" +
			"After=graphical-session.target\n\n" +
			"[Service]\n" +
			"ExecStart=/usr/local/bin/icarus serve --addr 0.0.0.0:%i\n" +
			"EnvironmentFile=-%h/.config/icarus/serve.env\n" +
			"Restart=always\n" +
			"RestartSec=3\n\n" +
			"[Install]\n" +
			"WantedBy=default.target\n"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := renderTemplateUnit(tc.bind); got != tc.want {
				t.Fatalf("renderTemplateUnit(%q) =\n%s\nwant\n%s", tc.bind, got, tc.want)
			}
		})
	}
}

// TestDropInContent is the per-instance drop-in's golden test. The theme is
// additive: no theme must render exactly what icky wrote before themes
// existed, and a theme adds one Environment= line and nothing else.
func TestDropInContent(t *testing.T) {
	tests := []struct {
		name  string
		root  string
		theme string
		want  string
	}{
		{
			name: "no theme renders the original drop-in",
			root: "/home/n0ko/Programs/ai/icarus",
			want: "[Service]\nWorkingDirectory=/home/n0ko/Programs/ai/icarus\n",
		},
		{
			name:  "theme adds one Environment line",
			root:  "/home/n0ko/fizzbuzz",
			theme: "catppuccin-mocha",
			want:  "[Service]\nWorkingDirectory=/home/n0ko/fizzbuzz\nEnvironment=ICARUS_UI_THEME=catppuccin-mocha\n",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := dropInContent(tc.root, tc.theme); got != tc.want {
				t.Fatalf("dropInContent(%q, %q) =\n%s\nwant\n%s", tc.root, tc.theme, got, tc.want)
			}
		})
	}
}

// TestIckyDropInShape gates the rewrite that keeps ICARUS_UI_THEME in step
// with the ledger: icky refreshes a drop-in of its own shape and keeps its
// hands off anything the user extended.
func TestIckyDropInShape(t *testing.T) {
	home := t.TempDir()
	tests := []struct {
		name      string
		content   string
		wantRoot  string
		wantTheme string
		wantOK    bool
	}{
		{"icky's themeless shape", "[Service]\nWorkingDirectory=/p\n", "/p", "", true},
		{"icky's themed shape", "[Service]\nWorkingDirectory=/p\nEnvironment=ICARUS_UI_THEME=nord\n", "/p", "nord", true},
		{"blank lines tolerated", "\n[Service]\n\nWorkingDirectory=/p\n\n", "/p", "", true},
		{"hand-added directive", "[Service]\nWorkingDirectory=/p\nNice=-5\n", "", "", false},
		{"hand-added other Environment", "[Service]\nWorkingDirectory=/p\nEnvironment=FOO=1\n", "", "", false},
		{"two WorkingDirectory lines", "[Service]\nWorkingDirectory=/p\nWorkingDirectory=/q\n", "", "", false},
		{"two theme lines", "[Service]\nWorkingDirectory=/p\nEnvironment=ICARUS_UI_THEME=a\nEnvironment=ICARUS_UI_THEME=b\n", "", "", false},
		{"no WorkingDirectory at all", "[Service]\nEnvironment=ICARUS_UI_THEME=nord\n", "", "nord", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root, theme, ok := ickyDropInShape([]byte(tc.content), home)
			if ok != tc.wantOK {
				t.Fatalf("ickyDropInShape ok = %v, want %v", ok, tc.wantOK)
			}
			if !ok {
				return
			}
			if root != tc.wantRoot || theme != tc.wantTheme {
				t.Fatalf("ickyDropInShape = (%q, %q), want (%q, %q)", root, theme, tc.wantRoot, tc.wantTheme)
			}
		})
	}
}

// TestDropInTheme covers what --no-theme reports: the theme an instance is
// actually set to, including in a drop-in the user extended by hand (which
// ickyDropInShape deliberately rejects as "not icky's shape").
func TestDropInTheme(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    string
	}{
		{"icky's shape", "[Service]\nWorkingDirectory=/p\n" + themeEnvPrefix + "nord\n", "nord"},
		{"hand-extended still reports its theme", "[Service]\nWorkingDirectory=/p\n" + themeEnvPrefix + "nord\nNice=-5\n", "nord"},
		{"last line wins", "[Service]\n" + themeEnvPrefix + "nord\n" + themeEnvPrefix + "dracula\n", "dracula"},
		{"no theme", "[Service]\nWorkingDirectory=/p\n", ""},
		{"other Environment ignored", "[Service]\nEnvironment=FOO=1\n", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := dropInTheme([]byte(tc.content)); got != tc.want {
				t.Fatalf("dropInTheme = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestWriteDropInTheme walks the drop-in through a theme assignment: written
// on a fresh instance, refreshed in place when the theme changes, and left
// alone when the user has extended the file by hand.
func TestWriteDropInTheme(t *testing.T) {
	home := t.TempDir()
	root := t.TempDir()
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}

	unitDir := t.TempDir()
	var buf bytes.Buffer
	ops := &fileOps{out: &buf}
	target := filepath.Join(unitDir, "icarus-serve@7700.service.d", dropInName)

	if err := writeDropIn(ops, unitDir, 7700, root, home, "nord", false); err != nil {
		t.Fatalf("writeDropIn: %v", err)
	}
	assertFile(t, target, dropInContent(root, "nord"))

	if err := writeDropIn(ops, unitDir, 7700, root, home, "kanagawa", false); err != nil {
		t.Fatalf("writeDropIn (retheme): %v", err)
	}
	assertFile(t, target, dropInContent(root, "kanagawa"))
	if !strings.Contains(buf.String(), "ICARUS_UI_THEME nord -> kanagawa") {
		t.Fatalf("output %q does not narrate the theme change", buf.String())
	}

	// A drop-in spelling the same root differently but already carrying the
	// wanted theme must be left exactly as written: the theme is the only
	// reason this branch may rewrite anything.
	quoted := "[Service]\nWorkingDirectory=\"" + root + "\"\n" + themeEnvPrefix + "kanagawa\n"
	if err := os.WriteFile(target, []byte(quoted), 0o644); err != nil {
		t.Fatal(err)
	}
	buf.Reset()
	if err := writeDropIn(ops, unitDir, 7700, root, home, "kanagawa", false); err != nil {
		t.Fatalf("writeDropIn (same theme, different syntax): %v", err)
	}
	assertFile(t, target, quoted)
	if !strings.Contains(buf.String(), "keeping as-is") {
		t.Fatalf("output %q does not keep the differently-spelled drop-in as-is", buf.String())
	}

	handEdited := "[Service]\nWorkingDirectory=" + root + "\nNice=-5\n"
	if err := os.WriteFile(target, []byte(handEdited), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeDropIn(ops, unitDir, 7700, root, home, "dracula", false); err != nil {
		t.Fatalf("writeDropIn (hand-edited): %v", err)
	}
	assertFile(t, target, handEdited)
}

func assertFile(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if string(got) != want {
		t.Fatalf("%s =\n%s\nwant\n%s", path, got, want)
	}
}

// TestValidateBindAddr covers the IP-literal gate --bind runs through
// before anything is rendered or written.
func TestValidateBindAddr(t *testing.T) {
	tests := []struct {
		name    string
		addr    string
		wantErr bool
	}{
		{"loopback", "127.0.0.1", false},
		{"unspecified v4", "0.0.0.0", false},
		{"lan address", "10.0.0.4", false},
		{"ipv6", "::1", false},
		{"hostname rejected", "localhost", true},
		{"host:port rejected", "127.0.0.1:7654", true},
		{"empty rejected", "", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := validateBindAddr(tc.addr)
			if (err != nil) != tc.wantErr {
				t.Fatalf("validateBindAddr(%q) error = %v, wantErr %v", tc.addr, err, tc.wantErr)
			}
		})
	}
}

// TestEffectiveBind covers Goal 2: no --bind should match whatever a live
// template already renders, not a hardcoded default, and a host with no
// template yet must still fall back to defaultBind (the fresh-install
// case TestRenderTemplateUnit locks down).
func TestEffectiveBind(t *testing.T) {
	t.Run("no template yet falls back to defaultBind", func(t *testing.T) {
		unitDir := t.TempDir()
		if got := templateBind(unitDir); got != "" {
			t.Fatalf("templateBind on an empty dir = %q, want \"\"", got)
		}
		if got := effectiveBind(unitDir); got != defaultBind {
			t.Fatalf("effectiveBind on an empty dir = %q, want %q", got, defaultBind)
		}
	})

	t.Run("derives the bind from an existing template", func(t *testing.T) {
		unitDir := t.TempDir()
		path := filepath.Join(unitDir, templateName)
		if err := os.WriteFile(path, []byte(renderTemplateUnit("10.0.0.1")), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := templateBind(unitDir); got != "10.0.0.1" {
			t.Fatalf("templateBind = %q, want %q", got, "10.0.0.1")
		}
		if got := effectiveBind(unitDir); got != "10.0.0.1" {
			t.Fatalf("effectiveBind = %q, want %q", got, "10.0.0.1")
		}
	})

	t.Run("a hand-edited template without --addr HOST:%i is ignored", func(t *testing.T) {
		unitDir := t.TempDir()
		path := filepath.Join(unitDir, templateName)
		if err := os.WriteFile(path, []byte("[Service]\nExecStart=/bin/true\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := effectiveBind(unitDir); got != defaultBind {
			t.Fatalf("effectiveBind on an unparseable template = %q, want %q", got, defaultBind)
		}
	})
}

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
