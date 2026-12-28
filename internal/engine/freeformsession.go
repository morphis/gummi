package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/attachment"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/state"
)

// A freeform session is a coding agent working in the workspace (DESIGN
// §19, §29, §30): no stages, no gates — an envelope and a thread, which is
// every structural thing a session has.
//
// This file is its working life, assembled out of two shapes that already
// exist:
//
//   - Keyed per session, idempotent to open, and a backend that idles out
//     after 20 minutes and respawns carrying its own transcript. A freeform
//     conversation outlives any one backend.
//   - From an engine.Conversation: folded so every surface renders it with
//     the same Snapshot machinery — no scheduling, no gate, no verdict, no
//     advance.
//
// What it has that neither of them does is the reason it needed its own
// file: it WRITES. So it takes the workspace as its cwd, the session's
// per-session lock for as long as a backend lives, the session's envelope
// as a real cap. What it does NOT do is commit for the agent: gummi does no
// git (DESIGN §30), so what a turn leaves loose stays in the workspace
// until somebody means to keep it.
//
// What it deliberately does NOT have is a gate, a
// verdict, a round cap or a kickoff. The corrective-round cap exists to
// stop an unattended loop from spinning; here the human is the loop, and
// the envelope is the only bound.

// freeformIdleTimeout bounds how long a freeform session's backend stays
// spawned with no turns sent (long enough to read what the agent did before
// the next turn, short enough that an abandoned conversation's subprocess
// does not outlive the session). Engine.freeformIdleTimeout is seeded
// from it so a test can shrink it.
const freeformIdleTimeout = 20 * time.Minute

// FreeformSession is one freeform session's whole working life: the agent
// conversation, the workspace it writes in, the lock that keeps a second
// gummi out of it, and the envelope it spends against.
//
// One exists per session for this engine's lifetime (OpenFreeform is
// idempotent per session). The backend it holds is not as long-lived: the
// idle timeout closes it and the next turn respawns one carrying this
// session's own transcript, so sess is swapped rather than fixed and mu
// guards the swap.
type FreeformSession struct {
	engine *Engine
	id     domain.SessionID
	// rc/backend are resolved at OpenFreeform and reused by every respawn.
	// They change only through SwitchSessionModel, which swaps them under
	// mu and stops the backend so the next turn respawns on the new pair.
	rc      agentChoice
	backend string

	mu   sync.Mutex
	sess *Conversation
	// workDir is where the session works (the workspace root), known once a
	// backend has spawned;
	// Commands reads the project's command files from it.
	workDir string
	// compacts is the spawned backend's Capabilities.Compact: whether
	// Commands offers /compact.
	compacts bool
	// dirsStale is set when a repository was attached or detached: the
	// running backend was started without it, so the next turn starts a
	// fresh one (guarded by mu).
	dirsStale bool
	// agentCommands is the last list of slash commands a backend said it
	// answers itself (agent.Commander), kept across a respawn of the same
	// backend, which knows none until its first turn.
	agentCommands []string
	// compacting is set while a /compact turn on a backend without
	// compaction of its own is in flight: its reply is the summary the
	// conversation is replaced with when the turn ends (finishCompact).
	compacting bool
	// handingOff is set while a /handoff turn (or teamwork_handoff tool call)
	// is in flight, carrying who asked for it: its reply (or handoffBrief
	// when set by a tool) is the handoff the conversation restarts on when
	// the turn ends (finishHandoff).
	handingOff   context.Context
	handoffBrief string
	// wokeParentThisTurn is set when this session wakes its parent via a
	// board_post @mention during the current turn, so childTurnEnded does
	// not send a duplicate wake carrying the same reply moments later.
	wokeParentThisTurn bool
	// preTurnDirty snapshots git status paths at turn start for non-read-only
	// swarm members with Owns patterns so post-turn diff audits flag only
	// newly modified/created out-of-scope files.
	preTurnDirty map[string]struct{}
	// gummi's own watches (freeformwatch.go): running, and ended with an
	// exit still to report. They outlive any one backend.
	watches      []*freeformWatch
	watchEnded   []*freeformWatch
	watchSeq     int
	watchWG      sync.WaitGroup
	watchStop    chan struct{}
	watchStopped bool
	watchSent    time.Time
	// queue holds the lines sent while a turn was in flight, oldest
	// first, guarded by mu. They go to the agent together as the next
	// turn once this one ends (drainQueue) — including a turn that ended
	// because it was interrupted, which is how "stop, and do this
	// instead" is said — and until then each can be taken back.
	queue []queuedTurn
	// deferDrain pauses drainQueue while SendOrInterrupt is issuing an
	// interrupt so an EventIdle racing on the pump cannot start the queued
	// steering turn before Interrupt returns. drainPending records that
	// EventIdle arrived while deferred so SendOrInterrupt drains afterward.
	deferDrain   bool
	drainPending bool

	// objective is the session's objective (objective.go), read from the
	// store once (objLoaded) and kept here so a render does not query it;
	// auditing is set while its audit runs. Both guarded by mu.
	objective *domain.Objective
	objLoaded bool
	auditing  bool

	// writeMu serializes one session's memory writes (freeformmemory.go):
	// an MCP backend may issue two memory_write calls in parallel —
	// mcpsock dispatches each in its own goroutine — and a rename-based
	// replace racing an append would drop the append onto the replaced
	// inode. Native backends are pump-serialized and never race; this
	// is for the ones that can.
	writeMu sync.Mutex

	// lockMu guards release, this engine's hold on the session's per-session
	// lock. The hold spans a BACKEND's life, not the conversation's: a
	// backend is what drives the session, and while one exists a second
	// gummi arriving must be excluded from driving it too.
	//
	// It is deliberately not the conversation's life. A session's
	// conversation outlives its backend — across the idle timeout, and
	// across a restart (restoreFreeformLocked) — and a lock held for all of
	// that would mean a workspace left open overnight blocks every other
	// process from every session on it, including ones nobody has touched.
	lockMu  sync.Mutex
	release func()

	idleMu    sync.Mutex
	idleTimer *time.Timer

	// limitTimer is the wait for a backend's usage limit to lift
	// (limitresume.go), under idleMu with the idle timer.
	limitTimer *time.Timer
}

// OpenFreeform starts (or reuses) a session's conversation, taking the
// session's per-session lock on the way. Every later call — another turn,
// reopening the session page — returns the identical *FreeformSession.
//
// It refuses a session that is not freeform: a retired workflow row is
// read-only and never run.
func (e *Engine) OpenFreeform(ctx context.Context, f domain.Session) (*FreeformSession, error) {
	if !f.IsFreeform() {
		return nil, fmt.Errorf("%s is a %s session: it runs through its stages, not as a freeform session", f.ID, f.Kind)
	}
	if f.Stage == domain.StageDone {
		return nil, fmt.Errorf("%s is closed; reopen it before sending it a turn", f.ID)
	}
	// Serialized end to end: spawning a backend is too slow to hold e.mu
	// across, so a check-then-act around a released lock would let two
	// callers for the same session both see "not open yet" and both spawn
	// one — and here that would also mean
	// two writers on one session.
	e.freeformMu.Lock()
	defer e.freeformMu.Unlock()

	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return nil, errors.New("engine is closed")
	}
	if prior := e.freeform[f.ID]; prior != nil {
		e.mu.Unlock()
		return prior, nil
	}
	e.mu.Unlock()

	// sessionRole names the model even when the session names none
	// (concreteModel). Nothing is written here: opening a session is also
	// how a person reads it, and a write would redraw it under them.
	rc, backend := e.sessionRole(f)
	ff := &FreeformSession{engine: e, id: f.ID, rc: rc, backend: backend}

	if err := ff.spawn(ctx, nil, ""); err != nil {
		return nil, err
	}

	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		ff.stopBackend()
		return nil, errors.New("engine is closed")
	}
	e.freeform[f.ID] = ff
	e.mu.Unlock()
	e.send(Event{Session: f.ID, Stage: domain.StageOpen, Kind: EventStarted})
	return ff, nil
}

// FreeformHistory is the conversation of a freeform session whose session has
// ended, for a reader that wants to show what was said on a closed session.
// ok is false for a session with no ended session in this engine.
func (e *Engine) FreeformHistory(id domain.SessionID) (Snapshot, bool) {
	e.mu.Lock()
	sess := e.freeformClosed[id]
	e.mu.Unlock()
	if sess == nil {
		return Snapshot{}, false
	}
	return sess.Snapshot(), true
}

// Session returns ff's current backend session, or nil if none has ever
// spawned — AnswerAs's and the UI's hook into a freeform session's own
// session, which e.live never holds (OpenFreeform's doc comment).
func (ff *FreeformSession) Conversation() *Conversation {
	ff.mu.Lock()
	defer ff.mu.Unlock()
	return ff.sess
}

// Freeform looks up a session's freeform session without ever spawning one —
// the read path a render or a delivery uses (the diff surface's request
// changes) to reach whatever exists without opening a backend as a side
// effect of asking.
func (e *Engine) Freeform(id domain.SessionID) *FreeformSession {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.freeform[id]
}

