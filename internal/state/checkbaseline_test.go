package state

import (
	"context"
	"testing"
	"time"
)

// TestCheckBaselineReadsOldRows: the baseline an old workflow session took
// still reads back, ordered by name, and a session without one reads empty.
func TestCheckBaselineReadsOldRows(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	f := feat(1, "Dark mode")
	if err := s.CreateSession(ctx, f); err != nil {
		t.Fatal(err)
	}

	ranAt := time.Date(2026, 7, 13, 12, 0, 0, 0, time.UTC)
	for _, r := range []CheckResult{
		{Name: "lint", Cmd: "golangci-lint run", OK: false, ExitCode: 1, Output: "unused import", RanAt: ranAt},
		{Name: "build", Cmd: "go build ./...", OK: true, RanAt: ranAt},
	} {
		if _, err := s.db.ExecContext(ctx, `
			INSERT INTO check_baseline (session_id, name, cmd, ok, exit_code, output, ran_at, base_rev)
			VALUES (?,?,?,?,?,?,?,?)`,
			string(f.ID), r.Name, r.Cmd, r.OK, r.ExitCode, r.Output, r.RanAt.Format(timeFmt), r.BaseRev); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.CheckBaseline(ctx, f.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("baseline rows = %d, want 2: %+v", len(got), got)
	}
	// ORDER BY name: build then lint
	if got[0].Name != "build" || !got[0].OK || !got[0].RanAt.Equal(ranAt) {
		t.Errorf("build row = %+v", got[0])
	}
	if got[1].Name != "lint" || got[1].OK || got[1].ExitCode != 1 || got[1].Output != "unused import" {
		t.Errorf("lint row = %+v", got[1])
	}

	// a session without a baseline reads empty, not an error
	f2 := feat(2, "No baseline")
	if err := s.CreateSession(ctx, f2); err != nil {
		t.Fatal(err)
	}
	if got, err = s.CheckBaseline(ctx, f2.ID); err != nil || len(got) != 0 {
		t.Fatalf("missing baseline = %+v (err %v), want empty", got, err)
	}
}
