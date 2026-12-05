package state

// The observer's contract, pinned here: only hookable kinds, only
// committed rows (a deduped no-op is silent), payloads the log itself
// holds, and the two observer-only synthetics that are never rows.

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/morphis/gummi/internal/domain"
)

// observer collects what the store reports, in order.
type observer struct {
	events []SessionEvent
}

func (o *observer) handle(ev SessionEvent) { o.events = append(o.events, ev) }

func (o *observer) kinds() []string {
	out := make([]string, 0, len(o.events))
	for _, ev := range o.events {
		out = append(out, ev.Kind)
	}
	return out
}

func TestObserverDedupedInsertIsSilent(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	obs := &observer{}
	s.SetObserver(obs.handle)

	f := feat(4, "Once only")
	if err := s.CreateSession(ctx, f); err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC()
	ev := SessionEvent{Session: f.ID, Stage: domain.StageTodo, Kind: EventPark, At: at, Dedupe: "one-park"}
	if err := s.AppendEvent(ctx, ev); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendEvent(ctx, ev); err != nil {
		t.Fatal(err)
	}
	parks := 0
	for _, got := range obs.events {
		if got.Kind == EventPark {
			parks++
		}
	}
	if parks != 1 {
		t.Errorf("park reported %d times, want 1 (the deduped no-op is silent)", parks)
	}
}

func TestObserverParkAndDecisionPayloads(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	obs := &observer{}
	s.SetObserver(obs.handle)

	f := feat(5, "Waiting")
	if err := s.CreateSession(ctx, f); err != nil {
		t.Fatal(err)
	}
	obs.events = nil
	if err := s.AppendPark(ctx, f.ID, domain.StageVerify, ParkReasonNeedsYou, "verify failed", "", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if err := s.OpenDecision(ctx, f.ID, domain.StageVerify, DecisionPayload{
		ID: "d-1", Kind: DecisionKindGate, Question: "approve the plan?",
	}, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(obs.kinds(), []string{EventPark, EventDecisionOpen}) {
		t.Fatalf("kinds = %v, want [park decision_open]", obs.kinds())
	}
	var pp ParkPayload
	if err := json.Unmarshal([]byte(obs.events[0].Payload), &pp); err != nil {
		t.Fatal(err)
	}
	if pp.Reason != ParkReasonNeedsYou || pp.Detail != "verify failed" {
		t.Errorf("park payload = %+v", pp)
	}
	var dp DecisionPayload
	if err := json.Unmarshal([]byte(obs.events[1].Payload), &dp); err != nil {
		t.Fatal(err)
	}
	if dp.ID != "d-1" || dp.Kind != DecisionKindGate || dp.Question != "approve the plan?" {
		t.Errorf("decision payload = %+v", dp)
	}
}

func TestObserverSkipsNarration(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	obs := &observer{}
	s.SetObserver(obs.handle)

	f := feat(6, "Chatty")
	if err := s.CreateSession(ctx, f); err != nil {
		t.Fatal(err)
	}
	obs.events = nil
	at := time.Now().UTC()
	// The mirror batch's vocabulary: a stage run and its messages and
	// tool calls. None of it is a state change, so none of it reports.
	if err := s.AppendEvents(ctx, []SessionEvent{
		{Session: f.ID, Stage: domain.StageTodo, Kind: EventStageEnter, At: at},
		{Session: f.ID, Stage: domain.StageTodo, Kind: EventMessage, At: at},
		{Session: f.ID, Stage: domain.StageTodo, Kind: EventTool, At: at},
		{Session: f.ID, Stage: domain.StageTodo, Kind: EventToolResult, At: at},
		{Session: f.ID, Stage: domain.StageTodo, Kind: EventMessage, At: at},
	}); err != nil {
		t.Fatal(err)
	}
	if len(obs.events) != 0 {
		t.Errorf("narration reported: %v", obs.kinds())
	}
}

func TestObserverNilIsNoop(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	f := feat(7, "Quiet")
	if err := s.CreateSession(ctx, f); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendPark(ctx, f.ID, domain.StagePlan, ParkReasonQuit, "workspace quit", "", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
}
