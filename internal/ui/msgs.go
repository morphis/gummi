package ui

import (
	"context"
	"fmt"
	"os"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/rmtree"
	"github.com/morphis/gummi/internal/sessionmint"
	"github.com/morphis/gummi/internal/state"
	"github.com/morphis/gummi/internal/threadfold"
	"github.com/morphis/gummi/internal/webapi"
)

// featureRow is one workspace entry: the stored feature plus the bits of
// derived filesystem state the workspace displays.
type sessionRow struct {
	F domain.Session
	// DispatchedBy is the agent that started the session, empty for one
	// no agent started; Dispatched counts an agent's open sessions, and
	// MayStartSessions is an agent's standing allowance to start them
	// (DESIGN §29), on by default; Orchestrates is whether it has started
	// any, open or closed — what makes a session an agent on the rail.
	DispatchedBy     domain.SessionID
	Dispatched       int
	MayStartSessions bool
	Orchestrates     bool
	// TeamChild is true for a teamwork's Project Orchestrator and its roster
	// members: they remain openable from the Teamwork pane's Members tab,
	// while staying hidden from the main session rail unless they need the
	// person.
	TeamChild bool
	// TeamMembers holds the active children of a teamwork Sentinel's team,
	// used to roll team liveness up onto Sentinel's rail row without IO.
	TeamMembers []state.TeamworkChild
	// ClosedAt is when a closed session was closed (Store.ClosedAt); zero
	// on an open one, or one the record cannot date.
	ClosedAt time.Time
	// LastReply is the first line of the agent's last reply and LastAt when
	// the conversation was last written, off the stored conversation.
	LastReply string
	LastAt    time.Time
	// Schedule is the schedule that runs into this session, nil when none.
	Schedule   *domain.Schedule
	StageSpend []state.StageSpend // per-stage/model spend rollup (forward-only)
	// Events is the session's event log (state.SessionEvent, card_events table),
	// populated for the SELECTED session only, lazily, once the session page
	// opens or the selection changes on it (Shell.loadSessionEvents). Every
	// other row's Events is nil — loading every session's log on each workspace
	// refresh would be unbounded IO, which is exactly what the row
	// snapshot above exists to avoid.
	Events []state.SessionEvent
}

// rowsMsg delivers a fresh load of the workspace content.
type rowsMsg struct {
	rows []sessionRow
	// children are an old database's hidden child sessions (a workflow
	// step's, a crew's), which are no row of the workspace.
	children map[domain.SessionID]domain.Session
	err      error
	// seq numbers the load by when it started (Shell.nextRowsSeq), so a
	// load that returns after a newer one is dropped rather than applied
	// over it. 0 is never judged stale.
	seq uint64
	// changes is the store's own-write counter as the load began: the
	// rows hold every write up to it (freshness.go).
	changes int64
}

// noticeMsg surfaces a transient outcome (success or failure) in the
// status bar. reload is set only by a command that mutated row-rendered
// state (membership, stage, worktree/branch, envelope/budget, gate-blocker
// counts); a routine status notice (queued, paused, a non-mutating error)
// leaves it false so it never triggers a workspace reload.
type noticeMsg struct {
	text   string
	isErr  bool
	reload bool
	// id names the feature an error notice is about, so clearTransientNotice
	// can scope its keep-on-error exemption to "still on that feature's
	// surface" instead of keeping it for the rest of the process. Only
	// meaningful when isErr is set; a non-error notice is always transient
	// regardless of id.
	id domain.SessionID
	// clearInbox, when non-empty, names a feature whose needs-attention
	// entry is removed on receipt of this notice — the outcome-driven
	// counterpart to pre-dispatch removal (see the key handler). It is
	// set only on the success returns of the workspace actions; error and
	// gate-blocked returns leave it empty so the attention item survives
	// until the thing is actually attended to.
	clearInbox domain.SessionID
	// reseedInbox, with clearInbox, reads that session's open decisions back
	// once the item is gone. An answer settles its own question and
	// nothing else: a stop that stood behind the question — a budget
	// stop raised while it was up — is still the session's, and the one item
	// the queue keeps per session was the only place the workspace held it.
	reseedInbox bool
	// restore, when non-empty, is a composer line that was never
	// delivered and belongs back in the input. A refused turn (the
	// backend was still streaming the previous one) must not cost the
	// user their sentence: the composer clears optimistically when the
	// line is handed off, so the one path that can fail after that hands
	// it back here.
	restore string
	// web is the notice as the web face shows it, when text names a
	// terminal key the page has no such key for ("x resolves one"): the
	// same sentence with the act named instead. Empty means text reads the
	// same on both faces (webText).
	web string
}

