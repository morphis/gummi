package ui

import (
	"context"
	"errors"
	"io"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/fleetrun"
	"github.com/morphis/gummi/internal/sessionrun"
	"github.com/morphis/gummi/internal/state"
	"github.com/morphis/gummi/internal/webapi"
	"github.com/morphis/gummi/internal/webclient"
)

// remoteState holds the attached-TUI client state when `gummi` connects to a
// running `gummi web` host instead of acquiring instance.lock itself.
//
// In attached mode m.store and m.engine are nil; all workspace reads, writes,
// and live streaming updates flow through client over HTTP + SSE using the
// same internal/webapi contract the browser uses.
type remoteState struct {
	client *webclient.Client
	url    string

	ctx    context.Context
	cancel context.CancelFunc
	events chan remoteEventMsg

	streamID    string
	lastEventID string
	focusedID   domain.SessionID
	connected   bool
	lost        bool

	rows         map[domain.SessionID]webapi.Row
	sessions     map[domain.SessionID]webapi.Session
	snaps        map[domain.SessionID]engine.Snapshot
	threads      map[domain.SessionID][]webapi.Item
	defaultAgent webapi.SessionModel
	formLoaded   bool
	viewers      []webapi.Viewer

	// Monotonic request sequence numbers so out-of-order HTTP responses never
	// overwrite newer workspace or session state.
	wsSeq       atomic.Uint64
	wsApplied   uint64
	sessSeq     atomic.Uint64
	sessApplied map[domain.SessionID]uint64
}

type (
	remoteWorkspaceMsg struct {
		seq uint64
		ws  webapi.Workspace
		err error
	}
	remoteSessionMsg struct {
		seq    uint64
		id     domain.SessionID
		sess   webapi.Session
		thread *webapi.Thread
		live   *webapi.Live
		err    error
	}
	remoteLiveMsg struct {
		id   domain.SessionID
		live webapi.Live
		err  error
	}
	remoteFormMsg struct {
		form webapi.Form
		err  error
	}
	remoteEventMsg struct {
		ev          webclient.StreamEvent
		reconnected bool
		err         error
	}
	remoteRewoundMsg struct {
		id   domain.SessionID
		text string
		err  error
	}
	remoteUnqueuedMsg struct {
		id   domain.SessionID
		text string
		err  error
	}
	remoteSwarmMsg struct {
		id    domain.SessionID
		swarm webapi.Swarm
		open  bool
		found bool
		err   error
	}
)

// AttachRemote attaches the shell to a running `gummi web` host via client.
// ws provides the local workspace root (for workspaceName and raw attach).
// Call CloseRemote when the TUI exits to stop the background SSE pump.
func (m *Shell) AttachRemote(client *webclient.Client, ws state.Workspace, url string) {
	ctx, cancel := context.WithCancel(context.Background())
	m.ws = ws
	m.remote = &remoteState{
		client:      client,
		url:         url,
		ctx:         ctx,
		cancel:      cancel,
		events:      make(chan remoteEventMsg, 64),
		rows:        map[domain.SessionID]webapi.Row{},
		sessions:    map[domain.SessionID]webapi.Session{},
		snaps:       map[domain.SessionID]engine.Snapshot{},
		threads:     map[domain.SessionID][]webapi.Item{},
		sessApplied: map[domain.SessionID]uint64{},
	}
}

// CloseRemote stops the background SSE pump when an attached TUI exits.
func (m *Shell) CloseRemote() {
	if m.remote != nil && m.remote.cancel != nil {
		m.remote.cancel()
	}
}

// remoteStartStream starts the background SSE reconnect loop once.
func (m *Shell) remoteStartStream() tea.Cmd {
	if m.remote == nil {
		return nil
	}
	r := m.remote
	go runRemoteStreamLoop(r.ctx, r.client, r.lastEventID, r.events)
	return m.remoteListenCmd()
}

func runRemoteStreamLoop(ctx context.Context, client *webclient.Client, initialSince string, out chan<- remoteEventMsg) {
	since := initialSince
	backoff := 250 * time.Millisecond
	everConnected := false
	for {
		if ctx.Err() != nil {
			return
		}
		stream, err := client.Stream(ctx, since)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			select {
			case out <- remoteEventMsg{err: err}:
			case <-ctx.Done():
				return
			}
			select {
			case <-time.After(backoff):
			case <-ctx.Done():
				return
			}
			backoff = min(backoff*2, 5*time.Second)
			continue
		}
		reconnected := everConnected
		everConnected = true
		if reconnected {
			select {
			case out <- remoteEventMsg{reconnected: true}:
			case <-ctx.Done():
				_ = stream.Close()
				return
			}
		}
		// Close the stream promptly when ctx cancels so Next() unblocks.
		stop := context.AfterFunc(ctx, func() { _ = stream.Close() })
		sawEvent := false
		for {
			ev, nerr := stream.Next()
			if nerr != nil {
				stop()
				_ = stream.Close()
				if ctx.Err() != nil {
					return
				}
				if !errors.Is(nerr, io.EOF) {
					select {
					case out <- remoteEventMsg{err: nerr}:
					case <-ctx.Done():
						return
					}
				}
				if !sawEvent {
					select {
					case <-time.After(backoff):
					case <-ctx.Done():
						return
					}
					backoff = min(backoff*2, 5*time.Second)
				} else {
					select {
					case <-time.After(backoff):
					case <-ctx.Done():
						return
					}
				}
				break
			}
			sawEvent = true
			backoff = 250 * time.Millisecond
			if ev.ID != "" {
				since = ev.ID
			}
			select {
			case out <- remoteEventMsg{ev: ev}:
			case <-ctx.Done():
				stop()
				_ = stream.Close()
				return
			}
		}
	}
}

