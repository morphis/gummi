package threadfold

import (
	"encoding/json"
	"strings"

	"github.com/morphis/gummi/internal/agent"
)

// TodoStatus is where one item of an agent's todo / plan list stands.
type TodoStatus int

const (
	TodoPending TodoStatus = iota
	TodoInProgress
	TodoDone
)

// Todo is one item of an agent's todo / plan list. Active is the
// present-tense phrasing some backends send alongside the imperative text
// (claude's activeForm); empty when there is none.
type Todo struct {
	Text   string
	Active string
	Status TodoStatus
}

// IsTodoTool reports whether tool is a backend's todo / plan call:
// claude TodoWrite, opencode todowrite, codex update_plan, antigravity
// update_steps, or gummi's thread_progress channel tool.
func IsTodoTool(tool string) bool {
	switch agent.NormalizeToolName(tool) {
	case "todowrite", "todo_write", "update_plan", "update_steps", "thread_progress":
		return true
	}
	return false
}

// ParseTodos reads one todo-family call's structured input into its list.
// It returns nil for any other tool and for unknown, empty or malformed
// shapes, so a face shows no panel rather than a wrong one. The shapes:
//
//	claude      TodoWrite       {todos:[{content,status,activeForm}]}
//	opencode    todowrite       {todos:[{content,status,priority}]}
//	codex       update_plan     {plan:[{step,status}]}
//	antigravity update_steps    {steps:[{title,status}]}
//	gummi       thread_progress {steps:[{text,status}]}
func ParseTodos(tool string, input json.RawMessage) []Todo {
	if len(input) == 0 || !IsTodoTool(tool) {
		return nil
	}
	var args struct {
		Todos []map[string]any `json:"todos"`
		Plan  []map[string]any `json:"plan"`
		Steps []map[string]any `json:"steps"`
	}
	if err := json.Unmarshal(input, &args); err != nil {
		return nil
	}
	raw := args.Todos
	if len(raw) == 0 {
		raw = args.Plan
	}
	if len(raw) == 0 {
		raw = args.Steps
	}
	var out []Todo
	for _, it := range raw {
		text := todoString(it, "content", "step", "text", "title")
		if text == "" {
			continue
		}
		out = append(out, Todo{
			Text:   text,
			Active: todoString(it, "activeForm", "active_form"),
			Status: todoStatus(todoString(it, "status")),
		})
	}
	return out
}

// TodoCounts returns how many items are done and the list's length.
func TodoCounts(todos []Todo) (done, total int) {
	for _, t := range todos {
		if t.Status == TodoDone {
			done++
		}
	}
	return done, len(todos)
}

// LatestTodos returns the list from the most recent todo-family call among
// items, or nil when there is none. A call with an unreadable shape is
// skipped over, so one odd payload does not hide an earlier good list.
func LatestTodos(items []Item) []Todo {
	for i := len(items) - 1; i >= 0; i-- {
		for j := len(items[i].Tools) - 1; j >= 0; j-- {
			c := items[i].Tools[j]
			if c.Parent != "" {
				continue // a subagent's own plan is not the session's
			}
			if t := ParseTodos(c.Tool, c.Input); len(t) > 0 {
				return t
			}
		}
	}
	return nil
}

func todoString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := m[k].(string); ok {
			if s = strings.TrimSpace(s); s != "" {
				return s
			}
		}
	}
	return ""
}

func todoStatus(s string) TodoStatus {
	switch strings.ToLower(strings.NewReplacer("-", "_", " ", "_").Replace(s)) {
	case "in_progress", "inprogress", "active", "running":
		return TodoInProgress
	case "completed", "complete", "done", "cancelled", "canceled":
		return TodoDone
	}
	return TodoPending
}
