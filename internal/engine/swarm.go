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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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
				"name":      member,
				"brief":     str("The member's public brief, posted to the board: what it owns, what it must not touch, what done looks like, and how to report (say \"post @verifier [done] …\" when a verifier reads it)."),
				"backend":   str("The agent the member runs on; empty uses the workspace's configured swarm executor default, else yours. A verifier on a different model catches what one model misses."),
				"model":     str("The model the member runs on; empty uses the configured executor default, else that agent's default."),
				"copy":      map[string]any{"type": "boolean", "description": "Give the member its own working copy of the workspace (a git worktree) when it would collide with another."},
				"read_only": map[string]any{"type": "boolean", "description": "Restrict the member to read-only inspection (e.g. explorers, critics). Structurally enforced when the backend supports ReadOnlyEnforce; otherwise prompt-enforced with a warning."},
				"owns":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Exclusive file/glob patterns relative to the workdir that this member may edit (e.g. [\"internal/engine/swarm.go\", \"internal/ui/**\"]). Overlaps with other active non-read-only non-copy members are rejected at spawn time."},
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
				"Worker turns can last 30-90+ minutes: mentions from the coordinator steer mid-turn members immediately by default (injecting at the next step boundary without aborting an active tool when the backend supports soft steering, or interrupting the turn otherwise). "+
				"Pass queue: true (or interrupt: false) only for non-urgent FYIs that can wait until the member's current turn finishes. "+
				"Use swarm_member_stop to hard-abort a stuck or obsolete worker. "+
				"Workers do not message each other privately: the board is the whole team's talk, in order.",
			map[string]any{
				"text": str("The post. Name who it is for with @mentions in the words."),
				"queue": map[string]any{
					"type":        "boolean",
					"description": "When true, queue this post behind any mentioned mid-turn member's current turn instead of steering it immediately (default false — authority posts steer immediately because worker turns can last tens of minutes).",
				},
				"interrupt": map[string]any{
					"type":        "boolean",
					"description": "Defaults to true for coordinator/orchestrator/sentinel (steers mid-turn members immediately, using soft steering when supported or interrupting otherwise). Pass false to queue behind the current turn instead.",
				},
			}, "text"),
		swarmBoardReadTool(),
	}
}

func swarmBoardReadTool() agent.ToolDef {
	return mkTool(boardReadToolName,
		"Read your swarm's board: the ordered feed of posts, each with its sender, number, mentions and time. "+
			"Long posts are truncated by default with a marker; pass post=<N> to read one post in full or full=true to read all matching posts without per-post truncation.",
		map[string]any{
			"since": map[string]any{"type": "integer", "description": "Only posts numbered above this; empty reads the whole board."},
			"post":  map[string]any{"type": "integer", "description": "Read a single post #N in full without truncation (ignores since)."},
			"full":  map[string]any{"type": "boolean", "description": "When true, return matching posts in full (subject to a generous total response cap)."},
		})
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
		swarmBoardReadTool(),
	}
}

const swarmCoordinatorHint = `You coordinate a swarm: the person's /swarm turn is its task, and you split it into pieces that don't collide and hand each to a named member of your own. Name the swarm with swarm_start, then add each member with swarm_member_add — a public brief per member: what it owns, what it must not touch, what done looks like, and how to report. Call swarm_models to see which backends and models are available when picking a model for a member or verifier. Match active worker concurrency to the target backend's slot capacity (for local inference servers like skoll/puder, keep at most 3 active workers at once, and retire finished workers promptly instead of holding idle wave barriers). Add one @verifier for every two to four workers (a different model catches what one misses) and one @monitor, which gummi wakes if every member goes quiet before the work is done. You do none of the technical work yourself: members report on the board, you judge what comes back, steer with more posts (worker turns can last 30-90+ minutes, so your board_post @mentions steer mid-turn workers immediately by default — injecting at the next step boundary without aborting an active build/test when supported, or interrupting otherwise; pass queue: true / interrupt: false only for non-urgent FYIs, and call swarm_member_stop to hard-abort a stuck/obsolete worker), and report to the person in this thread. All members share your session's budget; you cannot raise it. Give a member its own copy of the workspace (swarm_member_add's copy) only when it would edit or build at the same time as another. When the work is done, post the result to the board and retire the members: swarm_member_remove is permanent, so a fresh worker takes a fallen piece's place instead. The person steers you here, never the board.`

