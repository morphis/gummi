package worktree

import (
	"testing"

	"github.com/morphis/gummi/internal/domain"
)

func mainCheckoutFeature(num int) *domain.Feature {
	id, _ := domain.NewID(domain.KindFreeform, num)
	slug, _ := domain.Slugify("poke at the pty leak")
	return &domain.Feature{
		ID: id, Num: num, Kind: domain.KindFreeform, Title: "poke at the pty leak", Slug: slug,
		Stage: domain.StageOpen, BranchScheme: domain.BranchSchemeKind,
		MainCheckout: true,
	}
}

// TestAMainCheckoutCardHeadIsTheCheckouts: a card with no branch of its own
// tips at the checkout's HEAD, which is what a successor branch (a spec
// written from the session) forks from.
func TestAMainCheckoutCardHeadIsTheCheckouts(t *testing.T) {
	root := newRepo(t)
	m := newManager(t, root)
	f := mainCheckoutFeature(2)

	head, err := m.Head(ctx, f)
	if err != nil {
		t.Fatalf("Head: %v", err)
	}
	want, err := runGit(ctx, root, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if head != want {
		t.Errorf("Head = %q, want the checkout's HEAD %q", head, want)
	}
}

// TestAMainCheckoutCardIsNotRequiredAWorktree: the manager's ensure path
// refuses rather than cut the tree the card was minted to do without —
// the engine routes such a card away from Ensure, and this is the floor
// under that routing.
func TestAMainCheckoutCardIsNotRequiredAWorktree(t *testing.T) {
	root := newRepo(t)
	m := newManager(t, root)
	f := mainCheckoutFeature(3)

	if _, err := m.Ensure(ctx, f); err == nil {
		t.Fatal("Ensure created a worktree for a main-checkout card")
	}
	if ok, _ := m.Exists(ctx, f); ok {
		t.Error("a worktree exists anyway")
	}
}
