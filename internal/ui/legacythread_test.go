package ui

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/exp/golden"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/state"
)

// stretchThread is a retired session whose design stage ran on autopilot,
// which then parked at implement — and where a person came back and
// started talking.
func stretchThread(t *testing.T) *Shell {
	t.Helper()
	m := populatedShell(100, 34)
	m.sel = 4 // FD-044, the retired feature
	id := m.rows[m.sel].F.ID

	base := time.Date(2026, 8, 1, 23, 40, 0, 0, time.UTC)
	tt := func(mins int) time.Time { return base.Add(time.Duration(mins) * time.Minute) }
	enter := func(role string) string {
		p, _ := json.Marshal(map[string]string{"role": role, "model": "claude-sonnet"})
		return string(p)
	}
	exit, _ := json.Marshal(map[string]any{"verdict": "pass", "credits": 180})
	msg := func(author, content string) string {
		p, _ := json.Marshal(map[string]string{"author": author, "content": content})
		return string(p)
	}

	m.sessionEvents[id] = []state.SessionEvent{
		evTookOver("autopilot", tt(0)),
		evGate(domain.StageTodo, domain.StagePlan, state.ActorAutopilot, tt(1)),

		{Kind: state.EventStageEnter, Stage: domain.StagePlan, At: tt(1), Payload: enter("architect")},
		{Kind: state.EventMessage, Stage: domain.StagePlan, At: tt(2), Payload: msg("architect", "spec written.")},
		evAsk("stream rows, don't buffer", state.ActorAutopilot, tt(20)),
		{Kind: state.EventStageExit, Stage: domain.StagePlan, At: tt(24), Payload: string(exit)},
		evGate(domain.StagePlan, domain.StageImplement, state.ActorAutopilot, tt(24)),

		{Kind: state.EventStageEnter, Stage: domain.StageImplement, At: tt(25), Payload: enter("implementer")},
		{Kind: state.EventMessage, Stage: domain.StageImplement, At: tt(30), Payload: msg("implementer", "wired the theme layer through the pane.")},
		evPark(domain.StageImplement, "implement finished, review it", tt(31)),
		{Kind: state.EventMessage, Stage: domain.StageImplement, At: tt(40), Payload: msg("user", "hold on, I want to look at the diff first")},
		{Kind: state.EventMessage, Stage: domain.StageImplement, At: tt(41), Payload: msg("implementer", "sure — nothing else is running.")},
	}
	m.sessionOpen = true
	return m
}

// TestARetiredHistoryDrawsNoStageMachinery: an old session's stages,
// gate crossings and mode changes are not drawn — only what was said and
// done, and one plain line per ask and park.
func TestARetiredHistoryDrawsNoStageMachinery(t *testing.T) {
	m := stretchThread(t)
	out := ansi.Strip(m.threadView(96, 60))
	for _, gone := range []string{"plan · architect", "fresh context", "crossed", "took over", "→ implement"} {
		if strings.Contains(out, gone) {
			t.Errorf("a retired history still draws %q:\n%s", gone, out)
		}
	}
	for _, kept := range []string{"spec written.", "autopilot answered “q?” — stream rows, don't buffer", "parked — implement finished, review it", "hold on, I want to look at the diff first"} {
		if !strings.Contains(out, kept) {
			t.Errorf("a retired history lost %q:\n%s", kept, out)
		}
	}
}

// TestLastSeenMsgMergesMarkMadeDuringLoad is BG-056: Init fires loadRows
// and fetchLastSeen unordered, so a session can be opened and marked read
// before fetchLastSeen's reply lands. That reply must not wipe out the
// mark made in the window — it merges in, taking the max seq per session.
func TestLastSeenMsgMergesMarkMadeDuringLoad(t *testing.T) {
	m := stretchThread(t)
	id := m.rows[m.sel].F.ID
	events := withSeqs(m.sessionEvents[id])
	m.sessionEvents[id] = events

	if m.lastSeen != nil {
		t.Fatal("setup: lastSeen already loaded before markSeen ran")
	}

	// Startup ordering: the session is opened and read before fetchLastSeen's
	// reply lands (loadRows and fetchLastSeen race unordered from Init).
	if cmd := m.markSeen(id, events); cmd != nil {
		cmd()
	}
	// The mark lands in pendingSeen, not lastSeen, while lastSeen is still
	// nil.
	marked := m.pendingSeen[id]
	if marked == 0 {
		t.Fatal("setup: markSeen did not record a mark")
	}

	// fetchLastSeen's reply now arrives, carrying whatever the store held
	// before the in-window mark above was written.
	m.Update(lastSeenMsg{seqs: map[domain.SessionID]int64{}})

	if m.lastSeen[id] != marked {
		t.Fatalf("lastSeen[%s] = %d after fetchLastSeen landed, want %d — the mark made during the startup window was discarded", id, m.lastSeen[id], marked)
	}
}

// TestStretchThreadGolden pins how such a session's history reads: one
// plain list of what was said and done.
func TestStretchThreadGolden(t *testing.T) {
	m := stretchThread(t)
	golden.RequireEqual(t, []byte(ansi.Strip(m.threadView(96, 34))))
}

// TestStretchNarrowGolden is the same session at 56 columns.
func TestStretchNarrowGolden(t *testing.T) {
	m := stretchThread(t)
	golden.RequireEqual(t, []byte(ansi.Strip(m.threadView(56, 34))))
}

// The log rows a legacy session's history is built from.
func evTookOver(mode string, t time.Time) state.SessionEvent {
	p, _ := json.Marshal(state.AutopilotPayload{Event: state.AutopilotTookOver, Mode: mode})
	return state.SessionEvent{Kind: state.EventAutopilot, At: t, Payload: string(p)}
}

func evGate(from, to domain.Stage, actor string, t time.Time) state.SessionEvent {
	p, _ := json.Marshal(map[string]string{"from": string(from), "to": string(to), "actor": actor})
	return state.SessionEvent{Kind: state.EventGate, Stage: from, At: t, Payload: string(p)}
}

func evAsk(answer, by string, t time.Time) state.SessionEvent {
	p, _ := json.Marshal(state.AskPayload{Question: "q?", Answer: answer, By: by})
	return state.SessionEvent{Kind: state.EventAsk, At: t, Payload: string(p)}
}

func evPark(stage domain.Stage, detail string, t time.Time) state.SessionEvent {
	p, _ := json.Marshal(state.ParkPayload{Reason: state.ParkReasonNeedsYou, Detail: detail})
	return state.SessionEvent{Kind: state.EventPark, Stage: stage, At: t, Payload: string(p)}
}

// withSeqs stamps a fixture's events with the seq numbers the store
// would have given them, since the unread mark is a seq and a fixture
// built in memory has none.
func withSeqs(events []state.SessionEvent) []state.SessionEvent {
	for i := range events {
		events[i].Seq = int64(i + 1)
	}
	return events
}
