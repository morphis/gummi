package decisions

import (
	"testing"

	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/state"
)

func TestRankPicksWhatStopsTheSessionFirst(t *testing.T) {
	d := func(id, kind string) state.OpenDecision { return state.OpenDecision{ID: id, Kind: kind} }
	tests := []struct {
		name string
		in   []state.OpenDecision
		want string // winning id, "" for none
	}{
		{"none", nil, ""},
		{"idle alone is nobody waiting", []state.OpenDecision{d("i", state.DecisionKindIdle)}, ""},
		{"ask beats everything", []state.OpenDecision{d("f", state.DecisionKindFailure), d("b", state.DecisionKindBudget), d("a", state.DecisionKindAsk)}, "a"},
		{"budget and failure rank together, first wins", []state.OpenDecision{d("f", state.DecisionKindFailure), d("b", state.DecisionKindBudget)}, "f"},
		{"a retired session's old stops never win", []state.OpenDecision{d("g", "gate"), d("v", "verify"), d("c", "conflict")}, ""},
		{"unknown kinds never win", []state.OpenDecision{d("x", "mystery"), d("b", state.DecisionKindBudget)}, "b"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := Rank(tt.in)
			if ok != (tt.want != "") || got.ID != tt.want {
				t.Fatalf("Rank = %q, %v; want %q", got.ID, ok, tt.want)
			}
		})
	}
}

func TestAttentionLanes(t *testing.T) {
	tests := []struct {
		kind string
		lane Lane
		ok   bool
	}{
		{state.DecisionKindAsk, LaneQuestion, true},
		{state.DecisionKindBudget, LaneBudget, true},
		{state.DecisionKindFailure, LaneFailure, true},
		{state.DecisionKindIdle, "", false},
		{"gate", "", false},
		{"verify", "", false},
		{"conflict", "", false},
		{"mystery", "", false},
	}
	for _, tt := range tests {
		lane, ok := Attention(tt.kind)
		if lane != tt.lane || ok != tt.ok {
			t.Errorf("Attention(%q) = %q, %v; want %q, %v", tt.kind, lane, ok, tt.lane, tt.ok)
		}
	}
}

// A question restored after its run ended offers only the chat row — its
// options died with the process — and the row says so, rather than
// reading as all the agent ever offered.
func TestARestoredAskSaysWhyOnlyTheChatRowIsLeft(t *testing.T) {
	got := AskOptions(&engine.Ask{Question: "Flag or config file?", Restored: true})
	if len(got) != 1 || !got[0].Chat || got[0].Detail != ChatDetailRestored {
		t.Errorf("restored ask offers %+v, want the chat row naming the lost options", got)
	}
	live := AskOptions(&engine.Ask{Question: "Flag or config file?"})
	if live[0].Detail != ChatDetail {
		t.Errorf("a live ask with no options reads %q, want the ordinary chat row", live[0].Detail)
	}
}

func TestAskOptionsEndInTheChatRow(t *testing.T) {
	ask := &engine.Ask{Question: "Persist where?", Options: []engine.AskOption{
		{Label: "per-device", Detail: "local only"}, {Label: "synced"},
	}}
	got := AskOptions(ask)
	if len(got) != 3 {
		t.Fatalf("got %d options, want 2 real + the chat row: %+v", len(got), got)
	}
	if got[0] != (Option{Label: "per-device", Detail: "local only"}) || got[1].Chat {
		t.Errorf("real options reshaped: %+v", got[:2])
	}
	if chat := got[len(ask.Options)]; !chat.Chat || chat.Label != ChatLabel || chat.Detail != ChatDetail {
		t.Errorf("row at len(ask.Options) = %+v, want the chat row", chat)
	}
}

func TestAnswerText(t *testing.T) {
	single := &engine.Ask{Options: []engine.AskOption{{Label: "a"}, {Label: "b"}}}
	multi := &engine.Ask{MultiPick: true, Options: []engine.AskOption{{Label: "a"}, {Label: "b"}, {Label: "c"}}}
	tests := []struct {
		name   string
		ask    *engine.Ask
		cursor int
		picked map[int]bool
		want   string
	}{
		{"cursor on an option", single, 1, nil, "b"},
		{"cursor on the chat row", single, 2, nil, ""},
		{"negative cursor", single, -1, nil, ""},
		{"multi joins picks in option order", multi, 0, map[int]bool{2: true, 0: true}, "a, c"},
		{"a picked chat row adds nothing", multi, 1, map[int]bool{3: true}, "b"},
		{"multi with nothing picked takes the cursor", multi, 2, nil, "c"},
	}
	for _, tt := range tests {
		if got := AnswerText(tt.ask, tt.cursor, tt.picked); got != tt.want {
			t.Errorf("%s: AnswerText = %q, want %q", tt.name, got, tt.want)
		}
	}
}

// TestDecisionPermissionRanksWithAsk: a guarded tool call's decision rides
// the ask lane — it ranks where an ask ranks, and its options are
// gummi's own approve/deny wording, with the free-form row after them
// like every ask has.
func TestDecisionPermissionRanksWithAsk(t *testing.T) {
	ask := &engine.Ask{Question: "Allow bash — make test?", Options: engine.PermissionAskOptions()}
	opts := AskOptions(ask)
	if len(opts) != 3 {
		t.Fatalf("options = %+v, want approve, deny and the chat row", opts)
	}
	if opts[0].Label != engine.PermissionApproveLabel || opts[1].Label != engine.PermissionDenyLabel {
		t.Errorf("options = %+v, want approve then deny", opts[:2])
	}
	if opts[0].Chat || opts[1].Chat || !opts[2].Chat {
		t.Errorf("chat row = %+v, want it on the appended row alone", opts)
	}
	// the ruling is the option's own label
	if got := AnswerText(ask, 0, nil); got != engine.PermissionApproveLabel {
		t.Errorf("approve answer = %q", got)
	}
	if got := AnswerText(ask, 1, nil); got != engine.PermissionDenyLabel {
		t.Errorf("deny answer = %q", got)
	}
	// it ranks in the ask lane: a question lane decision, ahead of a
	// budget stop's, and the attention lane is the question's
	decs := []state.OpenDecision{
		{ID: "budget", Kind: state.DecisionKindBudget, Question: "top up?"},
		{ID: "perm", Kind: state.DecisionKindAsk, Question: ask.Question},
	}
	winner, ok := Rank(decs)
	if !ok || winner.ID != "perm" {
		t.Errorf("Rank = %+v (ok=%v), want the permission ahead of the budget stop", winner, ok)
	}
	lane, ok := Attention(string(state.DecisionKindAsk))
	if !ok || lane != LaneQuestion {
		t.Errorf("Attention = (%v, %v), want the question lane", lane, ok)
	}
}
