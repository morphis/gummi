package state

import (
	"context"
	"testing"
)

// Reopening an existing DB applies the idempotent rounds migration: a
// second open succeeds and the review-round count survives.
func TestReviewRoundsMigrationIdempotent(t *testing.T) {
	w, err := Init(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s, err := OpenStore(w.DBFile())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	f := feat(6, "Migrate")
	if err := s.CreateSession(ctx, f); err != nil {
		t.Fatal(err)
	}
	seedRounds(t, s, f.ID, "review", 2)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	// reopen: the idempotent migration must be a no-op on an existing DB.
	s, err = OpenStore(w.DBFile())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got, err := readRounds(ctx, s, f.ID, "review"); err != nil || got != 2 {
		t.Fatalf("ReviewRounds after reopen = %d, %v; want 2", got, err)
	}
}
