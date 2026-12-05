package web

import (
	"testing"
	"time"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/state"
	"github.com/morphis/gummi/internal/webapi"
)

// A freeform session starts working the moment it exists, as it does from
// the TUI's form: its description is its first turn.
func TestCreateAFreeformSessionStartsIt(t *testing.T) {
	h := newSessionWorkspace(t, agent.NewFake("on it"))
	c := h.create(webapi.CreateSessionRequest{Kind: "freeform", Title: "Poke at the pty leak", Description: "find where it leaks"})
	if c.Kind != string(domain.KindFreeform) {
		t.Fatalf("kind = %s", c.Kind)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		if ff := h.eng.Freeform(domain.SessionID(c.ID)); ff != nil && len(ff.Snapshot().Transcript) > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the freeform session never started")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got := h.session(c.ID).Composer.Route; got != webapi.RouteFreeform {
		t.Errorf("a freeform session's composer routes to %s", got)
	}
	// the opening turn is the line of whoever created the session — Simon —
	// not an anonymous "you" every viewer would read as their own
	if first := h.eng.Freeform(domain.SessionID(c.ID)).Snapshot().Transcript[0]; first.By != state.PersonActor("Simon") {
		t.Errorf("the opening turn is by %q, want Simon", first.By)
	}
}
