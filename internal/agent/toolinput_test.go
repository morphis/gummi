package agent

import (
	"encoding/json"
	"strings"
	"testing"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
)

func TestBoundToolInput(t *testing.T) {
	if got := boundToolInput(nil); got != nil {
		t.Errorf("nil map = %q, want nil", got)
	}
	if got := boundToolInput(map[string]any{}); got != nil {
		t.Errorf("empty map = %q, want nil", got)
	}

	got := boundToolInput(map[string]any{"file_path": "a.go", "old_string": "foo", "new_string": "bar"})
	if !json.Valid(got) {
		t.Fatalf("got invalid JSON: %q", got)
	}
	var m map[string]string
	if err := json.Unmarshal(got, &m); err != nil || m["file_path"] != "a.go" || m["new_string"] != "bar" {
		t.Errorf("unmarshal = %v, err=%v", m, err)
	}

	// Oversized input is dropped rather than truncated into invalid JSON.
	huge := boundToolInput(map[string]any{"content": strings.Repeat("x", ToolInputCap+100)})
	if huge != nil {
		t.Errorf("oversized input = %d bytes, want nil", len(huge))
	}
}

func TestBoundToolInputRaw(t *testing.T) {
	if got := boundToolInputRaw(nil); got != nil {
		t.Errorf("nil = %q, want nil", got)
	}
	if got := boundToolInputRaw(json.RawMessage("null")); got != nil {
		t.Errorf("null = %q, want nil", got)
	}
	if got := boundToolInputRaw(json.RawMessage("{invalid")); got != nil {
		t.Errorf("invalid = %q, want nil", got)
	}
	if got := boundToolInputRaw(json.RawMessage(`{"a":"` + strings.Repeat("z", ToolInputCap+10) + `"}`)); got != nil {
		t.Errorf("oversized = %d bytes, want nil", len(got))
	}
	valid := boundToolInputRaw(json.RawMessage(`  {"path":"x.go"}  `))
	if string(valid) != `{"path":"x.go"}` {
		t.Errorf("valid = %q, want trimmed json", valid)
	}
}

func TestClaudeAdapterToolInput(t *testing.T) {
	s := &claudeSession{workdir: "/repo"}
	raw := json.RawMessage(`{
		"model": "claude-sonnet-4-5",
		"content": [
			{"type":"tool_use","id":"t1","name":"Edit","input":{"file_path":"/repo/a.go","old_string":"old","new_string":"new"}},
			{"type":"tool_use","id":"t2","name":"MultiEdit","input":{"file_path":"/repo/b.go","edits":[{"old_string":"1","new_string":"2"}]}},
			{"type":"tool_use","id":"t3","name":"Write","input":{"file_path":"/repo/c.go","content":"package c\n"}},
			{"type":"tool_use","id":"t4","name":"TodoWrite","input":{"todos":[{"id":"1","content":"Ship diffs","status":"in_progress"}]}},
			{"type":"tool_use","id":"t5","name":"Write","input":{"file_path":"/repo/big.txt","content":"` + strings.Repeat("a", ToolInputCap+100) + `"}}
		]
	}`)
	evs := s.mapAssistant(raw, "")
	if len(evs) != 5 {
		t.Fatalf("got %d events, want 5", len(evs))
	}
	for i := 0; i < 4; i++ {
		if evs[i].Kind != EventToolCall {
			t.Fatalf("evs[%d].Kind = %v, want EventToolCall", i, evs[i].Kind)
		}
		if len(evs[i].Input) == 0 || !json.Valid(evs[i].Input) {
			t.Errorf("evs[%d] (%s) Input = %q, want valid JSON", i, evs[i].Tool, evs[i].Input)
		}
	}
	// Verify TodoWrite payload survives intact.
	var todo struct {
		Todos []struct {
			ID      string `json:"id"`
			Content string `json:"content"`
			Status  string `json:"status"`
		} `json:"todos"`
	}
	if err := json.Unmarshal(evs[3].Input, &todo); err != nil || len(todo.Todos) != 1 || todo.Todos[0].Content != "Ship diffs" {
		t.Errorf("TodoWrite input = %q, decoded=%+v, err=%v", evs[3].Input, todo, err)
	}
	// Oversized Write drops Input but keeps Tool and Detail.
	if evs[4].Tool != "Write" || evs[4].Detail != "big.txt" || evs[4].Input != nil {
		t.Errorf("oversized Write = Tool=%q Detail=%q InputLen=%d", evs[4].Tool, evs[4].Detail, len(evs[4].Input))
	}
}

