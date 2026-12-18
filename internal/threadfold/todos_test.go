package threadfold

import (
	"encoding/json"
	"testing"
)

func TestParseTodosShapes(t *testing.T) {
	cases := []struct {
		name, tool, in string
		want           []Todo
	}{
		{
			"claude", "TodoWrite", `{"todos":[{"content":"Ship it","status":"in_progress","activeForm":"Shipping it"},{"content":"Test","status":"pending"},{"content":"Plan","status":"completed"}]}`,
			[]Todo{{"Ship it", "Shipping it", TodoInProgress}, {"Test", "", TodoPending}, {"Plan", "", TodoDone}},
		},
		{"claude mcp prefix", "mcp__x__TodoWrite", `{"todos":[{"content":"a","status":"pending"}]}`, []Todo{{"a", "", TodoPending}}},
		{
			"opencode", "todowrite", `{"todos":[{"content":"a","status":"cancelled","priority":"high"},{"content":"b","status":"in_progress","priority":"low"}]}`,
			[]Todo{{"a", "", TodoDone}, {"b", "", TodoInProgress}},
		},
		{
			"codex", "update_plan", `{"explanation":"x","plan":[{"step":"one","status":"completed"},{"step":"two","status":"in_progress"},{"step":"three","status":"pending"}]}`,
			[]Todo{{"one", "", TodoDone}, {"two", "", TodoInProgress}, {"three", "", TodoPending}},
		},
		{
			"antigravity", "update_steps", `{"steps":[{"title":"Inspect","status":"done"},{"title":"Patch","status":"in_progress"},{"title":"Verify","status":"pending"}]}`,
			[]Todo{{"Inspect", "", TodoDone}, {"Patch", "", TodoInProgress}, {"Verify", "", TodoPending}},
		},
		{
			"channel thread_progress", "mcp__gummi__thread_progress", `{"steps":[{"text":"Reproduce","status":"done"},{"text":"Fix","status":"in_progress"},{"text":"Test","status":"pending"}]}`,
			[]Todo{{"Reproduce", "", TodoDone}, {"Fix", "", TodoInProgress}, {"Test", "", TodoPending}},
		},
		{"unknown status is pending", "TodoWrite", `{"todos":[{"content":"a","status":"???"}]}`, []Todo{{"a", "", TodoPending}}},
		{"item without text skipped", "TodoWrite", `{"todos":[{"status":"pending"},{"content":"a"}]}`, []Todo{{"a", "", TodoPending}}},
		{"not a todo tool", "Bash", `{"todos":[{"content":"a"}]}`, nil},
		{"malformed json", "TodoWrite", `{"todos":[`, nil},
		{"wrong types", "TodoWrite", `{"todos":"nope"}`, nil},
		{"unknown shape", "update_plan", `{"steps":["a"]}`, nil},
		{"empty list", "TodoWrite", `{"todos":[]}`, nil},
		{"no input", "TodoWrite", ``, nil},
	}
	for _, c := range cases {
		got := ParseTodos(c.tool, json.RawMessage(c.in))
		if len(got) != len(c.want) {
			t.Errorf("%s: got %+v, want %+v", c.name, got, c.want)
			continue
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("%s[%d]: got %+v, want %+v", c.name, i, got[i], c.want[i])
			}
		}
	}
}

func TestLatestTodosTakesNewestAndSkipsSubagentsAndJunk(t *testing.T) {
	call := func(tool, in, parent string) ToolCall {
		return ToolCall{Tool: tool, Input: json.RawMessage(in), Parent: parent}
	}
	items := []Item{
		{T: ItemTools, Tools: []ToolCall{call("TodoWrite", `{"todos":[{"content":"old","status":"pending"}]}`, "")}},
		{T: ItemTools, Tools: []ToolCall{
			call("TodoWrite", `{"todos":[{"content":"new","status":"in_progress"}]}`, ""),
			call("TodoWrite", `{"todos":[{"content":"sub","status":"pending"}]}`, "spawn1"),
			call("TodoWrite", `garbage`, ""),
		}},
	}
	got := LatestTodos(items)
	if len(got) != 1 || got[0].Text != "new" {
		t.Fatalf("LatestTodos = %+v, want the newest session-level list", got)
	}
	if LatestTodos(nil) != nil {
		t.Error("no items must give no list")
	}
	if d, n := TodoCounts([]Todo{{Status: TodoDone}, {}, {Status: TodoDone}}); d != 2 || n != 3 {
		t.Errorf("TodoCounts = %d/%d", d, n)
	}
}
