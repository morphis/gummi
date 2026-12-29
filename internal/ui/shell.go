package ui

import (
	"context"
	"errors"
	"fmt"
	"image/color"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"

	"github.com/morphis/gummi/internal/config"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/firstrun"
	"github.com/morphis/gummi/internal/fleetrun"
	"github.com/morphis/gummi/internal/notify"
	"github.com/morphis/gummi/internal/state"
	"github.com/morphis/gummi/internal/threadfold"
	"github.com/morphis/gummi/internal/ui/layout"
	"github.com/morphis/gummi/internal/ui/overlay"
	"github.com/morphis/gummi/internal/ui/statusbar"
	"github.com/morphis/gummi/internal/ui/theme"
	"github.com/morphis/gummi/internal/webapi"
)

// Shell is gummi's top-level Bubble Tea model. It owns the screen
// buffer, the rectangle layout, the style set, the dialog stack, and —
// once attached to a workspace — the workspace state. Panes render to
// strings and are painted into their rects (the Crush hybrid pattern);
// all IO runs in commands, never in Update or View.
type Shell struct {
	// curatorErr is the curator's last tick error, said once until it
	// changes: a curator that cannot run is not a reason to repeat it on
	// every poll, nor to hide what the schedules did.
	curatorErr string
	styles     *theme.Styles
	version    string

	width, height int
	layout        layout.Layout

	// Dialogs (gate prompts, forms) live on this stack.
	Overlay overlay.Stack

	// workspace wiring (nil store and nil remote means detached: splash only)
	store  *state.Store
	remote *remoteState
	ws     state.Workspace
	// name is what this instance is called (config.yaml's name), "" when
	// unnamed.
	name string
	// transcribe is the layered voice-transcription config, cached at Attach
	// and updated by setTranscribe so WebWorkspace does no disk IO.
	transcribe *config.Transcribe

	rows []sessionRow
	// children are an old database's hidden child sessions of the sessions on
	// the workspace (a workflow step's, a crew's), by id: never rows, but their
	// spend is their session's.
	children    map[domain.SessionID]domain.Session
	sel         int
	sessionOpen bool
	// Inline new-session draft thread state (zero modal, matching web desktop & phone).
	draftActive    bool
	startupCompact bool
	draftEnvelope  int
	draftEnvSet    bool
	draftBackend   string
	draftModel     string
	draftEffort    string
	draftText      string
	// Split-pane focus & appearance state.
	railFocused  bool
	focusMode    bool
	themeName    string
	modelCatalog *webapi.SessionModels
	spendReport  *fleetrun.Report
	spendWindow  int
	gPending     bool
	// threadInput is the session page's persistent message/verb box
	// (thread.go, threadinput.go): a Shell field rather than one rebuilt
	// per render so an unsent draft survives leaving and returning to the
	// tab, same as the chat pane's own m.chat.
	threadInput textarea.Model
	comp        composerComplete
	// threadDrafts holds every session's unsent line except the one currently
	// live in threadInput, keyed by feature. openSession/stepSession
	// swap the composer's buffer to the newly selected session's entry (empty
	// if it has none) after stashing the outgoing session's own text here;
	// leaveSession stashes on the way out. Without this a line typed on one
	// session was still sitting in the box on the next one (F5).
	threadDrafts map[domain.SessionID]string
	// Prompt history, ctrl+r reverse search, and pending TUI image attachments
	// (composer_history.go, composer_attach.go).
	hist              composerHistory
	histSearch        historySearch
	find              threadFind
	tsel              threadSel  // mouse drag selection in the thread body
	tgeom             threadGeom // where the last render put the body rows
	threadAttachments map[domain.SessionID][]engine.AttachmentRef
	// openOnLoad is a session to land on once the next row load arrives,
	// empty when the cursor simply stays where it was. A session minted by a
	// command does not reach m.rows until that reload lands, so the act
	// that created it cannot select it itself — it names it here instead
	// and the rowsMsg arm performs the jump (followup.go's mint is the
	// one writer).
	openOnLoad domain.SessionID

	notice noticeMsg

	// The dashboard's action list is the second focus region on the workspace:
	// → moves into it, ← back to the sessions. Only the cursor and the focus
	// flag live here — the list itself is rebuilt from sessionActionsFor on
	// each use, so it can never go stale against the selected session.
	actionFocused bool
	actionCursor  int
	actionSession domain.SessionID // whose list actionCursor belongs to
	// the list folds everything that is legal here but not the advice
	// (sessionactions.go); this is whether the fold is currently open. It
	// lives here, not on the list, because the list is rebuilt per frame.
	actionsExpanded bool
	// decision selection belongs to the pinned control in the session thread.
	// The decision itself is regenerated from live ask/next-step state on
	// every render; only ephemeral picker position lives on Shell.
	decisionKey    string
	decisionCursor int
	decisionPicked map[int]bool
	// decisionAimed and decisionAimBase track wordAim's hold on decisionCursor
	// separately from an explicit pick, so an emptied composer can withdraw
	// the aim instead of leaving the cursor stuck where it pointed last. See
	// syncDecision.
	decisionAimed   bool
	decisionAimBase int
	// decisionDrawn is whether the open decision's block actually made it
	// onto the last real render (openDecisionBlock, via threadRender) or
	// was dropped for lack of room (windowDecisionBlock's F21 case). It is
	// written only by threadRender, so it is only ever current immediately
	// after one — nothing else may read it directly. visibleDecision
	// (decision.go) is the single place that does: it forces a fresh
	// render before reading this field, which is what keeps the bar and
	// every key handler that acts on a decision from acting as though a
	// picker were on screen when the render actually dropped it — a
	// decision can exist in domain state while its block is off screen on
	// a short terminal (BG-058).
	decisionDrawn bool

	// agent orchestration (nil engine means no agent wired)
	engine *engine.Engine
	// engineWhy is why the host came up with no engine, in the words the
	// failure gave; empty when it is not known. See noAgent.
	engineWhy string
	// threadOutputs expands every captured tool output in the thread
	// (alt+o); failures always show their tail either way. Sticky, like
	// the chat pane's toggle was.
	threadOutputs bool
	// todoCollapsed folds the agent's todo panel to its header (alt+t);
	// todoShown is whether the last render drew one; todoLive is the list
	// the last render read from the live transcript; todoMemo caches the
	// stored-history parse.
	todoCollapsed bool
	todoShown     bool
	todoRows      int // rows the last render gave the panel; part of the scroll-cache key
	todoLive      []threadfold.Todo
	todoBusy      bool
	todoMemo      todoCache
	// threadFreeForm arms the composer as the open ask's free-form answer
	// channel — the chat pane's 'o' channel, inherited now that the pane
	// is gone. While armed, the decision's picker keys stand down so a
	// line that starts with a digit types as prose; enter delivers the
	// line verbatim as the answer. Disarmed by blur, by an answer, or by
	// the decision changing.
	threadFreeForm bool
	// nestedRows are the sessions the last workspace frame drew under their
	// agent (workspacenest.go).
	nestedRows map[domain.SessionID]bool
	// archiveOpen is whether the workspace's folded archive — every session that
	// settled longer ago than archiveWindow — is showing its rows. It is
	// ephemeral, like sortMode: the workspace opens with history folded away,
	// which is the state that makes the list about today.
	archiveOpen bool
	// webActor is who a web request that runs outside an intent (a goal's
	// verb, run by Bridge.Await) acts as, for the length of its call on
	// the loop: humanActor reads it, so the record names the person.
	webActor string
	// storeVersion is the store's data_version as last seen (storeMsg):
	// a change is another process's commit, and the workspace re-reads.
	storeVersion int64
	// fresh keeps the rows, and what a page was told about them, current
	// with the store and the repository (freshness.go).
	fresh *freshness
	// locks is the workspace's per-session lock registry, shared with the engine
	// (AttachCardLocks). Nil leaves the workspace's git verbs unlocked.
	locks *state.SessionLocks
	inbox *inbox // needs-attention queue
	// cardEvents caches the session-event log (state.SessionEvent, card_events
	// table) per feature, loaded lazily by loadSessionEvents and applied to
	// the selected row's featureRow.Events at render time (msgs.go). It is
	// never populated for a row that has not been the selected session on an
	// open session page — loading every session's log on each workspace refresh
	// would be unbounded IO.
	sessionEvents map[domain.SessionID][]state.SessionEvent
	// threadScroll is how many lines back from the newest the session
	// thread's body is scrolled. Zero is the bottom, which is where a
	// session opens and where it stays as a live stage streams — counting
	// back from the end rather than forward from the start is what keeps
	// arriving output from shoving the view out from under a reader.
	threadScroll int
	// threadBodySession and threadBodyLen are the previous frame's body
	// length for the session threadScroll is scrolled on. threadScroll is a
	// distance from the end, so when the body grows out from under a
	// scrolled-back reader, threadRender advances threadScroll by the same
	// amount the body grew — otherwise the fixed distance keeps the window
	// itself sliding forward with every appended line (BG-042). Keyed to
	// the session so switching sessions (which resets threadScroll to 0 anyway)
	// never applies one session's growth to another's offset.
	threadBodySession domain.SessionID
	threadBodyLen     int
	// Cached exact maxThreadScroll from the last threadRender so scroll wheel
	// ticks and pgup/pgdn clamp in O(1) without re-rendering the entire thread.
	threadScrollKey   threadScrollCacheKey
	threadScrollMax   int
	threadScrollValid bool
	// Cached rendered thread blocks (threadcache.go) so scrolling, spinner
	// ticks, and typing reuse settled turns without re-parsing markdown.
	tcache threadCache
	// Reusable screen buffer and last rendered frame for pure no-op messages
	// (ignored mouse motion/release, storeTickMsg).
	canvas          uv.ScreenBuffer
	canvasW         int
	canvasH         int
	cachedView      tea.View
	cachedViewValid bool
	cachedViewW     int
	cachedViewH     int
	viewReusable    bool
	// threadTopEvent is the event index (featureRow.Events) rendered at
	// the top of the current scrolled window, refreshed by threadBody on
	// every non-measure render for the session named by threadBodySession. A
	// resize reads it before applying the new width, because threadScroll
	// on its own is a raw row count with no notion of which content it
	// points at — a width change rewraps the body underneath it and the
	// same number lands on a different row (BG-057). -1 means no event
	// owns the top row (it fell in a folded stage, a rule, or the window
	// is not scrolled).
	threadTopEvent int
	// pendingScrollAnchor{Session,Event} carry a resize's request across to
	// the next render: land threadTopEvent as it was captured just before
	// the resize back at the top of the window again, however the reflow
	// moved it. Set by the WindowSizeMsg handler, consumed and cleared by
	// threadBody the same frame it is set, so it never survives a session
	// switch or outlives the render it was meant for.
	pendingScrollAnchor        bool
	pendingScrollAnchorSession domain.SessionID
	pendingScrollAnchorEvent   int
	// lastSeen is how far through each session's event log this machine has
	// already read (state's card_last_seen).
	lastSeen map[domain.SessionID]int64
	// pendingSeen holds marks written by markSeen before fetchLastSeen's
	// reply lands, so that mark can't flip lastSeen non-nil for every
	// *other* session too (BG-056 review). Kept separate until lastSeenMsg
	// merges it in.
	pendingSeen map[domain.SessionID]int64

	// turnSending holds, per session, a line handed to the session and not
	// yet delivered — opening a session is a model call, and the thread says
	// so for as long as it runs. Cleared by turnSentMsg on both outcomes.
	turnSending map[domain.SessionID]string
	// rewound is the line alt+z last put back in a freeform session's composer:
	// pressed again over it, rewind goes one message further back.
	rewound  map[domain.SessionID]string
	envelope int              // default spend-plan envelope for new features (0 = none)
	notifier *notify.Notifier // bell/desktop hook for needs-attention events
	// attention hears the same transitions the bell does, with the session
	// and its question apart: the web face's push notifications
	// (AddAttentionNotifier).
	attention []AttentionNotifier
	// headless is a Shell hosted by a Bridge (bridge.go): no screen, so a
	// dialog nobody is answering is never seen, and what the TUI would
	// have asked in one is asked of the web face instead (webintent.go).
	headless bool
	// firstRun is the first-run setup still pending (SetFirstRun);
	// firstRunWiz is what the web page was last shown of it, so its answer
	// is checked against what was offered.
	firstRun      bool
	firstRunProbe FirstRunProbe
	firstRunWiz   *firstrun.Wizard
	// today is the workspace's spend since local midnight, measured off the
	// loop after a row load (webworkspace.go) for the web face's header.
	today todaySpend
	// intent is the web intent whose commands are being handled right now
	// (webintent.go), nil between them.
	intent *webIntent
	// liveIntents are the web intents still being followed.
	liveIntents map[*webIntent]bool

	// Copilot quota hint (copilotquota.go): the latest reading shown as
	// a status-bar pill, its enable flag, and the gh seam for tests.
	copilot       copilotQuota
	copilotHint   bool
	ghCopilotUser func(context.Context) ([]byte, error)

	// shared activity spinner (spinner.go): frame is the current cycle
	// position; spinning guards the single live tick loop; motionEnabled
	// gates whether the clock is allowed to run at all.
	frame         int
	spinning      bool
	motionEnabled bool

	// mouse support & Zellij ergonomics (mouse.go, zellij.go).
	mouseEnabled     bool
	zellij           bool
	hits             uiHits
	railScroll       int
	railScrollPinned bool
	railOriginY      int
	mainOriginX      int
	mainOriginY      int
	tabsOriginX      int
	tabsOriginY      int
	decisionRowMap   []int
	compRowMap       []int

	// Coalescing timestamp for TUI EventUpdated bursts (UnixNano).
	lastEngineUpdate atomic.Int64
	now              func() time.Time

	// changeHook is told what a message may have changed, for a host
	// without a screen (bridge.go's SetChangeHook). Nil under the TUI.
	changeHook func(webapi.Change)
	// restart marks the process for a restart when the host supports one
	// (SetRestartHook); the "restart" command then quits. Nil hides it.
	restart func()
	// webBusy is whether each session was working the last time an engine
	// update was mapped for the web (bridge.go's emitEngineChange): a
	// streaming update moves only the live block, until the one that ends
	// or starts a turn — that one moves the session's head and decision too.
	webBusy map[domain.SessionID]bool
	// webWatching is the same for a freeform session's open watch: the turn
	// that starts or settles one moves the workspace row's "watching" word too.
	webWatching map[domain.SessionID]bool
}

