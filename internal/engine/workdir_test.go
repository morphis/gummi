package engine

import (
	"context"
	"testing"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/domain"
)

// TestASessionWorksInTheWorkspaceAndARetiredCardNowhere: every session's
// directory is the workspace, closed or open; a retired kind has none.
func TestASessionWorksInTheWorkspaceAndARetiredSessionNowhere(t *testing.T) {
	ws, store := newRepo(t)
	e := New(Config{Agents: singleAgent(agent.NewFake("ok")), Store: store, Workspace: ws, Model: "m"})
	t.Cleanup(func() { e.Close() })
	open := freeformSession(1, "open")
	closed := freeformSession(3, "closed")
	closed.Stage = domain.StageDone
	for _, f := range []domain.Session{open, closed} {
		createSession(t, store, f)
		if dir, err := e.WorkDir(context.Background(), f); err != nil || dir != ws.Root {
			t.Errorf("%s: WorkDir = %q, %v; want the workspace %s", f.ID, dir, err, ws.Root)
		}
	}
	retired := domain.Session{ID: "FD-002", Num: 2, Title: "Later", Slug: "later", Stage: domain.StageTodo}
	createSession(t, store, retired)
	if dir, err := e.WorkDir(context.Background(), retired); err == nil {
		t.Errorf("a retired session was given %s", dir)
	}
}
