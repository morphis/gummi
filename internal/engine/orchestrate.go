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
			"Start a session: a coding agent of its own in this same workspace, opened with your prompt. Its "+
				"envelope comes out of your own and is held while it is open. Needs the person's standing allowance; "+
				"refused without it and past your pool. Returns the session's id.",
			map[string]any{
				"prompt":   str("The session's opening turn: what to do, and anything it needs to know. Its first line is its title unless title is given."),
				"title":    str("A short title for the session."),
				"envelope": map[string]any{"type": "integer", "description": "The session's budget in credits (cents), carved from yours."},
				"backend":  str("The agent the session runs on (claude, copilot, opencode, antigravity, codex); empty for the workspace default."),
				"model":    str("The model it runs on; empty for that agent's default."),
			}, "prompt", "envelope"),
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
		mkTool(sessionAnswerToolName,
			"Answer the question a session you started is waiting on: one of its options' labels, or your own words.",
			map[string]any{"session": session, "answer": str("The answer.")}, "session", "answer"),
		mkTool(sessionEscalateToolName,
			"Hand the question a session you started is waiting on to the person, when it is theirs to decide. The "+
				"session keeps waiting; the person answers it on the session itself.",
			map[string]any{"session": session, "why": str("One line on why this is the person's call.")}, "session"),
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

const agentToolHint = `You work in the person's one workspace, beside the other sessions in it; work in its checkouts as they are, and make a git worktree or clone only when the person asks for one or agrees to it. You may hand work to sessions of your own: session_start opens one with a prompt and an envelope out of your own, in this same workspace, with whatever git, gh and credentials its environment has. Tell it where to work, and whether the person wants it in a worktree. Watch them with session_list and session_status, steer them with session_send, interrupt a turn with session_stop and close one with session_close when you are done with it. A session's questions come to you first: answer it with session_answer, or hand it to the person with session_escalate when it is theirs to decide. You are woken with a turn when a session you started ends a turn, asks a question, spends its envelope or closes. What each spends, and its envelope while it is open, comes out of your own envelope; you cannot raise yours or theirs. schedule_propose proposes a schedule that wakes you on a cadence; the person enables it.`

const agentToolHintNoAllowance = ` The person has turned off your allowance to start sessions: session_start is refused until they turn it back on from your session, so say what you would start and why, and wait.`

