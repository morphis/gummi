package engine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/config"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/sessionmint"
)

// swarmFake answers every session's turns and records each by the session
// it was sent to, with the opts each session was started on.
type swarmFake struct {
	*agent.Fake
	mu    sync.Mutex
	opts  map[string]agent.SessionOpts
	turns map[string][]string
}

func newSwarmFake() *swarmFake {
	s := &swarmFake{Fake: agent.NewFake(""), opts: map[string]agent.SessionOpts{}, turns: map[string][]string{}}
	s.Caps = agent.Capabilities{ClientTools: true, Interrupt: true, UsageEvents: true}
	s.Responder = func(opts agent.SessionOpts, msg string) []agent.Event {
		s.mu.Lock()
		s.opts[opts.GummiSessionID] = opts
		s.turns[opts.GummiSessionID] = append(s.turns[opts.GummiSessionID], msg)
		s.mu.Unlock()
		return []agent.Event{{Kind: agent.EventMessage, Text: "done"}, {Kind: agent.EventIdle}}
	}
	return s
}

func (s *swarmFake) toolsOf(id domain.SessionID) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var names []string
	for _, td := range s.opts[string(id)].Tools {
		names = append(names, td.Name)
	}
	return names
}

func (s *swarmFake) turnsOf(id domain.SessionID) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.turns[string(id)]...)
}

