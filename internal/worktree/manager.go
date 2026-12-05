package worktree

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/gummidir"
)

// Manager creates and tends the per-feature git worktrees nested under
// <root>/.gummi/worktrees. Every git invocation uses argument arrays;
// every feature-derived input is re-validated and every target path is
// verified to stay inside the worktrees directory before any git
// command runs.
type Manager struct {
	// repo is the absolute physical path of the managed git repository
	// (the main checkout). All git commands run here.
	repo string
	// wsRoot is the absolute physical path of the workspace root, where
	// .gummi lives. Worktrees are nested under wsRoot/.gummi/worktrees,
	// which is outside the repo tree in the nested layout.
	wsRoot string

	// mainMu serializes gummi-initiated mutations of the main checkout
	// (squash merges).
	mainMu sync.Mutex
}

// baseRev is THE chokepoint for "the revision this card forks from and
// lands on" — what this package used to spell as a bare "HEAD" against
// m.repo in twenty places.
//
// The distinction that matters when reading this file: a "HEAD" passed to
// runGit with m.repo as the directory meant *the trunk*, and every one of
// those is now this call. A "HEAD" passed with a worktree path as the
// directory means *the card's own branch tip* — a completely different
// fact that happens to share the token — and those are untouched. Mixing
// the two up is the one way to break this seam, so they never appear in
// the same call.
//
// Resolution failures fall back to "HEAD" rather than erroring: a base
// gummi cannot resolve is a reason to behave as it did before bases
// existed, never a reason to refuse an operation git itself would accept.
func (m *Manager) baseRev(ctx context.Context, f *domain.Feature) string {
	base, ok := m.namedBase(ctx, f)
	if !ok {
		return "HEAD"
	}
	return base
}

// namedBase is the branch f names as its base and whether this repository
// still has it. A card that names none reports "", false.
//
// The branch must actually exist here, or every merge-base against it
// fails and the card looks drifted when it is merely pointed at a branch
// this checkout has not got. baseRev reads such a card against the
// checkout's HEAD; the drift check is the one reader that also wants the
// name, to say that the base is gone rather than that the trunk moved.
func (m *Manager) namedBase(ctx context.Context, f *domain.Feature) (string, bool) {
	if f == nil || strings.TrimSpace(f.Base) == "" {
		return "", false
	}
	base := f.Base
	if _, err := runGit(ctx, m.repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+base); err != nil {
		return base, false
	}
	return base, true
}

// BaseRevFor reports the revision f forks from, as baseRev resolves it.
// Exported for the callers that need to name it in a sentence or pass it
// to a rebase.
func (m *Manager) BaseRevFor(ctx context.Context, f *domain.Feature) string {
	return m.baseRev(ctx, f)
}

// ListBranches returns the repository's local branch names, for the
// pickers that let a person choose a base. Branch listing did not exist
// in this package before: nothing needed to enumerate refs, because the
// only base was whatever was checked out.
func (m *Manager) ListBranches(ctx context.Context) ([]string, error) {
	out, err := runGit(ctx, m.repo, "for-each-ref", "--format=%(refname:short)", "refs/heads")
	if err != nil {
		return nil, fmt.Errorf("listing branches in %s: %w", m.repo, err)
	}
	if strings.TrimSpace(out) == "" {
		return nil, nil
	}
	return strings.Split(strings.TrimSpace(out), "\n"), nil
}

// NewManager binds a manager to the workspace rooted at ws and the git
// repository rooted at repo. It verifies repo really is the top level of a
// git working tree; ws may equal repo (sibling layout) or contain it
// (nested layout).
func NewManager(ctx context.Context, ws, repo string) (*Manager, error) {
	absWs, err := filepath.Abs(ws)
	if err != nil {
		return nil, err
	}
	absRepo, err := filepath.Abs(repo)
	if err != nil {
		return nil, err
	}
	// --show-toplevel runs against the repo root and must equal the repo
	// root's physical path — the equality check that once constrained the
	// workspace root now constrains the repo root.
	top, err := runGit(ctx, absRepo, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, fmt.Errorf("%s is not inside a git repository: %w", absRepo, err)
	}
	realRepo, err := filepath.EvalSymlinks(absRepo)
	if err != nil {
		return nil, err
	}
	realTop, err := filepath.EvalSymlinks(top)
	if err != nil {
		return nil, err
	}
	if realRepo != realTop {
		return nil, fmt.Errorf("%s is not the repository root (top level is %s); gummi must run from the main checkout", absRepo, top)
	}
	realWs, err := filepath.EvalSymlinks(absWs)
	if err != nil {
		return nil, err
	}
	// Keep the physical paths: git prints physical paths (e.g. in
	// worktree list), so all later comparisons must share the namespace.
	return &Manager{repo: realRepo, wsRoot: realWs}, nil
}

