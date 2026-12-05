package ui

import (
	"context"
	"fmt"
	"os"

	tea "charm.land/bubbletea/v2"

	"github.com/morphis/gummi/internal/cardmint"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/rmtree"
	"github.com/morphis/gummi/internal/state"
)

// featureRow is one board entry: the stored feature plus the bits of
// derived filesystem state the board displays.
type featureRow struct {
	F domain.Feature
	// DispatchedBy is the agent that started the session, empty for one
	// no agent started; Dispatched counts an agent's open sessions, and
	// MayStartSessions is an agent's standing allowance to start them
	// (DESIGN §29).
	DispatchedBy     domain.FeatureID
	Dispatched       int
	MayStartSessions bool
	History          []state.TransitionRecord
	StageSpend       []state.StageSpend // per-stage/model spend rollup (forward-only)
	// Foreign is the live session another gummi process is running on this
	// card (a headless run/resume, a second board), resolved at load from
	// the card's live file. The board cannot drive a card someone else
	// owns, so the row badges it and the card actions withhold everything
	// that would fight the other process — it can still be watched.
	Foreign      state.ForeignDrive
	DrivenAbroad bool
	// Events is the card's event log (state.CardEvent, card_events table),
	// populated for the SELECTED card only, lazily, once the card page
	// opens or the selection changes on it (Shell.loadCardEvents). Every
	// other row's Events is nil — loading every card's log on each board
	// refresh would be unbounded IO, which is exactly what the row
	// snapshot above exists to avoid.
	Events []state.CardEvent
}

// watchOnly reports whether this board may watch the card but not steer
// it, because another gummi process is already driving it (DrivenAbroad).
// Every place that withholds a verb, a key, a decision or the composer
// asks this; watchDriver names who to defer to when saying so.
func (r featureRow) watchOnly() bool { return r.DrivenAbroad }

// watchDriver names the driver watchOnly is deferring to, for the one
// sentence each refusal owes the reader. Empty when the row is this
// board's to drive.
func (r featureRow) watchDriver() string {
	if r.DrivenAbroad {
		return fmt.Sprintf("pid %d", r.Foreign.PID)
	}
	return ""
}