// NewShell builds a detached shell (splash + empty workspace).
func NewShell(t theme.Theme, version string) *Shell {
	styles := theme.New(t)
	m := &Shell{
		styles:            styles,
		version:           version,
		now:               time.Now,
		turnSending:       map[domain.SessionID]string{},
		sessionEvents:     map[domain.SessionID][]state.SessionEvent{},
		threadDrafts:      map[domain.SessionID]string{},
		threadAttachments: map[domain.SessionID][]engine.AttachmentRef{},
		copilotHint:       true,
		motionEnabled:     true,
		mouseEnabled:      true,
		// -1, so the first row load always measures: a zero would read as
		// "already measured, and the answer was nothing landed".
		// the composer is themed from the same styles as everything else
		// on the page; left on the widget's own defaults it renders in raw
		// ANSI and reads as a foreign box (threadinput.go).
		threadInput: newThreadInput(styles),
		fresh:       newFreshness(),
	}
	// indirected through m rather than passing m.now's current value: a
	// test fixes m.now after this constructor returns (agentWorkspace,
	// populatedShell), and a closure over the field's value at this point
	// would keep calling the real clock regardless.
	m.inbox = newInbox(func() time.Time { return m.now() })
	return m
}

// Attach wires the shell to a workspace: its store and paths. Must be
// called before Run for workspace functionality.
func (m *Shell) Attach(store *state.Store, ws state.Workspace) {
	m.store, m.ws = store, ws
	m.loadName()
	m.loadTranscribe()
}

// rowIndex is the index of session id in m.rows, -1 when it is not loaded.
func (m *Shell) rowIndex(id domain.SessionID) int {
	for i, r := range m.rows {
		if r.F.ID == id {
			return i
		}
	}
	return -1
}

// cardLocked runs fn holding the session's lock for its whole duration, so a
// verb this workspace runs can't interleave with a headless run of the same
// session (which takes the very same lock). Holds inside this process are refcounted, so a verb on a
// session the workspace's own engine is already driving joins that hold instead
// of refusing itself.
//
// With no registry wired (a test scaffold) it is a plain pass-through,
// which is the behavior these verbs had before locking existed.
func (m *Shell) sessionLocked(id domain.SessionID, fn func() tea.Msg) tea.Cmd {
	return func() tea.Msg {
		release, err := m.locks.Acquire(id)
		if err != nil {
			return noticeMsg{text: sessionLockedNotice(id, err), isErr: true}
		}
		defer release()
		return fn()
	}
}

// cardLockedNotice renders a dispatch failure, adding what the workspace can
// offer when the session turned out to be locked by another gummi process:
// watching the run it may not drive. Any other error passes through as
// itself.
func sessionLockedNotice(id domain.SessionID, err error) string {
	if errors.Is(err, state.ErrLocked) {
		return fmt.Sprintf("%s is being driven by another gummi process — press enter to watch it, or wait for it to finish", id.Ref())
	}
	return sanitize(err.Error())
}

// AttachCardLocks wires the workspace's per-session lock registry — the same one
// its engine holds sessions with — so the workspace's own git verbs (merge,
// rebase, squash, clean, verify, delete) take the session's lock for their
// duration too. Without it those verbs run unlocked, which is the old
// behavior and all a test scaffold needs.
func (m *Shell) AttachSessionLocks(l *state.SessionLocks) { m.locks = l }

// AttachEngine wires the agent orchestrator, enabling interactive chat
// and autonomous stages. Optional: without it the workspace is static.
func (m *Shell) AttachEngine(e *engine.Engine) { m.engine = e }

// SetEngineUnavailable records why the host has no engine to attach, so
// a refusal can say it. The reason is otherwise one line on the host's
// stderr at startup — which a web host's reader never sees, and which a
// host started by a service manager writes to a journal nobody is
// reading when a session refuses to run.
func (m *Shell) SetEngineUnavailable(why string) { m.engineWhy = strings.TrimSpace(why) }

// noAgent words a refusal for want of an engine. With no reason on
// record it is the plain "no agent configured" followed by tail, the
// caller's own clause about what needed one. With a reason it says that
// instead: the agent is configured and did not start, and sending the
// reader to their configuration would send them the wrong way.
func (m *Shell) noAgent(tail string) string {
	if m.engineWhy == "" {
		return "no agent configured" + tail
	}
	return "no agent started: " + sanitize(m.engineWhy) +
		" — fix that in the environment gummi runs in, then restart it"
}

// DefaultEnvelopeCredits is what the creation dialogs prefill when the
// workspace has not set GUMMI_ENVELOPE. A session needs *some* budget to be
// worth creating, and an empty-handed workspace that opened on 0 (uncapped)
// made the unbudgeted answer the one nobody had to type. It is a prefill
// and nothing more: it is editable in the dialog, GUMMI_ENVELOPE
// overrides it, and the headless verbs still refuse to start without an
// explicit envelope — no unattended run spends against a number the
// operator never chose.
const DefaultEnvelopeCredits = 2000

// SetEnvelope sets the default spend-plan envelope (credits) stamped on
// new features, enabling layer-3 per-stage budgets. 0 leaves features
// unbudgeted (or governed by a flat per-stage budget).
func (m *Shell) SetEnvelope(credits int) { m.envelope = credits }

// envelopePrefill is the number the creation dialogs open on. It is
// deliberately not m.envelope itself: m.envelope stays the *operator's*
// envelope (0 when GUMMI_ENVELOPE is unset). Folding the prefill into
// that field would read as an explicit choice nobody made.
func (m *Shell) envelopePrefill() int {
	if m.envelope > 0 {
		return m.envelope
	}
	return DefaultEnvelopeCredits
}

// SetNotifier wires the needs-attention notification hook (bell/desktop).
func (m *Shell) SetNotifier(n *notify.Notifier) { m.notifier = n }

// AttentionNotifier hears every needs-you transition: a session that just
// started waiting on a person, and the one line the inbox shows for it.
// It is called on the Update goroutine, so it must not block — hand the
// message to a goroutine and return.
type AttentionNotifier interface {
	NeedsYou(id domain.SessionID, text string)
}

// AddAttentionNotifier attaches a notifier beside the bell (or instead of
// it, when the bell is off). Attach before the program runs.
func (m *Shell) AddAttentionNotifier(n AttentionNotifier) {
	if n != nil {
		m.attention = append(m.attention, n)
	}
}

// alert signals a needs-you transition to the bell and to every attached
// notifier.
func (m *Shell) alert(id domain.SessionID, text string) {
	m.notifier.Alert(m.sessionName(id) + ": " + text)
	for _, n := range m.attention {
		n.NeedsYou(id, text)
	}
}

// SetCopilotHint toggles the status-bar Copilot quota pill (on by
// default; it hides itself anyway when gh or a quota is absent).
func (m *Shell) SetCopilotHint(on bool) { m.copilotHint = on }

// SetMotion toggles the shared activity spinner (on by default). Off
// freezes every glyph in the UI to its static first frame and stops the
// clock's tick loop from ever starting.
func (m *Shell) SetMotion(enabled bool) { m.motionEnabled = enabled }

// raiseAttention adds a needs-attention item and, when it is a new alert
// (not an update of an existing one), fires the notification hook and returns
// a command that records the stop's park/decision rows in SQLite off the Update
// goroutine.
func (m *Shell) raiseAttention(id domain.SessionID, kind attnKind, text string) tea.Cmd {
	if !m.inbox.add(id, kind, text) {
		return nil
	}
	m.alert(id, text)
	store := m.store
	if store == nil {
		return nil
	}
	fallbackStage := m.stageOf(id)
	return func() tea.Msg {
		ctx := context.Background()
		if storeRepeatsLastPark(ctx, store, id, text) {
			return nil
		}
		stage := fallbackStage
		if f, err := store.GetSession(ctx, id); err == nil {
			stage = f.Stage
		}
		now := time.Now()
		_ = store.AppendPark(ctx, id, stage, state.ParkReasonNeedsYou, text, "", now)
		if kind == attnFailure {
			_ = store.OpenDecision(ctx, id, stage, state.DecisionPayload{
				ID:       state.DecisionKindFailure + ":" + string(id) + ":" + string(stage) + ":" + strconv.FormatInt(now.UnixNano(), 10),
				Kind:     state.DecisionKindFailure,
				Question: text,
			}, now)
		}
		return nil
	}
}