func (s *swarmFake) waitTurn(t *testing.T, id domain.SessionID, want string) int {
	t.Helper()
	deadline := time.Now().Add(testWaitTimeout)
	for time.Now().Before(deadline) {
		if n := countTurns(s, id, want); n > 0 {
			return n
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("%s was never sent a turn holding %q; it was sent %q", id, want, s.turnsOf(id))
	return 0
}

func countTurns(s *swarmFake, id domain.SessionID, want string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, m := range s.turns[string(id)] {
		if strings.Contains(m, want) {
			n++
		}
	}
	return n
}

// swarmEngine is an engine whose session FF-001 coordinates a swarm, with
// the person's allowance on and an envelope of $20.
func swarmEngine(t *testing.T) (*Engine, *swarmFake, domain.Session, domain.Swarm) {
	t.Helper()
	ag := newSwarmFake()
	e := newEngine(t, ag)
	f := freeformSession(1, "lift the tests")
	f.Budget.Envelope = 20
	createSession(t, e.cfg.Store, f)
	sw := domain.Swarm{ID: domain.SwarmID(f.ID), Coordinator: f.ID, CreatedAt: time.Now()}
	if err := e.cfg.Store.CreateSwarm(context.Background(), sw); err != nil {
		t.Fatal(err)
	}
	sw, _, _ = e.cfg.Store.SwarmOf(context.Background(), f.ID)
	return e, ag, f, sw
}

func memberArgs(t *testing.T, name, brief string, envelope int) json.RawMessage {
	return jsonArgs(t, map[string]any{"name": name, "brief": brief, "envelope": envelope})
}

func boardArgs(t *testing.T, text string) json.RawMessage {
	return jsonArgs(t, map[string]any{"text": text})
}

// TestASwarmMintsWithItsCommand: a session opened with "/swarm <task>" is
// its swarm's coordinator from the moment it exists, and its title reads
// the task without the command.
func TestASwarmMintsWithItsCommand(t *testing.T) {
	ws, store := newRepo(t)
	t.Cleanup(func() { store.Close() })
	ctx := context.Background()
	f, err := sessionmint.Mint(ctx, store, ws, sessionmint.Input{Description: "/swarm add unit tests for the date utilities", Envelope: 20})
	if err != nil {
		t.Fatal(err)
	}
	if strings.HasPrefix(f.Title, "/swarm") {
		t.Fatalf("the session's title is %q, want the task without the command", f.Title)
	}
	sw, ok, err := store.SwarmOf(ctx, f.ID)
	if err != nil || !ok {
		t.Fatalf("the minted session's swarm: ok=%v err=%v", ok, err)
	}
	if sw.Name != "" {
		t.Fatalf("the swarm is named %q before its coordinator named it", sw.Name)
	}
	// A bare /swarm is refused: the task comes in the same breath
	if _, err := sessionmint.Mint(ctx, store, ws, sessionmint.Input{Description: "/swarm", Envelope: 5}); err == nil ||
		!strings.Contains(err.Error(), "task") {
		t.Fatalf("a bare /swarm = %v, want it refused for its missing task", err)
	}
	// a plain prompt mints no swarm
	plain, err := sessionmint.Mint(ctx, store, ws, sessionmint.Input{Description: "fix the flake", Envelope: 5})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := store.SwarmOf(ctx, plain.ID); ok {
		t.Fatal("a plain prompt minted a swarm")
	}
}

// TestACoordinatorStaffsItsSwarm: naming, adding members under the
// allowance and out of the pool, the brief posted to the board, and the
// board tools riding with membership.
func TestACoordinatorStaffsItsSwarm(t *testing.T) {
	e, ag, f, sw := swarmEngine(t)
	ctx := context.Background()

	out, err := e.swarmStartText(ctx, swarmRole{coordinator: true, swarm: sw}, jsonArgs(t, map[string]any{"name": "Test Lift"}))
	if err != nil {
		t.Fatal(err)
	}
	if sw, _ = e.cfg.Store.SwarmByID(ctx, sw.ID); sw.Name != "test-lift" {
		t.Fatalf("the swarm is named %q (%q)", sw.Name, out)
	}

	// without the allowance, no member
	if err := e.SetMayStartSessions(ctx, f.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := e.swarmMemberAddText(ctx, f, swarmRole{coordinator: true, swarm: sw}, memberArgs(t, "schedule-tests", "own internal/schedule", 4)); err == nil ||
		!strings.Contains(err.Error(), "allowance") {
		t.Fatalf("a member under no allowance = %v, want it refused", err)
	}
	if err := e.SetMayStartSessions(ctx, f.ID, true); err != nil {
		t.Fatal(err)
	}

	out, err = e.swarmMemberAddText(ctx, f, swarmRole{coordinator: true, swarm: sw}, memberArgs(t, "@schedule-tests", "own internal/schedule; nothing outside _test.go", 4))
	if err != nil {
		t.Fatal(err)
	}
	child := startedChild(t, e, f.ID)
	if !strings.Contains(out, string(child.ID)) {
		t.Errorf("the add says %q, want it to name %s", out, child.ID)
	}
	if child.Budget.Envelope != 0 {
		t.Errorf("@schedule-tests has an envelope of %d, want 0 (inherits coordinator budget)", child.Budget.Envelope)
	}
	m, ok, _ := e.cfg.Store.MemberOfSession(ctx, child.ID)
	if !ok || m.Name != "schedule-tests" || m.Swarm != sw.ID {
		t.Fatalf("@schedule-tests reads %+v", m)
	}
	// the brief is on the board, from the coordinator, naming the member
	posts, _ := e.cfg.Store.PostsSince(ctx, sw.ID, 0)
	if len(posts) != 1 || posts[0].From != domain.CoordinatorName || len(posts[0].Mentions) != 1 || posts[0].Mentions[0] != "schedule-tests" {
		t.Fatalf("the board reads %+v, want the coordinator's brief naming @schedule-tests", posts)
	}
	// the member's opening turn carries the brief and the board etiquette
	ag.waitTurn(t, child.ID, "You are @schedule-tests")
	// the board tools ride with membership, and no agent tools
	tools := ag.toolsOf(child.ID)
	if !hasTool(tools, boardPostToolName) || !hasTool(tools, boardReadToolName) {
		t.Errorf("@schedule-tests's tools are %v, want the board pair", tools)
	}
	if hasTool(tools, sessionStartToolName) {
		t.Errorf("@schedule-tests carries %v: no member starts sessions", tools)
	}
	// a taken name is refused
	if _, err := e.swarmMemberAddText(ctx, f, swarmRole{coordinator: true, swarm: sw}, memberArgs(t, "schedule-tests", "again", 4)); err == nil {
		t.Fatal("a second @schedule-tests was accepted")
	}
	// the coordinator carries its own tools beside the board pair (its
	// backend spawns with its first turn)
	if _, err := e.OpenFreeform(ctx, f); err != nil {
		t.Fatal(err)
	}
	if ff := e.Freeform(f.ID); ff == nil {
		t.Fatal("no freeform for the coordinator")
	} else if err := ff.SendTurn(ctx, "how is the swarm", nil); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(testWaitTimeout)
	for time.Now().Before(deadline) && len(ag.toolsOf(f.ID)) == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	if !hasTool(ag.toolsOf(f.ID), swarmMemberAddToolName) || !hasTool(ag.toolsOf(f.ID), boardPostToolName) {
		t.Errorf("the coordinator's tools are %v", ag.toolsOf(f.ID))
	}
}

func hasTool(names []string, want string) bool {
	for _, n := range names {
		if n == want {
			return true
		}
	}
	return false
}

// TestABoardPostWakesTheMembersItNames: a post becomes the named member's
// next turn, and a post that names nobody wakes nobody.
func TestABoardPostWakesTheMembersItNames(t *testing.T) {
	e, ag, f, sw := swarmEngine(t)
	ctx := context.Background()
	if _, err := e.swarmMemberAddText(ctx, f, swarmRole{coordinator: true, swarm: sw}, memberArgs(t, "parser", "own the parser", 4)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.swarmMemberAddText(ctx, f, swarmRole{coordinator: true, swarm: sw}, memberArgs(t, "tests", "own the tests", 4)); err != nil {
		t.Fatal(err)
	}
	roster, _ := e.cfg.Store.MembersOf(ctx, sw.ID)
	var parser, tests domain.Session
	for _, m := range roster {
		f2, _ := e.cfg.Store.GetSession(ctx, m.Session)
		if m.Name == "parser" {
			parser = f2
		} else {
			tests = f2
		}
	}
	// the two briefs are posts #1 and #2
	ag.waitTurn(t, tests.ID, "You are @tests")

	role, on, err := e.swarmRoleOf(ctx, parser)
	if err != nil || !on || role.coordinator {
		t.Fatalf("@parser's role: %+v on=%v err=%v", role, on, err)
	}
	out, err := e.boardPostOnText(ctx, parser, sw, "parser", boardArgs(t, "I hit a collision in the shared fixture — @tests hold off on the fixtures"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "woke @tests") {
		t.Fatalf("the post says %q, want it to wake @tests", out)
	}
	// briefs #1 and #2, so the member's post is #3
	ag.waitTurn(t, tests.ID, "Board post #3 from parser")

	// @all wakes everyone on the roster but the poster
	out, err = e.boardPostOnText(ctx, f, sw, domain.CoordinatorName, boardArgs(t, "@all the verifier is coming — finish up"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "woke @parser, @tests") {
		t.Fatalf("@all says %q", out)
	}
	// a post that names nobody wakes nobody
	out, err = e.boardPostOnText(ctx, f, sw, domain.CoordinatorName, boardArgs(t, "quietly noting progress"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "nobody is named") {
		t.Fatalf("an unnamed post says %q", out)
	}
}

// TestTheMonitorWakesWhenAllIsQuiet: the @monitor is woken once per quiet
// spell, and a new post re-arms it.
func TestTheMonitorWakesWhenAllIsQuiet(t *testing.T) {
	e, ag, f, sw := swarmEngine(t)
	ctx := context.Background()
	for _, name := range []string{"parser", "monitor"} {
		if _, err := e.swarmMemberAddText(ctx, f, swarmRole{coordinator: true, swarm: sw}, memberArgs(t, name, "own your piece", 4)); err != nil {
			t.Fatal(err)
		}
	}
	monitor := memberOf(t, e, sw, "monitor")
	parser := memberOf(t, e, sw, "parser")
	ag.waitTurn(t, monitor, "You are @monitor")
	ag.waitTurn(t, parser, "You are @parser")

	e.swarmQuietCheck(ctx, f.ID)
	ag.waitTurn(t, monitor, "every member of")
	// the claim is spent for this board state: a second check at the same
	// last post wakes nobody, however many turn-ends fire it
	woken, _ := e.cfg.Store.MonitorWakeN(ctx, sw.ID)
	e.swarmQuietCheck(ctx, f.ID)
	if now, _ := e.cfg.Store.MonitorWakeN(ctx, sw.ID); now != woken {
		t.Fatal("one quiet spell woke the monitor twice")
	}
	if _, err := e.boardPostOnText(ctx, f, sw, domain.CoordinatorName, boardArgs(t, "@all new instructions")); err != nil {
		t.Fatal(err)
	}
	ag.waitTurn(t, parser, "new instructions")
	// the re-arm happens on the turn-end hook: a member's or the
	// coordinator's next quiet moment wakes the monitor again
	ag.waitTurn(t, monitor, "every member of")
}

func memberOf(t *testing.T, e *Engine, sw domain.Swarm, name string) domain.SessionID {
	t.Helper()
	roster, err := e.cfg.Store.MembersOf(context.Background(), sw.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range roster {
		if m.Name == name {
			return m.Session
		}
	}
	t.Fatalf("no @%s on the roster", name)
	return ""
}

// TestARemovedMemberIsGoneForGood: removal closes the session, retires the
// name, and refuses to revive it.
func TestARemovedMemberIsGoneForGood(t *testing.T) {
	e, _, f, sw := swarmEngine(t)
	ctx := context.Background()
	if _, err := e.swarmMemberAddText(ctx, f, swarmRole{coordinator: true, swarm: sw}, memberArgs(t, "parser", "own the parser", 4)); err != nil {
		t.Fatal(err)
	}
	child := startedChild(t, e, f.ID)
	waitIdle(t, e, child.ID)
	out, err := e.swarmMemberRemoveText(ctx, f, swarmRole{coordinator: true, swarm: sw}, jsonArgs(t, map[string]any{"name": "parser"}))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, string(child.ID)) {
		t.Errorf("the removal says %q, want it to name %s", out, child.ID)
	}
	if f2, _ := e.cfg.Store.GetSession(ctx, child.ID); f2.Stage != domain.StageDone {
		t.Fatalf("@parser's session is %v, want closed", f2.Stage)
	}
	roster, _ := e.cfg.Store.MembersOf(ctx, sw.ID)
	if roster[0].OnRoster() {
		t.Fatal("@parser is still on the roster")
	}
	if _, err := e.swarmMemberRemoveText(ctx, f, swarmRole{coordinator: true, swarm: sw}, jsonArgs(t, map[string]any{"name": "parser"})); err == nil ||
		!strings.Contains(err.Error(), "retired") {
		t.Fatalf("a second removal = %v, want the retired sentence", err)
	}
}

// TestAMemberWorksInItsOwnCopy: the coordinator's copy is a detached git
// worktree under the workspace's .gummi, Engine.locate answers it, and removal
// deletes it. In a workspace that is not a git checkout, a copy falls back to
// a safe directory copy skipping .git, .gummi, and node_modules.
func TestAMemberWorksInItsOwnCopy(t *testing.T) {
	e, _, f, sw := swarmEngine(t)
	ctx := context.Background()

	// not a git checkout: safe directory copy fallback
	if err := os.WriteFile(filepath.Join(e.cfg.Workspace.Root, "hello.txt"), []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(e.cfg.Workspace.Root, "node_modules", "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.cfg.Workspace.Root, "node_modules", "pkg", "index.js"), []byte("ignored"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := e.swarmMemberAddText(ctx, f, swarmRole{coordinator: true, swarm: sw}, memberArgsCopy(t, "fallback", "own the fallback copy", 4, true)); err != nil {
		t.Fatalf("a copy outside a checkout = %v, want directory copy fallback", err)
	}
	fbID := memberOf(t, e, sw, "fallback")
	fbMember, ok, _ := e.cfg.Store.MemberOfSession(ctx, fbID)
	if !ok || fbMember.CopyPath == "" {
		t.Fatalf("@fallback reads %+v, want a copy path", fbMember)
	}
	if b, err := os.ReadFile(filepath.Join(fbMember.CopyPath, "hello.txt")); err != nil || string(b) != "hi" {
		t.Fatalf("@fallback copy hello.txt = %q (%v), want \"hi\"", b, err)
	}
	if _, err := os.Stat(filepath.Join(fbMember.CopyPath, "node_modules")); !os.IsNotExist(err) {
		t.Fatalf("@fallback copy should skip node_modules: %v", err)
	}
	if _, err := os.Stat(filepath.Join(fbMember.CopyPath, ".gummi")); !os.IsNotExist(err) {
		t.Fatalf("@fallback copy should skip .gummi: %v", err)
	}
	waitIdle(t, e, fbID)
	if _, err := e.swarmMemberRemoveText(ctx, f, swarmRole{coordinator: true, swarm: sw}, jsonArgs(t, map[string]any{"name": "fallback"})); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(fbMember.CopyPath); !os.IsNotExist(err) {
		t.Fatalf("@fallback's copy survived its removal: %v", err)
	}

	// make the workspace a git checkout with one commit
	run := func(args ...string) string {
		cmd := exec.Command("git", append([]string{"-C", e.cfg.Workspace.Root}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return string(out)
	}
	run("init", "-q")
	run("config", "user.email", "test@example.com")
	run("config", "user.name", "test")
	run("config", "commit.gpgsign", "false")
	if err := os.WriteFile(filepath.Join(e.cfg.Workspace.Root, "README.md"), []byte("# ws\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "README.md")
	run("commit", "-q", "-m", "readme")

	out, err := e.swarmMemberAddText(ctx, f, swarmRole{coordinator: true, swarm: sw}, memberArgsCopy(t, "parser", "own the parser", 4, true))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "its own copy of the workspace") {
		t.Fatalf("the add says %q", out)
	}
	parserID := memberOf(t, e, sw, "parser")
	m, ok, _ := e.cfg.Store.MemberOfSession(ctx, parserID)
	if !ok || m.CopyPath == "" {
		t.Fatalf("@parser reads %+v, want a copy path", m)
	}
	if _, err := os.Stat(m.CopyPath); err != nil {
		t.Fatalf("@parser's copy: %v", err)
	}
	member, err := e.cfg.Store.GetSession(ctx, parserID)
	if err != nil {
		t.Fatal(err)
	}
	if wd, lerr := e.locate(ctx, member); lerr != nil || wd != m.CopyPath {
		t.Fatalf("locate = %q (%v), want the copy %q", wd, lerr, m.CopyPath)
	}
	waitIdle(t, e, parserID)
	if _, err := e.swarmMemberRemoveText(ctx, f, swarmRole{coordinator: true, swarm: sw}, jsonArgs(t, map[string]any{"name": "parser"})); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(m.CopyPath); !os.IsNotExist(err) {
		t.Fatalf("@parser's copy survived its removal: %v", err)
	}
}

func memberArgsCopy(t *testing.T, name, brief string, envelope int, copy bool) json.RawMessage {
	return jsonArgs(t, map[string]any{"name": name, "brief": brief, "envelope": envelope, "copy": copy})
}

// TestASwarmOpensOnItsLine: a "/swarm <task>" typed into a live session
func TestASwarmOpensOnItsLine(t *testing.T) {
	ag := newSwarmFake()
	e := newEngine(t, ag)
	f := freeformSession(1, "lift the tests")
	f.Budget.Envelope = 20
	createSession(t, e.cfg.Store, f)
	ctx := context.Background()
	ff, err := e.OpenFreeform(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	waitNote := func(id domain.SessionID, want string) {
		t.Helper()
		deadline := time.Now().Add(testWaitTimeout)
		for time.Now().Before(deadline) {
			if x := e.Freeform(id); x != nil {
				for _, m := range x.Snapshot().Transcript {
					if strings.Contains(m.Content, want) || strings.Contains(m.ToolOutput, want) {
						return
					}
				}
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("%s's thread never carried %q", id, want)
	}
	// a bare /swarm asks for its task and starts nothing
	if err := ff.SendTurn(ctx, "/swarm", nil); err != nil {
		t.Fatal(err)
	}
	waitNote(f.ID, "needs its task in the same breath")
	if _, ok, _ := e.cfg.Store.SwarmOf(ctx, f.ID); ok {
		t.Fatal("a bare /swarm minted a swarm")
	}
	// the task in the same breath opens the swarm in place
	if err := ff.SendTurn(ctx, "/swarm add unit tests for the date utilities", nil); err != nil {
		t.Fatal(err)
	}
	sw, ok, err := e.cfg.Store.SwarmOf(ctx, f.ID)
	if err != nil || !ok {
		t.Fatalf("the session's swarm: ok=%v err=%v", ok, err)
	}
	ag.waitTurn(t, f.ID, "/swarm add unit tests for the date utilities")
	deadline := time.Now().Add(testWaitTimeout)
	for time.Now().Before(deadline) && !hasTool(ag.toolsOf(f.ID), boardPostToolName) {
		time.Sleep(5 * time.Millisecond)
	}
	if !hasTool(ag.toolsOf(f.ID), boardPostToolName) || !hasTool(ag.toolsOf(f.ID), swarmMemberAddToolName) {
		t.Fatalf("the upgraded backend's tools are %v, want the swarm set", ag.toolsOf(f.ID))
	}
	// a member is told it starts no swarm
	if _, err := e.swarmMemberAddText(ctx, f, swarmRole{coordinator: true, swarm: sw}, memberArgs(t, "parser", "own the parser", 4)); err != nil {
		t.Fatal(err)
	}
	member := memberOf(t, e, sw, "parser")
	waitIdle(t, e, member)
	if err := e.sendSessionTurn(ctx, member, "/swarm own everything"); err != nil {
		t.Fatal(err)
	}
	waitNote(member, "member starts no swarm")
}

// TestATeamworkRunsThroughItsPhases: a "/teamwork" mint makes its session
// Sentinel with the ledger tools; teamwork_begin — the person's yes behind
// it — makes the project directory, starts the Project Orchestrator with
// the approved brief on a roster of its own, and the orchestrator's spawn
// carries the orchestration tools; Sentinel plans, moves the ledger, and
// posts as "sentinel"; a member is told it starts no teamwork.
func TestATeamworkRunsThroughItsPhases(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ag := newSwarmFake()
	e := newEngine(t, ag)
	f := freeformSession(1, "migrate the API")
	f.Budget.Envelope = 40
	createSession(t, e.cfg.Store, f)
	ctx := context.Background()

	// the mint: "/teamwork <goal>" makes the session Sentinel in scoping
	tf, err := sessionmint.Mint(ctx, e.cfg.Store, e.cfg.Workspace, sessionmint.Input{Description: "/teamwork migrate the REST API to Fastify with full test coverage", Envelope: 40})
	if err != nil {
		t.Fatal(err)
	}
	tw, ok, err := e.cfg.Store.TeamworkOf(ctx, tf.ID)
	if err != nil || !ok {
		t.Fatalf("the minted teamwork: ok=%v err=%v", ok, err)
	}
	if tw.Phase != domain.PhaseScoping || tw.Project != "" {
		t.Fatalf("the teamwork reads %+v, want scoping with no project yet", tw)
	}
	if _, err := e.OpenFreeform(ctx, tf); err != nil {
		t.Fatal(err)
	}
	ff := e.Freeform(tf.ID)
	if ff == nil {
		t.Fatal("no freeform for Sentinel")
	}
	// a first turn spawns the backend, whose tools are what the teamwork's
	// scoping phase carries
	if err := ff.SendTurn(ctx, "where do we stand", nil); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(testWaitTimeout)
	for time.Now().Before(deadline) && !hasTool(ag.toolsOf(tf.ID), teamworkBeginToolName) {
		time.Sleep(5 * time.Millisecond)
	}
	if !hasTool(ag.toolsOf(tf.ID), teamworkBeginToolName) || !hasTool(ag.toolsOf(tf.ID), teamworkPlanSetToolName) {
		t.Fatalf("Sentinel's tools are %v, want the ledger set", ag.toolsOf(tf.ID))
	}

	// begin: the person's yes behind it — the directory, the orchestrator,
	// the roster of its own; Sentinel can inspect available models first
	if !hasTool(ag.toolsOf(tf.ID), swarmModelsToolName) {
		t.Fatalf("Sentinel's tools are %v, want %s", ag.toolsOf(tf.ID), swarmModelsToolName)
	}
	modelsOut, err := e.swarmModelsText(ctx, tf, swarmRole{}, nil)
	if err != nil || !strings.Contains(modelsOut, "your model:") {
		t.Fatalf("swarm_models for Sentinel = %q, %v", modelsOut, err)
	}
	e.cfg.Agents = map[string]agent.Agent{"": ag, "claude": ag}
	out, err := e.teamworkBeginText(ctx, tf, jsonArgs(t, map[string]any{
		"project": "Fastify Migration", "brief": "migrate the REST API to Fastify, full test coverage", "envelope": 20,
		"backend": "claude", "model": "claude-sonnet-4-5",
	}))
	if err != nil {
		t.Fatal(err)
	}
	tw, _, _ = e.cfg.Store.TeamworkOf(ctx, tf.ID)
	if tw.Phase != domain.PhaseExecuting || tw.Project != "fastify-migration" || tw.Dir == "" {
		t.Fatalf("the begun teamwork reads %+v (%q)", tw, out)
	}
	wantDir := filepath.Join(e.cfg.Workspace.Root, ".gummi", "teamwork", "fastify-migration")
	if tw.Dir != wantDir {
		t.Fatalf("the teamwork's directory = %q, want %q", tw.Dir, wantDir)
	}
	if _, err := os.Stat(tw.Dir); err != nil {
		t.Fatalf("the teamwork's directory: %v", err)
	}
	wantBrief := filepath.Join(e.cfg.Workspace.Root, ".gummi", "teamwork", "fastify-migration", "BRIEF.md")
	briefBytes, err := os.ReadFile(wantBrief)
	if err != nil {
		t.Fatalf("BRIEF.md was not written: %v", err)
	}
	if !strings.Contains(string(briefBytes), "migrate the REST API to Fastify") {
		t.Fatalf("BRIEF.md contents = %q, want approved brief", string(briefBytes))
	}
	orchestrator := tw.Orchestrator
	if orchestrator == "" {
		t.Fatal("begin started no orchestrator")
	}
	if child, _ := e.cfg.Store.GetSession(ctx, orchestrator); !child.IsChild() || child.Child.Of != tf.ID || child.SessionModel != "claude-sonnet-4-5" {
		t.Fatalf("the orchestrator reads %+v, want Sentinel's child on claude-sonnet-4-5", child)
	}
	if _, ok, _ := e.cfg.Store.SwarmOf(ctx, orchestrator); !ok {
		t.Fatal("the orchestrator coordinates no roster")
	}
	ag.waitTurn(t, orchestrator, "Project Orchestrator")
	if !hasTool(ag.toolsOf(orchestrator), swarmMemberAddToolName) || !hasTool(ag.toolsOf(orchestrator), boardPostToolName) {
		t.Fatalf("the orchestrator's tools are %v, want the orchestration set", ag.toolsOf(orchestrator))
	}
	posts, _ := e.cfg.Store.PostsSince(ctx, tw.Swarm, 0)
	if len(posts) != 1 || posts[0].From != domain.SentinelName {
		t.Fatalf("the board reads %+v, want Sentinel's brief post", posts)
	}

	// the plan, the ledger, a moved milestone
	if _, err := e.teamworkPlanSetText(ctx, tf, jsonArgs(t, map[string]any{"milestones": []map[string]any{
		{"title": "scaffold the Fastify app", "gate": "the app builds and the health route answers"},
		{"title": "port the routes", "gate": "every route answers as before, proven by the ported tests"},
	}})); err != nil {
		t.Fatal(err)
	}
	if _, err := e.teamworkMilestoneText(ctx, tf, jsonArgs(t, map[string]any{"n": 1, "state": "active", "notes": "scaffolding"})); err != nil {
		t.Fatal(err)
	}
	ms, _ := e.cfg.Store.Milestones(ctx, tw.ID)
	if len(ms) != 2 || ms[0].State != domain.MilestoneActive || ms[1].State != domain.MilestonePending {
		t.Fatalf("the ledger reads %+v", ms)
	}
	// the orchestrator reads the plan
	e.cfg.Store.AppendPost(ctx, domain.SwarmPost{Swarm: tw.Swarm, From: domain.OrchestratorName, Text: "reading the plan", At: time.Now()})
	report, err := e.teamworkReadText(ctx, mustSession(t, e, orchestrator))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(report, "phase executing") || !strings.Contains(report, "1. [active] scaffold the Fastify app") || !strings.Contains(report, "BRIEF.md") {
		t.Fatalf("the teamwork read says %q", report)
	}
	// the orchestrator staffs a member under Sentinel's standing allowance;
	// its kickoff prompt includes its per-session scratch directory;
	// a member is told it starts no teamwork
	orchSession := mustSession(t, e, orchestrator)
	if _, err := e.swarmMemberAddText(ctx, orchSession, swarmRole{coordinator: true, swarm: domain.Swarm{ID: tw.Swarm, Coordinator: orchestrator}}, memberArgs(t, "porter", "port the routes", 4)); err != nil {
		t.Fatal(err)
	}
	member := memberOf(t, e, domain.Swarm{ID: tw.Swarm}, "porter")
	ag.waitTurn(t, member, "scratch directory")
	waitIdle(t, e, member)
	if err := e.sendSessionTurn(ctx, member, "/teamwork own everything"); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(testWaitTimeout)
	for time.Now().Before(deadline) {
		if x := e.Freeform(member); x != nil {
			for _, m := range x.Snapshot().Transcript {
				if strings.Contains(m.ToolOutput, "a member starts no teamwork") {
					return
				}
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the member's /teamwork was not refused on its thread")
}

func mustSession(t *testing.T, e *Engine, id domain.SessionID) domain.Session {
	t.Helper()
	f, err := e.cfg.Store.GetSession(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestTeamworkCustomDirAndFinish(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ag := newSwarmFake()
	e := newEngine(t, ag)
	ctx := context.Background()

	// Create an existing target subdirectory inside the workspace.
	repoDir := filepath.Join(e.cfg.Workspace.Root, "services", "api")
	if err := os.MkdirAll(repoDir, 0o750); err != nil {
		t.Fatal(err)
	}

	tf, err := sessionmint.Mint(ctx, e.cfg.Store, e.cfg.Workspace, sessionmint.Input{
		Description: "/teamwork refactor services/api",
		Envelope:    40,
	})
	if err != nil {
		t.Fatal(err)
	}

	// teamwork_finish refuses while still scoping.
	if _, err := e.teamworkFinishText(ctx, tf, nil); err == nil {
		t.Fatal("teamwork_finish in scoping succeeded, want error")
	}

	// teamwork_begin rejects a dir escaping the workspace root.
	if _, err := e.teamworkBeginText(ctx, tf, jsonArgs(t, map[string]any{
		"project": "api-refactor",
		"dir":     "../outside",
		"brief":   "refactor the API service",
	})); err == nil {
		t.Fatal("teamwork_begin accepted dir escaping workspace, want error")
	}

	// teamwork_begin accepts a relative dir inside the workspace and writes
	// BRIEF.md under .gummi/teamwork/<slug>/ without polluting repoDir.
	if _, err := e.teamworkBeginText(ctx, tf, jsonArgs(t, map[string]any{
		"project": "api-refactor",
		"dir":     "services/api",
		"brief":   "refactor the API service cleanly",
	})); err != nil {
		t.Fatalf("teamwork_begin with custom dir: %v", err)
	}
	tw, ok, err := e.cfg.Store.TeamworkOf(ctx, tf.ID)
	if err != nil || !ok {
		t.Fatalf("TeamworkOf: ok=%v err=%v", ok, err)
	}
	if tw.Dir != repoDir {
		t.Fatalf("tw.Dir = %q, want %q", tw.Dir, repoDir)
	}
	if _, err := os.Stat(filepath.Join(repoDir, "BRIEF.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("BRIEF.md should not be written into target repoDir, stat err = %v", err)
	}
	briefPath := filepath.Join(e.cfg.Workspace.Root, ".gummi", "teamwork", "api-refactor", "BRIEF.md")
	if _, err := os.Stat(briefPath); err != nil {
		t.Fatalf("BRIEF.md missing at %s: %v", briefPath, err)
	}

	// teamwork_finish transitions executing -> done and posts the closing summary.
	out, err := e.teamworkFinishText(ctx, tf, jsonArgs(t, map[string]any{
		"summary": "Success Auditor verified all tests green.",
	}))
	if err != nil {
		t.Fatalf("teamwork_finish: %v", err)
	}
	if !strings.Contains(out, "marked done") {
		t.Fatalf("teamwork_finish output = %q", out)
	}
	tw, _, _ = e.cfg.Store.TeamworkOf(ctx, tf.ID)
	if tw.Phase != domain.PhaseDone {
		t.Fatalf("tw.Phase = %q, want %q", tw.Phase, domain.PhaseDone)
	}
	posts, _ := e.cfg.Store.PostsSince(ctx, tw.Swarm, 0)
	if len(posts) < 2 || posts[len(posts)-1].From != domain.SentinelName || !strings.Contains(posts[len(posts)-1].Text, "Success Auditor") {
		t.Fatalf("closing summary post missing: %+v", posts)
	}

	// Second teamwork_finish is refused.
	if _, err := e.teamworkFinishText(ctx, tf, nil); err == nil {
		t.Fatal("second teamwork_finish succeeded, want error")
	}
}

func TestSwarmConfiguredModels(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ctx := context.Background()
	ag := newSwarmFake()
	e := newEngine(t, ag)
	e.cfg.Agents = map[string]agent.Agent{"": ag, "claude": ag, "codex": ag, "antigravity": ag}
	e.SetSwarmDefaults(&config.Swarm{
		Orchestrator: &config.AgentDefault{Backend: "claude", Model: "claude-opus-4-6"},
		Executor:     &config.AgentDefault{Backend: "codex", Model: "gpt-5.4"},
	})

	// Teamwork begin without explicit backend/model uses configured Orchestrator.
	tf, err := sessionmint.Mint(ctx, e.cfg.Store, e.cfg.Workspace, sessionmint.Input{
		Description: "/teamwork refactor storage layer",
		Envelope:    40,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.teamworkBeginText(ctx, tf, jsonArgs(t, map[string]any{
		"project": "storage-refactor", "brief": "refactor storage layer", "envelope": 20,
	})); err != nil {
		t.Fatal(err)
	}
	tw, _, _ := e.cfg.Store.TeamworkOf(ctx, tf.ID)
	orch := mustSession(t, e, tw.Orchestrator)
	if orch.SessionBackend != "claude" || orch.SessionModel != "claude-opus-4-6" {
		t.Fatalf("orchestrator = %s/%s, want claude/claude-opus-4-6", orch.SessionBackend, orch.SessionModel)
	}

	// Member added without explicit backend/model uses configured Executor.
	role := swarmRole{coordinator: true, swarm: domain.Swarm{ID: tw.Swarm, Coordinator: orch.ID}}
	if _, err := e.swarmMemberAddText(ctx, orch, role, memberArgs(t, "worker-a", "do part A", 5)); err != nil {
		t.Fatal(err)
	}
	workerA := mustSession(t, e, memberOf(t, e, domain.Swarm{ID: tw.Swarm}, "worker-a"))
	if workerA.SessionBackend != "codex" || workerA.SessionModel != "gpt-5.4" {
		t.Fatalf("worker-a = %s/%s, want codex/gpt-5.4", workerA.SessionBackend, workerA.SessionModel)
	}

	// Explicit backend/model on swarm_member_add overrides the configured Executor.
	if _, err := e.swarmMemberAddText(ctx, orch, role, jsonArgs(t, map[string]any{
		"name": "verifier", "brief": "verify part A", "envelope": 5,
		"backend": "antigravity", "model": "gemini-helium",
	})); err != nil {
		t.Fatal(err)
	}
	verifier := mustSession(t, e, memberOf(t, e, domain.Swarm{ID: tw.Swarm}, "verifier"))
	if verifier.SessionBackend != "antigravity" || verifier.SessionModel != "gemini-helium" {
		t.Fatalf("verifier = %s/%s, want antigravity/gemini-helium", verifier.SessionBackend, verifier.SessionModel)
	}
}

func TestTeamworkChildrenInheritRootBudget(t *testing.T) {
	e, _, _, _ := swarmEngine(t)
	ctx := context.Background()

	sentinel, err := sessionmint.Mint(ctx, e.cfg.Store, e.cfg.Workspace, sessionmint.Input{
		Description: "/teamwork shared budget across sentinel, orchestrator and workers",
		Envelope:    40,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.teamworkBeginText(ctx, sentinel, jsonArgs(t, map[string]any{
		"project": "shared-budget", "brief": "verify shared root budget",
	})); err != nil {
		t.Fatalf("teamwork_begin: %v", err)
	}
	tw, ok, err := e.cfg.Store.TeamworkOf(ctx, sentinel.ID)
	if err != nil || !ok {
		t.Fatalf("teamwork not created: %v", err)
	}
	orch := mustSession(t, e, tw.Orchestrator)
	if orch.Budget.Envelope != 0 {
		t.Fatalf("orchestrator envelope = %d, want 0 (inherits Sentinel's envelope)", orch.Budget.Envelope)
	}

	role := swarmRole{coordinator: true, swarm: domain.Swarm{ID: tw.Swarm, Coordinator: orch.ID}}
	if _, err := e.swarmMemberAddText(ctx, orch, role, jsonArgs(t, map[string]any{
		"name": "worker-1", "brief": "do part A",
	})); err != nil {
		t.Fatalf("orchestrator swarm_member_add: %v", err)
	}
	worker := mustSession(t, e, memberOf(t, e, domain.Swarm{ID: tw.Swarm}, "worker-1"))
	if worker.Budget.Envelope != 0 {
		t.Fatalf("worker envelope = %d, want 0 (inherits Sentinel's envelope)", worker.Budget.Envelope)
	}

	// Worker spend drains Sentinel's shared envelope directly.
	if err := e.cfg.Store.AddSpend(ctx, worker.ID, 40, 0, 0, 0); err != nil {
		t.Fatal(err)
	}
	if got := e.SessionPoolSpent(ctx, sentinel); got != 40 {
		t.Errorf("Sentinel pool spent = %v, want 40", got)
	}
	if left, bounded := e.sessionPoolLeft(ctx, worker); !bounded || left != 0 {
		t.Errorf("worker pool left = (%v, %v), want (0, true)", left, bounded)
	}
	if _, err := e.swarmMemberAddText(ctx, orch, role, jsonArgs(t, map[string]any{
		"name": "worker-2", "brief": "should fail on spent root budget",
	})); err == nil || !strings.Contains(err.Error(), "spent") {
		t.Fatalf("orchestrator swarm_member_add on spent root budget = %v, want refused", err)
	}

	// Raising Sentinel's envelope unblocks the orchestrator and its team.
	if err := e.RaiseEnvelope(ctx, sentinel.ID, 120); err != nil {
		t.Fatalf("RaiseEnvelope on Sentinel: %v", err)
	}
	if _, err := e.swarmMemberAddText(ctx, orch, role, jsonArgs(t, map[string]any{
		"name": "worker-2", "brief": "do part B",
	})); err != nil {
		t.Fatalf("orchestrator swarm_member_add after Sentinel raise: %v", err)
	}
}

func TestTeamworkOrchestratorAnswersOrEscalatesWorkerQuestion(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ag := newSwarmFake()
	orig := ag.Responder
	ag.Responder = func(opts agent.SessionOpts, msg string) []agent.Event {
		if strings.HasPrefix(msg, "You are @") && strings.Contains(msg, "[ask]") {
			ag.mu.Lock()
			ag.opts[opts.GummiSessionID] = opts
			ag.turns[opts.GummiSessionID] = append(ag.turns[opts.GummiSessionID], msg)
			ag.mu.Unlock()
			args, _ := json.Marshal(map[string]any{
				"question": "Expand scope to boom-cli?",
				"options":  []map[string]string{{"label": "Approve"}, {"label": "Reject"}},
			})
			return []agent.Event{{
				Kind: agent.EventClientToolCall,
				ToolCall: &agent.ToolCall{
					ID: "ask-1", Name: askToolName, Args: args,
				},
			}}
		}
		return orig(opts, msg)
	}
	ag.OnResolve = func(_, result string) []agent.Event {
		return []agent.Event{{Kind: agent.EventMessage, Text: "went with " + result}, {Kind: agent.EventIdle}}
	}
	e := newEngine(t, ag)
	ctx := context.Background()

	sentinel, err := sessionmint.Mint(ctx, e.cfg.Store, e.cfg.Workspace, sessionmint.Input{
		Description: "/teamwork test question bubbling",
		Envelope:    40,
	})
	if err != nil {
		t.Fatal(err)
	}
	ffSentinel, err := e.OpenFreeform(ctx, sentinel)
	if err != nil {
		t.Fatal(err)
	}
	if err := ffSentinel.SendTurn(ctx, "scope", nil); err != nil {
		t.Fatal(err)
	}
	ag.waitTurn(t, sentinel.ID, "scope")

	if _, err := e.teamworkBeginText(ctx, sentinel, jsonArgs(t, map[string]any{
		"project": "ask-chain", "brief": "test worker question routing",
	})); err != nil {
		t.Fatalf("teamwork_begin: %v", err)
	}
	tw, ok, err := e.cfg.Store.TeamworkOf(ctx, sentinel.ID)
	if err != nil || !ok {
		t.Fatalf("teamwork not found: %v", err)
	}
	orch := mustSession(t, e, tw.Orchestrator)
	ag.waitTurn(t, orch.ID, "Project Orchestrator")

	// The Project Orchestrator carries session_answer, session_escalate,
	// teamwork_handoff, and swarm_models.
	orchTools := ag.toolsOf(orch.ID)
	for _, want := range []string{sessionAnswerToolName, sessionEscalateToolName, teamworkHandoffToolName, swarmModelsToolName} {
		if !hasTool(orchTools, want) {
			t.Fatalf("orchestrator tools = %v, want %s", orchTools, want)
		}
	}

	role := swarmRole{coordinator: true, swarm: domain.Swarm{ID: tw.Swarm, Coordinator: orch.ID}}
	if _, err := e.swarmMemberAddText(ctx, orch, role, jsonArgs(t, map[string]any{
		"name": "w1", "brief": "implement [ask]",
	})); err != nil {
		t.Fatal(err)
	}
	w1 := mustSession(t, e, memberOf(t, e, domain.Swarm{ID: tw.Swarm}, "w1"))
	ag.waitTurn(t, orch.ID, "is asking: Expand scope to boom-cli?")

	// A child's question must NOT open a human-facing decision before escalation.
	if open, err := e.cfg.Store.OpenDecisions(ctx); err != nil {
		t.Fatal(err)
	} else if len(open[w1.ID]) != 0 {
		t.Fatalf("un-escalated worker opened human decision: %+v", open[w1.ID])
	}

	// Orchestrator answers w1 directly via the real client-tool dispatch path.
	orchConv := e.Freeform(orch.ID).Conversation()
	out, err := e.DispatchClientTool(ctx, orchConv, sessionAnswerToolName, jsonArgs(t, map[string]string{
		"session": string(w1.ID), "answer": "Approve",
	}))
	if err != nil || !strings.Contains(out, "answered") {
		t.Fatalf("orchestrator session_answer = %q, %v", out, err)
	}

	// Second worker: orchestrator escalates to Sentinel, Sentinel escalates to person.
	if _, err := e.swarmMemberAddText(ctx, orch, role, jsonArgs(t, map[string]any{
		"name": "w2", "brief": "implement [ask]",
	})); err != nil {
		t.Fatal(err)
	}
	w2 := mustSession(t, e, memberOf(t, e, domain.Swarm{ID: tw.Swarm}, "w2"))
	ag.waitTurn(t, orch.ID, string(w2.ID))

	out, err = e.DispatchClientTool(ctx, orchConv, sessionEscalateToolName, jsonArgs(t, map[string]string{
		"session": string(w2.ID), "why": "outside R2 crate ownership",
	}))
	if err != nil || !strings.Contains(out, "escalated") {
		t.Fatalf("orchestrator session_escalate = %q, %v", out, err)
	}
	ag.waitTurn(t, sentinel.ID, "outside R2 crate ownership")

	// Still not surfaced to the person until Sentinel escalates.
	if open, err := e.cfg.Store.OpenDecisions(ctx); err != nil {
		t.Fatal(err)
	} else if len(open[w2.ID]) != 0 {
		t.Fatalf("worker escalated only to Sentinel opened human decision: %+v", open[w2.ID])
	}

	// Sentinel escalates w2 to the person -> now the human decision row opens.
	sentinelConv := ffSentinel.Conversation()
	out, err = e.DispatchClientTool(ctx, sentinelConv, sessionEscalateToolName, jsonArgs(t, map[string]string{
		"session": string(w2.ID), "why": "needs user scope approval",
	}))
	if err != nil || !strings.Contains(out, "handed the question") {
		t.Fatalf("sentinel session_escalate = %q, %v", out, err)
	}
	if open, err := e.cfg.Store.OpenDecisions(ctx); err != nil {
		t.Fatal(err)
	} else if len(open[w2.ID]) != 1 {
		t.Fatalf("human open decisions for w2 = %+v, want 1", open[w2.ID])
	}
	if err := e.Answer(ctx, w2.ID, "Approve"); err != nil {
		t.Fatalf("person answering escalated worker: %v", err)
	}

	// Third worker: orchestrator escalates to Sentinel, Sentinel answers directly.
	if _, err := e.swarmMemberAddText(ctx, orch, role, jsonArgs(t, map[string]any{
		"name": "w3", "brief": "implement [ask]",
	})); err != nil {
		t.Fatal(err)
	}
	w3 := mustSession(t, e, memberOf(t, e, domain.Swarm{ID: tw.Swarm}, "w3"))
	ag.waitTurn(t, orch.ID, string(w3.ID))
	if _, err := e.DispatchClientTool(ctx, orchConv, sessionEscalateToolName, jsonArgs(t, map[string]string{
		"session": string(w3.ID), "why": "check with sentinel",
	})); err != nil {
		t.Fatal(err)
	}
	ag.waitTurn(t, sentinel.ID, "check with sentinel")
	out, err = e.DispatchClientTool(ctx, sentinelConv, sessionAnswerToolName, jsonArgs(t, map[string]string{
		"session": string(w3.ID), "answer": "Reject",
	}))
	if err != nil || !strings.Contains(out, "answered") {
		t.Fatalf("sentinel session_answer on worker = %q, %v", out, err)
	}
}

func TestSwarmModelsDispatchesThroughClientTool(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	e, ag, f, _ := swarmEngine(t)
	ctx := context.Background()
	ff, err := e.OpenFreeform(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	if err := ff.SendTurn(ctx, "hello", nil); err != nil {
		t.Fatal(err)
	}
	ag.waitTurn(t, f.ID, "hello")

	out, err := e.DispatchClientTool(ctx, ff.Conversation(), swarmModelsToolName, jsonArgs(t, map[string]any{}))
	if err != nil {
		t.Fatalf("DispatchClientTool(swarm_models): %v", err)
	}
	if !strings.Contains(out, "your model:") {
		t.Fatalf("swarm_models output = %q, want 'your model:' (not unknown tool)", out)
	}
}

func TestBoardMentionsWakeRoleTargets(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ag := newSwarmFake()
	e := newEngine(t, ag)
	ctx := context.Background()

	sentinel, err := sessionmint.Mint(ctx, e.cfg.Store, e.cfg.Workspace, sessionmint.Input{
		Description: "/teamwork board role wakes",
		Envelope:    40,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.teamworkBeginText(ctx, sentinel, jsonArgs(t, map[string]any{
		"project": "role-wakes", "brief": "test @orchestrator and @sentinel board wakes",
	})); err != nil {
		t.Fatal(err)
	}
	tw, _, _ := e.cfg.Store.TeamworkOf(ctx, sentinel.ID)
	orch := mustSession(t, e, tw.Orchestrator)
	ag.waitTurn(t, orch.ID, "Project Orchestrator")

	sw := domain.Swarm{ID: tw.Swarm, Coordinator: orch.ID}
	role := swarmRole{coordinator: true, swarm: sw}
	if _, err := e.swarmMemberAddText(ctx, orch, role, jsonArgs(t, map[string]any{
		"name": "worker", "brief": "do work",
	})); err != nil {
		t.Fatal(err)
	}
	worker := mustSession(t, e, memberOf(t, e, sw, "worker"))
	ag.waitTurn(t, worker.ID, "You are @worker")

	out, err := e.boardPostOnText(ctx, worker, sw, "worker", jsonArgs(t, map[string]string{
		"text": "@orchestrator @sentinel milestone ready for gate",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "@orchestrator") || !strings.Contains(out, "@sentinel") {
		t.Fatalf("board_post result = %q, want both @orchestrator and @sentinel woken", out)
	}
	ag.waitTurn(t, orch.ID, "milestone ready for gate")
	ag.waitTurn(t, sentinel.ID, "milestone ready for gate")

	// @all wakes roster members only, never @sentinel or the coordinator itself.
	out, err = e.boardPostOnText(ctx, orch, sw, domain.CoordinatorName, jsonArgs(t, map[string]string{
		"text": "@all sync up",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "@sentinel") || strings.Contains(out, "@coordinator") {
		t.Fatalf("@all woke non-roster role: %q", out)
	}
	if !strings.Contains(out, "@worker") {
		t.Fatalf("@all did not wake @worker: %q", out)
	}
}

func TestTeamworkHandoffRestartsOrchestrator(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ag := newSwarmFake()
	e := newEngine(t, ag)
	ctx := context.Background()

	sentinel, err := sessionmint.Mint(ctx, e.cfg.Store, e.cfg.Workspace, sessionmint.Input{
		Description: "/teamwork handoff test",
		Envelope:    40,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.teamworkBeginText(ctx, sentinel, jsonArgs(t, map[string]any{
		"project": "handoff-test", "brief": "test orchestrator handoff",
	})); err != nil {
		t.Fatal(err)
	}
	tw, _, _ := e.cfg.Store.TeamworkOf(ctx, sentinel.ID)
	orch := mustSession(t, e, tw.Orchestrator)
	ag.waitTurn(t, orch.ID, "Project Orchestrator")

	orchFF := e.Freeform(orch.ID)
	out, err := e.DispatchClientTool(ctx, orchFF.Conversation(), teamworkHandoffToolName, jsonArgs(t, map[string]string{
		"handoff": "R1 is done; start R2 now.",
	}))
	if err != nil || !strings.Contains(out, "handoff scheduled") {
		t.Fatalf("teamwork_handoff = %q, %v", out, err)
	}
	// Ending the next turn triggers the scheduled handoff and restarts the
	// orchestrator with the handoff brief as its first turn.
	if err := orchFF.SendTurn(ctx, "wrapping up R1", nil); err != nil {
		t.Fatal(err)
	}
	ag.waitTurn(t, orch.ID, handoffOpening+"R1 is done; start R2 now.")
}

func TestBoardPostSuppressesDuplicateChildTurnEndWake(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ag := newSwarmFake()
	e := newEngine(t, ag)
	ctx := context.Background()

	sentinel, err := sessionmint.Mint(ctx, e.cfg.Store, e.cfg.Workspace, sessionmint.Input{
		Description: "/teamwork dedupe wake test",
		Envelope:    40,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.teamworkBeginText(ctx, sentinel, jsonArgs(t, map[string]any{
		"project": "dedupe-wakes", "brief": "test board_post vs childTurnEnded dedupe",
	})); err != nil {
		t.Fatal(err)
	}
	tw, _, _ := e.cfg.Store.TeamworkOf(ctx, sentinel.ID)
	orch := mustSession(t, e, tw.Orchestrator)
	ag.waitTurn(t, orch.ID, "Project Orchestrator")

	sw := domain.Swarm{ID: tw.Swarm, Coordinator: orch.ID}
	role := swarmRole{coordinator: true, swarm: sw}
	if _, err := e.swarmMemberAddText(ctx, orch, role, jsonArgs(t, map[string]any{
		"name": "worker", "brief": "do work",
	})); err != nil {
		t.Fatal(err)
	}
	worker := mustSession(t, e, memberOf(t, e, sw, "worker"))
	ag.waitTurn(t, worker.ID, "You are @worker")
	// Wait for the opening turn's own childTurnEnded wake to land first.
	ag.waitTurn(t, orch.ID, "ended its turn")

	// Simulate worker calling board_post mentioning @orchestrator, then ending its turn.
	if _, err := e.boardPostOnText(ctx, worker, sw, "worker", jsonArgs(t, map[string]string{
		"text": "@orchestrator STATUS: BLOCKED on scope",
	})); err != nil {
		t.Fatal(err)
	}
	ag.waitTurn(t, orch.ID, "STATUS: BLOCKED on scope")
	before := countTurns(ag, orch.ID, "ended its turn")
	workerFF := e.Freeform(worker.ID)
	e.childTurnEnded(workerFF, workerFF.Conversation())
	time.Sleep(50 * time.Millisecond)
	if after := countTurns(ag, orch.ID, "ended its turn"); after != before {
		t.Fatalf("childTurnEnded sent a duplicate wake after board_post (@orchestrator): before=%d after=%d", before, after)
	}
}

func TestInterruptedTeamsSavedAndResumedAcrossRestart(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ws, store := newRepo(t)
	ctx := context.Background()

	// Engine 1: start a swarm with a worker that stays mid-turn until shutdown.
	ag1 := newSwarmFake()
	block := make(chan struct{})
	orig1 := ag1.Responder
	ag1.Responder = func(opts agent.SessionOpts, msg string) []agent.Event {
		if strings.HasPrefix(msg, "You are @worker") {
			ag1.mu.Lock()
			ag1.opts[opts.GummiSessionID] = opts
			ag1.turns[opts.GummiSessionID] = append(ag1.turns[opts.GummiSessionID], msg)
			ag1.mu.Unlock()
			<-block
			return []agent.Event{{Kind: agent.EventMessage, Text: "done"}, {Kind: agent.EventIdle}}
		}
		return orig1(opts, msg)
	}
	e1 := New(Config{Store: store, Workspace: ws, Agents: map[string]agent.Agent{"": ag1}})
	coord, err := sessionmint.Mint(ctx, store, ws, sessionmint.Input{
		Description: "/swarm restart recovery",
		Envelope:    40,
	})
	if err != nil {
		t.Fatal(err)
	}
	sw, ok, err := store.SwarmOf(ctx, coord.ID)
	if err != nil || !ok {
		t.Fatalf("SwarmOf: %v, %v", ok, err)
	}
	if _, err := e1.swarmMemberAddText(ctx, coord, swarmRole{coordinator: true, swarm: sw}, jsonArgs(t, map[string]any{
		"name": "worker", "brief": "long running task",
	})); err != nil {
		t.Fatal(err)
	}
	workerID := memberOf(t, e1, sw, "worker")
	ag1.waitTurn(t, workerID, "You are @worker")
	// Close engine 1 while @worker is mid-turn (unblock responder right after Close captures it).
	go func() {
		time.Sleep(30 * time.Millisecond)
		close(block)
	}()
	if err := e1.Close(); err != nil {
		t.Fatal(err)
	}

	// Engine 2: ResumeInterruptedTeams wakes the coordinator naming @worker.
	ag2 := newSwarmFake()
	e2 := New(Config{Store: store, Workspace: ws, Agents: map[string]agent.Agent{"": ag2}})
	defer func() { _ = e2.Close() }()
	e2.ResumeInterruptedTeams(ctx)
	ag2.waitTurn(t, coord.ID, "Gummi restarted while these team sessions were mid-turn: @worker")
	if _, err := os.Stat(e2.interruptedTeamsPath()); !os.IsNotExist(err) {
		t.Fatalf("interrupted-teams.json was not removed after resume: %v", err)
	}
}

func TestSwarmMemberSessionOptsAndPrefixHintOrder(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ag := newSwarmFake()
	e := newEngine(t, ag)
	ctx := context.Background()

	coord, err := sessionmint.Mint(ctx, e.cfg.Store, e.cfg.Workspace, sessionmint.Input{
		Description: "/swarm verify worker opts and hint order",
		Envelope:    40,
	})
	if err != nil {
		t.Fatal(err)
	}
	ffCoord, err := e.OpenFreeform(ctx, coord)
	if err != nil {
		t.Fatal(err)
	}
	if err := ffCoord.SendTurn(ctx, "start", nil); err != nil {
		t.Fatal(err)
	}
	sw, ok, err := e.cfg.Store.SwarmOf(ctx, coord.ID)
	if err != nil || !ok {
		t.Fatalf("SwarmOf: %v, %v", ok, err)
	}
	if _, err := e.swarmMemberAddText(ctx, coord, swarmRole{coordinator: true, swarm: sw}, jsonArgs(t, map[string]any{
		"name": "worker-a", "brief": "implement module A",
	})); err != nil {
		t.Fatal(err)
	}
	workerID := memberOf(t, e, sw, "worker-a")
	ag.waitTurn(t, workerID, "You are @worker-a")

	ag.mu.Lock()
	coordOpts := ag.opts[string(coord.ID)]
	workerOpts := ag.opts[string(workerID)]
	ag.mu.Unlock()

	if coordOpts.DisableSubagents {
		t.Errorf("coordinator DisableSubagents = true, want false")
	}
	if !workerOpts.DisableSubagents {
		t.Errorf("worker DisableSubagents = false, want true")
	}
	if workerOpts.OutputTokenMax != swarmMemberOutputTokenMax {
		t.Errorf("worker OutputTokenMax = %d, want %d", workerOpts.OutputTokenMax, swarmMemberOutputTokenMax)
	}
	joined := strings.Join(workerOpts.SystemHints, "\n\n")
	idxTool := strings.Index(joined, freeformToolHint)
	idxMember := strings.Index(joined, swarmMemberHint)
	idxSessionID := strings.Index(joined, "You are working on "+string(workerID))
	if idxTool < 0 || idxMember < 0 || idxSessionID < 0 {
		t.Fatalf("missing expected hints: tool=%d member=%d sessionID=%d", idxTool, idxMember, idxSessionID)
	}
	if idxTool > idxSessionID || idxMember > idxSessionID {
		t.Errorf("static hints must precede per-session contract hint for KV prefix sharing: tool=%d member=%d sessionID=%d", idxTool, idxMember, idxSessionID)
	}
}

func TestBoardPostInterruptsBusyMember(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ag := newSwarmFake()
	blockFirst := make(chan struct{})
	var unblockOnce sync.Once
	var interrupts int
	var mu sync.Mutex
	ag.OnInterrupt = func() {
		mu.Lock()
		interrupts++
		mu.Unlock()
		unblockOnce.Do(func() { close(blockFirst) })
	}
	baseResponder := ag.Responder
	ag.Responder = func(opts agent.SessionOpts, msg string) []agent.Event {
		if strings.Contains(msg, "You are @worker") {
			ag.mu.Lock()
			ag.opts[opts.GummiSessionID] = opts
			ag.turns[opts.GummiSessionID] = append(ag.turns[opts.GummiSessionID], msg)
			ag.mu.Unlock()
			<-blockFirst
			return []agent.Event{{Kind: agent.EventTextDelta, Text: "partial"}, {Kind: agent.EventIdle}}
		}
		return baseResponder(opts, msg)
	}

	e := newEngine(t, ag)
	ctx := context.Background()
	f := freeformSession(1, "steer busy worker")
	f.Budget.Envelope = 20
	createSession(t, e.cfg.Store, f)
	sw := domain.Swarm{ID: domain.SwarmID(f.ID), Coordinator: f.ID, CreatedAt: time.Now()}
	if err := e.cfg.Store.CreateSwarm(ctx, sw); err != nil {
		t.Fatal(err)
	}
	sw, _, _ = e.cfg.Store.SwarmOf(ctx, f.ID)
	role := swarmRole{coordinator: true, swarm: sw}

	if _, err := e.swarmMemberAddText(ctx, f, role, memberArgs(t, "worker", "long task", 4)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.swarmMemberAddText(ctx, f, role, memberArgs(t, "peer", "other task", 4)); err != nil {
		t.Fatal(err)
	}
	workerID := memberOf(t, e, sw, "worker")
	peerID := memberOf(t, e, sw, "peer")
	peer, err := e.cfg.Store.GetSession(ctx, peerID)
	if err != nil {
		t.Fatal(err)
	}
	ag.waitTurn(t, workerID, "You are @worker")
	ag.waitTurn(t, peerID, "You are @peer")
	waitIdle(t, e, peerID)

	// 1. Coordinator explicit opt-outs (interrupt: false and queue: true) queue behind the in-flight turn.
	out, err := e.boardPostOnText(ctx, f, sw, domain.CoordinatorName, jsonArgs(t, map[string]any{
		"text":      "@worker fyi note",
		"interrupt": false,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "queued for @worker") {
		t.Fatalf("coordinator interrupt:false post = %q, want queued", out)
	}
	out, err = e.boardPostOnText(ctx, f, sw, domain.CoordinatorName, jsonArgs(t, map[string]any{
		"text":  "@worker second fyi",
		"queue": true,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "queued for @worker") {
		t.Fatalf("coordinator queue:true post = %q, want queued", out)
	}

	// 2. Peer worker (with or without interrupt: true) is always queued without interrupting.
	out, err = e.boardPostOnText(ctx, peer, sw, "peer", jsonArgs(t, map[string]any{
		"text":      "@worker peer ping",
		"interrupt": true,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "queued for @worker (mid-turn)") || strings.Contains(out, "interrupted") || strings.Contains(out, "steered") {
		t.Fatalf("peer interrupt post = %q, want plain queued", out)
	}
	mu.Lock()
	gotInterrupts := interrupts
	mu.Unlock()
	if gotInterrupts != 0 {
		t.Fatalf("interrupts before authority default steer = %d, want 0", gotInterrupts)
	}

	// 3. Authority post with default args (omitting interrupt/queue) steers immediately,
	// falling back to Interrupt when the backend does not support soft steering.
	out, err = e.boardPostOnText(ctx, f, sw, domain.CoordinatorName, jsonArgs(t, map[string]any{
		"text": "@worker skip timeouts and run parity now",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "interrupted and steered @worker") {
		t.Fatalf("coordinator default post = %q, want interrupted and steered", out)
	}
	ag.waitTurn(t, workerID, "skip timeouts and run parity now")
	mu.Lock()
	gotInterrupts = interrupts
	mu.Unlock()
	if gotInterrupts == 0 {
		t.Fatal("expected backend Interrupt to be called")
	}

	// 4. When @worker is idle, default authority post wakes it directly without interrupting.
	waitIdle(t, e, workerID)
	before := gotInterrupts
	out, err = e.boardPostOnText(ctx, f, sw, domain.CoordinatorName, jsonArgs(t, map[string]any{
		"text": "@worker follow-up while idle",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "woke @worker") {
		t.Fatalf("idle default post = %q, want woke @worker", out)
	}
	ag.waitTurn(t, workerID, "follow-up while idle")
	mu.Lock()
	after := interrupts
	mu.Unlock()
	if after != before {
		t.Fatalf("idle post triggered interrupt: before=%d after=%d", before, after)
	}
}

func TestBoardPostSoftSteerMidTurn(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ag := newSwarmFake()
	blockFirst := make(chan struct{})
	var unblockOnce sync.Once
	var mu sync.Mutex
	var interrupts int
	var steered []string
	steeredCh := make(chan string, 4)

	ag.OnInterrupt = func() {
		mu.Lock()
		interrupts++
		mu.Unlock()
		unblockOnce.Do(func() { close(blockFirst) })
	}
	ag.OnSteer = func(_ agent.SessionOpts, msg string) error {
		mu.Lock()
		steered = append(steered, msg)
		mu.Unlock()
		steeredCh <- msg
		return nil
	}
	baseResponder := ag.Responder
	ag.Responder = func(opts agent.SessionOpts, msg string) []agent.Event {
		if strings.Contains(msg, "You are @worker") {
			ag.mu.Lock()
			ag.opts[opts.GummiSessionID] = opts
			ag.turns[opts.GummiSessionID] = append(ag.turns[opts.GummiSessionID], msg)
			ag.mu.Unlock()
			<-blockFirst
			return []agent.Event{{Kind: agent.EventTextDelta, Text: "done after steer"}, {Kind: agent.EventIdle}}
		}
		return baseResponder(opts, msg)
	}

	e := newEngine(t, ag)
	ctx := context.Background()
	f := freeformSession(1, "soft-steer busy worker")
	f.Budget.Envelope = 20
	createSession(t, e.cfg.Store, f)
	sw := domain.Swarm{ID: domain.SwarmID(f.ID), Coordinator: f.ID, CreatedAt: time.Now()}
	if err := e.cfg.Store.CreateSwarm(ctx, sw); err != nil {
		t.Fatal(err)
	}
	sw, _, _ = e.cfg.Store.SwarmOf(ctx, f.ID)
	role := swarmRole{coordinator: true, swarm: sw}

	if _, err := e.swarmMemberAddText(ctx, f, role, memberArgs(t, "worker", "long task", 4)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.swarmMemberAddText(ctx, f, role, memberArgs(t, "peer", "other task", 4)); err != nil {
		t.Fatal(err)
	}
	workerID := memberOf(t, e, sw, "worker")
	peerID := memberOf(t, e, sw, "peer")
	peer, err := e.cfg.Store.GetSession(ctx, peerID)
	if err != nil {
		t.Fatal(err)
	}
	ag.waitTurn(t, workerID, "You are @worker")
	ag.waitTurn(t, peerID, "You are @peer")
	waitIdle(t, e, peerID)

	// 1. Peer post still queues without soft-steering or interrupting.
	out, err := e.boardPostOnText(ctx, peer, sw, "peer", jsonArgs(t, map[string]any{
		"text":      "@worker peer fyi",
		"interrupt": true,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "queued for @worker (mid-turn)") {
		t.Fatalf("peer post = %q, want queued", out)
	}

	// 2. Orchestrator and Sentinel authority roles default to soft mid-turn steering without Interrupt.
	for _, authority := range []string{domain.OrchestratorName, domain.SentinelName} {
		out, err = e.boardPostOnText(ctx, f, sw, authority, jsonArgs(t, map[string]any{
			"text": "@worker redirect from " + authority,
		}))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out, "steered @worker (mid-turn)") {
			t.Fatalf("%s default post = %q, want steered @worker (mid-turn)", authority, out)
		}
		select {
		case got := <-steeredCh:
			if !strings.Contains(got, "redirect from "+authority) {
				t.Fatalf("soft-steered msg = %q, want redirect from %s", got, authority)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for soft steer from %s", authority)
		}
	}

	// 3. Explicit queue: true opt-out queues without calling OnSteer or Interrupt.
	out, err = e.boardPostOnText(ctx, f, sw, domain.OrchestratorName, jsonArgs(t, map[string]any{
		"text":  "@worker low-priority note",
		"queue": true,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "queued for @worker") {
		t.Fatalf("orchestrator queue:true post = %q, want queued", out)
	}

	mu.Lock()
	gotInterrupts := interrupts
	gotSteered := len(steered)
	mu.Unlock()
	if gotInterrupts != 0 {
		t.Fatalf("soft steer triggered %d interrupts, want 0", gotInterrupts)
	}
	if gotSteered != 2 {
		t.Fatalf("soft steer count = %d, want 2", gotSteered)
	}

	unblockOnce.Do(func() { close(blockFirst) })
	waitIdle(t, e, workerID)
}

func TestSwarmMemberStopInterruptsAndUnblocksRemove(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ag := newSwarmFake()
	blockFirst := make(chan struct{})
	var unblockOnce sync.Once
	ag.OnInterrupt = func() {
		unblockOnce.Do(func() { close(blockFirst) })
	}
	baseResponder := ag.Responder
	ag.Responder = func(opts agent.SessionOpts, msg string) []agent.Event {
		if strings.Contains(msg, "You are @worker") {
			ag.mu.Lock()
			ag.opts[opts.GummiSessionID] = opts
			ag.turns[opts.GummiSessionID] = append(ag.turns[opts.GummiSessionID], msg)
			ag.mu.Unlock()
			<-blockFirst
			return []agent.Event{{Kind: agent.EventIdle}}
		}
		return baseResponder(opts, msg)
	}

	e := newEngine(t, ag)
	ctx := context.Background()
	f := freeformSession(1, "stop a stuck worker")
	f.Budget.Envelope = 20
	createSession(t, e.cfg.Store, f)
	sw := domain.Swarm{ID: domain.SwarmID(f.ID), Coordinator: f.ID, CreatedAt: time.Now()}
	if err := e.cfg.Store.CreateSwarm(ctx, sw); err != nil {
		t.Fatal(err)
	}
	sw, _, _ = e.cfg.Store.SwarmOf(ctx, f.ID)
	role := swarmRole{coordinator: true, swarm: sw}

	if _, err := e.OpenFreeform(ctx, f); err != nil {
		t.Fatal(err)
	}
	if err := e.Freeform(f.ID).SendTurn(ctx, "hello", nil); err != nil {
		t.Fatal(err)
	}
	ag.waitTurn(t, f.ID, "hello")
	if !hasTool(ag.toolsOf(f.ID), swarmMemberStopToolName) {
		t.Fatalf("coordinator tools = %v, want %s", ag.toolsOf(f.ID), swarmMemberStopToolName)
	}

	if _, err := e.swarmMemberAddText(ctx, f, role, memberArgs(t, "worker", "stuck task", 4)); err != nil {
		t.Fatal(err)
	}
	workerID := memberOf(t, e, sw, "worker")
	ag.waitTurn(t, workerID, "You are @worker")
	if hasTool(ag.toolsOf(workerID), swarmMemberStopToolName) {
		t.Fatalf("worker carries %s", swarmMemberStopToolName)
	}

	// Non-coordinator cannot call swarm_member_stop.
	if _, err := e.swarmMemberStopText(ctx, f, swarmRole{coordinator: false, swarm: sw}, jsonArgs(t, map[string]any{"name": "worker"})); err == nil {
		t.Fatal("non-coordinator swarm_member_stop succeeded, want error")
	}

	// While busy, remove refuses and mentions swarm_member_stop.
	if _, err := e.swarmMemberRemoveText(ctx, f, role, jsonArgs(t, map[string]any{"name": "worker"})); err == nil || !strings.Contains(err.Error(), "swarm_member_stop") {
		t.Fatalf("busy remove = %v, want refusal mentioning swarm_member_stop", err)
	}

	// Stop interrupts the busy worker and keeps it on the roster.
	out, err := e.swarmMemberStopText(ctx, f, role, jsonArgs(t, map[string]any{"name": "worker"}))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "stopped the turn of @worker") {
		t.Fatalf("stop output = %q", out)
	}
	waitIdle(t, e, workerID)

	// Stopping an idle worker reports not mid-turn.
	out, err = e.swarmMemberStopText(ctx, f, role, jsonArgs(t, map[string]any{"name": "worker"}))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "is not mid-turn") {
		t.Fatalf("idle stop output = %q", out)
	}

	// Now removal succeeds cleanly.
	if _, err := e.swarmMemberRemoveText(ctx, f, role, jsonArgs(t, map[string]any{"name": "worker"})); err != nil {
		t.Fatalf("remove after stop failed: %v", err)
	}
}

func TestSwarmMemberReadOnlyEnforceAndFallback(t *testing.T) {
	ctx := context.Background()

	// 1. Backend WITH ReadOnlyEnforce: sets opts.ReadOnly = true, no fallback warning or hint.
	t.Run("enforced", func(t *testing.T) {
		e, ag, f, sw := swarmEngine(t)
		ag.Caps.ReadOnlyEnforce = true
		role := swarmRole{coordinator: true, swarm: sw}

		out, err := e.swarmMemberAddText(ctx, f, role, jsonArgs(t, map[string]any{
			"name":      "explorer",
			"brief":     "inspect the codebase",
			"read_only": true,
		}))
		if err != nil {
			t.Fatalf("swarmMemberAddText(read_only=true) failed: %v", err)
		}
		if strings.Contains(out, "lacks ReadOnlyEnforce") {
			t.Errorf("unexpected fallback warning on enforcing backend: %q", out)
		}
		expID := memberOf(t, e, sw, "explorer")
		ag.waitTurn(t, expID, "You are @explorer")

		m, ok, _ := e.cfg.Store.MemberOfSession(ctx, expID)
		if !ok || !m.ReadOnly {
			t.Fatalf("member ReadOnly not persisted: ok=%v m=%+v", ok, m)
		}
		ag.mu.Lock()
		opts := ag.opts[string(expID)]
		ag.mu.Unlock()
		if !opts.ReadOnly {
			t.Errorf("opts.ReadOnly = false, want true on ReadOnlyEnforce backend")
		}
		for _, h := range opts.SystemHints {
			if strings.Contains(h, "READ-ONLY CONSTRAINT") {
				t.Errorf("unexpected prompt-enforced hint on ReadOnlyEnforce backend: %q", h)
			}
		}
	})

	// 2. Backend WITHOUT ReadOnlyEnforce: succeeds, sets opts.ReadOnly = false, injects hint + warning.
	t.Run("fallback", func(t *testing.T) {
		e, ag, f, sw := swarmEngine(t)
		ag.Caps.ReadOnlyEnforce = false
		role := swarmRole{coordinator: true, swarm: sw}

		out, err := e.swarmMemberAddText(ctx, f, role, jsonArgs(t, map[string]any{
			"name":      "critic",
			"brief":     "review diffs read-only",
			"read_only": true,
		}))
		if err != nil {
			t.Fatalf("swarmMemberAddText(read_only=true) failed on non-enforcing backend: %v", err)
		}
		if !strings.Contains(out, "lacks ReadOnlyEnforce; read-only is prompt-enforced only") {
			t.Errorf("missing ReadOnlyEnforce fallback warning in %q", out)
		}
		criticID := memberOf(t, e, sw, "critic")
		ag.waitTurn(t, criticID, "You are @critic")

		ag.mu.Lock()
		opts := ag.opts[string(criticID)]
		ag.mu.Unlock()
		if opts.ReadOnly {
			t.Errorf("opts.ReadOnly = true, want false on non-enforcing backend")
		}
		var sawHint bool
		for _, h := range opts.SystemHints {
			if strings.Contains(h, "READ-ONLY CONSTRAINT") {
				sawHint = true
				break
			}
		}
		if !sawHint {
			t.Errorf("expected READ-ONLY CONSTRAINT hint in SystemHints on non-enforcing backend")
		}
	})
}

func TestSwarmMemberOwnsOverlapAndExemptions(t *testing.T) {
	e, ag, f, sw := swarmEngine(t)
	ctx := context.Background()
	role := swarmRole{coordinator: true, swarm: sw}

	// Add first writer owning internal/engine/**.
	if _, err := e.swarmMemberAddText(ctx, f, role, jsonArgs(t, map[string]any{
		"name":  "eng",
		"brief": "own engine",
		"owns":  []string{"internal/engine/"},
	})); err != nil {
		t.Fatalf("add eng failed: %v", err)
	}
	engID := memberOf(t, e, sw, "eng")
	ag.waitTurn(t, engID, "You are @eng")
	m, ok, _ := e.cfg.Store.MemberOfSession(ctx, engID)
	if !ok || len(m.Owns) != 1 || m.Owns[0] != "internal/engine/**" {
		t.Fatalf("eng.Owns = %v, want [internal/engine/**]", m.Owns)
	}

	// Overlapping writer without copy or read_only must be rejected naming @eng and patterns.
	if _, err := e.swarmMemberAddText(ctx, f, role, jsonArgs(t, map[string]any{
		"name":  "dup",
		"brief": "try overlapping file",
		"owns":  []string{"internal/engine/swarm.go"},
	})); err == nil {
		t.Fatal("expected overlapping owns to be rejected")
	} else if !strings.Contains(err.Error(), "@eng") || !strings.Contains(err.Error(), "internal/engine/swarm.go") {
		t.Fatalf("overlap error = %q, want mention of @eng and pattern", err.Error())
	}

	// Disjoint writer is allowed.
	if _, err := e.swarmMemberAddText(ctx, f, role, jsonArgs(t, map[string]any{
		"name":  "ui",
		"brief": "own ui",
		"owns":  []string{"internal/ui/**"},
	})); err != nil {
		t.Fatalf("disjoint add ui failed: %v", err)
	}

	// Read-only member with overlapping owns is exempt.
	if _, err := e.swarmMemberAddText(ctx, f, role, jsonArgs(t, map[string]any{
		"name":      "reviewer",
		"brief":     "review engine",
		"read_only": true,
		"owns":      []string{"internal/engine/swarm.go"},
	})); err != nil {
		t.Fatalf("read_only overlapping member should be exempt, got: %v", err)
	}

	// Copy: true member with overlapping owns is exempt.
	if _, err := e.swarmMemberAddText(ctx, f, role, jsonArgs(t, map[string]any{
		"name":  "forked",
		"brief": "isolated worktree writer",
		"copy":  true,
		"owns":  []string{"internal/engine/swarm.go"},
	})); err != nil {
		t.Fatalf("copy: true overlapping member should be exempt, got: %v", err)
	}
}

func TestSwarmMemberPostTurnOwnsAudit(t *testing.T) {
	e, ag, f, sw := swarmEngine(t)
	ctx := context.Background()
	root := e.cfg.Workspace.Root
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	run("init", "-q")
	run("config", "user.email", "test@example.com")
	run("config", "user.name", "test")
	run("config", "commit.gpgsign", "false")
	if err := os.WriteFile(filepath.Join(root, "allowed.txt"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "outside.txt"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "preexisting.txt"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", ".")
	run("commit", "-q", "-m", "init")

	// Pre-existing dirty file should NOT trigger a false positive.
	if err := os.WriteFile(filepath.Join(root, "preexisting.txt"), []byte("dirty before turn\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	preDirty, ok := gitDirtyPaths(root)
	if !ok {
		t.Fatal("gitDirtyPaths returned false in git repo")
	}

	role := swarmRole{coordinator: true, swarm: sw}
	if _, err := e.swarmMemberAddText(ctx, f, role, jsonArgs(t, map[string]any{
		"name":  "scoped",
		"brief": "only edit allowed.txt",
		"owns":  []string{"allowed.txt"},
	})); err != nil {
		t.Fatal(err)
	}
	scopedID := memberOf(t, e, sw, "scoped")
	ag.waitTurn(t, scopedID, "You are @scoped")

	// Edit both allowed.txt (in scope) and outside.txt (out of scope).
	if err := os.WriteFile(filepath.Join(root, "allowed.txt"), []byte("edited in scope\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "outside.txt"), []byte("edited out of scope\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	e.auditSwarmMemberOwns(ctx, scopedID, preDirty)

	posts, err := e.cfg.Store.PostsSince(ctx, sw.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, p := range posts {
		if p.From == "gummi" && strings.Contains(p.Text, "outside.txt") {
			found = true
			if !strings.Contains(p.Text, "@coordinator") || !strings.Contains(p.Text, "@scoped") {
				t.Errorf("advisory post missing @coordinator/@scoped: %q", p.Text)
			}
			if strings.Contains(p.Text, "preexisting.txt") {
				t.Errorf("advisory post falsely flagged preexisting.txt: %q", p.Text)
			}
			_, listed, hasList := strings.Cut(p.Text, "): ")
			if !hasList || strings.Contains(listed, "allowed.txt") || !strings.Contains(listed, "outside.txt") {
				t.Errorf("advisory post listed paths = %q (full: %q), want only outside.txt", listed, p.Text)
			}
		}
	}
	if !found {
		t.Fatalf("expected advisory diff audit post mentioning outside.txt, got %+v", posts)
	}
}

func TestEngineStopAndRetireSwarmMember(t *testing.T) {
	e, ag, f, sw := swarmEngine(t)
	ctx := context.Background()
	role := swarmRole{coordinator: true, swarm: sw}

	if _, err := e.swarmMemberAddText(ctx, f, role, memberArgs(t, "worker", "do work", 4)); err != nil {
		t.Fatal(err)
	}
	wID := memberOf(t, e, sw, "worker")
	ag.waitTurn(t, wID, "You are @worker")
	waitIdle(t, e, wID)

	// StopSwarmMember succeeds on an idle member (no-op).
	if err := e.StopSwarmMember(ctx, f.ID, "worker"); err != nil {
		t.Fatalf("StopSwarmMember failed: %v", err)
	}
	// RetireSwarmMember retires the member and closes its session.
	if err := e.RetireSwarmMember(ctx, f.ID, "worker"); err != nil {
		t.Fatalf("RetireSwarmMember failed: %v", err)
	}
	m, ok, _ := e.cfg.Store.MemberOfSession(ctx, wID)
	if !ok || m.OnRoster() {
		t.Fatalf("member should be retired, got ok=%v m=%+v", ok, m)
	}
	if got := mustSession(t, e, wID); got.Stage != domain.StageDone {
		t.Fatalf("retired member session stage = %v, want done", got.Stage)
	}
}
