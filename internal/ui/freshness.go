package ui

import (
	"context"
	"reflect"
	"strconv"
	"sync/atomic"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/webapi"
)

// This file keeps the workspace's in-memory rows, and what a web page was
// last told about them, from drifting behind the store and the
// repository.
//
// The rows are a snapshot (loadRows), reloaded on a handful of engine
// events. That left three kinds of write nobody reloaded for:
//
//   - this process's own store writes made off the event path: the
//     verified stamp a workspace-driven verify pass makes, the spend a scribe
//     pass books, a goal's done-when results, a check baseline. The
//     foreign probe's data_version only moves for OTHER connections, so a
//     workspace could say "verify failed" over a store that said verified
//     until it restarted;
//   - two loads racing: a load started before a write can land after one
//     started after it, and put the old row back;
//   - what a page shows that no row holds: a session's busy word, its
//     session's state, its re-entry chip — each of which moved on a
//     message the change hook did not map, so an open page kept a spinner
//     for a run that had ended, or never saw the chip a slow read raised.

// freshness is the Shell's bookkeeping for the above. rowsSeq is touched
// from row-load commands; everything else belongs to the Update goroutine.
type freshness struct {
	// rowsSeq numbers row loads as they start; applied is the newest load
	// the rows came from.
	rowsSeq atomic.Uint64
	applied uint64

	// changes is the store's own-write counter (Store.Changes) as it
	// stood when the applied load began.
	changes int64

	// seen is each session's row as a page was last told about it: a reload
	// that changes none tells no page anything.
	seen map[domain.SessionID]sessionRow
	// live is each session's liveKey as last reported.
	live map[domain.SessionID]string
}

func newFreshness() *freshness { return &freshness{} }

// fresh returns the Shell's freshness state, making it on first use (a
// scaffold that builds a Shell by hand has none).
func (m *Shell) freshState() *freshness {
	if m.fresh == nil {
		m.fresh = newFreshness()
	}
	return m.fresh
}

// nextRowsSeq numbers a row load as it starts. Called from the load's own
// command, so it touches only the atomic counter; a Shell without the
// state (a hand-built scaffold) numbers nothing, and its loads are never
// judged stale.
func (m *Shell) nextRowsSeq() uint64 {
	if m.fresh == nil {
		return 0
	}
	return m.fresh.rowsSeq.Add(1)
}

// staleRows reports a row load older than the one the rows already came
// from, and records the load it accepts. Two loads can be out at once —
// one a turn started, one a write asked for — and whichever returns last
// used to win, so a load begun before a verified stamp could land after
// the one begun after it and put "verify failed" back.
func (m *Shell) staleRows(msg rowsMsg) bool {
	if msg.seq == 0 || m.fresh == nil {
		return false
	}
	if msg.seq < m.fresh.applied {
		return true
	}
	m.fresh.applied, m.fresh.changes = msg.seq, msg.changes
	return false
}

// emitRowChanges tells the pages what a row load moved: a session change for
// every session whose row differs from the last one reported, and one workspace
// change when anything did. A reload that found the workspace as it was says
// nothing — the probe reloads every couple of seconds while a run books
// spend, and a page refetching an unchanged workspace each time is noise.
func (m *Shell) emitRowChanges(msg rowsMsg) {
	if msg.err != nil || (msg.seq != 0 && m.fresh != nil && msg.seq != m.fresh.applied) {
		// a failed load moved nothing, and a stale one was dropped
		return
	}
	fs := m.freshState()
	moved := false
	next := make(map[domain.SessionID]sessionRow, len(msg.rows))
	var sessions []string
	for _, r := range msg.rows {
		next[r.F.ID] = r
		if old, ok := fs.seen[r.F.ID]; !ok || !reflect.DeepEqual(old, r) {
			sessions = append(sessions, string(r.F.ID))
		}
	}
	if len(next) != len(fs.seen) || len(sessions) > 0 {
		moved = true
	}
	// a session that left the workspace is said to be gone rather than moved: a
	// page that has it open has nothing to refetch, and asking would only
	// be answered 404
	var gone []string
	for id := range fs.seen {
		if _, ok := next[id]; !ok {
			gone = append(gone, string(id))
		}
	}
	fs.seen = next
	if !moved {
		return
	}
	m.EmitChange(webapi.Change{Kind: webapi.ChangeWorkspace})
	for _, id := range sessions {
		m.EmitChange(webapi.Change{Kind: webapi.ChangeSession, ID: id})
	}
	for _, id := range gone {
		m.EmitChange(webapi.Change{Kind: webapi.ChangeSession, ID: id, Gone: true})
	}
}

