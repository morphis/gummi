package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/state"
)

// consultPermission is the fixed tool-call policy every consult session
// spawns with — allow-all (PermissionGuarded is refused outright by some
// adapters and hangs the others, since nothing in this codebase ever
// emits agent.EventPermission to answer it). Allow-all is not what keeps
// a consult from writing: the gummi tools it is given are read-only, and
// the backend's own shell and file tools are stripped by ReadOnly where
// the backend can enforce that (ConsultConfined). Where it cannot, "allow"
// lets them run in the main checkout, and the session says so
// (ConsultNotice) rather than claim a read-only it does not have.
const consultPermission = agent.PermissionAllowAll

// ConsultConfined reports whether a consult session on a backend with
// caps runs read-only: only a backend that can structurally strip its
// own write tools (ReadOnlyEnforce) is asked to. A consult on any other
// backend still opens — refusing it would take consult away from the
// default backend — but it is not confined, and ConsultNotice says so.
// The one rule both the engine and doctor read.
func ConsultConfined(caps agent.Capabilities) bool { return caps.ReadOnlyEnforce }

// ConsultNotice is the line an unconfined consult on backend carries, for
// the faces to show where the consult opens and for doctor to report.
func ConsultNotice(backend string) string {
	return "consult is not confined on " + backend + ": it can write to the checkout"
}

// consultIdleTimeout is the golden value (Implementation notes): long
// enough to survive reading a diff or spec before a follow-up question,
// short enough that an abandoned conversation's subprocess doesn't
// outlive the rest of a multi-hour gummi run. Engine.consultIdleTimeout
// is seeded from this in New() and is what every ConsultSession actually
// reads, so a test can shrink the field and observe a real timer fire
// deterministically instead of waiting out the golden value.
const consultIdleTimeout = 20 * time.Minute

// ConsultSession is a session-scoped read-only conversation beside a session's
// stage sessions: an engine.Conversation wrapped the same way as every other,
// with its own absences — no lockCard, no attention-pool slot, no
// live-file binding, no checkpoint, no store row, no MaxCredits. Its tool
// surface is the read-only card_status (card_status),
// each call implicitly scoped to its own bound session.
//
// One ConsultSession exists per session for this engine's whole lifetime
// (OpenConsult is idempotent per session) — but the backend it holds is not
// as long-lived: an idle timeout closes it after 20 minutes of no turns,
// and the next question respawns one, carrying the consult session's own
// transcript over. sess is therefore swapped, not fixed, across that
// session's lifetime; mu guards the swap.
type ConsultSession struct {
	engine *Engine
	id     domain.SessionID
	// stage is the session's stage at OpenConsult time, stamped once and
	// used to attribute recorded spend (Store.RecordStageSpend) for as
	// long as this ConsultSession lives — a consult conversation outlives
	// any one stage, but the spend it costs still has to land somewhere.
	stage domain.Stage
	// rc/backend are resolved once, at OpenConsult, and reused by every
	// respawn — a session's profile does not change mid-conversation, so
	// there is nothing to re-resolve.
	rc      agentChoice
	backend string

	mu   sync.Mutex
	sess *Conversation
	// notice is ConsultNotice for the backend the current sess runs on,
	// or empty when that backend confines it (ConsultConfined). Set with
	// sess on every spawn, under mu.
	notice string

	idleMu    sync.Mutex
	idleTimer *time.Timer

	// recMu orders the session's record of a turn: a question is recorded
	// only once its send has succeeded, and without this a quick reply
	// was written to the log ahead of the question it answers.
	recMu sync.Mutex
}

// OpenConsult starts (or reuses) the session's consult session. The first
// call for a session in this engine's lifetime spawns a backend, seeded
// from that session's live stage session's transcript (if one exists, in
// any state — done, paused, restored) so a finished autonomous stage's
// "best conversation available" carries into the read-only channel
// rather than being lost. Every later call — another question, reopening
// the session page — returns the identical *ConsultSession: reopening while
// one is already live returns it as-is.
func (e *Engine) OpenConsult(ctx context.Context, f domain.Session) (*ConsultSession, error) {
	// Serialized end to end: spawning a backend is too slow to do under
	// e.mu, so a check-then-act around a released lock would let two
	// concurrent callers for the same session both see "not open yet" and
	// both spawn one.
	e.consultMu.Lock()
	defer e.consultMu.Unlock()

	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return nil, errors.New("engine is closed")
	}
	if prior := e.consult[f.ID]; prior != nil {
		e.mu.Unlock()
		return prior, nil
	}
	e.mu.Unlock()

	rc := e.defaultChoice()
	backend := rc.Backend
	c := &ConsultSession{engine: e, id: f.ID, stage: f.Stage, rc: rc, backend: backend}
	if err := c.spawn(ctx, nil); err != nil {
		return nil, err
	}

	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		c.stopBackend()
		return nil, errors.New("engine is closed")
	}
	e.consult[f.ID] = c
	e.mu.Unlock()
	e.send(Event{Session: f.ID, Kind: EventUpdated})
	return c, nil
}

