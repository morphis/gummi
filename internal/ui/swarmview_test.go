package ui

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/ui/theme"
	"github.com/morphis/gummi/internal/webapi"
)

func TestSwarmOverlayTabsAndRender(t *testing.T) {
	ws, store := uiRepo(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 28, 6, 0, 0, 0, time.UTC)

	sentinel := domain.Session{
		ID: "FF-401", Num: 401, Kind: domain.KindFreeform, Stage: domain.StageOpen,
		Title: "alpha", Slug: "alpha", CreatedAt: now, UpdatedAt: now,
	}
	worker := domain.Session{
		ID: "FF-402", Num: 402, Kind: domain.KindFreeform, Stage: domain.StageOpen,
		Title: "@builder", Slug: "builder", Child: domain.ChildLink{Of: sentinel.ID},
		CreatedAt: now, UpdatedAt: now,
	}
	for _, s := range []domain.Session{sentinel, worker} {
		if err := store.CreateSession(ctx, &s); err != nil {
			t.Fatal(err)
		}
	}

	eng := engine.New(engine.Config{Workspace: ws, Store: store, Agents: singleAgent(agent.NewFake("ok")), Model: "fake-model"})
	t.Cleanup(func() { _ = eng.Close() })
	m := NewShell(theme.GummiDark(), "v0-test")
	m.Attach(store, ws)
	m.AttachEngine(eng)
	m.rows = []sessionRow{{F: sentinel}, {F: worker}}

	sw := webapi.Swarm{
		ID:   "sw-alpha",
		Name: "alpha",
		Members: []webapi.SwarmMember{
			{Name: "sentinel", Session: string(sentinel.ID), State: "waiting", Model: "fake-model"},
			{Name: "builder", Session: string(worker.ID), State: "active", ReadOnly: true, Owns: []string{"internal/ui/**"}, Model: "fake-model", Spent: 250},
		},
		Posts: []webapi.SwarmPost{
			{N: 1, From: "sentinel", Mentions: []string{"builder"}, Text: "start milestone 1 with full details\nsecond line here", At: now},
		},
		LastN: 1,
		Teamwork: &webapi.TeamworkLedger{
			Phase:      domain.PhaseExecuting,
			Project:    "alpha",
			GateMode:   domain.GateModeHuman,
			Generation: 2,
			Milestones: []webapi.TeamworkMilestone{
				{N: 1, Title: "Build overlay", State: domain.MilestoneActive, Track: "ui", DependsOn: []int{}, Assignees: []string{"builder"}},
			},
		},
	}

	d := newSwarmOverlayDialog(m, sw)
	s := m.styles

	// Board tab render + Enter expand toggle.
	v := ansi.Strip(d.View(s, 100, 24))
	if !strings.Contains(v, "Teamwork · alpha") || !strings.Contains(v, "sentinel") {
		t.Fatalf("board view missing header/post:\n%s", v)
	}
	done, _ := d.HandleKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	if done || d.expandedPost != 1 {
		t.Fatalf("enter on board post: done=%v expandedPost=%d, want false, 1", done, d.expandedPost)
	}
	vExp := ansi.Strip(d.View(s, 100, 24))
	if !strings.Contains(vExp, "second line here") {
		t.Fatalf("expanded board post missing second line:\n%s", vExp)
	}

	// Switch to Milestones tab via "2".
	d.HandleKey(tea.KeyPressMsg{Code: '2', Text: "2"})
	if d.tab != swarmTabMilestones {
		t.Fatalf("tab = %d, want %d", d.tab, swarmTabMilestones)
	}
	vMs := ansi.Strip(d.View(s, 100, 24))
	if !strings.Contains(vMs, "Build overlay") || !strings.Contains(vMs, "@builder") {
		t.Fatalf("milestones view missing row:\n%s", vMs)
	}

	// Switch to Members tab via Tab.
	d.HandleKey(tea.KeyPressMsg{Code: tea.KeyTab})
	if d.tab != swarmTabMembers {
		t.Fatalf("tab = %d, want %d", d.tab, swarmTabMembers)
	}
	vMem := ansi.Strip(d.View(s, 100, 24))
	if !strings.Contains(vMem, "read-only") || !strings.Contains(vMem, "$2.50") {
		t.Fatalf("members view missing read-only/spend:\n%s", vMem)
	}

	// Esc closes overlay.
	done, _ = d.HandleKey(tea.KeyPressMsg{Code: tea.KeyEscape})
	if !done {
		t.Fatal("esc did not close swarm overlay")
	}

	// g w closes overlay too.
	d.HandleKey(tea.KeyPressMsg{Code: 'g', Text: "g"})
	done, _ = d.HandleKey(tea.KeyPressMsg{Code: 'w', Text: "w"})
	if !done {
		t.Fatal("g w did not close swarm overlay")
	}
}

func TestSwarmOverlayJumpToNeedsYou(t *testing.T) {
	ws, store := uiRepo(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 28, 6, 10, 0, 0, time.UTC)

	parent := domain.Session{
		ID: "FF-501", Num: 501, Kind: domain.KindFreeform, Stage: domain.StageOpen,
		Title: "parent", Slug: "parent", CreatedAt: now, UpdatedAt: now,
	}
	child := domain.Session{
		ID: "FF-502", Num: 502, Kind: domain.KindFreeform, Stage: domain.StageOpen,
		Title: "@asker", Slug: "asker", Child: domain.ChildLink{Of: parent.ID},
		CreatedAt: now, UpdatedAt: now,
	}
	for _, s := range []domain.Session{parent, child} {
		if err := store.CreateSession(ctx, &s); err != nil {
			t.Fatal(err)
		}
	}

	eng := engine.New(engine.Config{Workspace: ws, Store: store, Agents: singleAgent(agent.NewFake("ok")), Model: "fake-model"})
	t.Cleanup(func() { _ = eng.Close() })
	m := NewShell(theme.GummiDark(), "v0-test")
	m.Attach(store, ws)
	m.AttachEngine(eng)
	m.rows = []sessionRow{
		{F: parent},
		{F: child},
	}
	m.inbox.add(child.ID, attnQuestion, "proceed?")

	sw := webapi.Swarm{
		ID:   "sw-jump",
		Name: "jump",
		Members: []webapi.SwarmMember{
			{Name: "coordinator", Session: string(parent.ID), State: "waiting"},
			{Name: "asker", Session: string(child.ID), State: "waiting"},
		},
	}
	d := newSwarmOverlayDialog(m, sw)
	if got := d.firstNeedsYou(); got != child.ID {
		t.Fatalf("firstNeedsYou() = %q, want %q", got, child.ID)
	}

	done, _ := d.HandleKey(tea.KeyPressMsg{Code: 'J', Text: "J"})
	if !done {
		t.Fatal("J did not close overlay when jumping to needs-you member")
	}
	if r, ok := m.selected(); !ok || r.F.ID != child.ID {
		t.Fatalf("after J jump, selected = %v, want %s", r.F.ID, child.ID)
	}
}
