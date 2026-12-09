package ui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/ui/theme"
)

func TestOpenNewSessionStartsInlineDraftThread(t *testing.T) {
	m := attachedWorkspace(t, 140, 38)
	m.OpenNewSession()
	if !m.draftActive || m.Overlay.HasDialogs() {
		t.Fatalf("expected inline draft without modal: draft=%v dialogs=%v", m.draftActive, m.Overlay.HasDialogs())
	}
	if !m.threadInput.Focused() {
		t.Fatal("draft composer should be focused immediately")
	}
	out := ansi.Strip(m.View().Content)
	for _, want := range []string{"+ New session", "What should we work on?", "Fix a failing test", "Spend this week"} {
		if !strings.Contains(out, want) {
			t.Errorf("draft split view missing %q:\n%s", want, out)
		}
	}

	// Typing updates the draft header title live.
	m = typeString(t, m, "Investigate flaky test")
	out = ansi.Strip(m.View().Content)
	if !strings.Contains(out, "Investigate flaky test") {
		t.Errorf("draft header did not retitle live:\n%s", out)
	}

	// alt+b opens the Budget dialog for the draft.
	m = press(t, m, tea.KeyPressMsg{Code: 'b', Mod: tea.ModAlt})
	if !m.Overlay.Contains("envelope") {
		t.Fatal("alt+b did not open draft budget dialog")
	}
	m = press(t, m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.Overlay.HasDialogs() {
		t.Fatal("esc did not close budget dialog")
	}
}

func TestPriorityRailOrdersNeedsYouFirst(t *testing.T) {
	m := populatedShell(140, 38)
	// Mark the 3rd open session as Needs You.
	targetID := m.rows[2].F.ID
	m.inbox.add(targetID, attnQuestion, "asks: Where should Farewell live?")
	m.openSession()

	order := m.displayOrder()
	if len(order) == 0 || m.rows[order[0]].F.ID != targetID {
		t.Fatalf("expected Needs-You session %s first, got order %v", targetID, order)
	}
	out := ansi.Strip(m.View().Content)
	for _, want := range []string{"NEEDS YOU", "Asks: Where should Farewel", "1 needs you"} {
		if !strings.Contains(out, want) {
			t.Errorf("priority view missing %q:\n%s", want, out)
		}
	}
}

func TestCommandPaletteFocusModeAndThemeSwitch(t *testing.T) {
	m := attachedWorkspace(t, 140, 38)
	m.openSession()

	// ctrl+k opens Command Palette even while composer is focused.
	m = press(t, m, tea.KeyPressMsg{Code: 'k', Mod: tea.ModCtrl})
	if !m.Overlay.Contains("palette") {
		t.Fatal("ctrl+k did not open Command Palette")
	}
	out := ansi.Strip(m.View().Content)
	// the list window is 18 rows, so the session's own entries (search/copy
	// included) fill it; the WORKSPACE section is checked through a filter.
	if !strings.Contains(out, "Command Palette") || !strings.Contains(out, "Search conversation") {
		t.Errorf("palette view incomplete:\n%s", out)
	}
	m = press(t, m, tea.KeyPressMsg{Code: tea.KeyEscape})
	m.openPalette("focus")
	if out := ansi.Strip(m.View().Content); !strings.Contains(out, "WORKSPACE") {
		t.Errorf("filtered palette lacks WORKSPACE:\n%s", out)
	}
	m = press(t, m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.Overlay.HasDialogs() {
		t.Fatal("esc did not close Command Palette")
	}

	// alt+[ toggles Focus Mode (hides rail).
	m = press(t, m, tea.KeyPressMsg{Code: '[', Mod: tea.ModAlt})
	if !m.focusMode || m.railVisible() {
		t.Fatalf("alt+[ did not enter Focus Mode: focusMode=%v railVisible=%v", m.focusMode, m.railVisible())
	}
	m = press(t, m, tea.KeyPressMsg{Code: '[', Mod: tea.ModAlt})
	if m.focusMode || !m.railVisible() {
		t.Fatalf("alt+[ did not restore rail: focusMode=%v railVisible=%v", m.focusMode, m.railVisible())
	}

	// Theme switching updates styles cleanly.
	before := m.styles.Theme.Name
	m.cycleTheme()
	if m.styles.Theme.Name == before {
		t.Fatalf("cycleTheme did not change theme from %s", before)
	}
}

func TestSpendOverlayOpensAndSwitchesWindows(t *testing.T) {
	m := attachedWorkspace(t, 140, 38)
	m.rows[0].F.Budget.Envelope = 2000
	m.rows[0].F.Spend = domain.Spend{Credits: 1840}

	m = press(t, m, tea.KeyPressMsg{Code: 'S', Text: "S"})
	if !m.Overlay.Contains("spend") {
		t.Fatal("S did not open Spend overlay")
	}
	out := ansi.Strip(m.View().Content)
	if !strings.Contains(out, "Workspace Spend") || !strings.Contains(out, "NEAR BUDGET") {
		t.Errorf("spend overlay missing expected content:\n%s", out)
	}
	m = press(t, m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.Overlay.HasDialogs() {
		t.Fatal("esc did not close Spend overlay")
	}
}

func TestCompactTerminalStartsInSessionsOverview(t *testing.T) {
	// Compact terminal (<100 cols) with sessions: starts in overview, not draft.
	m := attachedWorkspace(t, 0, 0)
	m.OpenNewSession()
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	if m.draftActive || m.sessionOpen || m.threadInput.Focused() {
		t.Fatalf("compact startup should enter sessions overview: draft=%v open=%v focused=%v",
			m.draftActive, m.sessionOpen, m.threadInput.Focused())
	}
	r := freeformRow(1, "Fix login race", true)
	m.Update(rowsMsg{rows: []sessionRow{r}})
	if m.draftActive {
		t.Fatal("compact startup should remain in sessions overview when sessions exist")
	}
	out := ansi.Strip(m.View().Content)
	if !strings.Contains(out, "Fix login race") {
		t.Errorf("compact overview missing session row:\n%s", out)
	}

	// Pressing 'n' on a compact terminal opens the new-session draft cleanly.
	m = press(t, m, tea.KeyPressMsg{Code: 'n', Text: "n"})
	if !m.draftActive || !m.threadInput.Focused() {
		t.Fatalf("pressing n on compact overview did not open draft: draft=%v focused=%v",
			m.draftActive, m.threadInput.Focused())
	}

	// Compact terminal with 0 sessions falls back to focused draft once loaded.
	th, _ := theme.ByName("dark")
	mEmpty := NewShell(th, "test")
	mEmpty.OpenNewSession()
	mEmpty.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	mEmpty.Update(rowsMsg{rows: nil})
	if !mEmpty.draftActive || !mEmpty.threadInput.Focused() {
		t.Fatalf("empty compact workspace should fall back to focused draft: draft=%v focused=%v",
			mEmpty.draftActive, mEmpty.threadInput.Focused())
	}

	// Wide terminal (>=100 cols) keeps starting in inline draft beside the rail.
	mWide := NewShell(th, "test")
	mWide.OpenNewSession()
	mWide.Update(tea.WindowSizeMsg{Width: 120, Height: 34})
	if !mWide.draftActive || !mWide.threadInput.Focused() {
		t.Fatalf("wide startup should stay in inline draft: draft=%v focused=%v",
			mWide.draftActive, mWide.threadInput.Focused())
	}
}
