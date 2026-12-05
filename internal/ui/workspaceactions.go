package ui

import (
	"strings"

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

// globalCommands is the space menu's contents: the workspace-level actions
// that belong to no particular session, plus — when a session page is open —
// that same session's own action inventory (sessionactions.go), via
// sessionCommands below.
//
// On the plain workspace dashboard the session actions stay left out: they are
// already on screen in the dashboard's list there, so repeating them
// would only make the menu longer without making anything more
// reachable. The session's thread page is a different surface — nothing of
// the inventory is visible there until ↑ opens it as a modal
// (openSessionActions), which "/" cannot reach — so that is where this menu
// and the inventory actually diverge, and merging them is what makes
// "/park", "/diff" and "/envelope" alike find something instead of "no
// commands match" (verbs already short-circuit the menu entirely before
// this ever runs — see submitThreadInput's routeVerb — so this merge is
// only what carries the words verbs.go never covered: envelope,
// duplicate, delete, dependencies, gate, and the rest of the inventory).
//
// A command's id is the workspace key it stands for, so onRun is workspaceKey
// itself and there is no second mapping to drift — except the handful of
// session actions with no key of their own (sessionCommands' doc has why).
func (m *Shell) globalCommands() []command {
	attached := m.attached()
	cmds := []command{
		{id: "n", name: "new", label: "New session — a coding agent in the workspace", key: "n", available: attached},
		{id: "i", name: "inbox", label: "Open the needs-you inbox", key: "i", available: attached},
		{id: "L", name: "schedules", label: "Schedules and heartbeats", key: "L", available: attached},
		{id: "E", name: "skills", label: "Skill pack and its curator", key: "E", available: attached},
		{id: "settings", name: "settings", label: "Settings — name this gummi instance, its default agent and model", key: "", available: true},
		{id: "?", name: "keys", label: "Show the keys for this surface", key: helpKeyFor(m.sessionOpen), available: true},
		{id: "restart", name: "restart", label: "Restart gummi — start the same binary again", key: "", available: m.restart != nil},
		{id: "q", name: "quit", label: "Quit gummi", key: "q", available: true},
	}
	if m.sessionOpen {
		cmds = append(cmds, m.sessionCommands(cmds)...)
	}
	return cmds
}

// sessionCommands converts the selected session's action inventory — the exact
// list ↑ opens as a modal (sessionActionsFor) — into command-menu entries.
// sessionActionsFor already filters to what is valid for this session right
// now, so every entry is available.
//
// A keyed action reuses its own key as the command id, the same "id is
// the workspace key" contract globalCommands' entries carry, so runCommand
// needs no new dispatch for it — it lands on the identical workspaceVerb case
// its accelerator does. An entry whose key already belongs to a global
// command (only "i", the inbox, both ways) is skipped rather than shown
// twice for one keystroke. The few genuinely keyless actions (envelope's
// gate toggle, duplicate) keep their own id, since there is no key to
// borrow — runCommand answers those two by id, the same functions
// runSessionAction already calls for them, so there is still exactly one
// place each performs its action.
// cardCommandNames gives a session action the words a reader types for it
// after a "/" on the SESSION page. It is the inverse of threadinput.go's
// verbActionIDs, and it exists for the same reason: a verb the answer
// set is not currently offering degrades to the "/" menu pre-filtered by
// the word, so the word has to find the row. A label alone cannot be
// trusted to — several of them adapt to session state ("hand to autopilot"
// / "stop autopilot"), and one of the two wordings would always miss.
//
// These land in command.alias, not command.name: name is the word a
// command answers to in the command menu's own vocabulary, and a session's
// actions must not shadow one of the workspace-root globals by word.
var sessionCommandNames = map[string]string{
	"pause":  "park pause stop",
	"close":  "close end done",
	"newbug": "bug followup",
	"ask":    "ask",
}

func (m *Shell) sessionCommands(existing []command) []command {
	r, ok := m.selected()
	if !ok {
		return nil
	}
	taken := make(map[string]bool, len(existing))
	for _, c := range existing {
		if c.key != "" {
			taken[c.key] = true
		}
	}
	all := sessionActionsFor(m.nextInputFor(r), r)
	var out []command
	for _, a := range all {
		id := a.id
		if a.key != "" {
			if taken[a.key] {
				continue
			}
			id = a.key
		}
		out = append(out, command{id: id, alias: sessionCommandNames[a.id], label: a.label, key: a.key, available: true})
	}
	// a freeform session also offers the repository's own command files;
	// choosing one starts the line, since most of them take arguments
	if r.F.IsFreeform() && m.engine != nil {
		if ff := m.engine.Freeform(r.F.ID); ff != nil {
			for _, c := range ff.Commands() {
				label := "/" + c.Name
				if c.Description != "" {
					label += " — " + c.Description
				}
				out = append(out, command{id: "project-command:" + c.Name, alias: c.Name, label: label, available: true})
			}
		}
	}
	return out
}

// helpKeyFor names the key that actually opens the help table on the
// surface the reader is looking at.
//
// The session page's composer owns every printable key, so ? types a "?"
// there and the chord is alt+/ — which the session table's own last row says
// ("alt+/  this table — ? types here rather than opening help"). The menu
// row advertised ? regardless, so on the one surface where help is hardest
// to find, the only thing pointing at it named a key that does nothing,
// and the right key was documented exclusively inside the table you needed
// it to reach (round 3 §2.3).
func helpKeyFor(sessionOpen bool) string {
	if sessionOpen {
		return "alt+/"
	}
	return "?"
}

// runCommand is the space menu's invoke path. q and ? are answered by
// handleKey above the attached check, so they never reach workspaceKey and
// have to be routed here explicitly. duplicate and gate are sessionCommands'
// two keyless entries (sessionCommands' doc has why) and route to the same
// functions runSessionAction calls for them, rather than a second copy of
// that dispatch. Everything else is a workspace key.
func (m *Shell) runCommand(id string) tea.Cmd {
	if name, ok := strings.CutPrefix(id, "project-command:"); ok {
		m.threadInput.SetValue("/" + name + " ")
		m.threadInput.CursorEnd()
		return nil
	}
	switch id {
	case "q":
		return m.quitCmd()
	case "restart":
		if m.restart == nil {
			return nil
		}
		m.restart()
		return tea.Quit
	case "?":
		m.Overlay.Push(m.helpOverlay())
		return nil
	case "settings":
		m.openSettings()
		return nil
	case "topup":
		// the same act the inbox's u performs, reached from the stop
		// itself: raise the budget and let the stage pick up where it
		// stopped (shell.go's topUpBudget).
		if r, ok := m.selected(); ok {
			return m.topUpBudget(r.F.ID)
		}
	case "duplicate":
		return m.confirmDuplicate()
	case "newbug":
		if r, ok := m.selected(); ok {
			return m.openBugFromSession(r)
		}
		return nil
	case "model":
		return m.openSessionModelPicker()
	}
	return m.workspaceVerb(id)
}

// confirmDuplicate raises the duplicate confirm. Duplicating used to sit
// on the workspace's `y`, which is also "yes" in the confirm dialog `y`
// itself raises — one letter, two meanings, one keystroke apart. It has
// no accelerator now: it is a rare action, the action list and the
// command menu both reach it, and `y` gets to mean exactly one thing.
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
		// you. The failure stays on record.
		if r, ok := m.selected(); ok {
			m.inbox.remove(r.F.ID)
			m.notice = noticeMsg{text: r.F.Name() + ": left as it is — your next line starts a fresh turn", id: r.F.ID}
		}
		return nil
	case "newbug":
		// keyless by construction (closedActions), so the a.key shortcut
		// above cannot catch it — the same shape topup has.
		if r, ok := m.selected(); ok {
			return m.openBugFromSession(r)
		}
	case "model":
		// the freeform session's model row (sessionactions.go): the two-tier
		// picker, the same offer the web face's picker makes
		return m.openSessionModelPicker()
	case "objective":
		// the composer is where an objective is written: it is the
		// session's own /objective command, with its completions
		m.threadInput.SetValue("/objective ")
		m.threadInput.CursorEnd()
		m.focusThreadInput()
		return nil
	case "rename":
		// the composer is where a session is renamed: its own /rename
		// command, with the title it has to edit
		if r, ok := m.selected(); ok {
			m.threadInput.SetValue("/rename " + r.F.Title)
			m.threadInput.CursorEnd()
			m.focusThreadInput()
		}
		return nil
	case "heartbeat":
		// the freeform session's recurring turn (sessionactions.go): the
		// schedule dialog, already a heartbeat aimed at this session
		if r, ok := m.selected(); ok {
			return m.openHeartbeatForm(r.F)
		}
		return nil
	case "ask":
		// arms the same channel typing `ask` on the composer does
		// (threadinput.go's routeVerb) — this is just the inventory's own
		// route to it for someone who reaches for the list instead of the
		// word.
		m.threadAsk = true
		m.focusThreadInput()
		return nil
	case allowSessionsID:
		if r, ok := m.selected(); ok {
			return m.toggleSessionStarter(r.F)
		}
	}
	return nil
}
