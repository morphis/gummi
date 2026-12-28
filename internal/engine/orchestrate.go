package engine

// A session orchestrates sessions of its own (DESIGN §30): every session is
// an agent in the one workspace, and under a person's standing allowance
// it starts another with a prompt and an envelope carved out of its own
// pool, reads what it is doing, steers it, stops its turn, answers its
// questions or hands them to the person, and closes it. Everything here
// answers only for the sessions the calling session started.
//
// gummi still decides two things and nothing else: money — a child's
// envelope comes out of its parent's pool, and no session raises its own —
// and the person's say — the allowance, and a question the parent cannot
// settle reaching them. Where a session works in the workspace, and how it
// plans, branches, commits, pushes or opens a pull request, is its own
// harness's business, on whatever its environment is set up for.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/schedule"
	"github.com/morphis/gummi/internal/sessionmint"
	"github.com/morphis/gummi/internal/state"
)

const (
	scheduleProposeToolName = "schedule_propose"
	sessionStartToolName    = "session_start"
	sessionListToolName     = "session_list"
	sessionStatusToolName   = "session_status"
	sessionSendToolName     = "session_send"
	sessionStopToolName     = "session_stop"
	sessionCloseToolName    = "session_close"
	sessionAnswerToolName   = "session_answer"
	sessionEscalateToolName = "session_escalate"
)

// DispatchNotePrefix starts every line an agent's thread carries about the
// sessions it started, so a face can draw them apart from its own turns.
const DispatchNotePrefix = "dispatch: "

// EscalatedNotePrefix starts the line a session's thread carries when its
// agent handed its question to the person.
const EscalatedNotePrefix = "escalated: "

// isAgentTool reports whether name is one of an agent's session tools.
func isAgentTool(name string) bool {
	switch name {
	case sessionStartToolName, sessionListToolName, sessionStatusToolName, sessionSendToolName,
		sessionStopToolName, sessionCloseToolName, sessionAnswerToolName, sessionEscalateToolName:
		return true
	}
	return false
}

func agentTools() []agent.ToolDef {
	session := str("The session's id, as session_start returned it or session_list lists it.")
	return []agent.ToolDef{
		mkTool(sessionStartToolName,
			"Start a session: a coding agent of its own in this same workspace, opened with your prompt. It "+
				"shares your session's budget. Needs the person's standing allowance; "+
				"refused without it or when the budget is spent. Returns the session's id.",
			map[string]any{
				"prompt":  str("The session's opening turn: what to do, and anything it needs to know. Its first line is its title unless title is given."),
				"title":   str("A short title for the session."),
				"backend": str("The agent the session runs on (claude, copilot, opencode, antigravity, codex); empty for the workspace default."),
				"model":   str("The model it runs on; empty for that agent's default."),
			}, "prompt"),
		mkTool(sessionListToolName,
			"The sessions you started: each one's title, state, whether it is mid-turn or waiting on a question, and its spend against its envelope.",
			map[string]any{}),
		mkTool(sessionStatusToolName,
			"One session you started, in full: its state, spend, its open question and the tail of its conversation.",
			map[string]any{"session": session, "turns": map[string]any{"type": "integer", "description": "How many of its latest messages to include (default 6)."}},
			"session"),
		mkTool(sessionSendToolName,
			"Send a turn into a session you started: the next piece of work, or a correction. Queued behind a turn in "+
				"flight. Refused for a closed session, one that has spent its envelope, and while your own is spent.",
			map[string]any{"session": session, "text": str("The message.")}, "session", "text"),
		mkTool(sessionStopToolName,
			"Interrupt the turn a session you started is taking. It stays open and keeps what it wrote.",
			map[string]any{"session": session}, "session"),
		mkTool(sessionCloseToolName,
			"Close a session you started: its turn stops and it is done. What it left in the workspace stays.",
			map[string]any{"session": session}, "session"),
		sessionAnswerTool(),
		sessionEscalateTool(),
		mkTool(scheduleProposeToolName,
			"Propose a schedule that wakes you on a cadence with a prompt of your own. It is stored OFF; the person "+
				"enables it from the schedules view, and you never enable, edit or delete one.",
			map[string]any{
				"name":     str("The schedule's name; its id is its slug."),
				"prompt":   str("The turn you are sent at each fire."),
				"cron":     str("A five-field cron expression. Or give preset."),
				"preset":   str("A cadence as 5m, 1h, 6h, @hourly, @daily or @weekly. Ignored when cron is given."),
				"timezone": str("An IANA zone for the cron; the host's by default."),
			}, "name", "prompt"),
	}
}

const agentToolHint = `You work in the person's one workspace, beside the other sessions in it; work in its checkouts as they are, and make a git worktree or clone only when the person asks for one or agrees to it. You may hand work to sessions of your own: session_start opens one with a prompt in this same workspace, with whatever git, gh and credentials its environment has. Tell it where to work, and whether the person wants it in a worktree. Watch them with session_list and session_status, steer them with session_send, interrupt a turn with session_stop and close one with session_close when you are done with it. A session's questions come to you first: answer it with session_answer, or hand it to the person with session_escalate when it is theirs to decide. You are woken with a turn when a session you started ends a turn, asks a question, or closes. All sessions you start share your session's budget; you cannot raise it. schedule_propose proposes a schedule that wakes you on a cadence; the person enables it.`

