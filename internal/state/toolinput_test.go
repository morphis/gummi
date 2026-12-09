package state

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/morphis/gummi/internal/domain"
)

func TestConversationToolInputRoundTrip(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)

	f := domain.Session{
		ID:        "FF-001",
		Num:       1,
		Kind:      domain.KindFreeform,
		Slug:      "diff-roundtrip",
		Title:     "diff roundtrip",
		Stage:     domain.StageOpen,
		CreatedAt: time.Now().UTC(),
	}
	if err := st.CreateSession(ctx, &f); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	editIn := json.RawMessage(`{"file_path":"a.go","old_string":"x","new_string":"y"}`)
	todoIn := json.RawMessage(`{"todos":[{"id":"1","content":"check","status":"pending"}]}`)
	snap := ConversationSnapshot{
		Session: f.ID,
		Stage:   domain.StageOpen,
		Role:    "implementer",
		State:   "interactive",
		Transcript: []ConversationMessage{
			{Author: "tool", Content: "Edit  a.go", ToolStatus: "ok", ToolInput: editIn},
			{Author: "tool", Content: "TodoWrite", ToolStatus: "ok", ToolInput: todoIn},
			{Author: "tool", Content: "Bash  ls", ToolStatus: "ok"}, // empty ToolInput (legacy shape)
		},
	}
	if err := st.SaveConversation(ctx, snap); err != nil {
		t.Fatalf("SaveConversation: %v", err)
	}
	loaded, err := st.LoadConversations(ctx)
	if err != nil {
		t.Fatalf("LoadConversations: %v", err)
	}
	if len(loaded) != 1 || len(loaded[0].Transcript) != 3 {
		t.Fatalf("loaded = %+v", loaded)
	}
	if string(loaded[0].Transcript[0].ToolInput) != string(editIn) {
		t.Errorf("edit ToolInput = %q, want %q", loaded[0].Transcript[0].ToolInput, editIn)
	}
	if string(loaded[0].Transcript[1].ToolInput) != string(todoIn) {
		t.Errorf("todo ToolInput = %q, want %q", loaded[0].Transcript[1].ToolInput, todoIn)
	}
	if loaded[0].Transcript[2].ToolInput != nil {
		t.Errorf("empty ToolInput = %q, want nil", loaded[0].Transcript[2].ToolInput)
	}
}

func TestPruneStageOutputPrunesToolInputOnPassKeepsOnFail(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)

	f := domain.Session{
		ID:        "FF-002",
		Num:       2,
		Kind:      domain.KindFreeform,
		Slug:      "prune-input",
		Title:     "prune input",
		Stage:     domain.StageOpen,
		CreatedAt: time.Now().UTC(),
	}
	if err := st.CreateSession(ctx, &f); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	passPayload, _ := json.Marshal(ToolPayload{
		Label:  "Edit  a.go",
		Tool:   "Edit",
		Detail: "a.go",
		Input:  json.RawMessage(`{"file_path":"a.go","old_string":"a","new_string":"b"}`),
		Call:   "c-pass",
	})
	failPayload, _ := json.Marshal(ToolPayload{
		Label:  "Edit  b.go",
		Tool:   "Edit",
		Detail: "b.go",
		Input:  json.RawMessage(`{"file_path":"b.go","old_string":"x","new_string":"y"}`),
		Call:   "c-fail",
	})
	passRes, _ := json.Marshal(ToolPayload{Call: "c-pass", MS: 10})
	failRes, _ := json.Marshal(ToolPayload{Call: "c-fail", MS: 20})

	now := time.Now().UTC()
	for _, ev := range []SessionEvent{
		{Session: f.ID, Stage: domain.StageOpen, Kind: EventTool, At: now, Payload: string(passPayload)},
		{Session: f.ID, Stage: domain.StageOpen, Kind: EventToolResult, Status: StatusOK, At: now, Payload: string(passRes)},
		{Session: f.ID, Stage: domain.StageOpen, Kind: EventTool, At: now, Payload: string(failPayload)},
		{Session: f.ID, Stage: domain.StageOpen, Kind: EventToolResult, Status: StatusFail, At: now, Payload: string(failRes), Output: "boom"},
	} {
		if err := st.AppendEvent(ctx, ev); err != nil {
			t.Fatalf("AppendEvent: %v", err)
		}
	}

	if err := st.PruneStageOutput(ctx, f.ID, domain.StageOpen); err != nil {
		t.Fatalf("PruneStageOutput: %v", err)
	}
	evs, err := st.Events(ctx, f.ID)
	if err != nil {
		t.Fatalf("Events: %v", err)
	}
	for _, ev := range evs {
		if ev.Kind != EventTool {
			continue
		}
		var p ToolPayload
		if err := json.Unmarshal([]byte(ev.Payload), &p); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		switch p.Call {
		case "c-pass":
			if len(p.Input) != 0 || p.Detail != "" {
				t.Errorf("passed call not pruned: detail=%q input=%q", p.Detail, p.Input)
			}
		case "c-fail":
			if len(p.Input) == 0 || p.Detail != "b.go" {
				t.Errorf("failed call lost detail/input: detail=%q input=%q", p.Detail, p.Input)
			}
		}
	}
}
