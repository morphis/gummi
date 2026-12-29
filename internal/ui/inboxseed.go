package ui

import (
	"context"

	tea "charm.land/bubbletea/v2"

	"github.com/morphis/gummi/internal/decisions"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/state"
)

// openDecisionsMsg carries the startup query's result: every session's still
// open decisions (DESIGN §10.18), keyed by feature, or the error from a
// failed read.
type openDecisionsMsg struct {
	decisions map[domain.SessionID][]state.OpenDecision
	err       error
	// refresh marks a re-read after another process committed, as
	// opposed to the startup read (refreshInboxFromDecisions).
	refresh bool
	// reseed marks one session's re-read after its item was cleared
	// (reseedSessionDecisions): it only ever seeds.
	reseed bool
}

// fetchOpenDecisions runs Store.OpenDecisions once, at startup: a database
// read, so — per the no-IO-in-Update contract attachChat documents — it
// has to happen inside a dispatched command rather than inline in Init or
// Update.
func (m *Shell) fetchOpenDecisions() tea.Msg {
	ctx := context.Background()
	open, err := m.store.OpenDecisions(ctx)
	if err == nil {
		open = filterChildBudgetDecisions(ctx, m.store, open)
	}
	return openDecisionsMsg{decisions: open, err: err}
}

// refetchOpenDecisions is the same read after another process committed
// (a run beside the workspace that stopped at a gate, an answer given from
// the CLI).
func (m *Shell) refetchOpenDecisions() tea.Msg {
	ctx := context.Background()
	open, err := m.store.OpenDecisions(ctx)
	if err == nil {
		open = filterChildBudgetDecisions(ctx, m.store, open)
	}
	return openDecisionsMsg{decisions: open, err: err, refresh: true}
}

// reseedSessionDecisions reads one session's open decisions back after its
// needs-you item was cleared on an answer (noticeMsg.reseedInbox). It
// only seeds — add-if-absent, like the startup read — so a stop the session
// still stands on comes back, and nothing a live event raised meanwhile
// is overwritten.
func (m *Shell) reseedSessionDecisions(id domain.SessionID) tea.Cmd {
	store := m.store
	return func() tea.Msg {
		ctx := context.Background()
		open, err := store.OpenDecisions(ctx)
		if err != nil {
			return nil
		}
		open = filterChildBudgetDecisions(ctx, store, map[domain.SessionID][]state.OpenDecision{id: open[id]})
		return openDecisionsMsg{decisions: open, reseed: true}
	}
}

// filterChildBudgetDecisions drops stale budget decisions on dispatched child
// sessions: children inherit their root session's budget and never carry their
// own budget marker.
func filterChildBudgetDecisions(ctx context.Context, store *state.Store, open map[domain.SessionID][]state.OpenDecision) map[domain.SessionID][]state.OpenDecision {
	if store == nil || len(open) == 0 {
		return open
	}
	out := make(map[domain.SessionID][]state.OpenDecision, len(open))
	for id, decs := range open {
		_, dispatched, err := store.DispatchOf(ctx, id)
		if err != nil || !dispatched {
			out[id] = decs
			continue
		}
		var kept []state.OpenDecision
		for _, d := range decs {
			if d.Kind == state.DecisionKindBudget {
				continue
			}
			kept = append(kept, d)
		}
		if len(kept) > 0 {
			out[id] = kept
		}
	}
	return out
}

// refreshInboxFromDecisions brings the needs-you queue in line with the
// record after another process wrote to it: a stop it raised is seeded
// like one found at startup, an existing item whose open decision kind or
// text changed is updated, and one it answered or settled — a session with
// no open decision left — leaves the queue.
func (m *Shell) refreshInboxFromDecisions(open map[domain.SessionID][]state.OpenDecision) {
	for id, decs := range open {
		dec, ok := decisions.Rank(decs)
		if !ok {
			continue
		}
		lane, ok := decisions.Attention(dec.Kind)
		if !ok {
			continue
		}
		kind := attnKind(lane)
		item := attnItem{Session: id, Kind: kind, Text: dec.Question, At: dec.At}
		if cur, existed := m.inbox.get(id); !existed {
			m.inbox.seed(item)
		} else if cur.Kind != kind || cur.Text != dec.Question {
			m.inbox.put(item)
		}
	}
	for _, it := range m.inbox.list() {
		if _, still := open[it.Session]; still {
			continue
		}
		switch it.Kind {
		case attnQuestion, attnBudget, attnFailure:
		default:
			continue
		}
		m.inbox.remove(it.Session)
	}
}

// seedInboxFromDecisions seeds the needs-attention queue from the durable
// decision_open records the startup query read — the primary source
// DESIGN §10.18 exists for.
//
// Every add goes through inbox.seed, never put/add: a live engine event
// can raise a feature's item before this message lands (the query, and
// the round trip back to Update, both take time a running engine doesn't
// wait for), and that live item is truer than a snapshot taken before
// Init even asked.
func (m *Shell) seedInboxFromDecisions(open map[domain.SessionID][]state.OpenDecision) {
	for id, decs := range open {
		dec, ok := decisions.Rank(decs)
		if !ok {
			continue
		}
		lane, ok := decisions.Attention(dec.Kind)
		if !ok {
			continue
		}
		kind := attnKind(lane)
		m.inbox.seed(attnItem{
			Session: id, Kind: kind, Text: dec.Question,
			At: dec.At,
		})
	}
}
