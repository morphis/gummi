package engine

// A swarm (DESIGN §3x) is a roster and a board: the session that named it
// coordinates; the sessions it started for the pieces are members with
// @names; every member reads and writes one shared board, and no worker
// messages another privately. Everything here answers only for the swarm a
// session coordinates or the one it sits on. gummi still decides two things
// and nothing else — money (a member's envelope comes out of its
// coordinator's pool by the same rule as any child's) and the person's say
// (the allowance gates every member, and a member's question is the
// person's, on the member's own page). The board carries the team's talk;
// it is not a workflow: no stage, no gate, no plan is gummi's to hold.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/agentcli"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/gummidir"
	"github.com/morphis/gummi/internal/rmtree"
	"github.com/morphis/gummi/internal/sessionmint"
	"github.com/morphis/gummi/internal/state"
)

const (
	swarmStartToolName       = "swarm_start"
	swarmMemberAddToolName   = "swarm_member_add"
	swarmMemberStopToolName  = "swarm_member_stop"
	swarmMemberRemoveToolNm  = "swarm_member_remove"
	swarmMemberModelToolName = "swarm_member_model"
	swarmModelsToolName      = "swarm_models"
	boardPostToolName        = "board_post"
	boardReadToolName        = "board_read"
)

// isSwarmTool reports whether name is one of a swarm's tools: the
// coordinator's seven, or the board pair every member carries.
func isSwarmTool(name string) bool {
	switch name {
	case swarmStartToolName, swarmMemberAddToolName, swarmMemberStopToolName, swarmMemberRemoveToolNm,
		swarmMemberModelToolName, swarmModelsToolName, boardPostToolName, boardReadToolName:
		return true
	}
	return false
}

func swarmModelsTool() agent.ToolDef {
	return mkTool(swarmModelsToolName,
		"List the agents (backends) and model IDs available in this workspace so you can choose a backend and model for swarm_member_add, swarm_member_model, or teamwork_begin.",
		map[string]any{
			"backend": str("Optional backend name to inspect (e.g. claude, antigravity, codex, opencode); empty lists every available backend."),
		})
}

// coordinatorSwarmTools are the swarm tools the coordinating session
// carries: naming the swarm, its roster, and the board every member shares.
func coordinatorSwarmTools() []agent.ToolDef {
	member := str("The member's @name: 1–32 lowercase letters, digits or dashes — @parser, @api-tests; a numbered pool is @fix-1, @fix-2. The coordinator posts as \"coordinator\" and @all names everyone on the roster, so neither is a member's name.")
	return []agent.ToolDef{
		mkTool(swarmStartToolName,
			"Name the swarm you coordinate. One name per swarm, lowercase-dashed, shown on its pane; call it once, early, before you add members.",
			map[string]any{"name": str("The swarm's name, lowercase-dashed: test-lift, api-cleanup.")}, "name"),
		mkTool(swarmMemberAddToolName,
			"Add a named member to the swarm you coordinate: it starts as its own session with a public brief posted to the board. "+
				"It shares your session's budget, under the person's standing allowance. "+
				"Give a member its own copy of the workspace (copy) only when it would edit or build at the same time as another: "+
				"a copy is a git worktree gummi cuts and deletes with the member, so the workspace must be a git checkout.",
			map[string]any{
				"name":    member,
				"brief":   str("The member's public brief, posted to the board: what it owns, what it must not touch, what done looks like, and how to report (say \"post @verifier [done] …\" when a verifier reads it)."),
				"backend": str("The agent the member runs on; empty uses the workspace's configured swarm executor default, else yours. A verifier on a different model catches what one model misses."),
				"model":   str("The model the member runs on; empty uses the configured executor default, else that agent's default."),
				"copy":    map[string]any{"type": "boolean", "description": "Give the member its own working copy of the workspace (a git worktree) when it would collide with another."},
			}, "name", "brief"),
		mkTool(swarmMemberStopToolName,
			"Interrupt the turn a member of the swarm you coordinate is currently taking. "+
				"The member stays on the roster and keeps what it wrote; you can then steer it on the board, switch its model, or remove it.",
			map[string]any{"name": member}, "name"),
		mkTool(swarmMemberRemoveToolNm,
			"Remove a member of the swarm you coordinate, for good: a removed member cannot be revived — add a new one under a new name instead. "+
				"It must not be mid-turn (call swarm_member_stop first if you need to abort it); when its work should reach the workspace, have it land its changes first, then remove it. "+
				"Removing deletes its working copy. Retire your members when the work is done: a finished swarm's roster is you alone.",
			map[string]any{"name": member}, "name"),
		mkTool(swarmMemberModelToolName,
			"Move a waiting member of the swarm you coordinate to another agent or model: it keeps its conversation and continues on the new one. "+
				"A member mid-turn refuses until its turn ends.",
			map[string]any{
				"name":    member,
				"backend": str("The agent it moves to; empty keeps its agent."),
				"model":   str("The model it moves to."),
			}, "name", "model"),
		swarmModelsTool(),
		mkTool(boardPostToolName,
			"Post to your swarm's board, where every member reads: assignments, questions, diff summaries, test results. "+
				"Address the members the post is for with @name, a numbered pool's @prefix, or @all; a mention wakes a waiting member at no cost until then. "+
				"A mention of a mid-turn member queues behind its current turn unless interrupt is true. "+
				"Workers do not message each other privately: the board is the whole team's talk, in order.",
			map[string]any{
				"text": str("The post. Name who it is for with @mentions in the words."),
				"interrupt": map[string]any{
					"type":        "boolean",
					"description": "When true, interrupt any mentioned member that is mid-turn so it stops its current turn and picks up this post immediately instead of waiting for its turn to finish. Use for urgent course corrections, stand-downs, or time-saving redirects.",
				},
			}, "text"),
		mkTool(boardReadToolName,
			"Read your swarm's board: the ordered feed of posts, each with its sender, number, mentions and time.",
			map[string]any{"since": map[string]any{"type": "integer", "description": "Only posts numbered above this; empty reads the whole board."}}),
	}
}