// Consult looks up a session's consult session without ever spawning one —
// the read path a render uses (thread.go's consultBlock) to show
// whatever exists without accidentally opening a backend just by
// visiting the session page.
func (e *Engine) Consult(id domain.SessionID) *ConsultSession {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.consult[id]
}

// spawn starts a fresh backend for c, seeded with the given transcript
// (either the stage-session seed on first open, or this session's own
// accumulated history on a respawn). It installs the new *Session on c
// and starts its pump, but — unlike OpenConsult — never touches
// e.consult; the caller decides whether this is a first install or a
// respawn of an already-registered session.
func (c *ConsultSession) spawn(ctx context.Context, seed []Message) error {
	e := c.engine
	ag := e.agentFor(c.backend)
	if ag == nil {
		return errors.New("no agent configured for the consult role")
	}
	caps := ag.Capabilities()
	readOnly := ConsultConfined(caps)
	var notice string
	if !readOnly {
		notice = ConsultNotice(ag.Name())
	}

	// The same two-way wiring a session's stage session gets, scoped to this
	// conversation: native client tools (Tools, answered via
	// dispatchConsultClientTool) for a ClientTools backend, or a dedicated
	// per-open MCP endpoint (startConsultMCPEndpoint — never a stage
	// session's own mcpSockPath, to keep this session's tool surface
	// pinned to the read-only card_status and this one session) for an MCPTools
	// backend. A backend with neither capability gets no tools at all: it
	// can still converse, just without reading the session.
	var tools []agent.ToolDef
	var mcpPath string
	var mcpTeardown func()
	switch {
	case caps.ClientTools:
		tools = consultTools()
	case caps.MCPTools:
		path, teardown, err := e.startConsultMCPEndpoint(ctx, c.id)
		if err != nil {
			return fmt.Errorf("starting consult session's mcp endpoint: %w", err)
		}
		mcpPath = path
		mcpTeardown = teardown
	}

	sctx, cancel := context.WithCancel(context.Background())
	sess := &Conversation{
		Role:        agent.RoleConsult,
		Interactive: true,
		state:       StateInteractive,
		done:        make(chan struct{}),
		ctx:         sctx,
		cancel:      cancel,
		startedAt:   time.Now(),
	}
	sess.setSpawnInfo(ag.Name(), c.rc.Model, caps.ClientTools)
	if len(seed) > 0 {
		sess.transcript = append(sess.transcript, seed...)
	}

	agentSess, err := ag.NewSession(ctx, agent.SessionOpts{
		// The workspace root, never a worktree: a consult session has no
		// write access to earn one, and its one file-shaped answer
		// (card_diff) comes back as tool output text, not a checkout.
		WorkDir:    e.cfg.Workspace.Root,
		Role:       agent.RoleConsult,
		Model:      c.rc.Model,
		Permission: consultPermission,
		// Read-only wherever the backend can enforce it: a consult runs in
		// the main checkout with no worktree and no cage of its own, so
		// only the stripped tool surface keeps it from writing there.
		ReadOnly:       readOnly,
		Tools:          tools,
		GummiSessionID: string(c.id),
		MCPSockPath:    mcpPath,
		ScratchDir:     e.scratchFilesDirFor(c.id),
		// No ArtifactPath, no MaxCredits: a consult session has no spec
		// prompt to seed (card_spec answers that on demand instead) and no
		// budget to enforce. An MCP-reaching backend here always dials in
		// --feature <id> mode (FeatureID above) — this endpoint is scoped
		// to the one session it serves.
	})
	if err != nil {
		if mcpTeardown != nil {
			mcpTeardown()
		}
		cancel()
		return fmt.Errorf("starting consult session: %w", err)
	}
	sess.setMCPTeardown(mcpTeardown)
	if !sess.attachAgent(agentSess) {
		_ = agentSess.Close()
		return errors.New("engine is closed")
	}
	sess.setState(StateInteractive)

	c.mu.Lock()
	c.sess = sess
	c.notice = notice
	c.mu.Unlock()

	e.wg.Add(1)
	go func() { defer e.wg.Done(); e.pumpConsult(c, sess, agentSess) }()
	c.armIdleTimer()
	return nil
}

