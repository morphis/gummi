package ui

// Formatting helpers shared by every surface that shows what a session cost
// or what its session is doing: the workspace row, the thread, the chat pane
// and the envelope dialog. They hold no layout of their own.

import (
	"fmt"
	"strings"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/engine"
)

// sessionMeta is the who-is-running line under the activity header:
// backend · model · provider · running spend · context occupancy, each
// shown once known. The context window appears only once the agent
// reports any occupancy — a fraction of the limit when one is known.
func sessionMeta(snap engine.Snapshot) string {
	var parts []string
	if snap.AgentName != "" {
		parts = append(parts, snap.AgentName)
	}
	if m := runModel(snap); m != "" {
		parts = append(parts, m)
	}
	if sp := spendSummary(snap); sp != "" {
		parts = append(parts, sp)
	}
	if c := snap.Context; c.Tokens > 0 {
		ctx := humanTokens(c.Tokens) + " ctx"
		if c.Limit > 0 {
			ctx = fmt.Sprintf("%s/%s ctx (%d%%)", humanTokens(c.Tokens), humanTokens(c.Limit), c.Tokens*100/c.Limit)
		}
		parts = append(parts, ctx)
	}
	return strings.Join(parts, " · ")
}

// humanTokens renders a token count compactly: 1234 → "1.2k", 2e6 → "2M".
func humanTokens(n int64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 1_000:
		return fmt.Sprintf("%.1fk", float64(n)/1e3)
	default:
		return fmt.Sprintf("%d", n)
	}
}

// runModel prefers the model the agent reported in usage events over the
// profile-resolved one (the reported one is ground truth).
func runModel(snap engine.Snapshot) string {
	if snap.Spend.Model != "" {
		return snap.Spend.Model
	}
	return snap.Model
}

// spendSummary formats the running spend: metered credits when the
// backend reports them, otherwise tokens priced at the provider's rate.
func spendSummary(snap engine.Snapshot) string {
	if snap.Spend.Credits > 0 {
		return domain.FormatDollars(snap.Spend.Credits)
	}
	if tok := snap.Spend.InputTokens + snap.Spend.OutputTokens; tok > 0 {
		out := humanTokens(tok) + " tok"
		if snap.SpentCredits > 0 {
			out += " ≈" + domain.FormatDollars(snap.SpentCredits)
		}
		return out
	}
	return ""
}

// liveSessionSpent returns the session's total spend as the session driving it
// has it — engine.Conversation.SessionSpent, which moves with every usage event
// the engine books against the store row — when that is ahead of the
// workspace row's own copy. 0 when nothing is live on the session (or a restored
// session has not been dispatched again), or when the row already says
// more, which leaves the caller on the row.
//
// The session's figure is a mirror, seeded from the store when the
// session spawned and moved only by that session's own samples: a scribe
// pass, a consult, a critique session booked beside it never reach it.
// It used to win outright, and a session mid-plan read 13.27 on the workspace
// while `gummi status` read 46.22. The row is reloaded after every write
// this process makes (freshness.go), so between two reloads the fresher
// of the two is the truer, and neither is ever added to the other.
func (m *Shell) liveSessionSpent(id domain.SessionID) float64 {
	if m.engine == nil {
		return 0
	}
	live := 0.0
	if ff := m.engine.Freeform(id); ff != nil {
		live = ff.SessionSpent()
	}
	if r, ok := m.rowByID(id); ok && r.F.Spend.CreditEquivalent() >= live {
		return 0
	}
	return live
}

// envelopeSpend is what f's envelope has paid for, as the engine's pool
// counts it (engine.SessionPoolSpent): the session's own spend and, for a
// session, its hidden children's — every step session of its workflow runs,
// and an old database's crew sessions — which are never on the workspace and so
// would otherwise be counted nowhere a person looks. live is
// liveSessionSpent's figure, with the children's added when there is one.
// A child live mid-step counts the fresher of its row and its session.
func (m *Shell) envelopeSpend(f domain.Session) (sp domain.Spend, live float64) {
	sp = f.Spend
	fresher := func(id domain.SessionID, row float64) (float64, bool) {
		if l := m.liveSessionSpent(id); l > row {
			return l, true
		}
		return row, false
	}
	total, anyLive := fresher(f.ID, f.Spend.CreditEquivalent())
	for id, c := range m.children {
		if c.Child.Of != f.ID {
			continue
		}
		addSpend(&sp, c.Spend)
		v, l := fresher(id, c.Spend.CreditEquivalent())
		total += v
		anyLive = anyLive || l
	}
	if anyLive {
		live = total
	}
	return sp, live
}

