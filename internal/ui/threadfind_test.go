package ui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/exp/golden"

	"github.com/morphis/gummi/internal/agent"
)

const findReply = "Here is the plan for the needle.\n\n```go\nfunc needle() int {\n\treturn 1\n}\n```\n\nThen a second needle in prose, and:\n\n```sh\nmake needle\n```"

func findWorkspace(t *testing.T) *Shell {
	t.Helper()
	m, eng := sessionWorkspace(t, &agent.Fake{
		Responder: func(_ agent.SessionOpts, _ string) []agent.Event {
			return []agent.Event{{Kind: agent.EventMessage, Text: findReply}, {Kind: agent.EventIdle}}
		},
	})
	settleChat(t, eng)
	return pump(t, m, nil)
}

func ctrl(c rune) tea.KeyPressMsg { return tea.KeyPressMsg{Code: c, Mod: tea.ModCtrl} }
func alt(c rune) tea.KeyPressMsg  { return tea.KeyPressMsg{Code: c, Mod: tea.ModAlt} }

func clipText(t *testing.T, cmd tea.Cmd) string {
	t.Helper()
	if cmd == nil {
		t.Fatal("no clipboard command")
	}
	return fmt.Sprint(cmd())
}

func TestThreadSearchCountsAndSteps(t *testing.T) {
	m := findWorkspace(t)
	m = press(t, m, ctrl('f'))
	m = typeString(t, m, "needle")
	view := ansi.Strip(m.threadView(100, 40))
	if !strings.Contains(view, "search needle") || !strings.Contains(view, "1/") {
		t.Fatalf("search line missing:\n%s", view)
	}
	n := len(m.find.matches)
	if n != 4 {
		t.Fatalf("matches = %d, want 4", n)
	}
	m = press(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.find.mode != findNav || m.find.cur != 1 {
		t.Fatalf("enter should step: mode=%v cur=%d", m.find.mode, m.find.cur)
	}
	m = press(t, m, tea.KeyPressMsg{Code: 'N', Text: "N"})
	m = press(t, m, tea.KeyPressMsg{Code: 'N', Text: "N"})
	if m.find.cur != n-1 {
		t.Fatalf("N should wrap to last, cur=%d", m.find.cur)
	}
	_ = m.threadView(100, 40)
	if !strings.Contains(ansi.Strip(m.threadView(100, 40)), fmt.Sprintf("%d/%d", n, n)) {
		t.Fatal("counter not updated")
	}
	m = press(t, m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.find.mode != findOff {
		t.Fatal("esc did not close search")
	}
}

func TestThreadSearchScrollsToMatch(t *testing.T) {
	m := findWorkspace(t)
	m = press(t, m, ctrl('f'))
	m = typeString(t, m, "plan")
	// a tiny window forces the match off screen unless the thread scrolls
	m.threadScroll = 0
	view := ansi.Strip(m.threadView(100, 14))
	if !strings.Contains(view, "plan") {
		t.Fatalf("match not scrolled into view:\n%s", view)
	}
}

func TestThreadCopyLastAgent(t *testing.T) {
	m := findWorkspace(t)
	_, cmd := m.Update(alt('y'))
	got := clipText(t, cmd)
	if !strings.Contains(got, "make needle") || !strings.Contains(got, "```go") {
		t.Fatalf("clipboard = %q, want the original markdown", got)
	}
	if m.notice.text != "Copied" {
		t.Fatalf("notice = %q", m.notice.text)
	}
}

func TestThreadSelectCopiesCodeBlock(t *testing.T) {
	m := findWorkspace(t)
	m = press(t, m, alt('c'))
	_ = m.threadView(100, 40)
	if len(m.find.items) != 4 { // your message, agent message, go block, sh block
		t.Fatalf("items = %d, want 4: %+v", len(m.find.items), m.find.items)
	}
	// starts on the last item (the sh block)
	m = press(t, m, tea.KeyPressMsg{Code: 'k', Text: "k"})
	_ = m.threadView(100, 40)
	_, cmd := m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	got := clipText(t, cmd)
	if got != "func needle() int {\n\treturn 1\n}" {
		t.Fatalf("clipboard = %q", got)
	}
	if m.find.mode != findOff {
		t.Fatal("select mode should close after copying")
	}
}

func TestThreadFindGolden(t *testing.T) {
	m := findWorkspace(t)
	m = press(t, m, ctrl('f'))
	m = typeString(t, m, "needle")
	golden.RequireEqual(t, []byte(ansi.Strip(m.threadView(100, 30))))
}

func TestFencedBlocks(t *testing.T) {
	got := fencedBlocks(findReply)
	if len(got) != 2 || got[1] != "make needle" {
		t.Fatalf("fencedBlocks = %q", got)
	}
}

func TestFindKeysAreInPalette(t *testing.T) {
	m := findWorkspace(t)
	m.openPalette("")
	d := fmt.Sprintf("%+v", m.Overlay.Top())
	for _, want := range []string{"Search conversation", "Copy last agent message", "Select message or code block"} {
		if !strings.Contains(d, want) {
			t.Errorf("palette lacks %q", want)
		}
	}
}

func TestThreadSelectGolden(t *testing.T) {
	m := findWorkspace(t)
	m = press(t, m, alt('c'))
	_ = m.threadView(100, 30)
	m = press(t, m, tea.KeyPressMsg{Code: 'k', Text: "k"})
	golden.RequireEqual(t, []byte(ansi.Strip(m.threadView(100, 30))))
}
