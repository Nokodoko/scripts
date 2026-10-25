package main

import (
	"bytes"
	"os/exec"
	"strings"
	"testing"
)

// TestRemoteShellCommandPrependsPathFallback pins the fix for the actual
// bug this feature shipped with: `ssh host -- sh -c '...'` runs through a
// non-interactive, non-login shell that sources no profile, so a remote
// icky under the ordinary $HOME/.local/bin was never found, and the whole
// remote dispatch silently did nothing (exit 0, no ledger row, no unit —
// no error either, because ssh itself succeeded; only the COMMAND inside
// failed to find icky). remoteShellCommand must prepend the raw PATH
// fallback UNQUOTED (so $HOME and $PATH expand on the remote side) before
// every env assignment and the icky invocation itself.
func TestRemoteShellCommandPrependsPathFallback(t *testing.T) {
	got := remoteShellCommand([]string{"XDG_STATE_HOME=/data/icarus/home/.local/state"}, []string{"icky", "--dir", "/data/icarus/projects/petra"})
	want := `PATH="$HOME/.local/bin:$PATH" XDG_STATE_HOME=/data/icarus/home/.local/state icky --dir /data/icarus/projects/petra`
	if got != want {
		t.Fatalf("remoteShellCommand = %q, want %q", got, want)
	}
}

