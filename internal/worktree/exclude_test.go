package worktree

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnsureGummiExcludedIdempotent(t *testing.T) {
	root := newRepo(t)
	m := newManager(t, root)
	for i := 0; i < 2; i++ {
		if untracked, err := m.EnsureGummiExcluded(ctx); err != nil || untracked {
			t.Fatalf("pass %d: untracked=%v err=%v", i, untracked, err)
		}
	}
	b, err := os.ReadFile(filepath.Join(root, ".git", "info", "exclude"))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(string(b), gummiExcludeLine+"\n"); got != 1 {
		t.Fatalf("exclude line appears %d times:\n%s", got, b)
	}
	// the exclusion is effective: a new .gummi file is invisible to status
	writeFile(t, root, ".gummi/config.yaml", "cfg\n")
	if out := mustGit(t, root, "status", "--porcelain"); out != "" {
		t.Errorf(".gummi not excluded: %q", out)
	}
}

func TestEnsureGummiExcludedUntracksWithoutTouchingDisk(t *testing.T) {
	root := newRepo(t)
	// the poisoned state: an agent once committed .gummi into the repo
	writeFile(t, root, ".gummi/seq", "3\n")
	writeFile(t, root, ".gummi/config.yaml", "cfg\n")
	mustGit(t, root, "add", "-f", ".gummi")
	mustGit(t, root, "commit", "-q", "-m", "poisoned")

	m := newManager(t, root)
	untracked, err := m.EnsureGummiExcluded(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !untracked {
		t.Fatal("tracked .gummi not reported as untracked")
	}
	if out := mustGit(t, root, "ls-files", "--", ".gummi"); out != "" {
		t.Errorf(".gummi still tracked: %q", out)
	}
	for _, f := range []string{".gummi/seq", ".gummi/config.yaml"} {
		if _, err := os.Stat(filepath.Join(root, f)); err != nil {
			t.Errorf("%s removed from disk: %v", f, err)
		}
	}
}

// TestCreateUntracksGummiInWorktree: when main's HEAD still carries
// .gummi content (the launch untracking is index-only, so HEAD keeps it
// until the user's next commit), a fresh worktree checks those files out
// tracked in its own index — where the info/exclude rule is powerless.
// Create must untrack them there too, without touching disk, and leave
// the worktree clean.
func TestCreateUntracksGummiInWorktree(t *testing.T) {
	root := newRepo(t)
	writeFile(t, root, ".gummi/seq", "3\n")
	writeFile(t, root, ".gummi/config.yaml", "cfg\n")
	mustGit(t, root, "add", "-f", ".gummi")
	mustGit(t, root, "commit", "-q", "-m", "poisoned")

	m := newManager(t, root)
	if _, err := m.EnsureGummiExcluded(ctx); err != nil {
		t.Fatal(err)
	}
	f := feature(5, "Fresh worktree")
	p, err := m.Create(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	if out := mustGit(t, p, "ls-files", "--", ".gummi"); out != "" {
		t.Errorf(".gummi tracked in new worktree: %q", out)
	}
	if out := mustGit(t, p, "status", "--porcelain"); out != "" {
		t.Errorf("new worktree not clean: %q", out)
	}
	// index-only, exactly like the launch pass: the checkout's files stay
	if _, err := os.Stat(filepath.Join(p, ".gummi", "seq")); err != nil {
		t.Errorf("worktree .gummi/seq removed from disk: %v", err)
	}
	// a modified .gummi file no longer reaches an agent's bulk add
	writeFile(t, p, ".gummi/seq", "4\n")
	mustGit(t, p, "add", "-A")
	if out := mustGit(t, p, "status", "--porcelain"); out != "" {
		t.Errorf(".gummi churn swept in by add -A: %q", out)
	}
}

// TestEnsureGummiExcludedNestedSkipped locks in the layout-aware guard:
// in the nested layout .gummi sits above the repo, so EnsureGummiExcluded
// must be a no-op that writes no /.gummi/ rule into the repo's
// info/exclude and untracks nothing.
func TestEnsureGummiExcludedNestedSkipped(t *testing.T) {
	ws := t.TempDir()
	ws, err := filepath.EvalSymlinks(ws)
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(ws, "git", "lxd")
	if err := os.MkdirAll(repo, 0o750); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repo, "init", "-q", "-b", "main")
	mustGit(t, repo, "config", "user.name", "test")
	mustGit(t, repo, "config", "user.email", "test@example.invalid")
	writeFile(t, repo, "README.md", "hello\n")
	mustGit(t, repo, "add", ".")
	mustGit(t, repo, "commit", "-q", "-m", "initial")

	m, err := NewManager(ctx, ws, repo)
	if err != nil {
		t.Fatalf("NewManager nested: %v", err)
	}
	untracked, err := m.EnsureGummiExcluded(ctx)
	if err != nil {
		t.Fatalf("EnsureGummiExcluded: %v", err)
	}
	if untracked {
		t.Error("nested layout reported .gummi untracked; expected no-op")
	}
	if b, err := os.ReadFile(filepath.Join(repo, ".git", "info", "exclude")); err != nil {
		t.Fatal(err)
	} else if strings.Contains(string(b), ".gummi") {
		t.Errorf("nested layout wrote a .gummi rule into the repo's info/exclude:\n%s", b)
	}
}
