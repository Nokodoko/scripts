package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBootstrapUnparks(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "fizzbuzz")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}

	parked := time.Date(2026, 9, 9, 12, 0, 0, 0, time.UTC)
	led := newLedger()
	led.Projects[root] = entry{Port: 7655, AssignedAt: parked, Source: "icky", ParkedAt: &parked}
	p := paths{
		home:     dir,
		stateDir: filepath.Join(dir, "state", "icky"),
		ledger:   filepath.Join(dir, "state", "icky", "ports.json"),
		lock:     filepath.Join(dir, "state", "icky", "ports.json.lock"),
		unitDir:  filepath.Join(dir, "config", "systemd", "user"),
	}
	if err := led.save(p.ledger); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	o := options{dir: root, noEnable: true, noSymlink: true, noVimium: true, noTheme: true}
	if err := bootstrap(&out, p, o, defaultBind); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	if !strings.Contains(out.String(), "icky: un-parking "+root+" (parked since 2026-09-09T12:00:00Z)") {
		t.Fatalf("un-park narration missing:\n%s", out.String())
	}

	after, exists, err := loadLedger(p.ledger)
	if err != nil || !exists {
		t.Fatalf("reload ledger: exists=%v err=%v", exists, err)
	}
	if e := after.Projects[root]; e.ParkedAt != nil {
		t.Fatalf("parked_at still set after bootstrap: %v", e.ParkedAt)
	}
	if e := after.Projects[root]; e.Port != 7655 {
		t.Fatalf("port changed: %d", e.Port)
	}
}

func TestListLedgerStateColumn(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "fizzbuzz")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}

	parked := time.Date(2026, 9, 9, 12, 0, 0, 0, time.UTC)
	led := newLedger()
	led.Projects[root] = entry{Port: 7655, AssignedAt: parked, Source: "icky", ParkedAt: &parked}
	p := paths{
		home:     dir,
		stateDir: filepath.Join(dir, "state", "icky"),
		ledger:   filepath.Join(dir, "state", "icky", "ports.json"),
		lock:     filepath.Join(dir, "state", "icky", "ports.json.lock"),
		unitDir:  filepath.Join(dir, "config", "systemd", "user"),
	}
	if err := led.save(p.ledger); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := listLedger(&out, p); err != nil {
		t.Fatal(err)
	}
	table := out.String()
	if !strings.Contains(table, "STATE") {
		t.Fatalf("STATE header missing:\n%s", table)
	}
	if !strings.Contains(table, "parked") {
		t.Fatalf("parked state missing:\n%s", table)
	}
}

// TestListLedgerMergesLiveDropIns covers Goal 3: a ledger file that already
// EXISTS but is missing a project some live systemd drop-in already serves
// must still show that row in --list, not just a ledger that is entirely
// absent. This is the two-ledger trap: a row written under one
// XDG_STATE_HOME stays invisible to a --list run under another, with no
// indication why.
func TestListLedgerMergesLiveDropIns(t *testing.T) {
	dir := t.TempDir()
	known := filepath.Join(dir, "known")
	live := filepath.Join(dir, "live")
	for _, d := range []string{known, live} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	p := paths{
		home:    dir,
		ledger:  filepath.Join(dir, "state", "icky", "ports.json"),
		lock:    filepath.Join(dir, "state", "icky", "ports.json.lock"),
		unitDir: filepath.Join(dir, "config", "systemd", "user"),
	}
	led := newLedger()
	led.Projects[known] = entry{Port: 7700, AssignedAt: time.Now().UTC(), Source: "icky"}
	if err := led.save(p.ledger); err != nil {
		t.Fatal(err)
	}

	dropInDir := filepath.Join(p.unitDir, "icarus-serve@7701.service.d")
	if err := os.MkdirAll(dropInDir, 0o755); err != nil {
		t.Fatal(err)
	}
	conf := "[Service]\nWorkingDirectory=" + live + "\n"
	if err := os.WriteFile(filepath.Join(dropInDir, "override.conf"), []byte(conf), 0o644); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := listLedger(&out, p); err != nil {
		t.Fatal(err)
	}
	table := out.String()
	if !strings.Contains(table, live) {
		t.Fatalf("live drop-in's project missing from --list despite an existing ledger:\n%s", table)
	}
	if !strings.Contains(table, "missing 1 instance") {
		t.Fatalf("notice about the un-ledgered instance missing:\n%s", table)
	}
}
