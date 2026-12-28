package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/domain"
)

// A freeform session's own commands: the ones a person expects of any
// coding agent (/clear, /compact, /context…), offered the same on every
// backend. gummi holds the conversation — the transcript, and the replay
// a respawned backend is handed — so it answers these itself rather than
// passing them through to an agent that may or may not know them, and may
// answer them somewhere no one reads. A project file of the same name wins
// over any of them, as it does over /compact.
//
// Three kinds:
//   - instant (/context, /cost, /help): answered by gummi on the thread as
//     an activity line, never sent to the agent and never replayed to it;
//   - conversation (/clear, /retry): change what the agent remembers, the
//     way a rewind does, and never the workspace;
//   - /compact: the backend's own compaction where it has one; elsewhere a
//     turn that asks the agent for a summary, after which the conversation
//     is replaced by that summary and the backend restarted on it;
//   - /handoff: a turn that asks the agent for a handoff on every backend,
//     after which the conversation is emptied and the handoff sent to a
//     fresh backend as its first turn;
//   - /grill-me: a turn that asks the agent to interview the person one
//     question at a time via ask_user until every design decision is
//     resolved, inspecting the codebase instead of asking what it can see;
//   - /workflow: a turn that asks the agent to propose a workflow run
//     (DESIGN §25.5) rather than do the work — the person's way of
//     asking for one without saying how.
var (
	grillMeCommand = ProjectCommand{
		Name:        "grill-me",
		Description: "interview me relentlessly about a plan or idea until every design decision is resolved",
		builtin:     true,
	}
	handoffCommand = ProjectCommand{
		Name:        "handoff",
		Description: "hand the work to a fresh start of the agent: it writes a handoff, which becomes the first message of an empty conversation",
		builtin:     true,
	}
	clearCommand = ProjectCommand{
		Name:        "clear",
		Description: "start the conversation afresh — the workspace stays as it is",
		builtin:     true,
	}
	retryCommand = ProjectCommand{
		Name:        "retry",
		Description: "take back your last message and send it again",
		builtin:     true,
	}
	contextCommand = ProjectCommand{
		Name:        "context",
		Description: "how full the agent's context window is — sends nothing",
		builtin:     true,
	}
	costCommand = ProjectCommand{
		Name:        "cost",
		Description: "what this session and the session have spent — sends nothing",
		builtin:     true,
	}
	objectiveCommand = ProjectCommand{
		Name: "objective",
		Description: "keep the agent going until something is done: /objective [--check 'cmd'] <what done looks like>; " +
			"/objective pause|resume|stop|clear; alone, where it stands",
		builtin: true,
	}
	renameCommand = ProjectCommand{
		Name:        "rename",
		Description: "retitle this session: /rename <title>; alone, its name",
		builtin:     true,
	}
	effortCommand = ProjectCommand{
		Name:        "effort",
		Description: "set reasoning effort for this model: /effort <level|default>; alone, current effort and levels",
		builtin:     true,
	}
	helpCommand = ProjectCommand{
		Name:        "help",
		Description: "list the commands this session takes — sends nothing",
		builtin:     true,
	}
	swarmCommand = ProjectCommand{
		Name:        "swarm",
		Description: "start a swarm: this conversation becomes its coordinator — the task is the rest of the line",
		builtin:     true,
	}
	teamworkCommand = ProjectCommand{
		Name:        "teamwork",
		Description: "run a teamwork: this conversation becomes its Sentinel — the goal is the rest of the line; a scoping interview and the person's approval come first",
		builtin:     true,
	}
)

// sessionCommands is every built-in, in the order a menu offers them: the
// team commands last, so the everyday menu stays put.
var sessionCommands = []ProjectCommand{grillMeCommand, effortCommand, compactCommand, handoffCommand, objectiveCommand, renameCommand, clearCommand, retryCommand, contextCommand, costCommand, helpCommand, swarmCommand, teamworkCommand}