func (m *Shell) remoteListenCmd() tea.Cmd {
	if m.remote == nil {
		return nil
	}
	ch := m.remote.events
	ctx := m.remote.ctx
	return subscription(func() tea.Msg {
		select {
		case ev := <-ch:
			return ev
		case <-ctx.Done():
			return nil
		}
	})
}

func (m *Shell) remoteLoadWorkspaceCmd() tea.Cmd {
	if m.remote == nil {
		return nil
	}
	client := m.remote.client
	ctx := m.remote.ctx
	seq := m.remote.wsSeq.Add(1)
	return func() tea.Msg {
		ws, err := client.Workspace(ctx)
		return remoteWorkspaceMsg{seq: seq, ws: ws, err: err}
	}
}

func (m *Shell) remoteLoadFormCmd() tea.Cmd {
	if m.remote == nil {
		return nil
	}
	client := m.remote.client
	ctx := m.remote.ctx
	return func() tea.Msg {
		f, err := client.Form(ctx)
		return remoteFormMsg{form: f, err: err}
	}
}

func (m *Shell) remoteLoadSessionCmd(id domain.SessionID) tea.Cmd {
	if m.remote == nil || id == "" {
		return nil
	}
	client := m.remote.client
	ctx := m.remote.ctx
	seq := m.remote.sessSeq.Add(1)
	wantThread := false
	if r, ok := m.rowByID(id); ok && !r.F.IsFreeform() {
		wantThread = true
	}
	return func() tea.Msg {
		var (
			sess      webapi.Session
			sessErr   error
			livePtr   *webapi.Live
			threadPtr *webapi.Thread
			wg        sync.WaitGroup
		)
		wg.Add(2)
		go func() {
			defer wg.Done()
			sess, sessErr = client.Session(ctx, string(id))
		}()
		go func() {
			defer wg.Done()
			if lv, err := client.Live(ctx, string(id)); err == nil {
				livePtr = &lv
			}
		}()
		if wantThread {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if th, err := client.Thread(ctx, string(id), 0); err == nil {
					threadPtr = &th
				}
			}()
		}
		wg.Wait()
		if sessErr != nil {
			return remoteSessionMsg{seq: seq, id: id, err: sessErr}
		}
		// If the session turned out to be a retired workflow kind (not yet
		// known in m.rows before this fetch), load its folded thread items.
		if !wantThread && sess.Kind != "" && domain.Kind(sess.Kind) != domain.KindFreeform {
			if th, err := client.Thread(ctx, string(id), 0); err == nil {
				threadPtr = &th
			}
		}
		return remoteSessionMsg{seq: seq, id: id, sess: sess, thread: threadPtr, live: livePtr}
	}
}

func (m *Shell) remoteLoadLiveCmd(id domain.SessionID) tea.Cmd {
	if m.remote == nil || id == "" {
		return nil
	}
	client := m.remote.client
	ctx := m.remote.ctx
	return func() tea.Msg {
		lv, err := client.Live(ctx, string(id))
		return remoteLiveMsg{id: id, live: lv, err: err}
	}
}

func (m *Shell) remoteSyncFocusCmd() tea.Cmd {
	if m.remote == nil || m.remote.streamID == "" {
		return nil
	}
	var target domain.SessionID
	if !m.draftActive && m.sessionOpen {
		target = m.selectedID()
	}
	if m.remote.focusedID == target {
		return nil
	}
	m.remote.focusedID = target
	client := m.remote.client
	ctx := m.remote.ctx
	streamID := m.remote.streamID
	return func() tea.Msg {
		_ = client.Focus(ctx, streamID, string(target))
		return nil
	}
}