// markSeen records that this session's log has been read up to its newest
// event.
func (m *Shell) markSeen(id domain.SessionID, events []state.SessionEvent) tea.Cmd {
	seq := newestSeq(events)
	// Marks made before lastSeen has loaded go into pendingSeen instead of
	// lazily initialising lastSeen itself — m.lastSeen is nil until
	// fetchLastSeen's reply lands, which is "not loaded yet", distinct
	// from "loaded, nothing seen" (BG-056).
	if m.lastSeen != nil {
		if seq <= m.lastSeen[id] {
			return nil
		}
		m.lastSeen[id] = seq
	} else {
		if seq <= m.pendingSeen[id] {
			return nil
		}
		if m.pendingSeen == nil {
			m.pendingSeen = map[domain.SessionID]int64{}
		}
		m.pendingSeen[id] = seq
	}
	if m.store == nil {
		return nil
	}
	// Best-effort and silent, like the history writes above: failing to
	// remember where the reader got to costs them one redundant jump next
	// time, which is not worth a message.
	return func() tea.Msg {
		_ = m.store.SetLastSeen(context.Background(), id, seq)
		return nil
	}
}

// lastSeenMsg carries the per-session read marks loaded at startup.
type lastSeenMsg struct {
	seqs map[domain.SessionID]int64
	err  error
}

// fetchLastSeen reads every session's read mark in one query, at startup —
// the same shape and the same reason as fetchOpenDecisions (inboxseed.go).
// A failure is silent: the marks are a convenience, and a workspace that
// cannot read them simply opens every session at its newest line, which is
// what it did before they existed.
func (m *Shell) fetchLastSeen() tea.Msg {
	seqs, err := m.store.LastSeenSeqs(context.Background())
	return lastSeenMsg{seqs: seqs, err: err}
}

// stageOf reads the session's current stage from the loaded rows. A session
// that is not on the workspace (deleted mid-flight) reports an empty stage,
// which the log stores as-is rather than guessing.
func (m *Shell) stageOf(id domain.SessionID) domain.Stage {
	for _, r := range m.rows {
		if r.F.ID == id {
			return r.F.Stage
		}
	}
	return ""
}

// cardName names a session in a sentence a person reads, from its id alone:
// the title the workspace holds for it (domain.Feature.Name), or its number
// when the workspace has no such row — a session deleted or not yet loaded.
func (m *Shell) sessionName(id domain.SessionID) string {
	for i := range m.rows {
		if m.rows[i].F.ID == id {
			return m.rows[i].F.Name()
		}
	}
	return id.Ref()
}

// cardTitle is the session's bare title for a column that names it — no
// quotes, uncut — or its number when the workspace has no such row.
func (m *Shell) sessionTitle(id domain.SessionID) string {
	for i := range m.rows {
		if t := strings.Join(strings.Fields(m.rows[i].F.Title), " "); m.rows[i].F.ID == id && t != "" {
			return sanitize(t)
		}
	}
	return id.Ref()
}

// attached reports whether a workspace is wired in.
func (m *Shell) attached() bool { return m.store != nil || m.remote != nil }

// Init implements tea.Model.
func (m *Shell) Init() tea.Cmd {
	var cmds []tea.Cmd
	if m.remote != nil {
		cmds = append(cmds,
			m.remoteLoadWorkspaceCmd(),
			m.remoteLoadFormCmd(),
			m.remoteStartStream(),
		)
		if m.copilotHint {
			cmds = append(cmds, m.fetchCopilotQuota())
		}
		return tea.Batch(cmds...)
	}
	if m.attached() {
		cmds = append(cmds, m.loadRows)
		// Seed the needs-attention queue from the durable decision_open
		// records (openDecisionsMsg's handler in update). Store.OpenDecisions hits the
		// database, and Init runs on the Update goroutine — see
		// attachChat's no-IO-in-Update contract — so the query has to be a
		// dispatched command, not a direct call.
		//
		// A store is all it needs: the record outliving the process that
		// raised it is the whole point of it, so a workspace with no agent
		// wired still learns what a headless run left waiting.
		cmds = append(cmds, m.fetchOpenDecisions)
		// How far through each session the reader already got. Loaded once,
		// in bulk, for the same reason the decision records are: the workspace
		// renders every session and a per-session query here would be one round
		// trip per row on screen. Without it the map starts empty on every
		// launch and the first session opened after a restart would look
		// entirely unread — which is precisely the jump this mark exists to
		// stop happening twice.
		cmds = append(cmds, m.fetchLastSeen)
	}
	if m.engine != nil {
		cmds = append(cmds, m.listenEngineCmd())
	}
	if m.copilotHint {
		cmds = append(cmds, m.fetchCopilotQuota())
	}
	if m.attached() {
		// probe the store for writes no event reports: another
		// process's commits, this process's own off the event path
		cmds = append(cmds, storeTick())
		// The schedules' clock. Nothing announces a cadence coming due;
		// this is the only thing that fires one.
		cmds = append(cmds, schedulePoll())
	}
	return tea.Batch(cmds...)
}

// listenEngineCmd wraps the blocking engine-listener as a subscription so
// synchronous test scaffolds know to skip it rather than wait on the
// never-returning channel read.
func (m *Shell) listenEngineCmd() tea.Cmd {
	return subscription(m.listenEngine)
}

// engineCoalesceInterval paces streaming EventUpdated bursts in the TUI (~40fps)
// so high-rate token deltas never starve keyboard/mouse input or backpressure
// the engine. First token arrives immediately; non-Updated lifecycle events
// bypass coalescing completely.
const engineCoalesceInterval = 25 * time.Millisecond

// listenEngine bridges the engine's event channel into Bubble Tea: it
// blocks for one event and returns it as a message, and is re-issued
// after each one so the stream stays live. In TUI mode, rapid bursts of
// EventUpdated deltas are drained and coalesced per session.
func (m *Shell) listenEngine() tea.Msg {
	ev, ok := <-m.engine.Events()
	if !ok {
		return engineClosedMsg{}
	}
	if m.headless || ev.Kind != engine.EventUpdated {
		return engineEventMsg{ev}
	}
	ch := m.engine.Events()

	seen := map[domain.SessionID]bool{ev.Session: true}
	batch := []engine.Event{ev}
	closed := false

	appendEv := func(next engine.Event) (stop bool) {
		if next.Kind == engine.EventUpdated {
			if !seen[next.Session] {
				seen[next.Session] = true
				batch = append(batch, next)
			}
			return false
		}
		batch = append(batch, next)
		return true
	}

	// Non-blocking drain of any already-buffered events.
drainLoop:
	for {
		select {
		case next, ok := <-ch:
			if !ok {
				closed = true
				break drainLoop
			}
			if appendEv(next) {
				break drainLoop
			}
		default:
			break drainLoop
		}
	}

	// If another EventUpdated landed recently, wait out the remainder of the
	// short frame window to coalesce fast streaming deltas (exiting immediately
	// on any non-Updated event or channel close).
	if !closed && batch[len(batch)-1].Kind == engine.EventUpdated {
		lastNS := m.lastEngineUpdate.Load()
		nowNS := time.Now().UnixNano()
		if lastNS > 0 {
			if rem := engineCoalesceInterval - time.Duration(nowNS-lastNS); rem > 0 {
				timer := time.NewTimer(rem)
			waitLoop:
				for {
					select {
					case <-timer.C:
						break waitLoop
					case next, ok := <-ch:
						if !ok {
							closed = true
							break waitLoop
						}
						if appendEv(next) {
							break waitLoop
						}
					}
				}
				timer.Stop()
			}
		}
		m.lastEngineUpdate.Store(time.Now().UnixNano())
	}

	if len(batch) == 1 && !closed {
		return engineEventMsg{ev: batch[0]}
	}
	return engineBatchMsg{evs: batch, closed: closed}
}

type (
	engineEventMsg struct{ ev engine.Event }
	engineBatchMsg struct {
		evs    []engine.Event
		closed bool
	}
	engineClosedMsg struct{}
)

// threadShowsFailure reports whether the session page is open on id with its
// thread already rendering that session's conversation error inline (thread.go's
// snap.Err branch), so a failure the thread already prints does not also
// get a second, multi-row copy in the notice band (F9). A failure on a session
// the thread is NOT showing still needs the notice.
func (m *Shell) threadShowsFailure(id domain.SessionID) bool {
	if !m.sessionOpen || m.sel < 0 || m.sel >= len(m.rows) || m.rows[m.sel].F.ID != id {
		return false
	}
	if m.remote != nil {
		snap, ok := m.remoteSessionSnap(id)
		return ok && snap.Err != nil
	}
	if m.engine == nil {
		return false
	}
	return m.engine.Freeform(id) != nil
}

// crossSessionOpen reports whether a session page is open on a session other than
// id — the case where an engine-raised failure or budget stop about id
// must not write the transient notice. The surface the reader is on
// belongs to the session they opened, and a notice about a different session
// buries the feedback for what they are doing; the event still reaches
// the channels that own it (the inbox item, the bell/desktop hook, the
// workspace row's glyph, the session's own thread), so nothing is lost — only
// not echoed over a page it does not belong to. False when no session page
// is open (the workspace tab keeps the notice) and for the empty id: a notice
// not bound to a session (an ingest or other one-shot pass) has no session it
// could be cross to, so it always writes.
func (m *Shell) crossSessionOpen(id domain.SessionID) bool {
	if id == "" {
		return false
	}
	return m.sessionOpen && m.selectedID() != id
}

