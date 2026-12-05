package engine

// An agent orchestrates sessions in a person's repositories (DESIGN §29):
// it starts one with a prompt and an envelope carved out of its own pool,
// reads what it is doing, steers it, stops its turn, answers its questions
// or hands them to the person, and closes it. Sessions do the work; an
// agent never writes into a repository itself, and no session starts
// another. Everything here answers only for the sessions the calling agent
// started, and starting one needs the person's standing allowance.
//
// gummi still decides two things and nothing else: money — a child's
// envelope comes out of its agent's pool, and no agent raises its own —
// and the person's say — the allowance, and a question the agent cannot
// settle reaching them. How a session plans, branches, commits, pushes or
// opens a pull request is its own harness's business, on whatever its
// environment is set up for.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/cardmint"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/schedule"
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
	card := str("The session's id, as session_start returned it or session_list lists it.")
	return []agent.ToolDef{
		mkTool(sessionStartToolName,
			"Start a session in one of the person's repositories: a coding agent on a branch and worktree of its own, "+
				"opened with your prompt. Its envelope comes out of your own and is held while it is open. Needs the "+
				"person's standing allowance; refused without it, past your pool, and for a repository the workspace "+
				"does not configure. Returns the session's id.",
			map[string]any{
				"prompt":   str("The session's opening turn: what to do, and anything it needs to know. Its first line is its title unless title is given."),
				"title":    str("A short title for the session."),
				"repo":     str("A configured repository's name; empty for the workspace default."),
				"envelope": map[string]any{"type": "integer", "description": "The session's budget in credits (cents), carved from yours."},
				"backend":  str("The agent the session runs on (claude, copilot, opencode); empty for the workspace default."),
				"model":    str("The model it runs on; empty for that agent's default."),
			}, "prompt", "envelope"),
		mkTool(sessionListToolName,
			"The sessions you started: each one's title, state, whether it is mid-turn or waiting on a question, and its spend against its envelope.",
			map[string]any{}),
		mkTool(sessionStatusToolName,
			"One session you started, in full: its state, spend, working directory (read its files and run git there "+
				"yourself for its diff), its open question and the tail of its conversation.",
			map[string]any{"card": card, "turns": map[string]any{"type": "integer", "description": "How many of its latest messages to include (default 6)."}},
			"card"),
		mkTool(sessionSendToolName,
			"Send a turn into a session you started: the next piece of work, or a correction. Queued behind a turn in "+
				"flight. Refused for a closed session, one that has spent its envelope, and while your own is spent.",
			map[string]any{"card": card, "text": str("The message.")}, "card", "text"),
		mkTool(sessionStopToolName,
			"Interrupt the turn a session you started is taking. It stays open and keeps what it wrote.",
			map[string]any{"card": card}, "card"),
		mkTool(sessionCloseToolName,
			"Close a session you started: its turn stops, its worktree is removed and its branch stays where it is. "+
				"Close a session only when what it did is on its branch (or pushed, or not wanted).",
			map[string]any{"card": card}, "card"),
		mkTool(sessionAnswerToolName,
			"Answer the question a session you started is waiting on: one of its options' labels, or your own words.",
			map[string]any{"card": card, "answer": str("The answer.")}, "card", "answer"),
		mkTool(sessionEscalateToolName,
			"Hand the question a session you started is waiting on to the person, when it is theirs to decide. The "+
				"session keeps waiting; the person answers it on the session's card.",
			map[string]any{"card": card, "why": str("One line on why this is the person's call.")}, "card"),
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

const agentToolHint = `This card is an agent: it works in a home of its own and orchestrates sessions in the person's repositories. You never write into a repository yourself — you start a session there with session_start (a prompt and an envelope out of your own), and that session's coding agent does the work on its own branch and worktree, with whatever git, gh and credentials its environment has. Watch them with session_list and session_status (its working directory is readable: run git there for its diff), steer them with session_send, interrupt a turn with session_stop and close one with session_close when you are done with it. A session's questions come to you first: answer it with session_answer, or hand it to the person with session_escalate when it is theirs to decide. You are woken with a turn when a session you started ends a turn, asks a question, spends its envelope or closes. What each spends, and its envelope while it is open, comes out of your own envelope; you cannot raise yours or theirs. schedule_propose proposes a schedule that wakes you on a cadence; the person enables it.`

const agentToolHintNoAllowance = ` The person has not yet allowed you to start sessions: session_start is refused until they turn that on from your card, so say what you would start and why, and wait.`

// handleAgentTool serves an agent's tools.
func (e *Engine) handleAgentTool(s *Session, tc *agent.ToolCall) {
	f := s.Feature
	if !f.Home || f.IsChild() {
		e.resolveNow(s, tc.ID, tc.Name+" is an agent's tool: this card is not an agent")
		return
	}
	ctx := WithActor(context.Background(), agentActor(f.ID))
	if fresh, err := e.cfg.Store.GetFeature(ctx, f.ID); err == nil {
		f = fresh
	}
	var out string
	var err error
	switch tc.Name {
	case sessionStartToolName:
		out, err = e.sessionStartText(ctx, f, tc.Args)
	case sessionListToolName:
		out, err = e.sessionListText(ctx, f)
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
func agentActor(id domain.FeatureID) string { return "agent:" + string(id) }

// MayStartSessions reports whether a person allowed the agent id to start
// sessions.
func (e *Engine) MayStartSessions(ctx context.Context, id domain.FeatureID) bool {
	if e.cfg.Store == nil {
		return false
	}
	ok, err := e.cfg.Store.MayStartSessions(ctx, id)
	return err == nil && ok
}

// SetMayStartSessions is a person giving an agent the standing allowance
// to start sessions, or taking it back. The agent's next spawn is told;
// a live one hears it now.
func (e *Engine) SetMayStartSessions(ctx context.Context, id domain.FeatureID, allow bool) error {
	f, err := e.cfg.Store.GetFeature(ctx, id)
	if err != nil {
		return err
	}
	if !f.Home {
		return fmt.Errorf("%s is not an agent: only an agent starts sessions", f.Name())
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
func (e *Engine) agentNote(id domain.FeatureID, line string) {
	ff := e.Freeform(id)
	if ff == nil {
		return
	}
	if sess := ff.Session(); sess != nil {
		sess.appendActivity(DispatchNotePrefix + line)
		e.persist(sess)
		e.send(Event{Feature: id, Stage: domain.StageOpen, Kind: EventUpdated})
	}
}

// sessionStartText mints a session for the agent and opens it with the
// agent's prompt.
func (e *Engine) sessionStartText(ctx context.Context, agentCard domain.Feature, args json.RawMessage) (string, error) {
	var a struct {
		Prompt   string `json:"prompt"`
		Title    string `json:"title"`
		Repo     string `json:"repo"`
		Envelope int    `json:"envelope"`
		Backend  string `json:"backend"`
		Model    string `json:"model"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return "", fmt.Errorf("arguments: %w", err)
	}
	prompt := strings.TrimSpace(a.Prompt)
	switch {
	case agentCard.Stage == domain.StageDone:
		return "", errors.New("this agent is closed")
	case !e.MayStartSessions(ctx, agentCard.ID):
		return "", errors.New("the person has not allowed this agent to start sessions; they turn that on from your card")
	case prompt == "":
		return "", errors.New("a session needs a prompt")
	case a.Envelope <= 0:
		return "", errors.New("a session needs an envelope above zero, carved from yours")
	case agentCard.Budget.Envelope <= 0:
		return "", errors.New("a session's envelope comes out of yours, and you have none: ask the person to give you one")
	}
	if left, _ := e.sessionPoolLeft(ctx, agentCard); float64(a.Envelope) > left {
		return "", fmt.Errorf("an envelope of %s is more than the %s your pool has left, with your open sessions' envelopes held",
			domain.FormatDollars(float64(a.Envelope)), domain.FormatDollars(max(0, left)))
	}
	if a.Backend != "" || a.Model != "" {
		if err := CheckSessionModel(strings.TrimSpace(a.Backend), strings.TrimSpace(a.Model)); err != nil {
			return "", err
		}
	}
	child, err := cardmint.Mint(ctx, e.cfg.Store, e.cfg.Workspace, cardmint.Input{
		Description:    prompt,
		Title:          strings.TrimSpace(a.Title),
		Envelope:       a.Envelope,
		SessionBackend: strings.TrimSpace(a.Backend),
		SessionModel:   strings.TrimSpace(a.Model),
		Repo:           strings.TrimSpace(a.Repo),
		RequireRepo:    e.RequireRepo,
		Unattended:     true,
		Dispatch:       &state.Dispatch{Agent: agentCard.ID, Envelope: a.Envelope, CreatedAt: e.now()},
	})
	if err != nil {
		return "", err
	}
	e.send(Event{Feature: child.ID, Stage: child.Stage, Kind: EventCardCreated})
	ff, err := e.OpenFreeform(ctx, child)
	if err != nil {
		return "", fmt.Errorf("started %s but could not open it: %w", child.ID, err)
	}
	if err := ff.KickoffWith(ctx, prompt); err != nil {
		return "", fmt.Errorf("started %s but could not send its prompt: %w", child.ID, err)
	}
	where := "the default repository"
	if child.Repo != "" {
		where = child.Repo
	}
	e.agentNote(agentCard.ID, fmt.Sprintf("started session %s (%s) in %s with an envelope of %s",
		child.ID, child.Name(), where, domain.FormatDollars(float64(a.Envelope))))
	return fmt.Sprintf("started session %s (%s) in %s; you are woken when it ends its turn", child.ID, child.Name(), where), nil
}

// ownedSession reads the session the card argument names, refusing one
// agentCard did not start.
func (e *Engine) ownedSession(ctx context.Context, agentCard domain.Feature, args json.RawMessage) (state.Dispatch, domain.Feature, error) {
	var a struct {
		Card string `json:"card"`
	}
	_ = json.Unmarshal(args, &a)
	id := strings.TrimSpace(a.Card)
	if id == "" {
		return state.Dispatch{}, domain.Feature{}, errors.New("name the session: card")
	}
	card, err := e.cfg.Store.ResolveFeature(ctx, id)
	if err != nil {
		return state.Dispatch{}, domain.Feature{}, fmt.Errorf("%q is not a session you started", id)
	}
	d, ok, err := e.cfg.Store.DispatchOf(ctx, card.ID)
	if err != nil {
		return d, card, err
	}
	if !ok || d.Agent != agentCard.ID {
		return d, card, fmt.Errorf("%s is not a session you started", card.ID)
	}
	return d, card, nil
}

// ChildView is one session an agent started, as every face reads it: the
// agent's session_list, the board and the agent's card head all derive it
// here, so they cannot disagree about the same child.
type ChildView struct {
	Card  domain.FeatureID
	Title string
	// Closed is a session at its end; Gone one whose card was removed.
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
		return fmt.Sprintf("%s: gone", v.Card)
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
	return fmt.Sprintf("%s %s: %s, spent %s of %s", v.Card, v.Title, st,
		domain.FormatDollars(v.Spent), domain.FormatDollars(v.Envelope))
}

func (e *Engine) childView(ctx context.Context, d state.Dispatch, card domain.Feature) ChildView {
	v := ChildView{
		Card: card.ID, Title: card.Name(), Closed: card.Stage == domain.StageDone,
		Spent: e.SessionPoolSpent(ctx, card), Envelope: float64(d.Envelope),
	}
	if ff := e.Freeform(card.ID); ff != nil {
		v.Working = ff.Busy()
		v.Asking = ff.Snapshot().PendingAsk != nil
	}
	if left, ok := e.sessionPoolLeft(ctx, card); ok && left <= 0 && !v.Closed {
		v.Exhausted = true
	}
	return v
}

// ChildViews lists the sessions agent started, oldest first.
func (e *Engine) ChildViews(ctx context.Context, agentID domain.FeatureID) []ChildView {
	if e.cfg.Store == nil {
		return nil
	}
	ds, err := e.cfg.Store.Dispatched(ctx, agentID)
	if err != nil {
		return nil
	}
	out := make([]ChildView, 0, len(ds))
	for _, d := range ds {
		card, err := e.cfg.Store.GetFeature(ctx, d.Card)
		if err != nil {
			out = append(out, ChildView{Card: d.Card, Gone: true, Envelope: float64(d.Envelope)})
			continue
		}
		out = append(out, e.childView(ctx, d, card))
	}
	return out
}

// StartedBy names the agent that started card; ok is false for a card no
// agent started.
func (e *Engine) StartedBy(ctx context.Context, card domain.FeatureID) (domain.FeatureID, bool) {
	if e.cfg.Store == nil {
		return "", false
	}
	d, ok, err := e.cfg.Store.DispatchOf(ctx, card)
	if err != nil || !ok {
		return "", false
	}
	return d.Agent, true
}

func (e *Engine) sessionListText(ctx context.Context, agentCard domain.Feature) (string, error) {
	views := e.ChildViews(ctx, agentCard.ID)
	if len(views) == 0 {
		return "you have started no sessions", nil
	}
	lines := make([]string, 0, len(views))
	for _, v := range views {
		lines = append(lines, v.Line())
	}
	return strings.Join(lines, "\n"), nil
}

func (e *Engine) sessionStatusText(ctx context.Context, agentCard domain.Feature, args json.RawMessage) (string, error) {
	d, card, err := e.ownedSession(ctx, agentCard, args)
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
	b.WriteString(e.childView(ctx, d, card).Line())
	if card.Repo != "" {
		fmt.Fprintf(&b, "\nrepository: %s", card.Repo)
	}
	if card.Stage != domain.StageDone {
		if dir, err := e.WorkDir(ctx, card); err == nil {
			fmt.Fprintf(&b, "\nworking directory: %s (branch %s)", dir, card.BranchName())
		}
	}
	var tr []Message
	if ff := e.Freeform(card.ID); ff != nil {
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
	} else if snap, ok := e.FreeformHistory(card.ID); ok {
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

func (e *Engine) sessionSendText(ctx context.Context, agentCard domain.Feature, args json.RawMessage) (string, error) {
	var a struct {
		Text string `json:"text"`
	}
	_ = json.Unmarshal(args, &a)
	_, card, err := e.ownedSession(ctx, agentCard, args)
	if err != nil {
		return "", err
	}
	text := strings.TrimSpace(a.Text)
	switch {
	case text == "":
		return "", errors.New("an empty message")
	case card.Stage == domain.StageDone:
		return "", fmt.Errorf("%s is closed", card.ID)
	}
	if left, bounded := e.sessionPoolLeft(ctx, card); bounded && left <= 0 {
		return "", fmt.Errorf("%s has spent its envelope of %s", card.ID, domain.FormatDollars(float64(card.Budget.Envelope)))
	}
	if left, bounded := e.sessionPoolLeft(ctx, agentCard); bounded && left < 0 {
		return "", fmt.Errorf("your own envelope of %s is spent: ask the person to top it up", domain.FormatDollars(float64(agentCard.Budget.Envelope)))
	}
	if err := e.sendSessionTurn(ctx, card.ID, text); err != nil {
		return "", err
	}
	return "sent to " + string(card.ID), nil
}

// sendSessionTurn sends msg as the next turn of an open session, opening
// its backend if none is up.
func (e *Engine) sendSessionTurn(ctx context.Context, session domain.FeatureID, msg string) error {
	sess, err := e.cfg.Store.GetFeature(ctx, session)
	if err != nil || sess.Stage == domain.StageDone {
		return err
	}
	ff, err := e.OpenFreeform(ctx, sess)
	if err != nil {
		return err
	}
	return ff.SendTurn(ctx, msg, nil)
}

func (e *Engine) sessionStopText(ctx context.Context, agentCard domain.Feature, args json.RawMessage) (string, error) {
	_, card, err := e.ownedSession(ctx, agentCard, args)
	if err != nil {
		return "", err
	}
	if ff := e.Freeform(card.ID); ff == nil || !ff.Busy() {
		return fmt.Sprintf("%s is not mid-turn", card.ID), nil
	}
	if err := e.InterruptFreeform(ctx, card.ID); err != nil {
		return "", err
	}
	e.noteChild(card.ID, "its turn was stopped by "+agentCard.Name())
	return "stopped the turn of " + string(card.ID), nil
}

func (e *Engine) sessionCloseText(ctx context.Context, agentCard domain.Feature, args json.RawMessage) (string, error) {
	_, card, err := e.ownedSession(ctx, agentCard, args)
	if err != nil {
		return "", err
	}
	if card.Stage == domain.StageDone {
		return fmt.Sprintf("%s is already closed", card.ID), nil
	}
	if _, err := e.CloseSession(ctx, card.ID, agentActor(agentCard.ID)); err != nil {
		return "", err
	}
	return fmt.Sprintf("closed %s; its branch %s stays", card.ID, card.BranchName()), nil
}

func (e *Engine) sessionAnswerText(ctx context.Context, agentCard domain.Feature, args json.RawMessage) (string, error) {
	var a struct {
		Answer string `json:"answer"`
	}
	_ = json.Unmarshal(args, &a)
	_, card, err := e.ownedSession(ctx, agentCard, args)
	if err != nil {
		return "", err
	}
	answer := strings.TrimSpace(a.Answer)
	if answer == "" {
		return "", errors.New("an empty answer")
	}
	ff := e.Freeform(card.ID)
	if ff == nil || ff.Snapshot().PendingAsk == nil {
		return fmt.Sprintf("%s has no question open (it may have been answered already)", card.ID), nil
	}
	if err := e.AnswerAs(ctx, card.ID, answer, agentActor(agentCard.ID)); err != nil {
		return "", err
	}
	return "answered " + string(card.ID), nil
}

func (e *Engine) sessionEscalateText(ctx context.Context, agentCard domain.Feature, args json.RawMessage) (string, error) {
	var a struct {
		Why string `json:"why"`
	}
	_ = json.Unmarshal(args, &a)
	_, card, err := e.ownedSession(ctx, agentCard, args)
	if err != nil {
		return "", err
	}
	ff := e.Freeform(card.ID)
	if ff == nil || ff.Snapshot().PendingAsk == nil {
		return fmt.Sprintf("%s has no question open (it may have been answered already)", card.ID), nil
	}
	line := agentCard.Name() + " handed this question to you"
	if why := strings.TrimSpace(a.Why); why != "" {
		line += ": " + why
	}
	e.noteChild(card.ID, EscalatedNotePrefix+line)
	// the question is the person's now: the faces' attention hook hears it
	e.send(Event{Feature: card.ID, Stage: card.Stage, Kind: EventQuestion})
	e.agentNote(agentCard.ID, fmt.Sprintf("handed the question of %s (%s) to the person", card.ID, card.Name()))
	return "handed the question of " + string(card.ID) + " to the person; the session keeps waiting for their answer", nil
}

// noteChild puts one line in a session's own thread.
func (e *Engine) noteChild(id domain.FeatureID, line string) {
	ff := e.Freeform(id)
	if ff == nil {
		return
	}
	if sess := ff.Session(); sess != nil {
		sess.appendActivity(line)
		e.persist(sess)
		e.send(Event{Feature: id, Stage: domain.StageOpen, Kind: EventUpdated})
	}
}

// scheduleProposeText stores the agent's proposal as a heartbeat into the
// agent itself, off.
func (e *Engine) scheduleProposeText(ctx context.Context, agentCard domain.Feature, args json.RawMessage) (string, error) {
	var a struct {
		Name     string `json:"name"`
		Prompt   string `json:"prompt"`
		Cron     string `json:"cron"`
		Preset   string `json:"preset"`
		Timezone string `json:"timezone"`
	}
	_ = json.Unmarshal(args, &a)
	if agentCard.Stage == domain.StageDone {
		return "", fmt.Errorf("%s is closed", agentCard.ID)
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
		ID: id, Name: strings.TrimSpace(a.Name), Kind: domain.ScheduleHeartbeat, Target: agentCard.ID,
		Cron: pv.Cron, Timezone: strings.TrimSpace(a.Timezone), Prompt: strings.TrimSpace(a.Prompt),
		// off, whatever the caller asked: only a person enables a schedule
		Enabled: false, CreatedAt: e.now(),
	}
	if err := e.cfg.Store.CreateSchedule(ctx, sc); err != nil {
		return "", err
	}
	e.agentNote(agentCard.ID, fmt.Sprintf("proposed the schedule %q (%s); it is off until the person enables it", sc.Name, pv.Cron))
	return fmt.Sprintf("proposed schedule %q (%s), off: the person enables it from the schedules view", sc.Name, pv.Cron), nil
}

// CloseSession ends a session: its backend stops, the card moves to done,
// its worktree is removed and its branch is left where it is — gummi does
// nothing else with git. The agent that started it hears of it.
func (e *Engine) CloseSession(ctx context.Context, id domain.FeatureID, actor string) (domain.Feature, error) {
	f, err := e.cfg.Store.GetFeature(ctx, id)
	if err != nil {
		return domain.Feature{}, err
	}
	if f.Stage == domain.StageDone {
		return f, nil
	}
	if ff := e.Freeform(id); ff != nil {
		_ = ff.Close()
	}
	closed, err := e.cfg.Store.CloseCard(ctx, id, actor)
	if err != nil {
		return domain.Feature{}, err
	}
	if !f.MainCheckout {
		if wt, err := e.mgr(ctx, &f); err == nil {
			if ok, _ := wt.Exists(ctx, &f); ok {
				if err := wt.Remove(ctx, &f, true); err != nil {
					e.noteChild(id, "closed, but its worktree could not be removed: "+err.Error())
				}
			}
		}
	}
	e.NoteParentClosed(ctx, id)
	e.send(Event{Feature: id, Stage: domain.StageDone, Kind: EventStopped})
	return closed, nil
}

// SessionPoolSpent is what a session's envelope has paid: its own spend,
// and for an agent what its sessions hold — each open one's envelope (or
// its spend, past it), each closed one's spend.
func (e *Engine) SessionPoolSpent(ctx context.Context, f domain.Feature) float64 {
	t := f.Spend.CreditEquivalent()
	if f.Home {
		t += e.childrenHeld(ctx, f.ID)
	}
	return t
}

// sessionPoolLeft is what a session's envelope has left; bounded is false
// for an uncapped one.
func (e *Engine) sessionPoolLeft(ctx context.Context, f domain.Feature) (left float64, bounded bool) {
	if f.Budget.Envelope <= 0 {
		return 0, false
	}
	return float64(f.Budget.Envelope) - e.SessionPoolSpent(ctx, f), true
}

// childrenHeld is what an agent's sessions hold of its pool.
func (e *Engine) childrenHeld(ctx context.Context, agentID domain.FeatureID) float64 {
	if e.cfg.Store == nil {
		return 0
	}
	ds, err := e.cfg.Store.Dispatched(ctx, agentID)
	if err != nil {
		return 0
	}
	t := 0.0
	for _, d := range ds {
		f, err := e.cfg.Store.GetFeature(ctx, d.Card)
		if err != nil {
			// a removed card's envelope is what it may have spent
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
func heldFor(d state.Dispatch, f domain.Feature) float64 {
	spent := f.Spend.CreditEquivalent()
	if f.Stage == domain.StageDone {
		return spent
	}
	return max(float64(d.Envelope), float64(f.Budget.Envelope), spent)
}

// checkDispatchedRaise refuses raising a session an agent started past
// what its agent's pool has left: a person tops the agent up first.
func (e *Engine) checkDispatchedRaise(ctx context.Context, f domain.Feature, to int) error {
	if e.cfg.Store == nil || f.Stage == domain.StageDone {
		return nil
	}
	d, ok, err := e.cfg.Store.DispatchOf(ctx, f.ID)
	if err != nil || !ok {
		return nil
	}
	agentCard, err := e.cfg.Store.GetFeature(ctx, d.Agent)
	if err != nil {
		return nil
	}
	if to == 0 && agentCard.Budget.Envelope <= 0 {
		return nil
	}
	if to == 0 {
		return fmt.Errorf("%s was started by %s, which holds its envelope: it cannot be left uncapped", f.Name(), agentCard.Name())
	}
	next := f
	next.Budget.Envelope = to
	inc := heldFor(d, next) - heldFor(d, f)
	if inc <= 0 {
		return nil
	}
	left, bounded := e.sessionPoolLeft(ctx, agentCard)
	if !bounded || inc <= left {
		return nil
	}
	return fmt.Errorf("%s started %s, and its pool has %s left, not the %s more this needs: top %s up first",
		agentCard.Name(), f.Name(), domain.FormatDollars(max(0, left)), domain.FormatDollars(inc), agentCard.Name())
}

// wakeParent sends the agent that started card a turn saying what happened
// to it. It does nothing for a card no agent started, for a closed agent
// and for one whose own envelope is spent.
func (e *Engine) wakeParent(ctx context.Context, card domain.FeatureID, what string) {
	if e.cfg.Store == nil {
		return
	}
	rec, ok, err := e.cfg.Store.DispatchOf(ctx, card)
	if err != nil || !ok {
		return
	}
	agentCard, err := e.cfg.Store.GetFeature(ctx, rec.Agent)
	if err != nil || agentCard.Stage == domain.StageDone {
		return
	}
	title := string(card)
	if f, err := e.cfg.Store.GetFeature(ctx, card); err == nil {
		title = f.Name()
	}
	e.agentNote(rec.Agent, fmt.Sprintf("session %s (%s): %s", card, title, headOf(what, 200)))
	if left, bounded := e.sessionPoolLeft(ctx, agentCard); bounded && left < 0 {
		return
	}
	msg := fmt.Sprintf("Session %s (%s) %s", card, title, what)
	_ = e.sendSessionTurn(WithActor(ctx, "session:"+string(card)), rec.Agent, msg)
}

// childTurnEnded wakes a session's agent when the session ends a turn with
// no question open (a question wakes it on its own, wakeParentOnAsk).
func (e *Engine) childTurnEnded(ff *FreeformSession, sess *Session) {
	if e.cfg.Store == nil || sess.Feature.Home || sess.Busy() || sess.Snapshot().PendingAsk != nil {
		return
	}
	ctx := context.Background()
	if _, ok, err := e.cfg.Store.DispatchOf(ctx, ff.id); err != nil || !ok {
		return
	}
	what := "ended its turn and is waiting for input"
	if f, err := e.cfg.Store.GetFeature(ctx, ff.id); err == nil {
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
func (e *Engine) wakeParentOnAsk(f domain.Feature, ask *Ask) {
	if e.cfg.Store == nil || f.Home || ask == nil {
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

// NoteParentClosed tells the agent that started card that it closed, and
// what it spent. Every path that closes a card calls it after the close.
func (e *Engine) NoteParentClosed(ctx context.Context, card domain.FeatureID) {
	what := "closed"
	if e.cfg.Store != nil {
		if f, err := e.cfg.Store.GetFeature(ctx, card); err == nil {
			what = fmt.Sprintf("closed, spent %s", domain.FormatDollars(e.SessionPoolSpent(ctx, f)))
		}
	}
	e.wakeParent(ctx, card, what)
}

// LastReply is the last thing the session said, open or ended: what a face
// shows of a started session beside its state.
func (e *Engine) LastReply(card domain.FeatureID) string {
	var tr []Message
	if ff := e.Freeform(card); ff != nil {
		tr = ff.Snapshot().Transcript
	} else if snap, ok := e.FreeformHistory(card); ok {
		tr = snap.Transcript
	}
	for i := len(tr) - 1; i >= 0; i-- {
		if tr[i].Author == AuthorAssistant && strings.TrimSpace(tr[i].Content) != "" {
			return tr[i].Content
		}
	}
	return ""
}

func lastAssistant(s *Session) string {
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