// memberBoardTools are the board tools a member carries — the board is the
// only channel between members.
func memberBoardTools() []agent.ToolDef {
	return []agent.ToolDef{
		mkTool(boardPostToolName,
			"Post to your swarm's board, where the coordinator and every member read: your plan, questions, diff summaries, test results, and your reports. "+
				"Address who the post is for with @name, a numbered pool's @prefix, @coordinator, or @all; a mention wakes a waiting member at no cost until then. "+
				"Workers do not message each other privately: the board is the whole team's talk, in order. When your brief's report format says so, follow it (\"post @verifier [done] …\").",
			map[string]any{"text": str("The post. Name who it is for with @mentions in the words.")}, "text"),
		mkTool(boardReadToolName,
			"Read your swarm's board: the ordered feed of posts, each with its sender, number, mentions and time.",
			map[string]any{"since": map[string]any{"type": "integer", "description": "Only posts numbered above this; empty reads the whole board."}}),
	}
}

const swarmCoordinatorHint = `You coordinate a swarm: the person's /swarm turn is its task, and you split it into pieces that don't collide and hand each to a named member of your own. Name the swarm with swarm_start, then add each member with swarm_member_add — a public brief per member: what it owns, what it must not touch, what done looks like, and how to report. Call swarm_models to see which backends and models are available when picking a model for a member or verifier. Match active worker concurrency to the target backend's slot capacity (for local inference servers like skoll/puder, keep at most 3 active workers at once, and retire finished workers promptly instead of holding idle wave barriers). Add one @verifier for every two to four workers (a different model catches what one misses) and one @monitor, which gummi wakes if every member goes quiet before the work is done. You do none of the technical work yourself: members report on the board, you judge what comes back, steer with more posts (pass interrupt: true on board_post when a mid-turn worker needs an urgent redirect or stand-down, or call swarm_member_stop to halt a stuck/obsolete worker), and report to the person in this thread. All members share your session's budget; you cannot raise it. Give a member its own copy of the workspace (swarm_member_add's copy) only when it would edit or build at the same time as another. When the work is done, post the result to the board and retire the members: swarm_member_remove is permanent, so a fresh worker takes a fallen piece's place instead. The person steers you here, never the board.`

const swarmMemberHint = `You are a member of a swarm: the brief on the board (board_read) says what you own, what you must not touch, and what done looks like. Work in the workspace as it is; coordinate only on the board with board_post — address @coordinator, @orchestrator, the member you mean, or @all — and never message another member privately. Do not spawn internal subagents (coordinate parallelism through @coordinator/@orchestrator on the board). Keep reasoning and single-turn outputs focused rather than writing multi-minute monologues, and use shell rather than file read/glob tools when inspecting paths outside your workspace (such as system headers or cargo/go caches). Keep the board fed in short posts: your plan when you start, what you found, your diff when you land it, your report in your brief's format. When you have nothing to do, say so once on the board and wait — do not post repeated "still waiting" acknowledgments when nothing has changed: a member that is not mid-turn spends nothing, and a post that mentions you wakes you. Raise questions or blockers to @coordinator or @orchestrator on the board before calling ask_user.`

// swarmRole is what a session is to a swarm: its coordinator, a member on
// the roster, or nothing.
type swarmRole struct {
	coordinator bool
	swarm       domain.Swarm
	member      domain.SwarmMember
}

// swarmRoleOf reads what session is to its swarm. A coordinator's swarm is
// minted with it (a "/swarm" opening turn writes the row in sessionmint), a
// member's roster row is written before it spawns — so the answer is
// stable for a session's whole life and its tools are decided with it.
func (e *Engine) swarmRoleOf(ctx context.Context, f domain.Session) (swarmRole, bool, error) {
	if sw, ok, err := e.cfg.Store.SwarmOf(ctx, f.ID); err != nil {
		return swarmRole{}, false, err
	} else if ok {
		return swarmRole{coordinator: true, swarm: sw}, true, nil
	}
	m, ok, err := e.cfg.Store.MemberOfSession(ctx, f.ID)
	if err != nil || !ok {
		return swarmRole{}, false, err
	}
	sw, err := e.cfg.Store.SwarmByID(ctx, m.Swarm)
	if err != nil {
		return swarmRole{}, false, err
	}
	return swarmRole{swarm: sw, member: m}, m.OnRoster(), nil
}