// ensureBackend returns c's current backend, respawning one — carrying
// over c's own accumulated transcript — when the last one has idled out
// (or this is the very first turn after a respawn raced ahead of it).
// Session.Live() is the same predicate the thread composer uses for
// steer-vs-ask: it correctly reads false once onIdleTimeout has marked
// the stopped session StateDone, which is what makes the respawn trigger
// exactly when the backend is actually gone, never while a turn is still
// in flight.
func (c *ConsultSession) ensureBackend(ctx context.Context) (*Conversation, error) {
	c.mu.Lock()
	sess := c.sess
	c.mu.Unlock()
	if sess.Live() {
		return sess, nil
	}
	var seed []Message
	if sess != nil {
		seed = sess.Snapshot().Transcript
	}
	if err := c.spawn(ctx, seed); err != nil {
		return nil, err
	}
	c.mu.Lock()
	sess = c.sess
	c.mu.Unlock()
	return sess, nil
}

// Send delivers a user turn to the session's consult session, respawning
// its backend first if the last one idled out. No budget nudge (no
// budget), no persist (no store row backs a consult session — its spend
// still lands in the feature's own totals, via recordUsage, and its turns
// in the session's log, via recordConsult, but the session itself has
// nothing to write).
func (c *ConsultSession) Send(ctx context.Context, msg string) error {
	return c.SendTurn(ctx, msg, nil)
}

// SendTurn is Send's image-carrying form: a turn with images is delivered
// natively, or refused with agent.ErrImagesUnsupported before anything is
// appended or recorded.
func (c *ConsultSession) SendTurn(ctx context.Context, msg string, images []AttachmentRef) error {
	sess, err := c.ensureBackend(ctx)
	if err != nil {
		return err
	}
	a := sess.agent()
	if a == nil {
		return errors.New("consult session has no live agent")
	}
	if len(images) > 0 {
		if err := c.engine.checkImageCapable(sess); err != nil {
			return err
		}
	}
	sess.appendUserImages(msg, actorOf(ctx), images)
	sess.setBusy(true)
	c.armIdleTimer()
	c.engine.send(Event{Session: c.id, Kind: EventUpdated})
	c.recMu.Lock()
	defer c.recMu.Unlock()
	var sendErr error
	if len(images) > 0 {
		sendErr = a.(agent.ImageSender).SendTurn(ctx, agent.Turn{Text: msg, Images: c.engine.turnImages(images)})
	} else {
		sendErr = a.Send(ctx, msg)
	}
	if sendErr != nil {
		if errors.Is(sendErr, agent.ErrBusy) || errors.Is(sendErr, agent.ErrImagesUnsupported) {
			// Same undo Engine.SendTurn gives a live steer: a refusal that
			// only surfaces this late (a busy backend, or copilot's
			// per-model vision check, which checkImageCapable's structural
			// gate can't see) must leave no echo and nothing durably
			// recorded. recordConsult is called only below, once the send
			// has actually succeeded, so there is nothing to undo there —
			// only the live transcript's echo.
			sess.dropUnsentUser(msg)
			c.engine.send(Event{Session: c.id, Kind: EventUpdated})
			return sendErr
		}
		sess.setError(sendErr)
		c.engine.send(Event{Session: c.id, Kind: EventUpdated})
		return sendErr
	}
	// Recorded only now: a turn the backend refused must never show up in
	// the session's log as something that was sent.
	c.engine.recordConsult(c.id, AuthorUser, msg, actorOf(ctx), images...)
	return nil
}

// recordConsult writes one consult turn to the session's log (state.
// EventConsult): the question a person asked, or the answer the consult
// agent gave. The consult session itself still has no store row — it is
// a read-only side conversation — but what was asked and answered is part
// of the session's history: without this it was drawn only from the live
// session, below everything else on the page however early it was asked,
// and was gone after a restart. The turns seeded from a stage session are
// never recorded here; they are that stage's, and its own log has them.
func (e *Engine) recordConsult(id domain.SessionID, author Author, content, by string, images ...AttachmentRef) {
	if !e.cfg.Persist || e.cfg.Store == nil || strings.TrimSpace(content) == "" {
		return
	}
	payload, err := json.Marshal(struct {
		Author  string                `json:"author"`
		Content string                `json:"content"`
		By      string                `json:"by,omitempty"`
		Images  []state.AttachmentRef `json:"images,omitempty"`
	}{Author: string(author), Content: content, By: by, Images: stateImages(images)})
	if err != nil {
		return
	}
	ev := state.SessionEvent{Session: id, Kind: state.EventConsult, At: e.now(), Payload: string(payload)}
	if f, err := e.cfg.Store.GetSession(context.Background(), id); err == nil {
		ev.Stage = f.Stage
	}
	_ = e.cfg.Store.AppendEvent(context.Background(), ev)
}

