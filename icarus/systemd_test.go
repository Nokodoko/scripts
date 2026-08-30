package main

import (
	"os"
	"path/filepath"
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
