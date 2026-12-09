package ui

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/morphis/gummi/internal/agent"
)

// TestTodoPanelFollowsALiveStandaloneTurn: with the engine in-process, the
// todo calls of a turn that has not ended (no idle event) reach the panel as
// they land, and a later call in the same turn replaces the list.
func TestTodoPanelFollowsALiveStandaloneTurn(t *testing.T) {
	first := agent.Event{
		Kind: agent.EventToolCall, Tool: "TodoWrite", CallID: "t1",
		Input: json.RawMessage(`{"todos":[{"content":"alpha","status":"in_progress","activeForm":"Doing alpha"},{"content":"beta","status":"pending"}]}`),
	}
	second := agent.Event{
		Kind: agent.EventToolCall, Tool: "update_plan", CallID: "t2",
		Input: json.RawMessage(`{"plan":[{"step":"alpha","status":"completed"},{"step":"beta","status":"in_progress"},{"step":"gamma","status":"pending"}]}`),
	}
	for _, tc := range []struct {
		name   string
		stream []agent.Event
		want   []string
	}{
		{"TodoWrite", []agent.Event{first}, []string{"Todo 0/2", "▸ Doing alpha", "○ beta"}},
		{"update_plan replaces it", []agent.Event{first, second}, []string{"Todo 1/3", "✓ alpha", "▸ beta", "○ gamma"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// no idle event: the turn is still running when the page is read
			ag := &agent.Fake{Responder: func(agent.SessionOpts, string) []agent.Event { return tc.stream }}
			ag.Caps = agent.Capabilities{UsageEvents: true, Interrupt: true}
			m, eng := agentWorkspace(t, ag)
			r := freeformRow(9, "plan the work", true)
			ctx := context.Background()
			if err := m.store.CreateSession(ctx, &r.F); err != nil {
				t.Fatal(err)
			}
			m.rows = []sessionRow{r}
			m.sel = 0
			ff, err := eng.OpenFreeform(ctx, r.F)
			if err != nil {
				t.Fatal(err)
			}
			if err := ff.Send(ctx, "go"); err != nil {
				t.Fatal(err)
			}
			deadline := time.Now().Add(10 * time.Second)
			for {
				k := 0
				for _, msg := range ff.Snapshot().Transcript {
					if msg.Tool != "" {
						k++
					}
				}
				if k >= len(tc.stream) {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("the tool calls never landed")
				}
				time.Sleep(10 * time.Millisecond)
			}
			if !ff.Snapshot().Busy {
				t.Fatal("turn already over")
			}
			v := ansi.Strip(m.threadView(100, 30))
			for _, want := range tc.want {
				if !strings.Contains(v, want) {
					t.Errorf("missing %q mid-turn:\n%s", want, v)
				}
			}
		})
	}
}
