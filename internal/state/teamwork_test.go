package state

import (
	"context"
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
