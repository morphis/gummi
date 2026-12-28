package engine

// A teamwork (DESIGN §3y) is a swarm with a scoping gate, a milestone
// ledger and a dedicated project directory. Sentinel — the session the
// person talked to — runs it: the interview, the ledger tools, the person's
// gates, the report. The Project Orchestrator, a child Sentinel starts on
// approval, is the one child that starts sessions: it staffs the roster
// (a swarm whose coordinator it is), delegates on the board, and hands off
// to a fresh successor between milestones. The ledger is rows the
// coordinator maintains with tools; the engine never advances a stage, and
// a milestone's gate is the person's decision.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/atomicfile"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/gummidir"
	"github.com/morphis/gummi/internal/sessionmint"
	"github.com/morphis/gummi/internal/state"
)

const (
	teamworkBeginToolName      = "teamwork_begin"
	teamworkBriefDraftToolName = "teamwork_brief_draft"
	teamworkPlanSetToolName    = "teamwork_plan_set"
	teamworkMilestoneToolName  = "teamwork_milestone_update"
	teamworkReadToolName       = "teamwork_read"
	teamworkHandoffToolName    = "teamwork_handoff"
	teamworkAuditStartToolName = "teamwork_audit_start"
	teamworkFinishToolName     = "teamwork_finish"
)

// teamworkToolsOf reports the tools a session carries for the teamwork it
// runs, orchestrates, or audits: Sentinel's ledger set, the orchestrator's
// plan reader, or the success auditor's board & plan tools — and the hint
// that goes with them. ok is false for a session with no teamwork role.
func (e *Engine) teamworkToolsOf(ctx context.Context, f domain.Session) (tools []agent.ToolDef, hint string, ok bool) {
	_, isSentinel, err := e.cfg.Store.TeamworkOf(ctx, f.ID)
	if err != nil {
		return nil, "", false
	}
	if isSentinel {
		return teamworkSentinelTools(), teamworkSentinelHint, true
	}
	if orchestrating, ok, err := e.cfg.Store.TeamworkByOrchestrator(ctx, f.ID); err != nil {
		return nil, "", false
	} else if ok {
		brief := ""
		if orchestrating.Swarm != "" {
			brief = teamworkBriefOf(orchestrating)
		}
		return []agent.ToolDef{teamworkReadTool(), teamworkHandoffTool()}, fmt.Sprintf(teamworkOrchestratorHint, orchestrating.Project, brief, orchestrating.Integrity), true
	}
	if auditing, ok, err := e.cfg.Store.TeamworkBySuccessAuditor(ctx, f.ID); err != nil {
		return nil, "", false
	} else if ok {
		return teamworkSuccessAuditorTools(), fmt.Sprintf(teamworkSuccessAuditorHint, auditing.Project, auditing.Integrity), true
	}
	return nil, "", false
}

// orchestratorSwarmTools returns coordinatorSwarmTools adapted for a
// teamwork's Project Orchestrator: omits swarm_start (the swarm is already
// named after the teamwork project) and replaces board_post with the
// teamwork-aware description mentioning @sentinel and @orchestrator.
func orchestratorSwarmTools() []agent.ToolDef {
	src := coordinatorSwarmTools()
	out := make([]agent.ToolDef, 0, len(src))
	for _, t := range src {
		if t.Name == swarmStartToolName {
			continue
		}
		if t.Name == boardPostToolName {
			out = append(out, boardPostTool())
			continue
		}
		out = append(out, t)
	}
	return out
}

// teamworkSuccessAuditorTools are the tools a teamwork's Success Auditor
// carries: the plan/brief reader and the shared board.
func teamworkSuccessAuditorTools() []agent.ToolDef {
	return []agent.ToolDef{
		teamworkReadTool(),
		boardPostTool(),
		boardReadTool(),
	}
}

// teamworkBriefPath returns the gitignored path under .gummi/teamwork/<project>/
// where the approved brief is persisted on disk.
func (e *Engine) teamworkBriefPath(project string) string {
	if e.cfg.Workspace.Root == "" || project == "" {
		return ""
	}
	return gummidir.Path(e.cfg.Workspace.Root, "teamwork", project, "BRIEF.md")
}

// teamworkBriefDraftPath returns the gitignored path under .gummi/teamwork/
// where Sentinel iterates on a draft brief during Scoping, before teamwork_begin.
func (e *Engine) teamworkBriefDraftPath(sentinelID domain.SessionID) string {
	if e.cfg.Workspace.Root == "" || sentinelID == "" {
		return ""
	}
	return gummidir.Path(e.cfg.Workspace.Root, "teamwork", fmt.Sprintf("draft-%s.md", sentinelID))
}

// teamworkBriefOf tells the orchestrator where the approved brief lives:
// both on disk (BRIEF.md) and as the first post on the board.
func teamworkBriefOf(tw domain.Teamwork) string {
	return "on the board (board_read) and in BRIEF.md (path shown by teamwork_read)"
}