const swarmReadOnlyHint = `READ-ONLY CONSTRAINT: You are assigned as a read-only member. Do NOT create, edit, delete, or rename any files in the workspace, and do NOT run commands that mutate repository state (note: this backend does not structurally enforce read-only mode, so you must honor this constraint strictly).`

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
		Name     string   `json:"name"`
		Brief    string   `json:"brief"`
		Backend  string   `json:"backend"`
		Model    string   `json:"model"`
		Copy     bool     `json:"copy"`
		ReadOnly bool     `json:"read_only"`
		Owns     []string `json:"owns"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return "", fmt.Errorf("arguments: %w", err)
	}
	name := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(a.Name), "@")))
	brief := strings.TrimSpace(a.Brief)
	owns := normalizeOwns(a.Owns)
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
	roster, rerr := e.cfg.Store.MembersOf(ctx, role.swarm.ID)
	if rerr != nil {
		return "", rerr
	}
	for _, m := range roster {
		if m.Name == name {
			return "", fmt.Errorf("@%s is already on the roster, and a name is never reused: add a fresh member under a fresh name", name)
		}
	}
	// Hard spawn-time exclusive file ownership check (DESIGN-teamwork-p1 §3.3).
	if !a.ReadOnly && len(owns) > 0 && !a.Copy {
		for _, m := range roster {
			if !m.OnRoster() || m.ReadOnly || m.CopyPath != "" || len(m.Owns) == 0 {
				continue
			}
			if pa, pb, ok := ownsOverlap(owns, m.Owns); ok {
				return "", fmt.Errorf("owns pattern %q overlaps @%s's %q; assign disjoint paths, set read_only: true, or set copy: true", pa, m.Name, pb)
			}
		}
	}
	var readOnlyNote string
	if a.ReadOnly {
		checkBackend := backend
		if checkBackend == "" {
			checkBackend, _ = e.SessionModel(agentSession)
		}
		if ag, aerr := e.sessionAgent(checkBackend); aerr == nil && !ag.Capabilities().ReadOnlyEnforce {
			readOnlyNote = fmt.Sprintf("; note: backend %s lacks ReadOnlyEnforce; read-only is prompt-enforced only", ag.Name())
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
	if err := e.cfg.Store.AddMember(ctx, domain.SwarmMember{
		Swarm:    role.swarm.ID,
		Name:     name,
		Session:  child.ID,
		CopyPath: copyPath,
		ReadOnly: a.ReadOnly,
		Owns:     owns,
		AddedAt:  e.now(),
	}); err != nil {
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
	from := domain.CoordinatorName
	if tw, twRole, ok, _ := e.teamworkOfSession(ctx, agentSession.ID); ok && tw.Swarm == role.swarm.ID && twRole != "" {
		from = twRole
	}
	if _, err := e.cfg.Store.AppendPost(ctx, domain.SwarmPost{
		Swarm: role.swarm.ID, From: from,
		Text: fmt.Sprintf("@%s your brief: %s", name, brief), Mentions: []string{name}, At: e.now(),
	}); err != nil {
		return "", fmt.Errorf("added @%s (%s) but could not post its brief: %w", name, child.ID, err)
	}
	e.send(Event{Session: child.ID, Stage: child.Stage, Kind: EventSessionCreated})
	where := "the workspace"
	if copyPath != "" {
		where = "its own copy of the workspace"
	}
	return fmt.Sprintf("added @%s as session %s, working in %s; its brief is on the board; you are woken when it ends a turn%s", name, child.ID, where, readOnlyNote), nil
}

const (
	nonGitCopyMaxFiles = 10000
	nonGitCopyMaxBytes = 512 << 20 // 512 MiB
)

func shouldSkipCopyEntry(rel string, isDir bool) bool {
	if isDir {
		switch filepath.Base(rel) {
		case ".git", ".gummi", "node_modules":
			return true
		}
	}
	return false
}

func copyFilePreserve(src, dst string, mode fs.FileMode) (int64, error) {
	if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
		return 0, err
	}
	in, err := os.Open(src)
	if err != nil {
		return 0, err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode.Perm())
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(out, in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return n, err
}

func copyDirFallback(src, dst string) error {
	_ = rmtree.RemoveAll(dst)
	if err := os.MkdirAll(dst, 0o750); err != nil {
		return err
	}
	var files int
	var totalBytes int64
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == src {
			return nil
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		if d.IsDir() {
			if shouldSkipCopyEntry(rel, true) {
				return filepath.SkipDir
			}
			return os.MkdirAll(filepath.Join(dst, rel), 0o750)
		}
		if d.Type()&fs.ModeSymlink != 0 || !d.Type().IsRegular() {
			return nil
		}
		files++
		if files > nonGitCopyMaxFiles {
			return fmt.Errorf("non-git workspace copy exceeded %d files", nonGitCopyMaxFiles)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if totalBytes+info.Size() > nonGitCopyMaxBytes {
			return fmt.Errorf("non-git workspace copy exceeded %d bytes", nonGitCopyMaxBytes)
		}
		n, err := copyFilePreserve(p, filepath.Join(dst, rel), info.Mode())
		if err != nil {
			return err
		}
		totalBytes += n
		return nil
	})
	if err != nil {
		_ = rmtree.RemoveAll(dst)
		return err
	}
	return nil
}

func (e *Engine) applyDirtyState(base, dst string) error {
	// 1. Tracked changes (staged + unstaged) relative to HEAD.
	diffCmd := e.gitCmd(base, "diff", "--binary", "HEAD")
	var diffOut, diffErr bytes.Buffer
	diffCmd.Stdout = &diffOut
	diffCmd.Stderr = &diffErr
	if err := diffCmd.Run(); err != nil {
		return fmt.Errorf("snapshotting dirty tracked changes: %w: %s", err, strings.TrimSpace(diffErr.String()))
	}
	if diffOut.Len() > 0 {
		applyCmd := e.gitCmd(dst, "apply", "--whitespace=nowarn", "-")
		applyCmd.Stdin = bytes.NewReader(diffOut.Bytes())
		if out, err := applyCmd.CombinedOutput(); err != nil {
			return fmt.Errorf("applying dirty tracked changes: %w: %s", err, strings.TrimSpace(string(out)))
		}
	}
	// 2. Untracked non-ignored files.
	lsCmd := e.gitCmd(base, "ls-files", "--others", "--exclude-standard", "-z")
	lsOut, err := lsCmd.Output()
	if err != nil {
		return fmt.Errorf("listing untracked files: %w", err)
	}
	for _, entry := range bytes.Split(lsOut, []byte{0}) {
		if len(entry) == 0 {
			continue
		}
		rel := string(entry)
		if rel == ".gummi" || strings.HasPrefix(rel, ".gummi"+string(filepath.Separator)) || strings.HasPrefix(rel, ".gummi/") {
			continue
		}
		srcPath := filepath.Join(base, filepath.FromSlash(rel))
		info, err := os.Lstat(srcPath)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return err
		}
		if info.Mode()&fs.ModeSymlink != 0 || !info.Mode().IsRegular() {
			continue
		}
		if _, err := copyFilePreserve(srcPath, filepath.Join(dst, filepath.FromSlash(rel)), info.Mode()); err != nil {
			return fmt.Errorf("copying untracked file %s: %w", rel, err)
		}
	}
	return nil
}

// swarmMemberCopy cuts a member's working copy: a detached git worktree under
// the workspace's .gummi/swarm/<swarm>/<name> (with dirty changes and
// untracked files snapshotted from the base without mutating it), cut from
// the base the member's coordinator works in — the workspace, or the
// teamwork's directory when the roster serves one (DESIGN §3y). When the base
// is not a git checkout (or has no commits yet), falls back to a safe
// directory copy skipping .git, .gummi, and node_modules.
func (e *Engine) swarmMemberCopy(sw domain.Swarm, name string, want bool) (string, error) {
	if !want {
		return "", nil
	}
	base := e.cfg.Workspace.Root
	if tw, ok, _ := e.cfg.Store.TeamworkBySwarm(context.Background(), sw.ID); ok && tw.Dir != "" {
		base = tw.Dir
	}
	path := gummidir.Path(e.cfg.Workspace.Root, "swarm", sw.ID, name)
	isGit := false
	if out, err := e.gitCmd(base, "rev-parse", "--is-inside-work-tree").Output(); err == nil && strings.TrimSpace(string(out)) == "true" {
		if err := e.gitCmd(base, "rev-parse", "--verify", "HEAD").Run(); err == nil {
			isGit = true
		}
	}
	if !isGit {
		if err := copyDirFallback(base, path); err != nil {
			return "", fmt.Errorf("copying workspace for @%s: %w", name, err)
		}
		return path, nil
	}
	cmd := e.gitCmd(base, "worktree", "add", "--detach", path, "HEAD")
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("cutting @%s's copy of the workspace: %w: %s", name, err, strings.TrimSpace(string(out)))
	}
	if err := e.applyDirtyState(base, path); err != nil {
		e.dropWorktree(sw.ID, path)
		return "", fmt.Errorf("copying dirty state for @%s: %w", name, err)
	}
	return path, nil
}

// dropWorktree removes a member's working copy, copy and record alike —
// what the member left in it that was never landed goes with it. Works for
// both git worktrees and non-git copy directories.
func (e *Engine) dropWorktree(swarm, path string) {
	if path == "" {
		return
	}
	base := e.cfg.Workspace.Root
	if tw, ok, _ := e.cfg.Store.TeamworkBySwarm(context.Background(), swarm); ok && tw.Dir != "" {
		base = tw.Dir
	}
	cmd := e.gitCmd(base, "worktree", "remove", "--force", path)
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
	stopped, err := e.stopSwarmMember(ctx, agentActor(agentSession.ID), agentSession.Name(), member)
	if err != nil {
		return "", err
	}
	if !stopped {
		return fmt.Sprintf("@%s (%s) is not mid-turn", name, member.Session), nil
	}
	return fmt.Sprintf("stopped the turn of @%s (%s); it stays on the roster and keeps what it wrote", name, member.Session), nil
}

func (e *Engine) stopSwarmMember(ctx context.Context, actor, actorName string, member domain.SwarmMember) (bool, error) {
	ff := e.Freeform(member.Session)
	if ff == nil || !ff.Busy() {
		return false, nil
	}
	if err := e.InterruptFreeform(ctx, member.Session); err != nil {
		return false, err
	}
	e.noteChild(member.Session, "its turn was stopped by "+actorName)
	if actor != "" {
		if id := domain.SessionID(strings.TrimPrefix(actor, "agent:")); id != "" && strings.HasPrefix(actor, "agent:") {
			e.agentNote(id, fmt.Sprintf("stopped @%s's turn (%s)", member.Name, member.Session))
		}
	}
	return true, nil
}

// resolveSwarmForControl resolves the swarm managed by (or associated with)
// sessionID for UI control actions (StopSwarmMember / RetireSwarmMember).
func (e *Engine) resolveSwarmForControl(ctx context.Context, sessionID domain.SessionID) (domain.Swarm, error) {
	if sw, ok, err := e.cfg.Store.SwarmOf(ctx, sessionID); err != nil {
		return domain.Swarm{}, err
	} else if ok {
		return sw, nil
	}
	if tw, _, ok, err := e.teamworkOfSession(ctx, sessionID); err != nil {
		return domain.Swarm{}, err
	} else if ok && tw.Swarm != "" {
		return e.cfg.Store.SwarmByID(ctx, tw.Swarm)
	}
	if m, ok, err := e.cfg.Store.MemberOfSession(ctx, sessionID); err != nil {
		return domain.Swarm{}, err
	} else if ok {
		return e.cfg.Store.SwarmByID(ctx, m.Swarm)
	}
	return domain.Swarm{}, fmt.Errorf("%s does not belong to a swarm", sessionID)
}

// StopSwarmMember interrupts the in-flight turn of memberName in the swarm
// associated with sessionID without retiring it from the roster.
func (e *Engine) StopSwarmMember(ctx context.Context, sessionID domain.SessionID, memberName string) error {
	sw, err := e.resolveSwarmForControl(ctx, sessionID)
	if err != nil {
		return err
	}
	name, member, err := e.swarmMemberArg(ctx, swarmRole{coordinator: true, swarm: sw}, mustJSONName(memberName))
	if err != nil {
		return err
	}
	_ = name
	actorName := "the user"
	if act := actorOf(ctx); act != "" {
		actorName = act
	}
	_, err = e.stopSwarmMember(ctx, actorOf(ctx), actorName, member)
	return err
}

// RetireSwarmMember permanently retires memberName from the swarm associated
// with sessionID, closing its session and deleting its working copy. A member
// that is mid-turn is refused until its turn stops.
func (e *Engine) RetireSwarmMember(ctx context.Context, sessionID domain.SessionID, memberName string) error {
	sw, err := e.resolveSwarmForControl(ctx, sessionID)
	if err != nil {
		return err
	}
	_, member, err := e.swarmMemberArg(ctx, swarmRole{coordinator: true, swarm: sw}, mustJSONName(memberName))
	if err != nil {
		return err
	}
	actor := actorOf(ctx)
	if actor == "" {
		actor = "user"
	}
	return e.retireSwarmMember(ctx, actor, sw, member)
}

func mustJSONName(name string) json.RawMessage {
	b, _ := json.Marshal(struct {
		Name string `json:"name"`
	}{Name: name})
	return b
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
	if err := e.retireSwarmMember(ctx, agentActor(agentSession.ID), role.swarm, member); err != nil {
		return "", err
	}
	e.agentNote(agentSession.ID, fmt.Sprintf("removed @%s of the swarm %s (%s) — a removed member cannot come back", name, role.swarm.Name, member.Session))
	return fmt.Sprintf("removed @%s (%s) for good; the roster carries the retired name and a new member takes a new one", name, member.Session), nil
}

func (e *Engine) retireSwarmMember(ctx context.Context, actor string, sw domain.Swarm, member domain.SwarmMember) error {
	if ff := e.Freeform(member.Session); ff != nil && ff.Busy() {
		return fmt.Errorf("@%s is mid-turn: have it land its changes first (or call swarm_member_stop to interrupt it), then remove it", member.Name)
	}
	f, err := e.cfg.Store.GetSession(ctx, member.Session)
	if err != nil {
		return err
	}
	if f.Stage != domain.StageDone {
		if _, err := e.CloseSession(ctx, member.Session, actor); err != nil {
			return err
		}
	}
	// The close above retires the roster row and drops the copy; these two
	// are for a member the person closed earlier, and are no-ops otherwise.
	if err := e.cfg.Store.RetireMember(ctx, sw.ID, member.Name, e.now()); err != nil {
		return err
	}
	e.dropWorktree(sw.ID, member.CopyPath)
	return nil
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
	if tw, twRole, ok, err := e.teamworkOfSession(ctx, f.ID); err != nil {
		return true, err
	} else if ok {
		sess, err := ff.ensureConversation(ctx)
		if err != nil {
			return true, err
		}
		msg := fmt.Sprintf("this session is already the %s of a teamwork — /swarm cannot start a separate swarm here.", twRole)
		if tw.Project != "" {
			msg = fmt.Sprintf("this session is already the %s of teamwork %q — /swarm cannot start a separate swarm here.", twRole, tw.Project)
		}
		sess.appendToolDone("gummi /swarm", false, msg)
		e.persist(sess)
		e.send(Event{Session: ff.id, Stage: f.Stage, Kind: EventUpdated})
		return true, nil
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
// teamwork's Sentinel "sentinel", its orchestrator "orchestrator" (and any
// future teamwork role such as Success Auditor); a plain swarm's coordinator
// "coordinator"; a member its @name. ok is false for a session with no board
// to post on.
func (e *Engine) boardOf(ctx context.Context, f domain.Session) (domain.Swarm, string, bool, error) {
	if tw, role, ok, err := e.teamworkOfSession(ctx, f.ID); err != nil {
		return domain.Swarm{}, "", false, err
	} else if ok && tw.Swarm != "" {
		sw, err := e.cfg.Store.SwarmByID(ctx, tw.Swarm)
		if err != nil {
			return domain.Swarm{}, "", false, err
		}
		return sw, role, true, nil
	}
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
	return domain.Swarm{}, "", false, nil
}

// boardPostOnText appends a post to the board named, and wakes each member
// the post mentions. For authority roles (coordinator, orchestrator,
// Sentinel), mentions of mid-turn targets steer immediately by default
// (injecting at the next step boundary when the backend supports soft
// steering, or interrupting otherwise) unless the caller opts out with
// queue: true or interrupt: false. Peer worker mentions always queue behind
// an in-flight turn. A member waiting on the person stays asleep — the
// person's say comes first — and the poster hears so.
func (e *Engine) boardPostOnText(ctx context.Context, f domain.Session, sw domain.Swarm, from string, args json.RawMessage) (string, error) {
	var a struct {
		Text      string `json:"text"`
		Interrupt *bool  `json:"interrupt"`
		Queue     bool   `json:"queue"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return "", fmt.Errorf("arguments: %w", err)
	}
	text := strings.TrimSpace(a.Text)
	if text == "" {
		return "", errors.New("a board post carries words")
	}
	canSteer := from == domain.CoordinatorName || from == domain.OrchestratorName || from == domain.SentinelName
	steer := false
	if canSteer {
		steer = !a.Queue && (a.Interrupt == nil || *a.Interrupt)
	}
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
	res := e.wakeMentions(ctx, sw, n, f.ID, from, text, roleTargets, steer)
	var parts []string
	if len(res.woken) > 0 {
		parts = append(parts, "woke "+strings.Join(res.woken, ", "))
	}
	if len(res.steered) > 0 {
		parts = append(parts, "steered "+strings.Join(res.steered, ", ")+" (mid-turn)")
	}
	if len(res.interrupted) > 0 {
		parts = append(parts, "interrupted and steered "+strings.Join(res.interrupted, ", "))
	}
	if len(res.queued) > 0 {
		if canSteer {
			parts = append(parts, "queued for "+strings.Join(res.queued, ", ")+" (mid-turn; omit queue/interrupt: false to steer immediately)")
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
		if tw.SuccessAuditor != "" {
			roleByWord[domain.SuccessAuditorName] = boardTarget{name: domain.SuccessAuditorName, session: tw.SuccessAuditor}
		}
	}
	var out []boardTarget
	seen := map[domain.SessionID]bool{}
	for _, tok := range strings.Fields(text) {
		tok = strings.Trim(tok, ".,;:!?()\"'`[]")
		if !strings.HasPrefix(tok, "@") {
			continue
		}
		word := strings.ToLower(strings.TrimPrefix(tok, "@"))
		t, ok := roleByWord[word]
		if !ok || t.session == "" || seen[t.session] {
			continue
		}
		// Never self-wake: a teamwork orchestrator posts as "orchestrator" (or
		// legacy "coordinator") on its own swarm, so skip both from it.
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
	steered     []string
	interrupted []string
	queued      []string
	held        []string
}

// wakeMentions delivers a post to each member or role it names: the post
// becomes that session's next turn, queued behind one in flight unless
// steer is true (in which case a busy target is soft-steered mid-turn when
// supported, or interrupted so it picks up the post next). A session with a
// question open for the person is held, not woken — the post is on the
// board for it to read on its next wake.
func (e *Engine) wakeMentions(ctx context.Context, sw domain.Swarm, n int, fromID domain.SessionID, from, text string, roleTargets []boardTarget, steer bool) wakeResult {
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
		case busy && steer:
			if ff.CanSoftSteer() {
				res.steered = append(res.steered, "@"+t.name)
			} else {
				res.interrupted = append(res.interrupted, "@"+t.name)
			}
		case busy:
			res.queued = append(res.queued, "@"+t.name)
		default:
			res.woken = append(res.woken, "@"+t.name)
		}
		// off the pump and past the tool call: a delivery opens a sleeping
		// member's backend, too slow to hold the tool call, and carries its
		// own actor so the member's thread shows where the line came from
		dctx := WithActor(ctx, "swarm:"+sw.ID)
		go func(ctx context.Context, id domain.SessionID, msg string, doSteer bool) {
			_ = e.steerSessionTurn(ctx, id, msg, doSteer)
		}(dctx, t.session, msg, steer)
	}
	return res
}

