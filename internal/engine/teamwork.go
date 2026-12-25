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
	"strings"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/gummidir"
	"github.com/morphis/gummi/internal/sessionmint"
	"github.com/morphis/gummi/internal/state"
)

const (
	teamworkBeginToolName     = "teamwork_begin"
	teamworkPlanSetToolName   = "teamwork_plan_set"
	teamworkMilestoneToolName = "teamwork_milestone_update"
	teamworkReadToolName      = "teamwork_read"
)

// teamworkToolsOf reports the tools a session carries for the teamwork it
// runs or orchestrates: Sentinel's ledger set, the orchestrator's plan
// reader — and the hint that goes with them. ok is false for a session
// with no teamwork role.
func (e *Engine) teamworkToolsOf(ctx context.Context, f domain.Session) (tools []agent.ToolDef, hint string, ok bool) {
	_, isSentinel, err := e.cfg.Store.TeamworkOf(ctx, f.ID)
	if err != nil {
		return nil, "", false
	}
	if isSentinel {
		return teamworkSentinelTools(), teamworkSentinelHint, true
	}
	orchestrating, ok, err := e.cfg.Store.TeamworkByOrchestrator(ctx, f.ID)
	if err != nil || !ok {
		return nil, "", false
	}
	brief := ""
	if orchestrating.Swarm != "" {
		brief = teamworkBriefOf(orchestrating)
	}
	return []agent.ToolDef{teamworkReadTool()}, fmt.Sprintf(teamworkOrchestratorHint, orchestrating.Project, brief, orchestrating.Integrity), true
}

// teamworkBriefOf digs the approved brief out of the roster's first posts:
// the orchestrator's brief is the board's word about it, posted at begin.
func teamworkBriefOf(tw domain.Teamwork) string {
	return "on the board (board_read) — the brief Sentinel posted when it started you"
}

func teamworkSentinelTools() []agent.ToolDef {
	return []agent.ToolDef{
		mkTool(teamworkBeginToolName,
			"Begin the teamwork you scoped, once the person has approved the prompt artifact: creates "+
				".gummi/teamwork/<project>, starts the Project Orchestrator with the approved brief, and the team executes. "+
				"Never begin without the person's yes.",
			map[string]any{
				"project":   str("The project's name, lowercase-dashed: the directory is .gummi/teamwork/<project>."),
				"brief":     str("The approved brief, as the orchestrator is to execute it: the goal, the requirements and their verifications, the acceptance criteria."),
				"integrity": str("The interview's integrity mode: development (the default), demo or benchmark. The verification briefs carry what it forbids."),
				"envelope":  map[string]any{"type": "integer", "description": "The orchestrator's budget in credits (cents), carved from yours; the members' come out of its pool."},
				"backend":   str("The agent the Project Orchestrator runs on; empty uses the workspace's configured swarm orchestrator default, else the workspace default."),
				"model":     str("The model the Project Orchestrator runs on; empty uses the configured orchestrator default, else that agent's default."),
			}, "project", "brief", "envelope"),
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
		teamworkReadTool(),
		swarmModelsTool(),
		boardPostTool(),
		boardReadTool(),
	}
}

func teamworkReadTool() agent.ToolDef {
	return mkTool(teamworkReadToolName,
		"Read the teamwork you serve: its phase, integrity mode, project directory, and the milestone ledger in plan order.",
		map[string]any{})
}

func boardPostTool() agent.ToolDef {
	return mkTool(boardPostToolName,
		"Post to the teamwork's board, where Sentinel, the orchestrator and every member read: assignments, questions, diff summaries, test results. "+
			"Address who the post is for with @name, a numbered pool's @prefix, @sentinel, @orchestrator, or @all; a mention wakes a waiting member at no cost until then. "+
			"Workers do not message each other privately: the board is the whole team's talk, in order.",
		map[string]any{"text": str("The post. Name who it is for with @mentions in the words.")}, "text")
}

func boardReadTool() agent.ToolDef {
	return mkTool(boardReadToolName,
		"Read the board: the ordered feed of posts, each with its sender, number, mentions and time.",
		map[string]any{"since": map[string]any{"type": "integer", "description": "Only posts numbered above this; empty reads the whole board."}})
}

const teamworkSentinelHint = `You are Sentinel of a teamwork: the person's /teamwork turn is its goal, and nothing is built until they approve the plan. Interview them — scope and objectives, the requirements, an independent verification per requirement, the acceptance criteria, the project's name, and the integrity mode (development unless they say otherwise) — then draft the prompt artifact and post it on the board. Put it to the person as a question and begin ONLY on their yes, with teamwork_begin: it creates .gummi/teamwork/<project>, starts the Project Orchestrator with the approved brief, and the team executes. Set the ledger with teamwork_plan_set as the plan is approved, move its milestones with teamwork_milestone_update, and hold the gates: when a milestone's verification is reported, its result goes to the person as a question — they say whether the next milestone starts. You do none of the technical work: the orchestrator delegates, the members build, the board is where they talk. Every envelope comes out of yours by way of the orchestrator's pool; you cannot raise one. When the work is done, report to the person here and retire the team through the orchestrator.`

