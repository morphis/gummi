package ui

import (
	"path/filepath"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/morphis/gummi/internal/state"
	"github.com/morphis/gummi/internal/ui/theme"
)

// newWorkspace creates an initialized gummi workspace.
func newWorkspace(t *testing.T) (*Shell, string) {
	t.Helper()
	root := t.TempDir()
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}

	ws, err := state.Init(root)
	if err != nil {
		t.Fatal(err)
	}
	store, err := state.OpenStore(ws.DBFile())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	m := NewShell(theme.GummiDark(), "v0-test")
	m.Attach(store, ws)
	model, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	return model.(*Shell), root
}

// pump executes a command and feeds resulting messages back into the
// model until the command chain settles. It mirrors the real Bubble Tea
// runtime without a wall-clock guess: a finite command is run to
// completion (no deadline — it may legitimately shell out to git and take
// as long as it takes), while a subscription-tagged command — one that in
// the real runtime never returns (the engine event listener, a re-arming
// timer) — is skipped via subscription's registry before being invoked.
func pump(t *testing.T, m *Shell, cmd tea.Cmd) *Shell {
	t.Helper()
	for cmd != nil {
		// subscription-wrapped commands never finish on their own; skip
		// them so the run doesn't block on a channel or timer that the
		// real tea loop handles asynchronously.
		if isSubscription(cmd) {
			return m
		}
		msg := cmd()
		if msg == nil {
			return m
		}
		// a batch fans out into concurrent commands (as the real runtime
		// does); drain each so tests see all their effects.
		if batch, ok := msg.(tea.BatchMsg); ok {
			for _, c := range batch {
				m = pump(t, m, c)
			}
			return m
		}
		var model tea.Model
		model, cmd = m.Update(msg)
		m = model.(*Shell)
	}
	return m
}

func press(t *testing.T, m *Shell, key tea.KeyPressMsg) *Shell {
	t.Helper()
	model, cmd := m.Update(key)
	return pump(t, model.(*Shell), cmd)
}

func typeString(t *testing.T, m *Shell, str string) *Shell {
	t.Helper()
	for _, r := range str {
		m = press(t, m, tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	return m
}

func TestFormValidationBlocksEmptyTitle(t *testing.T) {
	m, _ := newWorkspace(t)
	m = pump(t, m, m.Init())
	m = press(t, m, tea.KeyPressMsg{Code: 'n', Text: "n"})
	m = press(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if !m.draftActive {
		t.Fatal("the new-session draft closed despite an empty message")
	}
	if len(m.rows) != 0 {
		t.Fatal("a session was created from an empty message")
	}
	// esc blurs on an empty workspace without leaving any dialog open
	m = press(t, m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.Overlay.HasDialogs() {
		t.Fatal("unexpected modal dialog open")
	}
}
