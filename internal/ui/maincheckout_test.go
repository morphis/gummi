package ui

import (
	"slices"
	"strings"
	"testing"

	"github.com/morphis/gummi/internal/domain"
)

func mainCheckoutRow(num int, title string) featureRow {
	f := freeformRow(num, title, false).F
	f.MainCheckout = true
	return featureRow{F: f}
}

// TestAMainCheckoutSessionsMenu: the action inventory matches the answer
// set — close is in it (the work it keeps is loose in the checkout), and
// the branch verbs a card without a branch cannot run are out.
func TestAMainCheckoutSessionsMenu(t *testing.T) {
	r := mainCheckoutRow(13, "tidy the parser")
	in := nextInput{stage: domain.StageOpen, kind: domain.KindFreeform, mainCheckout: true}

	ids := actionIDs(cardActionsFor(in, r))
	if !slices.Contains(ids, "close") {
		t.Errorf("no close in %v — the ending that keeps the work is the one such a card has", ids)
	}
	for _, absent := range []string{"merge", "rebase", "squash"} {
		if slices.Contains(ids, absent) {
			t.Errorf("%s in %v — the card holds no branch", absent, ids)
		}
	}
}

// TestAMainCheckoutKeysMatchTheMenu: the board's verb guard and the action
// inventory must not diverge (cardActionsFor's own warning) — the diff and
// the hand-off pass for a main-checkout session, and every branch verb is
// refused with the reason that is true rather than "when you approve the
// spec", which never will be.
func TestAMainCheckoutKeysMatchTheMenu(t *testing.T) {
	r := mainCheckoutRow(15, "drop the leaked pty fd")
	for _, verb := range []string{"diff", "hand-off"} {
		if n := branchVerbRefusal(r, verb); n != nil {
			t.Errorf("%s refused for a main-checkout session: %q", verb, n.text)
		}
	}
	for _, verb := range []string{"merge", "squash", "rebase", "cleanup"} {
		n := branchVerbRefusal(r, verb)
		if n == nil {
			t.Errorf("%s went through for a main-checkout session", verb)
		} else if !strings.Contains(n.text, "main checkout") {
			t.Errorf("the %s refusal does not say why: %q", verb, n.text)
		}
	}
	if n := branchVerbRefusal(r, "attach"); n == nil {
		t.Error("attach went through for a main-checkout session")
	}
}