const (
	boardReadDefaultPostRunes = 1600
	boardReadFullCapRunes     = 40000
)

func formatBoardPost(p domain.SwarmPost, limit int) string {
	text := strings.TrimSpace(p.Text)
	if limit > 0 {
		if r := []rune(text); len(r) > limit {
			return fmt.Sprintf("#%d %s → %s: %s… [truncated — call board_read(post=%d) for full text]",
				p.N, p.From, mentionWords(p.Mentions), string(r[:limit]), p.N)
		}
	}
	return fmt.Sprintf("#%d %s → %s: %s", p.N, p.From, mentionWords(p.Mentions), text)
}

// boardReadOnText answers the board's feed from a post on, a single post #N
// in full, or all matching posts in full up to a generous total response cap.
func (e *Engine) boardReadOnText(ctx context.Context, sw domain.Swarm, args json.RawMessage) (string, error) {
	var a struct {
		Since int  `json:"since"`
		Post  int  `json:"post"`
		Full  bool `json:"full"`
	}
	_ = json.Unmarshal(args, &a)
	if a.Post > 0 {
		posts, err := e.cfg.Store.PostsSince(ctx, sw.ID, a.Post-1)
		if err != nil {
			return "", err
		}
		for _, p := range posts {
			if p.N == a.Post {
				return formatBoardPost(p, 0), nil
			}
		}
		return fmt.Sprintf("post #%d not found on this board", a.Post), nil
	}
	posts, err := e.cfg.Store.PostsSince(ctx, sw.ID, a.Since)
	if err != nil {
		return "", err
	}
	if len(posts) == 0 {
		return "the board is empty: no post since #" + fmt.Sprint(a.Since), nil
	}
	var b strings.Builder
	totalRunes := 0
	for i, p := range posts {
		limit := boardReadDefaultPostRunes
		if a.Full {
			limit = 0
		}
		line := formatBoardPost(p, limit)
		lineRunes := len([]rune(line))
		if a.Full && totalRunes+lineRunes > boardReadFullCapRunes {
			if i == 0 {
				line = formatBoardPost(p, boardReadFullCapRunes)
				b.WriteString(line)
				break
			}
			lastN := posts[i-1].N
			fmt.Fprintf(&b, "[truncated — total response cap reached at #%d; call board_read(since=%d, full=true) or board_read(post=N) for remaining posts]\n", lastN, lastN)
			break
		}
		b.WriteString(line)
		b.WriteByte('\n')
		totalRunes += lineRunes + 1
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

// gitDirtyPaths returns the normalized workspace-relative paths reported by
// `git status --porcelain -uall` in dir. ok is false when dir is not a git
// checkout or git fails.
func gitDirtyPaths(dir string) (map[string]struct{}, bool) {
	if dir == "" {
		return nil, false
	}
	cmd := exec.CommandContext(context.Background(), "git", "-C", dir, "status", "--porcelain", "-uall")
	out, err := cmd.Output()
	if err != nil {
		return nil, false
	}
	return parsePorcelainPaths(string(out)), true
}

func parsePorcelainPaths(out string) map[string]struct{} {
	paths := make(map[string]struct{})
	for _, line := range strings.Split(out, "\n") {
		if len(line) < 4 {
			continue
		}
		rest := line[3:]
		if idx := strings.Index(rest, " -> "); idx >= 0 {
			rest = rest[idx+4:]
		}
		rest = strings.Trim(rest, `"`)
		p := normalizeRelPath(rest)
		if p == "" {
			continue
		}
		paths[p] = struct{}{}
	}
	return paths
}

// auditSwarmMemberOwns performs the advisory post-turn diff audit
// (DESIGN-teamwork-p1 §3.3): any newly dirty file outside the member's Owns
// patterns triggers an advisory warning post on the swarm board naming
// @orchestrator (for teamwork) or @coordinator, plus @<member>.
func (e *Engine) auditSwarmMemberOwns(ctx context.Context, id domain.SessionID, preDirty map[string]struct{}) {
	if preDirty == nil || e.cfg.Store == nil {
		return
	}
	m, ok, err := e.cfg.Store.MemberOfSession(ctx, id)
	if err != nil || !ok || !m.OnRoster() || m.ReadOnly || len(m.Owns) == 0 {
		return
	}
	dir := m.CopyPath
	if dir == "" {
		if f, ferr := e.cfg.Store.GetSession(ctx, id); ferr == nil {
			if wd, lerr := e.locate(ctx, f); lerr == nil {
				dir = wd
			}
		}
	}
	if dir == "" {
		dir = e.cfg.Workspace.Root
	}
	postDirty, ok := gitDirtyPaths(dir)
	if !ok {
		return
	}
	var outside []string
	for p := range postDirty {
		if _, existed := preDirty[p]; existed {
			continue
		}
		if p == ".gummi" || strings.HasPrefix(p, ".gummi/") {
			continue
		}
		if !matchesOwns(p, m.Owns) {
			outside = append(outside, p)
		}
	}
	if len(outside) == 0 {
		return
	}
	slices.Sort(outside)
	target := domain.CoordinatorName
	if _, isTW, _ := e.cfg.Store.TeamworkBySwarm(ctx, m.Swarm); isTW {
		target = domain.OrchestratorName
	}
	text := fmt.Sprintf("@%s @%s advisory: post-turn diff audit found modified/created file(s) outside @%s's owns (%s): %s",
		target, m.Name, m.Name, strings.Join(m.Owns, ", "), strings.Join(outside, ", "))
	_, _ = e.cfg.Store.AppendPost(ctx, domain.SwarmPost{
		Swarm:    m.Swarm,
		From:     "gummi",
		Text:     text,
		Mentions: []string{target, m.Name},
		At:       e.now(),
	})
	e.send(Event{Session: id, Stage: domain.StageOpen, Kind: EventUpdated})
}
