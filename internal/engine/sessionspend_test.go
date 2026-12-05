package engine

import (
	"context"
	"testing"

	"github.com/morphis/gummi/internal/agent"
)

// The session's running total is carried on the session so a render can
// read the store's figure without a read of its own: seeded from the
// feature row at spawn (so spend from earlier stages counts) and then
// moved by exactly what recordUsage books against that row. A workspace
// snapshot reloads on a handful of events and never on a usage one, so
// this is the only live account of the envelope a display has.
func TestSessionSpentTracksTheStoreRow(t *testing.T) {
	ag := &agent.Fake{Responder: func(agent.SessionOpts, string) []agent.Event {
		return []agent.Event{
			{Kind: agent.EventUsage, Usage: agent.Usage{Credits: 4, Model: "m"}},
			{Kind: agent.EventUsage, Usage: agent.Usage{Credits: 2.5, Model: "m"}},
			{Kind: agent.EventIdle},
		}
	}}
	ws, store := newRepo(t)
	e := New(Config{
		Agents: singleAgent(ag), Store: store, Workspace: ws,
		Model: "m", Persist: true,
	})
	t.Cleanup(func() { e.Close() })

	ctx := context.Background()
	f := freeformSession(1, "impl")
	createSession(t, store, f)
	// earlier stages already spent against this session's envelope
	if err := store.AddSpend(ctx, f.ID, 300, 0, 0, 0); err != nil {
		t.Fatal(err)
	}
	attach(t, e, f)
	waitIdle(t, e, "FF-001")

	cur, err := store.GetSession(ctx, "FF-001")
	if err != nil {
		t.Fatal(err)
	}
	want := cur.Spend.CreditEquivalent()
	if want != 306.5 {
		t.Fatalf("store row = %v, want 300 carried + 6.5 spent", want)
	}
	if got := liveConversation(e, "FF-001").SessionSpent(); got != want {
		t.Errorf("SessionSpent() = %v, want %v (the store's running total)", got, want)
	}
}

// Interactive chat is uncapped but not free: it moves the session's total
// the same way, and the masthead above the conversation is the surface
// showing it, so the seed has to happen on that path too.
func TestSessionSpentSeededForInteractiveChat(t *testing.T) {
	ws, store := newRepo(t)
	// held: an opening turn that answers at once adds its own credit
	// before the seed is read
	e := New(Config{
		Agents: singleAgent(heldFake(t)), Store: store,
		Workspace: ws, Model: "m", Persist: true,
	})
	t.Cleanup(func() { e.Close() })

	f := freeformSession(1, "chat")
	createSession(t, store, f)
	if err := store.AddSpend(context.Background(), f.ID, 120, 0, 0, 0); err != nil {
		t.Fatal(err)
	}
	s := attach(t, e, f)
	if got := s.SessionSpent(); got != 120 {
		t.Errorf("SessionSpent() on attach = %v, want 120 (the session's spend so far)", got)
	}
}