// spawn starts a fresh backend for ff, seeded with the given transcript
// (nothing on the first open, this session's own history on a respawn).
// It installs the new *Session on ff and starts its pump, but never
// touches e.freeform: the caller decides whether this is a first install
// or a respawn of an already-registered session.
func (ff *FreeformSession) spawn(ctx context.Context, seed []Message, resumeID string) error {
	e := ff.engine
	ff.mu.Lock()
	rc, backend := ff.rc, ff.backend
	ff.mu.Unlock()
	ag, err := e.sessionAgent(backend)
	if err != nil {
		return fmt.Errorf("%s's session: %w", ff.id, err)
	}
	// The session lock, for as long as this backend exists. A second gummi
	// driving the session is excluded from here until the backend stops, and
	// the refusal names that rather than a git failure further in.
	if err := ff.takeLock(); err != nil {
		return fmt.Errorf("%s is being driven elsewhere: %w", ff.id, err)
	}
	f, err := e.session(ctx, ff.id)
	if err != nil {
		ff.dropLock()
		return err
	}
	// Where the session works: the workspace root (Engine.locate,
	// DESIGN §30).
	workDir, err := e.locate(ctx, f)
	if err != nil {
		ff.dropLock()
		return err
	}
	ff.mu.Lock()
	ff.workDir = workDir
	ff.compacts = ag.Capabilities().Compact
	ff.mu.Unlock()

	sctx, cancel := context.WithCancel(context.Background())
	sess := &Conversation{
		Session:     f,
		Role:        agent.RoleImplementer,
		Interactive: true,
		state:       StateInteractive,
		done:        make(chan struct{}),
		ctx:         sctx,
		cancel:      cancel,
		startedAt:   time.Now(),
	}
	sess.setSpawnInfo(ag.Name(), rc.Model, ag.Capabilities().ClientTools)
	sess.setByokRate(ag.CreditRate(rc.Model))
	if len(seed) > 0 {
		sess.transcript = append(sess.transcript, seed...)
	}

	// The envelope, as a real cap: recomputed on every respawn from what
	// the session has left, so a long conversation's later backends are
	// capped by what is actually still there rather than by what was left
	// when it opened. This is the one floor a freeform session keeps.
	budget := e.sessionBudget(f, sess.rate())
	sess.setBudget(budget)
	e.seedSessionSpend(sess)

	// Place static workspace/environment hints first, then static tool/role
	// hints, and append per-session dynamic hints (session memory, session ID,
	// opening prompt, budget, replay) last so sibling workers share the
	// longest possible KV prefix cache on local inference backends.
	hints := e.freeformStaticHints()
	replay := freeformReplayHint(seed, ag.Capabilities().Resume && resumeID != "")

	// gummi's tools reach the model by whichever of the two routes the
	// backend supports: natively, or over this session's own inbound MCP
	// endpoint. A backend with neither falls back to the fenced-block
	// convention for ask_user.
	var tools []agent.ToolDef
	var mcpPath string
	var mcpTeardown func()
	isSwarmMember := false
	readOnly := false
	if caps := ag.Capabilities(); caps.ClientTools || caps.MCPTools {
		tools = freeformTools()
		hints = append(hints, freeformToolHint)
		// gummi's own watch, for a backend with no Monitor of its own
		var extra []agent.ToolDef
		if !caps.NativeWatch {
			extra = []agent.ToolDef{watchTool(), unwatchTool()}
			tools = append(tools, extra...)
			hints = append(hints, freeformWatchHint)
		}
		// Project memory (freeformmemory.go): the workspace's global
		// memory — read-only to the session — and the session's own
		// files under .gummi/memory, inlined at spawn by memorySession
		// and filled as the session works. Offered on every freeform
		// backend with a tool route — independent of whether it has
		// a Monitor of its own.
		extra = append(extra, memoryReadTool(), memoryWriteTool(), pastSearchTool())
		tools = append(tools, memoryReadTool(), memoryWriteTool(), pastSearchTool())
		hints = append(hints, freeformMemoryHint, pastSearchHint)
		// The pack's staging tools (skillstage.go), where the pack
		// reaches this backend at all (§23.2).
		if skill := e.sessionSkillToolsFor(ag); len(skill) > 0 {
			extra = append(extra, skill...)
			tools = append(tools, skill...)
			hints = append(hints, skillStageHint)
		}
		// the sessions this one starts, steers, answers and closes (DESIGN
		// §30), and the schedules it proposes
		isOrchestrator := e.isTeamworkOrchestrator(ctx, f.ID)
		if !f.IsChild() {
			own := agentTools()
			extra = append(extra, own...)
			tools = append(tools, own...)
			hint := agentToolHint
			if !e.MayStartSessions(ctx, f.ID) {
				hint += agentToolHintNoAllowance
			}
			hints = append(hints, hint)
		} else if isOrchestrator {
			// A teamwork's Project Orchestrator is a child session that
			// coordinates its own roster (DESIGN §35, decision 42): give it
			// session_answer and session_escalate so worker questions go
			// through it first.
			own := orchestratorQuestionTools()
			extra = append(extra, own...)
			tools = append(tools, own...)
		}
		// the swarm this session coordinates, or the one it sits on: board
		// tools ride with membership (DESIGN §3x), and the swarm's row is
		// written before either kind of session spawns
		if role, on, err := e.swarmRoleOf(ctx, f); err == nil && on {
			var swarm []agent.ToolDef
			if role.coordinator {
				if isOrchestrator {
					// A teamwork's Project Orchestrator carries its own
					// hint (teamworkOrchestratorHint) and a named swarm;
					// omit swarm_start and swarmCoordinatorHint, and use
					// the teamwork-aware board_post description.
					swarm = orchestratorSwarmTools()
				} else {
					swarm = coordinatorSwarmTools()
					hints = append(hints, swarmCoordinatorHint)
				}
			} else {
				isSwarmMember = true
				swarm = memberBoardTools()
				hints = append(hints, swarmMemberHint)
				if tw, ok, terr := e.cfg.Store.TeamworkBySwarm(ctx, role.swarm.ID); terr == nil && ok {
					swarm = append(swarm, teamworkNoteAppendTool())
					if ah := teamworkArtifactsHint(e.teamworkArtifactsRoot(tw.Project)); ah != "" {
						hints = append(hints, ah)
					}
				}
				if role.member.ReadOnly {
					if caps.ReadOnlyEnforce {
						readOnly = true
					} else {
						hints = append(hints, swarmReadOnlyHint)
					}
				}
			}
			extra = append(extra, swarm...)
			tools = append(tools, swarm...)
		}
		// the teamwork this session runs as Sentinel, or orchestrates: the
		// ledger and board tools ride with the role (DESIGN §3y), and the
		// teamwork's row is written before either kind of session spawns
		if twTools, hint, on := e.teamworkToolsOf(ctx, f); on {
			extra = append(extra, twTools...)
			tools = append(tools, twTools...)
			hints = append(hints, hint)
		}
		path, teardown, merr := e.startMCPEndpoint(ctx, f, extra...)
		if merr != nil {
			cancel()
			return merr
		}
		mcpPath, mcpTeardown = path, teardown
	} else {
		hints = append(hints, askConventionHint)
	}
	hints = append(hints, e.freeformDynamicHints(ctx, f, workDir, budget, ag)...)
	if replay != "" {
		hints = append(hints, replay)
	}

	var outputTokenMax int
	disableSubagents := isSwarmMember
	if !disableSubagents {
		if _, ok, err := e.cfg.Store.TeamworkBySuccessAuditor(ctx, f.ID); err == nil && ok {
			disableSubagents = true
		}
	}
	if disableSubagents {
		// Cap single-step output on swarm workers and success auditors so
		// runaway thinking loops cannot pin a local inference slot for 10+ minutes.
		outputTokenMax = swarmMemberOutputTokenMax
	}

	agentSess, err := ag.NewSession(ctx, agent.SessionOpts{
		WorkDir:          workDir,
		Role:             agent.RoleImplementer,
		Model:            rc.Model,
		Effort:           rc.Effort,
		SystemHints:      hints,
		MaxCredits:       backendCap(f, budget),
		Tools:            tools,
		ReadOnly:         readOnly,
		OutputTokenMax:   outputTokenMax,
		DisableSubagents: disableSubagents,
		MCPSockPath:      mcpPath,
		GummiSessionID:   string(ff.id),
		// The session lives past its turns, so the backend's own watch
		// and backgrounded commands have somewhere to report back to.
		Watch:      true,
		ScratchDir: e.scratchFilesDirFor(ff.id),
		// Image bytes a backend returns are kept in the workspace's
		// attachment store, which the page already draws.
		ImageSink: func(data []byte, name string) string {
			ref, err := e.Attachments().Put(bytes.NewReader(data), name)
			if err != nil {
				return ""
			}
			return attachment.Link(ref)
		},
		// The workspace skill pack at its published revision (§23.2).
		// One conversation for the session's life: a reopen or a switch of
		// backend carries it on, and keeps the revision it started with.
		SkillDirs: e.skillDirsFor(ctx, ag, &f, string(ff.id), resumeID != "" || len(seed) > 0),
		// ResumePath and ResumeID are how a freeform conversation survives
		// a restart on a backend that keeps its own: the path is stable per
		// session (one conversation for the session's whole life), and the id is whatever the last backend
		// reported, restored with the row. A backend that cannot resume
		// ignores both and reads the replay hint instead.
		ResumePath: resumeSessionPath(e.cfg.Workspace, ff.id, agent.RoleImplementer),
		ResumeID:   resumeID,
	})
	if err != nil {
		if mcpTeardown != nil {
			mcpTeardown()
		}
		cancel()
		ff.dropLock()
		return fmt.Errorf("starting %s's freeform session: %w", ff.id, err)
	}
	sess.setMCPTeardown(mcpTeardown)
	if !sess.attachAgent(agentSess) {
		_ = agentSess.Close()
		if mcpTeardown != nil {
			mcpTeardown()
		}
		cancel()
		ff.dropLock()
		return errors.New("engine is closed")
	}
	sess.setState(StateInteractive)
	e.flushEnvNotices(sess)

	ff.mu.Lock()
	ff.sess = sess
	ff.mu.Unlock()

	e.wg.Add(1)
	go func() { defer e.wg.Done(); e.pumpFreeform(ff, sess, agentSess) }()
	ff.armIdleTimer()
	return nil
}

