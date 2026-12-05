package ui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/exp/golden"

	"github.com/morphis/gummi/internal/domain"
)

// TestThreadNarrowDecisionGolden is the 36×9 frame — the width the design
// says the thread is actually driven at, and one no golden covered. What
// must survive here is the session's identity, the question, the highlighted
// answer and the line to type on; what yields is the crumb, the composer's
// blank row, and the body.
func TestThreadNarrowDecisionGolden(t *testing.T) {
	m := askWorkspace(t)
	model, _ := m.Update(tea.WindowSizeMsg{Width: 36, Height: 9})
	m = model.(*Shell)
	golden.RequireEqual(t, []byte(m.View().Content))
}

// TestNarrowKeepsTheQuestionWhole: at 36 columns the question moves onto
// its own row rather than being truncated to keep the title company. A
// control whose question you cannot read is not one you can answer, and
// the design's own rule for this width is that the question never yields.
func TestNarrowKeepsTheQuestionWhole(t *testing.T) {
	m := populatedShell(36, 9)
	m.rows[1] = freeformRow(42, "dark mode", true)
	m.sel = 1
	m.inbox.add(m.rows[1].F.ID, attnBudget, budgetAttentionText(domain.StageOpen, false))
	m.openSession()
	view := ansi.Strip(m.View().Content)
	// the question wraps onto its own rows rather than being cut short, so
	// it is checked in the pieces the wrap leaves — the point is that none
	// of it was dropped, not which column it broke at
	for _, part := range []string{"This session has spent its"} {
		if !strings.Contains(view, part) {
			t.Errorf("the question lost %q at 36 columns:\n%s", part, view)
		}
	}
	if strings.Contains(view, "spent i…") {
		t.Errorf("the question was truncated rather than wrapped:\n%s", view)
	}
	// the crumb yields so the session's identity can stay. Matched on the
	// crumb's own "N of M" counter rather than on "esc backlog": the
	// status bar carries that same phrase as a key hint, and at this width
	// it now survives where it used to be shed — so the looser match
	// stopped distinguishing the crumb from the bar.
	if strings.Contains(view, "1 of 1") {
		t.Errorf("the crumb held its row on a nine-row terminal:\n%s", view)
	}
	if !strings.Contains(view, "#42") {
		t.Errorf("the session's own identity is missing at 36×9:\n%s", view)
	}
}

// TestWideKeepsTheQuestionBesideTheTitle: the wrap is a narrow-terminal
// measure only — at the widths a decision is normally read at, the title
// and its question share one row exactly as before.
func TestWideKeepsTheQuestionBesideTheTitle(t *testing.T) {
	s := m0Styles()
	head := pickerHead(s, "gummi", "review is ready for your decision.", 100)
	if len(head) != 1 {
		t.Fatalf("wide head = %q, want the title and question on one row", head)
	}
	narrow := pickerHead(s, "gummi", "review is ready for your decision.", 30)
	if len(narrow) < 2 {
		t.Fatalf("narrow head = %q, want the question on its own row", narrow)
	}
	if len(narrow) > pickerQuestionLines+1 {
		t.Errorf("narrow head ran to %d rows, want the title plus at most %d", len(narrow), pickerQuestionLines)
	}
}

// TestCardPageChromeYieldsInOrder pins the page's row arithmetic, which
// every added decoration has had to extend: the crumb, the row above it,
// the row under the composer. Two properties matter more than the exact
// thresholds, and neither is obvious by reading the conditions.
//
// It must be monotonic — a taller terminal can never give the thread
// fewer rows than a shorter one, which is the bug shape a new threshold
// introduces most easily. And the chrome must fit inside the page it is
// measured against, since threadSize hands the remainder to the render
// and a clamp measured against a different budget pages to the wrong
// place (the reason threadRender takes the real height even when
// measuring).
func TestSessionPageChromeYieldsInOrder(t *testing.T) {
	prev := -1
	for h := range 60 {
		crumb, blank := sessionPageChrome(h)
		if crumb < 0 || crumb > 2 || blank < 0 || blank > 1 {
			t.Fatalf("h=%d: crumb=%d blank=%d, outside the rows either can take", h, crumb, blank)
		}
		thread := h - crumb - blank
		if thread < 0 {
			t.Fatalf("h=%d: chrome took %d rows the page does not have", h, crumb+blank)
		}
		if thread < prev {
			t.Errorf("h=%d gives the thread %d rows, fewer than h=%d's %d", h, thread, h-1, prev)
		}
		prev = thread
	}

	// the frame the design says the thread is driven at spends nothing on
	// chrome: at 36×9 the page gets seven rows and keeps all of them
	if crumb, blank := sessionPageChrome(9 - 2); crumb != 0 || blank != 0 {
		t.Errorf("the 36×9 page spent rows on chrome: crumb=%d blank=%d", crumb, blank)
	}
}

// TestTypeLineDoesNotReturnBelowWhereItYielded is BG-050: composeThread
// used to cut the head to a raw prefix once it overflowed its budget, and
// that prefix cut could land between the two blanks sep switches on
// together — sacrificing the head's second row to pay for rows that carry
// no content at all. Shrinking further then dropped sep back to zero, the
// head's own budget shrank back under it, and the row reappeared below
// the height it had just yielded at. Chrome must shed monotonically: once
// a height drops the type line, every shorter height must keep it dropped.
func TestTypeLineDoesNotReturnBelowWhereItYielded(t *testing.T) {
	m := askWorkspace(t)
	dropped := -1
	for h := 20; h >= 8; h-- {
		model, _ := m.Update(tea.WindowSizeMsg{Width: 140, Height: h})
		m = model.(*Shell)
		present := false
		for _, l := range strings.Split(ansi.Strip(m.View().Content), "\n") {
			if strings.TrimSpace(l) == "session" {
				present = true
			}
		}
		if !present {
			if dropped < 0 {
				dropped = h
			}
			continue
		}
		if dropped >= 0 {
			t.Fatalf("h=%d: type line reappeared after being dropped at h=%d", h, dropped)
		}
	}
}
