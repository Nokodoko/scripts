package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

// themeRoster is the palette cycle icky assigns from, in preference order:
// each new project takes the first entry no other instance is wearing, so a
// glance at a browser tab identifies the project.
var themeRoster = []string{
	"tokyonight",
	"gruvbox",
	"dracula",
	"catppuccin-mocha",
	"nord",
	"rose-pine",
	"kanagawa",
	"solarized-dark",
}

// themeProbeTimeout bounds each instance's GET /config. Probes run
// concurrently, so this is the ceiling for the whole sweep, not per row.
const themeProbeTimeout = time.Second

// canonicalTheme folds a reported theme name onto its roster entry:
// "tokyonight-storm" and "gruvbox-dark" are variants of "tokyonight" and
// "gruvbox", and "rose-pine-dawn" is a variant of the hyphenated "rose-pine".
// Successively shorter hyphen-delimited prefixes are tried, so the LONGEST
// matching roster entry wins and a variant of a hyphenated entry can never
// fold onto the wrong family (or, as when only the first hyphen was
// considered, onto nothing at all). A name outside the roster returns "".
func canonicalTheme(name string) string {
	for n := strings.ToLower(strings.TrimSpace(name)); n != ""; {
		if slices.Contains(themeRoster, n) {
			return n
		}
		cut := strings.LastIndex(n, "-")
		if cut < 0 {
			return ""
		}
		n = n[:cut]
	}
	return ""
}

// probeTheme asks the instance on a loopback port which theme it is wearing.
func probeTheme(port int) string {
	return probeThemeAt(fmt.Sprintf("http://127.0.0.1:%d", port))
}

// probeThemeAt reads ui.theme from an instance's GET /config. Any failure —
// not listening, slow, non-200, unparseable — returns "" so the caller falls
// back to the ledger.
func probeThemeAt(base string) string {
	client := &http.Client{Timeout: themeProbeTimeout}
	resp, err := client.Get(base + "/config")
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	var cfg struct {
		UI struct {
			Theme string `json:"theme"`
		} `json:"ui"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&cfg); err != nil {
		return ""
	}
	return cfg.UI.Theme
}

// usedThemes reports the canonical theme every OTHER registered instance is
// wearing: what it answers live when it is up, else what its ledger row
// recorded. Rows are probed concurrently — one slow instance must not stack
// its timeout onto the next. probe is injected so the fallback can be tested
// without a listening instance.
func usedThemes(led *ledger, self string, probe func(port int) string) map[string]struct{} {
	roots := sortedRoots(led)
	found := make(chan string, len(roots))
	var wg sync.WaitGroup
	for _, root := range roots {
		if root == self {
			continue
		}
		wg.Add(1)
		go func(e entry) {
			defer wg.Done()
			if live := canonicalTheme(probe(e.Port)); live != "" {
				found <- live
				return
			}
			found <- canonicalTheme(e.Theme)
		}(led.Projects[root])
	}
	wg.Wait()
	close(found)

	used := make(map[string]struct{}, len(roots))
	for theme := range found {
		if theme != "" {
			used[theme] = struct{}{}
		}
	}
	return used
}

// chooseTheme returns the first roster theme nobody is wearing; once every
// theme is taken it round-robins on index — the project's position in ledger
// order — so the collisions at least spread evenly.
func chooseTheme(used map[string]struct{}, index int) (theme, reason string) {
	for _, t := range themeRoster {
		if _, taken := used[t]; !taken {
			return t, "first unused"
		}
	}
	return themeRoster[index%len(themeRoster)], "round-robin (every theme in use)"
}

// pickTheme assigns this project a theme: an explicit --theme wins, then the
// theme already recorded for the project (so re-running icky is idempotent),
// then the first one no other instance reports.
func pickTheme(led *ledger, root, pin string) (theme, reason string) {
	if pin != "" {
		return pin, "--theme"
	}
	if e, ok := led.Projects[root]; ok && e.Theme != "" {
		return e.Theme, "recorded in the ledger"
	}
	return chooseTheme(usedThemes(led, root, probeTheme), ledgerIndex(led, root))
}

// ledgerIndex is root's position in ledger order, or the row count when it is
// not registered yet (a new project sorts after every existing one).
func ledgerIndex(led *ledger, root string) int {
	roots := sortedRoots(led)
	if i := slices.Index(roots, root); i >= 0 {
		return i
	}
	return len(roots)
}