// handleEngineEvent folds an engine event into the notice line, the
// needs-attention queue, and the automatic review loop. It returns a
// command for any automatic follow-up (review→fix→review), or nil.
func (m *Shell) handleEngineEvent(ev engine.Event) tea.Cmd {
	switch ev.Kind {
	case engine.EventObjective:
		// a session's objective settled: the one notification it gives
		// (DESIGN §19.11), with the auditor's last word on it
		if ff := m.engine.Freeform(ev.Session); ff != nil {
			if o := ff.Objective(); o != nil {
				m.alert(ev.Session, "objective "+string(o.State)+" — "+sanitize(o.Note))
			}
		}
		return m.loadRows
	case engine.EventSessionCreated:
		// a session was minted or filed onto the open workspace by a caller that
		// touches no session machinery — a goal's lead — the only
		// announcement it gets, since sessionmint writes straight to the
		// store with no event of its own. Reload rows the same way
		// EventIdle does for a finished stage.
		return m.loadRows
	case engine.EventUpdated:
		// Reconcile stale needs-you items when the engine moved on without a
		// UI action (e.g. a parent/Sentinel answering an escalated child's
		// question via session_answer, or a failed session resuming a new turn).
		it, hasAttn := m.inbox.get(ev.Session)
		if !hasAttn || m.engine == nil {
			return nil
		}
		ff := m.engine.Freeform(ev.Session)
		if ff == nil {
			return nil
		}
		switch it.Kind {
		case attnQuestion:
			if s := ff.Conversation(); s != nil && s.PendingAsk() == nil {
				m.inbox.remove(ev.Session)
				if m.store != nil {
					return m.reseedSessionDecisions(ev.Session)
				}
			}
		case attnFailure:
			if busy, auditing := ff.BusyOrAuditing(); busy || auditing {
				m.inbox.remove(ev.Session)
			}
		}
		return nil
	case engine.EventStopped:
		// a session closed (e.g. a swarm member retired by its coordinator):
		// drop any stale needs-you item (budget stop, question) so a closed
		// session can never stay pinned in NEEDS YOU, and reload rows.
		if ev.Stage == domain.StageDone {
			m.inbox.remove(ev.Session)
			return m.loadRows
		}
		return nil
	case engine.EventError:
		if ev.Err != nil {
			// engine/provider errors may embed model-controlled bytes
			text := sanitize(ev.Err.Error())
			// the thread's own live-stage block already prints this
			// error inline when its session page is open (thread.go's
			// snap.Err branch) — the notice band would be the same
			// message twice, once under the status bar and once inside
			// the conversation it is about (F9). The notice is dropped
			// outright too when a session page is open on a different session:
			// the channels that own the failure (the inbox item below,
			// the hook it rings) still carry it, and the page being read
			// is not this session's. raiseAttention still runs
			// unconditionally: the inbox item is what turns
			// openDecision's pinned question into the failure kind, and
			// nothing else feeds that.
			if !m.threadShowsFailure(ev.Session) && !m.crossSessionOpen(ev.Session) {
				m.notice = noticeMsg{text: text, isErr: true, id: ev.Session}
			}
			// a one-shot pass not bound to a feature (ingest) has no session
			// to queue behind; the notice alone carries it
			if ev.Session != "" {
				return m.raiseAttention(ev.Session, attnFailure, text)
			}
		}
	case engine.EventExhausted:
		// Dispatched children share their root session's budget and never
		// carry their own budget marker in the rail or inbox.
		if r, ok := m.rowByID(ev.Session); ok && r.DispatchedBy != "" {
			return m.loadRows
		}
		// budget exhausted mid-stage: raise a gate, don't auto-continue.
		// With a session page open on another session, the notices below do not
		// land: each names this event's session, and the page being read is
		// not its. Every raiseAttention and the row reload stay
		// unconditional.
		crossSession := m.crossSessionOpen(ev.Session)
		var attnCmd tea.Cmd
		if ev.Committed {
			// wrap-up exhaustion: the stage's work is committed, so this
			// reads as ready-to-advance with top-up as the alternative —
			// not lost work.
			attnCmd = m.raiseAttention(ev.Session, attnBudget, budgetAttentionText(ev.Stage, true))
			if !crossSession {
				m.notice = noticeMsg{text: m.sessionName(ev.Session) + ": " + string(ev.Stage) + " reached its budget (work committed)"}
			}
		} else {
			attnCmd = m.raiseAttention(ev.Session, attnBudget, budgetAttentionText(ev.Stage, false))
			if !crossSession {
				m.notice = noticeMsg{text: m.sessionName(ev.Session) + " budget exhausted at " + string(ev.Stage), isErr: true, id: ev.Session}
			}
		}
		// The park's own numbers: the engine suppresses the trailing idle
		// of an exhausted turn (engine.handle), so the EventIdle branch
		// below — the one that reloads rows when a stage finishes — never
		// fires here, and the row would keep the spend it had before the
		// run. That is the reading that made a budget stop look like a
		// mistake: "budget exhausted" beside a masthead still offering
		// hundreds of credits. The session is gone by now, so the live
		// figure goes with it and only a reload can tell the truth.
		return tea.Batch(attnCmd, m.loadRows)
	case engine.EventBudget:
		// a threshold crossing (50/80/95%) is the one usage-driven event
		// worth a row reload: the session is deep enough into its envelope
		// that the workspace's other surfaces — the cost tick, the run chip's
		// "N are left in the envelope" — are about to matter, and they
		// read the row rather than the live session.
		return m.loadRows
	case engine.EventQuestion:
		// The agent asked something: queue it, always. This used to skip
		// the queue whenever the session page happened to be open on the
		// asking session, on the grounds that its pinned decision already
		// shows the question inline — but the test ran once, at event
		// time, and nothing revisited it. Open the session, start the stage,
		// step back to the workspace while it thinks, and the question arrives
		// with the session open, is never queued, and then exists nowhere a
		// person can find it: the workspace says "in progress", the status bar
		// says "running", and the inbox says "nothing needs you", while
		// the agent sits blocked on a human. The item is cleared when the
		// answer lands, so the redundancy while you are looking straight
		// at the question costs one row and is at least true.
		q := "the agent has a question"
		if m.engine != nil {
			if ff := m.engine.Freeform(ev.Session); ff != nil {
				if s := ff.Conversation(); s != nil {
					a := s.PendingAsk()
					if a == nil {
						// Stale EventQuestion: the ask was already answered
						// before this event was processed.
						return nil
					}
					q = "asks: " + a.Question
				}
			}
		}
		return m.raiseAttention(ev.Session, attnQuestion, q)
	}
	return nil
}

// refreshOpenSessionEvents re-reads the open session's event log when the event
// just handled means the log grew. The thread's history above the live
// stage — the folded receipt for every finished stage session, the
// autopilot period rules drawn around them — is composed from
// featureRow.Events (thread.go), and that snapshot is otherwise taken
// once, when the session page opens or the selection moves on it
// (loadSessionEvents). A stage that starts and finishes while the page is
// already open therefore left nothing behind: the live block moved on to
// the next stage and the one before it simply vanished from the history,
// with no receipt, no crossing line and a live header still stamped with
// the previous stage's time — until the reader left the session and came
// back, which reloaded the log and restored all of it.
//
// The three kinds below are the ones the engine sends after it has
// written to the log, so a reload here can never race ahead of the
// write: Idle follows handle's once-per-turn persist, Stopped follows
// the setState(StateDone)/persist pair that records stage_exit, and
// Started follows the fresh session's own persist on the interactive
// path (the autonomous one persists just after, and its first Idle picks
// that up). Only the session actually on screen is reloaded, so this stays
// one small read per turn of one session, not the per-row IO the row
// snapshot exists to avoid.
func (m *Shell) refreshOpenSessionEvents(ev engine.Event) tea.Cmd {
	if !m.sessionOpen || ev.Session == "" || m.selectedID() != ev.Session {
		return nil
	}
	switch ev.Kind {
	case engine.EventStarted, engine.EventIdle, engine.EventStopped:
		return m.loadSessionEvents(ev.Session)
	}
	return nil
}

// reloadOpenSessionEvents re-reads id's event log when id is the session whose
// page is open, and does nothing otherwise. It is the crossing-shaped
// counterpart to refreshOpenSessionEvents above: a gate records its
// transition in the same log the thread's history is composed from, but
// a crossing's outcome only ever asked for a row reload, and rows are
// where the masthead and the stage rail come from — never the history.
//
// That gap only shows when nothing is running at the gate. A crossing
// made from a live stage drops that stage's session, and the Stopped
// event which follows reloads the log through refreshOpenSessionEvents, so
// its receipt lands; a crossing made at an idle stage emits no engine
// event at all, and used to move the rail while leaving the thread
// showing the previous transition as its newest line. One session could
// therefore show a receipt for one crossing and not the next.
func (m *Shell) reloadOpenSessionEvents(id domain.SessionID) tea.Cmd {
	if !m.sessionOpen || id == "" || m.selectedID() != id {
		return nil
	}
	return m.loadSessionEvents(id)
}

// Update implements tea.Model. It delegates to update, then keeps the
// shared spinner clock alive: while anything on screen animates exactly
// one tick loop runs, and it winds down on the first tick after the
// last activity stops.
func (m *Shell) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	m.viewReusable = false
	if _, ok := msg.(spinnerTickMsg); ok {
		if !m.spinnerActive() {
			m.spinning = false
			return m, nil
		}
		m.frame++
		return m, spinnerTick()
	}
	var (
		model tea.Model = m
		cmd   tea.Cmd
	)
	if tm, ok := msg.(webTrackedMsg); ok {
		// a message a web intent's command produced (webintent.go): it is
		// handled like any other, on the intent's behalf.
		return m.updateTracked(tm)
	}
	wasSpinning := m.spinning
	wasTSel := m.tsel.active
	if req, ok := msg.(*bridgeMsg); ok {
		// a web request's read or intent (bridge.go), run between two
		// messages like any other; it reports its own changes.
		cmd = req.run(m)
	} else {
		model, cmd = m.update(msg)
		m.emitChanges(msg)
	}
	if !m.spinning && m.spinnerActive() {
		m.spinning = true
		cmd = tea.Batch(cmd, spinnerTick())
	}
	m.sweepOrphanDialogs()
	// Pure no-op messages that cannot alter any visible cell reuse the last
	// rendered View() so Bubble Tea v2's synchronous render pass costs zero.
	// When a drag selection was active before a MouseReleaseMsg, releasing
	// finalizes selection/clipboard/notice state and must re-render.
	_, isMouseRelease := msg.(tea.MouseReleaseMsg)
	if m.spinning == wasSpinning && (!isMouseRelease || !wasTSel) && m.isNoOpViewMsg(msg) {
		m.viewReusable = true
	}
	return model, cmd
}

func (m *Shell) isNoOpViewMsg(msg tea.Msg) bool {
	switch msg.(type) {
	case storeTickMsg:
		return true
	case tea.MouseMotionMsg, tea.MouseReleaseMsg:
		return !m.Overlay.HasDialogs() && !m.tsel.active
	}
	return false
}