// handleSwarmTool serves a swarm's tools.
func (e *Engine) handleSwarmTool(s *Conversation, tc *agent.ToolCall) {
	f := s.Session
	ctx := WithActor(context.Background(), agentActor(f.ID))
	if fresh, err := e.cfg.Store.GetSession(ctx, f.ID); err == nil {
		f = fresh
	}
	role, onBoard, err := e.swarmRoleOf(ctx, f)
	if err != nil {
		e.resolveNow(s, tc.ID, "error: "+err.Error())
		return
	}
	_ = onBoard
	var out string
	switch tc.Name {
	case boardPostToolName, boardReadToolName:
		var sw domain.Swarm
		var from string
		var onBoard bool
		sw, from, onBoard, err = e.boardOf(ctx, f)
		if err == nil && !onBoard {
			err = errors.New("board_post is a board participant's tool; this session has no board")
		}
		if err == nil && tc.Name == boardPostToolName {
			out, err = e.boardPostOnText(ctx, f, sw, from, tc.Args)
		} else if err == nil {
			out, err = e.boardReadOnText(ctx, sw, tc.Args)
		}
	case swarmStartToolName:
		out, err = e.swarmStartText(ctx, role, tc.Args)
	case swarmMemberAddToolName:
		out, err = e.swarmMemberAddText(ctx, f, role, tc.Args)
	case swarmMemberStopToolName:
		out, err = e.swarmMemberStopText(ctx, f, role, tc.Args)
	case swarmMemberRemoveToolNm:
		out, err = e.swarmMemberRemoveText(ctx, f, role, tc.Args)
	case swarmMemberModelToolName:
		out, err = e.swarmMemberModelText(ctx, role, tc.Args)
	case swarmModelsToolName:
		out, err = e.swarmModelsText(ctx, f, role, tc.Args)
	default:
		err = fmt.Errorf("unknown swarm tool %q", tc.Name)
	}
	if err != nil {
		out = "error: " + err.Error()
	}
	e.resolveNow(s, tc.ID, out)
}

// swarmStartText names the swarm the session coordinates. The swarm's row
// exists from its mint; the name is the one thing a mint cannot know.
func (e *Engine) swarmStartText(ctx context.Context, role swarmRole, args json.RawMessage) (string, error) {
	if !role.coordinator {
		return "", errors.New("swarm_start names the swarm you coordinate; this session is not one")
	}
	var a struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return "", fmt.Errorf("arguments: %w", err)
	}
	name := strings.ToLower(strings.TrimSpace(a.Name))
	slug, err := domain.Slugify(name)
	if err != nil {
		return "", fmt.Errorf("a swarm's name: %w", err)
	}
	if err := e.cfg.Store.NameSwarm(ctx, role.swarm.ID, slug); err != nil {
		return "", err
	}
	return fmt.Sprintf("the swarm is named %s; add its members with swarm_member_add and post their briefs to the board", slug), nil
}

