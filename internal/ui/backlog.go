package ui

import (
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/morphis/gummi/internal/domain"
)

// openCard opens the selected session's page. The action list is the only
// list on that page, so it takes the arrow keys on arrival — there is no
// second region to hand them to. It also kicks off the selected session's
// event-log load (shell.go's loadCardEvents): the session page is the one
// place that reads it, so it is fetched on arrival rather than on every
// workspace refresh.
func (m *Shell) openSession() tea.Cmd {
	r, ok := m.selected()
	if !ok {
		return nil
	}
	// A notice belongs to the surface that raised it (BG-038's rule, in
	// clearTransientNotice). Clearing it FIRST, rather than on the way
	// out, is what lets an action that both moves the view and reports
	// something keep its own message — the same order backlogKey's enter
	// already used before running a session action.
	m.clearTransientNotice()
	m.sessionOpen = true
	m.actionCursor = 0
	m.actionsExpanded = false
	// moving between sessions stops a tail a previous session's watch left
	// behind — an uncanceled follow would keep polling a file nobody
	// reads.
	if m.follow != nil && m.follow.session != r.F.ID {
		m.stopFollow()
	}
	// a session opens on its newest event with the composer ready, the way a
	// chat does — including a session another process is driving
	// (focusThreadInput's own doc comment owns the full story)
	m.threadScroll = 0
	m.loadThreadDraft(r.F.ID)
	m.focusThreadInput()
	return m.loadSessionEvents(r.F.ID)
}

// leaveSession returns to the backlog list, stopping a live watch tail —
// the followed stream renders on the page, so its lifetime is the page's.
// It stashes the composer's line under the session it was typed on first
// (F5) — "leaving hides, never discards" applies to the draft too, just
// scoped to the session that owns it rather than to the shared widget.
func (m *Shell) leaveSession() {
	m.clearTransientNotice()
	if r, ok := m.selected(); ok {
		m.saveThreadDraft(r.F.ID)
	}
	m.sessionOpen = false
	m.blurActions()
	m.stopFollow()
}

// saveThreadDraft stashes the composer's current text under id, so
// switching to a different session (or leaving the page) does not leave one
// session's unsent line sitting in another's box afterwards (F5). An empty
// line deletes rather than storing "", so the map only ever grows with
// sessions that actually have something unsent.
func (m *Shell) saveThreadDraft(id domain.SessionID) {
	if v := m.threadInput.Value(); v != "" {
		m.threadDrafts[id] = v
	} else {
		delete(m.threadDrafts, id)
	}
}

// loadThreadDraft swaps the composer's buffer to whatever id last had in
// it — empty if nothing was ever typed there. Callers still stash the
// outgoing session first (saveThreadDraft); this only ever loads.
func (m *Shell) loadThreadDraft(id domain.SessionID) {
	m.threadInput.SetValue(m.threadDrafts[id])
}

// stepCard moves to the previous/next session without leaving the page —
// J/K, so j/k stay on the action list where the eye already is. It
// re-fires the event-log load for the newly selected session, same as
// openCard: the thread's folded receipts belong to whichever session is on
// screen now.
func (m *Shell) stepSession(delta int) tea.Cmd {
	if from, ok := m.selected(); ok {
		m.saveThreadDraft(from.F.ID)
	}
	m.moveSel(delta)
	return m.arriveOnSession()
}

// jumpToCard lands on id's page from wherever the reader is — the same
// arrival J/K performs, aimed at a named session rather than at a
// direction. It opens the page when there is not one open already, since
// the act that asks for a jump can be raised from the workspace as well.
//
// It answers false for a session the workspace does not hold, so a caller can
// say so rather than silently leaving the reader where they were. Every
// caller reaches this AFTER a row load: a session minted by a command does
// not exist on this workspace until its reload lands (shell.go's
// openOnLoad).
func (m *Shell) jumpToSession(id domain.SessionID) (tea.Cmd, bool) {
	at := -1
	for i := range m.rows {
		if m.rows[i].F.ID == id {
			at = i
			break
		}
	}
	if at < 0 {
		return nil, false
	}
	if from, ok := m.selected(); ok && from.F.ID != id {
		m.saveThreadDraft(from.F.ID)
	}
	m.sel = at
	if !m.sessionOpen {
		// openCard clears the surface's notice on arrival, which is right
		// for a keystroke that opens a page and wrong for a jump: the
		// message that CAUSED the jump ("BG-002 created") is the one the
		// reader needs on the page they land on, and it was raised a tick
		// earlier by whatever asked for the jump.
		notice := m.notice
		cmd := m.openSession()
		m.notice = notice
		return cmd, true
	}
	return m.arriveOnSession(), true
}