// updateRemote handles remote-mode messages; returns (cmd, true) if handled.
func (m *Shell) updateRemote(msg tea.Msg) (tea.Cmd, bool) {
	if m.remote == nil {
		return nil, false
	}
	switch msg := msg.(type) {
	case remoteWorkspaceMsg:
		if msg.err != nil {
			m.notice = noticeMsg{text: "gummi web: " + sanitize(msg.err.Error()), isErr: true}
			return nil, true
		}
		if msg.seq != 0 && msg.seq < m.remote.wsApplied {
			return nil, true
		}
		if msg.seq != 0 {
			m.remote.wsApplied = msg.seq
		}
		return m.applyRemoteWorkspace(msg.ws), true

	case remoteSessionMsg:
		if msg.err != nil {
			var apiErr *webclient.APIError
			if errors.As(msg.err, &apiErr) && apiErr.Status == 404 {
				return m.remoteLoadWorkspaceCmd(), true
			}
			m.notice = noticeMsg{text: sanitize(msg.err.Error()), isErr: true, id: msg.id}
			return nil, true
		}
		if m.remote.sessApplied == nil {
			m.remote.sessApplied = map[domain.SessionID]uint64{}
		}
		if msg.seq != 0 && msg.seq < m.remote.sessApplied[msg.id] {
			return nil, true
		}
		if msg.seq != 0 {
			m.remote.sessApplied[msg.id] = msg.seq
		}
		m.applyRemoteSession(msg.id, msg.sess, msg.thread, msg.live)
		return nil, true

	case remoteLiveMsg:
		if msg.err == nil {
			m.applyRemoteLive(msg.id, msg.live)
		}
		return nil, true

	case remoteFormMsg:
		if msg.err == nil {
			f := msg.form
			prevPrefill := m.envelopePrefill()
			m.envelope = f.Envelope
			sm := f.Models
			m.modelCatalog = &sm
			m.remote.defaultAgent = sm.Default
			if !m.draftEnvSet || (!m.remote.formLoaded && m.draftEnvelope == prevPrefill) {
				m.draftEnvelope = m.envelopePrefill()
			}
			m.remote.formLoaded = true
			// Refresh any open model or effort picker dialog.
			if mp, ok := m.Overlay.Top().(*modelPickerDialog); ok {
				mp.models = sm
			}
			if ep, ok := m.Overlay.Top().(*effortPickerDialog); ok {
				ep.models = sm
			}
		}
		return nil, true

	case remoteSwarmMsg:
		if msg.err != nil {
			if msg.open {
				m.notice = noticeMsg{text: sanitize(formatRemoteErr(msg.err)), isErr: true, id: msg.id}
			}
			return nil, true
		}
		if !msg.found {
			if msg.open {
				m.notice = noticeMsg{text: m.sessionName(msg.id) + ": no active swarm or teamwork", id: msg.id}
			}
			return nil, true
		}
		if sd, ok := m.Overlay.Top().(*swarmOverlayDialog); ok && sd.sessionID == msg.id {
			sd.updateSwarm(msg.swarm)
			return nil, true
		}
		if msg.open {
			m.Overlay.Push(newSwarmOverlayDialog(m, msg.swarm).setSession(msg.id))
		}
		return nil, true

	case remoteEventMsg:
		return tea.Batch(m.remoteListenCmd(), m.handleRemoteEvent(msg)), true

	case remoteRewoundMsg:
		if msg.err != nil {
			m.notice = noticeMsg{text: sanitize(msg.err.Error()), isErr: true, id: msg.id}
			return nil, true
		}
		if m.rewound == nil {
			m.rewound = map[domain.SessionID]string{}
		}
		m.rewound[msg.id] = msg.text
		if m.sessionOpen && m.selectedID() == msg.id {
			m.threadInput.SetValue(msg.text)
			m.threadInput.CursorEnd()
		}
		m.notice = noticeMsg{text: m.sessionName(msg.id) + ": rewound to before your last message — edit and send it, or alt+z to go further back. What it changed in the workspace stays.", id: msg.id}
		return m.remoteLoadLiveCmd(msg.id), true

	case remoteUnqueuedMsg:
		if msg.err != nil {
			m.notice = noticeMsg{text: sanitize(msg.err.Error()), isErr: true, id: msg.id}
			return nil, true
		}
		if m.sessionOpen && m.selectedID() == msg.id && strings.TrimSpace(m.threadInput.Value()) == "" {
			m.threadInput.SetValue(msg.text)
			m.threadInput.CursorEnd()
		}
		return m.remoteLoadLiveCmd(msg.id), true
	}
	return nil, false
}