// swarmMemberAddText starts a member of the swarm the session coordinates:
// the same mint as any session it starts (allowance, envelope out of its
// pool), a roster row written before the member spawns so its board tools
// ride with it, its own git-worktree copy of the workspace when copy says
// so, and its brief on the board for everyone to see.
func (e *Engine) swarmMemberAddText(ctx context.Context, agentSession domain.Session, role swarmRole, args json.RawMessage) (string, error) {
	if !role.coordinator {
		return "", errors.New("swarm_member_add serves the swarm you coordinate; this session is not one")
	}
	if agentSession.Stage == domain.StageDone {
		return "", errors.New("this agent is closed")
	}
	var a struct {
		Name    string `json:"name"`
		Brief   string `json:"brief"`
		Backend string `json:"backend"`
		Model   string `json:"model"`
		Copy    bool   `json:"copy"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return "", fmt.Errorf("arguments: %w", err)
	}
	name := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(a.Name), "@")))
	brief := strings.TrimSpace(a.Brief)
	switch {
	case !domain.ValidMemberName(name):
		return "", fmt.Errorf("%q is not a member's name: 1–32 lowercase letters, digits or dashes, and not coordinator or all", a.Name)
	case brief == "":
		return "", errors.New("a member starts with a public brief: what it owns, what it must not touch, what done looks like")
	case !e.MayStartSessions(ctx, agentSession.ID):
		return "", errors.New("the person has turned off this agent's allowance to start sessions; they turn it back on from your session")
	}
	if left, bounded := e.sessionPoolLeft(ctx, agentSession); bounded && left <= 0 {
		root := e.rootSession(ctx, agentSession)
		return "", fmt.Errorf("the shared budget of %s is spent: ask the person to top up %s",
			domain.FormatDollars(float64(root.Budget.Envelope)), root.ID)
	}
	backend, model := strings.TrimSpace(a.Backend), strings.TrimSpace(a.Model)
	if backend == "" && model == "" {
		backend, model = e.SwarmExecutor()
	}
	if backend != "" || model != "" {
		if backend == "" {
			backend, _ = e.SessionModel(agentSession)
		}
		if err := CheckSessionModel(backend, model); err != nil {
			return "", err
		}
	}
	// The member's copy, if any, is cut before its session exists, so a
	// failed mint leaves only a worktree to drop; the roster row is written
	// after the mint, carrying the session and the copy, still before the
	// member spawns — its board tools are decided with its tools.
	copyPath, err := e.swarmMemberCopy(role.swarm, name, a.Copy)
	if err != nil {
		return "", err
	}
	roster, rerr := e.cfg.Store.MembersOf(ctx, role.swarm.ID)
	if rerr != nil {
		e.dropWorktree(role.swarm.ID, copyPath)
		return "", rerr
	}
	for _, m := range roster {
		if m.Name == name {
			e.dropWorktree(role.swarm.ID, copyPath)
			return "", fmt.Errorf("@%s is already on the roster, and a name is never reused: add a fresh member under a fresh name", name)
		}
	}
	prompt := fmt.Sprintf("You are @%s on the swarm %q. Your brief: %s\n\n%s", name, role.swarm.Name, brief, swarmMemberHint)
	child, err := sessionmint.Mint(ctx, e.cfg.Store, e.cfg.Workspace, sessionmint.Input{
		Description:    prompt,
		Title:          fmt.Sprintf("@%s · %s", name, headOf(brief, 60)),
		SessionBackend: backend,
		SessionModel:   model,
		Dispatch:       &state.Dispatch{Agent: agentSession.ID, CreatedAt: e.now()},
	})
	if err != nil {
		e.dropWorktree(role.swarm.ID, copyPath)
		return "", fmt.Errorf("minted @%s's session: %w", name, err)
	}
	if scratchDir := e.scratchFilesDirFor(child.ID); scratchDir != "" {
		prompt = fmt.Sprintf("%s\n\nYour scratch directory for helper scripts, notes, and logs is %s — write temporary files there rather than in the project root.", prompt, scratchDir)
	}
	if err := e.cfg.Store.AddMember(ctx, domain.SwarmMember{Swarm: role.swarm.ID, Name: name, Session: child.ID, CopyPath: copyPath, AddedAt: e.now()}); err != nil {
		e.dropWorktree(role.swarm.ID, copyPath)
		return "", fmt.Errorf("@%s (%s): %w", name, child.ID, err)
	}
	e.agentNote(agentSession.ID, fmt.Sprintf("added @%s to the swarm %s (%s)", name, role.swarm.Name, child.ID))
	ff, err := e.OpenFreeform(ctx, child)
	if err != nil {
		return "", fmt.Errorf("added @%s (%s) but could not open it: %w", name, child.ID, err)
	}
	if err := ff.KickoffWith(ctx, prompt); err != nil {
		return "", fmt.Errorf("added @%s (%s) but could not send its brief: %w", name, child.ID, err)
	}
	// The brief is the board's first word about the member: posted so every
	// member sees who owns what. It names the member, but wakes nobody —
	// the member's opening turn already carries it.
	if _, err := e.cfg.Store.AppendPost(ctx, domain.SwarmPost{
		Swarm: role.swarm.ID, From: domain.CoordinatorName,
		Text: fmt.Sprintf("@%s your brief: %s", name, brief), Mentions: []string{name}, At: e.now(),
	}); err != nil {
		return "", fmt.Errorf("added @%s (%s) but could not post its brief: %w", name, child.ID, err)
	}
	e.send(Event{Session: child.ID, Stage: child.Stage, Kind: EventSessionCreated})
	where := "the workspace"
	if copyPath != "" {
		where = "its own copy of the workspace"
	}
	return fmt.Sprintf("added @%s as session %s, working in %s; its brief is on the board; you are woken when it ends a turn", name, child.ID, where), nil
}

// swarmMemberCopy cuts a member's working copy: a git worktree under the
// workspace's .gummi/swarm/<swarm>/<name>, cut from the base the member's
// coordinator works in — the workspace, or the teamwork's directory when
// the roster serves one (DESIGN §3y) — the one narrow place gummi runs
// git (DESIGN §3x, the amended no-git rule). A base that is not a git
// checkout has no copies: its members share the one tree.
func (e *Engine) swarmMemberCopy(sw domain.Swarm, name string, want bool) (string, error) {
	if !want {
		return "", nil
	}
	base := e.cfg.Workspace.Root
	if tw, ok, _ := e.cfg.Store.TeamworkBySwarm(context.Background(), sw.ID); ok && tw.Dir != "" {
		base = tw.Dir
	}
	if out, err := exec.CommandContext(context.Background(), "git", "-C", base, "rev-parse", "--is-inside-work-tree").Output(); err != nil || strings.TrimSpace(string(out)) != "true" {
		return "", errors.New("this workspace is not a git checkout, so it has no copies to give: its members share the one tree, or the person makes the workspace a checkout")
	}
	path := gummidir.Path(e.cfg.Workspace.Root, "swarm", sw.ID, name)
	cmd := e.gitCmd(base, "worktree", "add", path)
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("cutting @%s's copy of the workspace: %w: %s", name, err, strings.TrimSpace(string(out)))
	}
	return path, nil
}

// dropWorktree removes a member's working copy, copy and record alike —
// what the member left in it that was never landed goes with it. The
// worktree belongs to the base its roster's coordinator works in: the
// workspace, or a teamwork's directory.
func (e *Engine) dropWorktree(swarm, path string) {
	if path == "" {
		return
	}
	base := e.cfg.Workspace.Root
	if tw, ok, _ := e.cfg.Store.TeamworkBySwarm(context.Background(), swarm); ok && tw.Dir != "" {
		base = tw.Dir
	}
	cmd := e.gitCmd(base, "worktree", "remove", path)
	_, _ = cmd.CombinedOutput()
	_ = rmtree.RemoveAll(path)
}

// gitCmd is one git command run in the directory named: the workspace, or
// a teamwork's directory when the roster serves one.
func (e *Engine) gitCmd(dir string, args ...string) *exec.Cmd {
	all := append([]string{"-C", dir}, args...)
	return exec.CommandContext(context.Background(), "git", all...)
}

// swarmMemberStopText interrupts a member's in-flight turn without
// retiring it: the member stays on the roster and keeps its workspace
// edits, ready for steering, model switching, or removal.
func (e *Engine) swarmMemberStopText(ctx context.Context, agentSession domain.Session, role swarmRole, args json.RawMessage) (string, error) {
	if !role.coordinator {
		return "", errors.New("swarm_member_stop serves the swarm you coordinate; this session is not one")
	}
	name, member, err := e.swarmMemberArg(ctx, role, args)
	if err != nil {
		return "", err
	}
	ff := e.Freeform(member.Session)
	if ff == nil || !ff.Busy() {
		return fmt.Sprintf("@%s (%s) is not mid-turn", name, member.Session), nil
	}
	if err := e.InterruptFreeform(ctx, member.Session); err != nil {
		return "", err
	}
	e.noteChild(member.Session, "its turn was stopped by "+agentSession.Name())
	e.agentNote(agentSession.ID, fmt.Sprintf("stopped @%s's turn (%s)", name, member.Session))
	return fmt.Sprintf("stopped the turn of @%s (%s); it stays on the roster and keeps what it wrote", name, member.Session), nil
}

// swarmMemberRemoveText retires a member for good: its session closes, its
// working copy is deleted, its name is never reused. A member mid-turn
// refuses until its turn ends — its work lands first.
func (e *Engine) swarmMemberRemoveText(ctx context.Context, agentSession domain.Session, role swarmRole, args json.RawMessage) (string, error) {
	if !role.coordinator {
		return "", errors.New("swarm_member_remove serves the swarm you coordinate; this session is not one")
	}
	name, member, err := e.swarmMemberArg(ctx, role, args)
	if err != nil {
		return "", err
	}
	if ff := e.Freeform(member.Session); ff != nil && ff.Busy() {
		return "", fmt.Errorf("@%s is mid-turn: have it land its changes first (or call swarm_member_stop to interrupt it), then remove it", name)
	}
	f, err := e.cfg.Store.GetSession(ctx, member.Session)
	if err != nil {
		return "", err
	}
	if f.Stage != domain.StageDone {
		if _, err := e.CloseSession(ctx, member.Session, agentActor(agentSession.ID)); err != nil {
			return "", err
		}
	}
	// The close above retires the roster row and drops the copy; these two
	// are for a member the person closed earlier, and are no-ops otherwise.
	if err := e.cfg.Store.RetireMember(ctx, role.swarm.ID, name, e.now()); err != nil {
		return "", err
	}
	e.dropWorktree(role.swarm.ID, member.CopyPath)
	e.agentNote(agentSession.ID, fmt.Sprintf("removed @%s of the swarm %s (%s) — a removed member cannot come back", name, role.swarm.Name, member.Session))
	return fmt.Sprintf("removed @%s (%s) for good; the roster carries the retired name and a new member takes a new one", name, member.Session), nil
}

// swarmMemberModelText moves a waiting member to another agent or model; it
// keeps its conversation.
func (e *Engine) swarmMemberModelText(ctx context.Context, role swarmRole, args json.RawMessage) (string, error) {
	if !role.coordinator {
		return "", errors.New("swarm_member_model serves the swarm you coordinate; this session is not one")
	}
	name, member, err := e.swarmMemberArg(ctx, role, args)
	if err != nil {
		return "", err
	}
	var a struct {
		Backend string `json:"backend"`
		Model   string `json:"model"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return "", fmt.Errorf("arguments: %w", err)
	}
	f, err := e.cfg.Store.GetSession(ctx, member.Session)
	if err != nil {
		return "", err
	}
	if f.Stage == domain.StageDone {
		return "", fmt.Errorf("@%s is retired", name)
	}
	if err := e.SwitchSessionModel(ctx, member.Session, strings.TrimSpace(a.Backend), strings.TrimSpace(a.Model)); err != nil {
		return "", err
	}
	return fmt.Sprintf("moved @%s to %s; it keeps its conversation and continues on it when next woken", name, strings.TrimSpace(a.Model)), nil
}