// SessionCommands is every session's own commands, the ones a session
// answers before its backend has found any project file.
func SessionCommands() []ProjectCommand { return append([]ProjectCommand(nil), sessionCommands...) }

// builtinFor is the built-in msg names, when cmds resolve it to one rather
// than to a project file, and the arguments after it.
func builtinFor(cmds []ProjectCommand, msg string) (ProjectCommand, string, bool) {
	c, args, ok := FindProjectCommand(cmds, msg)
	if !ok || !c.builtin {
		return ProjectCommand{}, "", false
	}
	return c, args, true
}

// grillMePrompt is what the agent is asked, for /grill-me: an interactive
// design interview that walks down each branch of the decision tree one
// question at a time via ask_user until every ambiguity is resolved.
const grillMePrompt = "Interview me relentlessly about every aspect of this plan or idea until we reach a shared understanding. " +
	"Walk down each branch of the design tree, resolving dependencies between decisions one by one. " +
	"Ask one question at a time using ask_user, and lead with your recommended answer marked as such. " +
	"If a question can be answered by inspecting the workspace or codebase, inspect it yourself instead of asking. " +
	"Do not modify any files or start implementing while grilling. " +
	"When every open decision is resolved, summarize the agreed design clearly and wait for me to say how to proceed."

func grillMeTurnPrompt(args string) string {
	args = strings.TrimSpace(args)
	if args == "" {
		return grillMePrompt
	}
	return grillMePrompt + "\n\nWhat to grill me on:\n" + args
}

// compactPrompt is what a backend without compaction of its own is asked,
// for /compact. Its reply becomes the whole conversation the next backend
// is handed.
const compactPrompt = "Summarize this conversation so far, for a fresh session of yourself " +
	"that will continue the work with nothing but your summary and the workspace. " +
	"Cover: what the person asked for and any later changes to it, the decisions made " +
	"and why, what has been done (files and commits), what is in progress, and what is " +
	"left or open. Be complete but terse. Reply with the summary only, and do not change any files."

// handoffPrompt is what the agent is asked, for /handoff. Where /compact
// asks for a record of the conversation, this asks for a brief to act on:
// its reply is sent, as it stands, as the first turn of the next backend.
const handoffPrompt = "Write a handoff for a fresh session of yourself that will pick this work up " +
	"with nothing but your handoff and the workspace. It will be sent to that session as its first " +
	"message, so write it to that session, as what to do next. Cover: the goal and any later changes " +
	"to it, the decisions made and why, the current state (files touched, commits made, what is left " +
	"uncommitted), what was tried and did not work, and the next steps in order. Point to files, " +
	"commits and documents rather than restating them, and leave out secrets. Reply with the handoff " +
	"only: do not change any files, and do not write it to a file."

// handoffOpening heads the turn a handoff is sent as, so the thread reads
// it as what it is and the fresh session knows where it came from.
const handoffOpening = "Handoff from the previous session of this conversation, which was restarted on it:\n\n"

// runBuiltin answers a built-in that is not a turn for the agent. handled
// is false for one that is (/compact on any backend), which sendTurn
// sends on its way.
func (ff *FreeformSession) runBuiltin(ctx context.Context, c ProjectCommand, args string, cmds []ProjectCommand) (handled bool, err error) {
	switch c.Name {
	case objectiveCommand.Name:
		return true, ff.runObjectiveCommand(ctx, args)
	case renameCommand.Name:
		return true, ff.runRenameCommand(ctx, args)
	case effortCommand.Name:
		return true, ff.runEffortCommand(ctx, args)
	case clearCommand.Name:
		return true, ff.Clear()
	case retryCommand.Name:
		return true, ff.Retry(ctx)
	case swarmCommand.Name:
		return ff.runSwarmCommand(ctx, args)
	case teamworkCommand.Name:
		return ff.runTeamworkCommand(ctx, args)
	case contextCommand.Name, costCommand.Name, helpCommand.Name:
		sess, err := ff.ensureConversation(ctx)
		if err != nil {
			return true, err
		}
		var out string
		switch c.Name {
		case contextCommand.Name:
			out = contextReport(sess)
		case costCommand.Name:
			out = costReport(sess)
		default:
			out = helpReport(cmds)
		}
		sess.appendToolDone("gummi /"+c.Name, true, out)
		ff.engine.persist(sess)
		ff.engine.send(Event{Session: ff.id, Kind: EventUpdated})
		return true, nil
	}
	return false, nil
}

