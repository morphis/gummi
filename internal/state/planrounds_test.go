package state

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/morphis/gummi/internal/domain"
)

// Reopening an existing DB applies the idempotent rounds migration: a
// second open succeeds and the plan-round count survives.
func TestPlanRoundsMigrationIdempotent(t *testing.T) {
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
	seedRounds(t, s, f.ID, "plan", 2)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	// reopen: the idempotent migration must be a no-op on an existing DB.
	s, err = OpenStore(w.DBFile())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got, err := readRounds(ctx, s, f.ID, "plan"); err != nil || got != 2 {
		t.Fatalf("PlanRounds after reopen = %d, %v; want 2", got, err)
	}
}

// seedRounds writes a legacy session's round count the way the retired
// stage loop left it in the rounds table.
func seedRounds(t *testing.T, s *Store, id domain.SessionID, kind string, n int) {
	t.Helper()
	if _, err := s.db.ExecContext(context.Background(), `
		INSERT INTO rounds (session_id, round_kind, count) VALUES (?, ?, ?)
		ON CONFLICT (session_id, round_kind) DO UPDATE SET count = ?`,
		string(id), kind, n, n); err != nil {
		t.Fatal(err)
	}
}

// readRounds reads a legacy session's round count of the given kind
// ("plan", "review") straight from the rounds table the migrations keep;
// a session with no row reads 0.
func readRounds(ctx context.Context, s *Store, id domain.SessionID, kind string) (int, error) {
	var count int
	err := s.db.QueryRowContext(ctx,
		`SELECT count FROM rounds WHERE session_id = ? AND round_kind = ?`, string(id), kind).Scan(&count)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return count, err
}