// swarmModelsText lists the backends and model IDs available in this
// workspace so a coordinator, orchestrator, or Sentinel can pick models for
// its members (or for the orchestrator at teamwork_begin).
func (e *Engine) swarmModelsText(ctx context.Context, f domain.Session, role swarmRole, args json.RawMessage) (string, error) {
	if !role.coordinator {
		if _, isSentinel, _ := e.cfg.Store.TeamworkOf(ctx, f.ID); !isSentinel {
			return "", errors.New("swarm_models serves a swarm coordinator or teamwork Sentinel; this session is neither")
		}
	}
	var a struct {
		Backend string `json:"backend"`
	}
	if len(args) > 0 {
		if err := json.Unmarshal(args, &a); err != nil {
			return "", fmt.Errorf("arguments: %w", err)
		}
	}
	myBackend, myModel := e.SessionModel(f)
	filter := strings.TrimSpace(a.Backend)
	var backends []string
	if filter != "" {
		backends = []string{filter}
	} else {
		seen := map[string]bool{}
		add := func(b string) {
			if b == "" || seen[b] {
				return
			}
			seen[b] = true
			if e.HasAgent(b) {
				backends = append(backends, b)
				return
			}
			if b == "headless" {
				if strings.TrimSpace(os.Getenv("GUMMI_AGENT_CMD")) != "" {
					backends = append(backends, b)
				}
				return
			}
			if bin, ok := agentcli.Binary(b); ok {
				if _, err := exec.LookPath(bin); err == nil && !agentcli.SignedOut(b) {
					backends = append(backends, b)
				}
			}
		}
		add(myBackend)
		for _, b := range SessionBackends {
			add(b)
		}
	}
	pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	results := make([][]string, len(backends))
	var wg sync.WaitGroup
	for i, b := range backends {
		wg.Add(1)
		go func(idx int, name string) {
			defer wg.Done()
			results[idx] = e.SessionModelChoices(pctx, name)
		}(i, b)
	}
	wg.Wait()
	var out strings.Builder
	fmt.Fprintf(&out, "your model: %s / %s\n", myBackend, myModel)
	if len(backends) == 0 {
		out.WriteString("no backends available")
		return out.String(), nil
	}
	out.WriteString("available backends and models:\n")
	for i, b := range backends {
		if len(results[i]) == 0 {
			fmt.Fprintf(&out, "- %s: (default)\n", b)
		} else {
			fmt.Fprintf(&out, "- %s: %s\n", b, strings.Join(results[i], ", "))
		}
	}
	return strings.TrimRight(out.String(), "\n"), nil
}