// ensureSession is the session an instant command reports on: the one
// held, or a backend spawned for it when none is yet.
func (ff *FreeformSession) ensureConversation(ctx context.Context) (*Conversation, error) {
	ff.mu.Lock()
	sess := ff.sess
	ff.mu.Unlock()
	if sess != nil {
		return sess, nil
	}
	return ff.ensureBackend(ctx)
}

func contextReport(sess *Conversation) string {
	c := sess.Snapshot().Context
	if c.Limit <= 0 {
		if c.Tokens > 0 {
			return fmt.Sprintf("The agent holds %s tokens of context; its backend does not say how many it can hold.", kTokens(c.Tokens))
		}
		return "The agent's backend has not reported how full its context is yet. /compact still works: it summarizes the conversation and starts the agent again on the summary."
	}
	pct := 100 * c.Tokens / c.Limit
	s := fmt.Sprintf("Context: %d%% full — %s of %s tokens.", pct, kTokens(c.Tokens), kTokens(c.Limit))
	if pct >= 70 {
		s += " /compact summarizes the conversation and frees most of it; /clear starts afresh."
	}
	return s
}

func costReport(sess *Conversation) string {
	snap := sess.Snapshot()
	lines := []string{fmt.Sprintf("This backend has spent %.1f cr.", snap.SpentCredits)}
	if session := sess.SessionSpent(); session > 0 {
		lines = append(lines, fmt.Sprintf("The session has spent %.1f cr in all.", session))
	}
	if b := sess.Budget(); b > 0 {
		left := max(b-snap.SpentCredits, 0)
		lines = append(lines, fmt.Sprintf("Its envelope leaves %.1f cr for this backend (%.1f cr left).", b, left))
	}
	return strings.Join(lines, "\n")
}

func helpReport(cmds []ProjectCommand) string {
	var b strings.Builder
	b.WriteString("Commands this session takes:\n")
	var backend string
	var names []string
	for _, c := range cmds {
		if c.Backend != "" {
			backend = c.Backend
			names = append(names, "/"+c.Name)
			continue
		}
		fmt.Fprintf(&b, "  /%s — %s", c.Name, c.Description)
		if c.Source != "" {
			fmt.Fprintf(&b, " (%s)", c.Source)
		}
		b.WriteString("\n")
	}
	if len(names) > 0 {
		fmt.Fprintf(&b, "%s's own commands and skills, sent to it as typed: %s\n", backend, strings.Join(names, " "))
	}
	b.WriteString("The session's own commands (/land, /close, /model…) are in its menu.")
	return b.String()
}

func kTokens(n int64) string {
	if n >= 1000 {
		return fmt.Sprintf("%.1fk", float64(n)/1000)
	}
	return fmt.Sprint(n)
}

// clearedNote opens the note /clear leaves: the one entry a cleared
// conversation holds, and so not something a second /clear clears.
const clearedNote = "Cleared the conversation."

// ErrNothingToClear is Clear's answer when the conversation is empty.
var ErrNothingToClear = errors.New("the conversation is already empty")