func TestShellQuote(t *testing.T) {
	tests := []struct{ in, want string }{
		{"plain", "plain"},
		{"--dir", "--dir"},
		{"/data/icarus/projects/petra", "/data/icarus/projects/petra"},
		{"XDG_STATE_HOME=/data/icarus/home/.local/state", "XDG_STATE_HOME=/data/icarus/home/.local/state"},
		{"10.0.0.1", "10.0.0.1"},
		{"has space", "'has space'"},
		{"it's", `'it'\''s'`},
		{"", "''"},
	}
	for _, tc := range tests {
		if got := shellQuote(tc.in); got != tc.want {
			t.Fatalf("shellQuote(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// TestRsyncArgsInitialProvision locks down the first-provision push shape:
// source without a trailing slash (so the directory itself, not its
// contents, lands under dest), the three always-excluded directories first,
// then any --rsync-exclude the caller added, and — the bug this test
// pins — a destination qualified with the REMOTE HOST, never a bare local
// path (a bare "/data/icarus/projects/" would silently copy onto the host
// running icky instead of reaching the remote one).
func TestRsyncArgsInitialProvision(t *testing.T) {
	got := rsyncArgs("/home/n0ko/petra", "monty", "/data/icarus/projects", []string{"*.log"}, false, true)
	want := []string{
		"-a", "--delete",
		"--exclude", "node_modules", "--exclude", "__pycache__", "--exclude", ".venv",
		"--exclude", "*.log",
		"/home/n0ko/petra", "monty:/data/icarus/projects/",
	}
	if len(got) != len(want) {
		t.Fatalf("rsyncArgs = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("rsyncArgs[%d] = %q, want %q (full: %v)", i, got[i], want[i], got)
		}
	}
}

// TestRsyncArgsSyncUpdateOmitsDelete covers --sync without --delete: an
// update-only push that never removes a file already on the remote side.
func TestRsyncArgsSyncUpdateOmitsDelete(t *testing.T) {
	got := rsyncArgs("/home/n0ko/petra", "monty", "/data/icarus/projects", nil, true, false)
	joined := strings.Join(got, " ")
	if !strings.Contains(joined, "--update") {
		t.Fatalf("rsyncArgs missing --update for a --sync push: %v", got)
	}
	if strings.Contains(joined, "--delete") {
		t.Fatalf("rsyncArgs set --delete for a plain --sync push (want update-only): %v", got)
	}
}

// TestRsyncArgsSyncDeleteMirrorsExactly covers --sync --delete: an exact
// mirror, no --update (newer-wins would contradict "mirror exactly").
func TestRsyncArgsSyncDeleteMirrorsExactly(t *testing.T) {
	got := rsyncArgs("/home/n0ko/petra", "monty", "/data/icarus/projects", nil, false, true)
	joined := strings.Join(got, " ")
	if !strings.Contains(joined, "--delete") {
		t.Fatalf("rsyncArgs missing --delete for --sync --delete: %v", got)
	}
	if strings.Contains(joined, "--update") {
		t.Fatalf("rsyncArgs set --update for --sync --delete (want an exact mirror): %v", got)
	}
}

// fakeRemoteProbes overrides every ssh/rsync seam for the duration of a
// test, restoring the production implementations on cleanup via t.Cleanup —
// so no test here ever shells out to a real ssh connection.
func fakeRemoteProbes(t *testing.T, exists bool, existsErr error, stateHome string, diff string, diffErr error) {
	t.Helper()
	origExists, origDerive, origDiff, origBind := remoteDirExists, deriveRemoteStateHome, remoteRsyncDiff, deriveRemoteBind
	t.Cleanup(func() {
		remoteDirExists, deriveRemoteStateHome, remoteRsyncDiff, deriveRemoteBind = origExists, origDerive, origDiff, origBind
	})
	remoteDirExists = func(host, dir string) (bool, error) { return exists, existsErr }
	deriveRemoteStateHome = func(host string) (string, error) { return stateHome, nil }
	remoteRsyncDiff = func(host, root, remoteDir string, extraExcludes []string) (string, error) { return diff, diffErr }
	deriveRemoteBind = func(host string) (string, error) { return "10.0.0.1", nil }
}

// TestRemoteIckyArgsOmitsBindByDefault covers the host-table-free rule:
// dispatching to another host never guesses its bind address unless the
// caller said --remote-bind explicitly.
func TestRemoteIckyArgsOmitsBindByDefault(t *testing.T) {
	args := remoteIckyArgs("icky", "/data/icarus/projects/petra", options{})
	joined := strings.Join(args, " ")
	if strings.Contains(joined, "--bind") {
		t.Fatalf("remoteIckyArgs set --bind with no --remote-bind: %v", args)
	}
	if !strings.Contains(joined, "--no-vimium") {
		t.Fatalf("remoteIckyArgs did not force --no-vimium (Vimium-C lives on THIS host's browser): %v", args)
	}
	if !strings.Contains(joined, "--dir /data/icarus/projects/petra") {
		t.Fatalf("remoteIckyArgs did not point --dir at the synced path: %v", args)
	}
}

func TestRemoteIckyArgsPassesRemoteBindAndMetaRoot(t *testing.T) {
	o := options{remoteBind: "10.0.0.1", remoteMetaRoot: "/home/n0ko/Programs/ai/icarus"}
	args := remoteIckyArgs("icky", "/data/icarus/projects/petra", o)
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "--bind 10.0.0.1") {
		t.Fatalf("remoteIckyArgs dropped --remote-bind: %v", args)
	}
	if !strings.Contains(joined, "--meta-root /home/n0ko/Programs/ai/icarus") {
		t.Fatalf("remoteIckyArgs dropped --remote-meta-root: %v", args)
	}
}

// TestRunRemoteDryRunNarratesNewProject is the end-to-end check for a
// project the remote host has never seen: a --remote-host --dry-run run
// must print the exact rsync and ssh commands it would run — including the
// HOST-QUALIFIED rsync destination — and execute neither (the keep-safe rule
// this feature ships under). The ssh/rsync probes are faked so this never
// touches the network; remoteDirExists=false drives the "new" branch.
func TestRunRemoteDryRunNarratesNewProject(t *testing.T) {
	fakeRemoteProbes(t, false, nil, "", "", nil)

	var out bytes.Buffer
	ops := &fileOps{out: &out, dryRun: true}
	o := options{
		remoteHost: "monty",
		dryRun:     true,
		remoteEnv:  stringList{"XDG_STATE_HOME=/data/icarus/home/.local/state"},
	}
	if err := runRemote(&out, ops, o, "/home/n0ko/petra"); err != nil {
		t.Fatalf("runRemote: %v", err)
	}
	got := out.String()
	for _, want := range []string{
		"does not exist yet",
		"would run: rsync",
		"/home/n0ko/petra",
		"monty:/data/icarus/projects/",
		"would run: ssh monty -- sh -c",
		`PATH="$HOME/.local/bin:$PATH"`,
		"XDG_STATE_HOME=/data/icarus/home/.local/state",
		"--dir /data/icarus/projects/petra",
		"--no-vimium",
		"--dry-run",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("dry-run output missing %q:\n%s", want, got)
		}
	}
}

// TestRunRemoteSkipsRsyncWhenProjectAlreadyExists pins the copy-safety rule:
// once <remote-dir>/<name> already exists on the remote host, an ordinary
// (non-dry-run, non---sync) run must never rsync again — only ssh over to
// make sure the unit and ledger row exist.
func TestRunRemoteSkipsRsyncWhenProjectAlreadyExists(t *testing.T) {
	fakeRemoteProbes(t, true, nil, "", "", nil)

	var out bytes.Buffer
	// ops stays in dry-run mode so the ssh leg at the end of runRemote
	// narrates instead of actually connecting; the assertion below is
	// about whether rsync was EVER staged, which this still proves.
	ops := &fileOps{out: &out, dryRun: true}
	o := options{remoteHost: "monty", remoteEnv: stringList{"XDG_STATE_HOME=/data/icarus/home/.local/state"}}
	if err := runRemote(&out, ops, o, "/home/n0ko/petra"); err != nil {
		t.Fatalf("runRemote: %v", err)
	}
	got := out.String()
	if strings.Contains(got, "would run: rsync") {
		t.Fatalf("runRemote rsynced an already-provisioned project with no --sync:\n%s", got)
	}
	if !strings.Contains(got, "skipping rsync") {
		t.Fatalf("runRemote did not narrate skipping rsync for an existing project:\n%s", got)
	}
}

// TestRunRemoteSyncPushesUpdateOnly covers --sync (no --delete): the remote
// project tree already exists, and --sync must push again WITHOUT --delete.
func TestRunRemoteSyncPushesUpdateOnly(t *testing.T) {
	fakeRemoteProbes(t, true, nil, "", "", nil)

	var out bytes.Buffer
	ops := &fileOps{out: &out, dryRun: true}
	o := options{remoteHost: "monty", sync: true, remoteEnv: stringList{"XDG_STATE_HOME=/data/icarus/home/.local/state"}}
	if err := runRemote(&out, ops, o, "/home/n0ko/petra"); err != nil {
		t.Fatalf("runRemote: %v", err)
	}
	got := out.String()
	if !strings.Contains(got, "would run: rsync") {
		t.Fatalf("--sync did not rsync at all:\n%s", got)
	}
	if !strings.Contains(got, "--update") {
		t.Fatalf("--sync without --delete must pass rsync --update:\n%s", got)
	}
	if strings.Contains(got, "--delete") {
		t.Fatalf("--sync without --delete must NOT pass rsync --delete:\n%s", got)
	}
}

// TestRunRemoteSyncDeleteMirrorsExactly covers --sync --delete: an exact
// mirror onto the remote host.
func TestRunRemoteSyncDeleteMirrorsExactly(t *testing.T) {
	fakeRemoteProbes(t, true, nil, "", "", nil)

	var out bytes.Buffer
	ops := &fileOps{out: &out, dryRun: true}
	o := options{remoteHost: "monty", sync: true, syncDelete: true, remoteEnv: stringList{"XDG_STATE_HOME=/data/icarus/home/.local/state"}}
	if err := runRemote(&out, ops, o, "/home/n0ko/petra"); err != nil {
		t.Fatalf("runRemote: %v", err)
	}
	got := out.String()
	if !strings.Contains(got, "--delete") {
		t.Fatalf("--sync --delete must pass rsync --delete:\n%s", got)
	}
}

// TestRunRemoteDryRunOnExistingProjectProbesDiff covers the
// never-silently-overwrite rule's other half: a --dry-run on a project that
// already exists remotely, with no --sync, still shows what --sync would
// change instead of saying nothing.
func TestRunRemoteDryRunOnExistingProjectProbesDiff(t *testing.T) {
	fakeRemoteProbes(t, true, nil, "", ">f+++++++++ newfile.txt\n", nil)

	var out bytes.Buffer
	ops := &fileOps{out: &out, dryRun: true}
	o := options{remoteHost: "monty", dryRun: true, remoteEnv: stringList{"XDG_STATE_HOME=/data/icarus/home/.local/state"}}
	if err := runRemote(&out, ops, o, "/home/n0ko/petra"); err != nil {
		t.Fatalf("runRemote: %v", err)
	}
	got := out.String()
	if !strings.Contains(got, "newfile.txt") {
		t.Fatalf("dry-run on an existing project did not surface the rsync diff:\n%s", got)
	}
	if strings.Contains(got, "would run: rsync") {
		t.Fatalf("dry-run on an existing project without --sync must not stage a real rsync:\n%s", got)
	}
}

// TestRemoteEnvWithDerivedStateHome covers the two-ledger-trap fix: an
// explicit --remote-env always wins, and a derived XDG_STATE_HOME is
// prepended only when the caller did not already set one.
func TestRemoteEnvWithDerivedStateHome(t *testing.T) {
	origDerive := deriveRemoteStateHome
	t.Cleanup(func() { deriveRemoteStateHome = origDerive })

	t.Run("derives when absent", func(t *testing.T) {
		deriveRemoteStateHome = func(host string) (string, error) {
			return "/data/icarus/home/.local/state", nil
		}
		var out bytes.Buffer
		env := remoteEnvWithDerivedStateHome(&out, "monty", nil)
		if len(env) != 1 || env[0] != "XDG_STATE_HOME=/data/icarus/home/.local/state" {
			t.Fatalf("env = %v, want derived XDG_STATE_HOME", env)
		}
	})

	t.Run("explicit value is never overridden", func(t *testing.T) {
		called := false
		deriveRemoteStateHome = func(host string) (string, error) {
			called = true
			return "/data/icarus/home/.local/state", nil
		}
		var out bytes.Buffer
		explicit := stringList{"XDG_STATE_HOME=/custom/state"}
		env := remoteEnvWithDerivedStateHome(&out, "monty", explicit)
		if called {
			t.Fatalf("deriveRemoteStateHome was called despite an explicit --remote-env")
		}
		if len(env) != 1 || env[0] != "XDG_STATE_HOME=/custom/state" {
			t.Fatalf("env = %v, want the explicit value untouched", env)
		}
	})
}

// TestDeriveRemoteBindRegex pins remoteBindRE against a real ExecStart=
// value (icarus-gateway.service's literal-port form, not the template's %i
// placeholder).
func TestDeriveRemoteBindRegex(t *testing.T) {
	m := remoteBindRE.FindStringSubmatch("/usr/local/bin/icarus serve --addr 10.0.0.1:7654")
	if m == nil || m[1] != "10.0.0.1" {
		t.Fatalf("remoteBindRE match = %v, want [.. 10.0.0.1]", m)
	}
}

// TestNarrateRemoteBindPrefersExplicit covers --dry-run's bind narration: an
// explicit --remote-bind is printed as-is and never second-guessed by a
// derive probe, since --remote-bind IS what will actually be used.
func TestNarrateRemoteBindPrefersExplicit(t *testing.T) {
	origBind := deriveRemoteBind
	t.Cleanup(func() { deriveRemoteBind = origBind })
	called := false
	deriveRemoteBind = func(host string) (string, error) { called = true; return "10.0.0.1", nil }

	var out bytes.Buffer
	narrateRemoteBind(&out, "monty", "10.0.0.4")
	if called {
		t.Fatalf("deriveRemoteBind was called despite an explicit --remote-bind")
	}
	if !strings.Contains(out.String(), "10.0.0.4") {
		t.Fatalf("narration missing the explicit bind:\n%s", out.String())
	}
}

// TestIsSSHUnreachable distinguishes ssh's own "could not connect" exit
// status (255) from an ordinary remote-command failure, using real
// exec.ExitError values from a shell so the test needs no network.
func TestIsSSHUnreachable(t *testing.T) {
	sshLike := exec.Command("sh", "-c", "exit 255").Run()
	if !isSSHUnreachable(sshLike) {
		t.Fatalf("isSSHUnreachable(exit 255) = false, want true")
	}
	remoteFailure := exec.Command("sh", "-c", "exit 1").Run()
	if isSSHUnreachable(remoteFailure) {
		t.Fatalf("isSSHUnreachable(exit 1) = true, want false")
	}
	if isSSHUnreachable(nil) {
		t.Fatalf("isSSHUnreachable(nil) = true, want false")
	}
}
