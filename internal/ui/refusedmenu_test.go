package ui

import (
	"strings"
	"testing"

	"github.com/morphis/gummi/internal/domain"
)

// menuIDs is the ids the selected card's menu lists, on both faces: the
// TUI's action list and the web's projection of it.
func menuIDs(m *Shell) (tui, web map[string]bool) {
	tui, web = map[string]bool{}, map[string]bool{}
	for _, a := range m.cardActions().actions {
		tui[a.id] = true
	}
	for _, a := range m.webActions(m.rows[0]) {
		web[a.ID] = true
	}
	return tui, web
}

// TestAClosedSessionSaysItsWorktreeIsGone: a closed session's surfaces say
// its worktree went with it, not that its first turn will make one.
func TestAClosedSessionSaysItsWorktreeIsGone(t *testing.T) {
	f := domain.Feature{ID: "FF-030", Title: "Add a farewell helper", Kind: domain.KindFreeform, Stage: domain.StageDone}
	if got := noWorktreeYet(f); !strings.Contains(got, "is closed and its worktree is gone") {
		t.Errorf("closed: %q", got)
	}
	f.Stage = domain.StageOpen
	if got := noWorktreeYet(f); !strings.Contains(got, "first turn creates it") {
		t.Errorf("open: %q", got)
	}
}
