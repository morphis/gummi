package webapi

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/charmbracelet/x/exp/golden"
)

func TestLiveShape(t *testing.T) {
	golden.RequireEqual(t, marshal(t, Live{
		Busy: true, Verb: "asking",
		Consult: &Conversation{
			Busy: true, Notice: "consult is not confined on copilot: it can write to the checkout",
			Verb: "thinking", Turns: []Turn{{Author: "you", Text: "why two funcs?"}, {Author: "thinking", Text: "one per backend"}},
			Tool:  &ToolCall{Tool: "Read", Label: "Read  main.go", Detail: "main.go", Status: "running"},
			Spent: 0.5, Model: "claude-opus", Context: &AgentContext{Tokens: 41000, Limit: 200000},
			Queued: []string{"also fix the docs"}, Watches: []string{"w1 · go test ./... | grep FAIL"},
			Objective: &Objective{Text: "the parser is under 10ms", Check: "go test ./parser", State: "active", Turns: 3, Cap: 20, Note: "the lexer is still slow", Auditing: true},
		},
		Freeform: &Conversation{
			Role: "implementer", Streaming: "Running the te", Omitted: 340,
			Turns: []Turn{
				{Author: "you", Text: "keep it small", Time: at},
				{Author: "tool", Tool: &ToolCall{Tool: "Read", Label: "Read  main.go", Detail: "main.go", Status: "ok"}},
			},
		},
	}))
}

func TestLiveEarlierShape(t *testing.T) {
	golden.RequireEqual(t, marshal(t, Earlier{
		From: 140, Omitted: 340,
		Turns: []Turn{{Author: "you", Text: "start with the parser", Time: at}, {Author: "implementer", Text: "Reading it now."}},
	}))
}

func TestSessionStatsShape(t *testing.T) {
	golden.RequireEqual(t, marshal(t, SessionStats{
		ID: "FF-012", Title: "Dark mode", Kind: "freeform",
		Passes: []StatPass{
			{
				Model:   "gpt-5",
				Started: at, Ended: at, Turns: 4, Tools: 9, Credits: 3.5,
				Tokens: Tokens{Input: 1200, Cached: 800, Output: 300}, ContextPeak: 41000, ContextLimit: 200000,
			},
			{Started: at, Turns: 2, Tools: 5, ToolFails: 1, Credits: 1.25, Reconstructed: true},
		},
		Money: StatMoney{
			Credits: 5.25, Estimated: 0.5, Elsewhere: 0.5,
			ByModel: []Bucket{{Name: "gpt-5", Credits: 4.75}, {Name: "unknown", Credits: 0.5}},
		},
		Clock: StatClock{AgentMs: 60000, OnYouMs: 120000, IdleMs: 30000, ElapsedMs: 210000},
		Hands: StatHands{
			Turns: 6, ToolCalls: 14, ToolFails: 1,
			Tools: []StatToolUse{
				{Name: "read", Calls: 9, TotalMs: 40},
				{Name: "run", Calls: 5, Fails: 1, Detail: "go test ./...", TotalMs: 2100},
			},
			Skills:    []StatToolUse{{Name: "skill", Calls: 2, Detail: "gummi-go-verify"}},
			Subagents: []StatToolUse{{Name: "task", Calls: 1, Detail: "where do the stats render"}},
			Checks:    []StatCheckRun{{Name: "build", Runs: 3, Fails: 1, Excused: true}},
		},
		Judgment: StatJudgment{
			Asks:  StatAnswered{Total: 1, ByYou: 1},
			Parks: []StatPark{{Reason: "verify failed", Detail: "1 of 3 checks failed", At: at}},
		},
		Envelope: StatEnvelope{Credits: 2000, Left: 1994.75},
	}))
}

// The nil-vs-empty distinction on hands.tools must survive the wire: a
// nil Tools marshals absent — the backend records no tool calls — and an
// empty one marshals []. omitempty would collapse the two, so the field
// is omitzero and this is the test that holds it to that.
func TestSessionStatsToolsNilVsEmpty(t *testing.T) {
	var hands map[string]json.RawMessage
	if err := json.Unmarshal(marshal(t, SessionStats{ID: "FD-012", Hands: StatHands{Turns: 2}}), &hands); err != nil {
		t.Fatal(err)
	}
	var h map[string]json.RawMessage
	if err := json.Unmarshal(hands["hands"], &h); err != nil {
		t.Fatal(err)
	}
	if _, ok := h["tools"]; ok {
		t.Errorf("a nil Tools must marshal absent, got %s", hands["hands"])
	}
	empty := marshal(t, SessionStats{ID: "FD-012", Hands: StatHands{Tools: []StatToolUse{}}})
	if !strings.Contains(string(empty), `"tools": []`) {
		t.Errorf("an empty non-nil Tools must marshal as [], got %s", empty)
	}
}

func TestFleetShape(t *testing.T) {
	golden.RequireEqual(t, marshal(t, Fleet{
		From: at, To: at, Credits: 12,
		ByModel: []Bucket{{Name: "gpt-5", Credits: 12}},
		AgentMs: 3600000, OnYouMs: 600000, IdleMs: 60000, ElapsedMs: 4260000, Running: 1, PeakLanes: 2,
		Tokens:  Tokens{Input: 1200, Cached: 800, Output: 300},
		Busiest: &Busiest{From: at, LenMs: 3600000, AgentMs: 3000000},
		Lanes: []Lane{{
			ID: "FF-012", Title: "Dark mode", Kind: "freeform", Credits: 12, Running: true, OpenWaitFrom: at,
			Tokens: Tokens{Input: 1200, Cached: 800, Output: 300},
			Blocks: []Span{{From: at, To: at}, {From: at}}, Waits: []Span{{From: at, To: at}}, ClosedAt: at,
		}},
		AllTimeCredits: 40, AllTimeSessions: 5,
		Curator: &FleetCurator{
			Credits: 3, Runs: 1, Running: true, AllTimeCredits: 9, AllTimeRuns: 4,
			Blocks: []Span{{From: at, To: at}, {From: at}},
		},
	}))
}
