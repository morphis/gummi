package ui

import (
	"strings"
	"testing"

	"github.com/morphis/gummi/internal/domain"
)

func TestResolveAttachNoWorktree(t *testing.T) {
	m, _ := newWorkspace(t)
	f := domain.Feature{ID: "FF-001", Num: 1, Kind: domain.KindFreeform, Title: "x", Slug: "x", Stage: domain.StageOpen}
	_, _, problem := m.resolveAttach(f)
	if !strings.Contains(problem, "no worktree") {
		t.Errorf("problem = %q, want a no-worktree message", problem)
	}
}
