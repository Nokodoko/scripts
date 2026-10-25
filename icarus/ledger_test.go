package main

import (
	"net"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestLedgerPreservesParkedAt(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ports.json")

	parked := time.Date(2026, 9, 9, 12, 0, 0, 0, time.UTC)
	led := newLedger()
	led.Projects["/home/n0ko/fizzbuzz"] = entry{Port: 7655, AssignedAt: parked, Source: "icky", ParkedAt: &parked}
	if err := led.save(path); err != nil {
		t.Fatal(err)
	}

	loaded, exists, err := loadLedger(path)
	if err != nil || !exists {
		t.Fatalf("load: exists=%v err=%v", exists, err)
	}
	got, ok := loaded.Projects["/home/n0ko/fizzbuzz"]
	if !ok {
		t.Fatal("row missing after round-trip")
	}
	if got.ParkedAt == nil || !got.ParkedAt.Equal(parked) {
		t.Fatalf("parked_at not preserved: %v", got.ParkedAt)
	}

	// A remap to a new port must keep the stamp, like Theme.
	if !loaded.assign("/home/n0ko/fizzbuzz", 7700) {
		t.Fatal("assign on remap reported no change")
	}
	got = loaded.Projects["/home/n0ko/fizzbuzz"]
	if got.Port != 7700 {
		t.Fatalf("port not remapped: %d", got.Port)
	}
	if got.ParkedAt == nil || !got.ParkedAt.Equal(parked) {
		t.Fatalf("parked_at lost on remap: %v", got.ParkedAt)
	}
}

func TestClearParked(t *testing.T) {
	parked := time.Now().UTC()
	led := newLedger()
	led.Projects["/home/n0ko/fizzbuzz"] = entry{Port: 7655, AssignedAt: parked, ParkedAt: &parked}

	if !led.clearParked("/home/n0ko/fizzbuzz") {
		t.Fatal("clearParked returned false for a parked row")
	}
	if led.Projects["/home/n0ko/fizzbuzz"].ParkedAt != nil {
		t.Fatal("parked_at still set after clearParked")
	}
	if led.clearParked("/home/n0ko/fizzbuzz") {
		t.Fatal("clearParked returned true for an already-clear row")
	}
	if led.clearParked("/home/n0ko/absent") {
		t.Fatal("clearParked returned true for a root with no row")
	}
}

func TestStateCell(t *testing.T) {
	now := time.Now().UTC()
	parked := entry{Port: 7655, ParkedAt: &now}
	if got := stateCell(parked, "127.0.0.1"); got != "parked" {
		t.Fatalf("parked row: got %q, want parked", got)
	}

	// A port nothing listens on: down. Pick one above the ledger range and
	// fail the test if it is somehow occupied.
	port := 64111
	for {
		lst, err := listening("127.0.0.1", port)
		if err != nil {
			t.Skipf("cannot probe port %d: %v", port, err)
		}
		if !lst {
			break
		}
		port++
	}
	down := entry{Port: port}
	if got := stateCell(down, "127.0.0.1"); got != "down" {
		t.Fatalf("unparked silent row: got %q, want down", got)
	}
}

// TestListeningUsesBindAddress locks down the fix behind Goal 1: a listener
// bound to one address must not be reported as listening at a different
// one, the same way a unit bound to a WireGuard address never shows up on
// a 127.0.0.1 probe and vice versa.
func TestListeningUsesBindAddress(t *testing.T) {
	port := 64121
	for {
		lst, err := listening("127.0.0.1", port)
		if err != nil {
			t.Skipf("cannot probe port %d: %v", port, err)
		}
		if !lst {
			break
		}
		port++
	}
	l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer l.Close()

	if lst, err := listening("127.0.0.1", port); err != nil || !lst {
		t.Fatalf("listening(127.0.0.1, %d) = %v, %v; want true, nil", port, lst, err)
	}
	if lst, err := listening("127.0.0.2", port); err != nil || lst {
		t.Fatalf("listening(127.0.0.2, %d) = %v, %v; want false, nil", port, lst, err)
	}
}
