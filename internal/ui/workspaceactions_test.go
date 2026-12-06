package ui

import (
	"testing"
)

// TestActionFocusResetsOnCardChange: the list belongs to the selected
// session, so moving off it must not carry a cursor onto an unrelated
// action.
func TestActionFocusResetsOnSessionChange(t *testing.T) {
	m := populatedShell(100, 30)
	m.actionFocused = true
	m.actionCursor = 3
	m.moveSel(1)
	if m.actionFocused || m.actionCursor != 0 {
		t.Fatalf("focus=%v cursor=%d after moving session, want false/0", m.actionFocused, m.actionCursor)
	}
}

// TestActionFocusResetsOnSilentSelectionChange: a workspace reload can land
// the selection on a different session with no keypress (a session deleted, or
// the sort reordered). The cursor must not survive that — it could be
// sitting on "delete" and would then belong to the wrong session.
func TestActionFocusResetsOnSilentSelectionChange(t *testing.T) {
	m := populatedShell(100, 30)
	m.syncActionFocus() // adopt the current session
	m.actionFocused = true
	m.actionCursor = 3

	// drop the selected session, the way a reload can: the id it was on is
	// gone, so restoreSel falls to the top of the list and the cursor is
	// on a different session than it was.
	was := m.selectedID()
	m.rows = append(m.rows[:m.sel], m.rows[m.sel+1:]...)
	m.restoreSel(was)
	m.syncActionFocus()

	if m.actionFocused || m.actionCursor != 0 {
		t.Fatalf("focus=%v cursor=%d after the selection silently moved, want false/0",
			m.actionFocused, m.actionCursor)
	}
}

// TestQuitIdleStillOneKeypress: the confirm must not become the default.
func TestQuitIdleStillOneKeypress(t *testing.T) {
	m := populatedShell(100, 30)
	if cmd := m.quitCmd(); cmd == nil {
		t.Fatal("idle quit asked for confirmation")
	}
	if m.Overlay.HasDialogs() {
		t.Fatal("idle quit opened a dialog")
	}
}
