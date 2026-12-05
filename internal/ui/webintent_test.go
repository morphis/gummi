package ui

import (
	"context"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/webapi"
)

// Nothing on a headless workspace can see a dialog, so one no intent is
// answering is closed rather than left to sit on the stack.
func TestHeadlessWorkspaceClosesDialogsNobodyAnswers(t *testing.T) {
	b, _, _, _, _ := headlessWorkspace(t, agent.NewFake("ok"))
	ctx := context.Background()
	if err := b.Do(ctx, func(m *Shell) tea.Cmd {
		m.Overlay.Push(&confirmDialog{id: "stray", question: "?", onConfirm: func() tea.Cmd { return nil }})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var open int
	if err := b.Do(ctx, func(m *Shell) tea.Cmd { open = m.Overlay.Len(); return nil }); err != nil {
		t.Fatal(err)
	}
	if open != 0 {
		t.Errorf("%d dialogs left open on a headless workspace", open)
	}
}

// An intent follows what its command started — a message that produces
// another command, and so on — and reports the error it ended on, the
// way the status bar would have said it.
func TestAnIntentFollowsItsCommandsToTheEnd(t *testing.T) {
	b, _, _, _, _ := headlessWorkspace(t, agent.NewFake("ok"))
	ctx := context.Background()
	waitWorkspace(t, b, func(bd webapi.Workspace) bool { return len(bd.Rows) == 1 })
	out, err := b.intent(ctx, "FD-001", webInput{}, func(m *Shell, r sessionRow) (tea.Cmd, error) {
		return tea.Sequence(
			func() tea.Msg { return noticeMsg{text: "first"} },
			tea.Batch(func() tea.Msg {
				time.Sleep(50 * time.Millisecond)
				return noticeMsg{text: "second went wrong", isErr: true}
			}),
		), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !out.settled || out.refused != "second went wrong" || len(out.notices) != 2 {
		t.Errorf("outcome = %+v", out)
	}
	if e := out.err(); e == nil || e.Error() != "second went wrong" {
		t.Errorf("err = %v", e)
	}
}
