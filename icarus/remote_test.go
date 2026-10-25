package main

import (
	"bytes"
	"strings"
	"testing"
)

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

// TestRsyncArgs locks down the project-tree push shape: source without a
// trailing slash (so the directory itself, not its contents, lands under
// dest), the three always-excluded directories first, then any
// --rsync-exclude the caller added.
func TestRsyncArgs(t *testing.T) {
	got := rsyncArgs("/home/n0ko/petra", "/data/icarus/projects", []string{"*.log"})
	want := []string{
		"-a", "--delete",
		"--exclude", "node_modules", "--exclude", "__pycache__", "--exclude", ".venv",
		"--exclude", "*.log",
		"/home/n0ko/petra", "/data/icarus/projects/",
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

// TestRunRemoteDryRunNarratesWithoutExecuting is the end-to-end check: a
// --remote-host --dry-run run must print the exact rsync and ssh commands
// it would run and execute neither (the keep-safe rule this feature ships
// under).
func TestRunRemoteDryRunNarratesWithoutExecuting(t *testing.T) {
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
		"would run: rsync",
		"/home/n0ko/petra",
		"/data/icarus/projects/",
		"would run: ssh monty -- sh -c",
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