func (m *Shell) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if cmd, ok := m.updateSchedule(msg); ok {
		return m, cmd
	}
	if cmd, ok := m.updateRemote(msg); ok {
		return m, cmd
	}
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.clearThreadSel()
		// BG-057: a width change rewraps the thread body, so the row
		// threadScroll counts back from no longer names the same content.
		// Captured before the resize is applied, using threadTopEvent as
		// threadBody left it on the last render at the old width — the
		// WindowSizeMsg handler has no rendering of its own to derive it
		// from. threadBody consumes this on its next render, at the new
		// width, and re-derives threadScroll from where that same event
		// landed after the reflow instead of leaving the old row count in
		// place.
		if m.sessionOpen && msg.Width != m.width && m.threadScroll > 0 && m.threadTopEvent >= 0 &&
			m.sel >= 0 && m.sel < len(m.rows) && m.threadBodySession == m.rows[m.sel].F.ID {
			m.pendingScrollAnchor = true
			m.pendingScrollAnchorSession = m.threadBodySession
			m.pendingScrollAnchorEvent = m.threadTopEvent
		}
		initial := m.width == 0 && m.height == 0
		m.width, m.height = msg.Width, msg.Height
		if m.railFocused && !m.railVisible() {
			m.railFocused = false
			if m.draftActive || m.sessionOpen {
				m.focusThreadInput()
			}
		}
		// On compact terminals (<100 cols) where no side rail fits, launch into
		// the sessions overview instead of hiding the list behind a full-screen
		// new-session draft. An empty workspace falls back to draft once loaded.
		if initial && m.draftActive && m.compactMode() && m.draftText == "" && strings.TrimSpace(m.threadInput.Value()) == "" {
			m.draftActive = false
			m.sessionOpen = false
			m.railFocused = false
			m.threadInput.Blur()
			m.startupCompact = true
		}
		m.layout = m.computeLayout()
		return m, nil

	case rowsMsg:
		if msg.err != nil {
			m.notice = noticeMsg{text: msg.err.Error(), isErr: true}
			return m, nil
		}
		if m.staleRows(msg) {
			// a load older than the one already applied (freshness.go)
			return m, nil
		}
		// the cursor is kept on the session it was on, by id: the rows about
		// to replace these can be a different length and a different order,
		// and an index alone would quietly point somewhere else.
		was := m.selectedID()
		m.rows = msg.rows
		m.children = msg.children
		liveRows := make(map[domain.SessionID]bool, len(m.rows))
		for _, r := range m.rows {
			liveRows[r.F.ID] = true
			if r.F.Stage == domain.StageDone {
				m.inbox.remove(r.F.ID)
			}
		}
		for _, it := range m.inbox.list() {
			if !liveRows[it.Session] {
				m.inbox.remove(it.Session)
			}
		}
		m.restoreSel(was)
		var focusCmd tea.Cmd
		if m.startupCompact {
			m.startupCompact = false
			if len(m.rows) == 0 && !m.draftActive && !m.sessionOpen && !m.headless {
				m.OpenNewSession()
				focusCmd = m.remoteSyncFocusCmd()
			}
		}
		var jump tea.Cmd
		if id := m.openOnLoad; id != "" {
			// A session minted since the last load: this is the first moment
			// it is on the workspace, so it is the first moment it can be
			// landed on. Cleared whether or not it is there — a session that
			// failed to appear must not have every later reload yank the
			// cursor off whatever the reader has since selected.
			m.openOnLoad = ""
			if !m.headless {
				// a headless workspace has no page to land on: the web face's
				// pages open their own sessions
				jump = m.jumpToSession(id)
			}
		}
		// the action cursor belongs to whichever session is selected, so it
		// resyncs whether or not the selection survived.
		m.syncActionFocus()
		// A row reload can move the gate's blocking counts without
		// touching the log — a comment resolved, a section drafted —
		// and those are half the narration's cache key, so the pass is
		// re-checked here too. The other half, and the moment a session
		// page first has a log to key on at all, is cardEventsMsg.
		return m, tea.Batch(jump, focusCmd, m.measureToday())

	case openDecisionsMsg:
		// The record is the source: a failed query has nothing to seed
		// from, and the notice says the queue may be short a few items
		// rather than silently pretending it is complete.
		if msg.err != nil {
			m.notice = noticeMsg{text: "needs-you queue: " + sanitize(msg.err.Error()), isErr: true}
			return m, nil
		}
		switch {
		case msg.refresh:
			m.refreshInboxFromDecisions(msg.decisions)
		case msg.reseed:
			m.seedInboxFromDecisions(msg.decisions)
		default:
			m.seedInboxFromDecisions(msg.decisions)
		}
		return m, nil

	case sessionSwitchedMsg:
		m.notice = noticeMsg{text: msg.text, id: msg.id}
		return m, m.loadRows

	case noticeMsg:
		// an outcome-driven clear: the action that produced this notice
		// succeeded, so drop the attention item it resolved (see
		// noticeMsg.clearInbox). It runs on the Update goroutine, never
		// inside a command.
		if msg.restore != "" && msg.id == m.selectedID() && !m.draftActive && strings.TrimSpace(m.threadInput.Value()) == "" {
			// back into the line it was typed on, and only while nothing
			// has been typed since and the user is still on that session —
			// a sentence the user has moved on from must not reappear under
			// their cursor or leak into another composer.
			m.threadInput.SetValue(msg.restore)
		}
		var reseed tea.Cmd
		if msg.clearInbox != "" {
			m.inbox.remove(msg.clearInbox)
			if msg.reseedInbox && m.store != nil {
				reseed = m.reseedSessionDecisions(msg.clearInbox)
			}
		}
		m.notice = msg
		// a reload is opt-in: only a notice emitted by a command that
		// mutated row-rendered state carries the flag (see noticeMsg).
		// A routine status notice ("queued", "paused", a non-mutating
		// error) never triggers a workspace reload.
		if msg.reload && m.attached() {
			if m.remote != nil {
				return m, tea.Batch(m.remoteLoadWorkspaceCmd(), m.reloadOpenSessionEvents(m.selectedID()))
			}
			// the same mutation that moved a row can have written to the
			// open session's event log — crossing a gate records its
			// transition there — and the thread's history is not composed
			// from rows, so reloading them alone leaves the page saying two
			// different things about the same session.
			return m, tea.Batch(m.loadRows, m.reloadOpenSessionEvents(m.selectedID()), reseed)
		}
		return m, reseed

	case copilotQuotaMsg:
		m.copilot = msg.quota
		if msg.retry {
			return m, copilotQuotaTick()
		}
		return m, nil

	case copilotQuotaTickMsg:
		return m, m.fetchCopilotQuota()

	case turnSentMsg:
		delete(m.turnSending, msg.id)
		if msg.err != nil {
			m.notice = noticeMsg{text: sanitize(msg.err.Error()), isErr: true, id: msg.id}
		}
		return m, nil

	case editorDoneMsg:
		m.applyEditorDone(msg)
		return m, nil

	case attachmentAddedMsg:
		m.applyAttachmentAdded(msg)
		return m, nil

	case sessionCreatedMsg:
		return m, m.sessionCreated(msg)

	case storeTickMsg:
		return m, tea.Batch(storeTick(), m.probeStore())

	case storeMsg:
		return m, m.applyStoreMsg(msg)

	case todaySpentMsg:
		return m, m.todaySpent(msg)

	case todayDueMsg:
		m.today.due = false
		return m, m.measureToday()

	case engineEventMsg:
		cmd := m.handleEngineEvent(msg.ev)
		// engine events otherwise carry no payload the view needs — they
		// just signal "re-render from Snapshot" — so keep listening, plus
		// any automatic review-loop follow-up and, when the event means
		// the open session's event log grew, a reload of it.
		var todayCmd tea.Cmd
		if msg.ev.Kind != engine.EventUpdated {
			todayCmd = m.measureToday()
		}
		return m, tea.Batch(m.listenEngineCmd(), cmd, m.refreshOpenSessionEvents(msg.ev), todayCmd)

	case engineBatchMsg:
		cmds := make([]tea.Cmd, 0, len(msg.evs)+2)
		wantToday := false
		for _, ev := range msg.evs {
			if c := m.handleEngineEvent(ev); c != nil {
				cmds = append(cmds, c)
			}
			if c := m.refreshOpenSessionEvents(ev); c != nil {
				cmds = append(cmds, c)
			}
			if ev.Kind != engine.EventUpdated {
				wantToday = true
			}
		}
		if wantToday {
			cmds = append(cmds, m.measureToday())
		}
		if msg.closed {
			m.notice = noticeMsg{text: "agent backend stopped", isErr: true}
		} else {
			cmds = append(cmds, m.listenEngineCmd())
		}
		return m, tea.Batch(cmds...)

	case engineClosedMsg:
		// the agent backend shut down unexpectedly. There is no pane left
		// to freeze — a session's own thread renders its session's error —
		// but anyone with a live session was watching something that just
		// stopped, so say why.
		m.notice = noticeMsg{text: "agent backend stopped", isErr: true}
		return m, nil

	case lastSeenMsg:
		// Merge rather than replace: a session can be opened and marked read
		// (markSeen, into pendingSeen while lastSeen is still nil) before
		// this startup reply lands, and that mark must survive the reply
		// rather than be overwritten by the store's pre-mark value
		// (BG-056). Take the max seq per session so neither side's knowledge
		// is lost.
		if msg.err == nil {
			seqs := msg.seqs
			if seqs == nil {
				seqs = map[domain.SessionID]int64{}
			}
			for id, seq := range m.pendingSeen {
				if seq > seqs[id] {
					seqs[id] = seq
				}
			}
			m.pendingSeen = nil
			m.lastSeen = seqs
		}
		return m, nil

	case sessionEventsMsg:
		// Drop a late reply for a session the page has since moved off so
		// stepping quickly through sessions never marks skipped ones as read.
		if msg.err == nil && (m.headless || (m.sessionOpen && m.selectedID() == msg.id)) {
			m.sessionEvents[msg.id] = msg.events
			if len(m.sessionEvents) > maxCachedSessionEvents {
				for id := range m.sessionEvents {
					if id != msg.id && id != m.selectedID() {
						delete(m.sessionEvents, id)
						if len(m.sessionEvents) <= maxCachedSessionEvents {
							break
						}
					}
				}
			}
			return m, m.markSeen(msg.id, msg.events)
		}
		return m, nil

	case composerCompleteMsg:
		m.applyCompletionMsg(msg)
		return m, nil

	case modelCatalogMsg:
		sm := msg.models
		m.modelCatalog = &sm
		if mp, ok := m.Overlay.Top().(*modelPickerDialog); ok {
			mp.models = sm
		}
		if ep, ok := m.Overlay.Top().(*effortPickerDialog); ok {
			ep.models = sm
		}
		return m, nil

	case spendReportMsg:
		if msg.err != nil {
			if sd, ok := m.Overlay.Top().(*spendOverlayDialog); ok && sd.preset == msg.preset {
				sd.setError(msg.err)
			}
			return m, nil
		}
		if msg.report != nil {
			m.spendReport = msg.report
			m.spendWindow = msg.preset
			if sd, ok := m.Overlay.Top().(*spendOverlayDialog); ok && sd.preset == msg.preset {
				sd.setReport(msg.report)
			}
		}
		return m, nil

	case tea.KeyPressMsg:
		// ctrl+c is hoisted above the overlay: it is the one key every
		// terminal program is expected to answer, and routing it into an
		// open dialog's text input (which is what happened) left no way
		// out of a modal but esc. Quit is what it does everywhere.
		if msg.String() == "ctrl+c" {
			return m, m.quitCmd()
		}
		if consumed, cmd := m.Overlay.HandleKey(msg); consumed {
			return m, cmd
		}
		return m, m.handleKey(msg)

	case tea.PasteMsg:
		if consumed, cmd := m.Overlay.HandlePaste(msg); consumed {
			return m, cmd
		}
		return m, m.handlePaste(msg)

	case tea.MouseMsg:
		return m, m.handleMouse(msg)
	}
	return m, nil
}

// handlePaste routes bracketed-paste text to whichever pane input is
// editing; a paste with no input focused is dropped.
func (m *Shell) handlePaste(msg tea.PasteMsg) tea.Cmd {
	if (m.sessionOpen || m.draftActive) && m.threadInput.Focused() && !m.railFocused {
		cmd := m.handleThreadPaste(msg)
		if m.draftActive {
			m.draftText = m.threadInput.Value()
		}
		return cmd
	}
	return nil
}

// quitCmd is the shared exit path for q and ctrl+c. Nothing runs when no
// one is at the keyboard — a session's turn is the person's — so quitting
// asks nothing: a session's conversation outlives the process, and its
// next turn respawns a backend carrying it.
func (m *Shell) quitCmd() tea.Cmd {
	return tea.Quit
}

// handleKey routes one key press. Its shape is the keymap's tiers made
// literal, read top to bottom:
//
//	tier 1  alt+1/2/3/4 — answered here, above every surface, so a tab is
//	        always one keystroke away no matter what holds the keyboard.
//	        (ctrl+c is hoisted higher still, above the overlay stack, in
//	        update.) These used to be answered in workspaceKey, below the
//	        early returns for chat/spec/diff/…, which meant they did
//	        nothing at all from inside a view — you had to esc out first.
//	tier 2  tab and ? — the two grammar keys this level owns. The rest of
//	        the grammar (j/k, enter, esc) means the same thing everywhere
//	        because each surface binds it the same way, not because it is
//	        intercepted; these two are the ones no surface may redefine.
//	tier 3  everything below — the active surface's own verbs.
func (m *Shell) handleKey(msg tea.KeyPressMsg) tea.Cmd {
	key := msg.String()
	if m.tsel.shown || m.tsel.active {
		m.clearThreadSel()
	}
	if cmd, ok := m.handleFindKey(msg); ok {
		return cmd
	}
	if key == "ctrl+k" {
		m.openPalette("")
		return nil
	}
	if key == "alt+/" || key == "f1" {
		m.Overlay.Push(m.helpOverlay())
		return nil
	}
	if key == "ctrl+\\" && len(m.rows) > 0 {
		if m.railFocused {
			m.railFocused = false
			m.focusThreadInput()
		} else if m.railVisible() {
			if m.draftActive {
				m.draftText = m.threadInput.Value()
			} else if r, ok := m.selected(); ok {
				m.saveThreadDraft(r.F.ID)
			}
			m.railFocused = true
			m.blurThreadInput()
		} else if m.sessionOpen {
			return m.leaveSession()
		} else {
			return m.openSession()
		}
		return nil
	}
	if key == "?" && !m.textEntry() {
		m.Overlay.Push(m.helpOverlay())
		return nil
	}
	if m.draftActive && m.threadInput.Focused() && !m.railFocused {
		return m.handleDraftKey(msg)
	}
	if m.sessionOpen && m.threadInput.Focused() && !m.railFocused {
		return m.handleThreadInputKey(msg)
	}
	if key == "q" {
		return m.quitCmd()
	}
	if key == "alt+[" || key == "[" || key == "ctrl+]" || key == "f2" {
		m.toggleFocusMode()
		return nil
	}
	if m.gPending {
		m.gPending = false
		if key == "w" && !m.textEntry() {
			return m.openSwarmOverlay()
		}
	}
	if key == "g" && !m.textEntry() {
		m.gPending = true
		return nil
	}
	if key == "S" {
		return m.openSpendOverlay()
	}
	if !m.attached() {
		return nil
	}
	return m.workspaceKey(key)
}