const agentToolHintNoAllowance = ` The person has turned off your allowance to start sessions: session_start is refused until they turn it back on from your session, so say what you would start and why, and wait.`

// sessionAnswerTool and sessionEscalateTool are shared between top-level
// agents and a teamwork's Project Orchestrator (which answers or escalates
// its roster members' questions).
func sessionAnswerTool() agent.ToolDef {
	return mkTool(sessionAnswerToolName,
		"Answer the question a session you started is waiting on: one of its options' labels, or your own words.",
		map[string]any{
			"session": str("The session's id, as session_start returned it or session_list lists it."),
			"answer":  str("The answer."),
		}, "session", "answer")
}

func sessionEscalateTool() agent.ToolDef {
	return mkTool(sessionEscalateToolName,
		"Hand the question a session you started is waiting on up the escalation chain (to Sentinel if you are an orchestrator, or to the person). The "+
			"session keeps waiting until answered.",
		map[string]any{
			"session": str("The session's id, as session_start returned it or session_list lists it."),
			"why":     str("One line on why this needs escalation."),
		}, "session")
}

func orchestratorQuestionTools() []agent.ToolDef {
	return []agent.ToolDef{sessionAnswerTool(), sessionEscalateTool()}
}

func (e *Engine) isTeamworkOrchestrator(ctx context.Context, id domain.SessionID) bool {
	if e.cfg.Store == nil {
		return false
	}
	_, ok, err := e.cfg.Store.TeamworkByOrchestrator(ctx, id)
	return err == nil && ok
}

// openParentAgent returns the open parent session that dispatched id, if any.
func (e *Engine) openParentAgent(ctx context.Context, id domain.SessionID) (domain.Session, bool) {
	if e.cfg.Store == nil {
		return domain.Session{}, false
	}
	rec, ok, err := e.cfg.Store.DispatchOf(ctx, id)
	if err != nil || !ok {
		return domain.Session{}, false
	}
	parent, err := e.cfg.Store.GetSession(ctx, rec.Agent)
	if err != nil || parent.Stage == domain.StageDone {
		return domain.Session{}, false
	}
	return parent, true
}

func (e *Engine) hasOpenParentAgent(ctx context.Context, id domain.SessionID) bool {
	_, ok := e.openParentAgent(ctx, id)
	return ok
}

// handleAgentTool serves an agent's tools.
func (e *Engine) handleAgentTool(s *Conversation, tc *agent.ToolCall) {
	f := s.Session
	ctx := WithActor(context.Background(), agentActor(f.ID))
	if f.IsChild() {
		allowedOrchestrator := (tc.Name == sessionAnswerToolName || tc.Name == sessionEscalateToolName) && e.isTeamworkOrchestrator(ctx, f.ID)
		if !allowedOrchestrator {
			e.resolveNow(s, tc.ID, tc.Name+" is a session tool: this session was started by another session")
			return
		}
	}
	if fresh, err := e.cfg.Store.GetSession(ctx, f.ID); err == nil {
		f = fresh
	}
	var out string
	var err error
	switch tc.Name {
	case sessionStartToolName:
		out, err = e.sessionStartText(ctx, f, tc.Args)
	case sessionListToolName:
		out = e.sessionListText(ctx, f)
	case sessionStatusToolName:
		out, err = e.sessionStatusText(ctx, f, tc.Args)
	case sessionSendToolName:
		out, err = e.sessionSendText(ctx, f, tc.Args)
	case sessionStopToolName:
		out, err = e.sessionStopText(ctx, f, tc.Args)
	case sessionCloseToolName:
		out, err = e.sessionCloseText(ctx, f, tc.Args)
	case sessionAnswerToolName:
		out, err = e.sessionAnswerText(ctx, f, tc.Args)
	case sessionEscalateToolName:
		out, err = e.sessionEscalateText(ctx, f, tc.Args)
	case scheduleProposeToolName:
		out, err = e.scheduleProposeText(ctx, f, tc.Args)
	}
	if err != nil {
		out = "error: " + err.Error()
	}
	e.resolveNow(s, tc.ID, out)
}

// agentActor is how the store and a thread name an agent acting on a
// session it started.
func agentActor(id domain.SessionID) string { return "agent:" + string(id) }

// MayStartSessions reports whether a person allowed the agent id to start
// sessions. A teamwork's Project Orchestrator is the one child that starts
// sessions (DESIGN §35, decision 42): its standing allowance is Sentinel's.
func (e *Engine) MayStartSessions(ctx context.Context, id domain.SessionID) bool {
	if e.cfg.Store == nil {
		return false
	}
	if tw, ok, err := e.cfg.Store.TeamworkByOrchestrator(ctx, id); err == nil && ok {
		id = tw.Sentinel
	}
	ok, err := e.cfg.Store.MayStartSessions(ctx, id)
	return err == nil && ok
}