func (m *Shell) applyRemoteWorkspace(ws webapi.Workspace) tea.Cmd {
	was := m.selectedID()
	m.name = ws.Name
	m.today = todaySpend{
		measured: true,
		credits:  ws.Today.Spent,
		week:     ws.Week.Spent,
		at:       m.now(),
		day:      m.now().Format(time.DateOnly),
	}
	m.remote.viewers = ws.Viewers
	if ws.EventID != "" && m.remote.lastEventID == "" {
		m.remote.lastEventID = ws.EventID
	}

	rows := make([]sessionRow, 0, len(ws.Rows))
	newRowMap := make(map[domain.SessionID]webapi.Row, len(ws.Rows))
	needed := make(map[domain.SessionID]bool)
	for _, wr := range ws.Rows {
		id := domain.SessionID(wr.ID)
		newRowMap[id] = wr
		sr := webRowToSessionRow(wr, m.remote.sessions[id])
		rows = append(rows, sr)
		if wr.Needs != nil {
			needed[id] = true
			kind := needsKindToAttn(wr.Needs.Kind)
			at := wr.ActiveAt
			if at.IsZero() {
				at = m.now()
			}
			prev, had := m.inbox.get(id)
			if !had || prev.Kind != kind || prev.Text != wr.Needs.Question {
				isNew := m.inbox.put(attnItem{Session: id, Kind: kind, Text: wr.Needs.Question, At: at})
				if isNew {
					m.alert(id, wr.Needs.Question)
				}
			}
		}
	}
	// Remove inbox items that are no longer waiting on the server.
	for _, it := range m.inbox.list() {
		if !needed[it.Session] {
			m.inbox.remove(it.Session)
		}
	}

	m.remote.rows = newRowMap
	m.rows = rows
	m.restoreSel(was)
	if m.startupCompact {
		m.startupCompact = false
		if len(m.rows) == 0 && !m.draftActive && !m.sessionOpen && !m.headless {
			m.OpenNewSession()
		}
	}

	var cmds []tea.Cmd
	if id := m.openOnLoad; id != "" {
		m.openOnLoad = ""
		if !m.headless {
			cmds = append(cmds, m.jumpToSession(id))
		}
	}
	m.syncActionFocus()
	// Ensure the currently open session has its details + live block loaded.
	if m.sessionOpen && !m.draftActive {
		if cur := m.selectedID(); cur != "" {
			if _, ok := m.remote.sessions[cur]; !ok {
				cmds = append(cmds, m.remoteLoadSessionCmd(cur))
			}
		}
	}
	cmds = append(cmds, m.remoteSyncFocusCmd())
	return tea.Batch(cmds...)
}

func (m *Shell) applyRemoteSession(id domain.SessionID, sess webapi.Session, th *webapi.Thread, lv *webapi.Live) {
	m.remote.sessions[id] = sess
	m.remote.rows[id] = sess.Row
	for i := range m.rows {
		if m.rows[i].F.ID == id {
			m.rows[i] = webRowToSessionRow(sess.Row, sess)
			break
		}
	}
	if th != nil {
		m.remote.threads[id] = th.Items
	}
	if lv != nil {
		m.applyRemoteLive(id, *lv)
	} else {
		// Still sync any pending ask onto the cached snapshot if one exists.
		if snap, ok := m.remote.snaps[id]; ok {
			snap.PendingAsk = webDecisionToAsk(sess.Decision)
			m.remote.snaps[id] = snap
		}
	}
}

func (m *Shell) applyRemoteLive(id domain.SessionID, lv webapi.Live) {
	var sessPtr *webapi.Session
	if s, ok := m.remote.sessions[id]; ok {
		sessPtr = &s
	}
	var f domain.Session
	if r, ok := m.rowByID(id); ok {
		f = r.F
	}
	snap := webLiveToSnapshot(f, lv, sessPtr)
	m.remote.snaps[id] = snap
	if lv.Freeform != nil && lv.Freeform.Sending == "" && m.turnSending[id] != "" {
		delete(m.turnSending, id)
	}
}

func (m *Shell) handleRemoteEvent(msg remoteEventMsg) tea.Cmd {
	if msg.err != nil {
		m.remote.connected = false
		m.remote.streamID = ""
		m.remote.focusedID = ""
		if !m.remote.lost {
			m.remote.lost = true
			m.notice = noticeMsg{text: "reconnecting to gummi web…", isErr: true}
		}
		return nil
	}
	if msg.reconnected {
		m.remote.lost = false
		m.notice = noticeMsg{text: "reconnected to gummi web"}
		var cmds []tea.Cmd
		cmds = append(cmds, m.remoteLoadWorkspaceCmd(), m.remoteLoadFormCmd())
		if m.sessionOpen && !m.draftActive {
			if cur := m.selectedID(); cur != "" {
				cmds = append(cmds, m.remoteLoadSessionCmd(cur))
			}
		}
		if cmd := m.refreshOpenSwarmOverlay(); cmd != nil {
			cmds = append(cmds, cmd)
		}
		return tea.Batch(cmds...)
	}
	ev := msg.ev
	if ev.ID != "" {
		m.remote.lastEventID = ev.ID
	}
	if ev.Hello != nil {
		m.remote.connected = true
		m.remote.lost = false
		m.remote.streamID = ev.Hello.Stream
		m.remote.focusedID = ""
		return m.remoteSyncFocusCmd()
	}
	if ev.Resync {
		var cmds []tea.Cmd
		cmds = append(cmds, m.remoteLoadWorkspaceCmd(), m.remoteLoadFormCmd())
		if m.sessionOpen && !m.draftActive {
			if cur := m.selectedID(); cur != "" {
				cmds = append(cmds, m.remoteLoadSessionCmd(cur))
			}
		}
		return tea.Batch(cmds...)
	}
	if ev.Change == nil {
		return nil
	}
	ch := *ev.Change
	switch ch.Kind {
	case webapi.ChangeWorkspace:
		cmds := []tea.Cmd{m.remoteLoadWorkspaceCmd()}
		if cmd := m.refreshOpenSwarmOverlay(); cmd != nil {
			cmds = append(cmds, cmd)
		}
		return tea.Batch(cmds...)
	case webapi.ChangeSession:
		id := domain.SessionID(ch.ID)
		if ch.Gone {
			delete(m.remote.rows, id)
			delete(m.remote.sessions, id)
			delete(m.remote.snaps, id)
			delete(m.remote.threads, id)
			return m.remoteLoadWorkspaceCmd()
		}
		if id != "" {
			var cmds []tea.Cmd
			if m.sessionOpen && !m.draftActive && m.selectedID() == id {
				cmds = append(cmds, m.remoteLoadSessionCmd(id))
			} else {
				// Evict stale cache for non-selected sessions rather than firing
				// unbounded background HTTP fetches for every session ever visited.
				delete(m.remote.sessions, id)
				delete(m.remote.snaps, id)
				delete(m.remote.threads, id)
			}
			if cmd := m.refreshOpenSwarmOverlay(); cmd != nil {
				cmds = append(cmds, cmd)
			}
			return tea.Batch(cmds...)
		}
	case webapi.ChangeLive:
		id := domain.SessionID(ch.ID)
		if id == "" {
			return nil
		}
		if ch.Live != nil {
			m.applyRemoteLive(id, *ch.Live)
			return nil
		}
		if m.sessionOpen && !m.draftActive && m.selectedID() == id {
			return m.remoteLoadLiveCmd(id)
		}
	case webapi.ChangeToast:
		id := domain.SessionID(ch.ID)
		if ch.Text != "" && !m.crossSessionOpen(id) {
			m.notice = noticeMsg{text: sanitize(ch.Text), isErr: ch.Err, id: id}
		}
	case webapi.ChangeViewers:
		m.remote.viewers = ch.Viewers
	}
	return nil
}