func (m *Shell) textEntry() bool {
	return (m.sessionOpen || m.draftActive) && m.threadInput.Focused() && !m.railFocused
}

func (m *Shell) workspaceKey(key string) tea.Cmd {
	m.syncActionFocus()
	if cmd, handled := m.sessionListKey(key); handled {
		return cmd
	}
	if m.sessionOpen && (key == "pgup" || key == "pgdown") {
		m.scrollThread(key == "pgup")
		return nil
	}
	if key == "/" && m.sessionOpen {
		m.focusThreadInput()
		return nil
	}
	return m.workspaceVerb(key)
}

// threadSize is the width and height the session thread is rendered into:
// the main pane less the session page's own breadcrumb row (backlog.go's
// sessionPageView). The key handler needs it to page by a screenful, and
// getting it from the layout rather than a remembered number keeps a
// resize from leaving the scroll step stale.
func (m *Shell) threadSize() (int, int) {
	main := m.computeLayout().Main
	if band := m.noticeBand(max(main.Dx()-4, 0)); len(band) > 0 {
		mainH := main.Dy()
		clamped := min(len(band), max(mainH, 0))
		gapH := min(1, max(mainH-clamped, 0))
		main = uv.Rect(main.Min.X, main.Min.Y, main.Dx(), max(mainH-clamped-gapH, 0))
	}
	crumb, blank := sessionPageChrome(main.Dy())
	return main.Dx(), max(main.Dy()-crumb-blank, 1)
}

// scrollThread pages the session thread's body. The step is the visible body
// height rather than a fixed number of lines, so a page means what it
// says on a phone-sized terminal and on a tall one alike.
//
// Scrolling is clamped at both ends: at the newest it stays at zero, so
// the view keeps tracking a live stage, and at the oldest it stops on
// the first line instead of paging into blank space.
func (m *Shell) scrollThread(up bool) {
	_, h := m.threadSize()
	step := max(h-1, 1)
	if m.tgeom.ok && m.tgeom.n > 0 {
		step = m.tgeom.n
	}
	if up {
		m.scrollThreadBy(step)
		return
	}
	m.scrollThreadBy(-step)
}

// scrollThreadBy adjusts the session thread's scroll offset by delta lines
// (positive scrolls up toward older messages; negative scrolls down toward
// newer messages), clamped cleanly at both ends.
func (m *Shell) scrollThreadBy(delta int) {
	w, h := m.threadSize()
	if delta > 0 {
		m.threadScroll = min(m.threadScroll+delta, m.maxThreadScroll(w, h))
		return
	}
	m.threadScroll = max(m.threadScroll+delta, 0)
}

// workspaceVerb performs a workspace action. It is the layer below workspaceKey's
// focus handling, so an action invoked by name (from the session list or the
// command menu) reaches the same guarded case body as its key without
// passing back through the focus interception.
func (m *Shell) workspaceVerb(key string) tea.Cmd {
	switch key {
	case "enter":
		if r, ok := m.selected(); ok {
			m.clearTransientNotice()
			return m.attachOrRun(r.F)
		}
	case "p":
		if r, ok := m.selected(); ok {
			// a turn in flight is exactly what a reader who can see it
			// going the wrong way wants to stop
			if cmd, handled := m.interruptFreeform(r.F); handled {
				return cmd
			}
			m.notice = noticeMsg{text: r.F.Name() + ": nothing running to stop", id: r.F.ID}
			return nil
		}
	case "t":
		if r, ok := m.selected(); ok {
			m.clearTransientNotice()
			return m.openThread(r.F)
		}
	case "a":
		if r, ok := m.selected(); ok {
			return m.attachRaw(r.F)
		}
	case "j", "down":
		m.moveSel(1)
	case "k", "up":
		m.moveSel(-1)
	case "pgup":
		if order := m.displayOrder(); len(order) > 0 {
			m.sel = order[0]
			m.railScrollPinned = false
			m.syncActionFocus()
		}
	case "pgdown":
		if order := m.displayOrder(); len(order) > 0 {
			m.sel = order[len(order)-1]
			m.railScrollPinned = false
			m.syncActionFocus()
		}
	case "n":
		m.OpenNewSession()
		return m.remoteSyncFocusCmd()
	case "S":
		return m.openSpendOverlay()
	case "u":
		if m.draftActive {
			m.openDraftBudgetDialog()
			return nil
		}
		if r, ok := m.selected(); ok {
			if n := envelopeRefusal(r); n != nil {
				m.notice = *n
				return nil
			}
			sp, live := m.envelopeSpend(r.F)
			d := newEnvelopeDialog(r.F, func(to int) tea.Cmd {
				return m.setEnvelope(r.F.ID, to)
			}).withSpend(sp, live)
			d.onSpend = func() tea.Cmd { return m.openSpendOverlay() }
			m.Overlay.Push(d)
		}
	case "h":
		if r, ok := m.selected(); ok {
			return m.confirmClose(r.F)
		}
	// D, not x: x is the reversible one on every other surface (resolve a
	// comment, dismiss an inbox item, drop a proposal, remove a
	// dependency), and the workspace was the single place it destroyed work.
	// Uppercase for what cannot be undone, matching the diff view's
	// existing x-resolves / D-deletes pair.
	case "D":
		if r, ok := m.selected(); ok {
			f := r.F
			detail := f.Title + " — removes its record and thread"
			m.Overlay.Push(&confirmDialog{
				session:      f.ID,
				id:           "confirm-delete",
				cancelLabel:  "Keep",
				confirmLabel: "Delete",
				question:     "delete " + f.Name() + "?",
				detail:       detail,
				onConfirm:    func() tea.Cmd { return m.deleteSession(f.ID) },
			})
		}
	default:
		if len(key) == 1 && key[0] >= '1' && key[0] <= '9' {
			m.jumpSel(int(key[0] - '0'))
		}
	}
	return nil
}

// clearTransientNotice drops a routine status notice on a view change so
// stale text (a lingering "critiquing", a "queued") doesn't follow the
// user into an unrelated surface. An error notice is kept only while the
// selection still names the same feature it was raised about — it carries
// something the user still needs to read on that surface, but has no
// standing once the user has moved to an unrelated session. An error with no
// feature stamped on it (id == "") is not scoped to any surface and is
// cleared like any other transient notice.
func (m *Shell) clearTransientNotice() {
	if m.notice.isErr && m.notice.id != "" {
		if r, ok := m.selected(); ok && r.F.ID == m.notice.id {
			return
		}
	}
	m.notice = noticeMsg{}
}

// selected returns the selected row, if any.
func (m *Shell) selected() (sessionRow, bool) {
	if m.sel < 0 || m.sel >= len(m.rows) {
		return sessionRow{}, false
	}
	return m.rows[m.sel], true
}

// moveSel moves the selection through the workspace's display order.
func (m *Shell) moveSel(delta int) {
	order := m.displayOrder()
	if len(order) == 0 {
		return
	}
	pos := -1
	for i, idx := range order {
		if idx == m.sel {
			pos = i
			break
		}
	}
	if pos < 0 {
		if delta > 0 {
			pos = 0
		} else {
			pos = len(order) - 1
		}
	} else {
		pos = (pos + delta + len(order)) % len(order)
	}
	m.sel = order[pos]
	m.railScrollPinned = false
	m.syncActionFocus()
	// A notice names the session it is about, so moving to a different session
	// leaves it describing something the reader is no longer looking at.
	// Cleared AFTER the selection moves, not before: the one notice
	// clearTransientNotice keeps is an error about the selected session, and
	// that question has to be asked of the session being moved TO.
	m.clearTransientNotice()
}

// jumpSel selects the nth visible session (1-based), matching the numbers
// shown on the workspace.
func (m *Shell) jumpSel(n int) {
	order := m.displayOrder()
	if n >= 1 && n <= len(order) {
		m.sel = order[n-1]
		m.railScrollPinned = false
		m.syncActionFocus()
	}
}

// displayOrder lists row indices in workspace display order: grouped
// (rowGroups: open, done, retired), chronological within each.
func (m *Shell) displayOrder() []int {
	order, _ := m.displayOrderNested()
	return order
}

// displayOrderNested orders visible rows by priority group
// (NEEDS YOU -> RUNNING -> OPEN -> DONE -> RETIRED), nesting open dispatched
// children directly under their parent session.
func (m *Shell) displayOrderNested() ([]int, map[int]int) {
	order, nested, _ := m.displayOrderNestedWithPrios()
	return order, nested
}

// displayOrderNestedWithPrios computes visible row order in a single O(N) pass
// over m.rows instead of scanning all rows once per priority group.
func (m *Shell) displayOrderNestedWithPrios() ([]int, map[int]int, []priorityGroup) {
	prios := make([]priorityGroup, len(m.rows))
	var buckets [5][]int
	for i := range m.rows {
		if m.archived(m.rows[i]) {
			continue
		}
		g := m.priorityOfRow(m.rows[i])
		if m.rows[i].TeamChild && g != prioNeeds {
			continue
		}
		prios[i] = g
		buckets[g] = append(buckets[g], i)
	}
	order := make([]int, 0, len(m.rows))
	for _, g := range priorityGroups {
		order = append(order, buckets[g]...)
	}
	order, nested := m.nestDispatched(order)
	return order, nested, prios
}

// selectedID names the session the cursor is on, or "" when the workspace has
// no rows yet.
func (m *Shell) selectedID() domain.SessionID {
	if m.sel >= 0 && m.sel < len(m.rows) {
		return m.rows[m.sel].F.ID
	}
	return ""
}

// restoreSel puts the cursor back on the session it was on before a reload,
// by identity rather than by position.
//
// m.sel indexes m.rows, and a reload can insert, remove or reorder rows
// underneath it — a session created, one deleted, a headless run moving one
// between groups — which slid the cursor onto a different session with no
// keypress. Clamping the index to the new length, which is all this used
// to do, keeps it in range and says nothing about whether it still points
// at what the user was looking at.
//
// When the session really is gone the cursor falls to the top of the list.
func (m *Shell) restoreSel(id domain.SessionID) {
	if id != "" {
		for i, r := range m.rows {
			if r.F.ID == id {
				m.sel = i
				return
			}
		}
	}
	m.selectFirstDisplayed()
}

// selectFirstDisplayed puts the cursor on the first session in the order the
// workspace paints (displayOrder: open, then done, with retired rows
// last) rather than on m.rows[0].
//
// Those are not the same row and were never meant to be. m.rows arrives
// ORDER BY num, so row zero is the lowest-numbered session — the oldest one
// — and on any workspace with a bit of history the oldest session is finished.
// So the workspace opened with the cursor parked on done work, at the bottom
// of a list it had scrolled past everything to reach.
func (m *Shell) selectFirstDisplayed() {
	order := m.displayOrder()
	if len(order) == 0 {
		m.sel = 0
		return
	}
	m.sel = order[0]
}