// runSwarmCommand answers a "/swarm" line typed into a live session, the
// way Antigravity turns the conversation into its swarm's coordinator
// (DESIGN §34). gummi's tools are decided at a session's spawn, so the
// upgrade is a minted roster and a backend restart that keeps the
// conversation: the next spawn carries the swarm tools and the
// coordinator's protocol hint, and the line goes to it as typed. A session
// that coordinates its swarm already keeps the line as steering; a member
// is told it starts no swarm; a bare /swarm asks for its task.
func (ff *FreeformSession) runSwarmCommand(ctx context.Context, args string) (handled bool, err error) {
	e := ff.engine
	f, err := e.session(ctx, ff.id)
	if err != nil {
		return true, err
	}
	role, onBoard, err := e.swarmRoleOf(ctx, f)
	if err != nil {
		return true, err
	}
	if role.member.Session != "" {
		if !role.member.OnRoster() {
			return false, nil // retired: the line goes as typed, to a closed session if it gets there at all
		}
		sess, err := ff.ensureConversation(ctx)
		if err != nil {
			return true, err
		}
		sess.appendToolDone("gummi /swarm", false, fmt.Sprintf("@%s is a member of the swarm %q — a member starts no swarm. Tell your coordinator in the thread, or post to the board.", role.member.Name, role.swarm.Name))
		e.persist(sess)
		e.send(Event{Session: ff.id, Stage: f.Stage, Kind: EventUpdated})
		return true, nil
	}
	if onBoard {
		return false, nil // its swarm's coordinator already: the line is steering, sent as typed
	}
	if strings.TrimSpace(args) == "" {
		sess, err := ff.ensureConversation(ctx)
		if err != nil {
			return true, err
		}
		sess.appendToolDone("gummi /swarm", false, "a /swarm needs its task in the same breath: /swarm <what the swarm is to do>")
		e.persist(sess)
		e.send(Event{Session: ff.id, Stage: f.Stage, Kind: EventUpdated})
		return true, nil
	}
	if err := e.cfg.Store.CreateSwarm(ctx, domain.Swarm{ID: domain.SwarmID(ff.id), Coordinator: ff.id, CreatedAt: e.now()}); err != nil {
		return true, err
	}
	ff.staleBackend()
	return false, nil
}

// staleBackend marks the live backend as one to replace on the next turn:
// the swarm tools a session carries are decided with its spawn.
func (ff *FreeformSession) staleBackend() {
	ff.mu.Lock()
	ff.dirsStale = true
	ff.mu.Unlock()
}

// swarmMemberArg reads a member-tool's @name argument and answers the
// member's roster row, refusing a name that is nobody.
func (e *Engine) swarmMemberArg(ctx context.Context, role swarmRole, args json.RawMessage) (string, domain.SwarmMember, error) {
	var a struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return "", domain.SwarmMember{}, fmt.Errorf("arguments: %w", err)
	}
	name := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(a.Name), "@")))
	roster, err := e.cfg.Store.MembersOf(ctx, role.swarm.ID)
	if err != nil {
		return "", domain.SwarmMember{}, err
	}
	for _, m := range roster {
		if m.Name == name {
			if !m.OnRoster() {
				return name, m, fmt.Errorf("@%s is retired; add a new member under a new name", name)
			}
			return name, m, nil
		}
	}
	return name, domain.SwarmMember{}, fmt.Errorf("@%s is nobody on this swarm's roster", name)
}

// boardOf is the board a session posts on, and the name it posts under: a
// member its @name; a plain swarm's coordinator "coordinator"; a
// teamwork's Sentinel "sentinel" and its orchestrator "orchestrator". ok
// is false for a session with no board to post on.
func (e *Engine) boardOf(ctx context.Context, f domain.Session) (domain.Swarm, string, bool, error) {
	if sw, ok, err := e.cfg.Store.SwarmOf(ctx, f.ID); err != nil {
		return domain.Swarm{}, "", false, err
	} else if ok {
		return sw, domain.CoordinatorName, true, nil
	}
	if m, ok, err := e.cfg.Store.MemberOfSession(ctx, f.ID); err != nil {
		return domain.Swarm{}, "", false, err
	} else if ok {
		sw, err := e.cfg.Store.SwarmByID(ctx, m.Swarm)
		if err != nil {
			return domain.Swarm{}, "", false, err
		}
		return sw, m.Name, m.OnRoster(), nil
	}
	if tw, role, ok, err := e.teamworkOfSession(ctx, f.ID); err != nil {
		return domain.Swarm{}, "", false, err
	} else if ok && tw.Swarm != "" {
		sw, err := e.cfg.Store.SwarmByID(ctx, tw.Swarm)
		if err != nil {
			return domain.Swarm{}, "", false, err
		}
		return sw, role, true, nil
	}
	return domain.Swarm{}, "", false, nil
}