// Clear empties a freeform conversation: the agent starts afresh on its
// next turn, with nothing but a note that the workspace was not cleared.
// Like Rewind it touches the conversation only — what was committed or
// written stays — and it is refused mid-turn and over an open question.
func (ff *FreeformSession) Clear() error {
	ff.mu.Lock()
	sess := ff.sess
	ff.mu.Unlock()
	if sess == nil {
		return ErrNothingToClear
	}
	if sess.Busy() {
		return errors.New("the agent is mid-turn — stop it first, then clear")
	}
	if sess.Snapshot().PendingAsk != nil {
		return errors.New("a question is open — answer it first, then clear")
	}
	if !sess.truncateAll() {
		return ErrNothingToClear
	}
	sess.appendSystem(clearedNote + " The workspace was not cleared: anything written before " +
		"is still there — check it before assuming anything about the files.")
	ff.restartBackend(sess)
	return nil
}

// Retry takes back the person's last message and sends it again, as a
// rewind to before it followed by a send. Images that went with it do not
// go again.
func (ff *FreeformSession) Retry(ctx context.Context) error {
	text, err := ff.Rewind(1)
	if err != nil {
		return err
	}
	return ff.SendTurn(ctx, text, nil)
}

// restartBackend forgets the backend's own conversation so the next turn
// respawns on what the transcript now holds (the replay), and stops the
// one running. The rewind's tail, shared by /clear and /compact.
func (ff *FreeformSession) restartBackend(sess *Conversation) {
	sess.setAgentSessionID("")
	if sess.Live() {
		ff.settle()
		sess.setState(StateDone)
		sess.stop()
		ff.dropLock()
	} else {
		ff.engine.persist(sess)
	}
	ff.engine.send(Event{Session: ff.id, Kind: EventUpdated})
}

// finishCompact replaces the conversation with the summary the agent
// just wrote for /compact, and restarts the backend on it. A turn that
// wrote no summary (stopped, failed) leaves the conversation as it was
// and says so.
func (ff *FreeformSession) finishCompact(sess *Conversation) {
	summary, ok := sess.lastReplySince("/" + compactCommand.Name)
	if !ok {
		sess.appendActivity("/compact wrote no summary — the conversation was left as it was")
		ff.engine.persist(sess)
		ff.engine.send(Event{Session: ff.id, Kind: EventUpdated})
		return
	}
	sess.truncateAll()
	sess.appendSystem("Compacted the conversation. What it came to, in the agent's own summary:\n\n" + summary)
	ff.restartBackend(sess)
}

// ScheduleHandoff arms a fresh-context restart for when the current turn
// ends, delivering brief as the fresh session's first turn. Used by the
// teamwork_handoff tool so a Project Orchestrator can hand off between
// milestones without a person typing /handoff.
func (ff *FreeformSession) ScheduleHandoff(ctx context.Context, brief string) {
	ff.mu.Lock()
	ff.handingOff = context.WithoutCancel(ctx)
	ff.handoffBrief = strings.TrimSpace(brief)
	ff.mu.Unlock()
}

func (ff *FreeformSession) noteWokeParent() {
	ff.mu.Lock()
	ff.wokeParentThisTurn = true
	ff.mu.Unlock()
}

func (ff *FreeformSession) takeWokeParent() bool {
	ff.mu.Lock()
	v := ff.wokeParentThisTurn
	ff.wokeParentThisTurn = false
	ff.mu.Unlock()
	return v
}