// addSpend adds a child session's spend to its session's.
func addSpend(sp *domain.Spend, c domain.Spend) {
	sp.Add(c.Credits, c.InputTokens, c.OutputTokens)
	sp.EstimatedCredits += c.EstimatedCredits
}

// liveSessionContext returns the context-window occupancy of the session
// live on id, or the zero value when none is live or the
// backend never reported one. Unlike liveSessionSpent there is no stored
// fallback: context occupancy is never persisted to a workspace row, only
// ever a fact of the session currently holding it.
func (m *Shell) liveSessionContext(id domain.SessionID) agent.Context {
	if m.engine == nil {
		return agent.Context{}
	}
	if ff := m.engine.Freeform(id); ff != nil {
		return ff.Snapshot().Context
	}
	return agent.Context{}
}

// budgetSummary formats the budget: what the session has spent against what
// it was given — every stage draws from the same pool, so one pair is the
// whole story. A top-up raises the budget itself (durably, in the store),
// so these figures already reflect it.
//
// live is the running session's view of the session's total (0 = none), and
// it wins over f's when there is one. f comes from the workspace's row
// snapshot, which is reloaded on a handful of events and never on a
// usage one, so during a run — and after a stage parks on its budget —
// it is behind by everything the session has spent. The engine's own
// budget arithmetic reads the store, so a stale figure here is exactly
// the case where the session claims headroom the stage was already denied.
//
// THERE IS NO "· N left" CLAUSE. There used to be, and it never said
// anything the two figures beside it did not: "324 / 2400 credits ·
// 2076 left" is one subtraction printed twice. It was dropped at zero
// spend for exactly that reason ("0 / 2000 credits · 2000 left" repeats
// the envelope), and the same argument holds at every other value — the
// reader is not being told a third fact, they are being shown the
// arithmetic.
//
// The columns it cost were not free. This string sits in the session
// masthead, which measures the badge cluster FIRST and gives the title
// whatever is left (threadHeader, thread.go): at 120 columns the
// redundant clause was pushing a session's own title down to eight
// characters — "FD-001 · tally to…". Spending a fifth of the widest line
// on the screen to restate a number is what made the title the least
// legible thing on a page about that session.
func budgetSummary(f domain.Session, live float64) string {
	env := float64(f.Budget.Envelope)
	spent := f.Spend.CreditEquivalent()
	if live > 0 {
		spent = live
	}
	out := fmt.Sprintf("%s%s / %s", estMark(f.Spend), domain.FormatDollars(spent), domain.FormatDollars(env))
	// A budget stop reads "$1.71 / $1.50", which is true and looks
	// broken. The overshoot is real and expected — a turn already in flight
	// finishes, and TurnReserveCredits is sized for exactly that — but the
	// masthead never said so, so the one number a reader checks after a stop
	// appears to have failed at arithmetic (round 3 §4.2). Two words, only
	// when it is actually over.
	if env > 0 && spent > env {
		out += " (over)"
	}
	return out
}

// featureSpend formats the full metered cost for the dashboard. A credit
// figure with a token-derived component is prefixed "~" and labelled
// "est." — it is a tokens×rate estimate, not a provider-metered cost.
func sessionSpend(sp domain.Spend) string {
	parts := []string{}
	if sp.Credits > 0 {
		parts = append(parts, fmt.Sprintf("%s%s%s", estMark(sp), estLabel(sp), domain.FormatDollars(sp.Credits)))
	}
	if sp.InputTokens+sp.OutputTokens > 0 {
		parts = append(parts, fmt.Sprintf("%d in / %d out tokens", sp.InputTokens, sp.OutputTokens))
	}
	return strings.Join(parts, " · ")
}

// estMark returns the "~" prefix for a spend whose credits are (partly)
// token-derived estimates, and estLabel the matching "est. " tag.
func estMark(sp domain.Spend) string {
	if sp.Estimated() {
		return "~"
	}
	return ""
}

func estLabel(sp domain.Spend) string {
	if sp.Estimated() {
		return "est. "
	}
	return ""
}

// money renders a credit figure as adaptive-precision dollars; see
// domain.FormatDollars (shared with the engine's stage-exit receipt).
func money(credits float64) string { return domain.FormatDollars(credits) }

// usd is money under the name the stats views use for it.
func usd(credits float64) string { return domain.FormatDollars(credits) }