// liveKey is what a session's page shows that its row does not hold, reduced
// to a comparable string: whether it is busy and at what, its session's
// state, a pause asked for. Cheap — no
// transcript copy — because it is taken for every session after every
// message a page could care about.
func (m *Shell) liveKey(r sessionRow) string {
	id := r.F.ID
	b := make([]byte, 0, 48)
	flag := func(on bool) {
		if on {
			b = append(b, '1')
		} else {
			b = append(b, '0')
		}
	}
	flag(m.consultSending[id] != "")
	if m.engine != nil {
		if ff := m.engine.Freeform(id); ff != nil {
			b = append(b, 'f')
			flag(ff.Busy())
		}
	}
	if c := m.consultFor(id); c != nil {
		// a consult answer lands in the log as it settles: the thread
		// has a new turn to draw, and the live block one fewer
		snap := c.Snapshot()
		b = append(b, 'c')
		flag(snap.Busy)
		b = strconv.AppendInt(b, int64(len(snap.Transcript)), 10)
	}
	return string(b)
}

// syncWebLive reports every session whose liveKey moved since it was last
// reported: its live block, its head (the decision a busy session withholds,
// a chip) and the workspace row's running word all read what moved. It runs
// after every message the Shell handles and every web request, so no
// message has to be on a list for its effect to reach a page — the gap
// that left a spinner on a page for a check that had finished, and a
// re-entry chip raised after its request returned on no page at all.
func (m *Shell) syncWebLive() {
	if m.changeHook == nil {
		return
	}
	fs := m.freshState()
	if fs.live == nil {
		fs.live = map[domain.SessionID]string{}
	}
	workspace := false
	for _, r := range m.rows {
		k := m.liveKey(r)
		if was, ok := fs.live[r.F.ID]; ok && was == k {
			continue
		}
		fs.live[r.F.ID] = k
		workspace = true
		id := string(r.F.ID)
		m.EmitChange(webapi.Change{Kind: webapi.ChangeSession, ID: id})
		m.EmitChange(webapi.Change{Kind: webapi.ChangeLive, ID: id})
	}
	if workspace {
		m.EmitChange(webapi.Change{Kind: webapi.ChangeWorkspace})
	}
}

// toastDetached says on every open page what the status bar said while a
// detached intent's flow went on: the request that started it has
// answered already, so its outcome can no longer carry the sentence (a
// read that took longer than the request waited, ending in "can't go on
// yet — …"). A notice message reports itself (emitChanges); this is for
// the notice a handler set in passing. A verify result reports itself the
// same way (emitChanges), whoever ran it.
func (m *Shell) toastDetached(inner tea.Msg, before noticeMsg) {
	switch inner.(type) {
	case noticeMsg:
		return
	}
	if m.notice == before || m.notice.text == "" {
		return
	}
	m.EmitChange(webapi.Change{Kind: webapi.ChangeToast, ID: string(m.notice.id), Text: m.notice.text, Err: m.notice.isErr})
}

// applyStoreChanges takes the probe's own-write counter and reports
// whether this process wrote to the store after the rows were read —
// which is a row reload, paced by the probe's interval however many
// writes a run makes in between. The rows carry the counter as it stood
// when their load began (rowsMsg.changes), so a write an event-driven
// reload already picked up asks for nothing more.
func (m *Shell) applyStoreChanges(changes int64) bool {
	if changes == 0 || m.fresh == nil || m.fresh.applied == 0 {
		// unreadable, or no load has landed yet: the first one reads
		// whatever the store holds
		return false
	}
	return changes > m.fresh.changes
}

// storeInterval paces the workspace's probe of the store for writes no
// event reports: another process's commits and this process's own writes
// off the event path.
const storeInterval = 2 * time.Second

// storeTickMsg fires the next probe.
type storeTickMsg struct{}

// storeMsg carries a probe's result.
type storeMsg struct {
	// storeVersion is the store's data_version at the probe (0 when it
	// could not be read): a change means another process committed.
	storeVersion int64
	// changes is the store's own-write counter at the probe (0 when it
	// could not be read): a change means this process wrote.
	changes int64
}

func storeTick() tea.Cmd {
	return subscription(tea.Tick(storeInterval, func(time.Time) tea.Msg { return storeTickMsg{} }))
}

// probeStore reads the store's two counters. The read runs as a command,
// off the update loop.
func (m *Shell) probeStore() tea.Cmd {
	store := m.store
	return func() tea.Msg {
		var version, changes int64
		if store != nil {
			version, _ = store.DataVersion(context.Background())
			changes, _ = store.Changes(context.Background())
		}
		return storeMsg{storeVersion: version, changes: changes}
	}
}

// applyStoreMsg is the probe's result, applied: a row reload when anything
// under the workspace moved — another process's commit, or this process's
// own writes.
func (m *Shell) applyStoreMsg(msg storeMsg) tea.Cmd {
	if moved := msg.storeVersion != 0 && m.storeVersion != 0 && msg.storeVersion != m.storeVersion; msg.storeVersion != 0 && (moved || m.storeVersion == 0) {
		m.storeVersion = msg.storeVersion
		if moved {
			// another process committed — a session minted from the CLI,
			// a run beside the workspace that stopped at a gate: read the
			// rows and the open decisions again, so neither face shows
			// the workspace as it stood before
			return tea.Batch(m.loadRows, m.refetchOpenDecisions)
		}
	}
	if m.applyStoreChanges(msg.changes) {
		// this process's own writes move the store without any event
		// saying so; reload so the workspace is current.
		return m.loadRows
	}
	return nil
}
