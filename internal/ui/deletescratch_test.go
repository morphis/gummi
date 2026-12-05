package ui

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/state"
	"github.com/morphis/gummi/internal/ui/theme"
	"github.com/morphis/gummi/internal/worktree"
)

// repoWorkspace builds a shell over a workspace with a default repo plus
// two named repos ("a" and "b"), and one todo feature on the board.
func repoWorkspace(t *testing.T) *Shell {
	t.Helper()
	root := t.TempDir()
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	git := func(repo string, args ...string) {
		t.Helper()
		if out, err := exec.CommandContext(context.Background(), "git",
			append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	init := func(r string) {
		git(r, "init", "-q", "-b", "main")
		git(r, "config", "user.name", "t")
		git(r, "config", "user.email", "t@e.invalid")
		if err := os.WriteFile(filepath.Join(r, "README.md"), []byte("x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		git(r, "add", ".")
		git(r, "commit", "-q", "-m", "init")
	}
	init(root)
	repoA := filepath.Join(root, "git", "a")
	repoB := filepath.Join(root, "git", "b")
	for _, r := range []string{repoA, repoB} {
		if err := os.MkdirAll(r, 0o750); err != nil {
			t.Fatal(err)
		}
		init(r)
	}

	ws, err := state.Init(root, root)
	if err != nil {
		t.Fatal(err)
	}
	store, err := state.OpenStore(ws.DBFile())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	pool, err := worktree.NewPool(context.Background(), root, root,
		[]worktree.NamedRepo{{Name: "a", Root: repoA}, {Name: "b", Root: repoB}}, false)
	if err != nil {
		t.Fatal(err)
	}
	eng := engine.New(engine.Config{
		Agents: singleAgent(agent.NewFake("x")), Store: store, Pool: pool, Workspace: ws, Model: "fake-model",
	})
	t.Cleanup(func() { eng.Close() })

	m := NewShell(theme.GummiDark(), "v0-test")
	m.now = func() time.Time { return fixedTime }
	m.Attach(store, pool, ws)
	m.AttachEngine(eng)
	m.SetRepoNames(pool.Names())
	model, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m = model.(*Shell)

	f := domain.Feature{
		ID: "FD-001", Num: 1, Title: "Dark mode", Slug: "dark-mode",
		Stage:     domain.StageTodo,
		CreatedAt: fixedTime, UpdatedAt: fixedTime,
	}
	if err := store.CreateFeature(context.Background(), &f); err != nil {
		t.Fatal(err)
	}
	m = pump(t, m, m.loadRows)
	return m
}

// TestDeletingACardRemovesItsScratchFiles: a card's scratch-files dir goes
// with the card, while a co-resident card's is untouched.
func TestDeletingACardRemovesItsScratchFiles(t *testing.T) {
	m := repoWorkspace(t)
	ctx := context.Background()
	f, err := m.store.GetFeature(ctx, m.rows[0].F.ID)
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

	msg, ok := m.deleteFeature(f.ID)().(noticeMsg)
	if !ok || msg.isErr {
		t.Fatalf("delete refused: %#v", msg)
	}
	for _, home := range homes {
		if _, err := os.Stat(home); !os.IsNotExist(err) {
			t.Fatalf("deleted card's scratch files %s still present: stat err = %v", home, err)
		}
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatalf("co-resident card's scratch files removed: %v", err)
	}
}

// TestDeletingACardWhoseRepoIsNoLongerConfigured: a card minted against a
// named repo that has since been dropped from `repos:` has nothing on disk
// left to reach — the delete still has to take its record off the board
// rather than refusing it forever.
func TestDeletingACardWhoseRepoIsNoLongerConfigured(t *testing.T) {
	m := repoWorkspace(t)
	ctx := context.Background()
	f, err := m.store.GetFeature(ctx, m.rows[0].F.ID)
	if err != nil {
		t.Fatal(err)
	}
	f.Repo = "a"
	if err := m.store.UpdateFeature(ctx, &f); err != nil {
		t.Fatal(err)
	}
	if _, err := m.wt.Create(ctx, &f); err != nil {
		t.Fatal(err)
	}

	// "a" drops out of `repos:` between sessions: the pool that comes
	// back up knows nothing of it.
	pool, err := worktree.NewPool(ctx, m.wt.Root(), m.wt.Root(), nil, false)
	if err != nil {
		t.Fatal(err)
	}
	m.wt = pool

	msg, ok := m.deleteFeature(f.ID)().(noticeMsg)
	if !ok || msg.isErr {
		t.Fatalf("delete refused: %#v", msg)
	}
	if _, err := m.store.GetFeature(ctx, f.ID); err == nil {
		t.Errorf("%s still has a record", f.ID)
	}
}
