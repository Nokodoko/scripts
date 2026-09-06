package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// TestCanonicalTheme covers the alias fold: variant palettes report their own
// name over /config, and icky must recognise the roster entry behind them.
func TestCanonicalTheme(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"roster entry", "tokyonight", "tokyonight"},
		{"tokyonight variant", "tokyonight-storm", "tokyonight"},
		{"tokyonight night variant", "tokyonight-night", "tokyonight"},
		{"gruvbox variant", "gruvbox-dark", "gruvbox"},
		{"hyphenated roster entry", "catppuccin-mocha", "catppuccin-mocha"},
		{"hyphenated roster entry rose-pine", "rose-pine", "rose-pine"},
		{"variant of a hyphenated entry", "rose-pine-dawn", "rose-pine"},
		{"another variant of a hyphenated entry", "rose-pine-moon", "rose-pine"},
		{"longest roster entry wins", "catppuccin-mocha-hard", "catppuccin-mocha"},
		{"unknown sibling of a hyphenated entry", "catppuccin-latte", ""},
		{"multi-hyphen variant of a plain entry", "gruvbox-material-hard", "gruvbox"},
		{"case and space insensitive", "  GruvBox-Light ", "gruvbox"},
		{"unknown", "monokai", ""},
		{"unknown variant", "monokai-pro", ""},
		{"empty", "", ""},
		{"bare hyphens", "---", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := canonicalTheme(tc.in); got != tc.want {
				t.Fatalf("canonicalTheme(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// TestChooseTheme covers the pick itself: first unused in roster order, then
// the round-robin once every palette is spoken for.
func TestChooseTheme(t *testing.T) {
	all := map[string]struct{}{}
	for _, t := range themeRoster {
		all[t] = struct{}{}
	}
	tests := []struct {
		name   string
		used   []string
		index  int
		want   string
		reason string
	}{
		{"nothing used", nil, 0, "tokyonight", "first unused"},
		{"first taken", []string{"tokyonight"}, 1, "gruvbox", "first unused"},
		{"gap in the middle", []string{"tokyonight", "dracula"}, 2, "gruvbox", "first unused"},
		{"variants count as used", []string{"tokyonight", "gruvbox", "dracula"}, 3, "catppuccin-mocha", "first unused"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			used := map[string]struct{}{}
			for _, u := range tc.used {
				used[u] = struct{}{}
			}
			got, reason := chooseTheme(used, tc.index)
			if got != tc.want || reason != tc.reason {
				t.Fatalf("chooseTheme = (%q, %q), want (%q, %q)", got, reason, tc.want, tc.reason)
			}
		})
	}

	t.Run("round-robin when every theme is used", func(t *testing.T) {
		for i, want := range []string{themeRoster[0], themeRoster[1], themeRoster[0]} {
			idx := []int{0, 1, len(themeRoster)}[i]
			got, reason := chooseTheme(all, idx)
			if got != want {
				t.Fatalf("chooseTheme(all, %d) = %q, want %q", idx, got, want)
			}
			if reason != "round-robin (every theme in use)" {
				t.Fatalf("reason = %q, want the round-robin reason", reason)
			}
		}
	})
}

// TestPickThemePinAndRecorded covers the two branches that never probe the
// network: an explicit --theme, and a theme already recorded for the project.
func TestPickThemePinAndRecorded(t *testing.T) {
	led := newLedger()
	led.Projects["/p"] = entry{Port: 7655, AssignedAt: time.Unix(0, 0).UTC(), Theme: "nord"}

	if got, why := pickTheme(led, "/p", "kanagawa"); got != "kanagawa" || why != "--theme" {
		t.Fatalf("pickTheme with a pin = (%q, %q), want (kanagawa, --theme)", got, why)
	}
	if got, why := pickTheme(led, "/p", ""); got != "nord" || why != "recorded in the ledger" {
		t.Fatalf("pickTheme for a recorded project = (%q, %q), want (nord, recorded in the ledger)", got, why)
	}
}

// TestLedgerIndex checks the round-robin's ordinal: ledger order for a known
// project, and "after everyone" for a project being registered now.
func TestLedgerIndex(t *testing.T) {
	led := newTestLedger(map[int]string{7656: "/b", 7654: "/a", 7655: "/c"})
	tests := []struct {
		root string
		want int
	}{
		{"/a", 0},
		{"/c", 1},
		{"/b", 2},
		{"/new", 3},
	}
	for _, tc := range tests {
		if got := ledgerIndex(led, tc.root); got != tc.want {
			t.Fatalf("ledgerIndex(%q) = %d, want %d", tc.root, got, tc.want)
		}
	}
}

// TestLedgerThemeRoundTrip proves the theme field is additive: a ledger
// written before themes existed still loads, a remap keeps the palette, and
// a row without a theme marshals without the key.
func TestLedgerThemeRoundTrip(t *testing.T) {
	led := newLedger()
	if err := json.Unmarshal([]byte(`{"version":1,"projects":{"/p":{"port":7655,"assigned_at":"2026-08-29T22:09:02Z","source":"icky"}}}`), led); err != nil {
		t.Fatalf("legacy ledger did not load: %v", err)
	}
	if e := led.Projects["/p"]; e.Theme != "" {
		t.Fatalf("legacy row theme = %q, want empty", e.Theme)
	}

	data, err := json.Marshal(led)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(data); strings.Contains(got, `"theme"`) {
		t.Fatalf("themeless row marshalled a theme key: %s", got)
	}

	if !led.setTheme("/p", "dracula") {
		t.Fatal("setTheme reported no change")
	}
	if led.setTheme("/p", "dracula") {
		t.Fatal("setTheme is not idempotent")
	}
	if led.setTheme("/missing", "nord") {
		t.Fatal("setTheme invented a row")
	}
	if !led.assign("/p", 7699) {
		t.Fatal("assign reported no change on a remap")
	}
	if got := led.Projects["/p"].Theme; got != "dracula" {
		t.Fatalf("theme after remap = %q, want dracula", got)
	}
}