// freeformHints is the whole system-prompt stack a freeform session's
// session gets (DESIGN §19). It is deliberately short, and what is
// missing from it is the design:
//
//   - No stage contract, because there is no stage. Nothing here tells
//     the agent to converge on a plan, fill a section, or emit a verdict.
//   - No artifact, because a freeform session has none. A stage session is
//     told where its document is and to write its progress into it; this
//     one is told the opposite — the thread is the record.
//   - No gate. A stage session is told what its gate will demand; this
//     one has nothing to earn, and saying so is what keeps it from
//     inventing ceremony nobody asked for.
//
// swarmMemberOutputTokenMax caps per-step output on swarm/teamwork workers
// (honored by opencode via OPENCODE_EXPERIMENTAL_OUTPUT_TOKEN_MAX) so a
// single runaway reasoning loop cannot hold a local GPU slot for 10+ minutes.
const swarmMemberOutputTokenMax = 16384

// freeformStaticHints returns the workspace-wide static hints shared across
// all sessions in this workspace so they form a cacheable prefix.
func (e *Engine) freeformStaticHints() []string {
	var hints []string
	if session := e.environmentNote(); session != "" {
		hints = append(hints, session)
	}
	if root := e.cfg.Workspace.Root; root != "" {
		if session := e.repoInstructionsNote(root); session != "" {
			hints = append(hints, session)
		}
	}
	hints = append(hints, repoInstructionsPrecedenceFreeform)
	return hints
}

// freeformDynamicHints returns the per-session dynamic hints (session memory,
// session ID/opening prompt/workdir contract, and remaining budget), placed
// after static workspace and tool hints to maximize KV prefix cache sharing.
func (e *Engine) freeformDynamicHints(_ context.Context, f domain.Session, workDir string, budget float64, ag agent.Agent) []string {
	var hints []string
	// Project memory — the workspace's global memory and this session's
	// session memory — is the read-at-the-start half; it rides only a
	// backend that has a tool route, because its own text promises the
	// tools that fill it.
	if caps := ag.Capabilities(); caps.ClientTools || caps.MCPTools {
		if session := e.memorySession(f.ID); session != "" {
			hints = append(hints, session)
		}
	}
	hints = append(hints, freeformContractHint(f, workDir))
	if budget > 0 {
		hints = append(hints, budgetHintFreeform(budget))
	}
	return hints
}

// feature reads the session's authoritative row, so a respawn sees the
// envelope a top-up raised rather than the copy the session opened with. Without a store (tests, a
// transient engine) there is nothing to read and the caller's copy is all
// there is, which is why this returns an error rather than silently
// handing back a zero Feature.
func (e *Engine) session(ctx context.Context, id domain.SessionID) (domain.Session, error) {
	if e.cfg.Store == nil {
		return domain.Session{}, fmt.Errorf("no store: cannot resolve %s", id)
	}
	return e.cfg.Store.GetSession(ctx, id)
}

// ensureBackend returns ff's current backend, respawning one — carrying
// over ff's own accumulated transcript — when the last one has idled out.
// Session.Live() is the predicate that makes the respawn trigger exactly
// when the backend is gone and never while a turn is in flight.
func (ff *FreeformSession) ensureBackend(ctx context.Context) (*Conversation, error) {
	ff.mu.Lock()
	sess := ff.sess
	stale := ff.dirsStale
	ff.dirsStale = false
	ff.mu.Unlock()
	spent := sess != nil && sess.isExhausted()
	// a backend that failed (its process died, its run errored) is not
	// one to hand the next turn to: a fresh one picks the conversation up
	failed := sess != nil && sess.errValue() != nil
	if sess != nil && sess.Live() && !spent && !failed && !stale {
		return sess, nil
	}
	// An exhausted session is respawned rather than refused — but only once
	// the envelope actually has room, since the respawn recomputes its cap
	// from what is left. This is what makes "raise the envelope to carry
	// on" true: the exhaustion latch is per backend, so a topped-up session
	// gets a fresh one instead of a conversation that refuses every turn
	// for the rest of the workspace's life.
	if spent {
		f, ferr := ff.engine.session(ctx, ff.id)
		if ferr != nil {
			return nil, ferr
		}
		if ff.engine.sessionBudget(f, sess.rate()) <= 0 {
			root := ff.engine.rootSession(ctx, f)
			return nil, fmt.Errorf("%s has spent its budget of %s; raise it to carry on", root.ID, domain.FormatDollars(float64(root.Budget.Envelope)))
		}
	}
	var seed []Message
	var resumeID string
	var open *Ask
	if sess != nil {
		snap := sess.Snapshot()
		seed = snap.Transcript
		open = snap.PendingAsk
		// The conversation the last backend was keeping, so a backend that
		// can pick its own up is asked to. It survives a restart because
		// the row carries it (restoreFreeformLocked).
		resumeID = snap.AgentSessionID
	}
	if stale && sess != nil && sess.Live() {
		// repositories were attached or detached since this backend
		// started: it opens the directories it was given at its start, so
		// a new one is started with the new set, picking its conversation
		// up where the old one left it
		sess.setState(StateDone)
		sess.stop()
	}
	if (spent || failed) && sess.Live() {
		// A spent backend is still running — exhaustFreeform stops the turn,
		// not the process — so it has to be stopped before its replacement
		// exists. Otherwise its pump outlives the session it was started
		// for, and Engine.Close, which joins every pump, waits forever.
		sess.setState(StateDone)
		sess.stop()
	}
	if err := ff.spawn(ctx, seed, resumeID); err != nil {
		return nil, err
	}
	ff.mu.Lock()
	sess = ff.sess
	ff.mu.Unlock()
	// An open question outlives its backend: a person may answer after the
	// backend idled out. The respawned session did not ask it, so it
	// carries the question cut from any call, as reattachForAnswer does;
	// without it the answer finds "no open question", the session stops
	// showing one, and a line typed instead goes in as an ordinary turn.
	if open != nil {
		carried := *open
		carried.CallID, carried.Outlived = "", false
		sess.trySetPendingAsk(&carried)
	}
	return sess, nil
}

// Send delivers one turn to the session's freeform session, respawning its
// backend first if the last one idled out.
//
// It is the single entry point for every kind of feedback a freeform session
// takes — a person's prose in the thread, and the diff surface's compiled
// review comments — because they are the same thing to the agent: a turn.
// That is the whole of what replaces a stage's kickoff, its verdict
// grammar and its bounce edges.
func (ff *FreeformSession) Send(ctx context.Context, msg string) error {
	return ff.SendTurn(ctx, msg, nil)
}