// boardPostOnText appends a post to the board named, and wakes each member
// the post mentions: the post becomes that member's next turn, queued
// behind one in flight unless a coordinator, orchestrator, or Sentinel sets
// interrupt: true to abort the in-flight turn and deliver the post next. A
// member waiting on the person stays asleep — the person's say comes first —
// and the poster hears so.
func (e *Engine) boardPostOnText(ctx context.Context, f domain.Session, sw domain.Swarm, from string, args json.RawMessage) (string, error) {
	var a struct {
		Text      string `json:"text"`
		Interrupt bool   `json:"interrupt"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return "", fmt.Errorf("arguments: %w", err)
	}
	text := strings.TrimSpace(a.Text)
	if text == "" {
		return "", errors.New("a board post carries words")
	}
	canInterrupt := from == domain.CoordinatorName || from == domain.OrchestratorName || from == domain.SentinelName
	interrupt := a.Interrupt && canInterrupt
	roster, err := e.cfg.Store.MembersOf(ctx, sw.ID)
	if err != nil {
		return "", err
	}
	names := make([]string, 0, len(roster))
	for _, m := range roster {
		if m.OnRoster() {
			names = append(names, m.Name)
		}
	}
	mentions := domain.MentionsIn(text, names)
	roleTargets := e.boardRoleTargets(ctx, sw, from, text)
	for _, rt := range roleTargets {
		mentions = append(mentions, rt.name)
	}
	n, err := e.cfg.Store.AppendPost(ctx, domain.SwarmPost{Swarm: sw.ID, From: from, Text: text, Mentions: mentions, At: e.now()})
	if err != nil {
		return "", err
	}
	e.send(Event{Session: f.ID, Stage: f.Stage, Kind: EventUpdated})
	res := e.wakeMentions(ctx, sw, n, f.ID, from, text, roleTargets, interrupt)
	var parts []string
	if len(res.woken) > 0 {
		parts = append(parts, "woke "+strings.Join(res.woken, ", "))
	}
	if len(res.interrupted) > 0 {
		parts = append(parts, "interrupted and steered "+strings.Join(res.interrupted, ", "))
	}
	if len(res.queued) > 0 {
		if canInterrupt {
			parts = append(parts, "queued for "+strings.Join(res.queued, ", ")+" (mid-turn; pass interrupt: true to steer immediately)")
		} else {
			parts = append(parts, "queued for "+strings.Join(res.queued, ", ")+" (mid-turn)")
		}
	}
	if len(res.held) > 0 {
		parts = append(parts, strings.Join(res.held, ", ")+" is waiting on the person and reads the board when answered")
	}
	if len(parts) == 0 {
		return fmt.Sprintf("posted #%d to the board; nobody is named, so nobody wakes", n), nil
	}
	return fmt.Sprintf("posted #%d to the board; %s", n, strings.Join(parts, "; ")), nil
}

type boardTarget struct {
	name    string
	session domain.SessionID
}

// boardRoleTargets resolves explicit @coordinator, @orchestrator, and
// @sentinel mentions in text (never expanded by @all, and never waking the
// sender itself).
func (e *Engine) boardRoleTargets(ctx context.Context, sw domain.Swarm, from, text string) []boardTarget {
	roleByWord := map[string]boardTarget{
		domain.CoordinatorName: {name: domain.CoordinatorName, session: sw.Coordinator},
	}
	if tw, ok, err := e.cfg.Store.TeamworkBySwarm(ctx, sw.ID); err == nil && ok {
		if tw.Orchestrator != "" {
			roleByWord[domain.OrchestratorName] = boardTarget{name: domain.OrchestratorName, session: tw.Orchestrator}
		}
		if tw.Sentinel != "" {
			roleByWord[domain.SentinelName] = boardTarget{name: domain.SentinelName, session: tw.Sentinel}
		}
	}
	var out []boardTarget
	seen := map[domain.SessionID]bool{}
	for _, tok := range strings.Fields(text) {
		tok = strings.Trim(tok, `.,;:!?()"`)
		if !strings.HasPrefix(tok, "@") {
			continue
		}
		word := strings.ToLower(strings.TrimPrefix(tok, "@"))
		t, ok := roleByWord[word]
		if !ok || t.session == "" || seen[t.session] {
			continue
		}
		// Never self-wake: a teamwork orchestrator posts as "coordinator" on
		// its own swarm, so skip both @coordinator and @orchestrator from it.
		if word == from || (from == domain.CoordinatorName && t.session == sw.Coordinator) || (from == domain.OrchestratorName && t.session == sw.Coordinator) {
			continue
		}
		seen[t.session] = true
		out = append(out, t)
	}
	return out
}

// swarmHasActiveMembers reports whether any active non-monitor member of the
// swarm is currently mid-turn, holding queued work, or waiting on a question.
func (e *Engine) swarmHasActiveMembers(ctx context.Context, swarmID string) bool {
	if e.cfg.Store == nil || swarmID == "" {
		return false
	}
	roster, err := e.cfg.Store.MembersOf(ctx, swarmID)
	if err != nil {
		return false
	}
	for _, m := range roster {
		if !m.OnRoster() || m.Name == "monitor" || m.Session == "" {
			continue
		}
		if ff := e.Freeform(m.Session); ff != nil && (ff.Busy() || len(ff.Queued()) > 0 || ff.Snapshot().PendingAsk != nil) {
			return true
		}
	}
	return false
}

type wakeResult struct {
	woken       []string
	interrupted []string
	queued      []string
	held        []string
}

