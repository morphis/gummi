package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/exp/golden"
)

func TestInboxTabGolden(t *testing.T) {
	m := populatedShell(120, 34)
	m.inbox.add("FF-042", attnQuestion, "implement finished — review & advance")
	m.inbox.add("FF-049", attnFailure, "provider rate-limited")
	m.setTab(TabInbox)
	golden.RequireEqual(t, []byte(m.View().Content))
}

// TestInboxTabEmptyGolden covers the empty-queue message, distinct
// enough from the populated render that a single golden can't stand in
// for both.
func TestInboxTabEmptyGolden(t *testing.T) {
	m := populatedShell(120, 34)
	m.setTab(TabInbox)
	golden.RequireEqual(t, []byte(m.View().Content))
}

func TestInboxTabMoveSelection(t *testing.T) {
	m := populatedShell(100, 30)
	m.inbox.add("FD-044", attnQuestion, "review ready")
	m.inbox.add("FF-047", attnQuestion, "which approach?")
	m.setTab(TabInbox)
	if m.inboxSel != 0 {
		t.Fatalf("inboxSel = %d, want 0 on open", m.inboxSel)
	}
	m.inboxKey("j")
	if m.inboxSel != 1 {
		t.Fatalf("j should move the inbox cursor forward, got %d", m.inboxSel)
	}
	// clamped at the end
	m.inboxKey("j")
	if m.inboxSel != 1 {
		t.Fatalf("j should clamp at the last item, got %d", m.inboxSel)
	}
	m.inboxKey("k")
	if m.inboxSel != 0 {
		t.Fatalf("k should move the inbox cursor back, got %d", m.inboxSel)
	}
	m.inboxKey("k")
	if m.inboxSel != 0 {
		t.Fatalf("k should clamp at the first item, got %d", m.inboxSel)
	}
}

func TestInboxTabEnterJumpsToSession(t *testing.T) {
	m := populatedShell(100, 30)
	m.inbox.add("FD-044", attnQuestion, "review ready")
	m.setTab(TabInbox)
	m.inboxSel = 0
	m.inboxKey("enter")
	if m.tab != TabWorkspace {
		t.Fatalf("enter should switch back to the workspace tab, got %v", m.tab)
	}
	if m.rows[m.sel].F.ID != "FD-044" {
		t.Fatalf("enter should select the jumped-to session, got %s", m.rows[m.sel].F.ID)
	}
	if !m.sessionOpen {
		t.Fatal("enter should open the session page — the decision is pinned there, not on the backlog row")
	}
	// The item SURVIVES the jump. It used to be cleared here, on the
	// grounds that the session page pins the decision and so the queue row is
	// redundant — true while the reader is on that page, false the moment
	// they press esc. Round 3 §1.2 did exactly that with an unanswered
	// question open and found the workspace row unmarked, the status bar saying
	// "running" and the inbox saying "nothing needs you" while the agent
	// sat blocked on a human. Reading is not answering; every kind has a
	// real clearing path on the act itself, and x is still "not now".
	if m.inbox.len() != 1 {
		t.Fatal("enter should leave the item queued — jumping to a session is not answering it")
	}
}

// TestInboxViewOldestFirst: the tab renders items oldest-first by At,
// independent of the order they were added in.
func TestInboxViewOldestFirst(t *testing.T) {
	m := populatedShell(120, 34)
	newer := time.Date(2026, 8, 30, 10, 0, 0, 0, time.UTC)
	older := time.Date(2026, 8, 30, 8, 0, 0, 0, time.UTC)
	// added newer-first, so a naive insertion-order render would get this
	// backwards
	m.inbox.seed(attnItem{Session: "FF-042", Kind: attnQuestion, Text: "implement finished", At: newer})
	m.inbox.seed(attnItem{Session: "FF-049", Kind: attnFailure, Text: "provider rate-limited", At: older})
	m.setTab(TabInbox)
	view := ansi.Strip(m.inboxView(120, 34))
	iOlder := strings.Index(view, "auth fix")
	iNewer := strings.Index(view, "dark mode")
	if iOlder == -1 || iNewer == -1 || iOlder > iNewer {
		t.Fatalf("expected the older item (FF-049) before the newer one (FF-042):\n%s", view)
	}
}

func TestInboxTabDismiss(t *testing.T) {
	m := populatedShell(100, 30)
	m.inbox.add("FD-044", attnQuestion, "review ready")
	m.inbox.add("FF-047", attnQuestion, "which approach?")
	m.setTab(TabInbox)
	m.inboxSel = 0
	m.inboxKey("x")
	if m.inbox.len() != 1 {
		t.Fatalf("x should dismiss the selected item, len = %d", m.inbox.len())
	}
	if m.tab != TabInbox {
		t.Fatal("dismissing should not leave the inbox tab")
	}
	if got := m.inbox.list()[0].Session; got != "FF-047" {
		t.Fatalf("wrong item survived dismissal: %s", got)
	}
}

func TestInboxTabDismissClampsSelection(t *testing.T) {
	// dismissing the last row must not leave the cursor pointing past the
	// end of the shrunk queue.
	m := populatedShell(100, 30)
	m.inbox.add("FD-044", attnQuestion, "review ready")
	m.inbox.add("FF-047", attnQuestion, "which approach?")
	m.setTab(TabInbox)
	m.inboxSel = 1
	m.inboxKey("x")
	if m.inboxSel != 0 {
		t.Fatalf("inboxSel = %d after dismissing the last row, want 0", m.inboxSel)
	}
}

func TestInboxTabTopUpOnlyBudgetItems(t *testing.T) {
	m := populatedShell(100, 30)
	m.inbox.add("FD-044", attnBudget, "verify hit its budget")
	m.inbox.add("FF-047", attnQuestion, "review ready")
	m.setTab(TabInbox)

	// u on the non-budget item (index 1) is a no-op.
	m.inboxSel = 1
	m.inboxKey("u")
	if m.inbox.len() != 2 {
		t.Fatalf("u on a non-budget item acted: len = %d, want 2", m.inbox.len())
	}

	// u on the budget item tops it up, which clears it (topUpBudget
	// removes it immediately rather than waiting on the engine round trip).
	m.inboxSel = 0
	m.inboxKey("u")
	if m.inbox.len() != 1 {
		t.Fatalf("u on the budget item did not clear it: len = %d", m.inbox.len())
	}
	if got := m.inbox.list()[0].Session; got != "FF-047" {
		t.Fatalf("wrong item survived top-up: %s", got)
	}
}

func TestInboxTabBindingsAnswerHelp(t *testing.T) {
	m := populatedShell(100, 30)
	m.inbox.add("FD-044", attnQuestion, "review ready")
	m.setTab(TabInbox)
	name, bs := m.activeSurface()
	if name != "inbox" {
		t.Fatalf("active surface = %q, want inbox", name)
	}
	assertLabel(t, bs, "enter", "go")
	assertLabel(t, bs, "x", "dismiss")
	assertLabel(t, bs, "tab", "next tab")
}