// SendTurn is Send's image-carrying form: a turn with images is delivered
// natively, or refused with agent.ErrImagesUnsupported before anything is
// appended or recorded.
//
// A turn sent while the agent is still on the last one is queued rather
// than refused: the person said it, and the agent should hear it next.
func (ff *FreeformSession) SendTurn(ctx context.Context, msg string, images []AttachmentRef) error {
	cmds := ff.Commands()
	// the session's own commands that are not a turn for the agent are
	// answered here, before a backend is woken for them
	if len(images) == 0 {
		if c, args, ok := builtinFor(cmds, msg); ok {
			if handled, err := ff.runBuiltin(ctx, c, args, cmds); handled {
				return err
			}
		}
	}
	sess, err := ff.ensureBackend(ctx)
	if err != nil {
		return err
	}
	a := sess.agent()
	if a == nil {
		return fmt.Errorf("%s's freeform session has no live agent", ff.id)
	}
	// A line typed while a question is open is an answer waiting to be
	// given, not a turn: the agent is blocked on the question, and a line
	// delivered as a turn would reach it without closing the decision, so
	// the session would keep asking for the answer it already has. Refused
	// before anything is echoed or recorded, as Engine.SendTurn does; the
	// answer goes through the question itself.
	if sess.Snapshot().PendingAsk != nil {
		return fmt.Errorf("%s is waiting on your answer: %w", ff.id, agent.ErrBusy)
	}
	if len(images) > 0 {
		if err := ff.engine.checkImageCapable(sess); err != nil {
			return err
		}
	}
	if sess.Busy() {
		ff.enqueue(ctx, msg, images)
		return nil
	}
	triage := ff.wantsTriage(ctx, sess, cmds, msg)
	sess.appendUserImages(msg, actorOf(ctx), images)
	ff.engine.persist(sess)
	sess.setBusy(true)
	ff.capturePreTurnDirty(ctx)
	ff.armIdleTimer()
	ff.engine.send(Event{Session: ff.id, Stage: domain.StageOpen, Kind: EventUpdated})
	// the transcript keeps the line as typed; the agent hears what a
	// "/name" in it stands for
	wire := expandProjectCommands(cmds, ff.WorkDir(), msg)
	if b, args, ok := builtinFor(cmds, msg); ok && b.Name == grillMeCommand.Name {
		wire = grillMeTurnPrompt(args)
	}
	ff.mu.Lock()
	ff.wokeParentThisTurn = false
	compacts := ff.compacts
	ff.mu.Unlock()
	var sendErr error
	if b, args, ok := builtinFor(cmds, msg); ok && len(images) == 0 && b.Name == handoffCommand.Name {
		// every backend is asked for the handoff as a turn, even one that
		// compacts itself: what it writes is the next session's first message
		prompt := handoffPrompt
		if args != "" {
			prompt += "\n\nThe next session should focus on: " + args
		}
		ff.mu.Lock()
		ff.handingOff = context.WithoutCancel(ctx)
		ff.mu.Unlock()
		sendErr = a.Send(ctx, prompt)
	} else if c, ok := a.(agent.Compactor); ok && compacts && len(images) == 0 && isCompactLine(cmds, msg) {
		sendErr = c.Compact(ctx)
	} else if b, args, ok := builtinFor(cmds, msg); ok && !compacts && len(images) == 0 && b.Name == compactCommand.Name {
		// a backend with no compaction of its own is asked for a summary,
		// which replaces the conversation once the turn ends
		prompt := compactPrompt
		if args != "" {
			prompt += "\n\nGive particular weight to: " + args
		}
		ff.mu.Lock()
		ff.compacting = true
		ff.mu.Unlock()
		sendErr = a.Send(ctx, prompt)
	} else if triage {
		// the conversation's first request is read by triage before the
		// agent hears it (triage.go). That is a one-shot's wait, so the
		// turn goes on from here, already busy and recorded, and a failure
		// to send it arrives as a turn's own failures do.
		go func() {
			ctx := context.WithoutCancel(ctx)
			w := wire
			ff.triage(ctx, sess, msg)
			_ = ff.settleSend(ctx, sess, msg, images, ff.sendPlain(ctx, sess, a, cmds, msg, w, images))
		}()
		return nil
	} else {
		sendErr = ff.sendPlain(ctx, sess, a, cmds, msg, wire, images)
	}
	return ff.settleSend(ctx, sess, msg, images, sendErr)
}

// sendPlain sends a turn the person (or gummi) wrote as wire, images and
// all.
func (ff *FreeformSession) sendPlain(ctx context.Context, sess *Conversation, a agent.Session, cmds []ProjectCommand, msg, wire string, images []AttachmentRef) error {
	// a turn the person sent asks, once, whether the pack skills the
	// session used held up (skillstage.go); the transcript keeps the
	// line as typed. Not on a line the backend runs itself: the note
	// would reach the command as its arguments.
	var asked []string
	if !isBackendCommandLine(cmds, msg) {
		var note string
		note, asked = ff.engine.takeSkillAsk(ff.id, sess.Snapshot().AgentName)
		wire = withSkillAsk(wire, note)
	}
	var sendErr error
	if len(images) > 0 {
		sendErr = a.(agent.ImageSender).SendTurn(ctx, agent.Turn{Text: wire, Images: ff.engine.turnImages(images)})
	} else {
		sendErr = a.Send(ctx, wire)
	}
	if sendErr != nil {
		ff.engine.requeueSkillAsk(ff.id, asked)
	}
	return sendErr
}

// settleSend is what a turn's send left: nothing on success; a refusal
// undone, and a busy backend's turn queued; any other failure set on the
// session.
func (ff *FreeformSession) settleSend(ctx context.Context, sess *Conversation, msg string, images []AttachmentRef, sendErr error) error {
	if sendErr != nil {
		if errors.Is(sendErr, agent.ErrBusy) || errors.Is(sendErr, agent.ErrImagesUnsupported) {
			// Same undo Engine.SendTurn gives a live steer: a refusal that
			// only surfaces this late (a busy backend, or copilot's
			// per-model vision check, which checkImageCapable's structural
			// gate can't see) must leave no echo and nothing durably
			// recorded — persist rewrites the whole session row, so
			// re-running it after the drop erases the turn from what a
			// restart would restore.
			sess.dropUnsentUser(msg)
			ff.engine.persist(sess)
			if errors.Is(sendErr, agent.ErrBusy) {
				// busy by the backend's own reckoning rather than ours: the
				// same "not now" the check above answers by queueing
				ff.enqueue(ctx, msg, images)
				return nil
			}
			ff.engine.send(Event{Session: ff.id, Stage: domain.StageOpen, Kind: EventUpdated})
			return sendErr
		}
		sess.setError(sendErr)
		ff.engine.send(Event{Session: ff.id, Stage: domain.StageOpen, Kind: EventError, Err: sendErr})
		return sendErr
	}
	return nil
}

// queuedTurn is one line waiting for the turn in flight to end. ctx keeps
// who said it (WithActor) but not the request it arrived on, which is
// long finished by the time the line is sent.
type queuedTurn struct {
	ctx    context.Context
	text   string
	images []AttachmentRef
}

func (ff *FreeformSession) enqueue(ctx context.Context, msg string, images []AttachmentRef) {
	ff.mu.Lock()
	ff.queue = append(ff.queue, queuedTurn{ctx: context.WithoutCancel(ctx), text: msg, images: images})
	ff.mu.Unlock()
	ff.engine.send(Event{Session: ff.id, Stage: domain.StageOpen, Kind: EventUpdated})
}

// Commands is the project's command files as the workspace has them now, read afresh each time so an edit to one is picked up by the next
// turn, then the session's own commands (freeformbuiltins.go), offered on
// every backend, a file of the same name winning over one. The files are
// empty until the session's first backend has found its worktree. Last
// come the commands and skills the backend says it answers itself
// (agent.Commander), sent to it as typed; a file or one of the session's
// own of the same name wins over those too.
func (ff *FreeformSession) Commands() []ProjectCommand {
	cmds := LoadProjectCommands(ff.WorkDir())
	files := len(cmds)
	for _, b := range SessionCommands() {
		if _, _, clash := FindProjectCommand(cmds[:files], "/"+b.Name); !clash {
			cmds = append(cmds, b)
		}
	}
	backend, names := ff.backendCommands()
	for _, n := range names {
		if _, _, clash := FindProjectCommand(cmds, "/"+n); !clash {
			cmds = append(cmds, ProjectCommand{
				Name:        n,
				Description: backend + "'s own command or skill — sent to it as typed",
				Backend:     backend,
			})
		}
	}
	return cmds
}

// backendCommands is the backend's name and the slash commands it says it
// answers itself. A respawned backend of the same kind knows none until
// its first turn, so the last list heard stands in until then; one that
// lists none at all (any but claude) clears it.
func (ff *FreeformSession) backendCommands() (string, []string) {
	ff.mu.Lock()
	sess := ff.sess
	ff.mu.Unlock()
	if sess == nil {
		return "", nil
	}
	a, name := sess.agent(), sess.backendName()
	c, commander := a.(agent.Commander)
	var heard []string
	if commander {
		heard = c.SlashCommands()
	}
	ff.mu.Lock()
	defer ff.mu.Unlock()
	switch {
	case len(heard) > 0:
		ff.agentCommands = heard
	case a != nil && !commander:
		ff.agentCommands = nil
	}
	if len(ff.agentCommands) == 0 {
		return "", nil
	}
	return name, ff.agentCommands
}

// WorkDir is where the session works (the workspace root), "" until a
// backend has spawned.
func (ff *FreeformSession) WorkDir() string {
	ff.mu.Lock()
	defer ff.mu.Unlock()
	return ff.workDir
}

// Queued is the lines waiting for the turn in flight, oldest first.
func (ff *FreeformSession) Queued() []string {
	ff.mu.Lock()
	defer ff.mu.Unlock()
	out := make([]string, len(ff.queue))
	for i, q := range ff.queue {
		out[i] = q.text
	}
	return out
}

// Unqueue takes back the i'th waiting line before it is sent, returning
// its text so a caller can hand it back to the composer to be edited. ok
// is false when it is no longer waiting — sent already, or never there.
func (ff *FreeformSession) Unqueue(i int) (text string, ok bool) {
	ff.mu.Lock()
	if i < 0 || i >= len(ff.queue) {
		ff.mu.Unlock()
		return "", false
	}
	text = ff.queue[i].text
	ff.queue = append(ff.queue[:i], ff.queue[i+1:]...)
	ff.mu.Unlock()
	ff.engine.send(Event{Session: ff.id, Stage: domain.StageOpen, Kind: EventUpdated})
	return text, true
}

