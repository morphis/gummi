package ui

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/state"
	"github.com/morphis/gummi/internal/threadfold"
)

func sevenTodos() []threadfold.Todo {
	return []threadfold.Todo{
		{Text: "read the code", Status: threadfold.TodoDone},
		{Text: "write the parser", Status: threadfold.TodoDone},
		{Text: "write the panel", Active: "Writing the panel", Status: threadfold.TodoInProgress},
		{Text: "wire the key", Status: threadfold.TodoPending},
		{Text: "write tests", Status: threadfold.TodoPending},
		{Text: "run the linter", Status: threadfold.TodoPending},
		{Text: "commit", Status: threadfold.TodoPending},
	}
}

func TestTodoPanelContentAndCap(t *testing.T) {
	s := m0Styles()
	lines := todoPanelLines(s, sevenTodos(), false, "alt+t", 60, todoMaxRows+1)
	plain := ansi.Strip(strings.Join(lines, "\n"))
	for _, want := range []string{"Todo 2/7", "alt+t hide", "▸ Writing the panel", "○ wire the key", "+"} {
		if !strings.Contains(plain, want) {
			t.Errorf("panel lacks %q:\n%s", want, plain)
		}
	}
	if len(lines) > todoMaxRows+1 {
		t.Errorf("panel is %d rows, cap is %d", len(lines), todoMaxRows+1)
	}
	if strings.Contains(plain, "read the code") {
		t.Errorf("done items outrank pending ones under the cap:\n%s", plain)
	}
	if !strings.Contains(plain, "more") {
		t.Errorf("hidden items are not counted:\n%s", plain)
	}
}

func TestTodoPanelNarrowWidthsNeverOverflow(t *testing.T) {
	s := m0Styles()
	long := sevenTodos()
	long[2].Active = strings.Repeat("a very long active form ", 6)
	for _, w := range []int{60, 36, 20, 12} {
		for _, l := range todoPanelLines(s, long, false, "alt+t", w, 8) {
			if got := ansi.StringWidth(l); got > w {
				t.Errorf("width %d: row is %d cells: %q", w, got, ansi.Strip(l))
			}
		}
	}
}

func TestTodoPanelCollapsedAndTinyRoom(t *testing.T) {
	s := m0Styles()
	c := todoPanelLines(s, sevenTodos(), true, "alt+t", 60, 8)
	if len(c) != 1 || !strings.Contains(ansi.Strip(c[0]), "Todo 2/7") || !strings.Contains(ansi.Strip(c[0]), "show") {
		t.Errorf("collapsed panel = %q, want one header row offering show", c)
	}
	if got := todoPanelLines(s, sevenTodos(), false, "alt+t", 60, 1); len(got) != 1 {
		t.Errorf("one row of room should give the header only, got %d", len(got))
	}
	if todoPanelLines(s, sevenTodos(), false, "alt+t", 60, 0) != nil {
		t.Error("no room must draw nothing")
	}
}

func TestTodoVisibleHiddenWhenCompleteAndIdle(t *testing.T) {
	all := []threadfold.Todo{{Text: "a", Status: threadfold.TodoDone}}
	if todoVisible(nil, true) {
		t.Error("an empty list must hide")
	}
	if todoVisible(all, false) {
		t.Error("a finished list with the turn ended must hide")
	}
	if !todoVisible(all, true) {
		t.Error("a finished list stays while the turn runs")
	}
	if !todoVisible(sevenTodos(), false) {
		t.Error("unfinished items stay after the turn ends")
	}
}

func TestTodoCallLabelSummarises(t *testing.T) {
	in := json.RawMessage(`{"todos":[{"content":"a","status":"completed"},{"content":"b","status":"pending"},{"content":"c","status":"pending"}]}`)
	if got := todoCallLabel("TodoWrite", "TodoWrite  {raw}", in); got != "TodoWrite  updated todos · 1/3 done" {
		t.Errorf("label = %q", got)
	}
	if got := todoCallLabel("Bash", "Bash  ls", in); got != "Bash  ls" {
		t.Errorf("non-todo label changed: %q", got)
	}
	if got := todoCallLabel("TodoWrite", "TodoWrite  x", json.RawMessage(`nope`)); got != "TodoWrite  x" {
		t.Errorf("malformed input must keep the label, got %q", got)
	}
}

