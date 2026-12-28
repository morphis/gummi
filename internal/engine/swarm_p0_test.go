package engine

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/sessionmint"
)

func TestBoardOfTeamworkRolesAndPlainSwarm(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ag := newSwarmFake()
	e := newEngine(t, ag)
	ctx := context.Background()

	// Plain swarm coordinator posts as "coordinator".
	plain := freeformSession(1, "plain swarm")
	plain.Budget.Envelope = 20
	createSession(t, e.cfg.Store, plain)
	plainSw := domain.Swarm{ID: domain.SwarmID(plain.ID), Coordinator: plain.ID, CreatedAt: time.Now()}
	if err := e.cfg.Store.CreateSwarm(ctx, plainSw); err != nil {
		t.Fatal(err)
	}
	_, from, ok, err := e.boardOf(ctx, plain)
	if err != nil || !ok || from != domain.CoordinatorName {
		t.Fatalf("plain coordinator boardOf = (%q, %v, %v), want (%q, true, nil)", from, ok, err, domain.CoordinatorName)
	}

	// Teamwork Sentinel posts as "sentinel", Orchestrator posts as "orchestrator"
	// (NOT "coordinator" even though it coordinates the teamwork's swarm).
	sentinel, err := sessionmint.Mint(ctx, e.cfg.Store, e.cfg.Workspace, sessionmint.Input{
		Description: "/teamwork role identity test",
		Envelope:    40,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.teamworkBeginText(ctx, sentinel, jsonArgs(t, map[string]any{
		"project": "role-id", "brief": "verify board identities",
	})); err != nil {
		t.Fatal(err)
	}
	tw, ok, err := e.cfg.Store.TeamworkOf(ctx, sentinel.ID)
	if err != nil || !ok {
		t.Fatalf("TeamworkOf: ok=%v err=%v", ok, err)
	}
	orch := mustSession(t, e, tw.Orchestrator)

	_, sFrom, sOk, err := e.boardOf(ctx, sentinel)
	if err != nil || !sOk || sFrom != domain.SentinelName {
		t.Fatalf("sentinel boardOf = (%q, %v, %v), want (%q, true, nil)", sFrom, sOk, err, domain.SentinelName)
	}
	_, oFrom, oOk, err := e.boardOf(ctx, orch)
	if err != nil || !oOk || oFrom != domain.OrchestratorName {
		t.Fatalf("orchestrator boardOf = (%q, %v, %v), want (%q, true, nil)", oFrom, oOk, err, domain.OrchestratorName)
	}

	// boardRoleTargets resolves @success-auditor when SuccessAuditor is set.
	auditor := freeformSession(99, "auditor")
	createSession(t, e.cfg.Store, auditor)
	if err := e.cfg.Store.SetTeamworkSuccessAuditor(ctx, tw.ID, auditor.ID); err != nil {
		t.Fatal(err)
	}
	sw, err := e.cfg.Store.SwarmByID(ctx, tw.Swarm)
	if err != nil {
		t.Fatal(err)
	}
	targets := e.boardRoleTargets(ctx, sw, domain.OrchestratorName, "@sentinel @success-auditor @orchestrator check")
	got := map[string]domain.SessionID{}
	for _, tgt := range targets {
		got[tgt.name] = tgt.session
	}
	if got[domain.SentinelName] != sentinel.ID {
		t.Errorf("missing @sentinel target: %+v", got)
	}
	if got[domain.SuccessAuditorName] != auditor.ID {
		t.Errorf("missing @success-auditor target: %+v", got)
	}
	if _, selfWoke := got[domain.OrchestratorName]; selfWoke {
		t.Errorf("orchestrator self-woke: %+v", got)
	}
}

func TestBoardReadTruncationPostAndFull(t *testing.T) {
	e, _, _, sw := swarmEngine(t)
	ctx := context.Background()

	longBody := strings.Repeat("A", 1800) + "TAIL_MARKER_1"
	hugeBody := strings.Repeat("B", 2000) + "TAIL_MARKER_2"
	shortBody := "short note"

	n1, err := e.cfg.Store.AppendPost(ctx, domain.SwarmPost{Swarm: sw.ID, From: "critic", Text: longBody, At: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	n2, err := e.cfg.Store.AppendPost(ctx, domain.SwarmPost{Swarm: sw.ID, From: "auditor", Text: hugeBody, At: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.cfg.Store.AppendPost(ctx, domain.SwarmPost{Swarm: sw.ID, From: "worker", Text: shortBody, At: time.Now()}); err != nil {
		t.Fatal(err)
	}

	// Default read truncates long posts with explicit callout marker.
	defOut, err := e.boardReadOnText(ctx, sw, jsonArgs(t, map[string]any{}))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(defOut, "TAIL_MARKER_1") || strings.Contains(defOut, "TAIL_MARKER_2") {
		t.Fatalf("default board_read should truncate posts > %d runes", boardReadDefaultPostRunes)
	}
	if !strings.Contains(defOut, "call board_read(post=1) for full text") {
		t.Fatalf("default board_read missing truncation marker for post 1: %q", defOut)
	}
	if !strings.Contains(defOut, shortBody) {
		t.Fatalf("default board_read missing short post: %q", defOut)
	}

	// post=<N> returns that single post in full without truncation.
	postOut, err := e.boardReadOnText(ctx, sw, jsonArgs(t, map[string]any{"post": n1}))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(postOut, "TAIL_MARKER_1") || strings.Contains(postOut, "[truncated") {
		t.Fatalf("board_read(post=%d) = %q, want full text without truncation", n1, postOut)
	}
	if strings.Contains(postOut, shortBody) {
		t.Fatalf("board_read(post=%d) should return only post #%d, got %q", n1, n1, postOut)
	}

	// Missing post number reports not found.
	missOut, err := e.boardReadOnText(ctx, sw, jsonArgs(t, map[string]any{"post": 999}))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(missOut, "not found") {
		t.Fatalf("board_read(post=999) = %q, want not found", missOut)
	}

	// full=true returns all posts in full when under total cap.
	fullOut, err := e.boardReadOnText(ctx, sw, jsonArgs(t, map[string]any{"full": true}))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(fullOut, "TAIL_MARKER_1") || !strings.Contains(fullOut, "TAIL_MARKER_2") || !strings.Contains(fullOut, shortBody) {
		t.Fatalf("board_read(full=true) missing full bodies: len=%d", len(fullOut))
	}
	if strings.Contains(fullOut, "[truncated") {
		t.Fatalf("board_read(full=true) unexpectedly truncated small board")
	}

	// full=true respects total response cap when board exceeds boardReadFullCapRunes.
	for i := 0; i < 3; i++ {
		if _, err := e.cfg.Store.AppendPost(ctx, domain.SwarmPost{
			Swarm: sw.ID, From: "bulk", Text: strings.Repeat("Z", 18000), At: time.Now(),
		}); err != nil {
			t.Fatal(err)
		}
	}
	cappedOut, err := e.boardReadOnText(ctx, sw, jsonArgs(t, map[string]any{"since": n2, "full": true}))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(cappedOut, "total response cap reached") {
		t.Fatalf("capped full read missing cap marker: len=%d", len(cappedOut))
	}
}

func TestWorktreeDetachNoBranchCollisionAndDirtyCopy(t *testing.T) {
	e, _, _, sw := swarmEngine(t)
	root := e.cfg.Workspace.Root
	run := func(args ...string) string {
		cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "-q")
	run("config", "user.email", "test@example.com")
	run("config", "user.name", "test")
	run("config", "commit.gpgsign", "false")
	if err := os.WriteFile(filepath.Join(root, "tracked.txt"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "tracked.txt")
	run("commit", "-q", "-m", "init")

	// Pre-create a branch with the exact member name — old `git worktree add <path>` would collide!
	run("branch", "parser")

	// Create uncommitted tracked change (unstaged), staged change, and untracked file.
	if err := os.WriteFile(filepath.Join(root, "tracked.txt"), []byte("modified\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "staged.txt"), []byte("staged\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "staged.txt")
	if err := os.WriteFile(filepath.Join(root, "untracked.txt"), []byte("untracked\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	copyPath, err := e.swarmMemberCopy(sw, "parser", true)
	if err != nil {
		t.Fatalf("swarmMemberCopy with colliding branch name failed: %v", err)
	}
	t.Cleanup(func() { e.dropWorktree(sw.ID, copyPath) })

	// Verify detached HEAD.
	sym := exec.Command("git", "-C", copyPath, "symbolic-ref", "-q", "HEAD")
	if err := sym.Run(); err == nil {
		t.Fatalf("worktree HEAD is attached to a branch, want detached")
	}

	// Verify dirty changes and untracked file are present in the copy.
	for name, want := range map[string]string{
		"tracked.txt":   "modified\n",
		"staged.txt":    "staged\n",
		"untracked.txt": "untracked\n",
	} {
		got, err := os.ReadFile(filepath.Join(copyPath, name))
		if err != nil || string(got) != want {
			t.Errorf("copy %s = %q (%v), want %q", name, got, err, want)
		}
	}

	// Verify source repo index/working tree was not mutated.
	status := run("status", "--porcelain")
	if !strings.Contains(status, "M tracked.txt") || !strings.Contains(status, "A  staged.txt") || !strings.Contains(status, "?? untracked.txt") {
		t.Errorf("source repo status unexpectedly changed:\n%s", status)
	}

	// dropWorktree removes copy dir and leaves the pre-existing `parser` branch intact.
	e.dropWorktree(sw.ID, copyPath)
	if _, err := os.Stat(copyPath); !os.IsNotExist(err) {
		t.Fatalf("copy dir survived dropWorktree: %v", err)
	}
	if got := run("branch", "--list", "parser"); !strings.Contains(got, "parser") {
		t.Fatalf("pre-existing branch parser was affected: %q", got)
	}
}

func TestRunSwarmCommandRefusesTeamworkSession(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ag := newSwarmFake()
	e := newEngine(t, ag)
	ctx := context.Background()

	sentinel, err := sessionmint.Mint(ctx, e.cfg.Store, e.cfg.Workspace, sessionmint.Input{
		Description: "/teamwork scoping sentinel",
		Envelope:    40,
	})
	if err != nil {
		t.Fatal(err)
	}
	ff, err := e.OpenFreeform(ctx, sentinel)
	if err != nil {
		t.Fatal(err)
	}
	handled, err := ff.runSwarmCommand(ctx, "conflicting swarm task")
	if err != nil {
		t.Fatalf("runSwarmCommand error = %v", err)
	}
	if !handled {
		t.Fatalf("expected runSwarmCommand to handle/refuse /swarm on teamwork Sentinel")
	}
	if _, ok, _ := e.cfg.Store.SwarmOf(ctx, sentinel.ID); ok {
		t.Fatalf("runSwarmCommand minted a conflicting swarm on teamwork Sentinel")
	}
	var foundRefusal bool
	for _, m := range ff.Snapshot().Transcript {
		if strings.Contains(m.ToolOutput, "/swarm cannot start a separate swarm") {
			foundRefusal = true
			break
		}
	}
	if !foundRefusal {
		t.Fatalf("expected refusal note in Sentinel transcript")
	}
}

func TestCloseSessionRetiresMemberAndCascades(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ag := newSwarmFake()
	e := newEngine(t, ag)
	ctx := context.Background()

	sentinel, err := sessionmint.Mint(ctx, e.cfg.Store, e.cfg.Workspace, sessionmint.Input{
		Description: "/teamwork cascade close test",
		Envelope:    40,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.teamworkBeginText(ctx, sentinel, jsonArgs(t, map[string]any{
		"project": "cascade-close", "brief": "test CloseSession retire and cascade",
	})); err != nil {
		t.Fatal(err)
	}
	tw, _, _ := e.cfg.Store.TeamworkOf(ctx, sentinel.ID)
	orch := mustSession(t, e, tw.Orchestrator)
	sw := domain.Swarm{ID: tw.Swarm, Coordinator: orch.ID}
	role := swarmRole{coordinator: true, swarm: sw}

	// Add two workers, one with its own copy (non-git fallback copy dir).
	if _, err := e.swarmMemberAddText(ctx, orch, role, memberArgsCopy(t, "w1", "task 1", 4, true)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.swarmMemberAddText(ctx, orch, role, memberArgs(t, "w2", "task 2", 4)); err != nil {
		t.Fatal(err)
	}
	w1ID := memberOf(t, e, sw, "w1")
	w2ID := memberOf(t, e, sw, "w2")
	w1Member, _, _ := e.cfg.Store.MemberOfSession(ctx, w1ID)
	waitIdle(t, e, w1ID)
	waitIdle(t, e, w2ID)

	// 1. Closing w1 directly via Engine.CloseSession retires it and drops its copy.
	if _, err := e.CloseSession(ctx, w1ID, "user"); err != nil {
		t.Fatal(err)
	}
	m1, ok, _ := e.cfg.Store.MemberOfSession(ctx, w1ID)
	if !ok || m1.OnRoster() {
		t.Fatalf("w1 should be retired after CloseSession, got %+v", m1)
	}
	if _, err := os.Stat(w1Member.CopyPath); !os.IsNotExist(err) {
		t.Fatalf("w1 copy dir survived CloseSession: %v", err)
	}

	// 2. Closing Sentinel cascades to Orchestrator and remaining member w2.
	if _, err := e.CloseSession(ctx, sentinel.ID, "user"); err != nil {
		t.Fatal(err)
	}
	if got := mustSession(t, e, orch.ID); got.Stage != domain.StageDone {
		t.Errorf("orchestrator stage = %v, want done after Sentinel close", got.Stage)
	}
	if got := mustSession(t, e, w2ID); got.Stage != domain.StageDone {
		t.Errorf("w2 stage = %v, want done after Sentinel close", got.Stage)
	}
	m2, ok, _ := e.cfg.Store.MemberOfSession(ctx, w2ID)
	if !ok || m2.OnRoster() {
		t.Errorf("w2 should be retired after Sentinel cascade close, got %+v", m2)
	}
}
