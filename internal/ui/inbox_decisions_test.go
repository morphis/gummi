package ui

import (
	"context"
	"testing"
	"time"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/state"
	"github.com/morphis/gummi/internal/ui/theme"
)

// TestARetiredSessionsOldStopSeedsNothing: a gate a retired workflow
// session was left waiting at is still on record, but nothing answers it
// any more, so it is not a needs-you item.
func TestARetiredSessionsOldStopSeedsNothing(t *testing.T) {
	ws, store := uiRepo(t)
	ctx := context.Background()
	f := mkSession(t, store, 1, "needs review", domain.StageVerify)
	if err := store.OpenDecision(ctx, f.ID, f.Stage, state.DecisionPayload{
		ID: "gate:1", Kind: "gate", Question: "review is ready for your decision.",
	}, time.Date(2026, 8, 30, 9, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	decisions, err := store.OpenDecisions(ctx)
	if err != nil {
		t.Fatal(err)
	}

	m := NewShell(theme.GummiDark(), "v0-test")
	m.Attach(store, ws)
	m.seedInboxFromDecisions(decisions)

	if m.inbox.len() != 0 {
		t.Fatalf("inbox = %+v, want nothing for a retired session's old gate", m.inbox.list())
	}
}

// TestSeedInboxFromOpenAskDecision: an open ask decision seeds an
// attnQuestion item.
func TestSeedInboxFromOpenAskDecision(t *testing.T) {
	ws, store := uiRepo(t)
	ctx := context.Background()
	f := mkSession(t, store, 1, "dark mode", domain.StagePlan)
	if err := store.OpenDecision(ctx, f.ID, f.Stage, state.DecisionPayload{
		ID: "ask:1", Kind: state.DecisionKindAsk, Question: "persist where?",
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	decisions, err := store.OpenDecisions(ctx)
	if err != nil {
		t.Fatal(err)
	}

	m := NewShell(theme.GummiDark(), "v0-test")
	m.Attach(store, ws)
	m.seedInboxFromDecisions(decisions)

	it, ok := m.inbox.get(f.ID)
	if !ok || it.Kind != attnQuestion {
		t.Fatalf("ask decision seeded %+v, want an attnQuestion item", it)
	}
	if it.Text != "persist where?" {
		t.Errorf("text = %q, want the decision's own question", it.Text)
	}
}

// TestSeedInboxFromOpenBudgetDecision: an open budget decision seeds an
// attnBudget item — the only path back to the top-up key for a session
// parked by a restart with no session at all.
func TestSeedInboxFromOpenBudgetDecision(t *testing.T) {
	ws, store := uiRepo(t)
	ctx := context.Background()
	f := mkSession(t, store, 1, "big feature", domain.StageImplement)
	if err := store.OpenDecision(ctx, f.ID, f.Stage, state.DecisionPayload{
		ID: "budget:1", Kind: state.DecisionKindBudget, Question: "implement reached its envelope.",
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	decisions, err := store.OpenDecisions(ctx)
	if err != nil {
		t.Fatal(err)
	}

	m := NewShell(theme.GummiDark(), "v0-test")
	m.Attach(store, ws)
	m.seedInboxFromDecisions(decisions)

	it, ok := m.inbox.get(f.ID)
	if !ok || it.Kind != attnBudget {
		t.Fatalf("budget decision seeded %+v, want an attnBudget item", it)
	}
}

// TestSeedInboxRanksBudgetOverGate: a session with BOTH a budget stop and
// an old gate open yields exactly one row, and it is the budget one — the
// ranking decisions.Rank applies (ask > budget; an old gate never wins),
// matching the session thread's own pinned control.
func TestSeedInboxRanksBudgetOverGate(t *testing.T) {
	ws, store := uiRepo(t)
	ctx := context.Background()
	f := mkSession(t, store, 1, "big feature", domain.StageImplement)
	base := time.Date(2026, 8, 30, 9, 0, 0, 0, time.UTC)
	if err := store.OpenDecision(ctx, f.ID, f.Stage, state.DecisionPayload{
		ID: "gate:1", Kind: "gate", Question: "implement is ready for your decision.",
	}, base); err != nil {
		t.Fatal(err)
	}
	if err := store.OpenDecision(ctx, f.ID, f.Stage, state.DecisionPayload{
		ID: "budget:1", Kind: state.DecisionKindBudget, Question: "implement reached its envelope.",
	}, base.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	decisions, err := store.OpenDecisions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(decisions[f.ID]) != 2 {
		t.Fatalf("OpenDecisions reported %d open decisions for %s, want 2 (both genuinely open)", len(decisions[f.ID]), f.ID)
	}

	m := NewShell(theme.GummiDark(), "v0-test")
	m.Attach(store, ws)
	m.seedInboxFromDecisions(decisions)

	if m.inbox.len() != 1 {
		t.Fatalf("inbox len = %d, want exactly 1 row for the one session", m.inbox.len())
	}
	it, ok := m.inbox.get(f.ID)
	if !ok || it.Kind != attnBudget {
		t.Fatalf("ranked item = %+v, want the budget decision to win over the gate", it)
	}
}

// TestInitSeedsDecisionsWithoutAnEngine: the record outliving the process
// that raised it is the point of it, so a workspace with no agent wired still
// learns what a headless run left waiting. The query needs a store, not
// an engine — the session inference behind it is the part that needs one.
func TestInitSeedsDecisionsWithoutAnEngine(t *testing.T) {
	ws, store := uiRepo(t)
	ctx := context.Background()
	f := mkSession(t, store, 1, "parked by a headless run", domain.StagePlan)
	if err := store.OpenDecision(ctx, f.ID, f.Stage, state.DecisionPayload{
		ID: "ask:headless", Kind: state.DecisionKindAsk,
		Question: "which port?",
	}, time.Date(2026, 8, 30, 9, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}

	m := NewShell(theme.GummiDark(), "v0-test")
	m.Attach(store, ws) // no AttachEngine: a workspace with no agent wired
	if m.engine != nil {
		t.Fatal("fixture wired an engine; this test is about a workspace without one")
	}

	msg := m.fetchOpenDecisions()
	got, ok := msg.(openDecisionsMsg)
	if !ok {
		t.Fatalf("fetchOpenDecisions returned %T, want openDecisionsMsg", msg)
	}
	if got.err != nil {
		t.Fatal(got.err)
	}
	model, _ := m.update(got)
	m = model.(*Shell)

	if _, ok := m.inbox.get(f.ID); !ok {
		t.Fatalf("an engine-less workspace did not seed the headless run's stop: %+v", m.inbox.list())
	}
}

// TestClosedSessionClearsNeedsYou: closing a session (e.g. a swarm member
// retired after hitting its budget) drops its stale inbox item so it never
// lingers in NEEDS YOU with an unanswerable question.
func TestClosedSessionClearsNeedsYou(t *testing.T) {
	ws, store := uiRepo(t)
	m := NewShell(theme.GummiDark(), "v0-test")
	m.Attach(store, ws)
	f := domain.Session{ID: "FF-009", Kind: domain.KindFreeform, Title: "@r1-explorer", Stage: domain.StageDone}
	m.rows = []sessionRow{{F: f}}
	m.inbox.add(f.ID, attnBudget, "It ran out of budget.")

	// Even before the inbox item is pruned, WebWorkspace classifies a closed
	// session as done, never needs-you.
	wb := m.WebWorkspace()
	if wb.Counts.Needs != 0 || wb.Rows[0].Status != "done" {
		t.Fatalf("WebWorkspace = needs:%d status:%s, want needs:0 status:done", wb.Counts.Needs, wb.Rows[0].Status)
	}

	// EventStopped with StageDone prunes the inbox item immediately.
	m.handleEngineEvent(engine.Event{Session: f.ID, Stage: domain.StageDone, Kind: engine.EventStopped})
	if _, ok := m.inbox.get(f.ID); ok {
		t.Fatalf("inbox still holds %s after EventStopped(StageDone)", f.ID)
	}
}
