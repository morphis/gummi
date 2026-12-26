package state

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/morphis/gummi/internal/domain"
)

// TestAppendEventsIdempotent is the highest-risk case for the event log:
// a mirrored save that replays the same batch (e.g. after a retried
// engine write) must never double up rows that carry a dedupe key.
// Appending the same batch five times must leave the event count
// unchanged after the first append.
func TestAppendEventsIdempotent(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	f := feat(1, "Idempotent events")
	if err := s.CreateSession(ctx, f); err != nil {
		t.Fatal(err)
	}

	batch := []SessionEvent{
		{Session: f.ID, Stage: domain.StageImplement, Kind: EventMessage, At: time.Now(), Payload: "hello", Dedupe: "msg-1"},
		{Session: f.ID, Stage: domain.StageImplement, Kind: EventTool, Status: StatusOK, At: time.Now(), Payload: "tool call", Output: "output", Dedupe: "tool-1"},
		{Session: f.ID, Stage: domain.StageImplement, Kind: EventStageEnter, At: time.Now(), Dedupe: "enter-implement"},
	}

	for round := 1; round <= 5; round++ {
		if err := s.AppendEvents(ctx, batch); err != nil {
			t.Fatalf("round %d: AppendEvents: %v", round, err)
		}
		evs, err := s.Events(ctx, f.ID)
		if err != nil {
			t.Fatalf("round %d: Events: %v", round, err)
		}
		if len(evs) != len(batch) {
			t.Fatalf("round %d: got %d events, want %d (stable across replays)", round, len(evs), len(batch))
		}
	}
}

