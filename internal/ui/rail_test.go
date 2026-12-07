package ui

import (
	"strings"
	"testing"
)

// TestTheRailStandsBesideAnOpenPage: the session rail is drawn beside a
// session page and a draft on a terminal wide enough for both, and nowhere
// else — not beside the workspace list, which is the same list full width,
// and not on a terminal too narrow to spare the column.
func TestTheRailStandsBesideAnOpenPage(t *testing.T) {
	m := populatedShell(120, 34)
	if strings.Contains(m.View().Content, "Spend this week") {
		t.Error("the workspace list should not have a rail beside it")
	}
	m.openSession()
	if !strings.Contains(m.View().Content, "Spend this week") {
		t.Error("an open session page should have the rail beside it")
	}

	narrow := populatedShell(80, 24)
	narrow.openSession()
	if strings.Contains(narrow.View().Content, "Spend this week") {
		t.Error("an 80-column terminal has no room for the rail")
	}
}

// TestTheRailFollowsTheSelection: stepping to the next session moves the
// rail's band with it — the rail has no cursor of its own.
func TestTheRailFollowsTheSelection(t *testing.T) {
	m := populatedShell(120, 34)
	m.openSession()
	before := m.railView(railWidth, 30)
	m.stepSession(1)
	if after := m.railView(railWidth, 30); after == before {
		t.Error("stepping sessions should move the rail's selection")
	}
}