// arriveOnCard is the per-session half of opening a page, for a cursor that
// has already moved: the action list resets, the thread opens at its own
// end with its own draft in the box, a tail left running on the session
// being left is stopped, and the newly selected session's event log is
// fetched. stepCard and jumpToCard share it so a session reached by a jump
// cannot arrive in a different state from one reached with J/K.
func (m *Shell) arriveOnSession() tea.Cmd {
	m.actionCursor = 0
	m.actionsExpanded = false
	// the next session is a different conversation; it opens at its own end
	// rather than inheriting how far back this one was scrolled.
	m.threadScroll = 0
	r, ok := m.selected()
	if ok {
		// the chip stays put (its own feature key already keeps it off a
		// different session's inputBlock — F5), but the buffer under it has
		// to become this session's own line before anything renders
		m.loadThreadDraft(r.F.ID)
	}
	// stepping sessions is not a mode change: someone scanning with J/K from
	// the accelerator layer stays there, and someone mid-draft keeps the
	// keyboard — a session another process drives holds the composer too now
	// (focusThreadInput's own doc comment owns the full story), so there
	// is no longer an exception here.
	if ok && m.follow != nil && m.follow.session != r.F.ID {
		m.stopFollow()
	}
	if !ok {
		return nil
	}
	return m.loadSessionEvents(r.F.ID)
}

// actionsOwnArrows reports whether the session's action list owns ↑↓ and
// enter — true exactly when a session page is open, because the page has
// one list and nothing else on it to hand the arrows to.
func (m *Shell) actionsOwnArrows() bool {
	return m.sessionOpen
}

// backlogKey answers the workspace tab's keys — movement, enter, and the way
// in and out of a session page. It reports whether it handled the key;
// everything it does not handle falls through to boardVerb, so the session
// verbs (d, m, h, …) keep working from the list exactly as they do on
// the session page.
func (m *Shell) backlogKey(key string) (tea.Cmd, bool) {
	if !m.sessionOpen {
		switch key {
		case "f":
			m.toggleArchive()
			return nil, true
		case "enter", "right", "l":
			return m.openSession(), true
		}
		return nil, false
	}
	switch key {
	case "esc", "left":
		m.leaveSession()
		return nil, true
	case "j", "down":
		m.moveAction(1)
		return nil, true
	case "k", "up":
		m.moveAction(-1)
		return nil, true
	case "J":
		return m.stepSession(1), true
	case "K":
		return m.stepSession(-1), true
	case "right":
		return nil, true
	case "alt+o":
		// not text, so it is answered at the accelerator layer too: the
		// thread's captured tool outputs expand (or fold back) in place.
		m.threadOutputs = !m.threadOutputs
		return nil, true
	case "enter":
		if a, ok := m.sessionActions().Selected(); ok {
			m.clearTransientNotice()
			// straight to the verb, never back through boardKey: the run
			// action's own accelerator IS enter, so re-entering there would
			// pick this same row and recurse until the stack blew.
			return m.runSessionAction(a), true
		}
		return nil, true
	}
	return nil, false
}

// backlogEntry is one rendered line of the backlog list: a super-state
// header, a session, or the blank line that separates two groups (a spacer
// is an entry rather than a rendering flourish so that one entry is
// always one row, which is what makes the window arithmetic below
// honest). Building the list as entries first is
// what lets it scroll — the window is taken over these, so a session can
// never be half-shown and a group header can be re-emitted at the top of
// a window that starts mid-group.
type backlogEntry struct {
	header   string // group header text; empty on a spacer
	session  bool
	row      int // index into m.rows
	shortcut int // 1-based, the printed jump number
	// note is the one line a waiting session carries under itself: the
	// narration's first sentence, saying why it stopped. Empty on every
	// other entry, and on a session that is not waiting for anyone.
	note string
}