func TestOpenCodeAdapterToolInput(t *testing.T) {
	s := &opencodeSession{workdir: "/repo"}
	ev := &ocEvent{
		Type: "tool_use",
		Part: ocPart{
			Tool:   "edit",
			CallID: "oc1",
			State: ocToolState{
				Input: map[string]any{
					"filePath":  "/repo/main.go",
					"oldString": "a",
					"newString": "b",
				},
			},
		},
	}
	var msg strings.Builder
	evs := s.toolCallEvents(ev, &msg)
	if len(evs) != 1 || evs[0].Kind != EventToolCall {
		t.Fatalf("evs = %+v, want 1 EventToolCall", evs)
	}
	if !json.Valid(evs[0].Input) || !strings.Contains(string(evs[0].Input), `"oldString":"a"`) {
		t.Errorf("opencode Input = %q, want valid JSON with oldString", evs[0].Input)
	}
}

func TestCodexAdapterToolInput(t *testing.T) {
	s := &codexSession{
		workdir:      "/repo",
		toolsStarted: map[string]bool{},
	}
	fc := &codexItem{
		Type: "fileChange",
		ID:   "f1",
		Changes: []codexFileChange{
			{
				Path: "foo.go",
				Kind: struct {
					Type string `json:"type"`
				}{Type: "update"},
				Diff: "@@ -1 +1 @@\n-old\n+new\n",
			},
		},
	}
	evs := s.mapItemStarted(fc)
	if len(evs) != 1 || evs[0].Kind != EventToolCall {
		t.Fatalf("fileChange evs = %+v", evs)
	}
	if !json.Valid(evs[0].Input) || !strings.Contains(string(evs[0].Input), `-old\n+new\n`) {
		t.Errorf("fileChange Input = %q", evs[0].Input)
	}

	mcp := &codexItem{
		Type:      "mcpToolCall",
		ID:        "m1",
		Server:    "gummi",
		Tool:      "apply_patch",
		Arguments: json.RawMessage(`{"patch":"*** Begin Patch\n"}`),
	}
	evs = s.mapItemStarted(mcp)
	if len(evs) != 1 || !json.Valid(evs[0].Input) || !strings.Contains(string(evs[0].Input), "Begin Patch") {
		t.Errorf("mcpToolCall evs = %+v", evs)
	}
}

func TestCopilotAdapterToolInput(t *testing.T) {
	s := &copilotSession{
		workdir: "/repo",
		raw:     make(chan Event, 4),
		stop:    make(chan struct{}),
	}
	s.onEvent(copilot.SessionEvent{
		Data: &copilot.ToolExecutionStartData{
			ToolName:   "edit",
			ToolCallID: "cp1",
			Arguments: map[string]any{
				"path":       "/repo/x.go",
				"old_string": "x",
				"new_string": "y",
			},
		},
	})
	select {
	case ev := <-s.raw:
		if ev.Kind != EventToolCall || ev.Tool != "edit" || !json.Valid(ev.Input) {
			t.Fatalf("copilot ev = %+v", ev)
		}
		if !strings.Contains(string(ev.Input), `"new_string":"y"`) {
			t.Errorf("copilot Input = %q", ev.Input)
		}
	default:
		t.Fatal("expected EventToolCall from copilot onEvent")
	}
}

func TestAntigravityAdapterToolInput(t *testing.T) {
	s := &agySession{workdir: "/repo", toolsDone: map[string]bool{}}
	evs := s.mapUpdate(&agyUpdate{
		SessionUpdate: "tool_call",
		ToolCallID:    "a1",
		Name:          "edit_file",
		RawInput: map[string]any{
			"path":       "/repo/a.go",
			"old_string": "foo",
			"new_string": "bar",
		},
	})
	if len(evs) != 1 || evs[0].Kind != EventToolCall || !json.Valid(evs[0].Input) {
		t.Fatalf("antigravity evs = %+v", evs)
	}
	if !strings.Contains(string(evs[0].Input), `"old_string":"foo"`) {
		t.Errorf("antigravity Input = %q", evs[0].Input)
	}
}