// Root returns the absolute workspace root the manager is bound to — the
// base .gummi-relative paths (WorktreePath/ArtifactPath) join onto.
func (m *Manager) Root() string { return m.wsRoot }

// RepoRoot returns the absolute git repository root the manager's git
// commands run against — the base for agent workdirs and the main checkout.
func (m *Manager) RepoRoot() string { return m.repo }

// DefaultBaseBranchName is what the UI says when the checkout's branch
// cannot be read — a detached HEAD, or a repository with no commits yet.
// It is the name the copy used to hardcode everywhere, so nothing reads
// worse than it did before this existed.
const DefaultBaseBranchName = "main"

// BaseBranch names the branch the main checkout currently has out — the
// branch every card's work lands on.
//
// It names what the CHECKOUT has out, which is a different question from
// what a given card forks from: that is baseRev, and a card may name a
// branch this checkout does not currently have out. This is the answer
// for the sentences that tell a human what the repository is sitting on
// — so a repo on master reads "master" instead of asserting "main" — and
// for SquashMerge's refusal to land a card onto a branch other than the
// one it forked from.
//
// It was DECORATIVE before bases were selectable, when forking, landing
// and drift all leaned on this checkout's HEAD and no branch name was
// ever passed to git. It is load-bearing now only in that refusal.
//
// Unreadable HEAD reports DefaultBaseBranchName rather than an error:
// a name the UI cannot get is a copy problem, never a reason to refuse a
// merge that git itself would accept.
func (m *Manager) BaseBranch(ctx context.Context) string {
	out, err := runGit(ctx, m.repo, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return DefaultBaseBranchName
	}
	name := strings.TrimSpace(out)
	// "HEAD" is what --abbrev-ref reports for a detached checkout: a SHA
	// is not a name a sentence can use.
	if name == "" || name == "HEAD" {
		return DefaultBaseBranchName
	}
	return name
}

// worktreesDir is the directory all feature worktrees must live in.
func (m *Manager) worktreesDir() string {
	return gummidir.Path(m.wsRoot, "worktrees")
}

// cardTreePathNamed validates the feature and derives its absolute checkout
// path under base, refusing anything that would escape base; it is the
// single chokepoint every operation goes through — the card's branch
// worktree (.gummi/worktrees) and its scratch tree (.gummi/scratch) alike.
// It serves a tree whose directory is not
// simply the card's id. A goal has one tree per repository it touches
// (goal.go), and only the one in its home repo is named after the card;
// the rest carry the repo as a suffix. The escape check is the same one,
// which is the point of routing them through here: a directory name is a
// directory name, however it was spelled.
func (m *Manager) cardTreePathNamed(base string, f *domain.Feature, name string) (string, error) {
	if err := f.Validate(); err != nil {
		return "", fmt.Errorf("refusing worktree operation: %w", err)
	}
	if name == "" {
		return "", fmt.Errorf("refusing worktree operation: %s has no tree name", f.ID)
	}
	p := filepath.Clean(filepath.Join(base, name))
	if filepath.Dir(p) != base {
		return "", fmt.Errorf("refusing worktree operation: %s escapes %s", p, base)
	}
	// A hostile repo can commit .gummi or the tree's parent as a symlink
	// pointing outside the checkout; writing through it would escape
	// the repo, which the lexical check above cannot see.
	for _, dir := range []string{gummidir.Resolve(m.wsRoot), base} {
		fi, err := os.Lstat(dir)
		if err != nil {
			if os.IsNotExist(err) {
				continue // not created yet — fine
			}
			return "", err
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("refusing worktree operation: %s is a symlink", dir)
		}
	}
	return p, nil
}