func teamworkSentinelTools() []agent.ToolDef {
	return []agent.ToolDef{
		mkTool(teamworkBeginToolName,
			"Begin the teamwork you scoped, once the person has approved the prompt artifact: creates "+
				".gummi/teamwork/<project> (or targets an existing workspace directory via dir), writes BRIEF.md, "+
				"starts the Project Orchestrator with the approved brief, and the team executes. "+
				"Never begin without the person's yes.",
			map[string]any{
				"project":   str("The project's name, lowercase-dashed: default directory is .gummi/teamwork/<project>."),
				"dir":       str("Optional working directory inside the workspace (e.g. \".\" or \"git/myrepo\") for refactors/migrations in an existing checkout; empty uses .gummi/teamwork/<project>."),
				"brief":     str("The approved brief, as the orchestrator is to execute it: the goal, the requirements and their verifications, the acceptance criteria."),
				"integrity": str("The interview's integrity mode: development (the default), demo or benchmark. The verification briefs carry what it forbids."),
				"backend":   str("The agent the Project Orchestrator runs on; empty uses the workspace's configured swarm orchestrator default, else the workspace default."),
				"model":     str("The model the Project Orchestrator runs on; empty uses the configured orchestrator default, else that agent's default."),
			}, "project", "brief"),
		mkTool(teamworkPlanSetToolName,
			"Set the teamwork's milestone ledger — the plan artifact: one row per milestone in order, each with what it delivers and the gate that decides it is done (what you will put to the person). Replaces the ledger.",
			map[string]any{
				"milestones": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"title": str("The milestone, one line."),
							"gate":  str("What decides it is done: the check the person reviews at the gate."),
						},
						"required": []string{"title"},
					},
					"description": "The milestones, in order.",
				},
			}, "milestones"),
		mkTool(teamworkMilestoneToolName,
			"Move one milestone of the teamwork's ledger: its state (pending, active, gated, done) and a note on where it stands. A milestone going gated is the person's decision next, not yours to pass.",
			map[string]any{
				"n":     map[string]any{"type": "integer", "description": "The milestone's number, 1 up in plan order."},
				"state": str("pending, active, gated or done."),
				"notes": str("Where it stands — the progress artifact's line."),
			}, "n", "state"),
		mkTool(teamworkBriefDraftToolName,
			"Write or update the reviewable draft brief artifact under .gummi/teamwork/ while Scoping, before teamwork_begin. "+
				"Use this to iterate on the goal, requirements, independent verifications, and acceptance criteria with the person; there is no board yet during Scoping.",
			map[string]any{
				"brief":     str("The full draft brief markdown: goal, requirements and their independent verifications, acceptance criteria."),
				"project":   str("Optional tentative project slug (lowercase-dashed)."),
				"dir":       str("Optional tentative working directory inside the workspace."),
				"integrity": str("Optional integrity mode: development, demo or benchmark."),
			}, "brief"),
		teamworkAuditStartTool(),
		teamworkReadTool(),
		teamworkFinishTool(),
		swarmModelsTool(),
		boardPostTool(),
		boardReadTool(),
	}
}

func teamworkAuditStartTool() agent.ToolDef {
	return mkTool(teamworkAuditStartToolName,
		"Spawn the teamwork's independent Success Auditor session to run a full end-to-end verification pass against the approved brief and integrity mode. "+
			"Records the auditor on the teamwork so it works in the project directory, reads/posts on the board as @success-auditor, and is tracked through teamwork_finish.",
		map[string]any{
			"brief":   str("Optional additional focus or checklist instructions for the Success Auditor."),
			"backend": str("The agent the Success Auditor runs on; empty uses the workspace default. Prefer a different backend/model from the orchestrator/workers."),
			"model":   str("The model the Success Auditor runs on; empty uses that agent's default."),
		})
}

func teamworkFinishTool() agent.ToolDef {
	return mkTool(teamworkFinishToolName,
		"Mark the teamwork done once the Success Auditor has verified the work end-to-end and the team is retired: transitions phase to done and optionally posts a closing summary on the board.",
		map[string]any{
			"summary": str("Optional closing summary posted to the board as Sentinel."),
		})
}

func teamworkReadTool() agent.ToolDef {
	return mkTool(teamworkReadToolName,
		"Read the teamwork you serve: its phase, integrity mode, project directory, and the milestone ledger in plan order.",
		map[string]any{})
}

func teamworkHandoffTool() agent.ToolDef {
	return mkTool(teamworkHandoffToolName,
		"Hand off your Project Orchestrator conversation to a fresh successor between milestones so your context never degrades. "+
			"When your current turn ends, gummi clears your conversation, restarts your backend, and delivers your handoff brief as the fresh session's first turn.",
		map[string]any{
			"handoff": str("Concise handoff brief for your fresh successor: completed milestones, key decisions, current workspace state, active/retired roster members, and the exact next milestone to execute."),
		}, "handoff")
}

func boardPostTool() agent.ToolDef {
	return mkTool(boardPostToolName,
		"Post to the teamwork's board, where Sentinel, the orchestrator and every member read: assignments, questions, diff summaries, test results. "+
			"Address who the post is for with @name, a numbered pool's @prefix, @sentinel, @orchestrator, or @all; a mention wakes a waiting member at no cost until then. "+
			"A mention of a mid-turn session queues behind its current turn unless interrupt is true. "+
			"Workers do not message each other privately: the board is the whole team's talk, in order.",
		map[string]any{
			"text": str("The post. Name who it is for with @mentions in the words."),
			"interrupt": map[string]any{
				"type":        "boolean",
				"description": "When true, interrupt any mentioned session that is mid-turn so it stops its current turn and picks up this post immediately instead of waiting for its turn to finish.",
			},
		}, "text")
}

func boardReadTool() agent.ToolDef {
	return swarmBoardReadTool()
}

const teamworkSentinelHint = `You are Sentinel of a teamwork: the person's /teamwork turn is its goal, and nothing is built until they approve the plan. Interview them — scope and objectives, the requirements, an independent verification per requirement, the acceptance criteria, the project's name (and whether it targets an existing directory in the workspace or a new .gummi/teamwork/<project> directory), and the integrity mode (development unless they say otherwise) — then draft the reviewable brief artifact with teamwork_brief_draft (there is no board yet during Scoping — do not call board_post before teamwork_begin). Iterate on the draft until it is ready, put it to the person as a question, and begin ONLY on their yes, with teamwork_begin: it prepares the project directory, writes BRIEF.md, starts the Project Orchestrator with the approved brief, and the team executes. Set the ledger with teamwork_plan_set as the plan is approved, move its milestones with teamwork_milestone_update, and hold the gates: when a milestone's verification is reported, its result goes to the person as a question — they say whether the next milestone starts. You do none of the technical work: the orchestrator delegates, the members build, the board is where they talk. The orchestrator and all team members share your session's budget; you cannot raise it. Before wrapping up, spawn an independent Success Auditor with teamwork_audit_start (preferably on a different backend/model from swarm_models) to run a full end-to-end verification pass against the approved brief and integrity mode. Once the Success Auditor confirms everything passes on the board, retire the team through the orchestrator, call teamwork_finish, and report the final result to the person here.`

