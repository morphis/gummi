package ui

import (
	"context"
	"testing"
	"time"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/state"
	"github.com/morphis/gummi/internal/ui/theme"
)

func TestWebSwarmTeamworkIncludesLeadsAndAuditor(t *testing.T) {
	ws, store := uiRepo(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 28, 5, 0, 0, 0, time.UTC)

	sentinel := domain.Session{
		ID: "FF-101", Num: 101, Kind: domain.KindFreeform, Stage: domain.StageOpen,
		Title: "ship widget", Slug: "ship-widget", CreatedAt: now, UpdatedAt: now,
	}
	orch := domain.Session{
		ID: "FF-102", Num: 102, Kind: domain.KindFreeform, Stage: domain.StageOpen,
		Title: "orchestrator · ship-widget", Slug: "orchestrator-ship-widget",
		Child: domain.ChildLink{Of: sentinel.ID}, CreatedAt: now, UpdatedAt: now,
	}
	auditor := domain.Session{
		ID: "FF-103", Num: 103, Kind: domain.KindFreeform, Stage: domain.StageOpen,
		Title: "success-auditor · ship-widget", Slug: "success-auditor-ship-widget",
		Child: domain.ChildLink{Of: sentinel.ID}, CreatedAt: now, UpdatedAt: now,
	}
	worker := domain.Session{
		ID: "FF-104", Num: 104, Kind: domain.KindFreeform, Stage: domain.StageOpen,
		Title: "@builder", Slug: "builder",
		Child: domain.ChildLink{Of: orch.ID}, CreatedAt: now, UpdatedAt: now,
	}
	for _, s := range []domain.Session{sentinel, orch, auditor, worker} {
		if err := store.CreateSession(ctx, &s); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []state.Dispatch{
		{Session: orch.ID, Agent: sentinel.ID, CreatedAt: now},
		{Session: auditor.ID, Agent: sentinel.ID, CreatedAt: now},
		{Session: worker.ID, Agent: orch.ID, CreatedAt: now},
	} {
		if err := store.RecordDispatch(ctx, d); err != nil {
			t.Fatal(err)
		}
	}
	swID := domain.SwarmID(orch.ID)
	if err := store.CreateSwarm(ctx, domain.Swarm{ID: swID, Name: "ship-widget", Coordinator: orch.ID, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := store.AddMember(ctx, domain.SwarmMember{Swarm: swID, Name: "builder", Session: worker.ID, AddedAt: now}); err != nil {
		t.Fatal(err)
	}
	tw := domain.Teamwork{
		ID: domain.TeamworkID(sentinel.ID), Sentinel: sentinel.ID,
		Swarm: swID, Orchestrator: orch.ID, SuccessAuditor: auditor.ID,
		Project: "ship-widget", Phase: domain.PhaseExecuting, Integrity: domain.IntegrityDevelopment,
		CreatedAt: now,
	}
	if err := store.CreateTeamwork(ctx, tw); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateTeamwork(ctx, tw); err != nil {
		t.Fatal(err)
	}
	// Seed board posts from sentinel and orchestrator to verify LastN/LastWords.
	if _, err := store.AppendPost(ctx, domain.SwarmPost{Swarm: swID, From: domain.SentinelName, Text: "scope approved @orchestrator", Mentions: []string{domain.OrchestratorName}, At: now}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AppendPost(ctx, domain.SwarmPost{Swarm: swID, From: domain.OrchestratorName, Text: "@builder start m1", Mentions: []string{"builder"}, At: now}); err != nil {
		t.Fatal(err)
	}

	eng := engine.New(engine.Config{Workspace: ws, Store: store, Agents: singleAgent(agent.NewFake("ok")), Model: "fake-model"})
	t.Cleanup(func() { _ = eng.Close() })
	m := NewShell(theme.GummiDark(), "v0-test")
	m.Attach(store, ws)
	m.AttachEngine(eng)

	for _, openID := range []domain.SessionID{sentinel.ID, orch.ID, auditor.ID, worker.ID} {
		sum := m.webTeamworkSummary(ctx, openID)
		if sum == nil || sum.Project != "ship-widget" {
			t.Fatalf("webTeamworkSummary(%s) = %+v, want project ship-widget", openID, sum)
		}
		got, ok, err := m.webSwarm(ctx, openID)
		if err != nil || !ok {
			t.Fatalf("webSwarm(%s) = (%v, %v), want ok", openID, ok, err)
		}
		if got.Teamwork == nil || got.Teamwork.Orchestrator != string(orch.ID) {
			t.Fatalf("webSwarm(%s).Teamwork = %+v, want orchestrator %s", openID, got.Teamwork, orch.ID)
		}
		wantOrder := []struct {
			name    string
			session domain.SessionID
			state   string
		}{
			{domain.SentinelName, sentinel.ID, "waiting"},
			{domain.OrchestratorName, orch.ID, "waiting"},
			{domain.SuccessAuditorName, auditor.ID, "waiting"},
			{"builder", worker.ID, "waiting"},
		}
		if len(got.Members) != len(wantOrder) {
			t.Fatalf("webSwarm(%s).Members len=%d (%+v), want %d", openID, len(got.Members), got.Members, len(wantOrder))
		}
		for i, w := range wantOrder {
			if got.Members[i].Name != w.name || got.Members[i].Session != string(w.session) || got.Members[i].State != w.state {
				t.Fatalf("webSwarm(%s).Members[%d] = %+v, want name=%q session=%q state=%q", openID, i, got.Members[i], w.name, w.session, w.state)
			}
		}
		if got.Members[0].LastN != 1 || got.Members[1].LastN != 2 {
			t.Fatalf("expected sentinel LastN=1 and orchestrator LastN=2, got %d and %d", got.Members[0].LastN, got.Members[1].LastN)
		}
	}
}

func TestWebSwarmPlainSwarmKeepsCoordinator(t *testing.T) {
	ws, store := uiRepo(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 28, 5, 10, 0, 0, time.UTC)

	coord := domain.Session{
		ID: "FF-201", Num: 201, Kind: domain.KindFreeform, Stage: domain.StageOpen,
		Title: "plain swarm", Slug: "plain-swarm", CreatedAt: now, UpdatedAt: now,
	}
	worker := domain.Session{
		ID: "FF-202", Num: 202, Kind: domain.KindFreeform, Stage: domain.StageOpen,
		Title: "@fix", Slug: "fix", Child: domain.ChildLink{Of: coord.ID}, CreatedAt: now, UpdatedAt: now,
	}
	for _, s := range []domain.Session{coord, worker} {
		if err := store.CreateSession(ctx, &s); err != nil {
			t.Fatal(err)
		}
	}
	swID := domain.SwarmID(coord.ID)
	if err := store.CreateSwarm(ctx, domain.Swarm{ID: swID, Name: "plain", Coordinator: coord.ID, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := store.AddMember(ctx, domain.SwarmMember{Swarm: swID, Name: "fix", Session: worker.ID, AddedAt: now}); err != nil {
		t.Fatal(err)
	}

	eng := engine.New(engine.Config{Workspace: ws, Store: store, Agents: singleAgent(agent.NewFake("ok")), Model: "fake-model"})
	t.Cleanup(func() { _ = eng.Close() })
	m := NewShell(theme.GummiDark(), "v0-test")
	m.Attach(store, ws)
	m.AttachEngine(eng)

	got, ok, err := m.webSwarm(ctx, coord.ID)
	if err != nil || !ok {
		t.Fatalf("webSwarm(%s) = (%v, %v), want ok", coord.ID, ok, err)
	}
	if got.Teamwork != nil {
		t.Fatalf("plain swarm unexpectedly has Teamwork ledger: %+v", got.Teamwork)
	}
	if len(got.Members) != 2 || got.Members[0].Name != domain.CoordinatorName || got.Members[0].Session != string(coord.ID) || got.Members[1].Name != "fix" {
		t.Fatalf("plain swarm Members = %+v, want [coordinator, fix]", got.Members)
	}
}

func TestWebSwarmProjectsP1Fields(t *testing.T) {
	ws, store := uiRepo(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 28, 6, 0, 0, 0, time.UTC)

	sentinel := domain.Session{
		ID: "FF-301", Num: 301, Kind: domain.KindFreeform, Stage: domain.StageOpen,
		Title: "p1 ship", Slug: "p1-ship", CreatedAt: now, UpdatedAt: now,
	}
	orch := domain.Session{
		ID: "FF-302", Num: 302, Kind: domain.KindFreeform, Stage: domain.StageOpen,
		Title: "orchestrator · p1-ship", Slug: "orchestrator-p1-ship",
		Child: domain.ChildLink{Of: sentinel.ID}, CreatedAt: now, UpdatedAt: now,
	}
	critic := domain.Session{
		ID: "FF-303", Num: 303, Kind: domain.KindFreeform, Stage: domain.StageOpen,
		Title: "@critic", Slug: "critic",
		Child: domain.ChildLink{Of: orch.ID}, CreatedAt: now, UpdatedAt: now,
	}
	for _, s := range []domain.Session{sentinel, orch, critic} {
		if err := store.CreateSession(ctx, &s); err != nil {
			t.Fatal(err)
		}
	}
	swID := domain.SwarmID(orch.ID)
	if err := store.CreateSwarm(ctx, domain.Swarm{ID: swID, Name: "p1-ship", Coordinator: orch.ID, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := store.AddMember(ctx, domain.SwarmMember{
		Swarm: swID, Name: "critic", Session: critic.ID, AddedAt: now,
		ReadOnly: true, Owns: []string{"internal/ui/**", "internal/web/routes_swarm.go"},
	}); err != nil {
		t.Fatal(err)
	}
	tw := domain.Teamwork{
		ID: domain.TeamworkID(sentinel.ID), Sentinel: sentinel.ID,
		Swarm: swID, Orchestrator: orch.ID,
		Project: "p1-ship", Dir: "/tmp/p1-ship", Phase: domain.PhaseExecuting,
		Integrity: domain.IntegrityDemo, GateMode: domain.GateModeHuman, Generation: 3,
		CreatedAt: now,
	}
	if err := store.CreateTeamwork(ctx, tw); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateTeamwork(ctx, tw); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddMilestone(ctx, domain.Milestone{
		Teamwork: tw.ID, N: 1, Title: "Core API", State: domain.MilestoneGated,
		Gate: "tests green", DependsOn: []int{}, Track: "backend",
		Assignees: []string{"builder"}, Evidence: []string{"board:#4", "artifact:PROGRESS.md"},
		UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddMilestone(ctx, domain.Milestone{
		Teamwork: tw.ID, N: 2, Title: "UI Controls", State: domain.MilestonePending,
		Gate: "manual check", DependsOn: []int{1}, Track: "ui",
		Assignees: []string{"ui-worker"}, Evidence: []string{},
		UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}

	eng := engine.New(engine.Config{Workspace: ws, Store: store, Agents: singleAgent(agent.NewFake("ok")), Model: "fake-model"})
	t.Cleanup(func() { _ = eng.Close() })
	m := NewShell(theme.GummiDark(), "v0-test")
	m.Attach(store, ws)
	m.AttachEngine(eng)

	sum := m.webTeamworkSummary(ctx, sentinel.ID)
	if sum == nil || sum.GateMode != domain.GateModeHuman || sum.Generation != 3 || sum.Milestones != 2 {
		t.Fatalf("webTeamworkSummary = %+v, want gateMode=human gen=3 milestones=2", sum)
	}

	got, ok, err := m.webSwarm(ctx, sentinel.ID)
	if err != nil || !ok {
		t.Fatalf("webSwarm = (%v, %v), want ok", ok, err)
	}
	if got.Teamwork == nil {
		t.Fatal("expected Teamwork ledger")
	}
	if got.Teamwork.GateMode != domain.GateModeHuman || got.Teamwork.Generation != 3 || got.Teamwork.Dir != "/tmp/p1-ship" {
		t.Fatalf("Teamwork = %+v, want gateMode=human gen=3 dir=/tmp/p1-ship", got.Teamwork)
	}
	if len(got.Teamwork.Milestones) != 2 {
		t.Fatalf("Milestones len = %d, want 2", len(got.Teamwork.Milestones))
	}
	m2 := got.Teamwork.Milestones[1]
	if m2.Track != "ui" || len(m2.DependsOn) != 1 || m2.DependsOn[0] != 1 || len(m2.Assignees) != 1 || m2.Assignees[0] != "ui-worker" {
		t.Fatalf("Milestone[1] = %+v, want track=ui dependsOn=[1] assignees=[ui-worker]", m2)
	}
	m1 := got.Teamwork.Milestones[0]
	if len(m1.Evidence) != 2 || m1.Evidence[0] != "board:#4" {
		t.Fatalf("Milestone[0].Evidence = %+v, want [board:#4 artifact:PROGRESS.md]", m1.Evidence)
	}
	var foundCritic bool
	for _, mem := range got.Members {
		if mem.Name == "critic" {
			foundCritic = true
			if !mem.ReadOnly || len(mem.Owns) != 2 || mem.Owns[0] != "internal/ui/**" {
				t.Fatalf("critic member = %+v, want ReadOnly=true Owns=[internal/ui/** ...]", mem)
			}
		}
	}
	if !foundCritic {
		t.Fatalf("critic not found in Members: %+v", got.Members)
	}
}