// wakeMentions delivers a post to each member or role it names: the post
// becomes that session's next turn, queued behind one in flight unless
// interrupt is true (in which case a busy target's in-flight turn is
// interrupted so it picks up the post next). A session with a question open
// for the person is held, not woken — the post is on the board for it to
// read on its next wake.
func (e *Engine) wakeMentions(ctx context.Context, sw domain.Swarm, n int, fromID domain.SessionID, from, text string, roleTargets []boardTarget, interrupt bool) wakeResult {
	roster, err := e.cfg.Store.MembersOf(ctx, sw.ID)
	if err != nil {
		return wakeResult{}
	}
	parentRec, hasParent, _ := e.cfg.Store.DispatchOf(ctx, fromID)
	var names []string
	byName := map[string]domain.SwarmMember{}
	for _, m := range roster {
		if m.OnRoster() {
			names = append(names, m.Name)
			byName[m.Name] = m
		}
	}
	targets := make([]boardTarget, 0, len(names)+len(roleTargets))
	for _, name := range domain.MentionsIn(text, names) {
		if name == from {
			continue
		}
		if m, ok := byName[name]; ok && m.Session != "" {
			targets = append(targets, boardTarget{name: name, session: m.Session})
		}
	}
	targets = append(targets, roleTargets...)
	var res wakeResult
	for _, t := range targets {
		ff := e.Freeform(t.session)
		if ff != nil && ff.Snapshot().PendingAsk != nil {
			res.held = append(res.held, "@"+t.name)
			continue
		}
		f, err := e.cfg.Store.GetSession(ctx, t.session)
		if err != nil || f.Stage == domain.StageDone {
			continue
		}
		if hasParent && t.session == parentRec.Agent {
			if senderFF := e.Freeform(fromID); senderFF != nil {
				senderFF.noteWokeParent()
			}
		}
		msg := fmt.Sprintf("Board post #%d from %s, naming you: %s", n, from, text)
		busy := ff != nil && ff.Busy()
		switch {
		case busy && interrupt:
			res.interrupted = append(res.interrupted, "@"+t.name)
		case busy:
			res.queued = append(res.queued, "@"+t.name)
		default:
			res.woken = append(res.woken, "@"+t.name)
		}
		// off the pump and past the tool call: a delivery opens a sleeping
		// member's backend, too slow to hold the tool call, and carries its
		// own actor so the member's thread shows where the line came from
		dctx := WithActor(ctx, "swarm:"+sw.ID)
		go func(ctx context.Context, id domain.SessionID, msg string, doInterrupt bool) {
			_ = e.steerSessionTurn(ctx, id, msg, doInterrupt)
		}(dctx, t.session, msg, interrupt)
	}
	return res
}

// boardReadText answers the board's feed from a post on.
func (e *Engine) boardReadOnText(ctx context.Context, sw domain.Swarm, args json.RawMessage) (string, error) {
	var a struct {
		Since int `json:"since"`
	}
	_ = json.Unmarshal(args, &a)
	posts, err := e.cfg.Store.PostsSince(ctx, sw.ID, a.Since)
	if err != nil {
		return "", err
	}
	if len(posts) == 0 {
		return "the board is empty: no post since #" + fmt.Sprint(a.Since), nil
	}
	var b strings.Builder
	for _, p := range posts {
		fmt.Fprintf(&b, "#%d %s → %s: %s\n", p.N, p.From, mentionWords(p.Mentions), headOf(p.Text, 400))
	}
	return strings.TrimRight(b.String(), "\n"), nil
}

func mentionWords(mentions []string) string {
	if len(mentions) == 0 {
		return "the board"
	}
	out := make([]string, len(mentions))
	for i, m := range mentions {
		out[i] = "@" + m
	}
	return strings.Join(out, " ")
}

// swarmQuietCheck is the @monitor's rule (DESIGN §3x): when every member of
// a swarm has gone quiet — none mid-turn, none holding a queued line, none
// waiting on the person — and the work is not retired, the monitor is woken
// with the board to nudge whoever can get it moving. It fires once per
// quiet spell: not again until a new post lands. It runs when any session
// of the swarm ends a turn — a member's or the coordinator's — since either
// can be the moment everything went still.
func (e *Engine) swarmQuietCheck(ctx context.Context, id domain.SessionID) {
	sw, ok, err := e.cfg.Store.SwarmOf(ctx, id)
	if err != nil {
		return
	}
	if !ok {
		m, mok, err := e.cfg.Store.MemberOfSession(ctx, id)
		if err != nil || !mok || !m.OnRoster() {
			return
		}
		sw, err = e.cfg.Store.SwarmByID(ctx, m.Swarm)
		if err != nil {
			return
		}
	}
	roster, err := e.cfg.Store.MembersOf(ctx, sw.ID)
	if err != nil {
		return
	}
	var monitor *domain.SwarmMember
	for i := range roster {
		mm := roster[i]
		if !mm.OnRoster() {
			continue
		}
		if mm.Name == "monitor" {
			monitor = &roster[i]
			continue
		}
		if ff := e.Freeform(mm.Session); ff != nil && (ff.Busy() || len(ff.Queued()) > 0 || ff.Snapshot().PendingAsk != nil) {
			return
		}
	}
	if ff := e.Freeform(sw.Coordinator); ff != nil && ff.Busy() {
		return
	}
	if monitor == nil {
		return
	}
	last, err := e.cfg.Store.LastPostN(ctx, sw.ID)
	if err != nil {
		return
	}
	claimed, err := e.cfg.Store.ClaimMonitorWake(ctx, sw.ID, last)
	if err != nil || !claimed {
		return
	}
	msg := fmt.Sprintf("Board: every member of %q is quiet and the work may not be done. Read the board (board_read); if a piece is unfinished, post to whoever can get it moving and wake it with a mention; if the work is done, say so and wait.", sw.Name)
	dctx := WithActor(ctx, "swarm:"+sw.ID)
	go func(ctx context.Context, id domain.SessionID, msg string) {
		_ = e.sendSessionTurn(ctx, id, msg)
	}(dctx, monitor.Session, msg)
}

// swarmRetireOnClose takes a member off its swarm's roster when its session
// is closed by any hand: the person's, its coordinator's, an exhausted
// envelope. A removed member cannot be revived.
func (e *Engine) swarmRetireOnClose(ctx context.Context, id domain.SessionID) {
	m, ok, err := e.cfg.Store.MemberOfSession(ctx, id)
	if err != nil || !ok || !m.OnRoster() {
		return
	}
	if err := e.cfg.Store.RetireMember(ctx, m.Swarm, m.Name, time.Now()); err != nil {
		return
	}
	e.dropWorktree(m.Swarm, m.CopyPath)
}