const teamworkSuccessAuditorHint = `You are the independent Success Auditor of the teamwork %q. Your job is to run a thorough end-to-end verification pass against the approved brief (teamwork_read shows its path) and integrity mode %q. Do not make feature changes unless explicitly asked; focus on verifying real command outputs, tests, edge cases, and acceptance criteria. Report your verdict and evidence to Sentinel on the board (@sentinel wakes Sentinel). You share Sentinel's session budget; you cannot raise it.`

const teamworkOrchestratorHint = `You are the Project Orchestrator of the teamwork %q. The approved brief: %s Read the plan (teamwork_read) and run its milestones in order: staff each milestone's members with swarm_member_add (call swarm_models to inspect available backends and models) — Explorers read-only, Workers on tracks that never share a file, and independent verifiers spawned only after the implementing worker reports DONE (so verifiers do not loop waiting). Match active worker concurrency to the target backend's slot capacity (for local inference servers like skoll/puder, keep at most 3 active workers at once, and retire finished workers promptly instead of holding idle wave barriers). Match verification roles to the milestone: a Critic for independent code review (correctness, completeness, robustness, style), a Challenger for adversarial edge-case and failure-path tests, and an Auditor to verify real command output against the integrity mode %q (what it forbids is the briefs' law). Delegate on the board: when a mid-turn worker needs an urgent redirect, course correction, or stand-down, pass interrupt: true on board_post (or call swarm_member_stop to halt a stuck/obsolete worker before removing or redirecting it). Between milestones, call teamwork_handoff with a concise handoff brief before the next milestone begins, so your context never degrades. You and all members share Sentinel's session budget; you cannot raise it. You do not talk to the person: report to Sentinel on the board (@sentinel wakes Sentinel). When a worker asks a question, answer anything within the approved plan yourself with session_answer; only escalate out-of-scope or policy decisions up to Sentinel with session_escalate.`

// isTeamworkTool reports whether name is one of a teamwork's tools.
func isTeamworkTool(name string) bool {
	switch name {
	case teamworkBeginToolName, teamworkBriefDraftToolName, teamworkPlanSetToolName, teamworkMilestoneToolName, teamworkReadToolName, teamworkHandoffToolName, teamworkAuditStartToolName, teamworkFinishToolName:
		return true
	}
	return false
}

// teamworkOfSession reads what a session is to a teamwork: Sentinel, the
// orchestrator, the success auditor, or nothing.
func (e *Engine) teamworkOfSession(ctx context.Context, id domain.SessionID) (domain.Teamwork, string, bool, error) {
	if tw, ok, err := e.cfg.Store.TeamworkOf(ctx, id); err != nil {
		return domain.Teamwork{}, "", false, err
	} else if ok {
		return tw, domain.SentinelName, true, nil
	}
	if tw, ok, err := e.cfg.Store.TeamworkByOrchestrator(ctx, id); err != nil {
		return domain.Teamwork{}, "", false, err
	} else if ok {
		return tw, domain.OrchestratorName, true, nil
	}
	if tw, ok, err := e.cfg.Store.TeamworkBySuccessAuditor(ctx, id); err != nil {
		return domain.Teamwork{}, "", false, err
	} else if ok {
		return tw, domain.SuccessAuditorName, true, nil
	}
	return domain.Teamwork{}, "", false, nil
}

// handleTeamworkTool serves a teamwork's tools.
func (e *Engine) handleTeamworkTool(s *Conversation, tc *agent.ToolCall) {
	f := s.Session
	ctx := WithActor(context.Background(), agentActor(f.ID))
	if fresh, err := e.cfg.Store.GetSession(ctx, f.ID); err == nil {
		f = fresh
	}
	var out string
	var err error
	switch tc.Name {
	case teamworkBeginToolName:
		out, err = e.teamworkBeginText(ctx, f, tc.Args)
	case teamworkBriefDraftToolName:
		out, err = e.teamworkBriefDraftText(ctx, f, tc.Args)
	case teamworkPlanSetToolName:
		out, err = e.teamworkPlanSetText(ctx, f, tc.Args)
	case teamworkMilestoneToolName:
		out, err = e.teamworkMilestoneText(ctx, f, tc.Args)
	case teamworkReadToolName:
		out, err = e.teamworkReadText(ctx, f)
	case teamworkHandoffToolName:
		out, err = e.teamworkHandoffText(ctx, f, tc.Args)
	case teamworkAuditStartToolName:
		out, err = e.teamworkAuditStartText(ctx, f, tc.Args)
	case teamworkFinishToolName:
		out, err = e.teamworkFinishText(ctx, f, tc.Args)
	default:
		err = fmt.Errorf("unknown teamwork tool %q", tc.Name)
	}
	if err != nil {
		out = "error: " + err.Error()
	}
	e.resolveNow(s, tc.ID, out)
}