// takeQueue takes everything waiting as one turn, the way it reads to a
// person: several things said while the agent was busy, each its own
// paragraph. It takes nothing while a question is open: that is waiting on
// an answer, and a queued line is not one. ok is false when there is
// nothing to send.
func (ff *FreeformSession) takeQueue(sess *Conversation) (queuedBatch, bool) {
	if sess.Snapshot().PendingAsk != nil {
		return queuedBatch{}, false
	}
	ff.mu.Lock()
	q := ff.queue
	ff.queue = nil
	ff.mu.Unlock()
	return joinQueue(q)
}

// queuedBatch is the waiting lines joined into one turn: the first line's
// context (who said it) and the text and images of all of them.
type queuedBatch struct {
	ctx    context.Context
	text   string
	images []AttachmentRef
}

// joinQueue joins lines into one batch, the way they read to a person.
func joinQueue(q []queuedTurn) (queuedBatch, bool) {
	if len(q) == 0 {
		return queuedBatch{}, false
	}
	var b queuedBatch
	texts := make([]string, len(q))
	for i, t := range q {
		texts[i] = t.text
		b.images = append(b.images, t.images...)
	}
	b.ctx = q[0].ctx
	b.text = strings.Join(texts, "\n\n")
	return b, true
}

// drainQueue sends the waiting lines off the pump, since a send can block
// on the backend the pump is draining.
func (ff *FreeformSession) drainQueue(sess *Conversation) {
	ff.mu.Lock()
	if ff.deferDrain {
		ff.drainPending = true
		ff.mu.Unlock()
		return
	}
	ff.mu.Unlock()
	b, ok := ff.takeQueue(sess)
	if !ok {
		// nothing the person said is waiting: the objective, if one is
		// running, decides whether gummi sends the next turn
		ff.advanceObjective(sess)
		return
	}
	go func() {
		// an error is the session's own and already on it (SendTurn)
		_ = ff.SendTurn(b.ctx, b.text, b.images)
	}()
}

// CanSoftSteer reports whether ff currently has a live backend that supports
// injecting a steering message mid-turn without aborting an active tool call.
func (ff *FreeformSession) CanSoftSteer() bool {
	ff.mu.Lock()
	sess := ff.sess
	ff.mu.Unlock()
	if sess == nil {
		return false
	}
	st, ok := sess.agent().(agent.Steerer)
	return ok && st.CanSoftSteer()
}

// SendOrSteer delivers msg to ff. If a turn is in flight and the backend
// supports soft mid-turn steering (agent.Steerer), msg is injected at the
// next step boundary without aborting an active tool execution. Otherwise,
// it falls back to SendOrInterrupt (or SendTurn when idle).
func (ff *FreeformSession) SendOrSteer(ctx context.Context, msg string) error {
	sess, err := ff.ensureBackend(ctx)
	if err != nil {
		return err
	}
	if sess.Snapshot().PendingAsk != nil {
		return fmt.Errorf("%s is waiting on your answer: %w", ff.id, agent.ErrBusy)
	}
	if !sess.Busy() {
		return ff.SendTurn(ctx, msg, nil)
	}
	if st, ok := sess.agent().(agent.Steerer); ok && st.CanSoftSteer() {
		if err := st.Steer(ctx, msg); err == nil {
			sess.appendUserImages(msg, actorOf(ctx), nil)
			ff.engine.persist(sess)
			ff.engine.send(Event{Session: ff.id, Stage: domain.StageOpen, Kind: EventUpdated})
			return nil
		}
	}
	return ff.SendOrInterrupt(ctx, msg)
}

// SendOrInterrupt delivers msg to ff, interrupting any in-flight turn so msg
// runs next as soon as the interrupted turn settles. If no turn is in flight,
// msg is sent directly without interrupting.
func (ff *FreeformSession) SendOrInterrupt(ctx context.Context, msg string) error {
	sess, err := ff.ensureBackend(ctx)
	if err != nil {
		return err
	}
	if sess.Snapshot().PendingAsk != nil {
		return fmt.Errorf("%s is waiting on your answer: %w", ff.id, agent.ErrBusy)
	}
	ff.mu.Lock()
	if !sess.Busy() {
		ff.mu.Unlock()
		return ff.SendTurn(ctx, msg, nil)
	}
	ff.queue = append(ff.queue, queuedTurn{ctx: context.WithoutCancel(ctx), text: msg})
	ff.deferDrain = true
	ff.mu.Unlock()
	ff.engine.send(Event{Session: ff.id, Stage: domain.StageOpen, Kind: EventUpdated})

	err = ff.engine.InterruptFreeform(ctx, ff.id)

	ff.mu.Lock()
	ff.deferDrain = false
	shouldDrain := ff.drainPending
	ff.drainPending = false
	ff.mu.Unlock()
	if shouldDrain {
		ff.drainQueue(sess)
	}
	return err
}

// Kickoff sends the session's brief as the session's first turn, and does
// nothing at all if the conversation has already started.
//
// It exists because a freeform session's description is the task: the person
// typed it into the creation dialog and expects work to begin, not to have
// to retype it into the thread. The brief is also in the session's system
// prompt (freeformContractHint), which is what orients a RESPAWNED backend
// — this is the turn that actually starts the first one.
//
// Idempotent by the transcript rather than by a flag, so every path that
// might start a session (creating it, opening its page, delivering the first
// diff comments to a session nobody ever talked to) can call it without
// checking first, and only the first one costs anything.
func (ff *FreeformSession) Kickoff(ctx context.Context) error {
	return ff.KickoffWith(ctx, "")
}

// KickoffWith is Kickoff with the person's own opening message, verbatim:
// the text a session was started with, which the session itself cannot hold
// (it keeps a line-sized title and one-liner, domain.SplitFreeform). A
// session started from its first message wants every line of that message
// as its first turn, not the title it was shortened to. Empty falls back
// to the session's title and one-liner, which is all a session minted elsewhere
// (the TUI's form, a restart before the first turn) has to go on.
func (ff *FreeformSession) KickoffWith(ctx context.Context, opening string) error {
	ff.mu.Lock()
	sess := ff.sess
	ff.mu.Unlock()
	if sess != nil && len(sess.Snapshot().Transcript) > 0 {
		return nil
	}
	f, err := ff.engine.session(ctx, ff.id)
	if err != nil {
		return err
	}
	brief := strings.TrimSpace(opening)
	if brief == "" {
		brief = strings.TrimSpace(f.Title + "\n\n" + f.OneLiner)
	}
	if brief == "" {
		return nil
	}
	// The brief is both the turn and the document a description
	// attachment's link landed in, so it is scanned for its own links —
	// unlike a stage kickoff, which scans its spec separately from its
	// (unrelated) boilerplate text.
	live, err := ff.ensureBackend(ctx)
	if err != nil {
		return err
	}
	text, images := ff.engine.kickoffTurn(live, brief, brief)
	return ff.SendTurn(ctx, text, images)
}

// InterruptFreeform stops a freeform session's turn in flight. It is
// Engine.Interrupt's counterpart for a session that is not in e.live, and
// it keeps the backend: the conversation continues, this turn does not.
// Whatever the turn wrote before it was stopped stays in the workspace,
// uncommitted, for the next turn to carry on from.
func (e *Engine) InterruptFreeform(ctx context.Context, id domain.SessionID) error {
	ff := e.Freeform(id)
	if ff == nil {
		return fmt.Errorf("%s has no freeform session to interrupt", id)
	}
	ff.mu.Lock()
	sess := ff.sess
	ff.mu.Unlock()
	if sess == nil {
		return fmt.Errorf("%s has no live turn", id)
	}
	// stop is the person taking the wheel: a running objective pauses
	// first, so the idle the interrupt brings is not audited into a turn
	ff.pauseObjective()
	if a := sess.agent(); a != nil {
		if err := a.Interrupt(ctx); err != nil {
			return err
		}
	}
	sess.setBusy(false)
	sess.appendActivity("stopped mid-turn by the reader")
	e.persist(sess)
	e.send(Event{Session: id, Stage: domain.StageOpen, Kind: EventUpdated})
	return nil
}

// FreeformSummary is a zero-copy projection of a live freeform session's
// metadata for workspace rows, rail rendering, headers, and status bars —
// avoiding Snapshot()'s full transcript clone and watch scan.
type FreeformSummary struct {
	Busy             bool
	Auditing         bool
	Objective        *domain.Objective
	Context          agent.Context
	PendingAsk       *Ask
	TranscriptLen    int
	LastMsgLen       int
	LastMsgAt        time.Time
	Streaming        bool
	ActiveTool       string
	ActiveToolDetail string
	ActiveToolLabel  string
}

// Summary returns a zero-copy metadata summary of the session.
func (ff *FreeformSession) Summary() FreeformSummary {
	ff.mu.Lock()
	sess := ff.sess
	ff.mu.Unlock()
	obj, auditing := ff.objectiveView()
	out := FreeformSummary{
		Objective: obj,
		Auditing:  auditing,
	}
	if sess != nil {
		sess.summaryInto(&out)
	}
	return out
}