// webText is the notice in the words the web face shows.
func (n noticeMsg) webText() string {
	if n.web != "" {
		return n.web
	}
	return n.text
}

// loadRows reads all features and their histories.
func (m *Shell) loadRows() tea.Msg {
	if m.remote != nil {
		return m.remoteLoadWorkspaceCmd()()
	}
	ctx := context.Background()
	seq := m.nextRowsSeq()
	changes, _ := m.store.Changes(ctx)
	feats, err := m.store.ListSessions(ctx)
	if err != nil {
		return rowsMsg{err: err}
	}
	dispatches, err := m.store.DispatchesBySession(ctx)
	if err != nil {
		dispatches = nil // the badges are a nicety; a failed read draws none
	}
	teamBySentinel, err := m.store.TeamworkChildrenBySentinel(ctx)
	if err != nil {
		teamBySentinel = nil
	}
	teamChildren := map[domain.SessionID]bool{}
	for _, kids := range teamBySentinel {
		for _, k := range kids {
			teamChildren[k.Session] = true
		}
	}
	// every session that has started a non-teamwork child, open or closed
	orchestrators := map[domain.SessionID]bool{}
	for id, d := range dispatches {
		if teamChildren[id] {
			continue
		}
		orchestrators[d.Agent] = true
	}
	openChildren := map[domain.SessionID]int{}
	for _, f := range feats {
		if teamChildren[f.ID] {
			continue
		}
		if d, ok := dispatches[f.ID]; ok && f.Stage != domain.StageDone {
			openChildren[d.Agent]++
		}
	}
	starters, err := m.store.SessionStarters(ctx)
	if err != nil {
		starters = nil // the menu's label is all it feeds; a failed read says off
	}
	rows := make([]sessionRow, 0, len(feats))
	last, err := m.store.LastTurns(ctx)
	if err != nil {
		last = nil // the rail's second line is all it feeds
	}
	scheduled := map[domain.SessionID]*domain.Schedule{}
	if all, err := m.store.ListSchedules(ctx); err == nil {
		for i := range all {
			for _, id := range []domain.SessionID{all[i].LastSession, all[i].Target} {
				if id != "" {
					scheduled[id] = &all[i]
				}
			}
		}
	}
	closedAt, err := m.store.AllClosedAt(ctx)
	if err != nil {
		closedAt = nil
	}
	breakdowns, err := m.store.AllStageBreakdowns(ctx)
	if err != nil {
		breakdowns = nil
	}
	children := map[domain.SessionID]domain.Session{}
	for _, f := range feats {
		// an old database's workflow step and crew sessions are never on the
		// workspace; their spend is their session's. A dispatched child
		// (session_start, swarm member, teamwork orchestrator) stays on the
		// workspace, nested under its parent (workspacenest.go) and openable
		// on its own page.
		if f.IsChild() && dispatches[f.ID].Agent == "" {
			children[f.ID] = f
			continue
		}
		// goals are retired: a legacy goal session is not on the workspace
		if f.Kind == domain.KindGoal {
			continue
		}
		row := sessionRow{F: f, Dispatched: openChildren[f.ID], MayStartSessions: starters[f.ID], Orchestrates: orchestrators[f.ID], TeamChild: teamChildren[f.ID], TeamMembers: teamBySentinel[f.ID]}
		row.LastAt, row.Schedule = last[f.ID].At, scheduled[f.ID]
		row.LastReply = threadfold.FirstLine(last[f.ID].Reply)
		if d, ok := dispatches[f.ID]; ok {
			row.DispatchedBy = d.Agent
		}
		if f.Stage == domain.StageDone {
			row.ClosedAt = closedAt[f.ID]
		}
		row.StageSpend = breakdowns[f.ID]
		rows = append(rows, row)
	}
	return rowsMsg{rows: rows, children: children, seq: seq, changes: changes}
}