// teamworkBriefDraftText writes or updates the reviewable draft brief artifact
// during Scoping, before teamwork_begin creates the board and orchestrator.
func (e *Engine) teamworkBriefDraftText(ctx context.Context, sentinel domain.Session, args json.RawMessage) (string, error) {
	tw, ok, err := e.cfg.Store.TeamworkOf(ctx, sentinel.ID)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", errors.New("teamwork_brief_draft serves the teamwork you run as Sentinel; this session runs none")
	}
	if tw.Phase != domain.PhaseScoping {
		return "", fmt.Errorf("the teamwork is already %s; the approved brief is frozen in BRIEF.md", tw.Phase)
	}
	var a struct {
		Brief     string `json:"brief"`
		Project   string `json:"project"`
		Dir       string `json:"dir"`
		Integrity string `json:"integrity"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return "", fmt.Errorf("arguments: %w", err)
	}
	brief := strings.TrimSpace(a.Brief)
	if brief == "" {
		return "", errors.New("brief cannot be empty")
	}
	integrity := strings.TrimSpace(a.Integrity)
	if integrity != "" && !domain.ValidIntegrity(integrity) {
		return "", fmt.Errorf("%q is no integrity mode: development, demo or benchmark", integrity)
	}
	draftPath := e.teamworkBriefDraftPath(sentinel.ID)
	if draftPath == "" {
		return "", errors.New("this workspace has no directory")
	}
	if err := os.MkdirAll(filepath.Dir(draftPath), 0o750); err != nil {
		return "", fmt.Errorf("making %s: %w", filepath.Dir(draftPath), err)
	}
	var doc strings.Builder
	doc.WriteString("# Draft Brief\n\n")
	if p := strings.TrimSpace(a.Project); p != "" {
		fmt.Fprintf(&doc, "- **Project:** %s\n", p)
	}
	if d := strings.TrimSpace(a.Dir); d != "" {
		fmt.Fprintf(&doc, "- **Directory:** %s\n", d)
	}
	if integrity != "" {
		fmt.Fprintf(&doc, "- **Integrity:** %s\n", integrity)
	}
	doc.WriteString("\n## Proposed Brief\n\n")
	doc.WriteString(brief)
	doc.WriteByte('\n')
	if err := atomicfile.Write(draftPath, []byte(doc.String()), 0o640); err != nil {
		return "", fmt.Errorf("writing %s: %w", draftPath, err)
	}
	return fmt.Sprintf("draft brief written to %s — review it with the person and call teamwork_begin only on their approval", draftPath), nil
}

// teamworkBeginText begins the teamwork Sentinel scoped: the person has
// approved the prompt artifact, so the directory is made, the Project
// Orchestrator is started with the approved brief, and the roster — a swarm
// whose coordinator the orchestrator is — waits for its members.
func (e *Engine) teamworkBeginText(ctx context.Context, sentinel domain.Session, args json.RawMessage) (string, error) {
	tw, ok, err := e.cfg.Store.TeamworkOf(ctx, sentinel.ID)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", errors.New("teamwork_begin serves the teamwork you run as Sentinel; this session runs none")
	}
	if tw.Phase != domain.PhaseScoping {
		return "", fmt.Errorf("the teamwork is already %s", tw.Phase)
	}
	if sentinel.Stage == domain.StageDone {
		return "", errors.New("this agent is closed")
	}
	var a struct {
		Project   string `json:"project"`
		Dir       string `json:"dir"`
		Brief     string `json:"brief"`
		Integrity string `json:"integrity"`
		Backend   string `json:"backend"`
		Model     string `json:"model"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return "", fmt.Errorf("arguments: %w", err)
	}
	slug, err := domain.Slugify(strings.TrimSpace(a.Project))
	if err != nil {
		return "", fmt.Errorf("the project's name: %w", err)
	}
	brief := strings.TrimSpace(a.Brief)
	if brief == "" {
		return "", errors.New("the orchestrator starts with the approved brief")
	}
	integrity := strings.TrimSpace(a.Integrity)
	if integrity == "" {
		integrity = domain.IntegrityDevelopment
	}
	if !domain.ValidIntegrity(integrity) {
		return "", fmt.Errorf("%q is no integrity mode: development, demo or benchmark", integrity)
	}
	if !e.MayStartSessions(ctx, sentinel.ID) {
		return "", errors.New("the person has turned off this agent's allowance to start sessions; they turn it back on from your session")
	}
	if left, bounded := e.sessionPoolLeft(ctx, sentinel); bounded && left <= 0 {
		root := e.rootSession(ctx, sentinel)
		return "", fmt.Errorf("the shared budget of %s is spent: ask the person to top up %s",
			domain.FormatDollars(float64(root.Budget.Envelope)), root.ID)
	}
	backend, model := strings.TrimSpace(a.Backend), strings.TrimSpace(a.Model)
	if backend == "" && model == "" {
		backend, model = e.SwarmOrchestrator()
	}
	if backend != "" || model != "" {
		if backend == "" {
			backend, _ = e.SessionModel(sentinel)
		}
		if err := CheckSessionModel(backend, model); err != nil {
			return "", err
		}
	}
	dir, err := e.resolveTeamworkDir(slug, a.Dir)
	if err != nil {
		return "", err
	}
	briefPath := e.teamworkBriefPath(slug)
	if briefPath != "" {
		if err := os.MkdirAll(filepath.Dir(briefPath), 0o750); err != nil {
			return "", fmt.Errorf("making %s: %w", filepath.Dir(briefPath), err)
		}
		briefDoc := fmt.Sprintf("# %s\n\n- **Directory:** %s\n- **Integrity:** %s\n\n## Approved Brief\n\n%s\n", slug, dir, integrity, brief)
		if err := atomicfile.Write(briefPath, []byte(briefDoc), 0o640); err != nil {
			return "", fmt.Errorf("writing %s: %w", briefPath, err)
		}
	}
	briefRef := "on the board (board_read)"
	if briefPath != "" {
		briefRef += " and in " + briefPath
	}
	prompt := fmt.Sprintf("You are the Project Orchestrator of teamwork %q (integrity: %s, dir: %s).\n\nApproved brief (%s):\n\n%s", slug, integrity, dir, briefRef, brief)
	orchestrator, err := sessionmint.Mint(ctx, e.cfg.Store, e.cfg.Workspace, sessionmint.Input{
		Description:    prompt,
		Title:          fmt.Sprintf("orchestrator · %s", slug),
		SessionBackend: backend,
		SessionModel:   model,
		Dispatch:       &state.Dispatch{Agent: sentinel.ID, CreatedAt: e.now()},
	})
	if err != nil {
		return "", fmt.Errorf("started the orchestrator: %w", err)
	}
	// the roster is a swarm whose coordinator the orchestrator is, so the
	// swarm's every rule — wakes, the monitor, retirement — serves it as is
	if err := e.cfg.Store.CreateSwarm(ctx, domain.Swarm{ID: domain.SwarmID(orchestrator.ID), Name: slug, Coordinator: orchestrator.ID, CreatedAt: e.now()}); err != nil {
		return "", err
	}
	tw.Swarm = domain.SwarmID(orchestrator.ID)
	tw.Orchestrator = orchestrator.ID
	tw.Project = slug
	tw.Dir = dir
	tw.Phase = domain.PhaseExecuting
	tw.Integrity = integrity
	if err := e.cfg.Store.UpdateTeamwork(ctx, tw); err != nil {
		return "", err
	}
	e.agentNote(sentinel.ID, fmt.Sprintf("began the teamwork %s (%s): the orchestrator is %s, the team works in %s",
		tw.ID, slug, orchestrator.ID, dir))
	ff, err := e.OpenFreeform(ctx, orchestrator)
	if err != nil {
		return "", fmt.Errorf("started the orchestrator (%s) but could not open it: %w", orchestrator.ID, err)
	}
	if err := ff.KickoffWith(ctx, prompt); err != nil {
		return "", fmt.Errorf("started the orchestrator (%s) but could not send its brief: %w", orchestrator.ID, err)
	}
	if _, err := e.cfg.Store.AppendPost(ctx, domain.SwarmPost{
		Swarm: tw.Swarm, From: domain.SentinelName,
		Text: fmt.Sprintf("@orchestrator your brief: %s", brief), Mentions: []string{domain.OrchestratorName}, At: e.now(),
	}); err != nil {
		return "", fmt.Errorf("started the orchestrator (%s) but could not post its brief: %w", orchestrator.ID, err)
	}
	e.send(Event{Session: orchestrator.ID, Stage: orchestrator.Stage, Kind: EventSessionCreated})
	return fmt.Sprintf("the teamwork is begun: the orchestrator is %s, the team works in %s (brief written to %s), the ledger waits for the plan; you are woken when the orchestrator ends a turn", orchestrator.ID, dir, briefPath), nil
}