// --- View-model conversions ---

func webRowToSessionRow(wr webapi.Row, sess webapi.Session) sessionRow {
	id := domain.SessionID(wr.ID)
	kind := domain.Kind(wr.Kind)
	if kind == "" {
		kind = domain.KindFreeform
	}
	stage := domain.StageOpen
	if wr.Status == webapi.StatusDone {
		stage = domain.StageDone
	}
	num := parseSessionNum(wr.ID)
	f := domain.Session{
		ID:        id,
		Num:       num,
		Kind:      kind,
		Title:     wr.Title,
		Stage:     stage,
		Budget:    domain.Budget{Envelope: wr.Envelope},
		Spend:     domain.Spend{Credits: wr.Spend, BookedCreditEquivalent: true},
		CreatedAt: sess.Started,
		UpdatedAt: wr.ActiveAt,
	}
	if sess.Model != nil {
		f.SessionBackend = sess.Model.Backend
		f.SessionModel = sess.Model.Model
		f.SessionEffort = sess.Model.Effort
	}
	sr := sessionRow{
		F:                f,
		DispatchedBy:     domain.SessionID(wr.DispatchedBy),
		Dispatched:       wr.Dispatched,
		MayStartSessions: wr.MayStartSessions,
		Orchestrates:     wr.Orchestrates,
		LastReply:        wr.Line,
		LastAt:           wr.ActiveAt,
	}
	if stage == domain.StageDone {
		sr.ClosedAt = wr.ActiveAt
	}
	if wr.Schedule != nil {
		sr.Schedule = &domain.Schedule{
			Cron:    wr.Schedule.Cadence,
			NextRun: wr.Schedule.Next,
			Enabled: !wr.Schedule.Next.IsZero(),
		}
	}
	return sr
}

func parseSessionNum(id string) int {
	if _, tail, ok := strings.Cut(id, "-"); ok {
		if n, err := strconv.Atoi(tail); err == nil {
			return n
		}
	}
	return 0
}

func needsKindToAttn(k webapi.NeedsKind) attnKind {
	switch k {
	case webapi.NeedsFailure:
		return attnFailure
	case webapi.NeedsBudget:
		return attnBudget
	default:
		return attnQuestion
	}
}

func webDecisionToAsk(d *webapi.Decision) *engine.Ask {
	if d == nil || d.Kind != webapi.DecisionAsk {
		return nil
	}
	ask := &engine.Ask{
		CallID:     d.Ref,
		DecisionID: d.Ref,
		Question:   d.Question,
		MultiPick:  d.Multi,
	}
	for _, o := range d.Options {
		if o.Chat {
			continue
		}
		ask.Options = append(ask.Options, engine.AskOption{
			Label:  o.Label,
			Detail: o.Detail,
		})
	}
	return ask
}