// computeLayout carves the terminal into the tab bar, the main pane, and
// the status bar (layout.Compute) — the same three rows regardless of
// which tab is active; only the main pane's content changes (mainView).
func (m *Shell) computeLayout() layout.Layout {
	l := layout.Compute(m.width, m.height)
	if m.railWanted() {
		l = layout.WithRail(l, railWidth, railMinMain)
	}
	return l
}

// boardPaneFocused reports whether the workspace pane owns the arrow keys —
// nothing has taken over the main pane, and focus has not moved right
// into the selected session's action list. It mirrors activeSurface's
// precedence (keymap.go): whatever surface answers the keys is the one
// that gets to look focused.
func (m *Shell) workspacePaneFocused() bool {
	return !m.actionFocused
}

// View implements tea.Model: compute the buffer, paint the panes, the
// status bar, then the dialog stack.
func (m *Shell) View() tea.View {
	var v tea.View
	v.AltScreen = true
	v.BackgroundColor = m.styles.Theme.BgPanel
	if v.BackgroundColor == nil {
		v.BackgroundColor = m.styles.Theme.BgBase
	}
	v.WindowTitle = "gummi"
	// Cell-motion mouse reporting enables click-to-focus, session/option
	// selection, and wheel scrolling without flooding hover events.
	// Dragging in the thread body selects and copies (threadselect.go);
	// holding Shift while dragging still uses the terminal's native text
	// selection; GUMMI_MOUSE=off or the palette toggle turns reporting off.
	if m.mouseEnabled && !m.headless {
		v.MouseMode = tea.MouseModeCellMotion
	}

	if m.headless || m.width <= 0 || m.height <= 0 {
		return v
	}
	if m.viewReusable {
		m.viewReusable = false
		if m.cachedViewValid && m.cachedViewW == m.width && m.cachedViewH == m.height && m.cachedView.MouseMode == v.MouseMode {
			return m.cachedView
		}
	}
	if m.canvas.RenderBuffer == nil || m.canvasW != m.width || m.canvasH != m.height {
		m.canvas = uv.NewScreenBuffer(m.width, m.height)
		m.canvasW, m.canvasH = m.width, m.height
	} else {
		m.canvas.Clear()
	}
	m.draw(&m.canvas)
	paintBase(m.canvas.Buffer, m.styles.Theme.BgBase)

	v.Content = normalizeCanvasRender(m.canvas.Render())
	m.cachedView = v
	m.cachedViewValid = true
	m.cachedViewW, m.cachedViewH = m.width, m.height
	return v
}

// normalizeCanvasRender converts CRLF to LF and trims trailing ASCII spaces
// per line in a single pass without intermediate split/join slice allocations.
func normalizeCanvasRender(raw string) string {
	var b strings.Builder
	b.Grow(len(raw))
	for start := 0; start <= len(raw); {
		nl := strings.IndexByte(raw[start:], '\n')
		var end int
		if nl < 0 {
			end = len(raw)
		} else {
			end = start + nl
		}
		lineEnd := end
		if lineEnd > start && raw[lineEnd-1] == '\r' {
			lineEnd--
		}
		for lineEnd > start && raw[lineEnd-1] == ' ' {
			lineEnd--
		}
		b.WriteString(raw[start:lineEnd])
		if nl < 0 {
			break
		}
		b.WriteByte('\n')
		start = end + 1
	}
	return b.String()
}

// paintBase gives every cell of a finished frame the theme's base
// background.
//
// The frame asks for its background once, as tea.View.BackgroundColor —
// an OSC 11 that requests BgBase as the terminal's *default* background.
// A terminal that ignores that request (tmux swallows OSC 11, and the
// workspace runs inside tmux) is then left to fill, in its own default
// background, every cell we handed it without an explicit one: the pad
// past the end of a line, and every span the renderer clears with EL/ECH
// after a style reset. That is the black bar trailing a transcript line
// — the text there carries a foreground and no fill, so the erase behind
// it runs on the terminal's black rather than on ours, and the bar stops
// exactly where the line's last glyph does.
//
// Carrying the fill on the cells themselves makes the background ours in
// every terminal, whether or not OSC 11 lands. Cells that already chose a
// background (bands, pills) keep it.
func paintBase(b *uv.Buffer, bg color.Color) {
	if b == nil || bg == nil {
		return
	}
	for y := range b.Height() {
		for x := range b.Width() {
			c := b.CellAt(x, y)
			// a zero cell is a wide glyph's placeholder, not a cell of
			// its own: styling it would render it as a second glyph.
			if c == nil || c.IsZero() || c.Style.Bg != nil {
				continue
			}
			c.Style.Bg = bg
		}
	}
}

func (m *Shell) draw(scr uv.Screen) {
	s := m.styles
	m.resetHits()
	// the rail comes and goes with the session page, so the layout is
	// carved per frame rather than only on a resize
	l := m.computeLayout()
	m.tabsOriginX, m.tabsOriginY = l.Tabs.Min.X, l.Tabs.Min.Y
	m.railOriginY = l.Rail.Min.Y
	m.mainOriginX, m.mainOriginY = l.Main.Min.X, l.Main.Min.Y
	if !l.Rail.Empty() {
		uv.NewStyledString(m.railView(l.Rail.Dx(), l.Rail.Dy())).Draw(scr, l.Rail)
	}

	uv.NewStyledString(m.headerBarView(l.Tabs.Dx())).Draw(scr, l.Tabs)
	// a long error/remedy, or any notice of several lines, is wrapped
	// into a band above the status bar rather than truncated into a
	// one-line pill ("set permiss…"); it borrows the bottom rows of the
	// main pane. Short notices stay pills.
	// Every surface goes through mainView below.
	band := m.noticeBand(max(l.Main.Dx()-4, 0))
	if maxBand := max(l.Main.Dy(), 0); len(band) > maxBand {
		band = band[:maxBand]
	}
	mainH := l.Main.Dy()
	gapH := 0
	if len(band) > 0 {
		gapH = min(1, max(mainH-len(band), 0))
		mainH = max(mainH-len(band)-gapH, 0)
	}
	main := m.mainView(l.Main.Dx(), mainH)
	mainArea := uv.Rect(l.Main.Min.X, l.Main.Min.Y, l.Main.Dx(), mainH)
	uv.NewStyledString(main).Draw(scr, mainArea)

	if len(band) > 0 {
		if gapH > 0 {
			gapY := l.Main.Min.Y + mainH
			uv.NewStyledString(s.FillPanel("", l.Main.Dx())).
				Draw(scr, uv.Rect(l.Main.Min.X, gapY, l.Main.Dx(), 1))
		}
		y := max(l.Status.Min.Y-len(band), l.Main.Min.Y)
		var filled []string
		for _, bl := range band {
			filled = append(filled, s.FillPanel("  "+bl, l.Main.Dx()))
		}
		uv.NewStyledString(strings.Join(filled, "\n")).
			Draw(scr, uv.Rect(l.Main.Min.X, y, l.Main.Dx(), len(band)))
	}

	uv.NewStyledString(m.statusView(l.Status.Dx())).Draw(scr, l.Status)

	m.Overlay.Draw(scr, l.Area, s)
}

// noticeThreshold is the notice length above which it moves from a
// one-line status pill to the wrappable band (a truncated pill drops the
// tail of a multi-step remedy, e.g. "set permissions: allow-all in …").
const noticeThreshold = 48

// noticeBand renders a notice that does not fit a status pill as wrapped
// lines for the band above the status bar, or nil when the notice is
// short enough to ride as one. Two kinds go there: a long error/remedy,
// in the error colour, and any notice of more than one line — a pill is
// one row, so a notice that says what happened and then the commands to
// run about it (an automatic stack replay's pushes) would lose every line
// but its first. Routine one-line status stays a quiet pill.
func (m *Shell) noticeBand(w int) []string {
	if !m.noticeInBand() || w < 8 {
		return nil
	}
	style := m.styles.Base
	if m.notice.isErr {
		style = m.styles.Error
	}
	var out []string
	for _, para := range strings.Split(sanitize(m.notice.text), "\n") {
		// wrapText folds runs of spaces, which would flatten the indent
		// that sets a command apart from the sentence introducing it: keep
		// each line's own indent and wrap what follows it.
		body := strings.TrimLeft(para, " \t")
		indent := strings.Repeat(" ", min(len(para)-len(body), w/2))
		for _, l := range strings.Split(wrapText(body, max(w-len(indent), 1)), "\n") {
			out = append(out, style.Render(indent+l))
		}
	}
	return out
}

// noticeInBand reports whether the current notice is being shown in the
// band (so statusView omits its pill and doesn't double it).
func (m *Shell) noticeInBand() bool {
	if m.notice.text == "" {
		return false
	}
	return strings.Contains(m.notice.text, "\n") || (m.notice.isErr && len(m.notice.text) > noticeThreshold)
}

// attachOrRun handles `enter` on the workspace. Nothing runs on a keypress —
// a session's turn starts with a line typed on its session, and a retired
// workflow session never runs again.
func (m *Shell) attachOrRun(f domain.Session) tea.Cmd {
	if m.engine == nil {
		m.notice = noticeMsg{text: m.noAgent(" (set a model/provider to enable agents)"), isErr: true}
		return nil
	}
	m.notice = noticeMsg{text: f.Name() + " is in " + string(f.Stage) + " — nothing to run", isErr: true}
	return nil
}

// openThread opens the session's page. It used to be openTranscript, which
// toggled a separate transcript view on top of the page — the product
// call was that the thread already is the conversation, so a second mode
// showing the same events a different way was redundant, and it is gone.
func (m *Shell) openThread(domain.Session) tea.Cmd {
	return m.openSession()
}

// parkVerb is fireVerb's landing spot for the composer's "park" verb
// (threadinput.go): stopping the session's turn in flight, the act
// workspaceVerb's "p" takes. On a session with nothing to stop, it says so.
func (m *Shell) parkVerb() tea.Cmd {
	r, ok := m.selected()
	if !ok {
		return nil
	}
	// On a freeform session the turn in flight is what there is to park, and
	// it is the one a reader typing the word is looking at: the session page
	// owns every printable key, so "/park" is how the stop is reached from
	// the surface the turn is streaming into.
	if cmd, handled := m.interruptFreeform(r.F); handled {
		return cmd
	}
	m.notice = noticeMsg{text: r.F.Name() + ": nothing running to park"}
	return nil
}

// cardEventsMsg delivers one session's event log (state.SessionEvent), loaded
// by loadSessionEvents.
type sessionEventsMsg struct {
	id     domain.SessionID
	events []state.SessionEvent
	err    error
}

// loadSessionEvents reads one session's event log from the store — the
// thread's folded stage receipts and live-stage fallback (thread.go).
// Fired only for the selected session, when the session page opens and when
// J/K moves the selection on it, never for the whole workspace: an unbounded
// per-session read on every row would be exactly the IO-per-frame the row
// snapshot in msgs.go exists to avoid. A detached shell (no store, as in
// several UI tests) has nothing to read, so it returns nil rather than a
// command that would panic on m.store.
func (m *Shell) loadSessionEvents(id domain.SessionID) tea.Cmd {
	if m.remote != nil {
		return tea.Batch(m.remoteLoadSessionCmd(id), m.remoteSyncFocusCmd())
	}
	if m.store == nil {
		return nil
	}
	return func() tea.Msg {
		evs, err := m.store.Events(context.Background(), id)
		return sessionEventsMsg{id: id, events: evs, err: err}
	}
}