func todoEvents(t *testing.T, m *Shell, list string, status string) {
	t.Helper()
	pl, _ := json.Marshal(state.ToolPayload{Label: "TodoWrite  x", Tool: "TodoWrite", Input: json.RawMessage(list)})
	id := m.rows[m.sel].F.ID
	m.sessionEvents = map[domain.SessionID][]state.SessionEvent{id: {
		{Session: id, Kind: state.EventStageEnter, At: fixedTime},
		{Session: id, Kind: state.EventTool, Status: status, At: fixedTime, Payload: string(pl)},
	}}
}

func TestTodoPanelOnSessionPage(t *testing.T) {
	list := `{"todos":[{"content":"alpha","status":"in_progress","activeForm":"Doing alpha"},{"content":"beta","status":"pending"}]}`
	for _, w := range []int{100, 60} {
		m := freeformShell(t, w, 30, true)
		todoEvents(t, m, list, state.StatusOK)
		view := ansi.Strip(m.threadView(w, 30))
		for _, want := range []string{"Todo 0/2", "▸ Doing alpha", "○ beta"} {
			if !strings.Contains(view, want) {
				t.Errorf("w=%d: page lacks %q:\n%s", w, want, view)
			}
		}
		if !m.todoShown {
			t.Errorf("w=%d: todoShown not set", w)
		}
		for _, l := range strings.Split(m.threadView(w, 30), "\n") {
			if ansi.StringWidth(l) > w {
				t.Errorf("w=%d: row overflows (%d cells)", w, ansi.StringWidth(l))
			}
		}
		// the panel sits above the composer
		if strings.Index(view, "Todo 0/2") > strings.Index(view, "╭") && strings.Contains(view, "╭") {
			t.Logf("panel is below a frame corner at w=%d (header frame?)", w)
		}

		// collapse toggle
		m.toggleTodos()
		view = ansi.Strip(m.threadView(w, 30))
		if !strings.Contains(view, "Todo 0/2") || strings.Contains(view, "Doing alpha") {
			t.Errorf("w=%d: collapsed page wrong:\n%s", w, view)
		}
		m.toggleTodos()
		if !strings.Contains(ansi.Strip(m.threadView(w, 30)), "Doing alpha") {
			t.Errorf("w=%d: second toggle did not reopen", w)
		}
	}
}

func TestTodoPanelHiddenWhenCompleteOrShort(t *testing.T) {
	done := `{"todos":[{"content":"alpha","status":"completed"}]}`
	m := freeformShell(t, 80, 30, true)
	todoEvents(t, m, done, state.StatusOK)
	if v := ansi.Strip(m.threadView(80, 30)); strings.Contains(v, "Todo ") || m.todoShown {
		t.Errorf("complete list drawn after the turn ended:\n%s", v)
	}
	open := `{"todos":[{"content":"alpha","status":"pending"}]}`
	m = freeformShell(t, 80, todoMinHeight-1, true)
	todoEvents(t, m, open, state.StatusOK)
	if v := ansi.Strip(m.threadView(80, todoMinHeight-1)); strings.Contains(v, "Todo ") {
		t.Errorf("panel drawn on a page too short for it:\n%s", v)
	}
}

func TestTodoKeyFlipsPanel(t *testing.T) {
	m := freeformShell(t, 80, 30, true)
	if m.todoCollapsed {
		t.Fatal("starts collapsed")
	}
	m.toggleTodos()
	if !m.todoCollapsed {
		t.Fatal("toggle did not collapse")
	}
	if got := m.todoBinding().key; got != "alt+t" {
		t.Errorf("hint key = %q", got)
	}
	m.SetZellij(true)
	if got := m.todoBinding().key; got != "f10" {
		t.Errorf("zellij hint key = %q, want f10", got)
	}
}

