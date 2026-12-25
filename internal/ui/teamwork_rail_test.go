package ui

import (
	"context"
	"testing"
	"time"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/state"
	"github.com/morphis/gummi/internal/ui/theme"
	"github.com/morphis/gummi/internal/webapi"
)

func TestTeamworkChildSessionsHiddenFromRailButOpenable(t *testing.T) {
	ws, store := uiRepo(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 25, 18, 0, 0, 0, time.UTC)

	sentinel := domain.Session{
		ID: "FF-001", Num: 1, Kind: domain.KindFreeform, Stage: domain.StageOpen,
		Title: "boom", Slug: "boom", CreatedAt: now, UpdatedAt: now,
	}
	orch := domain.Session{
		ID: "FF-002", Num: 2, Kind: domain.KindFreeform, Stage: domain.StageOpen,
		Title: "orchestrator · boom", Slug: "orchestrator-boom", Child: domain.ChildLink{Of: sentinel.ID},
		CreatedAt: now, UpdatedAt: now,
	}
	worker := domain.Session{
		ID: "FF-003", Num: 3, Kind: domain.KindFreeform, Stage: domain.StageOpen,
		Title: "@r2-worker", Slug: "r2-worker", Child: domain.ChildLink{Of: orch.ID},
		CreatedAt: now, UpdatedAt: now,
	}
	retired := domain.Session{
		ID: "FF-004", Num: 4, Kind: domain.KindFreeform, Stage: domain.StageDone,
		Title: "@r1-worker", Slug: "r1-worker", Child: domain.ChildLink{Of: orch.ID},
		CreatedAt: now, UpdatedAt: now,
	}
	for _, s := range []domain.Session{sentinel, orch, worker, retired} {
		if err := store.CreateSession(ctx, &s); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []state.Dispatch{
		{Session: orch.ID, Agent: sentinel.ID, CreatedAt: now},
		{Session: worker.ID, Agent: orch.ID, CreatedAt: now},
		{Session: retired.ID, Agent: orch.ID, CreatedAt: now},
	} {
		if err := store.RecordDispatch(ctx, d); err != nil {
			t.Fatal(err)
		}
	}
	swID := domain.SwarmID(orch.ID)
	if err := store.CreateSwarm(ctx, domain.Swarm{ID: swID, Name: "boom", Coordinator: orch.ID, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := store.AddMember(ctx, domain.SwarmMember{Swarm: swID, Name: "r2-worker", Session: worker.ID, AddedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := store.AddMember(ctx, domain.SwarmMember{Swarm: swID, Name: "r1-worker", Session: retired.ID, AddedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := store.RetireMember(ctx, swID, "r1-worker", now); err != nil {
		t.Fatal(err)
	}
	tw := domain.Teamwork{
		ID: domain.TeamworkID(sentinel.ID), Sentinel: sentinel.ID,
		Swarm: swID, Orchestrator: orch.ID, Project: "boom",
		Phase: domain.PhaseExecuting, Integrity: domain.IntegrityDevelopment,
		CreatedAt: now,
	}
	if err := store.CreateTeamwork(ctx, tw); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateTeamwork(ctx, tw); err != nil {
		t.Fatal(err)
	}

	m := NewShell(theme.GummiDark(), "v0-test")
	m.Attach(store, ws)
	msg := m.loadRows().(rowsMsg)
	if msg.err != nil {
		t.Fatal(msg.err)
	}
	m.rows = msg.rows

	// Web rail shows only Sentinel — orchestrator and workers are hidden.
	webWS := m.WebWorkspace()
	if len(webWS.Rows) != 1 || webWS.Rows[0].ID != string(sentinel.ID) {
		t.Fatalf("WebWorkspace().Rows = %+v, want only Sentinel %s", webWS.Rows, sentinel.ID)
	}
	if webWS.Rows[0].Status != webapi.StatusIdle || webWS.Rows[0].Team != "standing by" {
		t.Fatalf("idle team row = status %q team %q, want idle / standing by", webWS.Rows[0].Status, webWS.Rows[0].Team)
	}
	// When a hidden worker is busy, Sentinel promotes to Running with the team summary.
	m.turnSending[worker.ID] = "working"
	webWS = m.WebWorkspace()
	if webWS.Rows[0].Status != webapi.StatusRunning || webWS.Rows[0].Team != "@r2-worker working" || webWS.Rows[0].Line != "" {
		t.Fatalf("busy worker row = status %q team %q line %q, want running / @r2-worker working / ''",
			webWS.Rows[0].Status, webWS.Rows[0].Team, webWS.Rows[0].Line)
	}
	if m.priorityOfRow(m.rows[0]) != prioRunning {
		t.Fatalf("priorityOfRow(sentinel) with busy worker = %v, want prioRunning", m.priorityOfRow(m.rows[0]))
	}
	// When multiple team members are busy, summary reports the count.
	m.turnSending[orch.ID] = "coordinating"
	webWS = m.WebWorkspace()
	if webWS.Rows[0].Team != "2 working" {
		t.Fatalf("two busy members team = %q, want '2 working'", webWS.Rows[0].Team)
	}
	delete(m.turnSending, worker.ID)
	delete(m.turnSending, orch.ID)

	// TUI displayOrder shows only Sentinel.
	order := m.displayOrder()
	if len(order) != 1 || m.rows[order[0]].F.ID != sentinel.ID {
		t.Fatalf("displayOrder() len=%d, want only Sentinel", len(order))
	}
	// Hidden teamwork children remain openable via WebSession (Members tab).
	if sess, ok := m.WebSession(string(worker.ID)); !ok || sess.ID != string(worker.ID) {
		t.Fatalf("WebSession(%s) = (%+v, %v), want openable", worker.ID, sess, ok)
	}
	if sess, ok := m.WebSession(string(orch.ID)); !ok || sess.ID != string(orch.ID) {
		t.Fatalf("WebSession(%s) = (%+v, %v), want openable", orch.ID, sess, ok)
	}

	// If a teamwork child has an escalated question (Needs you), it surfaces.
	m.inbox.put(attnItem{Session: worker.ID, Kind: attnQuestion, Text: "Approve scope?", At: now})
	webWS = m.WebWorkspace()
	if len(webWS.Rows) != 2 {
		t.Fatalf("WebWorkspace().Rows with escalated worker = %d, want 2 (Sentinel + escalated worker)", len(webWS.Rows))
	}
	order = m.displayOrder()
	if len(order) != 2 {
		t.Fatalf("displayOrder() with escalated worker = %d, want 2", len(order))
	}
}
