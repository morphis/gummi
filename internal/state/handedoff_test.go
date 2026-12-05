package state

import (
	"context"
	"testing"
	"time"
)

// Every pre-existing row reads as "not handed off", which is what lets
// the column land with no backfill: a session with no ending stamp ended by
// landing, through its PR, or not at all.
func TestHandedOffDefaultsZero(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	f := feat(1, "Export the workspace as JSON")
	if err := s.CreateSession(ctx, f); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetSession(ctx, f.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.HandedOff() {
		t.Fatalf("a fresh session reads as handed off: %v", got.HandedOffAt)
	}
}

// An old row's hand-off stamp survives a re-open: it is the session's
// durable record of how it ended, read long after the process that wrote
// it is gone.
func TestHandedOffReadsOldRows(t *testing.T) {
	dir := t.TempDir()
	dbPath := dir + "/state.db"

	s, err := OpenStore(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	f := feat(1, "Export the workspace as JSON")
	if err := s.CreateSession(ctx, f); err != nil {
		t.Fatal(err)
	}

	at := time.Date(2026, 9, 11, 10, 30, 0, 0, time.UTC)
	if _, err := s.db.ExecContext(ctx,
		`UPDATE sessions SET handed_off_at = ? WHERE id = ?`, at.Format(timeFmt), string(f.ID)); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	s2, err := OpenStore(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()

	got, err := s2.GetSession(ctx, f.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !got.HandedOff() || !got.HandedOffAt.Equal(at) {
		t.Fatalf("HandedOffAt after reopen = %v, want %v", got.HandedOffAt, at)
	}
}