// TestAppendEventEmptyDedupeAlwaysAppends: an event with no dedupe key
// has no natural identity, so every append is a genuinely new row, even
// when the events are otherwise identical.
func TestAppendEventEmptyDedupeAlwaysAppends(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	f := feat(1, "Always append")
	if err := s.CreateSession(ctx, f); err != nil {
		t.Fatal(err)
	}

	for range 5 {
		ev := SessionEvent{
			Session: f.ID, Stage: domain.StageImplement, Kind: EventMessage,
			At: time.Now(), Payload: "identical",
		}
		if err := s.AppendEvent(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}
	evs, err := s.Events(ctx, f.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 5 {
		t.Fatalf("got %d events, want 5 (empty dedupe always appends)", len(evs))
	}
}

// TestEventsRoundTrip appends several distinct events and checks they
// come back in ascending seq order with every field intact.
func TestEventsRoundTrip(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	f := feat(1, "Round trip")
	if err := s.CreateSession(ctx, f); err != nil {
		t.Fatal(err)
	}

	at1 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	at2 := at1.Add(time.Minute)
	at3 := at2.Add(time.Minute)
	want := []SessionEvent{
		{Session: f.ID, Stage: domain.StageImplement, Kind: EventStageEnter, At: at1, Dedupe: "enter"},
		{Session: f.ID, Stage: domain.StageImplement, Kind: EventMessage, Status: "", At: at2, Payload: `{"text":"hi"}`, Dedupe: ""},
		{Session: f.ID, Stage: domain.StageImplement, Kind: EventTool, Status: StatusFail, At: at3, Payload: `{"cmd":"go test"}`, Output: "FAIL", Dedupe: "tool-9"},
	}
	for _, ev := range want {
		if err := s.AppendEvent(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}

	got, err := s.Events(ctx, f.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(want) {
		t.Fatalf("got %d events, want %d", len(got), len(want))
	}
	for i, w := range want {
		g := got[i]
		if g.Seq <= 0 {
			t.Errorf("event %d: seq = %d, want > 0", i, g.Seq)
		}
		if i > 0 && got[i-1].Seq >= g.Seq {
			t.Errorf("event %d: seq %d not ascending after %d", i, g.Seq, got[i-1].Seq)
		}
		if g.Session != w.Session || g.Stage != w.Stage || g.Kind != w.Kind ||
			g.Status != w.Status || g.Payload != w.Payload || g.Output != w.Output || g.Dedupe != w.Dedupe {
			t.Errorf("event %d = %+v, want fields matching %+v", i, g, w)
		}
		if !g.At.Equal(w.At) {
			t.Errorf("event %d: At = %v, want %v", i, g.At, w.At)
		}
	}
}

// TestPruneStageOutput blanks output on a successful tool event,
// preserves it on a failed one, and leaves other stages untouched.
func TestPruneStageOutput(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	f := feat(1, "Prune")
	if err := s.CreateSession(ctx, f); err != nil {
		t.Fatal(err)
	}

	events := []SessionEvent{
		{Session: f.ID, Stage: domain.StageImplement, Kind: EventTool, Status: StatusOK, At: time.Now(), Output: "ok output", Dedupe: "impl-ok"},
		{Session: f.ID, Stage: domain.StageImplement, Kind: EventTool, Status: StatusFail, At: time.Now(), Output: "fail output", Dedupe: "impl-fail"},
		{Session: f.ID, Stage: domain.StageImplement, Kind: EventMessage, At: time.Now(), Output: "", Dedupe: "impl-msg"},
		{Session: f.ID, Stage: domain.StageVerify, Kind: EventTool, Status: StatusOK, At: time.Now(), Output: "review output", Dedupe: "review-ok"},
	}
	if err := s.AppendEvents(ctx, events); err != nil {
		t.Fatal(err)
	}

	if err := s.PruneStageOutput(ctx, f.ID, domain.StageImplement); err != nil {
		t.Fatal(err)
	}

	got, err := s.Events(ctx, f.ID)
	if err != nil {
		t.Fatal(err)
	}
	byDedupe := map[string]SessionEvent{}
	for _, ev := range got {
		byDedupe[ev.Dedupe] = ev
	}
	if out := byDedupe["impl-ok"].Output; out != "" {
		t.Errorf("successful implement tool output = %q, want pruned to empty", out)
	}
	if out := byDedupe["impl-fail"].Output; out != "fail output" {
		t.Errorf("failed implement tool output = %q, want preserved", out)
	}
	if out := byDedupe["review-ok"].Output; out != "review output" {
		t.Errorf("review-stage output = %q, want untouched by an implement-stage prune", out)
	}
}

// TestCardEventsCascadeOnDelete: deleting a feature deletes its events,
// same as every other feature-scoped table.
func TestSessionEventsCascadeOnDelete(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	f := feat(1, "Cascade")
	if err := s.CreateSession(ctx, f); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendEvent(ctx, SessionEvent{Session: f.ID, Stage: domain.StageImplement, Kind: EventMessage, At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if evs, err := s.Events(ctx, f.ID); err != nil || len(evs) != 1 {
		t.Fatalf("precondition: Events = %v, %v; want 1 event", evs, err)
	}

	if err := s.DeleteSession(ctx, f.ID); err != nil {
		t.Fatal(err)
	}

	evs, err := s.Events(ctx, f.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 0 {
		t.Errorf("Events after DeleteFeature = %d, want 0 (cascade)", len(evs))
	}
}

// TestQuitStopped covers QuitStopped's five load-bearing shapes: a bare
// quit park; a quit park a session was resumed past; a human park (any
// other reason); a session that never parked; and a quit park superseded by
// a later human one. Only the first shape is true.
func TestQuitStopped(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()

	quitPayload, err := json.Marshal(ParkPayload{Reason: ParkReasonQuit})
	if err != nil {
		t.Fatal(err)
	}
	humanPayload, err := json.Marshal(ParkPayload{Reason: "manual"})
	if err != nil {
		t.Fatal(err)
	}

	mk := func(num int, title string) *domain.Session {
		f := feat(num, title)
		if err := s.CreateSession(ctx, f); err != nil {
			t.Fatal(err)
		}
		return f
	}
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	next := func() time.Time {
		at = at.Add(time.Minute)
		return at
	}
	add := func(f *domain.Session, kind, payload string) {
		t.Helper()
		if err := s.AppendEvent(ctx, SessionEvent{
			Session: f.ID, Stage: domain.StageImplement, Kind: kind,
			At: next(), Payload: payload,
		}); err != nil {
			t.Fatal(err)
		}
	}

	// 1. a quit park with nothing after it -> true.
	fQuit := mk(1, "bare quit park")
	add(fQuit, EventStageEnter, "")
	add(fQuit, EventPark, string(quitPayload))

	// 2. a quit park followed by a stage_enter (resumed) -> false.
	fResumed := mk(2, "resumed past its quit park")
	add(fResumed, EventPark, string(quitPayload))
	add(fResumed, EventStageEnter, "")

	// 3. a human park (any other reason) -> false.
	fHuman := mk(3, "human park")
	add(fHuman, EventPark, string(humanPayload))

	// 4. never parked -> false.
	fNever := mk(4, "never parked")
	add(fNever, EventStageEnter, "")
	add(fNever, EventMessage, "")

	// 5. an old quit park superseded by a newer human park -> false.
	fSuperseded := mk(5, "superseded quit park")
	add(fSuperseded, EventPark, string(quitPayload))
	add(fSuperseded, EventPark, string(humanPayload))

	got, err := s.QuitStopped(ctx)
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		id   domain.SessionID
		want bool
	}{
		{fQuit.ID, true},
		{fResumed.ID, false},
		{fHuman.ID, false},
		{fNever.ID, false},
		{fSuperseded.ID, false},
	}
	for _, c := range cases {
		if g := got[c.id]; g != c.want {
			t.Errorf("QuitStopped()[%s] = %v, want %v", c.id, g, c.want)
		}
	}
}

// TestCardEventsSurviveRestart writes events through a real OpenStore,
// closes it, reopens the same path, and checks the events are still
// there — the durability guarantee the event log exists for.
func TestSessionEventsSurviveRestart(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "state.db")
	ctx := context.Background()

	s1, err := OpenStore(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	f := feat(1, "Restart")
	if err := s1.CreateSession(ctx, f); err != nil {
		t.Fatal(err)
	}
	if err := s1.AppendEvent(ctx, SessionEvent{
		Session: f.ID, Stage: domain.StageImplement, Kind: EventMessage,
		At: time.Now(), Payload: "before restart",
	}); err != nil {
		t.Fatal(err)
	}
	if err := s1.Close(); err != nil {
		t.Fatal(err)
	}

	s2, err := OpenStore(dbPath)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer s2.Close()

	evs, err := s2.Events(ctx, f.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 || evs[0].Payload != "before restart" {
		t.Fatalf("Events after reopen = %+v, want one event with Payload %q", evs, "before restart")
	}
}

// TestWorkspaceEventsSinceIsOneQueryForEveryCard: the workspace stats
// read asks "which sessions moved in this window" before it can decide
// which sessions to read in full, and it must not pay a query per session to
// ask. One call returns every session's events at or after the cutoff,
// oldest first across the workspace, each row still naming its session.
func TestWorkspaceEventsSince(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	f1 := feat(1, "early")
	f2 := feat(2, "late")
	for _, f := range []*domain.Session{f1, f2} {
		if err := s.CreateSession(ctx, f); err != nil {
			t.Fatal(err)
		}
	}

	at1 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	at2 := at1.Add(time.Minute)
	at3 := at1.Add(2 * time.Minute)
	for _, ev := range []SessionEvent{
		{Session: f1.ID, Stage: domain.StageImplement, Kind: EventStageEnter, At: at1},
		{Session: f2.ID, Stage: domain.StageVerify, Kind: EventStageEnter, At: at2},
		{Session: f1.ID, Stage: domain.StageImplement, Kind: EventStageExit, At: at3},
	} {
		if err := s.AppendEvent(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}

	got, err := s.WorkspaceEvents(ctx, at2)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d events since the cutoff, want 2", len(got))
	}
	if got[0].Session != f2.ID || got[1].Session != f1.ID {
		t.Errorf("workspace order = %s, %s — want f2's, then f1's later one", got[0].Session, got[1].Session)
	}
	if got[0].Stage != domain.StageVerify {
		t.Errorf("stage = %s, want the row's own stage", got[0].Stage)
	}

	all, err := s.WorkspaceEvents(ctx, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 {
		t.Fatalf("a zero cutoff returned %d events, want all 3", len(all))
	}
}

func TestFailureDecisionClosedByMessageOrPause(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	f := &domain.Session{
		ID: "FF-001", Num: 1, Kind: domain.KindFreeform, Stage: domain.StageOpen,
		Title: "worker", Slug: "worker", CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
	}
	if err := s.CreateSession(ctx, f); err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	if err := s.OpenDecision(ctx, f.ID, domain.StageOpen, DecisionPayload{
		ID: "ask-1", Kind: DecisionKindAsk, Question: "Proceed?",
	}, t0); err != nil {
		t.Fatal(err)
	}
	if err := s.OpenDecision(ctx, f.ID, domain.StageOpen, DecisionPayload{
		ID: "fail-1", Kind: DecisionKindFailure, Question: "backend died",
	}, t0.Add(time.Second)); err != nil {
		t.Fatal(err)
	}

	// A subsequent turn message closes the failure decision but leaves the ask open.
	if err := s.AppendEvent(ctx, SessionEvent{
		Session: f.ID, Stage: domain.StageOpen, Kind: EventMessage, At: t0.Add(2 * time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	open, err := s.OpenDecisions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(open[f.ID]) != 1 || open[f.ID][0].ID != "ask-1" {
		t.Fatalf("OpenDecisions after message = %+v, want only ask-1", open[f.ID])
	}

	// A new failure decision is closed by a person pause (settle), while ask-1 remains open.
	if err := s.OpenDecision(ctx, f.ID, domain.StageOpen, DecisionPayload{
		ID: "fail-2", Kind: DecisionKindFailure, Question: "backend died again",
	}, t0.Add(3*time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendPause(ctx, f.ID, domain.StageOpen, ActorUser, t0.Add(4*time.Second)); err != nil {
		t.Fatal(err)
	}
	open, err = s.OpenDecisions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(open[f.ID]) != 1 || open[f.ID][0].ID != "ask-1" {
		t.Fatalf("OpenDecisions after pause = %+v, want only ask-1", open[f.ID])
	}
}