func webLiveToSnapshot(f domain.Session, lv webapi.Live, sess *webapi.Session) engine.Snapshot {
	snap := engine.Snapshot{
		Session:     f,
		Interactive: true,
		Busy:        lv.Busy,
	}
	if sess != nil {
		snap.PendingAsk = webDecisionToAsk(sess.Decision)
		if sess.Model != nil {
			snap.AgentName = sess.Model.Backend
			snap.Model = sess.Model.Model
		}
	}
	conv := lv.Freeform
	if conv == nil {
		return snap
	}
	snap.Role = agent.Role(conv.Role)
	snap.Busy = conv.Busy
	snap.Auditing = conv.Verb == engine.ObjectiveAuditing || (conv.Objective != nil && conv.Objective.Auditing)
	if snap.Auditing && conv.Verb == engine.ObjectiveAuditing {
		snap.Busy = false
	}
	snap.SpentCredits = conv.Spent
	snap.LastTurn = conv.LastTurn
	if conv.Model != "" {
		snap.Model = conv.Model
	}
	if conv.Context != nil {
		snap.Context = agent.Context{Tokens: conv.Context.Tokens, Limit: conv.Context.Limit}
	}
	snap.Queued = append([]string(nil), conv.Queued...)
	snap.Watches = append([]string(nil), conv.Watches...)
	if conv.Err != "" {
		snap.Err = errors.New(conv.Err)
	}
	if conv.Objective != nil {
		snap.Objective = &domain.Objective{
			Text:  conv.Objective.Text,
			Check: conv.Objective.Check,
			State: domain.ObjectiveState(conv.Objective.State),
			Turns: conv.Objective.Turns,
			Note:  conv.Objective.Note,
		}
	}
	for _, t := range conv.Turns {
		snap.Transcript = append(snap.Transcript, webTurnToMessage(t, snap.Role))
	}
	if conv.Tool != nil {
		snap.Transcript = append(snap.Transcript, webToolToMessage(*conv.Tool, time.Time{}))
	}
	if conv.Streaming != "" {
		snap.Transcript = append(snap.Transcript, engine.Message{
			Author:    engine.AuthorAssistant,
			Content:   conv.Streaming,
			Streaming: true,
			Role:      snap.Role,
		})
	}
	return snap
}

func webTurnToMessage(t webapi.Turn, defaultRole agent.Role) engine.Message {
	switch t.Author {
	case "you":
		msg := engine.Message{
			Author:  engine.AuthorUser,
			By:      t.By,
			Content: t.Text,
			At:      t.Time,
		}
		for _, a := range t.Attachments {
			msg.Images = append(msg.Images, engine.AttachmentRef{
				ID: a.ID, Name: a.Name, MediaType: a.MediaType, Size: a.Size,
			})
		}
		return msg
	case "tool":
		if t.Tool != nil {
			return webToolToMessage(*t.Tool, t.Time)
		}
		return engine.Message{Author: engine.AuthorTool, Content: t.Text, At: t.Time}
	case "thinking":
		return engine.Message{Author: engine.AuthorThinking, Content: t.Text, At: t.Time}
	case "gummi":
		return engine.Message{Author: engine.AuthorSystem, Content: t.Text, At: t.Time}
	default:
		role := agent.Role(t.Author)
		if role == "" {
			role = defaultRole
		}
		return engine.Message{
			Author:  engine.AuthorAssistant,
			Content: t.Text,
			At:      t.Time,
			Role:    role,
		}
	}
}

func webToolToMessage(tc webapi.ToolCall, at time.Time) engine.Message {
	status := engine.ToolPending
	switch tc.Status {
	case "ok":
		status = engine.ToolOK
	case "fail":
		status = engine.ToolFail
	}
	content := tc.Tool
	if tc.Detail != "" {
		if content != "" {
			content += " " + tc.Detail
		} else {
			content = tc.Detail
		}
	}
	if content == "" {
		content = tc.Label
	}
	var doneAt time.Time
	if tc.Ms > 0 && !at.IsZero() {
		doneAt = at.Add(time.Duration(tc.Ms) * time.Millisecond)
	}
	return engine.Message{
		Author:     engine.AuthorTool,
		Content:    content,
		Tool:       tc.Tool,
		Detail:     tc.Detail,
		ToolInput:  tc.Input,
		ToolStatus: status,
		ToolOutput: tc.Output,
		Parent:     tc.Parent,
		At:         at,
		DoneAt:     doneAt,
	}
}

func webFleetToReport(fl webapi.Fleet) *fleetrun.Report {
	rep := &fleetrun.Report{
		Window:    fleetrun.Window{From: fl.From, To: fl.To},
		Credits:   fl.Credits,
		Estimated: fl.Estimated,
		Tokens: fleetrun.Tokens{
			Input:  fl.Tokens.Input,
			Cached: fl.Tokens.Cached,
			Output: fl.Tokens.Output,
		},
		Agent:     time.Duration(fl.AgentMs) * time.Millisecond,
		OnYou:     time.Duration(fl.OnYouMs) * time.Millisecond,
		Idle:      time.Duration(fl.IdleMs) * time.Millisecond,
		Elapsed:   time.Duration(fl.ElapsedMs) * time.Millisecond,
		Running:   fl.Running,
		PeakLanes: fl.PeakLanes,
		AllTime: fleetrun.AllTime{
			Sessions: fl.AllTimeSessions,
			Credits:  fl.AllTimeCredits,
		},
	}
	if !fl.From.IsZero() && !fl.To.IsZero() {
		rep.RateSpan = fl.To.Sub(fl.From)
	}
	for _, b := range fl.ByModel {
		rep.ByModel = append(rep.ByModel, sessionrun.Bucket{Name: b.Name, Credits: b.Credits})
	}
	for _, d := range fl.ByDay {
		t, _ := time.Parse(time.DateOnly, d.Date)
		rep.ByDay = append(rep.ByDay, fleetrun.Day{Date: t, Credits: d.Credits, Top: d.Top})
	}
	for _, ln := range fl.Lanes {
		rep.Lanes = append(rep.Lanes, fleetrun.Lane{
			ID:           domain.SessionID(ln.ID),
			Title:        ln.Title,
			Kind:         domain.Kind(ln.Kind),
			Ending:       domain.Ending(ln.Ending),
			Model:        ln.Model,
			Credits:      ln.Credits,
			Running:      ln.Running,
			OpenWaitFrom: ln.OpenWaitFrom,
			ClosedAt:     ln.ClosedAt,
			Tokens: fleetrun.Tokens{
				Input:  ln.Tokens.Input,
				Cached: ln.Tokens.Cached,
				Output: ln.Tokens.Output,
			},
		})
	}
	return rep
}

