package worktree

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/morphis/gummi/internal/domain"
)

var ctx = context.Background()

// newManager binds a worktree manager in a test, wiring a fresh in-memory
// fork-point store so Create's stamp and the drift guard share state.
// Failures call t.Fatal, mirroring the test helpers around it.
func newManager(t *testing.T, root string) *Manager {
	t.Helper()
	m, err := NewManager(ctx, root, root)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// newRepo creates a throwaway repo with one commit and returns its root.
func newRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	// t.TempDir can contain symlinked components on some platforms;
	// resolve so path comparisons match git's physical paths.
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	mustGit(t, root, "init", "-q", "-b", "main")
	mustGit(t, root, "config", "user.name", "test")
	mustGit(t, root, "config", "user.email", "test@example.invalid")
	writeFile(t, root, "README.md", "hello\n")
	mustGit(t, root, "add", ".")
	mustGit(t, root, "commit", "-q", "-m", "initial")
	return root
}

func mustGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := runGit(ctx, dir, args...)
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return out
}

func writeFile(t *testing.T, root string, rel, content string) {
	t.Helper()
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func feature(num int, title string) *domain.Feature {
	id, _ := domain.NewFeatureID(num)
	slug, _ := domain.Slugify(title)
	now := time.Now()
	return &domain.Feature{
		ID: id, Num: num, Title: title, Slug: slug,
		Stage: domain.StageImplement, CreatedAt: now, UpdatedAt: now,
	}
}

func TestNewManagerRejectsNonRepo(t *testing.T) {
	if _, err := NewManager(ctx, t.TempDir(), t.TempDir()); err == nil {
		t.Fatal("non-repo accepted")
	}
}

func TestNewManagerRejectsSubdir(t *testing.T) {
	root := newRepo(t)
	sub := filepath.Join(root, "subdir")
	if err := os.Mkdir(sub, 0o750); err != nil {
		t.Fatal(err)
	}
	if _, err := NewManager(ctx, sub, sub); err == nil {
		t.Fatal("subdir accepted as repo root")
	}
}

func TestCreateAndRemove(t *testing.T) {
	root := newRepo(t)
	m := newManager(t, root)
	f := feature(42, "Dark mode")

	p, err := m.Create(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(root, ".gummi", "worktrees", "FD-042"); p != want {
		t.Errorf("path = %s, want %s", p, want)
	}
	if _, err := os.Stat(filepath.Join(p, "README.md")); err != nil {
		t.Errorf("worktree missing checked-out file: %v", err)
	}
	if got := mustGit(t, p, "rev-parse", "--abbrev-ref", "HEAD"); got != "gummi/FD-042-dark-mode" {
		t.Errorf("worktree branch = %s", got)
	}
	if ok, err := m.Exists(ctx, f); !ok || err != nil {
		t.Errorf("Exists = %v, %v; want true", ok, err)
	}

	// duplicate create must fail deterministically
	if _, err := m.Create(ctx, f); err == nil {
		t.Fatal("duplicate create accepted")
	}

	// give the branch a commit of its own so it counts as unmerged
	writeFile(t, p, "work.txt", "wip\n")
	mustGit(t, p, "add", ".")
	mustGit(t, p, "commit", "-q", "-m", "wip")

	if err := m.Remove(ctx, f, false); err != nil {
		t.Fatal(err)
	}
	if ok, _ := m.Exists(ctx, f); ok {
		t.Error("worktree still exists after Remove")
	}
	// branch survives Remove, then delete it (merged? no → -d fails, -D works)
	if err := m.DeleteBranch(ctx, f, false); err == nil {
		t.Error("unmerged branch deleted without force")
	}
	if err := m.DeleteBranch(ctx, f, true); err != nil {
		t.Errorf("force branch delete: %v", err)
	}
}

// TestCreateLinksWorktreeRelatively covers a workspace reached at two
// paths — mounted at /project in a container, at its real path on the
// host. git writes the worktree's .git file as an absolute path, which
// resolves only under the path the worktree was added from; the checkout
// must still open once the workspace is found somewhere else, without
// the repository gaining an extension older git refuses.
func TestCreateLinksWorktreeRelatively(t *testing.T) {
	root := newRepo(t)
	m := newManager(t, root)
	f := feature(42, "Dark mode")

	p, err := m.Create(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(p, ".git"))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.TrimSpace(string(raw)), "gitdir: ../../../.git/worktrees/FD-042"; got != want {
		t.Errorf(".git = %q, want %q", got, want)
	}
	if _, err := runGit(ctx, root, "config", "extensions.relativeWorktrees"); err == nil {
		t.Error("repository gained extensions.relativeWorktrees")
	}

	moved := filepath.Join(filepath.Dir(root), "moved")
	if err := os.Rename(root, moved); err != nil {
		t.Fatal(err)
	}
	wt := filepath.Join(moved, ".gummi", "worktrees", "FD-042")
	if got := mustGit(t, wt, "rev-parse", "--abbrev-ref", "HEAD"); got != "gummi/FD-042-dark-mode" {
		t.Errorf("worktree branch after move = %s", got)
	}
	writeFile(t, wt, "work.txt", "wip\n")
	mustGit(t, wt, "add", ".")
	mustGit(t, wt, "commit", "-q", "-m", "wip")
}

// TestDeleteBranchWithStaleWorktreeMetadata covers the case where the
// worktree directory was removed outside git (crash, manual rm), leaving
// git's worktree registration behind. Exists reports false, but branch
// deletion used to fail with "used by worktree". DeleteBranch must
// unregister the stale metadata first.
func TestDeleteBranchWithStaleWorktreeMetadata(t *testing.T) {
	root := newRepo(t)
	m := newManager(t, root)
	f := feature(42, "Crash recovery")

	p, err := m.Create(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	// Give the branch a commit so -d would refuse it; we will use -D.
	writeFile(t, p, "work.txt", "wip\n")
	mustGit(t, p, "add", ".")
	mustGit(t, p, "commit", "-q", "-m", "wip")

	// Simulate a crash: delete the directory without telling git.
	if err := os.RemoveAll(p); err != nil {
		t.Fatal(err)
	}
	if ok, _ := m.Exists(ctx, f); ok {
		t.Fatal("Exists reports true after directory removed")
	}

	if err := m.DeleteBranch(ctx, f, true); err != nil {
		t.Fatalf("DeleteBranch force with stale metadata: %v", err)
	}
	if ok, _ := m.BranchExists(ctx, f); ok {
		t.Fatal("branch survived DeleteBranch")
	}
	if paths, err := m.List(ctx); err != nil || len(paths) != 0 {
		t.Fatalf("stale worktree listed after delete: %v, %v", paths, err)
	}
}

func TestCreateInEmptyRepoFails(t *testing.T) {
	root := t.TempDir()
	mustGit(t, root, "init", "-q", "-b", "main")
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	m := newManager(t, root)
	if _, err := m.Create(ctx, feature(1, "Too early")); err == nil {
		t.Fatal("create in commitless repo accepted")
	}
}

// conflictedWorktree builds a feature worktree whose branch conflicts
// with main on README.md, returning the manager, feature, and worktree
// path — the setup behind every agent-rebase helper test.
func conflictedWorktree(t *testing.T) (*Manager, *domain.Feature, string) {
	t.Helper()
	root := newRepo(t)
	m := newManager(t, root)
	f := feature(11, "Helper")
	p, err := m.Create(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, p, "README.md", "feature version\n")
	mustGit(t, p, "add", ".")
	mustGit(t, p, "commit", "-q", "-m", "feature edit")
	writeFile(t, root, "README.md", "main version\n")
	mustGit(t, root, "add", ".")
	mustGit(t, root, "commit", "-q", "-m", "main edit")
	return m, f, p
}

func TestList(t *testing.T) {
	root := newRepo(t)
	m := newManager(t, root)
	if paths, err := m.List(ctx); err != nil || len(paths) != 0 {
		t.Fatalf("List on fresh repo = %v, %v", paths, err)
	}
	if _, err := m.Create(ctx, feature(1, "One")); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Create(ctx, feature(2, "Two")); err != nil {
		t.Fatal(err)
	}
	paths, err := m.List(ctx)
	if err != nil || len(paths) != 2 {
		t.Fatalf("List = %v, %v; want 2 entries", paths, err)
	}
	for _, p := range paths {
		if !strings.Contains(p, filepath.Join(".gummi", "worktrees", "FD-00")) {
			t.Errorf("unexpected worktree path %s", p)
		}
	}
}

func TestCreateAfterRemoveNamesLeftoverBranch(t *testing.T) {
	root := newRepo(t)
	m := newManager(t, root)
	f := feature(3, "Recreate")
	if _, err := m.Create(ctx, f); err != nil {
		t.Fatal(err)
	}
	if err := m.Remove(ctx, f, false); err != nil {
		t.Fatal(err)
	}
	_, err := m.Create(ctx, f)
	if err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("recreate error = %v, want leftover-branch explanation", err)
	}
	// after deleting the branch, recreate succeeds
	if err := m.DeleteBranch(ctx, f, true); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Create(ctx, f); err != nil {
		t.Fatalf("recreate after branch delete: %v", err)
	}
}

func TestSymlinkedWorktreesDirRefused(t *testing.T) {
	root := newRepo(t)
	elsewhere := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".gummi"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, filepath.Join(root, ".gummi", "worktrees")); err != nil {
		t.Fatal(err)
	}
	m := newManager(t, root)
	if _, err := m.Create(ctx, feature(5, "Escape attempt")); err == nil {
		t.Fatal("Create wrote through a symlinked worktrees dir")
	}
	if entries, _ := os.ReadDir(elsewhere); len(entries) != 0 {
		t.Errorf("symlink target contaminated: %v", entries)
	}
}

func TestNestedManagerRoots(t *testing.T) {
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
	if got := m.Root(); got != ws {
		t.Errorf("Root() = %q, want workspace root %q", got, ws)
	}
	if got := m.RepoRoot(); got != repo {
		t.Errorf("RepoRoot() = %q, want repo %q", got, repo)
	}
	f := feature(1, "Nested")
	p, err := m.Create(ctx, f)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if want := filepath.Join(ws, ".gummi", "worktrees", "FD-001"); p != want {
		t.Errorf("worktree path = %s, want %s (under ws, outside the repo)", p, want)
	}
	if _, err := os.Stat(filepath.Join(p, "README.md")); err != nil {
		t.Errorf("worktree missing checked-out file: %v", err)
	}
	// git worktree list, run against the repo, resolves the nested worktree
	if paths, err := m.List(ctx); err != nil || len(paths) != 1 {
		t.Fatalf("List = %v, %v; want 1 entry", paths, err)
	}
	// worktree remove resolves from the repo side
	if err := m.Remove(ctx, f, false); err != nil {
		t.Fatalf("Remove: %v", err)
	}
}

// rebaseInProgressAt reports whether p is sitting mid-rebase (.git is a
// file in a worktree, so ask git where the state would live).
func rebaseInProgressAt(t *testing.T, p string) bool {
	t.Helper()
	for _, name := range []string{"rebase-merge", "rebase-apply"} {
		dir := mustGit(t, p, "rev-parse", "--git-path", name)
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(p, dir)
		}
		if _, err := os.Stat(dir); err == nil {
			return true
		}
	}
	return false
}