// featurePaths derives the feature's absolute branch-worktree path and
// branch name through cardTreePath's chokepoint.
func (m *Manager) featurePaths(f *domain.Feature) (wtPath, branch string, err error) {
	name := string(f.ID)
	wtPath, err = m.cardTreePathNamed(m.worktreesDir(), f, name)
	if err != nil {
		return "", "", err
	}
	return wtPath, f.BranchName(), nil
}

// Path returns the absolute worktree path for a (valid) feature.
func (m *Manager) Path(f *domain.Feature) (string, error) {
	p, _, err := m.featurePaths(f)
	return p, err
}

// Exists reports whether the feature's worktree directory is present.
func (m *Manager) Exists(ctx context.Context, f *domain.Feature) (bool, error) {
	p, _, err := m.featurePaths(f)
	if err != nil {
		return false, err
	}
	if _, err := os.Stat(p); err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// ErrNoWorktree marks a requireWorktree failure caused by the worktree
// directory being absent — as opposed to a transient git error — so a
// caller like checkpoint can tell "nothing to commit, leftovers are
// still on disk" apart from "there is no disk to leave anything on".
var ErrNoWorktree = errors.New("no worktree")

// ErrAdoptedBranch marks a refusal to destroy a branch gummi did not cut
// (DESIGN §10 D22). Callers match on it to distinguish "gummi declined,
// correctly, and the cleanup around it should carry on" from a git
// failure: `clean` still removes an adopted card's worktree and simply
// leaves its branch alone.
var ErrAdoptedBranch = errors.New("adopted branch: gummi did not cut it and will not delete it")

// requireWorktree returns the worktree path, erroring clearly when the
// directory is absent (git's own "cannot change to directory" is
// opaque). The error wraps ErrNoWorktree so callers can distinguish
// total loss from other failure modes.
func (m *Manager) requireWorktree(f *domain.Feature) (string, error) {
	p, _, err := m.featurePaths(f)
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(p); err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf("feature %s has no worktree at %s: %w", f.ID, p, ErrNoWorktree)
		}
		return "", err
	}
	return p, nil
}

// Create adds the feature's worktree at .gummi/worktrees/FD-NNN on a new
// branch forked from the revision the card names — its chosen base, the
// branch of the card below it in its stack, or the main checkout's HEAD
// when it names neither (which is what every card did before bases were
// selectable).
func (m *Manager) Create(ctx context.Context, f *domain.Feature) (string, error) {
	return m.createAt(ctx, f, "")
}

// CreateFrom is Create with the new branch cut at start instead of at the
// card's base: how a spec written from a session (DESIGN §19.8) continues
// that session's work on a branch of its own. The fork point is still
// merge-base(base, branch), which for a branch cut from a session's tip is
// the session's own fork — so the card's diff is the whole of the work,
// the session's commits included, and drift is judged from where that
// work actually left the base.
func (m *Manager) CreateFrom(ctx context.Context, f *domain.Feature, start string) (string, error) {
	if strings.TrimSpace(start) == "" {
		return "", fmt.Errorf("%s: no commit to cut its branch from", f.ID)
	}
	return m.createAt(ctx, f, start)
}