// --- Remote read helpers used by Shell's rendering methods ---

func (m *Shell) remoteRowBusy(id domain.SessionID) bool {
	if m.remote == nil {
		return false
	}
	if snap, ok := m.remote.snaps[id]; ok {
		return snap.Busy || snap.Auditing
	}
	if wr, ok := m.remote.rows[id]; ok {
		return wr.Status == webapi.StatusRunning || wr.Running != nil
	}
	return false
}

func (m *Shell) remoteRowBusyWord(id domain.SessionID) string {
	if m.remote == nil {
		return ""
	}
	if snap, ok := m.remote.snaps[id]; ok && snap.Auditing && !snap.Busy {
		return engine.ObjectiveAuditing
	}
	if wr, ok := m.remote.rows[id]; ok && wr.Running != nil && wr.Running.Verb != "" {
		return wr.Running.Verb
	}
	return "working"
}

func (m *Shell) remoteRowWatching(id domain.SessionID) bool {
	if m.remote == nil {
		return false
	}
	if wr, ok := m.remote.rows[id]; ok {
		return wr.Status == webapi.StatusWatching
	}
	return false
}

func (m *Shell) remoteRowTeam(id domain.SessionID) (summary, kind string, ok bool) {
	if m.remote == nil {
		return "", "", false
	}
	if wr, exists := m.remote.rows[id]; exists && wr.Team != "" {
		return wr.Team, wr.TeamKind, true
	}
	return "", "", false
}

func (m *Shell) remoteSessionSnap(id domain.SessionID) (engine.Snapshot, bool) {
	if m.remote == nil {
		return engine.Snapshot{}, false
	}
	snap, ok := m.remote.snaps[id]
	return snap, ok
}

func (m *Shell) remoteDecision(id domain.SessionID) *webapi.Decision {
	if m.remote == nil {
		return nil
	}
	if sess, ok := m.remote.sessions[id]; ok {
		return sess.Decision
	}
	return nil
}

func (m *Shell) remoteAgainstToken(id domain.SessionID) string {
	if d := m.remoteDecision(id); d != nil {
		return d.Against.Token
	}
	return ""
}

// --- Remote write commands ---

func formatRemoteErr(err error) string {
	var apiErr *webclient.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.Body.Error {
		case webapi.ConflictAnswered:
			msg := "already answered"
			if apiErr.Body.By != "" {
				msg += " by " + apiErr.Body.By
			}
			if apiErr.Body.Receipt != "" {
				msg += ": " + apiErr.Body.Receipt
			}
			return msg
		case webapi.ConflictMoved:
			if apiErr.Body.Text != "" {
				return apiErr.Body.Text
			}
			return "the session moved since you read it"
		}
		return apiErr.Error()
	}
	return err.Error()
}

func (m *Shell) remoteCreateSession(res formResult, open bool) tea.Cmd {
	client := m.remote.client
	ctx := m.remote.ctx
	req := webapi.CreateSessionRequest{
		Kind:        string(domain.KindFreeform),
		Description: res.Desc,
		Name:        res.Name,
		Envelope:    res.Envelope,
		Backend:     res.SessionBackend,
		Model:       res.SessionModel,
		Effort:      res.SessionEffort,
	}
	return func() tea.Msg {
		sess, err := client.CreateSession(ctx, req)
		if err != nil {
			return noticeMsg{text: sanitize(formatRemoteErr(err)), isErr: true}
		}
		sr := webRowToSessionRow(sess.Row, sess)
		return sessionCreatedMsg{f: sr.F, opening: res.Desc, open: open}
	}
}