// topUpBudget durably raises a feature's envelope and resumes its
// exhausted stage (the "top up" action of a budget gate).
func (m *Shell) topUpBudget(id domain.SessionID) tea.Cmd {
	m.inbox.remove(id)
	name := m.sessionName(id)
	if m.remote != nil {
		return m.remoteRunAction(id, "topup", webapi.ActionRequest{}, name+" topped up — resuming")
	}
	if m.engine == nil {
		return nil
	}
	return func() tea.Msg {
		ctx := context.Background()
		if err := m.engine.TopUp(ctx, id); err != nil {
			return noticeMsg{text: err.Error(), isErr: true}
		}
		f, err := m.store.GetSession(ctx, id)
		if err != nil {
			return noticeMsg{text: name + " topped up — resuming", reload: true}
		}
		return noticeMsg{text: fmt.Sprintf("%s topped up — budget raised to %s, resuming",
			id, domain.FormatDollars(float64(f.Budget.Envelope))), reload: true}
	}
}

// setEnvelope durably sets a feature's envelope to an explicit credit
// figure (the u envelope dialog). Unlike topUpBudget it resumes
// nothing: a budget-gated feature stays in the inbox, where enter or
// its own u picks the work back up.
func (m *Shell) setEnvelope(id domain.SessionID, to int) tea.Cmd {
	name := m.sessionName(id)
	if m.remote != nil {
		n := to
		okText := fmt.Sprintf("%s: budget set to %s (applies from the next agent session)", name, domain.FormatDollars(float64(to)))
		if to == 0 {
			okText = name + ": budget removed — spend is uncapped"
		}
		return m.remoteRunAction(id, "envelope", webapi.ActionRequest{Number: &n}, okText)
	}
	if m.engine == nil {
		m.notice = noticeMsg{text: m.noAgent(" — budgets meter agent spend"), isErr: true}
		return nil
	}
	return func() tea.Msg {
		if err := m.engine.RaiseEnvelope(context.Background(), id, to); err != nil {
			return noticeMsg{text: err.Error(), isErr: true}
		}
		if to == 0 {
			return noticeMsg{text: name + ": budget removed — spend is uncapped", reload: true}
		}
		return noticeMsg{text: fmt.Sprintf("%s: budget set to %s (applies from the next agent session)", name, domain.FormatDollars(float64(to))), reload: true}
	}
}

// budgetAttentionText is the sentence a stage records when it runs out
// of credits, in its two flavours: work committed and ready to advance,
// or stopped with nothing banked.
//
// It names the surface to act on rather than the keys to press, because
// it is written once and read twice — on the inbox row, where u and x
// really do top up and park, and as the reason the session's own history
// gives for the run stopping. The session page composer owns every
// printable key (BG-078), so a bare letter offered there types itself
// into the message box one line under the sentence offering it. The
// session page's own next step already points at the inbox; this is the
// line that used to disagree with it.
func budgetAttentionText(stage domain.Stage, committed bool) string {
	// A freeform session has no stage to name and nothing to advance to: its
	// turns are committed as they happen, so the honest sentence is that
	// the conversation has stopped and what would restart it.
	if stage == domain.StageOpen {
		return "spent its budget — its work is committed; top it up to carry on"
	}
	if committed {
		return string(stage) + " reached its budget with work committed — advance it, or top it up from the inbox"
	}
	return string(stage) + " hit its budget — top it up or park it from the inbox"
}

func (m *Shell) headerBarView(w int) string {
	if w <= 0 {
		return ""
	}
	s := m.styles

	// Compact (<100 cols) inside a session or draft: back cue + title + budget.
	if m.compactMode() && (m.draftActive || m.sessionOpen) {
		var left, right string
		if m.draftActive {
			title, untitled := m.draftTitle()
			tStyled := s.TopBrand.Render(title)
			if untitled {
				tStyled = s.Subtle.Bold(true).Render(title)
			}
			left = " " + s.Muted.Render("‹ esc ") + tStyled
			var rParts []string
			if n := m.inbox.len(); n > 0 {
				rParts = append(rParts, s.TopNeeds.Render("● "+strconv.Itoa(n)))
			}
			rParts = append(rParts, s.Muted.Render("Budget ")+s.Base.Bold(true).Render(m.draftBudgetWords()))
			right = strings.Join(rParts, " ") + " "
		} else if r, ok := m.selected(); ok {
			left = " " + s.Muted.Render("‹ esc ") + s.TopBrand.Render(sanitize(r.F.Title))
			var rParts []string
			if n := m.inbox.len(); n > 0 {
				rParts = append(rParts, s.TopNeeds.Render("● "+strconv.Itoa(n)))
			}
			// Show compact budget in row 0 only when the subheader omits it (very narrow)
			// or when near budget so the amber warning is unmissable.
			if r.F.Budget.Envelope > 0 && (w < 46 || m.isNearBudget(r.F)) {
				sp, live := m.envelopeSpend(r.F)
				spent := sp.CreditEquivalent()
				if live > 0 {
					spent = live
				}
				bTxt := fmt.Sprintf("◔ %s/%s", domain.FormatDollars(spent), compactDollars(float64(r.F.Budget.Envelope)))
				if m.isNearBudget(r.F) {
					rParts = append(rParts, s.TopNeeds.Render(bTxt))
				} else {
					rParts = append(rParts, s.Muted.Render(bTxt))
				}
			}
			if len(rParts) > 0 {
				right = strings.Join(rParts, " ") + " "
			}
		}
		avail := max(w-ansi.StringWidth(right)-1, 8)
		left = ansi.Truncate(left, avail, "…")
		gap := max(w-ansi.StringWidth(left)-ansi.StringWidth(right), 1)
		return s.FillPanel(left+strings.Repeat(" ", gap)+right, w)
	}

	// Standard 1-row top bar: tri-dot brand + workspace on left; live status pills + palette on right.
	dots := s.Brand1.Render("●") + s.Brand2.Render("●") + s.Brand3.Render("●")
	left := " " + dots + " " + s.TopBrand.Render("gummi")
	if ws := m.workspaceName(); ws != "" {
		left += s.Faint.Render(" · ") + s.Muted.Render(ws)
	}
	if m.focusMode && len(m.rows) > 0 {
		badge := s.TopMuted.Render(m.focusKeyHint() + " rail hidden")
		bx := m.tabsOriginX + ansi.StringWidth(left) + 2
		bw := ansi.StringWidth(badge)
		m.addHit(uv.Rect(bx, m.tabsOriginY, bw, 1), hitFocusToggle, 0)
		left += "  " + badge
	}

	type topPill struct {
		text string
		kind hitKind
	}
	var pills []topPill
	if n := m.inbox.len(); n > 0 {
		need := " needs you"
		if n > 1 {
			need = " need you"
		}
		pills = append(pills, topPill{text: s.TopNeeds.Render("● " + strconv.Itoa(n) + need)})
	}
	if running := m.runningCount(); running > 0 {
		pills = append(pills, topPill{text: s.TopRun.Render(m.spinner() + " " + strconv.Itoa(running) + " running")})
	}
	if len(m.rows) == 0 && w >= 72 {
		pills = append(pills, topPill{text: s.TopMuted.Render("Budget " + m.draftBudgetWords() + " (" + m.budgetKeyHint() + ")"), kind: hitBudget})
	}
	if m.remote != nil {
		if m.remote.lost {
			pills = append(pills, topPill{text: s.TopNeeds.Render("● reconnecting")})
		} else {
			pills = append(pills, topPill{text: s.TopMuted.Render("web")})
		}
	}
	if w >= 66 {
		pills = append(pills, topPill{text: s.TopMuted.Render("ctrl+k palette"), kind: hitPalette})
	}
	joinPills := func(ps []topPill) string {
		if len(ps) == 0 {
			return ""
		}
		strs := make([]string, len(ps))
		for i, p := range ps {
			strs[i] = p.text
		}
		return strings.Join(strs, " ") + " "
	}
	right := joinPills(pills)
	// Shed right pills gracefully if width is tight.
	for len(pills) > 0 && ansi.StringWidth(left)+ansi.StringWidth(right)+1 > w {
		pills = pills[:len(pills)-1]
		right = joinPills(pills)
	}
	gap := max(w-ansi.StringWidth(left)-ansi.StringWidth(right), 1)
	if len(pills) > 0 {
		px := m.tabsOriginX + w - ansi.StringWidth(right)
		for _, p := range pills {
			pw := ansi.StringWidth(p.text)
			if p.kind != hitNone {
				m.addHit(uv.Rect(px, m.tabsOriginY, pw, 1), p.kind, 0)
			}
			px += pw + 1
		}
	}
	return s.FillPanel(ansi.Truncate(left, max(w-ansi.StringWidth(right)-1, 1), "…")+strings.Repeat(" ", gap)+right, w)
}

func (m *Shell) runningCount() int {
	if m.engine == nil && m.remote == nil && len(m.turnSending) == 0 {
		return 0
	}
	var running int
	for _, r := range m.rows {
		if _, needs := m.inbox.get(r.F.ID); needs {
			continue
		}
		if m.sessionBusy(r) {
			running++
		}
	}
	return running
}

func (m *Shell) mainView(w, h int) string {
	if m.draftActive {
		return m.draftView(w, h)
	}
	if len(m.rows) > 0 {
		if m.sessionOpen {
			return m.sessionPageView(w, h)
		}
		return m.sessionListView(w, h)
	}
	return m.draftView(w, h)
}

func (m *Shell) statusView(w int) string {
	mode := "SESSIONS"
	switch {
	case m.Overlay.HasDialogs():
		if m.Overlay.Contains("palette") {
			mode = "PALETTE"
		} else if m.Overlay.Contains("spend") {
			mode = "SPEND"
		} else {
			mode = "DIALOG"
		}
	case m.draftActive && !m.railFocused:
		mode = "NEW SESSION"
	case m.railFocused:
		mode = "RAIL"
	case m.sessionOpen && m.threadInput.Focused():
		mode = "COMPOSER"
	case m.sessionOpen:
		mode = "SESSION"
	case len(m.rows) == 0:
		mode = "NEW SESSION"
	}

	pills := []statusbar.Pill{{Text: mode, Kind: statusbar.KindLabel}}
	if m.notice.text != "" && !m.noticeInBand() {
		kind := statusbar.KindQuiet
		if m.notice.isErr {
			kind = statusbar.KindError
		}
		pills = append(pills, statusbar.Pill{Text: m.notice.text, Kind: kind})
	} else if len(m.rows) > 0 {
		pills = append(pills, statusbar.Pill{Text: m.workspaceCounts(), Kind: statusbar.KindQuiet})
	} else if m.version != "" {
		pills = append(pills, statusbar.Pill{Text: m.version, Kind: statusbar.KindQuiet})
	}
	if m.copilot.ok {
		kind := statusbar.KindQuiet
		if m.copilot.low() {
			kind = statusbar.KindAlert
		}
		pills = append(pills, statusbar.Pill{Text: m.copilot.pill(), Kind: kind})
	}

	_, bindings := m.activeSurface()
	hints := barHints(bindings)
	if m.Overlay.HasDialogs() {
		hints = []statusbar.Hint{{Key: "esc", Label: "close"}}
	}
	return statusbar.Render(m.styles, w, pills, hints)
}

// rowByID is the workspace's row for id as it is now, or false for a session
// that is gone.
func (m *Shell) rowByID(id domain.SessionID) (sessionRow, bool) {
	for i := range m.rows {
		if m.rows[i].F.ID == id {
			return m.rows[i], true
		}
	}
	return sessionRow{}, false
}
