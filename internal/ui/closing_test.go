package ui

import (
	"strings"
	"testing"

	"github.com/morphis/gummi/internal/domain"
)

// A finished session used to say nothing at all: stageActions returned early
// for it, so the one surface holding the
// commit, the branch's fate and the cost showed none of them. These tests
// pin the three halves of the fix — the answer set, the paragraph, and
// the decision that carries both.

// The decision is what puts the paragraph and the answers on the page at
// all. A closed session used to be excluded from it by name.
func TestClosedSessionRaisesItsOwnDecision(t *testing.T) {
	m := attachedWorkspace(t, 120, 34)
	row := m.rows[m.sel]
	row.F.Stage = domain.StageDone
	row.F.LandedSHA = "9f2c1ab4d5e6f7a8b9c0"

	d := m.openDecision(row)
	if d == nil {
		t.Fatal("a closed session raises no decision — its page is blank again")
	}
	if d.kind != decisionClosed {
		t.Fatalf("decision kind = %q, want closed", d.kind)
	}
	if !strings.Contains(d.question, "landed") {
		t.Fatalf("the head states the ending: %q", d.question)
	}
}
