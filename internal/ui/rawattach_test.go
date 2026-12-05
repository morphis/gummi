package ui

import (
	"strings"
	"testing"

	"github.com/morphis/gummi/internal/domain"
)

// TestResolveAttachRunsInTheWorkspace: a session attaches in the workspace
// itself, the directory every session works in.
func TestResolveAttachRunsInTheWorkspace(t *testing.T) {
	t.Setenv("GUMMI_ATTACH_CMD", "sh")
	m, root := newWorkspace(t)
	f := domain.Session{ID: "FF-001", Num: 1, Kind: domain.KindFreeform, Title: "x", Slug: "x", Stage: domain.StageOpen}
	argv, dir, problem := m.resolveAttach(f)
	if problem != "" {
		t.Fatalf("problem = %q, want none", problem)
	}
	if dir != root || len(argv) != 1 || argv[0] != "sh" {
		t.Errorf("attach = %q in %q, want sh in the workspace %q", argv, dir, root)
	}
}

// TestResolveAttachRefusesARetiredCard: a retired workflow session works in
// no directory, and the refusal says so.
func TestResolveAttachRefusesARetiredSession(t *testing.T) {
	m, _ := newWorkspace(t)
	f := domain.Session{ID: "FD-001", Num: 1, Kind: domain.KindFeature, Title: "x", Slug: "x", Stage: domain.StageImplement}
	if _, _, problem := m.resolveAttach(f); !strings.Contains(problem, "retired") {
		t.Errorf("problem = %q, want the retired-session refusal", problem)
	}
}
