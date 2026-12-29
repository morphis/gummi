package ui

import (
	"context"

	tea "charm.land/bubbletea/v2"

	"github.com/morphis/gummi/internal/domain"
)

// This file joins the two action surfaces to the workspace's key handler.
// Both a session action and a command carry the workspace key they stand for,
// so invoking one is workspaceKey(key) — the guards each case already
// carries (a research session refusing a merge, a session with no worktree
// refusing a diff) run exactly once, in one place, whichever surface
// the user came through.

// cardActions builds the selected session's action list, positioned at the
// stored cursor. It is rebuilt on every use rather than cached: the
// workspace reloads rows often, and a cached list would keep offering
// actions for a stage the session has already left.
func (m *Shell) sessionActions() *sessionActionList {
	r, ok := m.selected()
	if !ok {
		return newSessionActionList(nil)
	}
	l := newSessionActionList(sessionActionsFor(m.nextInputFor(r), r))
	l.expanded = m.actionsExpanded
	if n := l.Len(); n > 0 {
		l.cursor = clamp(m.actionCursor, 0, n-1)
	}
	return l
}

// blurActions hands the arrow keys back to the sessions and refolds the
// list. The fold exists so the pane stays short while you are reading
// it, so an expansion is scoped to the visit that asked for it.
func (m *Shell) blurActions() {
	m.actionFocused = false
	m.actionsExpanded = false
}

// moveAction steps the action cursor, clamping through the live list so
// a shrunk list (an action that stopped applying) can't strand it past
// the end.
func (m *Shell) moveAction(delta int) {
	l := m.sessionActions()
	l.Move(delta)
	m.actionCursor = l.cursor
}

// syncActionFocus returns focus to the sessions and rewinds the action
// cursor whenever the selected session changed. It keys off the session's
// identity rather than the selection index, because a workspace reload can
// move the selection onto a different session with no keypress at all —
// and a cursor left on "delete" then belongs to the wrong session.
func (m *Shell) syncActionFocus() {
	var id domain.SessionID
	if r, ok := m.selected(); ok {
		id = r.F.ID
	}
	if id == m.actionSession {
		return
	}
	m.actionSession = id
	m.actionCursor = 0
	m.blurActions()
}

// sessionCommandNames gives a session action its slash-command aliases
// (used by websession.go).
var sessionCommandNames = map[string]string{
	"pause":  "park pause stop",
	"close":  "close end done",
	"newbug": "bug followup",
}

// confirmDuplicate raises the duplicate confirm.
func (m *Shell) confirmDuplicate() tea.Cmd {
	r, ok := m.selected()
	if !ok {
		return nil
	}
	f := r.F
	m.Overlay.Push(&confirmDialog{
		session:      f.ID,
		id:           "confirm-duplicate",
		cancelLabel:  "Cancel",
		confirmLabel: "Duplicate",
		question:     "duplicate " + f.Name() + "?",
		detail:       f.Title + " — a fresh session with the same title and budget; this session stays",
		onConfirm:    func() tea.Cmd { return m.duplicateSession(f.ID) },
	})
	return nil
}

// runSessionAction performs one entry from the session's action list. A keyed
// action goes through workspaceVerb so it hits the same guarded case body as
// its accelerator; a keyless one (duplicate, gate, and the fold row) is
// handled here, since there is no key to route it by.
func (m *Shell) runSessionAction(a sessionAction) tea.Cmd {
	if a.key != "" {
		return m.workspaceVerb(a.key)
	}
	switch a.id {
	case expandID:
		// the cursor stays on the fold row, so enter toggles in place and
		// the newly revealed actions start one ↓ away.
		m.actionsExpanded = !m.actionsExpanded
		return nil
	case "topup":
		// A budget stop offers exactly two rows — this one and "stop
		// here" — so an id this switch does not know is not a missing
		// convenience, it is the session page having no way forward at all
		// (round 3 §1.1: enter on the only forward row did nothing, twice,
		// with no notice). The row is keyless by construction
		// (nextsteps.go's attnBudget arm), so the a.key shortcut above
		// cannot catch it either; runCommand carries the same case for the
		// space menu, and both route to the one act (shell.go's
		// topUpBudget) the inbox's u performs.
		if r, ok := m.selected(); ok {
			return m.topUpBudget(r.F.ID)
		}
	case "duplicate":
		return m.confirmDuplicate()
	case "wait":
		// the row a held gate leads with (nextsteps.go's waitOnDeps, the
		// stack's "lands after"): nothing to do but wait, and it says what
		// for rather than answering with silence. A message rather than a
		// write to m.notice: the web face hears a notice only as one
		// (bridge.go's emitChanges), and from the page this row is an
		// answer that would otherwise read as having done something.
		if r, ok := m.selected(); ok {
			n := noticeMsg{text: r.F.Name() + ": " + a.label + " — " + a.why, id: r.F.ID}
			return func() tea.Msg { return n }
		}
		return nil
	case "settle":
		// "stop here" on a failed session (nextsteps.go's failure arm):
		// the turn already stopped, so what stops is the session asking for
		// you. Record a pause so the durable DecisionKindFailure stays settled
		// across restarts and refreshes.
		if r, ok := m.selected(); ok {
			if m.remote != nil {
				return m.remoteSettleCmd(r.F.ID)
			}
			m.inbox.remove(r.F.ID)
			m.notice = noticeMsg{text: r.F.Name() + ": left as it is — your next line starts a fresh turn", id: r.F.ID}
			if m.store != nil {
				store, id, stage, actor, at := m.store, r.F.ID, r.F.Stage, m.humanActor(), m.now()
				return func() tea.Msg {
					_ = store.AppendPause(context.Background(), id, stage, actor, at)
					return nil
				}
			}
		}
		return nil
	case "newbug":
		// keyless by construction (closedActions), so the a.key shortcut
		// above cannot catch it — the same shape topup has.
		if r, ok := m.selected(); ok {
			return m.openBugFromSession(r)
		}
	case "model":
		return m.openModelPicker()
	case "effort":
		return m.openEffortPicker()
	case "objective":
		m.threadInput.SetValue("/objective ")
		m.threadInput.CursorEnd()
		m.focusThreadInput()
		return nil
	case "rename":
		if r, ok := m.selected(); ok {
			m.threadInput.SetValue("/rename " + r.F.Title)
			m.threadInput.CursorEnd()
			m.focusThreadInput()
		}
		return nil
	case "heartbeat":
		m.notice = noticeMsg{text: "configure heartbeats in gummi web"}
		return nil
	case allowSessionsID:
		if r, ok := m.selected(); ok {
			return m.toggleSessionStarter(r.F)
		}
	}
	return nil
}