func (m *Shell) remoteSendLine(f domain.Session, text string, images []engine.AttachmentRef) tea.Cmd {
	m.threadInput.Reset()
	if m.turnSending == nil {
		m.turnSending = map[domain.SessionID]string{}
	}
	m.turnSending[f.ID] = text
	client := m.remote.client
	ctx := m.remote.ctx
	id := f.ID
	against := m.remoteAgainstToken(id)
	var attachments []string
	for _, im := range images {
		attachments = append(attachments, im.ID)
	}
	return func() tea.Msg {
		_, err := client.Send(ctx, string(id), webapi.SendRequest{
			Text:        text,
			Against:     against,
			Attachments: attachments,
		})
		if err != nil {
			var apiErr *webclient.APIError
			if errors.As(err, &apiErr) && apiErr.Body.Error == webapi.ConflictBusy && apiErr.Body.Text != "" {
				return noticeMsg{text: "agent is busy — line returned to composer", restore: apiErr.Body.Text, id: id}
			}
			return turnSentMsg{id: id, err: errors.New(formatRemoteErr(err))}
		}
		return turnSentMsg{id: id}
	}
}

func (m *Shell) remoteAnswerAsk(id domain.SessionID, optionID, words string) tea.Cmd {
	d := m.remoteDecision(id)
	if d == nil {
		trimmed := strings.TrimSpace(words)
		if trimmed == "" {
			return func() tea.Msg {
				return noticeMsg{text: "the question is no longer open — refreshing", isErr: true, id: id, reload: true}
			}
		}
		return m.remoteSendLine(domain.Session{ID: id, Kind: domain.KindFreeform}, trimmed, nil)
	}
	client := m.remote.client
	ctx := m.remote.ctx
	req := webapi.AnswerRequest{
		Ref:     d.Ref,
		Option:  optionID,
		Words:   words,
		Against: d.Against.Token,
	}
	return func() tea.Msg {
		_, err := client.Answer(ctx, string(id), req)
		if err != nil {
			return noticeMsg{text: sanitize(formatRemoteErr(err)), isErr: true, id: id, reload: true}
		}
		return noticeMsg{clearInbox: id, reload: true}
	}
}

func (m *Shell) remoteSettleCmd(id domain.SessionID) tea.Cmd {
	name := m.sessionName(id)
	return m.remoteRunAction(id, "settle", webapi.ActionRequest{}, name+": left as it is — your next line starts a fresh turn")
}

func (m *Shell) remoteLoadSwarmCmd(id domain.SessionID, open bool) tea.Cmd {
	if m.remote == nil || id == "" {
		return nil
	}
	client := m.remote.client
	ctx := m.remote.ctx
	return func() tea.Msg {
		sw, err := client.Swarm(ctx, string(id))
		if err != nil {
			var apiErr *webclient.APIError
			if errors.As(err, &apiErr) && apiErr.Status == 404 {
				return remoteSwarmMsg{id: id, open: open, found: false}
			}
			return remoteSwarmMsg{id: id, open: open, err: err}
		}
		return remoteSwarmMsg{id: id, swarm: sw, open: open, found: true}
	}
}

func (m *Shell) remoteRunAction(id domain.SessionID, action string, req webapi.ActionRequest, successText string) tea.Cmd {
	client := m.remote.client
	ctx := m.remote.ctx
	if req.Against == "" {
		req.Against = m.remoteAgainstToken(id)
	}
	return func() tea.Msg {
		cur := req
		for range 3 {
			_, err := client.Action(ctx, string(id), action, cur)
			if err == nil {
				return noticeMsg{text: successText, id: id, clearInbox: id, reload: true}
			}
			var apiErr *webclient.APIError
			if errors.As(err, &apiErr) && apiErr.IsQuestion() && apiErr.Body.Error == webapi.ConflictConfirm && apiErr.Body.Confirm != "" {
				if cur.Confirm != "" {
					cur.Confirm += " " + apiErr.Body.Confirm
				} else {
					cur.Confirm = apiErr.Body.Confirm
				}
				continue
			}
			return noticeMsg{text: sanitize(formatRemoteErr(err)), isErr: true, id: id, reload: true}
		}
		return noticeMsg{text: "too many confirmation prompts", isErr: true, id: id}
	}
}

func (m *Shell) remoteRewind(id domain.SessionID) tea.Cmd {
	client := m.remote.client
	ctx := m.remote.ctx
	return func() tea.Msg {
		res, err := client.Rewind(ctx, string(id), 1)
		return remoteRewoundMsg{id: id, text: res.Text, err: err}
	}
}

func (m *Shell) remoteUnqueue(id domain.SessionID, idx int) tea.Cmd {
	client := m.remote.client
	ctx := m.remote.ctx
	return func() tea.Msg {
		res, err := client.Unqueue(ctx, string(id), idx)
		return remoteUnqueuedMsg{id: id, text: res.Text, err: err}
	}
}

func (m *Shell) remoteFetchSpendReportCmd(preset int) tea.Cmd {
	p := clamp(preset, 0, len(wsWindows)-1)
	dur := wsWindows[p]
	now := m.now()
	var from time.Time
	if dur > 0 {
		from = now.Add(-dur)
	}
	client := m.remote.client
	ctx := m.remote.ctx
	return func() tea.Msg {
		fl, err := client.Fleet(ctx, from, now)
		if err != nil {
			return spendReportMsg{preset: p, err: err}
		}
		return spendReportMsg{preset: p, report: webFleetToReport(fl)}
	}
}
