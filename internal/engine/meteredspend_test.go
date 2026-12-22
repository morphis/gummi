package engine

import (
	"context"
	"testing"

	"github.com/morphis/gummi/internal/agent"
)

func TestConversationBooksAuthoritativeZeroAndMixedUsage(t *testing.T) {
	t.Run("authoritative zero stays zero", func(t *testing.T) {
		s := &Conversation{}
		credits, estimated := s.addSpend(agent.Usage{
			InputTokens: 4000, OutputTokens: 2000, Model: "m", Metered: true,
		})
		if credits != 0 || estimated != 0 {
			t.Fatalf("booked zero-metered sample = credits %v, estimated %v; want both zero", credits, estimated)
		}
		if got := s.spentForBudgetLocked(); got != 0 {
			t.Fatalf("live spend = %v, want 0", got)
		}
	})

	t.Run("mixed metering adds both portions", func(t *testing.T) {
		s := &Conversation{}
		s.addSpend(agent.Usage{InputTokens: 1000, OutputTokens: 1000, Model: "m"})
		s.addSpend(agent.Usage{Credits: 2, InputTokens: 100, OutputTokens: 100, Model: "m", Metered: true})
		if got := s.spentForBudgetLocked(); got != 3 {
			t.Fatalf("live mixed spend = %v, want 3 (1 token-derived + 2 metered)", got)
		}
	})
}

func TestConversationSettlementToZeroStaysZero(t *testing.T) {
	s := &Conversation{}
	s.addSpend(agent.Usage{InputTokens: 1000, OutputTokens: 1000, Model: "m"})
	s.addSpend(agent.Usage{Credits: 4, Model: "m", Estimate: true})
	credits, estimated := s.addSpend(agent.Usage{Credits: -4, Model: "m", Settled: true})
	if credits != -5 || estimated != -5 {
		t.Fatalf("settlement = credits %v, estimated %v; want -5, -5", credits, estimated)
	}
	if got := s.spentForBudgetLocked(); got != 0 {
		t.Fatalf("spend after settle to zero = %v, want 0", got)
	}
}

func TestZeroMeteredUsageSurvivesPersistenceAndRestore(t *testing.T) {
	ag := &agent.Fake{Responder: func(agent.SessionOpts, string) []agent.Event {
		return []agent.Event{
			{Kind: agent.EventUsage, Usage: agent.Usage{
				InputTokens: 4000, OutputTokens: 2000, Model: "m", Metered: true,
			}},
			{Kind: agent.EventIdle},
		}
	}}
	ws, store := newRepo(t)
	newEngine := func() *Engine {
		e := New(Config{Agents: singleAgent(ag), Store: store, Workspace: ws, Model: "m", Persist: true})
		t.Cleanup(func() { e.Close() })
		return e
	}
	ctx := context.Background()
	f := freeformSession(1, "zero metered")
	f.Budget.Envelope = 100
	createSession(t, store, f)

	e1 := newEngine()
	attach(t, e1, f)
	waitIdle(t, e1, f.ID)
	if got := liveConversation(e1, f.ID).Snapshot().SpentCredits; got != 0 {
		t.Fatalf("live spend = %v, want 0", got)
	}
	stored, err := store.GetSession(ctx, f.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Spend.Credits != 0 || stored.Spend.EstimatedCredits != 0 {
		t.Fatalf("stored spend = %+v, want zero credits and no estimate", stored.Spend)
	}
	if got := e1.sessionBudget(f, 0); got != 100 {
		t.Fatalf("remaining budget = %v, want 100", got)
	}
	e1.Close()

	e2 := newEngine()
	if err := e2.Restore(ctx); err != nil {
		t.Fatal(err)
	}
	restored := liveConversation(e2, f.ID)
	if restored == nil {
		t.Fatal("session was not restored")
	}
	if got := restored.Snapshot().SpentCredits; got != 0 {
		t.Fatalf("restored live spend = %v, want 0", got)
	}
	if !restored.Snapshot().Spend.BookedCreditEquivalent {
		t.Fatal("restored snapshot lost its booked-credit-equivalent marker")
	}
}