// BusyOrAuditing reports whether the session has an active turn or objective
// audit without cloning its transcript.
func (ff *FreeformSession) BusyOrAuditing() (busy, auditing bool) {
	ff.mu.Lock()
	sess := ff.sess
	auditing = ff.auditing
	ff.mu.Unlock()
	return sess != nil && sess.Busy(), auditing
}

// Objective returns a copy of the session's objective (if any) without cloning
// its transcript.
func (ff *FreeformSession) Objective() *domain.Objective {
	obj, _ := ff.objectiveView()
	return obj
}

// Context returns the session's latest context occupancy without cloning its
// transcript.
func (ff *FreeformSession) Context() agent.Context {
	ff.mu.Lock()
	sess := ff.sess
	ff.mu.Unlock()
	if sess == nil {
		return agent.Context{}
	}
	return sess.Context()
}

// HasTranscript reports whether the session has any messages in memory without
// cloning its transcript.
func (ff *FreeformSession) HasTranscript() bool {
	ff.mu.Lock()
	sess := ff.sess
	ff.mu.Unlock()
	return sess != nil && sess.HasTranscript()
}

// TranscriptStats returns the transcript length and last message length without
// cloning the transcript.
func (ff *FreeformSession) TranscriptStats() (n, lastLen int) {
	ff.mu.Lock()
	sess := ff.sess
	ff.mu.Unlock()
	if sess == nil {
		return 0, 0
	}
	return sess.TranscriptStats()
}

// LastTurnStart returns the newest user turn's timestamp without cloning the
// transcript.
func (ff *FreeformSession) LastTurnStart() time.Time {
	ff.mu.Lock()
	sess := ff.sess
	ff.mu.Unlock()
	if sess == nil {
		return time.Time{}
	}
	return sess.LastTurnStart()
}

// Busy reports whether the session's agent is mid-turn, without copying the
// conversation the way Snapshot does.
func (ff *FreeformSession) Busy() bool {
	ff.mu.Lock()
	sess := ff.sess
	ff.mu.Unlock()
	return sess != nil && sess.Busy()
}

// Watching reports whether the session has a watch open, gummi's or the
// backend's own, whether or not a turn is in flight. A watch is not work
// in progress, so it is not Busy; it is what says the session will speak up
// on its own.
func (ff *FreeformSession) Watching() bool {
	if len(ff.Watches()) > 0 {
		return true
	}
	ff.mu.Lock()
	sess := ff.sess
	ff.mu.Unlock()
	return sess != nil && sess.openWatch(time.Now().Add(-freeformWatchMax))
}

// SessionSpent is the session's running spend as the session has booked it
// (Session.SessionSpent), or 0 with no backend up.
func (ff *FreeformSession) SessionSpent() float64 {
	ff.mu.Lock()
	sess := ff.sess
	ff.mu.Unlock()
	if sess == nil {
		return 0
	}
	return sess.SessionSpent()
}

// Snapshot returns a render-safe copy of the session's current backend
// state (an empty Snapshot if none has ever spawned).
func (ff *FreeformSession) Snapshot() Snapshot {
	ff.mu.Lock()
	sess := ff.sess
	ff.mu.Unlock()
	obj, auditing := ff.objectiveView()
	if sess == nil {
		return Snapshot{Objective: obj, Auditing: auditing}
	}
	snap := sess.Snapshot()
	snap.Objective, snap.Auditing = obj, auditing
	snap.Queued = ff.Queued()
	for _, w := range ff.Watches() {
		snap.Watches = append(snap.Watches, w.ID+" · "+w.Command)
	}
	// the backend's own watch (Claude Code's Monitor) is listed beside
	// gummi's, so a reader sees it outside the activity row it was folded
	// into; bounded like the idle timer's check, so a watch whose end was
	// never reported does not stay listed forever
	snap.Watches = append(snap.Watches, sess.openWatches(time.Now().Add(-freeformWatchMax))...)
	return snap
}

// Close ends the session's freeform session: it stops the current backend,
// cancels the idle timer, drops the session lock, and clears the engine's
// reference so a later OpenFreeform starts fresh.
//
// It saves the conversation first. It commits nothing: what the last turn
// left in the workspace stays there, uncommitted, for somebody to commit on
// purpose.
func (ff *FreeformSession) Close() error {
	ff.settleObjective(domain.ObjectiveFailed, "the session was closed")
	ff.stopWatches()
	ff.settle()
	ff.stopBackend()
	ff.mu.Lock()
	sess := ff.sess
	ff.mu.Unlock()
	ff.engine.mu.Lock()
	if ff.engine.freeform[ff.id] == ff {
		delete(ff.engine.freeform, ff.id)
	}
	// the conversation stays readable once the session has ended: it is the
	// record of the work it did (FreeformHistory)
	if sess != nil && len(sess.Snapshot().Transcript) > 0 {
		ff.engine.freeformClosed[ff.id] = sess
	}
	ff.engine.mu.Unlock()
	ff.engine.send(Event{Session: ff.id, Stage: domain.StageOpen, Kind: EventStopped})
	return nil
}

// settle saves the conversation, which is what a person comes back to
// beside the tree: the tree carries what the turns wrote, the row carries
// what was said about it and the backend conversation to continue. Close
// does this on its way out and Engine.Close calls it directly — the two
// teardown paths differ in what else they tidy, not in whether the
// conversation survives. It deliberately commits nothing.
func (ff *FreeformSession) settle() {
	ff.mu.Lock()
	sess := ff.sess
	ff.mu.Unlock()
	if sess == nil {
		return
	}
	ff.engine.persist(sess)
}

// stopBackend stops ff's current backend and cancels its idle timer,
// without touching e.freeform or the session lock — Engine.Close's
// counterpart to Close, for the caller that has already cleared the map
// itself.
func (ff *FreeformSession) stopBackend() {
	ff.idleMu.Lock()
	if ff.limitTimer != nil {
		ff.limitTimer.Stop()
		ff.limitTimer = nil
	}
	if ff.idleTimer != nil {
		ff.idleTimer.Stop()
		ff.idleTimer = nil
	}
	ff.idleMu.Unlock()
	ff.mu.Lock()
	sess := ff.sess
	ff.mu.Unlock()
	if sess != nil {
		sess.stop()
	}
	// The lock goes with the backend: with none running, nothing here is
	// driving the session.
	ff.dropLock()
}

// takeLock acquires this engine's hold on the session's per-session lock, or
// reports why it could not. Idempotent: a session that already holds it
// (a respawn inside one workspace's life) keeps the one hold rather than
// nesting a second, so every acquire has exactly one release.
func (ff *FreeformSession) takeLock() error {
	ff.lockMu.Lock()
	defer ff.lockMu.Unlock()
	if ff.release != nil {
		return nil
	}
	release, err := ff.engine.lockSession(ff.id)
	if err != nil {
		return err
	}
	ff.release = release
	return nil
}

// dropLock releases the hold if this session has one. Safe to call from
// every teardown path, and from one that never took it.
func (ff *FreeformSession) dropLock() {
	ff.lockMu.Lock()
	defer ff.lockMu.Unlock()
	if ff.release == nil {
		return
	}
	ff.release()
	ff.release = nil
}

// armIdleTimer (re)starts the idle-close timer, called on spawn and on
// every turn sent or reply landing.
func (ff *FreeformSession) armIdleTimer() {
	d := ff.engine.freeformIdleTimeout
	if d <= 0 {
		return
	}
	ff.idleMu.Lock()
	defer ff.idleMu.Unlock()
	if ff.idleTimer != nil {
		ff.idleTimer.Stop()
	}
	ff.idleTimer = time.AfterFunc(d, ff.onIdleTimeout)
}

// freeformWatchMax bounds how long an open watch keeps an idle backend
// alive: the backstop for an end the backend never reports (Claude Code
// reports one, as a task_notification; nothing guarantees every end does).
const freeformWatchMax = 6 * time.Hour

// onIdleTimeout closes only the current backend, marking it StateDone
// first so Session.Live() reads false and the next Send respawns. The
// transcript is untouched, and the session lock is kept: nothing else may
// drive the session just because its backend went to sleep.
//
// A busy backend is not idle: the clock is armed when a turn is sent, and
// a turn can run past it, so a turn still in flight re-arms the timer
// rather than having its backend killed under it. The idle span counts
// from the turn's end.
func (ff *FreeformSession) onIdleTimeout() {
	ff.mu.Lock()
	sess := ff.sess
	ff.mu.Unlock()
	if sess == nil {
		return
	}
	// A watch the agent left running (agent.WatchTool) or active background
	// child/subagent sessions (agent.BackgroundWork) live in this backend:
	// stopping it would kill them silently. So the backend stays up while
	// either is active.
	if sess.Busy() || sess.openWatch(time.Now().Add(-freeformWatchMax)) || sess.hasBackgroundWork() {
		ff.armIdleTimer()
		return
	}
	sess.setState(StateDone)
	sess.stop()
	// A session whose backend has idled out is not being driven, so it stops
	// excluding the verbs that would drive it. The next turn respawns and
	// takes the lock again.
	ff.dropLock()
}