// resolveTeamworkDir resolves the teamwork's working directory: default
// .gummi/teamwork/<slug>, or a caller-supplied directory inside the
// workspace root. Rejects paths that escape the workspace.
func (e *Engine) resolveTeamworkDir(slug, rawDir string) (string, error) {
	trimmed := strings.TrimSpace(rawDir)
	if trimmed == "" {
		dir := gummidir.Path(e.cfg.Workspace.Root, "teamwork", slug)
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return "", fmt.Errorf("making %s: %w", dir, err)
		}
		return dir, nil
	}
	root := filepath.Clean(e.cfg.Workspace.Root)
	var candidate string
	if filepath.IsAbs(trimmed) {
		candidate = filepath.Clean(trimmed)
	} else {
		candidate = filepath.Clean(filepath.Join(root, trimmed))
	}
	rel, err := filepath.Rel(root, candidate)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("dir %q must stay inside the workspace (%s)", rawDir, root)
	}
	info, err := os.Stat(candidate)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if mkErr := os.MkdirAll(candidate, 0o750); mkErr != nil {
				return "", fmt.Errorf("making %s: %w", candidate, mkErr)
			}
			return candidate, nil
		}
		return "", fmt.Errorf("checking %s: %w", candidate, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("dir %q is not a directory", rawDir)
	}
	return candidate, nil
}

// teamworkPlanSetText sets the teamwork's milestone ledger: the plan
// artifact, as the ledger carries it.
func (e *Engine) teamworkPlanSetText(ctx context.Context, sentinel domain.Session, args json.RawMessage) (string, error) {
	tw, ok, err := e.cfg.Store.TeamworkOf(ctx, sentinel.ID)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", errors.New("the ledger tools serve the teamwork you run as Sentinel; this session runs none")
	}
	var a struct {
		Milestones []struct {
			Title string `json:"title"`
			Gate  string `json:"gate"`
		} `json:"milestones"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return "", fmt.Errorf("arguments: %w", err)
	}
	if len(a.Milestones) == 0 {
		return "", errors.New("a plan carries at least one milestone")
	}
	plan := make([]domain.Milestone, 0, len(a.Milestones))
	for _, m := range a.Milestones {
		plan = append(plan, domain.Milestone{Teamwork: tw.ID, Title: strings.TrimSpace(m.Title), Gate: strings.TrimSpace(m.Gate), State: domain.MilestonePending})
	}
	if err := e.cfg.Store.SetPlan(ctx, tw.ID, plan); err != nil {
		return "", err
	}
	return fmt.Sprintf("the ledger holds %d milestones; the orchestrator reads them with teamwork_read", len(plan)), nil
}

// teamworkMilestoneText moves one milestone of the ledger.
func (e *Engine) teamworkMilestoneText(ctx context.Context, sentinel domain.Session, args json.RawMessage) (string, error) {
	tw, ok, err := e.cfg.Store.TeamworkOf(ctx, sentinel.ID)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", errors.New("the ledger tools serve the teamwork you run as Sentinel; this session runs none")
	}
	var a struct {
		N     int    `json:"n"`
		State string `json:"state"`
		Notes string `json:"notes"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return "", fmt.Errorf("arguments: %w", err)
	}
	switch a.State {
	case domain.MilestonePending, domain.MilestoneActive, domain.MilestoneGated, domain.MilestoneDone:
	default:
		return "", fmt.Errorf("%q is no milestone state: pending, active, gated or done", a.State)
	}
	if err := e.cfg.Store.UpdateMilestone(ctx, tw.ID, a.N, a.State, strings.TrimSpace(a.Notes)); err != nil {
		return "", err
	}
	if a.State == domain.MilestoneDone && tw.Orchestrator != "" {
		return fmt.Sprintf("milestone %d is done — ask the orchestrator (%s) to call teamwork_handoff before staffing the next milestone so its context stays fresh", a.N, tw.Orchestrator), nil
	}
	return fmt.Sprintf("milestone %d is %s", a.N, a.State), nil
}

