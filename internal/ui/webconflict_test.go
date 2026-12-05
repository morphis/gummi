package ui

import (
	"context"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/webapi"
)

// A confirmation's yes is the token it was asked with, and it answers
// that one question, once: a second confirmation the same flow reaches on
// the same session — even one asking the very same words — is asked on its
// own, and a token for a question that now reads differently answers
// nothing.
func TestAConfirmTokenAnswersOneQuestionOnce(t *testing.T) {
	b, _, _, _, _ := headlessWorkspace(t, agent.NewFake("ok"))
	ctx := context.Background()
	waitWorkspace(t, b, func(bd webapi.Workspace) bool { return len(bd.Rows) == 1 })
	run := func(confirm, detail string) ([]string, webOutcome) {
		t.Helper()
		var fired []string
		out, err := b.intent(ctx, "FD-001", webInput{confirm: confirm}, func(m *Shell, r sessionRow) (tea.Cmd, error) {
			// two questions on the stack at once, word for word the same
			for _, which := range []string{"first", "second"} {
				m.Overlay.Push(&confirmDialog{id: "confirm-delete", session: r.F.ID, question: "delete FD-001?", detail: detail, onConfirm: func() tea.Cmd {
					fired = append(fired, which)
					return nil
				}})
			}
			return nil, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return fired, out
	}
	fired, out := run("", "Dark mode")
	if len(fired) != 0 || out.needs != webapi.ActionNeedsConfirm || out.confirm == "" || out.question != "delete FD-001?\nDark mode" {
		t.Fatalf("unconfirmed: fired %v, outcome %+v; want the question whole with its token, and nothing run", fired, out)
	}
	tok := out.confirm
	fired, out = run(tok, "Dark mode")
	if len(fired) != 1 || fired[0] != "first" || out.needs != webapi.ActionNeedsConfirm {
		t.Errorf("one token: fired %v, outcome %+v; want the first question answered and the second asked", fired, out)
	}
	// the question now says more (a goal that grew a session): the old
	// token answers nothing
	fired, out = run(tok, "Dark mode — and the same for its 2 sessions")
	if len(fired) != 0 || out.needs != webapi.ActionNeedsConfirm || out.confirm == tok {
		t.Errorf("a token for another wording: fired %v, outcome %+v", fired, out)
	}
}