// pumpFreeform relays one freeform backend's agent events into
// handleFreeform and exits when that backend stops or its event channel
// closes, parametrized by the specific *Conversation this goroutine was
// started for, since ff.sess can move on to a
// respawned one while this pump is still draining the old backend's
// final events. It is handed the backend it relays, ag, rather than
// reading it off sess: the session's handle can be dropped (a restore's
// shape, an idle-out) before this goroutine first runs, and a nil there
// would take the whole process down.
func (e *Engine) pumpFreeform(ff *FreeformSession, sess *Conversation, ag agent.Session) {
	events := ag.Events()
	for {
		select {
		case <-sess.done:
			return
		case ev, ok := <-events:
			if !ok {
				if !sess.finalizedState() {
					// its bridged tool calls died with it: an answer must
					// reach a fresh backend as a turn, not a dead waiter
					sess.clearResolversWaiting()
					sess.setError(errConversationDied)
					ff.settleObjective(domain.ObjectiveFailed, "the backend died: "+errConversationDied.Error())
					e.send(Event{Session: ff.id, Kind: EventError, Err: errConversationDied})
					sess.stop()
				}
				return
			}
			// Process-backed adapters learn their durable conversation id
			// from the first backend event, after NewSession has returned.
			if id, ok := sess.agent().(agent.Identified); ok && id.SessionID() != "" {
				sess.setAgentSessionID(id.SessionID())
			}
			e.handleFreeform(ff, sess, ev)
		}
	}
}

// handleFreeform folds one backend event into the freeform session,
// including the envelope a session that spends needs.
func (e *Engine) handleFreeform(ff *FreeformSession, sess *Conversation, ev agent.Event) {
	switch ev.Kind {
	case agent.EventTextDelta:
		sess.appendDelta(ev.Text)
	case agent.EventReasoningDelta:
		sess.appendThinking(ev.Text)
	case agent.EventMessage:
		sess.finishAssistant(ev.Text)
		// Saved as it is said, not only at the end: a workspace that dies
		// mid-turn must not lose the reply it had already streamed, and this
		// row is the only place a freeform session's conversation lives.
		e.persist(sess)
		ff.armIdleTimer()
	case agent.EventToolCall:
		sess.appendToolCall(ev.CallID, ev.Parent, toolLine(ev), ev.Tool, ev.Detail, ev.Input)
		e.noteSkillUse(ff.id, ev.Tool, ev.Detail, time.Now())
		ff.armIdleTimer()
	case agent.EventToolResult:
		if ev.Result != nil {
			sess.resolveToolResult(ev.CallID, ev.Result.OK, ev.Result.Output)
		}
		ff.armIdleTimer()
	case agent.EventClientToolCall:
		e.dispatchFreeformClientTool(ff, sess, ev.ToolCall)
		return
	case agent.EventContext:
		sess.setContext(ev.Context)
	case agent.EventTurnStarted:
		// the backend woke by itself (a watch fired): the session is
		// working until that turn's idle, so a line sent meanwhile queues
		// and the faces say so
		sess.setBusy(true)
		ff.capturePreTurnDirty(context.Background())
		ff.armIdleTimer()
	case agent.EventUsage:
		ff.armIdleTimer()
		e.recordUsage(sess, ff.id, domain.StageOpen, agent.RoleImplementer, ev.Usage)
		if sess.overBudget() || e.sessionPoolSpentUnder(sess) {
			e.exhaustFreeform(ff, sess)
		}
	case agent.EventIdle:
		// No commit here: a turn ending is not a reason to commit. The agent
		// commits what it means to keep; the rest stays in the workspace.
		sess.setBusy(false)
		// convention-path ask (a backend without client tools): a
		// gummi-ask block in the final message becomes a pending question
		// instead of a finished turn — maybeConventionAsk's own doc
		// (asktool.go), unchanged by which kind of session it is reading.
		if e.maybeConventionAsk(sess) {
			ff.armIdleTimer()
			return
		}
		// a turn that ended with its question still open has not finished:
		// the session stays parked on the question, not on a reply that never
		// came (askOutlivedItsCall's own doc).
		e.askOutlivedItsCall(sess)
		e.persist(sess)
		ff.armIdleTimer() // a reply landing resets the idle clock
		ff.mu.Lock()
		compacted := ff.compacting
		ff.compacting = false
		handoff := ff.handingOff
		handoffBrief := ff.handoffBrief
		ff.handingOff = nil
		ff.handoffBrief = ""
		ff.mu.Unlock()
		if compacted {
			// off the pump: the restart stops the backend it is draining
			go func() {
				ff.finishCompact(sess)
				ff.drainQueue(sess)
			}()
			break
		}
		if handoff != nil {
			// off the pump, as above; what was queued meanwhile follows the
			// handoff's own turn
			go func() {
				if !ff.finishHandoff(handoff, sess, handoffBrief) {
					ff.drainQueue(sess)
				}
			}()
			break
		}
		preDirty := ff.takePreTurnDirty()
		if preDirty != nil {
			go e.auditSwarmMemberOwns(context.Background(), ff.id, preDirty)
		}
		if c := sess.Context(); c.Limit > 0 {
			pct := int((c.Tokens * 100) / c.Limit)
			if nudge := e.maybeNudgeOrchestratorHandoff(context.Background(), ff.id, pct); nudge != "" {
				sess.appendSystem(nudge)
				e.persist(sess)
			}
		}
		ff.drainQueue(sess)
		e.childTurnEnded(ff, sess)
		go e.swarmQuietCheck(context.Background(), ff.id)
	case agent.EventError:
		sess.setError(ev.Err)
		if ev.Err != nil && !sess.Session.IsChild() && ff.resumeAfterLimit(sess, ev.Err) {
			break
		}
		if ev.Err != nil {
			ff.settleObjective(domain.ObjectiveFailed, "the backend errored: "+ev.Err.Error())
		}
	case agent.EventBudgetExhausted:
		// The BACKEND's own cap, not gummi's envelope (handleBoard's
		// identical case has the full reasoning). Nothing gummi can raise
		// answers this one.
		sess.appendSystem("the backend reported its credit cap was reached — " +
			"this conversation cannot continue until the cap is raised on its side")
		sess.setBusy(false)
	default:
		return
	}
	e.send(Event{Session: ff.id, Stage: domain.StageOpen, Kind: EventUpdated})
}

// sessionPoolSpentUnder reports whether a session's envelope is spent
// though its backend's own cap is not: the cap was what the envelope had
// left when the backend spawned, and the session's workflow runs have
// spent from the same envelope since (§24.7a). A step's session is held by
// checkRunPool instead.
func (e *Engine) sessionPoolSpentUnder(sess *Conversation) bool {
	if sess.Budget() <= 0 {
		return false
	}
	root := e.rootSession(context.Background(), sess.Session)
	if root.Budget.Envelope <= 0 {
		return false
	}
	return e.sessionBudget(sess.Session, sess.rate()) <= 0
}

// exhaustFreeform is the envelope running out on a freeform session. It
// says what would unblock it — and that is
// all it does, because there is nothing here to park: no stage to leave
// mid-flight, no gate to raise, no lane slot to free. The conversation
// simply refuses further turns (Send checks Exhausted) until the person
// raises the envelope. When the session shares a root session's envelope,
// every other live session in the tree is stopped too so parallel children
// do not keep spending past the cap.
func (e *Engine) exhaustFreeform(ff *FreeformSession, sess *Conversation) {
	ctx := context.Background()
	root := e.rootSession(ctx, sess.Session)
	isRoot := root.ID == ff.id
	if !e.exhaustOne(ff, sess, isRoot) {
		return
	}
	if root.Budget.Envelope <= 0 {
		return
	}
	if left, bounded := e.sessionPoolLeft(ctx, root); !bounded || left > 0 {
		return
	}
	treeIDs := append([]domain.SessionID{root.ID}, e.descendantIDs(ctx, root.ID)...)
	rootNotified := isRoot
	for _, id := range treeIDs {
		if id == ff.id {
			continue
		}
		if peer := e.Freeform(id); peer != nil {
			if peerSess := peer.Conversation(); peerSess != nil {
				if e.exhaustOne(peer, peerSess, id == root.ID) && id == root.ID {
					rootNotified = true
				}
			}
		}
	}
	if !rootNotified {
		e.send(Event{Session: root.ID, Stage: domain.StageOpen, Kind: EventExhausted})
	}
}

func (e *Engine) exhaustOne(ff *FreeformSession, sess *Conversation, emitExhausted bool) bool {
	if !sess.markExhausted() {
		return false
	}
	sess.appendSystem("this session has spent its envelope — its work is left as it is in the workspace; " +
		"raise the envelope to carry on")
	sess.setBusy(false)
	ff.settleObjective(domain.ObjectiveExhausted, "the session's envelope ran out")
	// Stop the in-flight turn off the pump goroutine so the backend does not
	// keep running past the envelope (which would otherwise leave it busy
	// while Gummi considers the session idle).
	if ag := sess.agent(); ag != nil {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_ = ag.Interrupt(ctx)
		}()
	}
	kind := EventUpdated
	if emitExhausted {
		kind = EventExhausted
	}
	e.send(Event{Session: ff.id, Stage: domain.StageOpen, Kind: kind})
	return true
}