// backlogEntries flattens the display order into headers, spacers and
// sessions.
func (m *Shell) backlogEntries() []backlogEntry {
	var out []backlogEntry
	var last workspaceGroup
	splitDone := m.archiveCount() > 0
	order, nested := m.displayOrderNested()
	m.nestedRows = map[domain.SessionID]bool{}
	for i, idx := range order {
		groupRow := m.rows[idx]
		if parent, ok := nested[idx]; ok {
			// a session under its agent stands in its agent's group
			groupRow = m.rows[parent]
			m.nestedRows[m.rows[idx].F.ID] = true
		}
		if group := m.groupOf(groupRow, splitDone); i == 0 || group != last {
			if i > 0 {
				out = append(out, backlogEntry{})
			}
			head := string(group)
			if group == groupArchived {
				// the archive's heading carries its own count and its own
				// outstanding question (archive.go), so it is built rather
				// than named
				head = m.archiveLine()
			}
			out = append(out, backlogEntry{header: head})
			last = group
		}
		out = append(out, backlogEntry{session: true, row: idx, shortcut: i + 1})
		if note := m.workspaceNarrationLine(m.rows[idx]); note != "" {
			out = append(out, backlogEntry{note: note})
		}
	}
	return out
}

// boardNarrationLine is the sentence a waiting session carries on the
// workspace: the first sentence of the very same narration its session page
// prints above the answers, not a second thing generated for the list.
//
// Only a session that is actually waiting for a person gets one. A badge
// on every row is not a badge, and the queue of sessions that need you is
// exactly what the workspace is for scanning — a session mid-run has nothing to
// say that its spinner does not already say better.
//
// The second sentence — what the session did unattended — cannot appear
// here and is not missing: it is folded out of the session's event log, and
// featureRow.Events is populated for the selected session only (msgs.go),
// deliberately, so that drawing the workspace never costs a read per row.
// The workspace asks for the first sentence and gets exactly it.
func (m *Shell) workspaceNarrationLine(r sessionRow) string {
	if _, waiting := m.inbox.get(r.F.ID); !waiting {
		return ""
	}
	claims := m.sessionNarration(m.nextInputFor(r))
	if len(claims) == 0 {
		return ""
	}
	return claims[0]
}