// Session returns c's current backend session, or nil if none has ever
// spawned — SessionTakesImages's hook into the consult session's own
// capability, which it must ask without a turn in flight. It never
// spawns: OpenConsult is the only opener.
func (c *ConsultSession) Conversation() *Conversation {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sess
}

// Snapshot returns a render-safe copy of the consult session's current
// backend state (an empty Snapshot if none has ever spawned).
func (c *ConsultSession) Snapshot() Snapshot {
	c.mu.Lock()
	sess := c.sess
	c.mu.Unlock()
	if sess == nil {
		return Snapshot{}
	}
	return sess.Snapshot()
}

// Notice is the line this consult's faces show beside it: ConsultNotice
// when the backend it runs on cannot confine it, empty when it runs
// read-only.
func (c *ConsultSession) Notice() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.notice
}

// Close permanently ends the session's consult session: stops its current
// backend, cancels its idle timer, and clears the engine's reference so
// a later OpenConsult for this session starts fresh rather than reusing a
// dead session (there is no resume across this — Out of scope's
// durability section — so a fresh OpenConsult after Close carries no
// seed at all, the same as a session asked about for the first time).
func (c *ConsultSession) Close() error {
	c.stopBackend()
	c.engine.mu.Lock()
	if c.engine.consult[c.id] == c {
		delete(c.engine.consult, c.id)
	}
	c.engine.mu.Unlock()
	return nil
}

// stopBackend stops c's current backend and cancels its idle timer,
// without touching e.consult — Engine.Close's own counterpart to Close,
// used when the caller has already cleared the map itself (under e.mu,
// for every entry at once) and only needs each session's process work
// torn down.
func (c *ConsultSession) stopBackend() {
	c.idleMu.Lock()
	if c.idleTimer != nil {
		c.idleTimer.Stop()
		c.idleTimer = nil
	}
	c.idleMu.Unlock()
	c.mu.Lock()
	sess := c.sess
	c.mu.Unlock()
	if sess != nil {
		sess.stop()
	}
}

// armIdleTimer (re)starts c's idle-close timer, called on spawn and on
// every turn sent or reply landing — the "resets on every reply" half of
// the Implementation notes' lifecycle. A non-positive
// Engine.consultIdleTimeout disables it (defensive; New() always seeds a
// positive value).
func (c *ConsultSession) armIdleTimer() {
	d := c.engine.consultIdleTimeout
	if d <= 0 {
		return
	}
	c.idleMu.Lock()
	defer c.idleMu.Unlock()
	if c.idleTimer != nil {
		c.idleTimer.Stop()
	}
	c.idleTimer = time.AfterFunc(d, c.onIdleTimeout)
}

// onIdleTimeout fires 20 minutes after the last turn: it closes only the
// current backend, marking it StateDone first so Session.Live() reads
// false afterward (mirroring how Pause's own setState-before-stop makes
// a stale, non-nil agent handle read correctly as not-live) — this is
// what makes the next Send's ensureBackend respawn rather than trying to
// use a closed adapter. The transcript is untouched: sess.stop() never
// clears it, so the respawn's seed still carries the full history. A turn
// still in flight re-arms the timer instead (FreeformSession.onIdleTimeout
// has the reasoning).
func (c *ConsultSession) onIdleTimeout() {
	c.mu.Lock()
	sess := c.sess
	c.mu.Unlock()
	if sess == nil {
		return
	}
	if sess.Busy() {
		c.armIdleTimer()
		return
	}
	sess.setState(StateDone)
	sess.stop()
}

