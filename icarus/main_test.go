package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	succeed = "\u2713"
	failed  = "\u2717"
)

// TestApplyRemoteDefaults covers the env-default and --local/--sync/--delete
// validation icky's workflow depends on: a plain `icky` on a host whose
// shell init exports ICKY_REMOTE_HOST must default to remote mode with no
// flags at all, --local must override that default back to local, and
// --sync/--delete must only ever make sense alongside --remote-host.
func TestApplyRemoteDefaults(t *testing.T) {
	tt := []struct {
		name       string
		o          options
		env        string
		wantHost   string
		wantErrHas string
	}{
		{name: "env default fills remoteHost", o: options{}, env: "monty", wantHost: "monty"},
		{name: "explicit --remote-host wins over env", o: options{remoteHost: "lewis"}, env: "monty", wantHost: "lewis"},
		{name: "--local forces local even with env set", o: options{local: true}, env: "monty", wantHost: ""},
		{name: "no env, no flag: stays local", o: options{}, env: "", wantHost: ""},
		{name: "--local with --remote-host is an error", o: options{local: true, remoteHost: "monty"}, wantErrHas: "mutually exclusive"},
		{name: "--delete without --sync is an error", o: options{remoteHost: "monty", syncDelete: true}, wantErrHas: "--delete requires --sync"},
		{name: "--sync without a remote host is an error", o: options{sync: true}, wantErrHas: "--sync requires --remote-host"},
		{name: "--sync with env-derived remote host is fine", o: options{sync: true}, env: "monty", wantHost: "monty"},
		{name: "--skills-note with --no-skills-note is an error", o: options{skillsNoteOnly: true, noSkillsNote: true}, wantErrHas: "--no-skills-note"},
		{name: "--skills-note with --remote-host is an error", o: options{skillsNoteOnly: true, remoteHost: "monty"}, wantErrHas: "--skills-note"},
		{name: "--skills-note with env-derived remote host is an error", o: options{skillsNoteOnly: true}, env: "monty", wantErrHas: "--skills-note"},
	}

	t.Log("Given icky's --local / --remote-host / $ICKY_REMOTE_HOST / --sync defaulting rules.")
	for i, test := range tt {
		t.Logf("\tTest %d:\tWhen %s", i, test.name)
		{
			getenv := func(string) string { return test.env }
			o := test.o
			err := applyRemoteDefaults(&o, getenv)
			if test.wantErrHas != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantErrHas) {
					t.Fatalf("\t%s\tTest %d:\tapplyRemoteDefaults error = %v, want containing %q", failed, i, err, test.wantErrHas)
				}
				t.Logf("\t%s\tTest %d:\tgot the expected error.", succeed, i)
				continue
			}
			if err != nil {
				t.Fatalf("\t%s\tTest %d:\tapplyRemoteDefaults: %v", failed, i, err)
			}
			if o.remoteHost != test.wantHost {
				t.Fatalf("\t%s\tTest %d:\tremoteHost = %q, want %q", failed, i, o.remoteHost, test.wantHost)
			}
			t.Logf("\t%s\tTest %d:\tremoteHost resolved to %q.", succeed, i, o.remoteHost)
		}
	}
}

// TestResolvePathsDerivesStateHome covers the local half of the two-ledger
// trap: on a host whose icarus-gateway.service runs under its own
// XDG_STATE_HOME, a plain `icky` in the operator's shell (where the variable
// is unset) must write the ledger the serves actually read, not the login
// default. An explicit XDG_STATE_HOME must still win, and a host with no
// gateway unit must keep the login default. The unit directory must follow
// the login XDG_CONFIG_HOME in every case.
func TestResolvePathsDerivesStateHome(t *testing.T) {
	origDerive := deriveLocalStateHome
	t.Cleanup(func() { deriveLocalStateHome = origDerive })
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "cfg"))

	tt := []struct {
		name       string
		envState   string
		derived    string
		wantLedger string
		wantNotice bool
	}{
		{name: "unset env, gateway derives", envState: "", derived: "/srv/gw/state", wantLedger: "/srv/gw/state/icky/ports.json", wantNotice: true},
		{name: "explicit env wins over gateway", envState: "/srv/explicit", derived: "/srv/gw/state", wantLedger: "/srv/explicit/icky/ports.json"},
		{name: "no gateway: login default", envState: "", derived: "", wantLedger: filepath.Join(home, ".local", "state", "icky", "ports.json")},
	}

	t.Log("Given a host whose serves may run under a different XDG_STATE_HOME than the shell.")
	for i, test := range tt {
		t.Logf("\tTest %d:\tWhen %s", i, test.name)
		{
			t.Setenv("XDG_STATE_HOME", test.envState)
			called := false
			deriveLocalStateHome = func() string { called = true; return test.derived }
			var out bytes.Buffer
			p, err := resolvePaths(&out)
			if err != nil {
				t.Fatalf("\t%s\tTest %d:\tresolvePaths: %v", failed, i, err)
			}
			if p.ledger != test.wantLedger {
				t.Fatalf("\t%s\tTest %d:\tledger = %q, want %q", failed, i, p.ledger, test.wantLedger)
			}
			if test.envState != "" && called {
				t.Fatalf("\t%s\tTest %d:\tderiveLocalStateHome ran despite an explicit XDG_STATE_HOME", failed, i)
			}
			if got := strings.Contains(out.String(), "derived XDG_STATE_HOME="); got != test.wantNotice {
				t.Fatalf("\t%s\tTest %d:\tnotice printed = %v, want %v:\n%s", failed, i, got, test.wantNotice, out.String())
			}
			if want := filepath.Join(home, "cfg", "systemd", "user"); p.unitDir != want {
				t.Fatalf("\t%s\tTest %d:\tunitDir = %q, want %q", failed, i, p.unitDir, want)
			}
			t.Logf("\t%s\tTest %d:\tledger resolved to %s.", succeed, i, p.ledger)
		}
	}
}

func TestStateHomeFromEnvironment(t *testing.T) {
	tt := []struct {
		in   string
		want string
	}{
		{in: "HOME=/data/icarus/home XDG_STATE_HOME=/data/icarus/home/.local/state XDG_CONFIG_HOME=/x", want: "/data/icarus/home/.local/state"},
		{in: "HOME=/home/n0ko\n", want: ""},
		{in: "", want: ""},
	}
	for i, test := range tt {
		if got := stateHomeFromEnvironment(test.in); got != test.want {
			t.Fatalf("\t%s\tTest %d:\tstateHomeFromEnvironment(%q) = %q, want %q", failed, i, test.in, got, test.want)
		}
	}
}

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