// teamworkReadText answers the teamwork a session serves: its phase, its
// integrity mode, the project directory, and the ledger in plan order.
func (e *Engine) teamworkReadText(ctx context.Context, f domain.Session) (string, error) {
	tw, role, ok, err := e.teamworkOfSession(ctx, f.ID)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", errors.New("teamwork_read serves a teamwork's Sentinel, orchestrator, or success auditor; this session is none")
	}
	milestones, err := e.cfg.Store.Milestones(ctx, tw.ID)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "teamwork %s · project %s · phase %s · integrity %s · dir %s · you are %s\n",
		tw.ID, tw.Project, tw.Phase, tw.Integrity, tw.Dir, role)
	if briefPath := e.teamworkBriefPath(tw.Project); briefPath != "" {
		if _, err := os.Stat(briefPath); err == nil {
			fmt.Fprintf(&b, "brief: %s\n", briefPath)
		}
	}
	if draftPath := e.teamworkBriefDraftPath(tw.Sentinel); tw.Phase == domain.PhaseScoping && draftPath != "" {
		if _, err := os.Stat(draftPath); err == nil {
			fmt.Fprintf(&b, "brief draft: %s\n", draftPath)
		}
	}
	if tw.SuccessAuditor != "" {
		fmt.Fprintf(&b, "success auditor: %s\n", tw.SuccessAuditor)
	}
	if len(milestones) == 0 {
		b.WriteString("the ledger is empty: no plan is set")
		return strings.TrimRight(b.String(), "\n"), nil
	}
	for _, m := range milestones {
		gate := m.Gate
		if gate == "" {
			gate = "—"
		}
		fmt.Fprintf(&b, "%d. [%s] %s — gate: %s\n", m.N, m.State, m.Title, gate)
		if m.Notes != "" {
			fmt.Fprintf(&b, "   %s\n", m.Notes)
		}
	}
	return strings.TrimRight(b.String(), "\n"), nil
}

