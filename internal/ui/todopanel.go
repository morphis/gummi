package ui

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/state"
	"github.com/morphis/gummi/internal/threadfold"
	"github.com/morphis/gummi/internal/ui/theme"
)

// The agent's todo / plan panel: the latest todo-family call of the session
// (claude TodoWrite, opencode todowrite, codex update_plan) drawn as a
// compact block pinned above the composer. The parser is threadfold's so
// the web face can share it; the drawing is this face's.

const (
	// todoMaxRows caps the item rows (the "+N more" line included).
	todoMaxRows = 6
	// todoMinHeight is the shortest page that has room for the panel at
	// all; below it the panel is dropped, never the composer or a decision.
	todoMinHeight = 16
)

// todoCache remembers the list parsed from a session's stored events, keyed
// by how many there were, so the fold does not rerun every frame.
type todoCache struct {
	id    domain.SessionID
	n     int
	sig   uint64
	todos []threadfold.Todo
	ok    bool
}

func (m *Shell) todoKeyHint() string {
	if m.zellij {
		return "f10"
	}
	return "alt+t"
}

// toggleTodos folds or unfolds the panel (sticky, like the outputs toggle).
func (m *Shell) toggleTodos() { m.todoCollapsed = !m.todoCollapsed }

// todoBinding is the row the session page's tables carry for the panel; it
// reaches the bar only while a panel is on screen.
func (m *Shell) todoBinding() binding {
	label, help := "hide todos", "fold the agent's todo list down to its header"
	if m.todoCollapsed {
		label, help = "show todos", "unfold the agent's todo list above the composer"
	}
	return binding{key: m.todoKeyHint(), label: label, help: help, bar: m.todoShown}
}

// liveTodos is the newest todo list in a live transcript, nil when none.
func liveTodos(msgs []engine.Message) []threadfold.Todo {
	for i := len(msgs) - 1; i >= 0; i-- {
		msg := msgs[i]
		if msg.Author != engine.AuthorTool || msg.Parent != "" {
			continue
		}
		if t := threadfold.ParseTodos(msg.Tool, msg.ToolInput); len(t) > 0 {
			return t
		}
	}
	return nil
}

// storedTodos is the newest list in a session's stored events (cached).
func (m *Shell) storedTodos(id domain.SessionID, events []state.SessionEvent) []threadfold.Todo {
	if len(events) == 0 {
		return nil
	}
	sig := eventsCacheHash(events)
	if m.todoMemo.ok && m.todoMemo.id == id && m.todoMemo.n == len(events) && m.todoMemo.sig == sig {
		return m.todoMemo.todos
	}
	t := threadfold.LatestTodos(threadfold.Items(events))
	m.todoMemo = todoCache{id: id, n: len(events), sig: sig, todos: t, ok: true}
	return t
}

// sessionTodos picks the list to show: the live transcript's, else the
// stored history's, else a remote attach's folded items.
func (m *Shell) sessionTodos(r sessionRow, live []threadfold.Todo) []threadfold.Todo {
	if len(live) > 0 {
		return live
	}
	if m.remote != nil && !r.F.IsFreeform() {
		var items []threadfold.Item
		for _, it := range m.remote.threads[r.F.ID] {
			items = append(items, webItemToThreadfold(it))
		}
		return threadfold.LatestTodos(items)
	}
	return m.storedTodos(r.F.ID, r.Events)
}

// todoVisible is false for an empty list and for one that is all done once
// the turn has ended.
func todoVisible(todos []threadfold.Todo, busy bool) bool {
	if len(todos) == 0 {
		return false
	}
	done, total := threadfold.TodoCounts(todos)
	return busy || done < total
}

// todoPanelLines draws the panel in at most maxLines rows of width w, or
// nothing when it cannot fit even folded.
func todoPanelLines(s *theme.Styles, todos []threadfold.Todo, collapsed bool, keyHint string, w, maxLines int) []string {
	if len(todos) == 0 || maxLines < 1 || w < 8 {
		return nil
	}
	done, total := threadfold.TodoCounts(todos)
	title := fmt.Sprintf("Todo %d/%d", done, total)
	verb := " hide"
	if collapsed {
		verb = " show"
	}
	head := s.Muted.Bold(true).Render(title)
	if hint := keyHint + verb; ansi.StringWidth(title)+2+ansi.StringWidth(hint) <= w {
		head += "  " + s.Faint.Render(hint)
	}
	out := []string{head}
	if collapsed || maxLines < 2 {
		return out
	}

	// Pick which items fit: in progress first, then pending in list order,
	// then done; shown again in list order. "+N more" costs a row.
	capRows := min(todoMaxRows, maxLines-1)
	pick := make(map[int]bool, capRows)
	choose := func(budget int) {
		clear(pick)
		for _, st := range []threadfold.TodoStatus{threadfold.TodoInProgress, threadfold.TodoPending, threadfold.TodoDone} {
			for i, t := range todos {
				if len(pick) >= budget {
					return
				}
				if t.Status == st {
					pick[i] = true
				}
			}
		}
	}
	choose(capRows)
	showMore := false
	if len(pick) < len(todos) {
		if capRows >= 2 {
			capRows--
			choose(capRows)
			showMore = true
		}
	}
	for i, t := range todos {
		if !pick[i] {
			continue
		}
		out = append(out, todoRow(s, t, w))
	}
	if showMore {
		if hidden := len(todos) - len(pick); hidden > 0 {
			out = append(out, "  "+s.Faint.Render(fmt.Sprintf("+%d more", hidden)))
		}
	}
	return out
}

func todoRow(s *theme.Styles, t threadfold.Todo, w int) string {
	text := sanitize(strings.Join(strings.Fields(t.Text), " "))
	avail := max(w-4, 4)
	switch t.Status {
	case threadfold.TodoDone:
		return "  " + s.Faint.Render(ansi.Truncate("✓ "+text, avail, "…"))
	case threadfold.TodoInProgress:
		if a := sanitize(strings.Join(strings.Fields(t.Active), " ")); a != "" {
			text = a
		}
		return "  " + s.Info.Bold(true).Render(ansi.Truncate("▸ "+text, avail, "…"))
	default:
		return "  " + s.Base.Render(ansi.Truncate("○ "+text, avail, "…"))
	}
}

// todoCallLabel rewrites a todo call's activity line to a short summary
// ("TodoWrite  updated todos · 3/7 done"); any other call, or one whose
// input is unreadable, keeps its label.
func todoCallLabel(tool, label string, input json.RawMessage) string {
	todos := threadfold.ParseTodos(tool, input)
	if len(todos) == 0 {
		return label
	}
	name := strings.TrimSpace(tool)
	if name == "" {
		name, _, _ = strings.Cut(label, "  ")
	}
	done, total := threadfold.TodoCounts(todos)
	return fmt.Sprintf("%s  updated todos · %d/%d done", name, done, total)
}
