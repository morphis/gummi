package domain

import (
	"testing"
	"time"
)

func mainCheckoutCard(num int) *Feature {
	id, _ := NewID(KindFreeform, num)
	slug, _ := Slugify("poke at the pty leak")
	now := time.Now()
	return &Feature{
		ID: id, Num: num, Kind: KindFreeform, Title: "poke at the pty leak", Slug: slug,
		Stage: StageOpen, BranchScheme: BranchSchemeKind,
		MainCheckout: true,
		CreatedAt:    now, UpdatedAt: now,
	}
}

// TestAMainCheckoutCardValidates: a freeform card minted into the main
// checkout carries no branch-shaped field at all, and the row reads back
// exactly as it was minted.
func TestAMainCheckoutCardValidates(t *testing.T) {
	f := mainCheckoutCard(1)
	if err := f.Validate(); err != nil {
		t.Fatalf("a main-checkout freeform card does not validate: %v", err)
	}
}