// backlogView renders the full-width backlog: sessions grouped by
// super-state, given the whole terminal to spend on them, and scrolled
// to keep the selection on screen.
//
// Its header used to print "BACKLOG" while the tab that opens it is
// labelled "workspace" and its own help overlay titles itself "keys ·
// workspace" (activeSurface names this surface "workspace", not "backlog") — one
// screen wearing three names depending on where the reader looks. WORKSPACE
// matches the other two; "backlog" survives only in prose that means the
// todo super-state specifically, never as this screen's name.
func (m *Shell) backlogView(w, h int) string {
	s := m.styles
	if len(m.rows) == 0 {
		var b strings.Builder
		b.WriteString("\n " + s.PaneTitleActive.Render("WORKSPACE") + "\n\n")
		b.WriteString(" " + s.Faint.Render("nothing on the workspace yet") + "\n")
		b.WriteString(" " + s.Muted.Render("press ") + s.KeyHint.Render("n") + s.Muted.Render(" for a new session — a feature, a bug, or research") + "\n")
		return b.String()
	}

	entries := m.backlogEntries()
	sel := 0
	for i, e := range entries {
		if e.session && e.row == m.sel {
			sel = i
			break
		}
	}
	// the title and the blank under it are the fixed chrome. A list that
	// overflows also spends a row at each end on its "N more" marker —
	// always both, even at the ends where one of them is blank, so the
	// rows don't shift under the eye as the list scrolls.
	body := max(h-2, 1)
	scrolls := len(entries) > body
	if scrolls {
		body = max(h-4, 1)
	}
	start, end := backlogWindow(len(entries), sel, body)
	// a window that opens mid-group spends one of its rows repeating that
	// group's header. The row has to be taken out of the budget before the
	// window is placed, not after: trimming the end afterwards can clip
	// off the very session the window was centred on.
	sticky := ""
	if start > 0 && entries[start].session {
		start, end = backlogWindow(len(entries), sel, max(body-1, 1))
		if start > 0 && entries[start].session {
			for i := start; i >= 0; i-- {
				if e := entries[i]; !e.session && e.header != "" {
					sticky = e.header
					break
				}
			}
		}
	}

	var b strings.Builder
	line := func(str string) { b.WriteString(ansi.Truncate(str, w, "…") + "\n") }

	// "1 sessions" was never plural-agreed (BACKLOG was renamed above; this
	// count had the same live-drive report). plural() (reviewloop.go) is the
	// package's existing singular/plural switch, reused here rather than
	// hand-rolling a second one.
	n := len(m.rows)
	line(" " + s.PaneTitleActive.Render("WORKSPACE") + "  " +
		s.Faint.Render(strconv.Itoa(n)+" session"+plural(n)))
	line("")

	if scrolls {
		line(scrollNote(s.Faint.Render, "↑", start))
	}
	if sticky != "" {
		line(" " + s.PaneTitleActive.Render(sticky) + s.Faint.Render(" (cont.)"))
	}
	for _, e := range entries[start:end] {
		if !e.session {
			if e.note != "" {
				// indented past the cursor, the number and the stage glyph,
				// so it reads as belonging to the session above it rather than
				// as a row of its own you could select.
				line("      " + s.Faint.Render(sanitize(e.note)))
				continue
			}
			if e.header == "" {
				line("")
				continue
			}
			line(" " + s.PaneTitleActive.Render(e.header))
			continue
		}
		b.WriteString(m.sessionLine(m.rows[e.row], e.shortcut, e.row == m.sel, m.workspacePaneFocused(), w) + "\n")
	}
	if scrolls {
		line(scrollNote(s.Faint.Render, "↓", len(entries)-end))
	}
	return b.String()
}

// backlogWindow places a body-row window over n entries, centred on the
// selected one and clamped to the ends.
func backlogWindow(n, sel, body int) (start, end int) {
	if n <= body {
		return 0, n
	}
	start = clamp(sel-body/2, 0, n-body)
	return start, start + body
}

// scrollNote renders the "N more" marker for a clipped end of the list,
// or a blank line when nothing is clipped — the row is always spent, so
// the list doesn't jitter vertically as it scrolls.
func scrollNote(render func(...string) string, arrow string, n int) string {
	if n <= 0 {
		return ""
	}
	return "  " + render(arrow+" "+strconv.Itoa(n)+" more")
}

// cardPageView renders one session on the full width: a breadcrumb naming
// the way back and the session's position in the backlog, then the session's
// thread (thread.go) — with the whole terminal to spend on it.
//
// This delegates to threadView rather than the older dashboardView, which
// stays in the package untouched (board_test.go still goldens it
// directly).
func (m *Shell) sessionPageView(w, h int) string {
	s := m.styles
	if _, ok := m.selected(); !ok {
		return m.backlogView(w, h)
	}
	order := m.displayOrder()
	pos := 0
	for i, idx := range order {
		if idx == m.sel {
			pos = i + 1
			break
		}
	}
	// The crumb is the page's chrome, and it is the first row the page
	// gives up: on a nine-row terminal the session's own identity is worth
	// more than a line naming the way back out of it, which esc answers
	// whether or not anything says so. Spending the row on the masthead
	// instead is what keeps the session you are deciding about named while
	// you decide (thread.go's cardPageChrome, which threadSize resolves
	// the same way so the scroll clamp measures what is rendered).
	crumbRows, blank := sessionPageChrome(h)
	out := m.threadView(w, max(h-crumbRows-blank, 1))
	if blank > 0 {
		out += "\n"
	}
	if crumbRows == 0 {
		return out
	}
	// the step key follows the keyboard: J/K types into a focused
	// composer, so there it is alt+j/k (threadinput.go). The crumb names
	// whichever one actually works right now — a breadcrumb that lies
	// about its own keys is worse than no breadcrumb.
	step := "J/K"
	if m.threadInput.Focused() {
		step = "alt+j/k"
	}
	// The page's tabs lead this row and the way out follows them, on one
	// chrome line rather than two. Two chrome-coloured rows stacked read
	// as one control (the same reason the composer keeps a blank above
	// it), and the row this would have cost is a row of the conversation.
	//
	// The order is the yield order: truncation eats the tail, and the
	// tail is the way back out — which esc answers whether or not
	// anything says so (DESIGN §6.3's own argument for dropping the crumb
	// before the strip). What survives a narrow terminal is the tabs,
	// which have no other sign of themselves on the page.
	crumb := m.sessionTabBar(sessionTabThread, w) + "   " +
		// "workspace", the name activeSurface, the tab bar, the page title and
		// this page's OWN status bar all use. It read "‹ esc backlog" at the
		// top of the session page and "esc workspace" at the bottom of the same
		// screen (round 3 §5.4) — the last survivor of round 2's one-name
		// sweep, and the one place both names were visible at once.
		s.Faint.Render("‹ ") + s.KeyHint.Render("esc") + s.Faint.Render(" workspace") +
		s.Faint.Render("  ·  "+strconv.Itoa(pos)+" of "+strconv.Itoa(len(order))) +
		"  " + s.KeyHint.Render(step) + s.Faint.Render(" prev/next session")
	return ansi.Truncate(crumb, w, "…") + "\n" + out
}