// handleAgentTool serves an agent's tools.
func (e *Engine) handleAgentTool(s *Conversation, tc *agent.ToolCall) {
	f := s.Session
	if f.IsChild() {
		e.resolveNow(s, tc.ID, tc.Name+" is a session tool: this session was started by another session")
		return
	}
	ctx := WithActor(context.Background(), agentActor(f.ID))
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
		Prompt   string `json:"prompt"`
		Title    string `json:"title"`
		Envelope int    `json:"envelope"`
		Backend  string `json:"backend"`
		Model    string `json:"model"`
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
	case a.Envelope <= 0:
		return "", errors.New("a session needs an envelope above zero, carved from yours")
	case agentSession.Budget.Envelope <= 0:
		return "", errors.New("a session's envelope comes out of yours, and you have none: ask the person to give you one")
	}
	if left, _ := e.sessionPoolLeft(ctx, agentSession); float64(a.Envelope) > left {
		return "", fmt.Errorf("an envelope of %s is more than the %s your pool has left, with your open sessions' envelopes held",
			domain.FormatDollars(float64(a.Envelope)), domain.FormatDollars(max(0, left)))
	}
	if a.Backend != "" || a.Model != "" {
		if err := CheckSessionModel(strings.TrimSpace(a.Backend), strings.TrimSpace(a.Model)); err != nil {
			return "", err
		}
	}
	child, err := sessionmint.Mint(ctx, e.cfg.Store, e.cfg.Workspace, sessionmint.Input{
		Description:    prompt,
		Title:          strings.TrimSpace(a.Title),
		Envelope:       a.Envelope,
		SessionBackend: strings.TrimSpace(a.Backend),
		SessionModel:   strings.TrimSpace(a.Model),
		Dispatch:       &state.Dispatch{Agent: agentSession.ID, Envelope: a.Envelope, CreatedAt: e.now()},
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
	e.agentNote(agentSession.ID, fmt.Sprintf("started session %s (%s) with an envelope of %s",
		child.ID, child.Name(), domain.FormatDollars(float64(a.Envelope))))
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
		return d, session, fmt.Errorf("%s is not a session you started", session.ID)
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
	return fmt.Sprintf("%s %s: %s, spent %s of %s", v.Session, v.Title, st,
		domain.FormatDollars(v.Spent), domain.FormatDollars(v.Envelope))
}

func (e *Engine) childView(ctx context.Context, d state.Dispatch, session domain.Session) ChildView {
	v := ChildView{
		Session: session.ID, Title: session.Name(), Closed: session.Stage == domain.StageDone,
		Spent: e.SessionPoolSpent(ctx, session), Envelope: float64(d.Envelope),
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
	if left, bounded := e.sessionPoolLeft(ctx, session); bounded && left <= 0 {
		return "", fmt.Errorf("%s has spent its envelope of %s", session.ID, domain.FormatDollars(float64(session.Budget.Envelope)))
	}
	if left, bounded := e.sessionPoolLeft(ctx, agentSession); bounded && left < 0 {
		return "", fmt.Errorf("your own envelope of %s is spent: ask the person to top it up", domain.FormatDollars(float64(agentSession.Budget.Envelope)))
	}
	if err := e.sendSessionTurn(ctx, session.ID, text); err != nil {
		return "", err
	}
	return "sent to " + string(session.ID), nil
}

// sendSessionTurn sends msg as the next turn of an open session, opening
// its backend if none is up.
func (e *Engine) sendSessionTurn(ctx context.Context, session domain.SessionID, msg string) error {
	sess, err := e.cfg.Store.GetSession(ctx, session)
	if err != nil || sess.Stage == domain.StageDone {
		return err
	}
	ff, err := e.OpenFreeform(ctx, sess)
	if err != nil {
		return err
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
	if ff == nil || ff.Snapshot().PendingAsk == nil {
		return fmt.Sprintf("%s has no question open (it may have been answered already)", session.ID), nil
	}
	line := agentSession.Name() + " handed this question to you"
	if why := strings.TrimSpace(a.Why); why != "" {
		line += ": " + why
	}
	e.noteChild(session.ID, EscalatedNotePrefix+line)
	// the question is the person's now: the faces' attention hook hears it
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
// done. Whatever it left in the workspace stays. The session that started
// it hears of it.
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
	e.NoteParentClosed(ctx, id)
	e.send(Event{Session: id, Stage: domain.StageDone, Kind: EventStopped})
	return closed, nil
}

// SessionPoolSpent is what a session's envelope has paid: its own spend,
// and for an agent what its sessions hold — each open one's envelope (or
// its spend, past it), each closed one's spend.
func (e *Engine) SessionPoolSpent(ctx context.Context, f domain.Session) float64 {
	return f.Spend.CreditEquivalent() + e.childrenHeld(ctx, f.ID)
}

// sessionPoolLeft is what a session's envelope has left; bounded is false
// for an uncapped one.
func (e *Engine) sessionPoolLeft(ctx context.Context, f domain.Session) (left float64, bounded bool) {
	if f.Budget.Envelope <= 0 {
		return 0, false
	}
	return float64(f.Budget.Envelope) - e.SessionPoolSpent(ctx, f), true
}

// childrenHeld is what an agent's sessions hold of its pool.
func (e *Engine) childrenHeld(ctx context.Context, agentID domain.SessionID) float64 {
	if e.cfg.Store == nil {
		return 0
	}
	ds, err := e.cfg.Store.Dispatched(ctx, agentID)
	if err != nil {
		return 0
	}
	t := 0.0
	for _, d := range ds {
		f, err := e.cfg.Store.GetSession(ctx, d.Session)
		if err != nil {
			// a removed session's envelope is what it may have spent
			t += float64(d.Envelope)
			continue
		}
		t += heldFor(d, f)
	}
	return t
}

// heldFor is what one session holds of its agent's pool: its spend once
// closed, and while open the most of its envelope then, its envelope now
// and what it spent.
func heldFor(d state.Dispatch, f domain.Session) float64 {
	spent := f.Spend.CreditEquivalent()
	if f.Stage == domain.StageDone {
		return spent
	}
	return max(float64(d.Envelope), float64(f.Budget.Envelope), spent)
}

// checkDispatchedRaise refuses raising a session an agent started past
// what its agent's pool has left: a person tops the agent up first.
func (e *Engine) checkDispatchedRaise(ctx context.Context, f domain.Session, to int) error {
	if e.cfg.Store == nil || f.Stage == domain.StageDone {
		return nil
	}
	d, ok, err := e.cfg.Store.DispatchOf(ctx, f.ID)
	if err != nil || !ok {
		return nil
	}
	agentSession, err := e.cfg.Store.GetSession(ctx, d.Agent)
	if err != nil {
		return nil
	}
	if to == 0 && agentSession.Budget.Envelope <= 0 {
		return nil
	}
	if to == 0 {
		return fmt.Errorf("%s was started by %s, which holds its envelope: it cannot be left uncapped", f.Name(), agentSession.Name())
	}
	next := f
	next.Budget.Envelope = to
	inc := heldFor(d, next) - heldFor(d, f)
	if inc <= 0 {
		return nil
	}
	left, bounded := e.sessionPoolLeft(ctx, agentSession)
	if !bounded || inc <= left {
		return nil
	}
	return fmt.Errorf("%s started %s, and its pool has %s left, not the %s more this needs: top %s up first",
		agentSession.Name(), f.Name(), domain.FormatDollars(max(0, left)), domain.FormatDollars(inc), agentSession.Name())
}

// wakeParent sends the agent that started session a turn saying what happened
// to it. It does nothing for a session no agent started, for a closed agent
// and for one whose own envelope is spent.
func (e *Engine) wakeParent(ctx context.Context, session domain.SessionID, what string) {
	if e.cfg.Store == nil {
		return
	}
	rec, ok, err := e.cfg.Store.DispatchOf(ctx, session)
	if err != nil || !ok {
		return
	}
	agentSession, err := e.cfg.Store.GetSession(ctx, rec.Agent)
	if err != nil || agentSession.Stage == domain.StageDone {
		return
	}
	title := string(session)
	if f, err := e.cfg.Store.GetSession(ctx, session); err == nil {
		title = f.Name()
	}
	e.agentNote(rec.Agent, fmt.Sprintf("session %s (%s): %s", session, title, headOf(what, 200)))
	if left, bounded := e.sessionPoolLeft(ctx, agentSession); bounded && left < 0 {
		return
	}
	msg := fmt.Sprintf("Session %s (%s) %s", session, title, what)
	_ = e.sendSessionTurn(WithActor(ctx, "session:"+string(session)), rec.Agent, msg)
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
	what := "ended its turn and is waiting for input"
	if f, err := e.cfg.Store.GetSession(ctx, ff.id); err == nil {
		if left, bounded := e.sessionPoolLeft(ctx, f); bounded && left <= 0 {
			what = "has spent its envelope and cannot take more work until the person tops it up"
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
