package main

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

// TestVimiumRules locks the two patterns (and their empty passKeys) icky
// installs for a port: both loopback spellings, literal-prefix ":" form.
func TestVimiumRules(t *testing.T) {
	got := vimiumRules(7658)
	want := []string{":http://localhost:7658/", ":http://127.0.0.1:7658/"}
	if len(got) != len(want) {
		t.Fatalf("vimiumRules returned %d rules, want %d", len(got), len(want))
	}
	for i, r := range got {
		if r.Pattern != want[i] {
			t.Fatalf("rule %d pattern = %q, want %q", i, r.Pattern, want[i])
		}
		if r.PassKeys != "" {
			t.Fatalf("rule %d passKeys = %q, want empty (fully disabled)", i, r.PassKeys)
		}
	}
}

// TestApplyVimiumPrintsRules proves the rules and the options-page URL always
// reach stdout, whichever mechanism ends up applying them.
func TestApplyVimiumPrintsRules(t *testing.T) {
	var buf bytes.Buffer
	ops := &fileOps{out: &buf, dryRun: true}
	applyVimium(ops, 7658, &vimiumPrinter{ops: ops})
	out := buf.String()
	for _, want := range []string{
		":http://localhost:7658/",
		":http://127.0.0.1:7658/",
		vimiumOptionsURL,
		"vimium (print+notify)",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("output %q does not contain %q", out, want)
		}
	}
}

// TestVimiumPrinterArbitraryRuleCount proves the printer survives a rule
// slice that is not exactly the two vimiumRules returns: the applier seam is
// published, and a side-effect that cannot fail the init must not be able to
// panic inside it either.
func TestVimiumPrinterArbitraryRuleCount(t *testing.T) {
	for _, rules := range [][]vimiumRule{
		nil,
		{{Pattern: ":http://localhost:7658/"}},
		vimiumRules(7658),
		append(vimiumRules(7658), vimiumRule{Pattern: ":http://[::1]:7658/"}),
	} {
		var buf bytes.Buffer
		ops := &fileOps{out: &buf, dryRun: true}
		got, err := (&vimiumPrinter{ops: ops}).Apply(rules, 7658)
		if err != nil {
			t.Fatalf("Apply(%d rules): %v", len(rules), err)
		}
		if !strings.Contains(got, fmt.Sprintf("%d rule(s)", len(rules))) {
			t.Fatalf("outcome %q does not report %d rules", got, len(rules))
		}
	}
}

// TestApplyVimiumFallsThrough covers the applier chain: a mechanism that
// reports itself unavailable is narrated and the next one runs.
func TestApplyVimiumFallsThrough(t *testing.T) {
	var buf bytes.Buffer
	ops := &fileOps{out: &buf, dryRun: true}
	applyVimium(ops, 7659, &stubApplier{name: "cdp", err: errUnavailable}, &vimiumPrinter{ops: ops})
	out := buf.String()
	if !strings.Contains(out, "cdp unavailable") {
		t.Fatalf("output %q does not narrate the unavailable mechanism", out)
	}
	if !strings.Contains(out, "vimium (print+notify)") {
		t.Fatalf("output %q did not fall through to the printer", out)
	}
}

// TestApplyVimiumExhausted proves an empty/failed chain is a notice, never a
// failure: init must not depend on a browser being reachable.
func TestApplyVimiumExhausted(t *testing.T) {
	var buf bytes.Buffer
	ops := &fileOps{out: &buf}
	applyVimium(ops, 7660, &stubApplier{name: "cdp", err: errUnavailable})
	if !strings.Contains(buf.String(), "add the two rules above by hand") {
		t.Fatalf("output %q does not fall back to a manual notice", buf.String())
	}
}

type stubApplier struct {
	name string
	err  error
}

func (s *stubApplier) Name() string { return s.name }

func (s *stubApplier) Apply([]vimiumRule, int) (string, error) { return "applied", s.err }

var errUnavailable = errStr("no devtools endpoint")

type errStr string

func (e errStr) Error() string { return string(e) }
