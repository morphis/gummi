package ui

import (
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/morphis/gummi/internal/engine"
)

// TestHistoryArrowsWalkAMultiLineRecall: on a recalled multi-line entry, ↑
// moves the cursor up through its lines and recalls the older entry only
// from the first line; ↓ is symmetric from the last line.
func TestHistoryArrowsWalkAMultiLineRecall(t *testing.T) {
	m := buildPerfShell(2, 2, false, false)
	id := m.rows[0].F.ID
	snap := m.remote.snaps[id]
	snap.Busy = false
	snap.Transcript = []engine.Message{
		{Author: engine.AuthorUser, Content: "oldest"},
		{Author: engine.AuthorAssistant, Content: "ok"},
		{Author: engine.AuthorUser, Content: "one\ntwo\nthree"},
		{Author: engine.AuthorAssistant, Content: "ok"},
		{Author: engine.AuthorUser, Content: "newest"},
	}
	m.remote.snaps[id] = snap
	m.threadInput.Reset()
	up := func() { m = press(t, m, tea.KeyPressMsg{Code: tea.KeyUp}) }
	down := func() { m = press(t, m, tea.KeyPressMsg{Code: tea.KeyDown}) }
	val := func() string { return m.threadInput.Value() }

	up() // newest
	if val() != "newest" {
		t.Fatalf("first up = %q", val())
	}
	up() // the multi-line entry, cursor at its end
	if val() != "one\ntwo\nthree" || m.threadInput.Line() != 2 {
		t.Fatalf("second up = %q line %d", val(), m.threadInput.Line())
	}
	up() // within the entry
	if val() != "one\ntwo\nthree" || m.threadInput.Line() != 1 {
		t.Fatalf("third up = %q line %d, want the cursor on line 1", val(), m.threadInput.Line())
	}
	up()
	if val() != "one\ntwo\nthree" || m.threadInput.Line() != 0 {
		t.Fatalf("fourth up = %q line %d, want the cursor on line 0", val(), m.threadInput.Line())
	}
	up() // first line: now the older entry
	if val() != "oldest" {
		t.Fatalf("up from the first line = %q, want oldest", val())
	}
	down() // back to the multi-line entry, cursor at its end
	if val() != "one\ntwo\nthree" || m.threadInput.Line() != 2 {
		t.Fatalf("down = %q line %d", val(), m.threadInput.Line())
	}
	// walk up one line, then ↓ must move down a line, not to a newer entry
	up()
	down()
	if val() != "one\ntwo\nthree" || m.threadInput.Line() != 2 {
		t.Fatalf("down inside = %q line %d", val(), m.threadInput.Line())
	}
	down() // last line: the newer entry
	if val() != "newest" {
		t.Fatalf("down from the last line = %q, want newest", val())
	}
}