// backlogBindings is the list level's key table: the workspace's own table
// with enter re-pointed at the session page.
//
// The one key this level has to teach is enter, so it leads: a narrow
// status bar fits two hints, and it should spend them on the way in
// rather than on arrow keys a list already implies.
func (m *Shell) backlogBindings() []binding {
	var out []binding
	var lead []binding
	for _, b := range m.workspaceBindings() {
		switch b.key {
		case "j/k ↓↑":
			b.label, b.help, b.bar = "select", "select session", false
		case "enter":
			b.label, b.help, b.bar = "open session", "open its page — the thread and its actions", true
			lead = append(lead, b)
			continue
		}
		out = append(out, b)
	}
	return append(lead, out...)
}

// cardPageBindings is the session page's table: the workspace's verbs, plus the
// page's own way back and its prev/next, with the arrow keys documented
// as the action list's (it is the only list on the page). The way out
// leads, for the same reason enter leads on the list.
//
// It splits on the thread input's own focus the same way
// bugIngestView.bindings() splits on its filtering bool: while the input
// has the keyboard (threadinput.go's handleThreadInputKey), the session's
// single-letter accelerators are not what's live, so the table shown here
// switches to threadInputBindings() instead of listing keys that
// currently just type.
//
// That focused branch is the ordinary case now: esc leaves the page
// rather than blurring, so the table below describes a session another
// process is driving — the one session that withholds the composer. "/" is
// kept in it deliberately, as the way back into the line if that process
// exits while the page is open.
func (m *Shell) sessionPageBindings() []binding {
	if m.threadInput.Focused() {
		return withHelpKey(m.threadInputBindings())
	}
	out := []binding{
		{key: "esc", label: "workspace", help: "back to the workspace", bar: true},
		{key: "J/K", label: "prev/next", help: "previous / next session without leaving the page", bar: true},
	}
	out = append(out, m.sessionTabBindings()...)
	out = append(out, []binding{
		{key: "pgup/pgdn", label: "scroll", help: "scroll the thread — it opens on the newest event", bar: true},
		{key: "/", label: "compose", help: "focus the thread input — a message, or a leading verb/command", bar: true},
	}...)
	out = append(out, m.threadOutputsBinding())
	for _, b := range m.workspaceBindings() {
		switch b.key {
		case "j/k ↓↑":
			b.label, b.help, b.bar = "move", "move the action cursor", true
		case "enter":
			b.label, b.help = "run action", "run the highlighted action"
		case "pgup/pgdn":
			// the workspace's jump-to-first/last session; here the pair scrolls the
			// thread instead, taught above, and J/K is how you step sessions
			continue
		}
		out = append(out, b)
	}
	return out
}
