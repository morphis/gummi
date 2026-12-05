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

// TestSpaceOpensCommandMenu: the menu is the space key's whole job, and
// space must not be swallowed by the workspace's letter switch.
func TestSpaceOpensCommandMenu(t *testing.T) {
	m := populatedShell(100, 30)
	m.workspaceKey("space")
	if !m.Overlay.Contains("command-menu") {
		t.Fatal("space did not open the command menu")
	}
}

// TestRunCommandRoutesGlobalKeys: q and ? are answered above handleKey's
// attached check and never reach workspaceVerb, so the menu has to route
// them itself or those entries are silent no-ops.
func TestRunCommandRoutesGlobalKeys(t *testing.T) {
	m := populatedShell(100, 30)
	m.runCommand("?")
	if !m.Overlay.Contains("help") {
		t.Fatal("the menu's help entry did not open the help overlay")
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

// TestActionFocusResetsOnAttentionJump: jumping to a session from the
// inbox tab moves the selection to another session; a cursor left on merge
// would otherwise merge that one.
func TestActionFocusResetsOnAttentionJump(t *testing.T) {
	m := populatedShell(100, 30)
	m.syncActionFocus()
	m.actionFocused = true
	m.actionCursor = 3
	for _, r := range m.rows {
		m.inbox.add(r.F.ID, attnGate, "gate")
	}
	m.setTab(TabInbox)
	m.inboxSel = 0
	m.inboxKey("enter")
	if m.actionFocused || m.actionCursor != 0 {
		t.Fatalf("focus=%v cursor=%d after the inbox jump, want false/0",
			m.actionFocused, m.actionCursor)
	}
}

// TestCardActionEnterDispatchesOnce guards the recursion that
// backlogKey's enter branch documents in a comment: the run action's own
// accelerator IS enter, so dispatching it back through workspaceKey would
// reselect this same row and recurse until the stack blew. The original
// guard was deleted along with the split layout during the tab rework,
// but a focused action list still exists on the session page — the hazard
// moved rather than went away, so the guard moves with it.
func TestSessionActionEnterDispatchesOnce(t *testing.T) {
	m := populatedShell(100, 30)
	// a session another process drives: watching it is the enter-keyed row
	m.rows[m.sel].DrivenAbroad = true
	m.openSession()
	m.actionsExpanded = true

	idx := -1
	for i, a := range m.sessionActions().rows() {
		if a.key == "enter" {
			idx = i
			break
		}
	}
	if idx < 0 {
		t.Fatal("no enter-keyed action on the opened session; this guard needs one to mean anything")
	}
	m.actionCursor = idx

	// an unguarded re-entry blows the stack and takes the test binary
	// with it, so returning from this call at all is the assertion.
	m.workspaceKey("enter")
}
