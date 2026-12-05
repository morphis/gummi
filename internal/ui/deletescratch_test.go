package ui

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/ui/theme"
)

// scratchWorkspace builds a shell over a workspace with one todo session on
// the workspace.
func scratchWorkspace(t *testing.T) *Shell {
	t.Helper()
	ws, store := uiRepo(t)
	eng := engine.New(engine.Config{
		Agents: singleAgent(agent.NewFake("x")), Store: store, Workspace: ws, Model: "fake-model",
	})
	t.Cleanup(func() { eng.Close() })

	m := NewShell(theme.GummiDark(), "v0-test")
	m.now = func() time.Time { return fixedTime }
	m.Attach(store, ws)
	m.AttachEngine(eng)
	model, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m = model.(*Shell)

	f := domain.Session{
		ID: "FD-001", Num: 1, Title: "Dark mode", Slug: "dark-mode",
		Stage:     domain.StageTodo,
		CreatedAt: fixedTime, UpdatedAt: fixedTime,
	}
	if err := store.CreateSession(context.Background(), &f); err != nil {
		t.Fatal(err)
	}
	m = pump(t, m, m.loadRows)
	return m
}

// TestDeletingACardRemovesItsScratchFiles: a session's scratch-files dir goes
// with the session, while a co-resident session's is untouched.
func TestDeletingASessionRemovesItsScratchFiles(t *testing.T) {
	m := scratchWorkspace(t)
	ctx := context.Background()
	f, err := m.store.GetSession(ctx, m.rows[0].F.ID)
	if err != nil {
		t.Fatal(err)
	}

	homes := []string{m.ws.ScratchFilesDir(f.ID)}
	for _, home := range homes {
		if err := os.MkdirAll(home, 0o700); err != nil {
			t.Fatal(err)
		}
		// what an agent's `go build` leaves under that home: a module cache of
		// read-only directories and files, which plain os.RemoveAll cannot take.
		mod := filepath.Join(home, "go", "pkg", "mod", "x@v1")
		if err := os.MkdirAll(mod, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(mod, "a.go"), []byte("package x\n"), 0o444); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(mod, 0o555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(mod, 0o700) })
	}
	other := filepath.Join(m.ws.ScratchFilesDir("FD-999"), "notes")
	if err := os.MkdirAll(other, 0o700); err != nil {
		t.Fatal(err)
	}

	msg, ok := m.deleteSession(f.ID)().(noticeMsg)
	if !ok || msg.isErr {
		t.Fatalf("delete refused: %#v", msg)
	}
	for _, home := range homes {
		if _, err := os.Stat(home); !os.IsNotExist(err) {
			t.Fatalf("deleted session's scratch files %s still present: stat err = %v", home, err)
		}
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatalf("co-resident session's scratch files removed: %v", err)
	}
}
