package engine

import (
	"context"
	"fmt"

	"github.com/morphis/gummi/internal/domain"
)

// capHeadroom sets the enforced cap this fraction below the stage budget,
// so the soft stop (the in-flight response completes) can overrun without
// exceeding the budget (DESIGN §5.1 layer 1).
const capHeadroom = 0.90

// sessionBudget returns the credit budget for a card's current session:
// what's left of its envelope (layer 3), or the flat config value for a
// feature without one (layer 1/2 behavior). Every stage draws from the
// same envelope — there are no per-stage allocations. Review and verify
// are guaranteed by the workflow (they can never be skipped), not by a
// protected budget share: a drained envelope defers them behind the
// top-up gate.
//
// A positive envelope-derived budget is floored at one agent turn:
// enforcement runs between turns (a turn is a whole agentic loop), so a
// smaller cap cannot be held anyway — the turn overshoots it either way.
// Exhaustion semantics are unchanged: an envelope with nothing left
// still returns 0 and gates.
func (e *Engine) sessionBudget(f domain.Feature, creditRate float64) float64 {
	if f.Budget.Envelope > 0 {
		cur := e.currentFeature(f)
		spent := cur.Spend.CreditEquivalentAt(creditRate)
		if cur.Home {
			// an agent's sessions hold their envelopes out of its own
			spent += e.childrenHeld(context.Background(), cur.ID)
		}
		b := cur.Budget.Remaining(spent)
		if reserve := e.turnReserve(); b > 0 && b < reserve {
			b = reserve
		}
		return b
	}
	return e.cfg.StageBudget
}

// turnReserve is the one-turn credit reserve stage caps are floored at.
func (e *Engine) turnReserve() float64 {
	if e.cfg.TurnReserve > 0 {
		return e.cfg.TurnReserve
	}
	return domain.TurnReserveCredits
}

// currentFeature returns the store's authoritative row for a feature —
// its running spend total (updated on every usage event) and its
// current envelope (a top-up may have raised it) — so the budget math
// sees spend from prior stages. Falls back to the caller's copy without
// a store.
func (e *Engine) currentFeature(f domain.Feature) domain.Feature {
	if e.cfg.Store != nil {
		if cur, err := e.cfg.Store.GetFeature(context.Background(), f.ID); err == nil {
			return cur
		}
	}
	return f
}

// seedCardSpend stamps a spawning session with the card's spend as the
// store holds it right now, priced at the session's own adapter rate —
// the same figure sessionBudget just subtracted from the envelope. From
// here recordUsage moves it by each booked sample, so a render path has
// the store's running total without a read of its own (Session.cardSpent).
func (e *Engine) seedCardSpend(s *Session) {
	s.seedCardSpent(e.currentFeature(s.Feature).Spend.CreditEquivalentAt(s.rate()))
}

// backendCap is the credit cap a freeform card's backend enforces itself:
// a stop the backend makes ends the turn where it stands. A step's card
// gets none — its session's pool is held across the run's steps by
// checkRunPool, which pauses the run and carries the step on after a
// top-up, where a backend's stop would end the step on a cut-off reply.
func backendCap(f domain.Feature, budget float64) float64 {
	if f.IsChild() {
		return 0
	}
	return budget * capHeadroom
}

// budgetHintStep is the budget instruction for a workflow step. It names
// no figure: a step cannot top its pool up or spend it any better for
// knowing it, and a figure shown is one a model rations against and
// argues about instead of working.
const budgetHintStep = `Money is not yours to manage in this step. gummi holds the session's
budget across the whole run: if it runs out, the run pauses for the person
to top it up and you carry on where you were. Do not estimate your spend,
ration your work, cut the task short or report on budget: do the whole
task your brief sets. Work efficiently: prefer targeted reads over broad
exploration, batch related edits, and avoid speculative refactors.`

// budgetHintFreeform is the budget instruction for a freeform card's
// session. It is a third variant beside budgetHint and
// budgetHintReadMostly for one concrete reason: both of those tell the
// model to write a checkpoint "into the spec's progress section", and a
// freeform card has no spec. It also has no nudges — gummi stops the turn
// itself when the envelope runs out (exhaustFreeform) and the person tops
// it up — so the model is told the figure and that it is not its to judge.
func budgetHintFreeform(budget float64) string {
	return fmt.Sprintf(`This card has %s of budget left. gummi meters what you
spend and stops the turn itself if it runs out; the person then decides
whether to top it up. You cannot see your own spend, so do not estimate it,
ration your work against it, or stop early on a guess about it. Work
efficiently: prefer targeted reads over broad exploration, batch related
edits, and avoid speculative refactors. Whatever the worktree holds when a
turn ends is what the next turn starts from.`, domain.FormatDollars(budget))
}