// formResult is what the new-session dialog hands the shell: everything a
// mint needs. The description's first line is the session's title, and the
// whole of it is the session's opening turn.
type formResult struct {
	Desc string
	// Name is the title the person gave the session before it started,
	// "" for the one its description's first line gives.
	Name        string
	Envelope    *int   // nil = the shell's default envelope
	ExternalRef string // an imported issue
	// SessionBackend and SessionModel are the agent and model a freeform
	// session's conversation runs on when the person picked them (DESIGN §19.8);
	// both empty is the workspace's default. Only the web face's session
	// draft sets them today.
	SessionBackend string
	SessionModel   string
	SessionEffort  string
}

// sessionCreatedMsg is createSession's success: the shell reloads rows.
type sessionCreatedMsg struct {
	f domain.Session
	// opening is the text a freeform session was created with, verbatim: its
	// session's first turn (FreeformSession.KickoffWith), which the session
	// itself only keeps as a line-sized title and one-liner.
	opening string
	// open asks the shell to land on the new session once the reload that
	// puts it on the workspace arrives (shell.go's openOnLoad). Set by the
	// follow-up, which is minted from the page of the session it came out
	// of: the reader typed what is wrong with finished work, and the
	// session holding that sentence is the one they are now on. A session
	// created from the workspace's own form leaves it false — the form was
	// opened from the workspace and answers back to it.
	open bool
}

// createSession mints a session through sessionmint.Mint — the same recipe
// `gummi run` uses.
func (m *Shell) createSession(res formResult) tea.Cmd {
	if m.remote != nil {
		return m.remoteCreateSession(res, true)
	}
	return func() tea.Msg {
		ctx := context.Background()
		env := m.envelope
		if res.Envelope != nil {
			env = *res.Envelope
		}
		backend, model := res.SessionBackend, res.SessionModel
		if backend == "" && model == "" && sessionmint.OpeningCommand(res.Desc) == "swarm" {
			backend, model = m.swarmOrchestrator()
		}
		f, err := sessionmint.Mint(ctx, m.store, m.ws, sessionmint.Input{
			Description: res.Desc, Title: res.Name, Envelope: env,
			ExternalRef:    res.ExternalRef,
			SessionBackend: backend, SessionModel: model, SessionEffort: res.SessionEffort,
		})
		if err != nil {
			return noticeMsg{text: sanitize(err.Error()), isErr: true}
		}
		return sessionCreatedMsg{f: f, opening: res.Desc}
	}
}

// duplicateFeature mints a fresh session from an existing one: the same
// title, one-liner and envelope, and nothing else — no spend, no record
// of work, no external ref (re-ingest dedupe resolves items by ref, which
// must stay unambiguous). The original stays untouched.
func (m *Shell) duplicateSession(id domain.SessionID) tea.Cmd {
	name := m.sessionName(id)
	if m.remote != nil {
		return m.remoteRunAction(id, "duplicate", webapi.ActionRequest{}, "fresh copy of "+name+" created")
	}
	return func() tea.Msg {
		ctx := context.Background()
		src, err := m.store.GetSession(ctx, id)
		if err != nil {
			return noticeMsg{text: err.Error(), isErr: true}
		}
		if !src.IsFreeform() {
			return noticeMsg{text: name + " is a retired workflow session — it is not copied", isErr: true}
		}
		num, err := m.store.MintSessionNum(ctx, m.ws.SeqFile())
		if err != nil {
			return noticeMsg{text: err.Error(), isErr: true}
		}
		newID, err := domain.NewID(src.Kind, num)
		if err != nil {
			return noticeMsg{text: err.Error(), isErr: true}
		}
		now := m.now()
		f := domain.Session{
			ID: newID, Num: num, Kind: src.Kind, Title: src.Title, OneLiner: src.OneLiner,
			Slug: src.Slug, Stage: domain.StageOpen,
			Budget:    domain.Budget{Envelope: src.Budget.Envelope},
			CreatedAt: now, UpdatedAt: now,
		}
		if err := m.store.CreateSession(ctx, &f); err != nil {
			return noticeMsg{text: err.Error(), isErr: true}
		}
		return noticeMsg{text: fmt.Sprintf("%s created — fresh copy of %s", newID.Ref(), name), reload: true}
	}
}