func TestHistoryActivityLineShowsTodoSummary(t *testing.T) {
	c := threadfold.ToolCall{
		Tool: "TodoWrite", Label: `TodoWrite  {"todos":[...]}`, Status: state.StatusOK,
		Input: json.RawMessage(`{"todos":[{"content":"a","status":"completed"},{"content":"b","status":"pending"}]}`),
	}
	lines := historyItemLines(m0Styles(), threadfold.Item{T: threadfold.ItemTools, Tools: []threadfold.ToolCall{c}}, 80, true)
	got := ansi.Strip(strings.Join(lines, "\n"))
	if !strings.Contains(got, "updated todos · 1/2 done") || strings.Contains(got, `{"todos"`) {
		t.Errorf("activity line = %q", got)
	}
}

// TestTodoPanelKeepsThreadEndVisible: the scroll bound is cached per page
// shape, and the panel (shown, folded, absent) changes the body's window; the
// last line of the thread must stay at the bottom, with nothing scrolled past
// it, in every state.
func TestTodoPanelKeepsThreadEndVisible(t *testing.T) {
	list := `{"todos":[{"content":"alpha","status":"in_progress"},{"content":"beta","status":"pending"},{"content":"gamma","status":"pending"}]}`
	const w, h = 100, 30
	m := freeformShell(t, w, h, true)
	id := m.rows[m.sel].F.ID
	pl, _ := json.Marshal(state.ToolPayload{Label: "TodoWrite  x", Tool: "TodoWrite", Input: json.RawMessage(list)})
	evs := []state.SessionEvent{{Session: id, Kind: state.EventStageEnter, At: fixedTime}}
	for i := 0; i < 60; i++ {
		evs = append(evs, state.SessionEvent{
			Session: id, Kind: state.EventMessage, At: fixedTime,
			Payload: fmt.Sprintf(`{"author":"assistant","content":"thread line %02d"}`, i),
		})
	}
	evs = append(evs, state.SessionEvent{Session: id, Kind: state.EventTool, Status: state.StatusOK, At: fixedTime, Payload: string(pl)},
		state.SessionEvent{Session: id, Kind: state.EventMessage, At: fixedTime, Payload: `{"author":"assistant","content":"the very last line"}`})
	m.sessionEvents = map[domain.SessionID][]state.SessionEvent{id: evs}

	check := func(name string) {
		t.Helper()
		m.threadScroll = 0
		view := ansi.Strip(m.threadView(w, h))
		if !strings.Contains(view, "the very last line") {
			t.Errorf("%s: last line not visible at scroll 0:\n%s", name, view)
		}
		// scroll all the way up and back: the clamp must be exact
		max := m.maxThreadScroll(w, h)
		m.threadScroll = max
		up := ansi.Strip(m.threadView(w, h))
		if strings.Contains(up, "the very last line") && max > 0 && !strings.Contains(up, "thread line 59") {
			t.Logf("%s: still at end when fully scrolled up?", name)
		}
		m.threadScroll = 0
		if again := m.maxThreadScroll(w, h); again != max {
			t.Errorf("%s: max changed %d -> %d", name, max, again)
		}
	}
	m.threadView(w, h)
	if !m.todoShown {
		t.Fatal("panel not shown")
	}
	shownMax := m.maxThreadScroll(w, h)
	check("shown")
	m.toggleTodos()
	// no render in between: the cached bound must not be the shown panel's
	foldedMax := m.maxThreadScroll(w, h)
	check("folded")
	if foldedMax >= shownMax {
		t.Errorf("folding the panel frees body rows: max scroll %d should be below %d", foldedMax, shownMax)
	}
	m.toggleTodos()
	if got := m.maxThreadScroll(w, h); got != shownMax {
		t.Errorf("unfolded max %d, want %d", got, shownMax)
	}
}
