package main

import (
	"fmt"
	"os/exec"
	"strings"
)

const (
	// vimiumExtensionID is Vimium-C's Chrome extension id.
	vimiumExtensionID = "hfjbmagddngcpeloejdejnfgbamkjaeg"
	vimiumOptionsURL  = "chrome-extension://" + vimiumExtensionID + "/pages/options.html"
	// icarusIcon is the notification icon for icky/icarus-origin messages
	// (the notification-icon convention: brain-dunst is for Claude hooks).
	icarusIcon = "/home/n0ko/.local/share/icons/icarus.png"
)

// vimiumRule is one Vimium-C exclusion rule. Pattern's leading ":" is
// Vimium-C's literal URL-prefix match, not a regex; an empty PassKeys means
// the extension is fully disabled on matching pages.
type vimiumRule struct {
	Pattern  string
	PassKeys string
}

// vimiumRules are the two rules a new instance needs: icarus is reachable
// under both spellings of loopback, and each needs its own rule.
func vimiumRules(port int) []vimiumRule {
	return []vimiumRule{
		{Pattern: fmt.Sprintf(":http://localhost:%d/", port)},
		{Pattern: fmt.Sprintf(":http://127.0.0.1:%d/", port)},
	}
}

// vimiumApplier is the seam between icky and however the exclusion rules
// reach Vimium-C (DECIDE-T4-MECHANISM). Implementations MUST be idempotent
// and MUST never mutate a rule the user added. Apply returns a one-line
// outcome for narration; an error means "this mechanism is unavailable" and
// the caller falls through to the next one.
type vimiumApplier interface {
	// Name identifies the mechanism in icky's narration.
	Name() string
	// Apply installs rules for port, returning a human-readable outcome.
	Apply(rules []vimiumRule, port int) (string, error)
}

// applyVimium prints the rules (always — the user can audit or paste them)
// and then tries each applier in order, stopping at the first that succeeds.
// It never fails init: an exhausted applier list is a notice.
func applyVimium(ops *fileOps, port int, appliers ...vimiumApplier) {
	rules := vimiumRules(port)
	fmt.Fprintf(ops.out, "icky: Vimium-C exclusion rules for port %d (passKeys empty = fully disabled):\n", port)
	for _, r := range rules {
		fmt.Fprintf(ops.out, "    %s\n", r.Pattern)
	}
	fmt.Fprintf(ops.out, "icky: Vimium-C options page: %s\n", vimiumOptionsURL)

	for _, a := range appliers {
		outcome, err := a.Apply(rules, port)
		if err == nil {
			fmt.Fprintf(ops.out, "icky: vimium (%s): %s\n", a.Name(), outcome)
			return
		}
		fmt.Fprintf(ops.out, "icky: vimium: %s unavailable: %v\n", a.Name(), err)
	}
	fmt.Fprintln(ops.out, "icky: notice: no Vimium-C mechanism succeeded; add the two rules above by hand")
}

// vimiumPrinter is mechanism (b): the rules are already on stdout, so all it
// adds is a desktop notification pointing at the options page. It is the
// always-available fallback — it cannot fail.
type vimiumPrinter struct{ ops *fileOps }

func (p *vimiumPrinter) Name() string { return "print+notify" }

func (p *vimiumPrinter) Apply(rules []vimiumRule, port int) (string, error) {
	// vimiumApplier is a published seam taking an arbitrary rule slice, so
	// range it rather than indexing: a side-effect that cannot fail the init
	// must not be able to panic inside it either.
	var b strings.Builder
	fmt.Fprintf(&b, "Add exclusion rules for port %d:\n", port)
	for _, r := range rules {
		b.WriteString(r.Pattern)
		b.WriteString("\n")
	}
	b.WriteString("\n")
	b.WriteString(vimiumOptionsURL)

	notified := notify(p.ops, fmt.Sprintf("icky: Vimium-C rules for port %d", port), b.String())
	what := fmt.Sprintf("paste the %d rule(s) above into the options page", len(rules))
	if notified {
		return what + " (notified)", nil
	}
	return what, nil
}

// notify raises a dunst notification with the icarus icon, reporting whether
// one was sent. A missing notify-send is skipped silently, and a failed
// notification never fails init.
func notify(ops *fileOps, summary, body string) bool {
	bin, err := exec.LookPath("notify-send")
	if err != nil {
		return false
	}
	if ops.dryRun {
		fmt.Fprintf(ops.out, "[dry-run] would run: notify-send -i %s %q %q\n", icarusIcon, summary, body)
		return true
	}
	if err := exec.Command(bin, "-i", icarusIcon, summary, body).Run(); err != nil {
		return false
	}
	return true
}