// finishHandoff empties the conversation once the agent has written its
// handoff for /handoff (or supplied explicitBrief via teamwork_handoff),
// restarts the backend, and sends the handoff to the fresh one as its first
// turn, on behalf of whoever asked (ctx). A turn that wrote none (stopped,
// failed) leaves the conversation as it was and says so. sent reports whether
// the handoff went out as a turn, whose end then drains what was queued
// behind it.
func (ff *FreeformSession) finishHandoff(ctx context.Context, sess *Conversation, explicitBrief string) (sent bool) {
	brief := strings.TrimSpace(explicitBrief)
	if brief == "" {
		var ok bool
		brief, ok = sess.lastReplySince("/" + handoffCommand.Name)
		if !ok {
			sess.appendActivity("/handoff wrote no handoff — the conversation was left as it was")
			ff.engine.persist(sess)
			ff.engine.send(Event{Session: ff.id, Kind: EventUpdated})
			return false
		}
	}
	if ff.engine.cfg.Store != nil {
		if tw, ok, err := ff.engine.cfg.Store.TeamworkByOrchestrator(ctx, ff.id); err == nil && ok {
			oldGen := tw.Generation
			if oldGen <= 0 {
				oldGen = 1
			}
			archivePath, aerr := ff.engine.archiveTeamworkGeneration(tw, sess, brief)
			if newGen, gerr := ff.engine.cfg.Store.IncrementTeamworkGeneration(ctx, tw.ID); gerr == nil {
				tw.Generation = newGen
				handoffNudgedGens.Delete(ff.id)
			} else {
				tw.Generation = oldGen + 1
			}
			_ = ff.engine.projectTeamworkArtifacts(ctx, tw)
			if tw.Swarm != "" {
				note := fmt.Sprintf("handed off to generation %d", tw.Generation)
				if aerr == nil && archivePath != "" {
					note = fmt.Sprintf("handed off to generation %d; archived gen-%d transcript to %s", tw.Generation, oldGen, archivePath)
				}
				_, _ = ff.engine.cfg.Store.AppendPost(ctx, domain.SwarmPost{
					Swarm: tw.Swarm,
					From:  domain.OrchestratorName,
					Text:  note,
					At:    ff.engine.now(),
				})
			}
		}
	}
	sess.truncateAll()
	ff.restartBackend(sess)
	// an error is the session's own and already on it (SendTurn)
	return ff.SendTurn(ctx, handoffOpening+brief, nil) == nil
}

// truncateAll drops the whole conversation, reporting whether anything had been said in it: a cleared
// conversation's own note alone is nothing to clear.
func (s *Conversation) truncateAll() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	said := false
	for i := range s.transcript {
		switch s.transcript[i].Author {
		case AuthorUser, AuthorAssistant:
			said = true
		case AuthorSystem:
			// a compacted summary is the conversation; the cleared note is not
			said = said || !strings.HasPrefix(s.transcript[i].Content, clearedNote)
		}
	}
	if !said {
		return false
	}
	s.transcript = nil
	s.streamOpen = false
	return true
}

// lastReplySince is the agent's last message after the newest person's
// line that starts with prefix.
func (s *Conversation) lastReplySince(prefix string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	reply := ""
	for i := len(s.transcript) - 1; i >= 0; i-- {
		m := s.transcript[i]
		if m.Author == AuthorAssistant && reply == "" {
			reply = strings.TrimSpace(m.Content)
		}
		if m.Author == AuthorUser {
			if strings.HasPrefix(strings.ToLower(strings.TrimSpace(m.Content)), prefix) && reply != "" {
				return reply, true
			}
			return "", false
		}
	}
	return "", false
}

// runObjectiveCommand answers /objective: a verb (pause, resume, stop,
// clear), nothing (where the objective stands), or a new objective with
// an optional --check command ahead of its text.
func (ff *FreeformSession) runObjectiveCommand(ctx context.Context, args string) error {
	e := ff.engine
	args = strings.TrimSpace(args)
	switch strings.ToLower(args) {
	case "pause":
		return e.PauseObjective(ctx, ff.id)
	case "resume":
		return e.ResumeObjective(ctx, ff.id)
	case "stop":
		return e.StopObjective(ctx, ff.id)
	case "clear":
		return e.ClearObjective(ctx, ff.id)
	case "":
		sess, err := ff.ensureConversation(ctx)
		if err != nil {
			return err
		}
		o, auditing := ff.objectiveView()
		sess.appendToolDone("gummi /"+objectiveCommand.Name, true, objectiveReport(o, auditing))
		e.persist(sess)
		e.send(Event{Session: ff.id, Kind: EventUpdated})
		return nil
	}
	check, text, err := ParseObjectiveArgs(args)
	if err != nil {
		return err
	}
	return ff.setObjective(ctx, text, check)
}

