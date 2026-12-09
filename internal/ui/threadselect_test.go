package ui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// screenPos finds the first screen cell of needle in a rendered view.
func screenPos(t *testing.T, view, needle string) (x, y int) {
	t.Helper()
	for y, l := range strings.Split(ansi.Strip(view), "\n") {
		if i := strings.Index(l, needle); i >= 0 {
			return ansi.StringWidth(l[:i]), y
		}
	}
	t.Fatalf("%q not on screen:\n%s", needle, ansi.Strip(view))
	return 0, 0
}

func TestThreadDragSelectCopiesThreadTextOnly(t *testing.T) {
	m := findWorkspace(t)
	view := m.threadView(100, 40)
	x0, y0 := screenPos(t, view, "Here is the plan")
	x1, y1 := screenPos(t, view, "return 1")

	m.Update(tea.MouseClickMsg{X: x0, Y: y0, Button: tea.MouseLeft})
	m.Update(tea.MouseMotionMsg{X: x1 + 3, Y: y1, Button: tea.MouseLeft})
	view = m.threadView(100, 40)
	if !strings.Contains(view, "\x1b[7m") {
		t.Fatal("selection is not highlighted")
	}
	_, cmd := m.Update(tea.MouseReleaseMsg{X: x1 + 3, Y: y1, Button: tea.MouseLeft})
	got := clipText(t, cmd)
	want := "Here is the plan for the needle.\n\nfunc needle() int {\n    retu" // tabs render as spaces; the drag ends on the "u"
	if got != want {
		t.Fatalf("clipboard = %q", got)
	}
	if strings.Contains(got, "▎") || strings.Contains(got, "│") {
		t.Fatalf("decoration leaked into clipboard: %q", got)
	}
	if !strings.Contains(got, "func needle() int {") {
		t.Fatalf("code row missing: %q", got)
	}

	// any key drops the highlight
	m = press(t, m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.tsel.shown {
		t.Fatal("key press should clear the selection")
	}
}

func TestThreadClickWithoutDragDoesNotCopy(t *testing.T) {
	m := findWorkspace(t)
	view := m.threadView(100, 40)
	x, y := screenPos(t, view, "Here is the plan")
	m.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	_, cmd := m.Update(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
	if cmd != nil {
		t.Fatalf("a plain click should not copy: %v", cmd())
	}
	if m.tsel.shown || m.tsel.active {
		t.Fatal("a plain click should leave no selection")
	}
}

func TestSelectionTextJoinsWrappedRows(t *testing.T) {
	plain := []string{
		"◆ Agent",
		"  The quick brown fox jumps over",
		"  the lazy dog.",
		"",
		"  - first item",
		"  - second item",
		"  │ code line",
		"  │   indented",
	}
	// width 32: row 1 is 33 cells wide with "the" → it wrapped
	got := selectionText(plain, 1, 0, 7, 99, 34)
	want := "The quick brown fox jumps over the lazy dog.\n\n- first item\n- second item\ncode line\n  indented"
	if got != want {
		t.Fatalf("got %q\nwant %q", got, want)
	}
	// a partial first row keeps its text from the press column
	if got := selectionText(plain, 1, 12, 1, 20, 34); got != "brown fox" {
		t.Fatalf("partial = %q", got)
	}
}