func (m *Manager) createAt(ctx context.Context, f *domain.Feature, start string) (string, error) {
	p, branch, err := m.featurePaths(f)
	if err != nil {
		return "", err
	}
	base := m.baseRev(ctx, f)
	from := base
	if start != "" {
		from = start
	}
	if _, err := runGit(ctx, m.repo, "rev-parse", "--verify", "HEAD"); err != nil {
		return "", fmt.Errorf("repository has no commits yet; commit something before creating a feature worktree: %w", err)
	}
	if _, err := os.Stat(p); err == nil {
		return "", fmt.Errorf("worktree path %s already exists", p)
	}
	if ok, err := gitOK(ctx, m.repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch); err != nil {
		return "", err
	} else if ok {
		// Two causes now, and the message names both: a leftover from an
		// earlier worktree of this same card, or another card whose title
		// slugified to the same label — the branch spelling carries no
		// card id, so that is a real collision rather than a curiosity.
		// The mint-time BranchTaken check catches the second for cards
		// gummi created; this is the backstop for a ref that arrived by
		// any other route.
		return "", fmt.Errorf("branch %s already exists — a leftover from an earlier worktree of %s (delete it: git branch -D %s), or another card's branch with the same label", branch, f.ID, branch)
	}
	if err := os.MkdirAll(m.worktreesDir(), 0o750); err != nil {
		return "", err
	}
	// The base is named explicitly rather than left implicit: `worktree
	// add -b` without a commit-ish forks from whatever HEAD carries, which
	// is right only for a card that named no base.
	add := func() error {
		_, err := runGit(ctx, m.repo, "worktree", "add", "-b", branch, "--", p, from)
		return err
	}
	if err := add(); err != nil {
		// A directory removed out of band leaves admin metadata registered
		// at that path, and git refuses a fresh checkout there for as long
		// as it stays — so the next card to be handed this path inherits a
		// refusal it cannot clear by retrying. Prune and retry once, on the
		// failure path only, for the same reason EnsureScratch does: this
		// is the common creation path and a prune on it is work for a case
		// that almost never holds. The os.Stat guard above already
		// established the directory is absent, so the prune can only drop
		// registrations whose checkout is gone — never a live one.
		if _, perr := runGit(ctx, m.repo, "worktree", "prune"); perr != nil {
			return "", err
		}
		// `worktree add -b` creates the branch before it fails on the path,
		// so the attempt that just failed can have left the ref behind and
		// the retry would trip over it ("a branch named X already exists").
		// The guard above established the branch did not exist when Create
		// began, so a ref here came from that attempt and is ours to drop —
		// and it is dropped after the prune, since a stale registration
		// pins the branch against deletion. Deleting it can only lose the
		// empty fork the failed add just made.
		if ok, gerr := gitOK(ctx, m.repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch); gerr == nil && ok {
			if _, derr := runGit(ctx, m.repo, "branch", "-D", "--", branch); derr != nil {
				return "", err
			}
		}
		if err := add(); err != nil {
			return "", err
		}
	}
	if err := relinkGitFile(p); err != nil {
		if _, rmErr := runGit(ctx, m.repo, "worktree", "remove", "--force", "--", p); rmErr == nil {
			_, _ = runGit(ctx, m.repo, "branch", "-D", "--", branch)
		}
		return "", fmt.Errorf("linking new worktree: %w", err)
	}
	// The checkout tracks whatever HEAD carries, including .gummi content
	// the launch untracking only removed from main's index. Untrack it
	// here too, or agent adds in this worktree sweep .gummi churn in.
	if err := untrackGummiInWorktree(ctx, m.wsRoot, m.repo, p); err != nil {
		if _, rmErr := runGit(ctx, m.repo, "worktree", "remove", "--force", "--", p); rmErr == nil {
			_, _ = runGit(ctx, m.repo, "branch", "-D", "--", branch)
		}
		return "", fmt.Errorf("untracking .gummi in new worktree: %w", err)
	}
	return p, nil
}

// branchCheckedOutAt reports the worktree path that currently has branch
// checked out, or "" when nothing does. git refuses to check one ref out
// in two worktrees, so this is what turns that refusal into a sentence
// naming the directory to go and fix.
func (m *Manager) branchCheckedOutAt(ctx context.Context, branch string) (string, error) {
	out, err := runGit(ctx, m.repo, "worktree", "list", "--porcelain")
	if err != nil {
		return "", err
	}
	var at string
	for line := range strings.Lines(out) {
		line = strings.TrimSpace(line)
		if rest, ok := strings.CutPrefix(line, "worktree "); ok {
			at = rest
			continue
		}
		if rest, ok := strings.CutPrefix(line, "branch "); ok {
			if rest == "refs/heads/"+branch {
				return at, nil
			}
		}
	}
	return "", nil
}