// dispatchFreeformClientTool answers a freeform session's client-tool
// call by routing it through the same handleClientTool every stage
// session uses — so resolve_annotation behaves identically here, which is
// the point: the review loop on a freeform session is the one that already
// exists, not a second implementation of it.
//
// Inline on the pump goroutine; the pr_* tools, which push and call
// gh, are handed to a goroutine. Every other tool reachable here —
// resolve_annotation, the watch pair, the memory pair — resolves at once
// (store and file writes, no human in the loop), so it is dispatched the
// way a stage session's is.
func (e *Engine) dispatchFreeformClientTool(ff *FreeformSession, sess *Conversation, tc *agent.ToolCall) {
	if tc == nil {
		return
	}
	sess.appendToolCall(tc.ID, "", tc.Name, tc.Name, "", nil)
	if isAgentTool(tc.Name) || isSwarmTool(tc.Name) || isTeamworkTool(tc.Name) {
		// starting a session spawns its backend and closing one removes
		// its tree: off the pump, so no other event of the session waits
		// behind them
		e.wg.Add(1)
		go func() {
			defer e.wg.Done()
			e.handleClientTool(sess, tc)
			e.send(Event{Session: ff.id, Stage: domain.StageOpen, Kind: EventUpdated})
		}()
		return
	}
	e.handleClientTool(sess, tc)
	e.send(Event{Session: ff.id, Stage: domain.StageOpen, Kind: EventUpdated})
}

// restoreFreeformLocked rebuilds a session's conversation from its
// persisted row, so the conversation a person left is the conversation
// they come back to. The caller holds e.mu (Engine.Restore does).
//
// It deliberately starts NO backend and takes NO session lock. A workspace that
// opens with eight freeform sessions on it must not spawn eight agents and
// hold eight locks for sessions nobody has touched yet: the session carries
// its transcript, and the next turn is what spawns a backend (ensureBackend
// treats a session with no agent exactly as it treats one whose backend
// idled out). Until then the session costs nothing and blocks nothing.
//
// The backend's own conversation id comes back with the row, so a backend
// that can continue its own conversation is asked to (SessionOpts.ResumeID);
// one that cannot is handed the transcript instead (freeformReplayHint).
func (e *Engine) restoreFreeformLocked(f domain.Session, snap state.ConversationSnapshot) {
	rc, backend := e.sessionRole(f)
	sess := restoredFreeformSession(f, snap)
	e.stampSpawnInfo(sess)
	// a question still open in the session's log is still the question: the
	// answer re-arms on a fresh backend (AnswerAs → ensureBackend), and a
	// line typed meanwhile is refused as an answer waiting to be given
	if ask := e.openAskFor(context.Background(), f.ID, domain.StageOpen); ask != nil {
		sess.setPendingAsk(ask)
	}
	ff := &FreeformSession{
		engine: e, id: f.ID, rc: rc, backend: backend, sess: sess,
	}
	e.freeform[f.ID] = ff
	// the turn that ended before the restart was never audited
	// (goBrief's join, taken inline: the caller already holds e.mu)
	if !e.closed {
		e.briefs.Add(1)
		go func() {
			defer e.briefs.Done()
			ff.restoreObjective(sess)
		}()
	}
}

// restoreClosedFreeformLocked keeps a closed freeform session's conversation
// readable after a restart: its row outlives the session, and a session that
// ended is still the record of what was said and done in it. Nothing about it can run again.
func (e *Engine) restoreClosedFreeformLocked(f domain.Session, snap state.ConversationSnapshot) {
	sess := restoredFreeformSession(f, snap)
	sess.cancel()
	e.freeformClosed[f.ID] = sess
}

// restoredFreeformSession rebuilds a freeform session from its row, with no
// backend: the transcript, activity, spend and the backend's conversation
// id, exactly as they were persisted.
func restoredFreeformSession(f domain.Session, snap state.ConversationSnapshot) *Conversation {
	sctx, cancel := context.WithCancel(context.Background())
	sess := &Conversation{
		Session:     f,
		Role:        agent.RoleImplementer,
		Interactive: true,
		state:       StateInteractive,
		done:        make(chan struct{}),
		ctx:         sctx,
		cancel:      cancel,
		startedAt:   restoredStart(snap.StartedAt),
	}
	for _, m := range snap.Transcript {
		sess.transcript = append(sess.transcript, Message{
			Author: Author(m.Author), Content: m.Content,
			ToolStatus: ToolStatus(m.ToolStatus), ToolOutput: m.ToolOutput,
			ToolInput:  m.ToolInput,
			AnsweredBy: m.AnsweredBy,
			Images:     engineImages(m.Images),
			At:         m.At, By: m.By,
		})
	}
	sess.activity = append(sess.activity, snap.Activity...)
	sess.spend = usageFrom(snap)
	sess.exhausted = snap.Exhausted
	sess.setAgentSessionID(snap.AgentSession)
	return sess
}

// restoredStart parses a persisted generation stamp, falling back to now
// for a legacy row that carries none.
func restoredStart(stamp string) time.Time {
	if at, err := time.Parse(time.RFC3339Nano, stamp); err == nil {
		return at
	}
	return time.Now()
}

// freeformReplayBudget bounds how much of a conversation is replayed into
// a backend that cannot continue its own. It is a character budget rather
// than a turn count because what matters is the prompt it becomes: a long
// session can hold hundreds of turns, and a replay that grows without limit
// turns every turn after a restart into the most expensive one of the
// session. The newest turns are the ones kept — the work in front of the
// person is what the next turn is about, and the workspace itself carries
// everything older.
const freeformReplayBudget = 8000

// freeformReplayHint is the conversation so far, as text, for a backend
// that cannot continue its own. Empty when there is nothing to replay or
// when the backend was handed a conversation id to resume instead —
// replaying on top of a native resume would state the same turns twice,
// once as history and once as the model's own memory of them.
func freeformReplayHint(seed []Message, resuming bool) string {
	if resuming || len(seed) == 0 {
		return ""
	}
	// Walked newest-first and reversed, so what gets dropped when the
	// budget runs out is the OLDEST turn rather than whatever happened to
	// come last.
	var kept []string
	used := 0
	for i := len(seed) - 1; i >= 0; i-- {
		line := replayLine(seed[i])
		if line == "" {
			continue
		}
		if used+len(line) > freeformReplayBudget && len(kept) > 0 {
			kept = append(kept, "  […] earlier turns are not replayed; the workspace carries what they wrote.")
			break
		}
		used += len(line)
		kept = append(kept, line)
	}
	if len(kept) == 0 {
		return ""
	}
	slices.Reverse(kept)
	return "This session's conversation so far, which you are continuing. It happened in an\n" +
		"earlier session of yours — treat it as your own work, not as someone else's\n" +
		"report of it, and do not redo what it already did:\n\n" +
		strings.Join(kept, "\n\n")
}

func (ff *FreeformSession) takePreTurnDirty() map[string]struct{} {
	ff.mu.Lock()
	defer ff.mu.Unlock()
	snap := ff.preTurnDirty
	ff.preTurnDirty = nil
	return snap
}

func (ff *FreeformSession) capturePreTurnDirty(ctx context.Context) {
	if ff.engine.cfg.Store == nil {
		return
	}
	m, ok, err := ff.engine.cfg.Store.MemberOfSession(ctx, ff.id)
	if err != nil || !ok || !m.OnRoster() || m.ReadOnly || len(m.Owns) == 0 {
		return
	}
	dir := ff.WorkDir()
	if dir == "" {
		dir = m.CopyPath
	}
	if dir == "" {
		dir = ff.engine.cfg.Workspace.Root
	}
	if paths, ok := gitDirtyPaths(dir); ok {
		ff.mu.Lock()
		ff.preTurnDirty = paths
		ff.mu.Unlock()
	}
}

// replayLine renders one transcript entry for the replay: what was SAID,
// and only that.
//
// Tool lines are left out, and the pty drive is why. The transcript keeps
// them for the reader, but two kinds of line live there — the backend's own
// calls, and gummi's activity notes (a budget nudge, "stopped mid-turn by
// the reader") — and a restored transcript cannot tell them apart, because
// the persisted row carries each line's text without the tool name that
// would. Replayed indiscriminately they came out as "you ran: …", which is
// not something the session did.
//
// Nothing is lost by dropping them. What a tool DID is in the workspace
// the session is standing in; what it was for is in
// the reply beside it, which is replayed. The conversation is the context;
// the tree is the state.
func replayLine(m Message) string {
	body := strings.TrimSpace(m.Content)
	if body == "" {
		return ""
	}
	switch m.Author {
	case AuthorUser:
		return "  them: " + body
	case AuthorAssistant:
		return "  you: " + body
	case AuthorSystem:
		// gummi's own notes on the conversation — a rewind, a switch of
		// model — are part of what the next backend has to know
		return "  gummi: " + body
	}
	return ""
}
