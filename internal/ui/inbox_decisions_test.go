package ui

import (
	"context"
	"testing"
	"time"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/state"
	"github.com/morphis/gummi/internal/ui/theme"
)

// TestSeedInboxFromOpenGateDecision is the whole point of the durable
// record (DESIGN §10.18): a session with an open gate decision seeds its
// inbox item straight from the store, with no engine session — restored
// or otherwise — behind it at all.
func TestSeedInboxFromOpenGateDecision(t *testing.T) {
	ws, store := uiRepo(t)
	ctx := context.Background()
	f := mkSession(t, store, 1, "needs review", domain.StageVerify)
	at := time.Date(2026, 8, 30, 9, 0, 0, 0, time.UTC)
	if err := store.OpenDecision(ctx, f.ID, f.Stage, state.DecisionPayload{
		ID: "gate:1", Kind: state.DecisionKindGate, Question: "review is ready for your decision.",
	}, at); err != nil {
		t.Fatal(err)
	}
	decisions, err := store.OpenDecisions(ctx)
	if err != nil {
		t.Fatal(err)
	}

	m := NewShell(theme.GummiDark(), "v0-test")
	m.Attach(store, ws)
	m.seedInboxFromDecisions(decisions)

	if m.inbox.len() != 1 {
		t.Fatalf("inbox len = %d, want 1: %+v", m.inbox.len(), m.inbox.list())
	}
	it, ok := m.inbox.get(f.ID)
	if !ok {
		t.Fatal("open gate decision did not seed an item")
	}
	if it.Kind != attnGate {
		t.Errorf("kind = %s, want gate", it.Kind)
	}
	if it.Escalated {
		t.Error("a plain gate decision should not read as escalated")
	}
	if it.Text != "review is ready for your decision." {
		t.Errorf("text = %q, want the decision's own question", it.Text)
	}
	if !it.At.Equal(at) {
		t.Errorf("At = %v, want the decision's own timestamp %v", it.At, at)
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

// TestSeedInboxRanksBudgetOverGate: a session with BOTH a budget and a gate
// decision open yields exactly one row, and it is the budget one — the
// ranking rankOpenDecision applies (ask > budget > verify > gate > idle),
// matching the session thread's own pinned control.
func TestSeedInboxRanksBudgetOverGate(t *testing.T) {
	ws, store := uiRepo(t)
	ctx := context.Background()
	f := mkSession(t, store, 1, "big feature", domain.StageImplement)
	base := time.Date(2026, 8, 30, 9, 0, 0, 0, time.UTC)
	if err := store.OpenDecision(ctx, f.ID, f.Stage, state.DecisionPayload{
		ID: "gate:1", Kind: state.DecisionKindGate, Question: "implement is ready for your decision.",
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
		ID: "gate:headless", Kind: state.DecisionKindGate,
		Question: "spec is ready for your decision.",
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

// TestSeedInboxKeepsAnEscalatedGateEscalated: a gate the critique loop
// gave up on (no clear verdict) is recorded as a gate, like a clean one.
// Read back after a restart it must still be the loop's give-up, or the
// session asks "plan is ready for your decision" over a critique that said
// nothing.
func TestSeedInboxKeepsAnEscalatedGateEscalated(t *testing.T) {
	ws, store := uiRepo(t)
	ctx := context.Background()
	f := mkSession(t, store, 1, "why is it slow", domain.StagePlan)
	if err := store.OpenDecision(ctx, f.ID, f.Stage, state.DecisionPayload{
		ID: "gate:1", Kind: state.DecisionKindGate, Escalated: true,
		Question: "plan critique gave no clear verdict — review before advancing",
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
	if !ok || it.Kind != attnGate {
		t.Fatalf("escalated gate seeded %+v, want a gate item", it)
	}
	if !it.Escalated {
		t.Error("an escalated gate read back as a clean one")
	}
}