// SetMayStartSessions is a person giving an agent the standing allowance
// to start sessions, or taking it back. The agent's next spawn is told;
// a live one hears it now.
func (e *Engine) SetMayStartSessions(ctx context.Context, id domain.SessionID, allow bool) error {
	f, err := e.cfg.Store.GetSession(ctx, id)
	if err != nil {
		return err
	}
	if !f.IsFreeform() || f.IsChild() {
		return fmt.Errorf("%s is not a session: only a session starts sessions", f.Name())
	}
	if err := e.cfg.Store.SetMayStartSessions(ctx, id, allow); err != nil {
		return err
	}
	line := "the person allowed this agent to start sessions"
	if !allow {
		line = "the person took back this agent's allowance to start sessions"
	}
	e.agentNote(id, line)
	return nil
}

// agentNote puts one line about an agent's sessions in its thread.
func (e *Engine) agentNote(id domain.SessionID, line string) {
	ff := e.Freeform(id)
	if ff == nil {
		return
	}
	if sess := ff.Conversation(); sess != nil {
		sess.appendActivity(DispatchNotePrefix + line)
		e.persist(sess)
		e.send(Event{Session: id, Stage: domain.StageOpen, Kind: EventUpdated})
	}
}

// sessionStartText mints a session for the agent and opens it with the
// agent's prompt.
func (e *Engine) sessionStartText(ctx context.Context, agentSession domain.Session, args json.RawMessage) (string, error) {
	var a struct {
		Prompt  string `json:"prompt"`
		Title   string `json:"title"`
		Backend string `json:"backend"`
		Model   string `json:"model"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return "", fmt.Errorf("arguments: %w", err)
	}
	prompt := strings.TrimSpace(a.Prompt)
	switch {
	case agentSession.Stage == domain.StageDone:
		return "", errors.New("this agent is closed")
	case !e.MayStartSessions(ctx, agentSession.ID):
		return "", errors.New("the person has turned off this agent's allowance to start sessions; they turn it back on from your session")
	case prompt == "":
		return "", errors.New("a session needs a prompt")
	}
	if left, bounded := e.sessionPoolLeft(ctx, agentSession); bounded && left <= 0 {
		root := e.rootSession(ctx, agentSession)
		return "", fmt.Errorf("the shared budget of %s is spent: ask the person to top up %s",
			domain.FormatDollars(float64(root.Budget.Envelope)), root.ID)
	}
	if a.Backend != "" || a.Model != "" {
		if err := CheckSessionModel(strings.TrimSpace(a.Backend), strings.TrimSpace(a.Model)); err != nil {
			return "", err
		}
	}
	child, err := sessionmint.Mint(ctx, e.cfg.Store, e.cfg.Workspace, sessionmint.Input{
		Description:    prompt,
		Title:          strings.TrimSpace(a.Title),
		SessionBackend: strings.TrimSpace(a.Backend),
		SessionModel:   strings.TrimSpace(a.Model),
		Dispatch:       &state.Dispatch{Agent: agentSession.ID, CreatedAt: e.now()},
	})
	if err != nil {
		return "", err
	}
	e.send(Event{Session: child.ID, Stage: child.Stage, Kind: EventSessionCreated})
	ff, err := e.OpenFreeform(ctx, child)
	if err != nil {
		return "", fmt.Errorf("started %s but could not open it: %w", child.ID, err)
	}
	if err := ff.KickoffWith(ctx, prompt); err != nil {
		return "", fmt.Errorf("started %s but could not send its prompt: %w", child.ID, err)
	}
	e.agentNote(agentSession.ID, fmt.Sprintf("started session %s (%s)", child.ID, child.Name()))
	return fmt.Sprintf("started session %s (%s); you are woken when it ends its turn", child.ID, child.Name()), nil
}

// ownedSession reads the session the session argument names, refusing one
// agentSession did not start.
func (e *Engine) ownedSession(ctx context.Context, agentSession domain.Session, args json.RawMessage) (state.Dispatch, domain.Session, error) {
	var a struct {
		Session string `json:"session"`
	}
	_ = json.Unmarshal(args, &a)
	id := strings.TrimSpace(a.Session)
	if id == "" {
		return state.Dispatch{}, domain.Session{}, errors.New("name the session: session")
	}
	session, err := e.cfg.Store.ResolveSession(ctx, id)
	if err != nil {
		return state.Dispatch{}, domain.Session{}, fmt.Errorf("%q is not a session you started", id)
	}
	d, ok, err := e.cfg.Store.DispatchOf(ctx, session.ID)
	if err != nil {
		return d, session, err
	}
	if !ok || d.Agent != agentSession.ID {
		// A teamwork's Sentinel also reaches members started by its Project
		// Orchestrator, so escalated worker questions bubble cleanly
		// (worker → orchestrator → Sentinel → person).
		tw, isSentinel, terr := e.cfg.Store.TeamworkOf(ctx, agentSession.ID)
		if terr != nil || !isSentinel || !ok || tw.Orchestrator == "" || d.Agent != tw.Orchestrator {
			return d, session, fmt.Errorf("%s is not a session you started", session.ID)
		}
	}
	return d, session, nil
}

// ChildView is one session an agent started, as every face reads it: the
// agent's session_list, the workspace and the agent's session head all derive it
// here, so they cannot disagree about the same child.
type ChildView struct {
	Session domain.SessionID
	Title   string
	// Closed is a session at its end; Gone one whose session was removed.
	Closed, Gone bool
	// Working is a turn in flight; Asking a question waiting for an answer.
	Working, Asking bool
	// Spent is what the session has paid; Envelope what was carved for it
	// from the agent's own.
	Spent, Envelope float64
	// Exhausted is a spent envelope: the session waits for a top-up.
	Exhausted bool
}

// Line is the view as one line of text.
func (v ChildView) Line() string {
	if v.Gone {
		return fmt.Sprintf("%s: gone", v.Session)
	}
	st := "idle"
	switch {
	case v.Closed:
		st = "closed"
	case v.Asking:
		st = "waiting on a question"
	case v.Working:
		st = "working"
	case v.Exhausted:
		st = "envelope spent"
	}
	if v.Envelope > 0 {
		return fmt.Sprintf("%s %s: %s, spent %s of %s", v.Session, v.Title, st,
			domain.FormatDollars(v.Spent), domain.FormatDollars(v.Envelope))
	}
	return fmt.Sprintf("%s %s: %s, spent %s", v.Session, v.Title, st, domain.FormatDollars(v.Spent))
}

func (e *Engine) childView(ctx context.Context, _ state.Dispatch, session domain.Session) ChildView {
	v := ChildView{
		Session: session.ID, Title: session.Name(), Closed: session.Stage == domain.StageDone,
		Spent: e.SessionPoolSpent(ctx, session), Envelope: float64(session.Budget.Envelope),
	}
	if ff := e.Freeform(session.ID); ff != nil {
		v.Working = ff.Busy()
		v.Asking = ff.Snapshot().PendingAsk != nil
	}
	if left, ok := e.sessionPoolLeft(ctx, session); ok && left <= 0 && !v.Closed {
		v.Exhausted = true
	}
	return v
}

// ChildViews lists the sessions agent started, oldest first.
func (e *Engine) ChildViews(ctx context.Context, agentID domain.SessionID) []ChildView {
	if e.cfg.Store == nil {
		return nil
	}
	ds, err := e.cfg.Store.Dispatched(ctx, agentID)
	if err != nil {
		return nil
	}
	out := make([]ChildView, 0, len(ds))
	for _, d := range ds {
		session, err := e.cfg.Store.GetSession(ctx, d.Session)
		if err != nil {
			out = append(out, ChildView{Session: d.Session, Gone: true, Envelope: float64(d.Envelope)})
			continue
		}
		out = append(out, e.childView(ctx, d, session))
	}
	return out
}

// StartedBy names the agent that started session; ok is false for a session no
// agent started.
func (e *Engine) StartedBy(ctx context.Context, session domain.SessionID) (domain.SessionID, bool) {
	if e.cfg.Store == nil {
		return "", false
	}
	d, ok, err := e.cfg.Store.DispatchOf(ctx, session)
	if err != nil || !ok {
		return "", false
	}
	return d.Agent, true
}

func (e *Engine) sessionListText(ctx context.Context, agentSession domain.Session) string {
	views := e.ChildViews(ctx, agentSession.ID)
	if len(views) == 0 {
		return "you have started no sessions"
	}
	lines := make([]string, 0, len(views))
	for _, v := range views {
		lines = append(lines, v.Line())
	}
	return strings.Join(lines, "\n")
}

func (e *Engine) sessionStatusText(ctx context.Context, agentSession domain.Session, args json.RawMessage) (string, error) {
	d, session, err := e.ownedSession(ctx, agentSession, args)
	if err != nil {
		return "", err
	}
	var a struct {
		Turns int `json:"turns"`
	}
	_ = json.Unmarshal(args, &a)
	if a.Turns <= 0 {
		a.Turns = 6
	}
	var b strings.Builder
	b.WriteString(e.childView(ctx, d, session).Line())
	var tr []Message
	if ff := e.Freeform(session.ID); ff != nil {
		snap := ff.Snapshot()
		tr = snap.Transcript
		if ask := snap.PendingAsk; ask != nil {
			fmt.Fprintf(&b, "\n\nwaiting on a question: %s", ask.Question)
			for _, o := range ask.Options {
				fmt.Fprintf(&b, "\n- %s", o.Label)
				if o.Detail != "" {
					b.WriteString(" — " + o.Detail)
				}
			}
		}
	} else if snap, ok := e.FreeformHistory(session.ID); ok {
		tr = snap.Transcript
	}
	var said []Message
	for _, m := range tr {
		if (m.Author == AuthorUser || m.Author == AuthorAssistant) && strings.TrimSpace(m.Content) != "" {
			said = append(said, m)
		}
	}
	if n := len(said); n > a.Turns {
		said = said[n-a.Turns:]
	}
	if len(said) > 0 {
		b.WriteString("\n\nlatest conversation:")
		for _, m := range said {
			who := "session"
			if m.Author == AuthorUser {
				who = "to it"
			}
			fmt.Fprintf(&b, "\n[%s] %s", who, tail(m.Content, 3000))
		}
	}
	return b.String(), nil
}

func (e *Engine) sessionSendText(ctx context.Context, agentSession domain.Session, args json.RawMessage) (string, error) {
	var a struct {
		Text string `json:"text"`
	}
	_ = json.Unmarshal(args, &a)
	_, session, err := e.ownedSession(ctx, agentSession, args)
	if err != nil {
		return "", err
	}
	text := strings.TrimSpace(a.Text)
	switch {
	case text == "":
		return "", errors.New("an empty message")
	case session.Stage == domain.StageDone:
		return "", fmt.Errorf("%s is closed", session.ID)
	}
	if left, bounded := e.sessionPoolLeft(ctx, agentSession); bounded && left <= 0 {
		root := e.rootSession(ctx, agentSession)
		return "", fmt.Errorf("the shared budget of %s is spent: ask the person to top up %s",
			domain.FormatDollars(float64(root.Budget.Envelope)), root.ID)
	}
	if err := e.sendSessionTurn(ctx, session.ID, text); err != nil {
		return "", err
	}
	return "sent to " + string(session.ID), nil
}

// sendSessionTurn sends msg as the next turn of an open session, opening
// its backend if none is up.
func (e *Engine) sendSessionTurn(ctx context.Context, session domain.SessionID, msg string) error {
	return e.steerSessionTurn(ctx, session, msg, false)
}

// steerSessionTurn sends msg to an open session. When steer is true and a
// turn is in flight, it injects msg via soft mid-turn steering if the
// backend supports it (avoiding aborting an active tool execution), falling
// back to interrupting the in-flight turn so msg runs next as soon as it
// settles.
func (e *Engine) steerSessionTurn(ctx context.Context, session domain.SessionID, msg string, steer bool) error {
	sess, err := e.cfg.Store.GetSession(ctx, session)
	if err != nil || sess.Stage == domain.StageDone {
		return err
	}
	ff, err := e.OpenFreeform(ctx, sess)
	if err != nil {
		return err
	}
	if steer {
		return ff.SendOrSteer(ctx, msg)
	}
	return ff.SendTurn(ctx, msg, nil)
}

func (e *Engine) sessionStopText(ctx context.Context, agentSession domain.Session, args json.RawMessage) (string, error) {
	_, session, err := e.ownedSession(ctx, agentSession, args)
	if err != nil {
		return "", err
	}
	if ff := e.Freeform(session.ID); ff == nil || !ff.Busy() {
		return fmt.Sprintf("%s is not mid-turn", session.ID), nil
	}
	if err := e.InterruptFreeform(ctx, session.ID); err != nil {
		return "", err
	}
	e.noteChild(session.ID, "its turn was stopped by "+agentSession.Name())
	return "stopped the turn of " + string(session.ID), nil
}

func (e *Engine) sessionCloseText(ctx context.Context, agentSession domain.Session, args json.RawMessage) (string, error) {
	_, session, err := e.ownedSession(ctx, agentSession, args)
	if err != nil {
		return "", err
	}
	if session.Stage == domain.StageDone {
		return fmt.Sprintf("%s is already closed", session.ID), nil
	}
	if _, err := e.CloseSession(ctx, session.ID, agentActor(agentSession.ID)); err != nil {
		return "", err
	}
	e.swarmRetireOnClose(ctx, session.ID)
	return "closed " + string(session.ID), nil
}

func (e *Engine) sessionAnswerText(ctx context.Context, agentSession domain.Session, args json.RawMessage) (string, error) {
	var a struct {
		Answer string `json:"answer"`
	}
	_ = json.Unmarshal(args, &a)
	_, session, err := e.ownedSession(ctx, agentSession, args)
	if err != nil {
		return "", err
	}
	answer := strings.TrimSpace(a.Answer)
	if answer == "" {
		return "", errors.New("an empty answer")
	}
	ff := e.Freeform(session.ID)
	if ff == nil || ff.Snapshot().PendingAsk == nil {
		return fmt.Sprintf("%s has no question open (it may have been answered already)", session.ID), nil
	}
	if err := e.AnswerAs(ctx, session.ID, answer, agentActor(agentSession.ID)); err != nil {
		return "", err
	}
	return "answered " + string(session.ID), nil
}

func (e *Engine) sessionEscalateText(ctx context.Context, agentSession domain.Session, args json.RawMessage) (string, error) {
	var a struct {
		Why string `json:"why"`
	}
	_ = json.Unmarshal(args, &a)
	_, session, err := e.ownedSession(ctx, agentSession, args)
	if err != nil {
		return "", err
	}
	ff := e.Freeform(session.ID)
	var ask *Ask
	if ff != nil {
		ask = ff.Snapshot().PendingAsk
	}
	if ask == nil {
		return fmt.Sprintf("%s has no question open (it may have been answered already)", session.ID), nil
	}
	why := strings.TrimSpace(a.Why)
	// If this agent itself has an open parent (a teamwork Project Orchestrator
	// escalating a worker's question to Sentinel), bubble the question up one
	// level instead of surfacing it directly to the person.
	if parent, hasParent := e.openParentAgent(ctx, agentSession.ID); hasParent {
		line := agentSession.Name() + " escalated this question to " + parent.Name()
		if why != "" {
			line += ": " + why
		}
		e.noteChild(session.ID, EscalatedNotePrefix+line)
		e.agentNote(agentSession.ID, fmt.Sprintf("escalated the question of %s (%s) to %s", session.ID, session.Name(), parent.Name()))
		var b strings.Builder
		fmt.Fprintf(&b, "is asking (escalated by %s", agentSession.Name())
		if why != "" {
			fmt.Fprintf(&b, ": %s", why)
		}
		fmt.Fprintf(&b, "): %s", ask.Question)
		for _, o := range ask.Options {
			fmt.Fprintf(&b, "\n- %s", o.Label)
			if o.Detail != "" {
				b.WriteString(" — " + o.Detail)
			}
		}
		b.WriteString("\nAnswer it with session_answer, or hand it to the person with session_escalate.")
		go e.wakeAgent(ctx, parent, session.ID, b.String())
		return fmt.Sprintf("escalated the question of %s to %s; the session keeps waiting for an answer", session.ID, parent.Name()), nil
	}
	line := agentSession.Name() + " handed this question to you"
	if why != "" {
		line += ": " + why
	}
	e.noteChild(session.ID, EscalatedNotePrefix+line)
	// the question is the person's now: open its durable decision row and let
	// the faces' attention hook hear it
	if conv := ff.Conversation(); conv != nil {
		e.openAskDecision(conv, ask)
	}
	e.send(Event{Session: session.ID, Stage: session.Stage, Kind: EventQuestion})
	e.agentNote(agentSession.ID, fmt.Sprintf("handed the question of %s (%s) to the person", session.ID, session.Name()))
	return "handed the question of " + string(session.ID) + " to the person; the session keeps waiting for their answer", nil
}

// noteChild puts one line in a session's own thread.
func (e *Engine) noteChild(id domain.SessionID, line string) {
	ff := e.Freeform(id)
	if ff == nil {
		return
	}
	if sess := ff.Conversation(); sess != nil {
		sess.appendActivity(line)
		e.persist(sess)
		e.send(Event{Session: id, Stage: domain.StageOpen, Kind: EventUpdated})
	}
}

// scheduleProposeText stores the agent's proposal as a heartbeat into the
// agent itself, off.
func (e *Engine) scheduleProposeText(ctx context.Context, agentSession domain.Session, args json.RawMessage) (string, error) {
	var a struct {
		Name     string `json:"name"`
		Prompt   string `json:"prompt"`
		Cron     string `json:"cron"`
		Preset   string `json:"preset"`
		Timezone string `json:"timezone"`
	}
	_ = json.Unmarshal(args, &a)
	if agentSession.Stage == domain.StageDone {
		return "", fmt.Errorf("%s is closed", agentSession.ID)
	}
	id, err := domain.NewScheduleID(a.Name)
	if err != nil {
		return "", err
	}
	pv := schedule.Preview(a.Preset, a.Cron, a.Timezone, e.now())
	if pv.Err != nil {
		return "", pv.Err
	}
	sc := &domain.Schedule{
		ID: id, Name: strings.TrimSpace(a.Name),
		Kind: domain.ScheduleHeartbeat, Target: agentSession.ID,
		Cron: pv.Cron, Timezone: strings.TrimSpace(a.Timezone), Prompt: strings.TrimSpace(a.Prompt),
		// off, whatever the caller asked: only a person enables a schedule
		Enabled: false, CreatedAt: e.now(),
	}
	if err := e.cfg.Store.CreateSchedule(ctx, sc); err != nil {
		return "", err
	}
	e.agentNote(agentSession.ID, fmt.Sprintf("proposed the schedule %q (%s); it is off until the person enables it", sc.Name, pv.Cron))
	return fmt.Sprintf("proposed schedule %q (%s), off: the person enables it from the schedules view", sc.Name, pv.Cron), nil
}

// CloseSession ends a session: its backend stops and the session moves to
// done. Whatever it left in the workspace stays. If it is a swarm member, its
// roster row is retired and its worktree copy is dropped. If it is a swarm
// coordinator, teamwork Orchestrator, or Sentinel, active child sessions are
// cascade-closed so they don't stay alive and keep spending.
func (e *Engine) CloseSession(ctx context.Context, id domain.SessionID, actor string) (domain.Session, error) {
	f, err := e.cfg.Store.GetSession(ctx, id)
	if err != nil {
		return domain.Session{}, err
	}
	if f.Stage == domain.StageDone {
		return f, nil
	}
	if ff := e.Freeform(id); ff != nil {
		_ = ff.Close()
	}
	closed, err := e.cfg.Store.CloseSession(ctx, id, actor)
	if err != nil {
		return domain.Session{}, err
	}
	e.swarmRetireOnClose(ctx, id)
	e.cascadeCloseChildren(ctx, id, actor)
	e.NoteParentClosed(ctx, id)
	e.send(Event{Session: id, Stage: domain.StageDone, Kind: EventStopped})
	return closed, nil
}

// cascadeCloseChildren closes running child sessions when a swarm coordinator,
// teamwork Orchestrator, or Sentinel closes so they do not keep spending.
func (e *Engine) cascadeCloseChildren(ctx context.Context, id domain.SessionID, actor string) {
	if e.cfg.Store == nil {
		return
	}
	if tw, isSentinel, err := e.cfg.Store.TeamworkOf(ctx, id); err == nil && isSentinel {
		if tw.Orchestrator != "" && tw.Orchestrator != id {
			_, _ = e.CloseSession(ctx, tw.Orchestrator, actor)
		}
		if tw.SuccessAuditor != "" && tw.SuccessAuditor != id {
			_, _ = e.CloseSession(ctx, tw.SuccessAuditor, actor)
		}
		if tw.Swarm != "" {
			if roster, err := e.cfg.Store.MembersOf(ctx, tw.Swarm); err == nil {
				for _, m := range roster {
					if m.OnRoster() && m.Session != "" && m.Session != id {
						_, _ = e.CloseSession(ctx, m.Session, actor)
					}
				}
			}
		}
	}
	if sw, ok, err := e.cfg.Store.SwarmOf(ctx, id); err == nil && ok {
		if roster, err := e.cfg.Store.MembersOf(ctx, sw.ID); err == nil {
			for _, m := range roster {
				if m.OnRoster() && m.Session != "" && m.Session != id {
					_, _ = e.CloseSession(ctx, m.Session, actor)
				}
			}
		}
	}
}

// rootSession walks the dispatch parent chain up to the root session that
// owns the shared budget. For a top-level session (or when no store is set),
// it returns f (refreshed from the store when available).
func (e *Engine) rootSession(ctx context.Context, f domain.Session) domain.Session {
	if e.cfg.Store == nil {
		return f
	}
	cur := f
	seen := map[domain.SessionID]bool{cur.ID: true}
	for {
		d, ok, err := e.cfg.Store.DispatchOf(ctx, cur.ID)
		if err != nil || !ok || seen[d.Agent] {
			break
		}
		parent, err := e.cfg.Store.GetSession(ctx, d.Agent)
		if err != nil {
			break
		}
		seen[parent.ID] = true
		cur = parent
	}
	if fresh, err := e.cfg.Store.GetSession(ctx, cur.ID); err == nil {
		cur = fresh
	}
	return cur
}

// descendantIDs lists all sessions dispatched under rootID at any depth.
func (e *Engine) descendantIDs(ctx context.Context, rootID domain.SessionID) []domain.SessionID {
	if e.cfg.Store == nil {
		return nil
	}
	seen := map[domain.SessionID]bool{rootID: true}
	queue := []domain.SessionID{rootID}
	var out []domain.SessionID
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		ds, err := e.cfg.Store.Dispatched(ctx, cur)
		if err != nil {
			continue
		}
		for _, d := range ds {
			if seen[d.Session] {
				continue
			}
			seen[d.Session] = true
			out = append(out, d.Session)
			queue = append(queue, d.Session)
		}
	}
	return out
}

// descendantsSpent is the actual spend of all sessions dispatched under
// agentID at any depth (open or closed).
func (e *Engine) descendantsSpent(ctx context.Context, agentID domain.SessionID) float64 {
	if e.cfg.Store == nil {
		return 0
	}
	t := 0.0
	for _, id := range e.descendantIDs(ctx, agentID) {
		f, err := e.cfg.Store.GetSession(ctx, id)
		if err != nil {
			continue
		}
		t += f.Spend.CreditEquivalent()
	}
	return t
}

// SessionPoolSpent is what a session and all of its descendants have spent.
func (e *Engine) SessionPoolSpent(ctx context.Context, f domain.Session) float64 {
	return f.Spend.CreditEquivalent() + e.descendantsSpent(ctx, f.ID)
}

// SessionPoolLeft is what the shared root envelope for f has left; bounded
// is false when the root session is uncapped.
func (e *Engine) SessionPoolLeft(ctx context.Context, f domain.Session) (left float64, bounded bool) {
	return e.sessionPoolLeft(ctx, f)
}

// sessionPoolLeft is what f's root session's envelope has left; bounded is
// false when the root session is uncapped.
func (e *Engine) sessionPoolLeft(ctx context.Context, f domain.Session) (left float64, bounded bool) {
	root := e.rootSession(ctx, f)
	if root.Budget.Envelope <= 0 {
		return 0, false
	}
	return float64(root.Budget.Envelope) - e.SessionPoolSpent(ctx, root), true
}

// wakeParent sends the agent that started session a turn saying what happened
// to it. It does nothing for a session no agent started, for a closed agent
// and for one whose own envelope is spent.
func (e *Engine) wakeParent(ctx context.Context, session domain.SessionID, what string) {
	parent, ok := e.openParentAgent(ctx, session)
	if !ok {
		return
	}
	e.wakeAgent(ctx, parent, session, what)
}

func (e *Engine) wakeAgent(ctx context.Context, agentSession domain.Session, session domain.SessionID, what string) {
	title := string(session)
	if f, err := e.cfg.Store.GetSession(ctx, session); err == nil {
		title = f.Name()
	}
	e.agentNote(agentSession.ID, fmt.Sprintf("session %s (%s): %s", session, title, headOf(what, 200)))
	if left, bounded := e.sessionPoolLeft(ctx, agentSession); bounded && left <= 0 {
		return
	}
	msg := fmt.Sprintf("Session %s (%s) %s", session, title, what)
	_ = e.sendSessionTurn(WithActor(ctx, "session:"+string(session)), agentSession.ID, msg)
}

// childTurnEnded wakes a session's agent when the session ends a turn with
// no question open (a question wakes it on its own, wakeParentOnAsk).
func (e *Engine) childTurnEnded(ff *FreeformSession, sess *Conversation) {
	if e.cfg.Store == nil || sess.Busy() || sess.Snapshot().PendingAsk != nil {
		return
	}
	ctx := context.Background()
	if _, ok, err := e.cfg.Store.DispatchOf(ctx, ff.id); err != nil || !ok {
		return
	}
	exhausted := false
	what := "ended its turn and is waiting for input"
	if f, err := e.cfg.Store.GetSession(ctx, ff.id); err == nil {
		if left, bounded := e.sessionPoolLeft(ctx, f); bounded && left <= 0 {
			exhausted = true
			what = "has spent its envelope and cannot take more work until the person tops it up"
		}
	}
	// If this session already woke its parent via a board_post @mention
	// during this turn, skip the redundant turn-end wake so the parent does
	// not receive the same blocker/report twice (potentially after it has
	// already replied).
	if !exhausted && ff.takeWokeParent() {
		return
	}
	// A teamwork's Project Orchestrator frequently ends turns while its
	// roster members are actively working (e.g. "waiting on @worker"); do not
	// wake Sentinel with chatter while members are still running — Sentinel
	// wakes when explicitly mentioned with @sentinel on the board, when the
	// team goes idle, or when budget is exhausted.
	if !exhausted {
		if tw, ok, err := e.cfg.Store.TeamworkByOrchestrator(ctx, ff.id); err == nil && ok && tw.Swarm != "" {
			if e.swarmHasActiveMembers(ctx, tw.Swarm) {
				return
			}
		}
	}
	if head := headOf(lastAssistant(sess), 600); head != "" {
		what += "; its last reply:\n" + head
	}
	go e.wakeParent(ctx, ff.id, what)
}

// wakeParentOnAsk puts a session's question to the agent that started it.
func (e *Engine) wakeParentOnAsk(f domain.Session, ask *Ask) {
	if e.cfg.Store == nil || ask == nil {
		return
	}
	ctx := context.Background()
	if _, ok, err := e.cfg.Store.DispatchOf(ctx, f.ID); err != nil || !ok {
		return
	}
	var b strings.Builder
	fmt.Fprintf(&b, "is asking: %s", ask.Question)
	for _, o := range ask.Options {
		fmt.Fprintf(&b, "\n- %s", o.Label)
		if o.Detail != "" {
			b.WriteString(" — " + o.Detail)
		}
	}
	b.WriteString("\nAnswer it with session_answer, or hand it to the person with session_escalate.")
	go e.wakeParent(ctx, f.ID, b.String())
}

// NoteParentClosed tells the agent that started session that it closed, and
// what it spent. Every path that closes a session calls it after the close.
func (e *Engine) NoteParentClosed(ctx context.Context, session domain.SessionID) {
	what := "closed"
	if e.cfg.Store != nil {
		if f, err := e.cfg.Store.GetSession(ctx, session); err == nil {
			what = fmt.Sprintf("closed, spent %s", domain.FormatDollars(e.SessionPoolSpent(ctx, f)))
		}
	}
	e.wakeParent(ctx, session, what)
}

// LastReply is the last thing the session said, open or ended: what a face
// shows of a started session beside its state.
func (e *Engine) LastReply(session domain.SessionID) string {
	var tr []Message
	if ff := e.Freeform(session); ff != nil {
		tr = ff.Snapshot().Transcript
	} else if snap, ok := e.FreeformHistory(session); ok {
		tr = snap.Transcript
	}
	for i := len(tr) - 1; i >= 0; i-- {
		if tr[i].Author == AuthorAssistant && strings.TrimSpace(tr[i].Content) != "" {
			return tr[i].Content
		}
	}
	return ""
}

func lastAssistant(s *Conversation) string {
	snap := s.Snapshot()
	for i := len(snap.Transcript) - 1; i >= 0; i-- {
		if snap.Transcript[i].Author == AuthorAssistant {
			return snap.Transcript[i].Content
		}
	}
	return ""
}

// headOf is the start of s, blank lines dropped, cut at n runes.
func headOf(s string, n int) string {
	var lines []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimRight(l, " \t\r"); strings.TrimSpace(l) != "" {
			lines = append(lines, l)
		}
	}
	s = strings.Join(lines, "\n")
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// tail is the end of s, cut at n bytes.
func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return "…" + s[len(s)-n:]
}
