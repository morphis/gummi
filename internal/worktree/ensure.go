package worktree

import (
	"context"
	"fmt"
	"os"

	"github.com/morphis/gummi/internal/domain"
)

// Ensure returns the session's worktree, making it on first use. It is
// the whole of what gummi does with git for a session: the tree is
// reused while it stands; one that vanished while its branch did not
// (a filesystem glitch, a hand `rm -rf`) is checked out again from that
// branch, so the work on it is not lost; and with neither, a branch is
// cut from the card's base. Everything after that is the agent's own.
func (m *Manager) Ensure(ctx context.Context, f *domain.Feature) (string, error) {
	if f.MainCheckout {
		return "", fmt.Errorf("%s runs in the main checkout: it has no worktree to ensure", f.ID)
	}
	p, branch, err := m.featurePaths(f)
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(p); err == nil {
		return p, nil
	} else if !os.IsNotExist(err) {
		return "", err
	}
	if f.Adopted() {
		return "", fmt.Errorf("%s holds a branch gummi did not cut, and gummi no longer checks one out", f.ID)
	}
	// Stale admin metadata left by a vanished directory would make git
	// refuse a fresh checkout at the same path.
	if _, err := runGit(ctx, m.repo, "worktree", "prune"); err != nil {
		return "", err
	}
	exists, err := gitOK(ctx, m.repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch)
	if err != nil {
		return "", err
	}
	if !exists {
		return m.Create(ctx, f)
	}
	if err := os.MkdirAll(m.worktreesDir(), 0o750); err != nil {
		return "", err
	}
	if _, err := runGit(ctx, m.repo, "worktree", "add", "--", p, branch); err != nil {
		return "", err
	}
	if err := relinkGitFile(p); err != nil {
		_, _ = runGit(ctx, m.repo, "worktree", "remove", "--force", "--", p)
		return "", fmt.Errorf("linking the worktree: %w", err)
	}
	return p, nil
}
