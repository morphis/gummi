package state

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/morphis/gummi/internal/domain"
)

func swarmRow(id string, coordinator domain.SessionID) domain.Swarm {
	return domain.Swarm{ID: domain.SwarmID(coordinator), Coordinator: coordinator, CreatedAt: time.Now()}
}

func memberRow(swarm, name string, session domain.SessionID) domain.SwarmMember {
	return domain.SwarmMember{Swarm: swarm, Name: name, Session: session, AddedAt: time.Now()}
}

func TestSwarmRowsAndRoster(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	coord := domain.SessionID("FF-100")

	if err := s.CreateSwarm(ctx, swarmRow("", coord)); err != nil {
		t.Fatal(err)
	}
	// one swarm per coordinating session
	if err := s.CreateSwarm(ctx, swarmRow("", coord)); err == nil {
		t.Fatal("a second swarm for one coordinator should be refused")
	}
	sw, ok, err := s.SwarmOf(ctx, coord)
	if err != nil || !ok {
		t.Fatalf("the coordinator's swarm: ok=%v err=%v", ok, err)
	}
	if sw.ID != domain.SwarmID(coord) || sw.Name != "" {
		t.Fatalf("the swarm reads %+v, want its derived id and no name yet", sw)
	}
	if _, ok, _ := s.SwarmOf(ctx, "FF-101"); ok {
		t.Fatal("a session with no swarm read one")
	}
	if err := s.NameSwarm(ctx, sw.ID, "Test Lift"); err != nil {
		t.Fatal(err)
	}
	if sw, _ = s.SwarmByID(ctx, sw.ID); sw.Name != "Test Lift" {
		t.Fatalf("the swarm is named %q", sw.Name)
	}

	if err := s.AddMember(ctx, memberRow(sw.ID, "schedule-tests", "FF-201")); err != nil {
		t.Fatal(err)
	}
	if err := s.AddMember(ctx, memberRow(sw.ID, "schedule-tests", "FF-202")); err == nil ||
		!strings.Contains(err.Error(), "schedule-tests") {
		t.Fatalf("a taken name = %v, want it refused", err)
	}
	if err := s.AddMember(ctx, memberRow(sw.ID, "verifier", "FF-201")); err == nil {
		t.Fatal("a session playing two members should be refused")
	}
	if err := s.AddMember(ctx, memberRow(sw.ID, "verifier", "FF-203")); err != nil {
		t.Fatal(err)
	}
	roster, err := s.MembersOf(ctx, sw.ID)
	if err != nil || len(roster) != 2 {
		t.Fatalf("the roster holds %d members (%v), want 2", len(roster), err)
	}
	if roster[0].Name != "schedule-tests" || !roster[0].OnRoster() {
		t.Fatalf("the first member reads %+v", roster[0])
	}
	m, ok, err := s.MemberOfSession(ctx, "FF-203")
	if err != nil || !ok || m.Name != "verifier" {
		t.Fatalf("FF-203 plays %+v (ok=%v, err=%v)", m, ok, err)
	}
	if _, ok, _ := s.MemberOfSession(ctx, "FF-999"); ok {
		t.Fatal("a session with no member read one")
	}

	// retiring is terminal and idempotent
	if err := s.RetireMember(ctx, sw.ID, "verifier", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := s.RetireMember(ctx, sw.ID, "verifier", time.Now()); err != nil {
		t.Fatalf("retiring a retired member: %v", err)
	}
	if err := s.RetireMember(ctx, sw.ID, "nobody", time.Now()); err == nil {
		t.Fatal("retiring a name that is nobody should be refused")
	}
	roster, _ = s.MembersOf(ctx, sw.ID)
	for _, m := range roster {
		if m.Name == "verifier" && m.OnRoster() {
			t.Fatal("@verifier is still on the roster")
		}
	}
}

func TestSwarmBoard(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	sw := swarmRow("", "FF-100")
	if err := s.CreateSwarm(ctx, sw); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AppendPost(ctx, domain.SwarmPost{Swarm: sw.ID, Text: "nobody said this"}); err == nil {
		t.Fatal("a post with no sender should be refused")
	}
	if _, err := s.AppendPost(ctx, domain.SwarmPost{Swarm: sw.ID, From: "coordinator", Text: "  "}); err == nil {
		t.Fatal("a post with no words should be refused")
	}
	n1, err := s.AppendPost(ctx, domain.SwarmPost{Swarm: sw.ID, From: domain.CoordinatorName, Text: "briefs", Mentions: []string{"parser"}, At: time.Now()})
	if err != nil || n1 != 1 {
		t.Fatalf("the first post numbered %d (%v), want 1", n1, err)
	}
	n2, _ := s.AppendPost(ctx, domain.SwarmPost{Swarm: sw.ID, From: "parser", Text: "on it", At: time.Now()})
	if n2 != 2 {
		t.Fatalf("the second post numbered %d, want 2", n2)
	}
	posts, err := s.PostsSince(ctx, sw.ID, 0)
	if err != nil || len(posts) != 2 || posts[0].N != 1 || posts[1].From != "parser" {
		t.Fatalf("the board reads %+v (%v)", posts, err)
	}
	if posts[0].Mentions == nil || posts[0].Mentions[0] != "parser" {
		t.Fatalf("the first post's mentions read %v", posts[0].Mentions)
	}
	if posts[0].At.IsZero() {
		t.Fatal("the first post has no time")
	}
	tail, _ := s.PostsSince(ctx, sw.ID, 1)
	if len(tail) != 1 || tail[0].N != 2 {
		t.Fatalf("the board from #1 reads %+v", tail)
	}
	if last, _ := s.LastPostN(ctx, sw.ID); last != 2 {
		t.Fatalf("the board's last post is #%d, want 2", last)
	}
	if last, _ := s.LastPostN(ctx, "sw-FF-404"); last != 0 {
		t.Fatalf("an empty board's last post is #%d, want 0", last)
	}
}

func TestSwarmMonitorWakeAndCopy(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	sw := swarmRow("", "FF-100")
	if err := s.CreateSwarm(ctx, sw); err != nil {
		t.Fatal(err)
	}
	if claimed, err := s.ClaimMonitorWake(ctx, sw.ID, 4); err != nil || !claimed {
		t.Fatalf("claiming the monitor's wake: claimed=%v err=%v", claimed, err)
	}
	if n, _ := s.MonitorWakeN(ctx, sw.ID); n != 4 {
		t.Fatalf("the monitor was woken on #%d, want 4", n)
	}
	if claimed, _ := s.ClaimMonitorWake(ctx, sw.ID, 4); claimed {
		t.Fatal("the same quiet spell claimed the monitor's wake twice")
	}
	if claimed, _ := s.ClaimMonitorWake(ctx, sw.ID, 6); !claimed {
		t.Fatal("a later post did not re-arm the monitor's wake")
	}
	if claimed, _ := s.ClaimMonitorWake(ctx, sw.ID, 6); claimed {
		t.Fatal("claiming the same post twice succeeded")
	}

	m := memberRow(sw.ID, "parser", "FF-201")
	m.CopyPath = "/tmp/somewhere/copy"
	if err := s.AddMember(ctx, m); err != nil {
		t.Fatal(err)
	}
	path, ok, err := s.MemberCopyOf(ctx, "FF-201")
	if err != nil || !ok || path != m.CopyPath {
		t.Fatalf("@parser's copy reads %q (ok=%v, err=%v)", path, ok, err)
	}
	if err := s.SetMemberCopy(ctx, sw.ID, "parser", "/tmp/other"); err != nil {
		t.Fatal(err)
	}
	if path, _, _ = s.MemberCopyOf(ctx, "FF-201"); path != "/tmp/other" {
		t.Fatalf("@parser's copy reads %q, want /tmp/other", path)
	}
	if err := s.RetireMember(ctx, sw.ID, "parser", time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.MemberCopyOf(ctx, "FF-201"); ok {
		t.Fatal("a retired member still reads a copy")
	}
}

func TestSwarmMemberReadOnlyAndOwns(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	sw := swarmRow("", "FF-500")
	if err := s.CreateSwarm(ctx, sw); err != nil {
		t.Fatal(err)
	}

	ro := memberRow(sw.ID, "critic", "FF-501")
	ro.ReadOnly = true
	if err := s.AddMember(ctx, ro); err != nil {
		t.Fatal(err)
	}

	rw := memberRow(sw.ID, "writer", "FF-502")
	rw.Owns = []string{"internal/engine/swarm.go", "internal/ui/**"}
	if err := s.AddMember(ctx, rw); err != nil {
		t.Fatal(err)
	}

	gotRO, ok, err := s.MemberOfSession(ctx, "FF-501")
	if err != nil || !ok {
		t.Fatalf("MemberOfSession(critic): ok=%v err=%v", ok, err)
	}
	if !gotRO.ReadOnly || gotRO.Owns != nil {
		t.Fatalf("critic = %+v, want ReadOnly=true Owns=nil", gotRO)
	}

	gotRW, ok, err := s.MemberOfSession(ctx, "FF-502")
	if err != nil || !ok {
		t.Fatalf("MemberOfSession(writer): ok=%v err=%v", ok, err)
	}
	if gotRW.ReadOnly || !slices.Equal(gotRW.Owns, rw.Owns) {
		t.Fatalf("writer = %+v, want ReadOnly=false Owns=%v", gotRW, rw.Owns)
	}

	roster, err := s.MembersOf(ctx, sw.ID)
	if err != nil || len(roster) != 2 {
		t.Fatalf("MembersOf = (%d, %v), want 2", len(roster), err)
	}
	for _, m := range roster {
		switch m.Name {
		case "critic":
			if !m.ReadOnly || m.Owns != nil {
				t.Fatalf("roster critic = %+v", m)
			}
		case "writer":
			if m.ReadOnly || !slices.Equal(m.Owns, rw.Owns) {
				t.Fatalf("roster writer = %+v", m)
			}
		}
	}
}