// humanActor is who a hand-driven act is recorded as: the person a web
// intent carries (state.PersonActor), or the terminal's "user". It is read
// on the Update goroutine, when the act is set up — a command that runs
// later captures it rather than asking again.
func (m *Shell) humanActor() string {
	if m.intent != nil && m.intent.in.actor != "" {
		return m.intent.in.actor
	}
	if m.webActor != "" {
		return m.webActor
	}
	return state.ActorUser
}

// dropSession ends and forgets a feature's engine session and clears
// any needs-attention item for it.
func (m *Shell) dropSession(id domain.SessionID) {
	if m.engine != nil {
		m.engine.Drop(id)
		// A session holds its session lock for as long as the conversation
		// lives, so the moment the session ends — closed or deleted — is the
		// moment to close it: Close stops the backend and drops the lock.
		if ff := m.engine.Freeform(id); ff != nil {
			_ = ff.Close()
		}
	}
	if m.inbox != nil {
		m.inbox.remove(id)
	}
}

// deleteFeature removes a session's record and the workspace files keyed to it.
func (m *Shell) deleteSession(id domain.SessionID) tea.Cmd {
	if m.remote != nil {
		return m.remoteRunAction(id, "delete", webapi.ActionRequest{}, m.sessionName(id)+" deleted")
	}
	return m.sessionLocked(id, func() tea.Msg {
		ctx := context.Background()
		f, err := m.store.GetSession(ctx, id)
		if err != nil {
			return noticeMsg{text: err.Error(), isErr: true}
		}
		if err := m.removeSession(ctx, &f); err != nil {
			return noticeMsg{text: sanitize(err.Error()), isErr: true}
		}
		return noticeMsg{text: fmt.Sprintf("%s deleted", f.Name()), reload: true}
	})
}

// deleteSession takes one session out of the store, with the workspace files
// keyed to it. What it left in the workspace stays.
func (m *Shell) removeSession(ctx context.Context, f *domain.Session) error {
	if err := m.store.DeleteSession(ctx, f.ID); err != nil {
		return err
	}
	// a retired session's artifact is a workspace file keyed to the record —
	// it goes with it (best effort: an orphan is only clutter).
	//
	// Through ArtifactFile, never a bare join: a session has no artifact,
	// and joining its empty path onto the root made this line
	// os.RemoveAll(workspace) — it deleted the repository.
	if artifact, ok := f.ArtifactFile(m.ws.Root); ok {
		_ = os.RemoveAll(artifact)
	}
	// the session's scratch-files dir is keyed to the record the same way.
	// Best effort: an orphan is only clutter. Through rmtree: an agent's
	// build can leave a read-only Go module cache in it.
	_ = rmtree.RemoveAll(m.ws.ScratchFilesDir(f.ID))
	m.dropSession(f.ID)
	return nil
}

// confirmClose asks before closing a session: it ends at done, and what
// it left in the workspace stays (engine.CloseSession). Saying so is
// the person's to do; nothing else ends a session.
func (m *Shell) confirmClose(f domain.Session) tea.Cmd {
	if !f.IsFreeform() || f.Stage == domain.StageDone {
		m.notice = noticeMsg{text: f.Name() + " is not an open session", isErr: true}
		return nil
	}
	detail := "ends it; nothing in the workspace is removed"
	m.Overlay.Push(&confirmDialog{
		session:      f.ID,
		id:           "confirm-close",
		cancelLabel:  "Keep open",
		confirmLabel: "Close",
		question:     "close " + f.Name() + "?",
		detail:       detail,
		onConfirm:    func() tea.Cmd { return m.closeSession(f.ID) },
	})
	return nil
}

// closeSession closes a session on the person's word.
func (m *Shell) closeSession(id domain.SessionID) tea.Cmd {
	if m.remote != nil {
		return m.remoteRunAction(id, "close", webapi.ActionRequest{}, m.sessionName(id)+" closed")
	}
	if m.engine == nil {
		m.notice = noticeMsg{text: "no agent backend is wired, so nothing can be closed", isErr: true}
		return nil
	}
	actor := m.humanActor()
	return m.sessionLocked(id, func() tea.Msg {
		f, err := m.engine.CloseSession(context.Background(), id, actor)
		if err != nil {
			return noticeMsg{text: sanitize(err.Error()), isErr: true, id: id}
		}
		return noticeMsg{text: f.Name() + " closed", reload: true}
	})
}