// TestCreateRecoversFromStaleWorktreeRegistration: a checkout removed out
// of band leaves git's registration behind at that path, and git refuses a
// fresh worktree there ("missing but already registered") until it is
// pruned. Nothing retries its way out of that, so Create prunes once and
// tries again rather than handing the refusal to the caller.
func TestCreateRecoversFromStaleWorktreeRegistration(t *testing.T) {
	root := newRepo(t)
	m := newManager(t, root)
	f := feature(3, "Adapt charmed openshell for microcloud")

	p, err := m.Create(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	// The leftover: the directory vanishes without git hearing about it,
	// and the branch goes too, so Create's branch guard passes and the
	// stale registration is the only thing standing in the way. The ref is
	// dropped with update-ref because `branch -D` is itself blocked by the
	// registration — which is the same knot unregisterStaleWorktree exists
	// to cut on the delete path.
	if err := os.RemoveAll(p); err != nil {
		t.Fatal(err)
	}
	mustGit(t, root, "update-ref", "-d", "refs/heads/"+f.BranchName())

	p2, err := m.Create(ctx, f)
	if err != nil {
		t.Fatalf("Create over a stale registration: %v", err)
	}
	if p2 != p {
		t.Fatalf("recreated at %s, want %s", p2, p)
	}
	if ok, err := m.Exists(ctx, f); err != nil || !ok {
		t.Fatalf("worktree absent after recovery: ok=%v err=%v", ok, err)
	}
	if paths, err := m.List(ctx); err != nil || len(paths) != 1 {
		t.Fatalf("worktree list after recovery: %v, %v", paths, err)
	}
}

// A git command reading a card's tree while it is removed can hold a file
// in the worktree's admin directory: git deletes the checkout, then fails
// on the admin directory ("Directory not empty"). Remove finishes the job
// once the reader is done, rather than leaving the card undeletable.
func TestRemoveFinishesWhatAReaderHeldUp(t *testing.T) {
	root := newRepo(t)
	m := newManager(t, root)
	f := feature(1, "Removed under a reader")
	p, err := m.Create(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	admin := mustGit(t, p, "rev-parse", "--absolute-git-dir")
	// a directory git cannot empty stands for the reader's file
	held := filepath.Join(admin, "held")
	writeFile(t, admin, "held/index.lock", "")
	if err := os.Chmod(held, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(held, 0o700) })
	go func() {
		time.Sleep(300 * time.Millisecond)
		_ = os.Chmod(held, 0o700)
	}()
	if err := m.Remove(ctx, f, true); err != nil {
		t.Fatalf("Remove = %v, want it finished once the reader let go", err)
	}
	if _, err := os.Stat(admin); !os.IsNotExist(err) {
		t.Fatalf("the admin directory is still there: %v", err)
	}
	if list := mustGit(t, root, "worktree", "list", "--porcelain"); strings.Contains(list, p) {
		t.Fatalf("git still lists the worktree:\n%s", list)
	}
}

// git empties a worktree's admin directory in whatever order the
// filesystem lists it. When it took the gitdir file before reaching the
// file a reader held, git no longer lists the worktree while the directory
// is still there: the removal is finished only once the directory is gone,
// after the reader lets go.
func TestRemoveFinishesWhenGitForgotTheWorktreeFirst(t *testing.T) {
	root := newRepo(t)
	m := newManager(t, root)
	f := feature(1, "Forgotten under a reader")
	p, err := m.Create(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	admin := mustGit(t, p, "rev-parse", "--absolute-git-dir")
	if got := worktreeAdminDir(p); got != admin {
		t.Fatalf("worktreeAdminDir = %q, want %q", got, admin)
	}
	held := filepath.Join(admin, "held")
	writeFile(t, admin, "held/index.lock", "")
	if err := os.Chmod(held, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(held, 0o700) })
	// where git got to: the checkout and the gitdir file gone, the rest held
	if err := os.Remove(filepath.Join(admin, "gitdir")); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(p); err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(300 * time.Millisecond)
		_ = os.Chmod(held, 0o700)
	}()
	if !m.removedButAdmin(ctx, p, admin) {
		t.Fatal("removedButAdmin = false, want the removal finished once the reader let go")
	}
	if _, err := os.Stat(admin); !os.IsNotExist(err) {
		t.Fatalf("the admin directory is still there: %v", err)
	}
}
