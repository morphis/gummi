package ui

import (
	"strings"
	"testing"

	"github.com/morphis/gummi/internal/domain"
)

// TestBG082BoardCountsResearchCards is BG-082's regression test.
//
// boardCounts walks domain.SuperStates and appends formatCount for every
// super-state holding a session. formatCount named four of the five and
// returned "" for the research super-state, and the caller appended that
// empty string, so strings.Join rendered the missing count as a separator
// with nothing between it: "1 todo · 2 active ·  · 1 in review". The
// summary was the only surface refusing to count a session the workspace itself
// listed — and the shape of that refusal was stray punctuation rather
// than a visible absence.
//
// Research is no longer a super-state of its own — one graph means a
// research session is at the same stages every other session is, and counts as
// active like them — so what is asserted here is the surviving half: every
// session lands in some count, and no super-state can put a hole in the bar
// even if its wording is missing.
func TestBG082WorkspaceCountsResearchSessions(t *testing.T) {
	m := populatedShell(140, 40)
	ws, store := uiRepo(t)
	m.Attach(store, ws)

	todo := mkSession(t, store, 1, "a backlog session", domain.StageTodo)
	impl := mkSession(t, store, 2, "a session being built", domain.StageImplement)
	inv := mkSession(t, store, 3, "a topic being investigated", domain.StagePlan)
	inv.Kind = domain.KindResearch
	shape := mkSession(t, store, 4, "a topic being shaped", domain.StagePlan)
	shape.Kind = domain.KindResearch
	m.rows = []sessionRow{{F: todo}, {F: impl}, {F: inv}, {F: shape}}

	got := m.workspaceCounts()

	// the two research sessions are at a work stage like any other session, so
	// they count as active alongside the one being built.
	if !strings.Contains(got, "3 active") {
		t.Errorf("the workspace summary does not count the two research sessions: %q", got)
	}
	// the dangling separator is the visible symptom, and it must not come
	// back by any route: no empty segment between two separators, and none
	// trailing off either end.
	if strings.Contains(got, "·  ·") {
		t.Errorf("the workspace summary renders an empty segment between separators: %q", got)
	}
	for _, seg := range strings.Split(got, " · ") {
		if strings.TrimSpace(seg) == "" {
			t.Errorf("the workspace summary has an empty segment: %q", got)
		}
	}
	// the counts the bar already carried are unchanged
	for _, want := range []string{"1 todo", "3 active"} {
		if !strings.Contains(got, want) {
			t.Errorf("the workspace summary lost %q: %q", want, got)
		}
	}
}

// TestBG082EverySuperStateIsNamed guards the root cause rather than the
// symptom: formatCount is the only thing standing between a super-state
// and a hole in the status bar, so every member of domain.SuperStates
// must have a wording. A new kanban group added without one would
// otherwise reintroduce BG-082 silently.
func TestBG082EverySuperStateIsNamed(t *testing.T) {
	for _, super := range domain.SuperStates {
		if got := formatCount(super, 1); got == "" {
			t.Errorf("super-state %q has no wording in formatCount, so the workspace summary cannot count it", super)
		}
	}
}
