package state

import (
	"context"
	"database/sql"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/morphis/gummi/internal/domain"
)

func TestTeamworkSuccessAuditorAndChildren(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()

	sentinel := domain.SessionID("FF-200")
	orch := domain.SessionID("FF-201")
	auditor := domain.SessionID("FF-202")
	worker := domain.SessionID("FF-203")
	twID := domain.TeamworkID(sentinel)

	if err := s.CreateTeamwork(ctx, domain.Teamwork{
		ID:        twID,
		Sentinel:  sentinel,
		Swarm:     domain.SwarmID(orch),
		Project:   "demo-app",
		Dir:       "/tmp/demo-app",
		Phase:     domain.PhaseExecuting,
		Integrity: domain.IntegrityDevelopment,
		CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateSwarm(ctx, domain.Swarm{
		ID:          domain.SwarmID(orch),
		Name:        "demo-app",
		Coordinator: orch,
		CreatedAt:   time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.AddMember(ctx, domain.SwarmMember{
		Swarm:   domain.SwarmID(orch),
		Name:    "worker",
		Session: worker,
		AddedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}

	tw, ok, err := s.TeamworkOf(ctx, sentinel)
	if err != nil || !ok {
		t.Fatalf("TeamworkOf: ok=%v err=%v", ok, err)
	}
	tw.Orchestrator = orch
	if err := s.UpdateTeamwork(ctx, tw); err != nil {
		t.Fatal(err)
	}

	if _, ok, err := s.TeamworkBySuccessAuditor(ctx, auditor); err != nil || ok {
		t.Fatalf("expected no teamwork for unset auditor: ok=%v err=%v", ok, err)
	}
	if _, ok, err := s.TeamworkBySuccessAuditor(ctx, ""); err != nil || ok {
		t.Fatalf("expected no teamwork for empty auditor: ok=%v err=%v", ok, err)
	}

	if err := s.SetTeamworkSuccessAuditor(ctx, twID, auditor); err != nil {
		t.Fatal(err)
	}

	got, ok, err := s.TeamworkBySuccessAuditor(ctx, auditor)
	if err != nil || !ok {
		t.Fatalf("TeamworkBySuccessAuditor: ok=%v err=%v", ok, err)
	}
	if got.ID != twID || got.SuccessAuditor != auditor {
		t.Fatalf("got %+v, want ID=%s SuccessAuditor=%s", got, twID, auditor)
	}

	byID, err := s.TeamworkByID(ctx, twID)
	if err != nil {
		t.Fatal(err)
	}
	if byID.SuccessAuditor != auditor {
		t.Fatalf("TeamworkByID.SuccessAuditor = %q, want %q", byID.SuccessAuditor, auditor)
	}

	bySentinel, err := s.TeamworkChildrenBySentinel(ctx)
	if err != nil {
		t.Fatal(err)
	}
	kids := bySentinel[sentinel]
	if len(kids) != 3 {
		t.Fatalf("expected 3 children (orchestrator, success-auditor, worker), got %+v", kids)
	}
	foundAuditor := false
	for _, k := range kids {
		if k.Session == auditor && k.Name == domain.SuccessAuditorName && k.Kind == "team" && !k.Orchestrator && k.Active {
			foundAuditor = true
		}
	}
	if !foundAuditor {
		t.Fatalf("success auditor missing or malformed in TeamworkChildrenBySentinel: %+v", kids)
	}

	allChildren, err := s.TeamworkChildSessions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !allChildren[orch] || !allChildren[auditor] || !allChildren[worker] {
		t.Fatalf("TeamworkChildSessions missing expected child: %+v", allChildren)
	}
}

func TestTeamworkGateModeAndGeneration(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()

	if !domain.ValidGateMode(domain.GateModeAutonomous) || !domain.ValidGateMode(domain.GateModeHuman) {
		t.Fatal("expected valid gate modes to return true")
	}
	if domain.ValidGateMode("") || domain.ValidGateMode("auto") {
		t.Fatal("expected invalid gate modes to return false")
	}

	sentinel := domain.SessionID("FF-300")
	twID := domain.TeamworkID(sentinel)
	if err := s.CreateTeamwork(ctx, domain.Teamwork{
		ID:       twID,
		Sentinel: sentinel,
		Swarm:    domain.SwarmID("FF-301"),
		Project:  "gen-demo",
		Dir:      "/tmp/gen-demo",
	}); err != nil {
		t.Fatal(err)
	}
	got, ok, err := s.TeamworkOf(ctx, sentinel)
	if err != nil || !ok {
		t.Fatalf("TeamworkOf: ok=%v err=%v", ok, err)
	}
	if got.GateMode != domain.GateModeAutonomous || got.Generation != 1 {
		t.Fatalf("defaults = (gate=%q, gen=%d), want (autonomous, 1)", got.GateMode, got.Generation)
	}

	got.GateMode = domain.GateModeHuman
	if err := s.UpdateTeamwork(ctx, got); err != nil {
		t.Fatal(err)
	}
	got, err = s.TeamworkByID(ctx, twID)
	if err != nil {
		t.Fatal(err)
	}
	if got.GateMode != domain.GateModeHuman || got.Generation != 1 {
		t.Fatalf("after UpdateTeamwork = (gate=%q, gen=%d), want (human, 1)", got.GateMode, got.Generation)
	}

	gen, err := s.IncrementTeamworkGeneration(ctx, twID)
	if err != nil || gen != 2 {
		t.Fatalf("IncrementTeamworkGeneration #1 = (%d, %v), want (2, nil)", gen, err)
	}
	gen, err = s.IncrementTeamworkGeneration(ctx, twID)
	if err != nil || gen != 3 {
		t.Fatalf("IncrementTeamworkGeneration #2 = (%d, %v), want (3, nil)", gen, err)
	}
	got, err = s.TeamworkByID(ctx, twID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Generation != 3 {
		t.Fatalf("persisted Generation = %d, want 3", got.Generation)
	}
	if _, err := s.IncrementTeamworkGeneration(ctx, "tw-missing"); err == nil {
		t.Fatal("expected error incrementing missing teamwork")
	}
}

func TestTeamworkMilestonesRichFields(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()

	sentinel := domain.SessionID("FF-310")
	twID := domain.TeamworkID(sentinel)
	if err := s.CreateTeamwork(ctx, domain.Teamwork{
		ID:       twID,
		Sentinel: sentinel,
		Swarm:    domain.SwarmID("FF-311"),
	}); err != nil {
		t.Fatal(err)
	}

	if err := s.SetPlan(ctx, twID, []domain.Milestone{
		{
			Title:     "Schema",
			Gate:      "migrations pass",
			Track:     "backend",
			Assignees: []string{"p1-state"},
			Evidence:  []string{"board:#1"},
		},
		{
			Title:     "Engine",
			Gate:      "tests green",
			DependsOn: []int{1},
			Track:     "backend",
		},
	}); err != nil {
		t.Fatal(err)
	}

	added, err := s.AddMilestone(ctx, domain.Milestone{
		Teamwork:  twID,
		Title:     "UI",
		Gate:      "rendered",
		DependsOn: []int{1, 2},
		Track:     "frontend",
		Assignees: []string{"p1-ui"},
		Evidence:  []string{"artifact:PROGRESS.md"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if added.N != 3 || added.State != domain.MilestonePending {
		t.Fatalf("added = %+v, want N=3 State=pending", added)
	}

	// Empty title rejected.
	if _, err := s.AddMilestone(ctx, domain.Milestone{Teamwork: twID, Title: "  "}); err == nil {
		t.Fatal("expected error for empty title")
	}

	// Explicit unused N is respected.
	added5, err := s.AddMilestone(ctx, domain.Milestone{Teamwork: twID, N: 5, Title: "Audit"})
	if err != nil || added5.N != 5 {
		t.Fatalf("explicit N add = (%+v, %v), want N=5", added5, err)
	}

	// UpdateMilestone keeps rich fields untouched.
	if err := s.UpdateMilestone(ctx, twID, 1, domain.MilestoneDone, "landed"); err != nil {
		t.Fatal(err)
	}

	// PatchMilestone only updates non-nil fields.
	newState := domain.MilestoneActive
	newEvidence := []string{"board:#12", "artifact:PLAN.md"}
	if err := s.PatchMilestone(ctx, twID, 3, MilestonePatch{
		State:    &newState,
		Evidence: &newEvidence,
	}); err != nil {
		t.Fatal(err)
	}
	emptyDeps := []int{}
	if err := s.PatchMilestone(ctx, twID, 2, MilestonePatch{DependsOn: &emptyDeps}); err != nil {
		t.Fatal(err)
	}
	if err := s.PatchMilestone(ctx, twID, 99, MilestonePatch{State: &newState}); err == nil {
		t.Fatal("expected error patching missing milestone")
	}

	ms, err := s.Milestones(ctx, twID)
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) != 4 {
		t.Fatalf("got %d milestones, want 4", len(ms))
	}
	if ms[0].State != domain.MilestoneDone || ms[0].Notes != "landed" || ms[0].Track != "backend" || !slices.Equal(ms[0].Assignees, []string{"p1-state"}) || !slices.Equal(ms[0].Evidence, []string{"board:#1"}) {
		t.Fatalf("m[0] = %+v", ms[0])
	}
	if ms[1].DependsOn != nil || ms[1].Title != "Engine" || ms[1].Track != "backend" {
		t.Fatalf("m[1] = %+v", ms[1])
	}
	if ms[2].State != domain.MilestoneActive || !slices.Equal(ms[2].DependsOn, []int{1, 2}) || !slices.Equal(ms[2].Assignees, []string{"p1-ui"}) || !slices.Equal(ms[2].Evidence, newEvidence) {
		t.Fatalf("m[2] = %+v", ms[2])
	}
	if ms[3].N != 5 || ms[3].Title != "Audit" {
		t.Fatalf("m[3] = %+v", ms[3])
	}
}

func TestTeamworkP1MigrationsOnPreP1DB(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "pre-p1.db")
	raw, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Format(timeFmt)
	for _, stmt := range []string{
		`CREATE TABLE teamworks (
			id TEXT PRIMARY KEY,
			sentinel TEXT NOT NULL UNIQUE,
			swarm TEXT NOT NULL,
			orchestrator TEXT NOT NULL DEFAULT '',
			success_auditor TEXT NOT NULL DEFAULT '',
			project TEXT NOT NULL DEFAULT '',
			dir TEXT NOT NULL DEFAULT '',
			phase TEXT NOT NULL DEFAULT 'scoping',
			integrity TEXT NOT NULL DEFAULT 'development',
			created_at TEXT NOT NULL
		)`,
		`CREATE TABLE teamwork_milestones (
			teamwork TEXT NOT NULL,
			n INTEGER NOT NULL,
			title TEXT NOT NULL,
			state TEXT NOT NULL DEFAULT 'pending',
			gate TEXT NOT NULL DEFAULT '',
			notes TEXT NOT NULL DEFAULT '',
			updated_at TEXT NOT NULL,
			PRIMARY KEY (teamwork, n)
		)`,
		`CREATE TABLE swarm_members (
			swarm TEXT NOT NULL,
			name TEXT NOT NULL,
			session TEXT NOT NULL UNIQUE,
			copy_path TEXT NOT NULL DEFAULT '',
			added_at TEXT NOT NULL,
			removed_at TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (swarm, name)
		)`,
		`INSERT INTO teamworks (id, sentinel, swarm, project, dir, phase, integrity, created_at)
		 VALUES ('tw-FF-400', 'FF-400', 'sw-FF-401', 'legacy', '/tmp/legacy', 'executing', 'development', '` + now + `')`,
		`INSERT INTO teamwork_milestones (teamwork, n, title, state, gate, notes, updated_at)
		 VALUES ('tw-FF-400', 1, 'Legacy milestone', 'pending', 'old gate', '', '` + now + `')`,
		`INSERT INTO swarm_members (swarm, name, session, copy_path, added_at, removed_at)
		 VALUES ('sw-FF-401', 'legacy-worker', 'FF-402', '', '` + now + `', '')`,
	} {
		if _, err := raw.ExecContext(context.Background(), stmt); err != nil {
			_ = raw.Close()
			t.Fatal(err)
		}
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}

	// Open twice to verify idempotent migrations.
	for i := range 2 {
		s, err := OpenStore(dbPath)
		if err != nil {
			t.Fatalf("OpenStore #%d: %v", i+1, err)
		}
		ctx := context.Background()
		tw, ok, err := s.TeamworkOf(ctx, "FF-400")
		if err != nil || !ok {
			_ = s.Close()
			t.Fatalf("TeamworkOf #%d: ok=%v err=%v", i+1, ok, err)
		}
		if tw.GateMode != domain.GateModeAutonomous || tw.Generation != 1 {
			_ = s.Close()
			t.Fatalf("migrated teamwork #%d = %+v", i+1, tw)
		}
		ms, err := s.Milestones(ctx, "tw-FF-400")
		if err != nil || len(ms) != 1 || ms[0].Track != "" || ms[0].DependsOn != nil || ms[0].Assignees != nil || ms[0].Evidence != nil {
			_ = s.Close()
			t.Fatalf("migrated milestones #%d = %+v (err=%v)", i+1, ms, err)
		}
		members, err := s.MembersOf(ctx, "sw-FF-401")
		if err != nil || len(members) != 1 || members[0].ReadOnly || members[0].Owns != nil {
			_ = s.Close()
			t.Fatalf("migrated members #%d = %+v (err=%v)", i+1, members, err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
