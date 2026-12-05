package ui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/morphis/gummi/internal/ui/theme"
)

// bandBG is the SGR the focused selection band opens with — the thing a
// row is looked up by when a test asks "is this row banded?".
func bandBG(t *testing.T, s *theme.Styles, focused bool) string {
	t.Helper()
	// Band on an empty row is exactly the band's opening sequence plus a
	// reset, which is the cheapest honest way to get it without exporting
	// the color slot.
	return strings.TrimSuffix(s.Band("", 0, focused), ansi.ResetStyle)
}

// bandedRows returns the rendered lines carrying the given band.
func bandedRows(view, bg string) []string {
	var out []string
	for _, l := range strings.Split(view, "\n") {
		if strings.Contains(l, bg) {
			out = append(out, l)
		}
	}
	return out
}

// TestSelectedCardWearsFocusedBand: the selection is a full-width bar, not
// a lone ▸ — the complaint that started this was that the marker alone is
// too small to track with the arrow keys.
func TestSelectedSessionWearsFocusedBand(t *testing.T) {
	m := populatedShell(120, 34)
	s := m.styles
	view := m.backlogView(36, 34)

	rows := bandedRows(view, bandBG(t, s, true))
	if len(rows) != 1 {
		t.Fatalf("want exactly one banded row on the workspace, got %d", len(rows))
	}
	if !strings.Contains(ansi.Strip(rows[0]), "dark mode") {
		t.Fatalf("banded row is not the selected session: %q", ansi.Strip(rows[0]))
	}
	if w := ansi.StringWidth(rows[0]); w != 36 {
		t.Fatalf("banded row width = %d, want the full column (36)", w)
	}
	// the unselected sessions carry no band at all.
	if got := len(bandedRows(view, bandBG(t, s, false))); got != 0 {
		t.Fatalf("focused workspace painted %d unfocused bands, want 0", got)
	}
}

// TestActionListBandFollowsFocus: the right pane tells the same story the
// left one does — banded either way, bright only when it owns the keys.
func TestActionListBandFollowsFocus(t *testing.T) {
	m := populatedShell(120, 34)
	s := m.styles
	l := m.sessionActions()
	if l.Len() == 0 {
		t.Fatal("fixture session offers no actions")
	}

	focused := l.View(s, 60, 0, true)
	if got := len(bandedRows(focused, bandBG(t, s, true))); got != 1 {
		t.Errorf("focused action list painted %d bright bands, want 1", got)
	}
	blurred := l.View(s, 60, 0, false)
	if got := len(bandedRows(blurred, bandBG(t, s, false))); got != 1 {
		t.Errorf("unfocused action list painted %d dim bands, want 1", got)
	}
	if got := len(bandedRows(blurred, bandBG(t, s, true))); got != 0 {
		t.Errorf("unfocused action list painted %d bright bands, want 0", got)
	}
}

// TestFocusedFormFieldWearsTheBand: the creation dialogs move between
// stacked fields with the same arrow keys, and had the same problem.
func TestFocusedFormFieldWearsTheBand(t *testing.T) {
	s := theme.New(theme.GummiDark())
	bg := bandBG(t, s, true)
	if !strings.Contains(fieldRow(s, true, "full workflow"), bg) {
		t.Error("the focused field row is not banded")
	}
	if strings.Contains(fieldRow(s, false, "full workflow"), bg) {
		t.Error("an unfocused field row is banded")
	}
}

// TestDangerButtonFocusIsAFill covers the dialog half of the same
// complaint end to end: tabbing onto a red button has to change how it
// looks.
func TestDangerButtonFocusIsAFill(t *testing.T) {
	s := theme.New(theme.GummiLight())
	d := &confirmDialog{question: "Delete FD-042?", confirmLabel: "Delete"}
	before := d.View(s, 80, 24)
	d.HandleKey(tea.KeyPressMsg{Code: tea.KeyRight}) // Cancel → Delete
	after := d.View(s, 80, 24)
	if before == after {
		t.Fatal("moving onto the destructive button changed nothing on screen")
	}
	if !strings.Contains(after, s.ButtonDangerFocus.Render("[ Delete ]")) {
		t.Errorf("focused destructive button is not filled: %q", after)
	}
}