// pumpConsult relays one consult backend's agent events into
// handleConsult and exits when that backend stops or its event channel
// closes — pumpBoard's shape, parametrized by the specific *Session this
// goroutine was started for, since c.sess can move on to a respawned one
// while this pump is still draining the old backend's final events. Like
// pumpFreeform it is handed the backend it relays, ag, which the session's
// handle may no longer hold by the time this goroutine first runs.
func (e *Engine) pumpConsult(c *ConsultSession, sess *Conversation, ag agent.Session) {
	events := ag.Events()
	for {
		select {
		case <-sess.done:
			return
		case ev, ok := <-events:
			if !ok {
				if !sess.finalizedState() {
					sess.setError(errConversationDied)
					e.send(Event{Session: c.id, Kind: EventError, Err: errConversationDied})
					sess.stop()
				}
				return
			}
			e.handleConsult(c, sess, ev)
		}
	}
}

// handleConsult folds one backend event into the consult session's
// transcript/spend/context — handleBoard's shape, minus the arms a
// consult session has no use for (no budget threshold, no exhaustion: a
// ConsultSession's SessionOpts.MaxCredits is always 0, so overBudget can
// never trip and this never calls crossedThreshold/queueNudge/exhaust —
// they simply have no call site here, which is the whole of consult's
// cap-exemption invariant).
func (e *Engine) handleConsult(c *ConsultSession, sess *Conversation, ev agent.Event) {
	switch ev.Kind {
	case agent.EventTextDelta:
		sess.appendDelta(ev.Text)
	case agent.EventMessage:
		sess.finishAssistant(ev.Text)
		// the message as the transcript settled it: a completion may carry
		// no text of its own and only close what the deltas streamed
		if tr := sess.Snapshot().Transcript; len(tr) > 0 && tr[len(tr)-1].Author == AuthorAssistant {
			c.recMu.Lock()
			e.recordConsult(c.id, AuthorAssistant, tr[len(tr)-1].Content, "")
			c.recMu.Unlock()
		}
	case agent.EventToolCall:
		sess.appendToolCall(ev.CallID, ev.Parent, toolLine(ev), ev.Tool, ev.Detail)
		e.noteSkillUse(c.id, ev.Tool, ev.Detail, time.Now())
	case agent.EventToolResult:
		if ev.Result != nil {
			sess.resolveToolResult(ev.CallID, ev.Result.OK, ev.Result.Output)
		}
	case agent.EventClientToolCall:
		e.dispatchConsultClientTool(c, sess, ev.ToolCall)
		return
	case agent.EventContext:
		sess.setContext(ev.Context)
	case agent.EventUsage:
		sess.addSpend(ev.Usage)
		// consult spend always reaches Store.AddSpend (via the shared
		// recordUsage helper both this and the stage pump call), but
		// never crossedThreshold/queueNudge/exhaust — see this method's
		// own doc comment.
		e.recordUsage(sess, c.id, c.stage, agent.RoleConsult, ev.Usage)
	case agent.EventIdle:
		sess.setBusy(false)
		c.armIdleTimer() // a reply landing resets the idle clock
	case agent.EventError:
		sess.setError(ev.Err)
	case agent.EventBudgetExhausted:
		// Not gummi's envelope — a consult session has none — but the
		// backend's own cap (see handleBoard's identical case for the
		// full reasoning: this is copilot's SessionLimitsExhausted,
		// reachable here the same way it is for a workspace session).
		sess.appendSystem("the backend reported its credit cap was reached — " +
			"this conversation cannot continue until the cap is raised on its side")
		sess.setBusy(false)
	default:
		return
	}
	e.send(Event{Session: c.id, Kind: EventUpdated})
}

// dispatchConsultClientTool answers a consult session's client-tool call
// (the copilot-style path, for a ClientTools backend) by routing it
// through dispatchConsultTool, run on its own goroutine — card_diff
// shells out to git, and running it inline on the pump goroutine would
// stall every other event behind it (dispatchBoardClientTool's own
// comment has the full reasoning; it applies unchanged here).
func (e *Engine) dispatchConsultClientTool(c *ConsultSession, sess *Conversation, tc *agent.ToolCall) {
	if tc == nil {
		return
	}
	sess.appendToolCall(tc.ID, "", tc.Name, tc.Name, "")
	e.send(Event{Session: c.id, Kind: EventUpdated})
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		result, err := e.dispatchConsultTool(sess.ctx, c.id, tc.Name, tc.Args)
		ok := err == nil
		if !ok {
			result = err.Error()
		}
		sess.resolveToolResult(tc.ID, ok, result)
		if r, isResolver := sess.agent().(agent.ToolResolver); isResolver {
			_ = r.Resolve(context.Background(), tc.ID, result)
		}
		e.send(Event{Session: c.id, Kind: EventUpdated})
	}()
}