// ParseObjectiveArgs splits /objective's arguments into the check command
// and the objective's text: "--check 'go test ./...' make it pass". The
// command may be quoted with ', " or `, or be a single word.
func ParseObjectiveArgs(args string) (check, text string, err error) {
	args = strings.TrimSpace(args)
	rest, ok := strings.CutPrefix(args, "--check")
	if !ok || (rest != "" && rest[0] != ' ' && rest[0] != '=') {
		return "", args, nil
	}
	rest = strings.TrimLeft(rest, " =")
	if rest == "" {
		return "", "", errors.New("--check needs a command: /objective --check 'go test ./...' <what done looks like>")
	}
	if q := rest[0]; q == '\'' || q == '"' || q == '`' {
		end := strings.IndexByte(rest[1:], q)
		if end < 0 {
			return "", "", errors.New("the --check command's quote is not closed")
		}
		check, text = rest[1:1+end], rest[2+end:]
	} else {
		check, text, _ = strings.Cut(rest, " ")
	}
	check, text = strings.TrimSpace(check), strings.TrimSpace(text)
	if check == "" {
		return "", "", errors.New("--check needs a command")
	}
	if text == "" {
		return "", "", errors.New("an objective needs some text after its check")
	}
	return check, text, nil
}

func objectiveReport(o *domain.Objective, auditing bool) string {
	if o == nil {
		return "This session has no objective. /objective <what done looks like> sets one, and the agent keeps " +
			"going after each turn until an auditor finds it met."
	}
	s := fmt.Sprintf("Objective (%s, %d of %d turns): %s", o.State, o.Turns, domain.ObjectiveTurnCap, o.Text)
	if o.Check != "" {
		s += "\nCheck: " + o.Check
	}
	if o.Note != "" {
		s += "\nLast note: " + o.Note
	}
	if auditing {
		s += "\nAuditing the last turn now."
	}
	return s
}

// runEffortCommand answers /effort: alone reports the current reasoning effort
// and supported levels for this session's model; with an argument switches it.
func (ff *FreeformSession) runEffortCommand(ctx context.Context, args string) error {
	e := ff.engine
	args = strings.TrimSpace(args)
	f, err := e.session(ctx, ff.id)
	if err != nil {
		return err
	}
	b, mod := e.SessionModel(f)
	cur := e.SessionEffort(f)
	if args == "" {
		sess, err := ff.ensureConversation(ctx)
		if err != nil {
			return err
		}
		levels, known := e.SessionModelEfforts(b, mod)
		sess.appendToolDone("gummi /"+effortCommand.Name, true, effortReport(mod, cur, levels, known))
		e.persist(sess)
		e.send(Event{Session: ff.id, Kind: EventUpdated})
		return nil
	}
	norm, err := e.SwitchSessionEffort(ctx, ff.id, args)
	if err != nil {
		return err
	}
	if norm == cur {
		sess, err := ff.ensureConversation(ctx)
		if err != nil {
			return err
		}
		sess.appendToolDone("gummi /"+effortCommand.Name, true, fmt.Sprintf("Reasoning effort is already %s.", agent.EffortLabel(cur)))
		e.persist(sess)
		e.send(Event{Session: ff.id, Kind: EventUpdated})
	}
	return nil
}

func effortReport(model, cur string, levels []string, known bool) string {
	lbl := agent.EffortLabel(cur)
	if known && len(levels) == 0 {
		if model != "" {
			return fmt.Sprintf("Effort: %s (%s does not support configurable reasoning effort).", lbl, model)
		}
		return fmt.Sprintf("Effort: %s (this backend does not support configurable reasoning effort).", lbl)
	}
	if len(levels) == 0 {
		levels = agent.DefaultEffortLevels
	}
	if model != "" {
		return fmt.Sprintf("Effort: %s for %s (supported: %s, or default). Use /effort <level> to change.", lbl, model, strings.Join(levels, ", "))
	}
	return fmt.Sprintf("Effort: %s (supported: %s, or default). Use /effort <level> to change.", lbl, strings.Join(levels, ", "))
}