// teamworkHandoffText schedules a fresh-context restart of the Project
// Orchestrator when its current turn finishes, delivering the handoff brief
// as the fresh session's first turn.
func (e *Engine) teamworkHandoffText(ctx context.Context, f domain.Session, args json.RawMessage) (string, error) {
	if _, ok, err := e.cfg.Store.TeamworkByOrchestrator(ctx, f.ID); err != nil {
		return "", err
	} else if !ok {
		return "", errors.New("teamwork_handoff serves a teamwork's Project Orchestrator; this session is not one")
	}
	var a struct {
		Handoff string `json:"handoff"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return "", fmt.Errorf("arguments: %w", err)
	}
	brief := strings.TrimSpace(a.Handoff)
	if brief == "" {
		return "", errors.New("a handoff needs a brief for the fresh orchestrator session")
	}
	ff := e.Freeform(f.ID)
	if ff == nil {
		return "", errors.New("the orchestrator session is not live")
	}
	ff.ScheduleHandoff(ctx, brief)
	return "handoff scheduled: end your turn now and gummi will restart you on a fresh context with your handoff brief", nil
}

// teamworkAuditStartText spawns the teamwork's independent Success Auditor
// session as a first-class teamwork role: it records tw.SuccessAuditor, works
// in tw.Dir, shares the board as @success-auditor, and reports its verdict to
// Sentinel.
func (e *Engine) teamworkAuditStartText(ctx context.Context, sentinel domain.Session, args json.RawMessage) (string, error) {
	tw, ok, err := e.cfg.Store.TeamworkOf(ctx, sentinel.ID)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", errors.New("teamwork_audit_start serves the teamwork you run as Sentinel; this session runs none")
	}
	if tw.Phase != domain.PhaseExecuting {
		return "", fmt.Errorf("teamwork_audit_start requires an executing teamwork (current phase: %s)", tw.Phase)
	}
	if sentinel.Stage == domain.StageDone {
		return "", errors.New("this agent is closed")
	}
	if !e.MayStartSessions(ctx, sentinel.ID) {
		return "", errors.New("the person has turned off this agent's allowance to start sessions; they turn it back on from your session")
	}
	if left, bounded := e.sessionPoolLeft(ctx, sentinel); bounded && left <= 0 {
		root := e.rootSession(ctx, sentinel)
		return "", fmt.Errorf("the shared budget of %s is spent: ask the person to top up %s",
			domain.FormatDollars(float64(root.Budget.Envelope)), root.ID)
	}
	var a struct {
		Brief   string `json:"brief"`
		Backend string `json:"backend"`
		Model   string `json:"model"`
	}
	if len(args) > 0 {
		if err := json.Unmarshal(args, &a); err != nil {
			return "", fmt.Errorf("arguments: %w", err)
		}
	}
	backend, model := strings.TrimSpace(a.Backend), strings.TrimSpace(a.Model)
	if backend != "" || model != "" {
		if backend == "" {
			backend, _ = e.SessionModel(sentinel)
		}
		if err := CheckSessionModel(backend, model); err != nil {
			return "", err
		}
	}
	briefPath := e.teamworkBriefPath(tw.Project)
	var prompt strings.Builder
	fmt.Fprintf(&prompt, "Audit teamwork %q end-to-end in %s (integrity mode: %s).", tw.Project, tw.Dir, tw.Integrity)
	if briefPath != "" {
		fmt.Fprintf(&prompt, "\nApproved brief: %s", briefPath)
	}
	if extra := strings.TrimSpace(a.Brief); extra != "" {
		fmt.Fprintf(&prompt, "\n\nAdditional audit instructions:\n%s", extra)
	}
	prompt.WriteString("\n\nRun real verification commands against the requirements and report your verdict to @sentinel on the board.")
	auditor, err := sessionmint.Mint(ctx, e.cfg.Store, e.cfg.Workspace, sessionmint.Input{
		Description:    prompt.String(),
		Title:          fmt.Sprintf("success-auditor · %s", tw.Project),
		SessionBackend: backend,
		SessionModel:   model,
		Dispatch:       &state.Dispatch{Agent: sentinel.ID, CreatedAt: e.now()},
	})
	if err != nil {
		return "", fmt.Errorf("started the success auditor: %w", err)
	}
	if err := e.cfg.Store.SetTeamworkSuccessAuditor(ctx, tw.ID, auditor.ID); err != nil {
		return "", err
	}
	e.agentNote(sentinel.ID, fmt.Sprintf("started the success auditor %s for teamwork %s (%s)", auditor.ID, tw.ID, tw.Project))
	ff, err := e.OpenFreeform(ctx, auditor)
	if err != nil {
		return "", fmt.Errorf("started the success auditor (%s) but could not open it: %w", auditor.ID, err)
	}
	if err := ff.KickoffWith(ctx, prompt.String()); err != nil {
		return "", fmt.Errorf("started the success auditor (%s) but could not send its brief: %w", auditor.ID, err)
	}
	if tw.Swarm != "" {
		_, _ = e.cfg.Store.AppendPost(ctx, domain.SwarmPost{
			Swarm:    tw.Swarm,
			From:     domain.SentinelName,
			Text:     fmt.Sprintf("@%s spawned (%s) to audit teamwork %q against the approved brief and integrity mode %s.", domain.SuccessAuditorName, auditor.ID, tw.Project, tw.Integrity),
			Mentions: []string{domain.SuccessAuditorName},
			At:       e.now(),
		})
	}
	e.send(Event{Session: auditor.ID, Stage: auditor.Stage, Kind: EventSessionCreated})
	return fmt.Sprintf("success auditor %s started for teamwork %s; it works in %s and reports to @sentinel on the board", auditor.ID, tw.Project, tw.Dir), nil
}

// teamworkFinishText transitions an executing teamwork to PhaseDone once
// Sentinel has verified the work (via Success Auditor) and is ready to wrap up.
func (e *Engine) teamworkFinishText(ctx context.Context, sentinel domain.Session, args json.RawMessage) (string, error) {
	tw, ok, err := e.cfg.Store.TeamworkOf(ctx, sentinel.ID)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", errors.New("teamwork_finish serves the teamwork you run as Sentinel; this session runs none")
	}
	switch tw.Phase {
	case domain.PhaseDone:
		return "", errors.New("the teamwork is already done")
	case domain.PhaseScoping:
		return "", errors.New("the teamwork has not begun yet; nothing to finish")
	}
	var a struct {
		Summary string `json:"summary"`
	}
	if len(args) > 0 {
		if err := json.Unmarshal(args, &a); err != nil {
			return "", fmt.Errorf("arguments: %w", err)
		}
	}
	tw.Phase = domain.PhaseDone
	if err := e.cfg.Store.UpdateTeamwork(ctx, tw); err != nil {
		return "", err
	}
	if summary := strings.TrimSpace(a.Summary); summary != "" && tw.Swarm != "" {
		_, _ = e.cfg.Store.AppendPost(ctx, domain.SwarmPost{
			Swarm: tw.Swarm, From: domain.SentinelName,
			Text: summary, At: e.now(),
		})
	}
	activeMembers := 0
	if tw.Swarm != "" {
		if roster, err := e.cfg.Store.MembersOf(ctx, tw.Swarm); err == nil {
			for _, m := range roster {
				if m.OnRoster() {
					activeMembers++
				}
			}
		}
	}
	var notes []string
	if tw.SuccessAuditor == "" {
		notes = append(notes, "no Success Auditor was started via teamwork_audit_start")
	} else {
		auditorStatus := string(tw.SuccessAuditor)
		if af, aerr := e.cfg.Store.GetSession(ctx, tw.SuccessAuditor); aerr == nil {
			auditorStatus = fmt.Sprintf("%s (%s)", tw.SuccessAuditor, af.Stage)
		}
		notes = append(notes, "success auditor: "+auditorStatus)
	}
	if activeMembers > 0 {
		notes = append(notes, fmt.Sprintf("%d roster member(s) are still active — retire them through the orchestrator if you have not already", activeMembers))
	}
	e.agentNote(sentinel.ID, fmt.Sprintf("finished the teamwork %s (%s)", tw.ID, tw.Project))
	e.send(Event{Session: sentinel.ID, Stage: sentinel.Stage, Kind: EventUpdated})
	return fmt.Sprintf("the teamwork %s is marked done (%s)", tw.Project, strings.Join(notes, "; ")), nil
}

type interruptedTeam struct {
	Coordinator domain.SessionID `json:"coordinator"`
	Members     []string         `json:"members"`
}

func (e *Engine) interruptedTeamsPath() string {
	if e.cfg.Workspace.Root == "" {
		return ""
	}
	return gummidir.Path(e.cfg.Workspace.Root, "interrupted-teams.json")
}

// saveInterruptedTeams records any active swarm/teamwork coordinators whose
// own turn or member turns were in flight when the engine shut down, so the
// next startup can wake them once to resume cleanly.
func (e *Engine) saveInterruptedTeams(freeforms []*FreeformSession) {
	path := e.interruptedTeamsPath()
	if path == "" || e.cfg.Store == nil {
		return
	}
	ctx := context.Background()
	byCoord := map[domain.SessionID][]string{}
	seen := map[domain.SessionID]map[string]bool{}
	add := func(coord domain.SessionID, name string) {
		if coord == "" || name == "" {
			return
		}
		if seen[coord] == nil {
			seen[coord] = map[string]bool{}
		}
		if seen[coord][name] {
			return
		}
		seen[coord][name] = true
		byCoord[coord] = append(byCoord[coord], name)
	}
	for _, ff := range freeforms {
		if ff == nil || (!ff.Busy() && len(ff.Queued()) == 0) {
			continue
		}
		if tw, ok, err := e.cfg.Store.TeamworkOf(ctx, ff.id); err == nil && ok {
			add(tw.Sentinel, domain.SentinelName)
			continue
		}
		if tw, ok, err := e.cfg.Store.TeamworkBySuccessAuditor(ctx, ff.id); err == nil && ok {
			add(tw.Sentinel, domain.SuccessAuditorName)
			continue
		}
		if sw, ok, err := e.cfg.Store.SwarmOf(ctx, ff.id); err == nil && ok {
			if _, isOrch, oerr := e.cfg.Store.TeamworkByOrchestrator(ctx, ff.id); oerr == nil && isOrch {
				add(sw.Coordinator, domain.OrchestratorName)
			} else {
				add(sw.Coordinator, domain.CoordinatorName)
			}
			continue
		}
		if m, ok, err := e.cfg.Store.MemberOfSession(ctx, ff.id); err == nil && ok && m.OnRoster() {
			if sw, err := e.cfg.Store.SwarmByID(ctx, m.Swarm); err == nil {
				add(sw.Coordinator, "@"+m.Name)
			}
		}
	}
	if len(byCoord) == 0 {
		return
	}
	list := make([]interruptedTeam, 0, len(byCoord))
	for coord, members := range byCoord {
		list = append(list, interruptedTeam{Coordinator: coord, Members: members})
	}
	raw, err := json.Marshal(list)
	if err != nil {
		return
	}
	_ = atomicfile.Write(path, raw, 0o640)
}

// ResumeInterruptedTeams reads and removes the interrupted-teams snapshot left
// by a prior graceful shutdown/restart, waking each open coordinator once so
// it can check the board and resume its interrupted team members.
func (e *Engine) ResumeInterruptedTeams(ctx context.Context) {
	path := e.interruptedTeamsPath()
	if path == "" || e.cfg.Store == nil {
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	_ = os.Remove(path)
	var list []interruptedTeam
	if err := json.Unmarshal(raw, &list); err != nil || len(list) == 0 {
		return
	}
	for _, item := range list {
		f, err := e.cfg.Store.GetSession(ctx, item.Coordinator)
		if err != nil || f.Stage == domain.StageDone {
			continue
		}
		if left, bounded := e.sessionPoolLeft(ctx, f); bounded && left <= 0 {
			continue
		}
		msg := fmt.Sprintf(
			"Gummi restarted while these team sessions were mid-turn: %s. Check their latest state on the board and resume their work without discarding existing edits.",
			strings.Join(item.Members, ", "),
		)
		_ = e.sendSessionTurn(WithActor(ctx, "gummi:restart"), item.Coordinator, msg)
	}
}

// runTeamworkCommand answers a "/teamwork" line typed into a live session,
// as /swarm's upgrade does: the roster is minted with the session, the
// backend restarts with the teamwork's tools and Sentinel's hint, and the
// line goes to it as typed — the interview's opening turn.
func (ff *FreeformSession) runTeamworkCommand(ctx context.Context, _ string) (handled bool, err error) {
	e := ff.engine
	f, err := e.session(ctx, ff.id)
	if err != nil {
		return true, err
	}
	if _, _, ok, terr := e.teamworkOfSession(ctx, ff.id); terr != nil {
		return true, terr
	} else if ok {
		return false, nil // Sentinel or orchestrator already: the line is the interview, or steering
	}
	if _, ok, err := e.cfg.Store.MemberOfSession(ctx, ff.id); err != nil {
		return true, err
	} else if ok {
		sess, err := ff.ensureConversation(ctx)
		if err != nil {
			return true, err
		}
		sess.appendToolDone("gummi /teamwork", false, "this session is a team's member — a member starts no teamwork. Tell your orchestrator or Sentinel on the board.")
		e.persist(sess)
		e.send(Event{Session: ff.id, Stage: f.Stage, Kind: EventUpdated})
		return true, nil
	}
	if _, ok, _ := e.cfg.Store.SwarmOf(ctx, ff.id); ok {
		sess, err := ff.ensureConversation(ctx)
		if err != nil {
			return true, err
		}
		sess.appendToolDone("gummi /teamwork", false, "this session already coordinates a swarm. A teamwork is a different animal: start it in its own session.")
		e.persist(sess)
		e.send(Event{Session: ff.id, Stage: f.Stage, Kind: EventUpdated})
		return true, nil
	}
	if err := e.cfg.Store.CreateTeamwork(ctx, domain.Teamwork{ID: domain.TeamworkID(ff.id), Sentinel: ff.id, CreatedAt: e.now()}); err != nil {
		return true, err
	}
	ff.staleBackend()
	return false, nil
}