// Remove deletes the feature's worktree. A dirty worktree is refused
// unless force is set; the branch itself is left alone (see
// DeleteBranch).
func (m *Manager) Remove(ctx context.Context, f *domain.Feature, force bool) error {
	p, _, err := m.featurePaths(f)
	if err != nil {
		return err
	}
	args := []string{"worktree", "remove"}
	if force {
		args = append(args, "--force")
	}
	args = append(args, "--", p)
	// read before git starts: once the checkout is gone, so is its link
	admin := worktreeAdminDir(p)
	if _, err := runGit(ctx, m.repo, args...); err != nil && !m.removedButAdmin(ctx, p, admin) {
		return err
	}
	return nil
}

// removedButAdmin finishes a removal git got halfway through: the
// checkout at p is gone but its admin directory under .git/worktrees is
// not, because a git command reading the tree at that moment (the board
// refreshing what a card shows) still had a file in it. Once that reader
// is done, prune takes the directory. It reports whether git no longer
// knows a worktree at p and its admin directory (admin, "" when it was not
// known) is gone; a checkout still on disk is a real failure, and is left
// to the caller's error.
//
// git learns a worktree's path from the gitdir file in its admin
// directory, and empties that directory in whatever order the filesystem
// lists it: when gitdir went first, git no longer lists the worktree while
// the directory is still there, so the directory itself is the proof —
// removed here once git has let it go, and the reader too.
func (m *Manager) removedButAdmin(ctx context.Context, p, admin string) bool {
	if _, err := os.Stat(p); !errors.Is(err, fs.ErrNotExist) {
		return false
	}
	for range 10 {
		if _, err := runGit(ctx, m.repo, "worktree", "prune"); err == nil {
			out, err := runGit(ctx, m.repo, "worktree", "list", "--porcelain")
			if err == nil && !slices.Contains(strings.Split(out, "\n"), "worktree "+p) {
				if admin == "" {
					return true
				}
				_ = os.RemoveAll(admin)
				if _, err := os.Stat(admin); errors.Is(err, fs.ErrNotExist) {
					return true
				}
			}
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(100 * time.Millisecond):
		}
	}
	return false
}

// DiskSize is how many bytes the feature's worktree occupies, walking
// the checkout on disk.
//
// It exists for the close-out sweep and for the board's archive line, and
// both are deliberately the only callers: a checkout is thousands of
// files and this walks all of them, so it belongs on a surface someone
// opened on purpose and never on a render path. A missing worktree is
// zero, not an error — "nothing there" is the answer, not a failure.
//
// Unreadable entries are skipped rather than failing the walk. A figure
// that is short by one directory is still the right order of magnitude,
// and the number's whole job is to tell someone whether tidying up is
// worth doing.
func (m *Manager) DiskSize(ctx context.Context, f *domain.Feature) (int64, error) {
	p, _, err := m.featurePaths(f)
	if err != nil {
		return 0, err
	}
	var total int64
	err = filepath.WalkDir(p, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return fs.SkipDir
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		total += info.Size()
		return nil
	})
	if os.IsNotExist(err) {
		return 0, nil
	}
	return total, err
}

// BranchExists reports whether the feature's branch ref exists.
func (m *Manager) BranchExists(ctx context.Context, f *domain.Feature) (bool, error) {
	_, branch, err := m.featurePaths(f)
	if err != nil {
		return false, err
	}
	return gitOK(ctx, m.repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch)
}