const teamworkOrchestratorHint = `You are the Project Orchestrator of the teamwork %q. The approved brief: %s Read the plan (teamwork_read) and run its milestones in order: staff each milestone's members with swarm_member_add (call swarm_models to inspect available backends and models) — Explorers read-only, Workers on tracks that never share a file, one Critic/Challenger/Auditor set as the plan's verification asks — delegate on the board, and hold the integrity mode %q in the verification briefs: what it forbids is the briefs' law. Between milestones, hand off to a fresh successor of yourself (/handoff) before the next one begins, so your context never degrades. Members' envelopes come out of yours; you cannot raise one. You do not talk to the person: report to Sentinel on the board, and a question of yours or a member's bubbles up through you to Sentinel, and through Sentinel to them.`

// isTeamworkTool reports whether name is one of a teamwork's tools.
func isTeamworkTool(name string) bool {
	switch name {
	case teamworkBeginToolName, teamworkPlanSetToolName, teamworkMilestoneToolName, teamworkReadToolName:
		return true
	}
	return false
}

// teamworkOfSession reads what a session is to a teamwork: Sentinel, the
// orchestrator, or nothing.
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
	case teamworkPlanSetToolName:
		out, err = e.teamworkPlanSetText(ctx, f, tc.Args)
	case teamworkMilestoneToolName:
		out, err = e.teamworkMilestoneText(ctx, f, tc.Args)
	case teamworkReadToolName:
		out, err = e.teamworkReadText(ctx, f)
	default:
		err = fmt.Errorf("unknown teamwork tool %q", tc.Name)
	}
	if err != nil {
		out = "error: " + err.Error()
	}
	e.resolveNow(s, tc.ID, out)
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
		Brief     string `json:"brief"`
		Integrity string `json:"integrity"`
		Envelope  int    `json:"envelope"`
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
	if a.Envelope <= 0 {
		return "", errors.New("the orchestrator needs an envelope above zero, carved from yours")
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
	if left, _ := e.sessionPoolLeft(ctx, sentinel); float64(a.Envelope) > left {
		return "", fmt.Errorf("an envelope of %s is more than the %s your pool has left, with your open sessions' envelopes held",
			domain.FormatDollars(float64(a.Envelope)), domain.FormatDollars(max(0, left)))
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
	dir := gummidir.Path(e.cfg.Workspace.Root, "teamwork", slug)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", fmt.Errorf("making %s: %w", dir, err)
	}
	prompt := fmt.Sprintf("You are the Project Orchestrator of the teamwork %q. The approved brief: %s\n\n%s", slug, brief, fmt.Sprintf(teamworkOrchestratorHint, slug, "on the board — the brief Sentinel posted when it started you.", integrity))
	orchestrator, err := sessionmint.Mint(ctx, e.cfg.Store, e.cfg.Workspace, sessionmint.Input{
		Description:    prompt,
		Title:          fmt.Sprintf("orchestrator · %s", slug),
		Envelope:       a.Envelope,
		SessionBackend: backend,
		SessionModel:   model,
		Dispatch:       &state.Dispatch{Agent: sentinel.ID, Envelope: a.Envelope, CreatedAt: e.now()},
	})
	if err != nil {
		return "", fmt.Errorf("started the orchestrator: %w", err)
	}
	// the roster is a swarm whose coordinator the orchestrator is, so the
	// swarm's every rule — wakes, the monitor, retirement — serves it as is
	if err := e.cfg.Store.CreateSwarm(ctx, domain.Swarm{ID: domain.SwarmID(orchestrator.ID), Coordinator: orchestrator.ID, CreatedAt: e.now()}); err != nil {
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
	e.agentNote(sentinel.ID, fmt.Sprintf("began the teamwork %s (%s): the orchestrator is %s with an envelope of %s, the team works in %s",
		tw.ID, slug, orchestrator.ID, domain.FormatDollars(float64(a.Envelope)), dir))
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
	return fmt.Sprintf("the teamwork is begun: the orchestrator is %s, the team works in %s, the ledger waits for the plan; you are woken when the orchestrator ends a turn", orchestrator.ID, dir), nil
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
		return "", errors.New("teamwork_read serves a teamwork's Sentinel or orchestrator; this session is neither")
	}
	milestones, err := e.cfg.Store.Milestones(ctx, tw.ID)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "teamwork %s · project %s · phase %s · integrity %s · dir %s · you are %s\n",
		tw.ID, tw.Project, tw.Phase, tw.Integrity, tw.Dir, role)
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
			fmt.Fprintf(&b, "   %s\n", headOf(m.Notes, 200))
		}
	}
	return strings.TrimRight(b.String(), "\n"), nil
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
	if _, ok, _ := e.cfg.Store.TeamworkOf(ctx, ff.id); ok {
		sess, err := ff.ensureConversation(ctx)
		if err != nil {
			return true, err
		}
		sess.appendToolDone("gummi /swarm", false, "this session already runs a teamwork as its Sentinel. A swarm is a different animal: start it in its own session, or let the teamwork's orchestrator run one under the plan.")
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
