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

// sessionBudget returns the credit budget for a session's current session:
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
func (e *Engine) sessionBudget(f domain.Session, creditRate float64) float64 {
	ctx := context.Background()
	root := e.rootSession(ctx, f)
	if root.Budget.Envelope > 0 {
		cur := e.currentSession(root)
		spent := cur.Spend.CreditEquivalentAt(creditRate)
		// all descendants share the root session's envelope
		spent += e.descendantsSpent(ctx, cur.ID)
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
func (e *Engine) currentSession(f domain.Session) domain.Session {
	if e.cfg.Store != nil {
		if cur, err := e.cfg.Store.GetSession(context.Background(), f.ID); err == nil {
			return cur
		}
	}
	return f
}

// seedSessionSpend stamps a spawning session with the session's spend as the
// store holds it right now. Booked rows already hold credit-equivalent spend;
// legacy raw rows retain their old token fallback. From here recordUsage moves
// the booked total by each new sample, so a render path has the store's running
// total without a read of its own (Session.cardSpent).
func (e *Engine) seedSessionSpend(s *Conversation) {
	s.seedSessionSpent(e.currentSession(s.Session).Spend.CreditEquivalentAt(s.rate()))
}

// backendCap is the credit cap a freeform session's backend enforces itself:
// a stop the backend makes ends the turn where it stands. A step's session
// gets none — its session's pool is held across the run's steps by
// checkRunPool, which pauses the run and carries the step on after a
// top-up, where a backend's stop would end the step on a cut-off reply.
func backendCap(f domain.Session, budget float64) float64 {
	if f.IsChild() {
		return 0
	}
	return budget * capHeadroom
}

// budgetHintFreeform is the budget instruction for a freeform session's
// session. It is a third variant beside budgetHint and
// budgetHintReadMostly for one concrete reason: both of those tell the
// model to write a checkpoint "into the spec's progress section", and a
// freeform session has no spec. It also has no nudges — gummi stops the turn
// itself when the envelope runs out (exhaustFreeform) and the person tops
// it up — so the model is told the figure and that it is not its to judge.
func budgetHintFreeform(budget float64) string {
	return fmt.Sprintf(`This session has %s of budget left. gummi meters what you
spend and stops the turn itself if it runs out; the person then decides
whether to top it up. You cannot see your own spend, so do not estimate it,
ration your work against it, or stop early on a guess about it. Work
efficiently: prefer targeted reads over broad exploration, batch related
edits, and avoid speculative refactors. Whatever the workspace holds when a
turn ends is what the next turn starts from.`, domain.FormatDollars(budget))
}