// unregisterStaleWorktree clears git's worktree registration for f when
// the worktree directory is already gone (e.g. after a crash or manual
// removal). Without this, later branch deletion fails with "used by
// worktree" even though the directory no longer exists. An active
// worktree — one whose directory still exists — is left alone so callers
// don't silently destroy work-in-progress; Remove handles those.
func (m *Manager) unregisterStaleWorktree(ctx context.Context, f *domain.Feature) error {
	p, _, err := m.featurePaths(f)
	if err != nil {
		return err
	}
	if _, err := os.Stat(p); err == nil {
		// Directory still exists: worktree is active, leave it to Remove.
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	_, err = runGit(ctx, m.repo, "worktree", "remove", "--force", "--", p)
	if err != nil && !strings.Contains(err.Error(), "is not a working tree") {
		return err
	}
	return nil
}

// DeleteBranch removes the feature's branch. Without force it refuses
// branches that are not fully merged into HEAD (git -d semantics), and
// always refuses an adopted one: see ErrAdoptedBranch.
func (m *Manager) DeleteBranch(ctx context.Context, f *domain.Feature, force bool) error {
	if f.Adopted() {
		return fmt.Errorf("%s: %w", f.ID, ErrAdoptedBranch)
	}
	_, branch, err := m.featurePaths(f)
	if err != nil {
		return err
	}
	// A stale worktree registration (directory gone, metadata left) pins
	// the branch and makes even -D fail. Clean it up first.
	if err := m.unregisterStaleWorktree(ctx, f); err != nil {
		return err
	}
	flag := "-d"
	if force {
		flag = "-D"
	}
	_, err = runGit(ctx, m.repo, "branch", flag, "--", branch)
	return err
}

// Head returns the feature branch's current tip commit sha, resolved inside
// the feature's own worktree. A main-checkout freeform card holds no branch:
// its tip is the managed checkout's HEAD, which is what a successor branch
// (a spec written from the session) forks from.
func (m *Manager) Head(ctx context.Context, f *domain.Feature) (string, error) {
	if f.IsFreeform() && f.MainCheckout {
		return runGit(ctx, m.repo, "rev-parse", "HEAD")
	}
	wtPath, err := m.requireWorktree(f)
	if err != nil {
		return "", err
	}
	return runGit(ctx, wtPath, "rev-parse", "HEAD")
}

// ResolveConflicts is handed an in-progress rebase's conflicted files to
// resolve in dir. It must resolve and `git add` each one and return; it
// must not commit, continue, or abort the rebase itself.
type ResolveConflicts func(ctx context.Context, dir string, files []string) error

// maxRebaseSteps bounds how many commits a resolving rebase will work
// through. A card's branch carries a handful of commits, so a rebase that
// keeps stopping past this is not making progress and is better aborted
// than left running an agent per step.
const maxRebaseSteps = 12

// HeadOf returns the commit checked out in dir — any checkout, not one a
// manager owns. It is what names the state an experiment ran on: a goal's
// trees, and the trunk of a repository the goal never touched.
func HeadOf(ctx context.Context, dir string) (string, error) {
	return runGit(ctx, dir, "rev-parse", "HEAD")
}

// ForkDriftRemedy is the recovery phrase for a reader who has no single
// card's base to name — the doctor line, which reports every drifted card
// at once. ForkDriftError.Error() says the same thing through
// forkDriftRemedy, naming the card's own base, so the two never drift
// apart: r rebases the card's own commits onto its base and re-anchors
// the fork, and if the base was rewound (not just rewritten on purpose)
// restoring it from its reflog undoes the accident.
const ForkDriftRemedy = "press r on the board (or answer rebase on the card) to rebase each card onto its base and re-anchor it there, or if a base was accidentally rewound restore it from its reflog"

// maxReflogProbe bounds how far back baseOnceCarried reads a base's
// reflog. It runs only on the drift path, and a base rewritten under a
// live card was rewritten recently.
const maxReflogProbe = 200

// revRe is what DiffSince accepts as a revision: a commit id, never a ref
// name or anything git could read as an option.
var revRe = regexp.MustCompile(`^[0-9a-f]{7,64}$`)

// List returns the feature-worktree paths git currently knows about
// under .gummi/worktrees (not the whole repo's worktrees).
func (m *Manager) List(ctx context.Context) ([]string, error) {
	out, err := runGit(ctx, m.repo, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	prefix := m.worktreesDir() + string(filepath.Separator)
	var paths []string
	for line := range strings.Lines(out) {
		line = strings.TrimSpace(line)
		if rest, ok := strings.CutPrefix(line, "worktree "); ok && strings.HasPrefix(rest, prefix) {
			paths = append(paths, rest)
		}
	}
	return paths, nil
}

// HasBranch reports whether the repository has a local branch of that name.
func (m *Manager) HasBranch(ctx context.Context, name string) bool {
	ok, err := gitOK(ctx, m.repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+name)
	return err == nil && ok
}
