package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
)

// skillsNoteMarker is the idempotency marker for the builtin-skills note: a
// rules.md that already carries it on a line of its own is never touched
// again. Bump the trailing version when the note's text changes.
const skillsNoteMarker = "<!-- icky:builtin-skills v1 -->"

// skillsNoteBody is the note seeded into a project's memory file. The icarus
// binary ships these skills, so every project serve already offers them; the
// note is what tells the model they exist. A missing rules.md is created with
// it; an existing one gets it appended at the tail, which the head-of-file
// context budget may push past the fold in a very long rules.md — icky never
// rewrites bytes it did not write.
const skillsNoteBody = "<!-- icky:builtin-skills v1 -->\n" +
	"### Builtin skills (shipped in the icarus binary; seeded by icky)\n" +
	"- `/em --614|--jr|--ecco|--gov <task>` sends mail from a named account under the client-facing formatting policy (one spec → text/plain + text/html). Invoke the skill; never hand-roll a send or guess a sender. No flag = stop and ask.\n" +
	"- `/browse <task>` drives the agent-owned browser through the browser tools.\n"

// rulesFilePath is the project memory file the note is seeded into. It is
// spelled with a separator icky never has to resolve, so the path it prints is
// the one the project's own icarus reads.
func rulesFilePath(root string) string {
	return root + "/.icarus/memory/rules.md"
}

// seedSkillsNote makes the builtin skills known to this project by seeding
// skillsNoteBody into <root>/.icarus/memory/rules.md.
//
// A missing file is created with a minimal "## RULES" header so icarus has
// something to read. An existing file is only ever appended to, at its tail —
// memory files are append-only and icky never rewrites bytes it did not write
// — and a file already carrying skillsNoteMarker on a line of its own is left
// alone, which makes re-runs idempotent.
//
// Like symlinkProject it returns nothing: by the time it runs the unit and
// ledger work has succeeded, so a failure to seed a note is narrated as a
// notice rather than failing the run.
func seedSkillsNote(ops *fileOps, root string) {
	path := rulesFilePath(root)
	data, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if err := ops.write(path, "## RULES\n\n"+skillsNoteBody); err != nil {
			fmt.Fprintf(ops.out, "icky: notice: skills note skipped: %v\n", err)
		}
		return
	case err != nil:
		fmt.Fprintf(ops.out, "icky: notice: skills note skipped: %v\n", err)
		return
	case hasSkillsNoteMarker(string(data)):
		fmt.Fprintf(ops.out, "icky: skills note already in %s\n", path)
		return
	}
	if err := ops.appendFile(path, "\n"+skillsNoteBody); err != nil {
		fmt.Fprintf(ops.out, "icky: notice: skills note skipped: %v\n", err)
	}
}

// hasSkillsNoteMarker reports whether a memory file carries the marker on a
// line of its own, the same way the unit-fragment scanners read their lines:
// a rules.md that merely quotes the marker inside other text has not been
// seeded and still gets the note.
func hasSkillsNoteMarker(data string) bool {
	for _, line := range strings.Split(data, "\n") {
		if strings.TrimSpace(line) == skillsNoteMarker {
			return true
		}
	}
	return false
}
