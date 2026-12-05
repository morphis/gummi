package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/state"
)

// A finished card used to say nothing at all: stageActions returned early
// for it, so the one surface holding the
// commit, the branch's fate and the cost showed none of them. These tests
// pin the three halves of the fix — the answer set, the paragraph, and
// the decision that carries both.

// doneAt reads the LAST done edge: a card can be closed, adopted back and
// closed again, and the date on screen is the current ending's.
func TestDoneAtTakesTheLatestClosing(t *testing.T) {
	first := time.Date(2026, 9, 1, 10, 0, 0, 0, time.UTC)
	last := time.Date(2026, 9, 16, 13, 2, 0, 0, time.UTC)
	hist := []state.TransitionRecord{
		{From: domain.StageVerify, To: domain.StageDone, At: first},
		{From: domain.StageDone, To: domain.StageVerify, At: first.Add(time.Hour)},
		{From: domain.StageVerify, To: domain.StageDone, At: last},
	}
	if got := doneAt(hist); !got.Equal(last) {
		t.Fatalf("doneAt = %v, want the latest closing %v", got, last)
	}
	if got := doneAt(nil); !got.IsZero() {
		t.Fatalf("no history, no date: %v", got)
	}
}

// The decision is what puts the paragraph and the answers on the page at
// all. A closed card used to be excluded from it by name.
func TestClosedCardRaisesItsOwnDecision(t *testing.T) {
	m := attachedBoard(t, 120, 34)
	row := m.rows[m.sel]
	row.F.Stage = domain.StageDone
	row.F.LandedSHA = "9f2c1ab4d5e6f7a8b9c0"
	row.HasWorktree = true

	d := m.openDecision(row)
	if d == nil {
		t.Fatal("a closed card raises no decision — its page is blank again")
	}
	if d.kind != decisionClosed {
		t.Fatalf("decision kind = %q, want closed", d.kind)
	}
	if !strings.Contains(d.question, "landed") {
		t.Fatalf("the head states the ending: %q", d.question)
	}
}

// plainClaims flattens a paragraph to one string for assertion.
func plainClaims(cs []string) string {
	return strings.Join(cs, " ")
}