// rowsMsg delivers a fresh load of the board content.
type rowsMsg struct {
	rows []featureRow
	// children are an old database's hidden child cards (a workflow
	// step's, a crew's), which are no row of the board.
	children map[domain.FeatureID]domain.Feature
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
// leaves it false so it never triggers a board reload.
type noticeMsg struct {
	text   string
	isErr  bool
	reload bool
	// id names the feature an error notice is about, so clearTransientNotice
	// can scope its keep-on-error exemption to "still on that feature's
	// surface" instead of keeping it for the rest of the process. Only
	// meaningful when isErr is set; a non-error notice is always transient
	// regardless of id.
	id domain.FeatureID
	// clearInbox, when non-empty, names a feature whose needs-attention
	// entry is removed on receipt of this notice — the outcome-driven
	// counterpart to pre-dispatch removal (see the key handler). It is
	// set only on the success returns of the board actions; error and
	// gate-blocked returns leave it empty so the attention item survives
	// until the thing is actually attended to.
	clearInbox domain.FeatureID
	// reseedInbox, with clearInbox, reads that card's open decisions back
	// once the item is gone. An answer settles its own question and
	// nothing else: a stop that stood behind the question — a budget
	// stop raised while it was up — is still the card's, and the one item
	// the queue keeps per card was the only place the board held it.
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
	ctx := context.Background()
	seq := m.nextRowsSeq()
	changes, _ := m.store.Changes(ctx)
	feats, err := m.store.ListFeatures(ctx)
	if err != nil {
		return rowsMsg{err: err}
	}
	dispatches, err := m.store.DispatchesByCard(ctx)
	if err != nil {
		dispatches = nil // the badges are a nicety; a failed read draws none
	}
	openChildren := map[domain.FeatureID]int{}
	for _, f := range feats {
		if d, ok := dispatches[f.ID]; ok && f.Stage != domain.StageDone {
			openChildren[d.Agent]++
		}
	}
	starters, err := m.store.SessionStarters(ctx)
	if err != nil {
		starters = nil // the menu's label is all it feeds; a failed read says off
	}
	rows := make([]featureRow, 0, len(feats))
	children := map[domain.FeatureID]domain.Feature{}
	for _, f := range feats {
		// an old database's workflow step and crew cards are never on the
		// board; their spend is their session's
		if f.IsChild() {
			children[f.ID] = f
			continue
		}
		// goals are retired: a legacy goal card is not on the board
		if f.Kind == domain.KindGoal {
			continue
		}
		row := featureRow{F: f, Dispatched: openChildren[f.ID], MayStartSessions: starters[f.ID]}
		if d, ok := dispatches[f.ID]; ok {
			row.DispatchedBy = d.Agent
		}
		if hist, err := m.store.History(ctx, f.ID); err == nil {
			row.History = hist
		}
		if bd, err := m.store.StageBreakdown(ctx, f.ID); err == nil {
			row.StageSpend = bd
		}
		row.Foreign, row.DrivenAbroad = state.ForeignDriver(m.ws, f.ID)
		rows = append(rows, row)
	}
	return rowsMsg{rows: rows, children: children, seq: seq, changes: changes}
}

// formResult is what the new-card dialog hands the shell: everything a
// mint needs. The description's first line is the card's title, and the
// whole of it is the session's opening turn.
type formResult struct {
	Desc string
	// Name is the title the person gave the session before it started,
	// "" for the one its description's first line gives.
	Name        string
	Envelope    *int   // nil = the shell's default envelope
	ExternalRef string // an imported issue
	// SessionBackend and SessionModel are the agent and model a freeform
	// card's session runs on when the person picked them (DESIGN §19.8);
	// both empty is the workspace's default. Only the web face's session
	// draft sets them today.
	SessionBackend string
	SessionModel   string
}

// cardCreatedMsg is createCard's success: the shell reloads rows.
type cardCreatedMsg struct {
	f domain.Feature
	// opening is the text a freeform card was created with, verbatim: its
	// session's first turn (FreeformSession.KickoffWith), which the card
	// itself only keeps as a line-sized title and one-liner.
	opening string
	// open asks the shell to land on the new card once the reload that
	// puts it on the board arrives (shell.go's openOnLoad). Set by the
	// follow-up, which is minted from the page of the card it came out
	// of: the reader typed what is wrong with finished work, and the
	// card holding that sentence is the one they are now on. A card
	// created from the board's own form leaves it false — the form was
	// opened from the board and answers back to it.
	open bool
}

// createCard mints a session through cardmint.Mint — the same recipe
// `gummi run` uses.
func (m *Shell) createCard(res formResult) tea.Cmd {
	return func() tea.Msg {
		ctx := context.Background()
		env := m.envelope
		if res.Envelope != nil {
			env = *res.Envelope
		}
		f, err := cardmint.Mint(ctx, m.store, m.ws, cardmint.Input{
			Description: res.Desc, Title: res.Name, Envelope: env,
			ExternalRef:    res.ExternalRef,
			SessionBackend: res.SessionBackend, SessionModel: res.SessionModel,
		})
		if err != nil {
			return noticeMsg{text: sanitize(err.Error()), isErr: true}
		}
		return cardCreatedMsg{f: f, opening: res.Desc}
	}
}

// duplicateFeature mints a fresh card from an existing one: the same
// title, one-liner and envelope, and nothing else — no spend, no record
// of work, no external ref (re-ingest dedupe resolves items by ref, which
// must stay unambiguous). The original stays untouched.
func (m *Shell) duplicateFeature(id domain.FeatureID) tea.Cmd {
	name := m.cardName(id)
	return func() tea.Msg {
		ctx := context.Background()
		src, err := m.store.GetFeature(ctx, id)
		if err != nil {
			return noticeMsg{text: err.Error(), isErr: true}
		}
		if !src.IsFreeform() {
			return noticeMsg{text: name + " is a retired workflow card — it is not copied", isErr: true}
		}
		num, err := m.store.MintFeatureNum(ctx, m.ws.SeqFile())
		if err != nil {
			return noticeMsg{text: err.Error(), isErr: true}
		}
		newID, err := domain.NewID(src.Kind, num)
		if err != nil {
			return noticeMsg{text: err.Error(), isErr: true}
		}
		now := m.now()
		f := domain.Feature{
			ID: newID, Num: num, Kind: src.Kind, Title: src.Title, OneLiner: src.OneLiner,
			Slug: src.Slug, Stage: domain.StageOpen,
			Budget:    domain.Budget{Envelope: src.Budget.Envelope},
			CreatedAt: now, UpdatedAt: now,
		}
		if err := m.store.CreateFeature(ctx, &f); err != nil {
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
func (m *Shell) dropSession(id domain.FeatureID) {
	if m.engine != nil {
		m.engine.Drop(id)
		// A session holds its card lock for as long as the conversation
		// lives, so the moment the card ends — closed or deleted — is the
		// moment to close it: Close stops the backend and drops the lock.
		if ff := m.engine.Freeform(id); ff != nil {
			_ = ff.Close()
		}
	}
	if m.inbox != nil {
		m.inbox.remove(id)
	}
}

// deleteFeature removes a card's record and the workspace files keyed to it.
func (m *Shell) deleteFeature(id domain.FeatureID) tea.Cmd {
	return m.cardLocked(id, func() tea.Msg {
		ctx := context.Background()
		f, err := m.store.GetFeature(ctx, id)
		if err != nil {
			return noticeMsg{text: err.Error(), isErr: true}
		}
		if err := m.deleteCard(ctx, &f); err != nil {
			return noticeMsg{text: sanitize(err.Error()), isErr: true}
		}
		return noticeMsg{text: fmt.Sprintf("%s deleted", f.Name()), reload: true}
	})
}

// deleteCard takes one card out of the store, with the workspace files
// keyed to it. What it left in the workspace stays.
func (m *Shell) deleteCard(ctx context.Context, f *domain.Feature) error {
	if err := m.store.DeleteFeature(ctx, f.ID); err != nil {
		return err
	}
	// a retired card's artifact is a workspace file keyed to the record —
	// it goes with it (best effort: an orphan is only clutter).
	//
	// Through ArtifactFile, never a bare join: a session has no artifact,
	// and joining its empty path onto the root made this line
	// os.RemoveAll(workspace) — it deleted the repository.
	if artifact, ok := f.ArtifactFile(m.ws.Root); ok {
		_ = os.RemoveAll(artifact)
	}
	// the live-stream mirror is keyed to the record too; without this
	// a deleted card's last session would linger as a watchable file
	// (harmless — its owner is gone — but clutter all the same).
	_ = os.Remove(m.ws.LiveFile(f.ID))
	// the card's scratch-files dir is keyed to the record the same way.
	// Best effort: an orphan is only clutter. Through rmtree: an agent's
	// build can leave a read-only Go module cache in it.
	_ = rmtree.RemoveAll(m.ws.ScratchFilesDir(f.ID))
	m.dropSession(f.ID)
	return nil
}

// confirmClose asks before closing a session: it ends at done, and what
// it left in the workspace stays (engine.CloseSession). Saying so is
// the person's to do; nothing else ends a session.
func (m *Shell) confirmClose(f domain.Feature) tea.Cmd {
	if !f.IsFreeform() || f.Stage == domain.StageDone {
		m.notice = noticeMsg{text: f.Name() + " is not an open session", isErr: true}
		return nil
	}
	detail := "ends it; nothing in the workspace is removed"
	m.Overlay.Push(&confirmDialog{
		card:         f.ID,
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
func (m *Shell) closeSession(id domain.FeatureID) tea.Cmd {
	if m.engine == nil {
		m.notice = noticeMsg{text: "no agent backend is wired, so nothing can be closed", isErr: true}
		return nil
	}
	actor := m.humanActor()
	return m.cardLocked(id, func() tea.Msg {
		f, err := m.engine.CloseSession(context.Background(), id, actor)
		if err != nil {
			return noticeMsg{text: sanitize(err.Error()), isErr: true, id: id}
		}
		return noticeMsg{text: f.Name() + " closed", reload: true}
	})
}
