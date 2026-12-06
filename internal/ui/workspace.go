package ui

import (
	"fmt"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/ui/theme"
)

// rowGroup is which of the workspace's three groups a row sits in: the
// sessions still open, the ones closed, and every row of a retired kind
// left in an old database, whatever stage it was left at — shown, never
// run (DESIGN §29.9).
type rowGroup int

const (
	groupOpen rowGroup = iota
	groupDone
	groupRetired
)

// rowGroups are the workspace's groups in display order.
var rowGroups = []rowGroup{groupOpen, groupDone, groupRetired}

// groupOfRow is the group f sits in.
func groupOfRow(f domain.Session) rowGroup {
	switch {
	case !f.IsFreeform():
		return groupRetired
	case f.Stage == domain.StageDone:
		return groupDone
	}
	return groupOpen
}

// sessionGlyph is the session marker, readable by shape as well as
// colour: a full circle for a session open, the tick for one closed, and
// an empty circle for a retired row.
func (m *Shell) sessionGlyph(f domain.Session) string {
	s := m.styles
	switch groupOfRow(f) {
	case groupDone:
		return s.Success.Render("✔")
	case groupRetired:
		return s.Faint.Render("○")
	}
	return s.Muted.Render("●")
}

// cardBusy reports whether a session has a real busy source: a turn
// is being sent, its session is mid-turn, or another gummi process is
// driving it mid-turn.
//
// It is a pure function of (m.rows, the session's conversation,
// m.turnSending) — no other mutable state feeds it — so it renders
// identically whenever called twice within one frame.
func (m *Shell) sessionBusy(r sessionRow) bool {
	if m.turnSending[r.F.ID] != "" {
		return true
	}
	return m.freeformTurnBusy(r)
}

// freeformTurnBusy reports a freeform session whose turn is in flight: a
// session whose agent is writing is not idle, on the workspace row, the header's
// running count or the page.
func (m *Shell) freeformTurnBusy(r sessionRow) bool {
	if !r.F.IsFreeform() || m.engine == nil {
		return false
	}
	ff := m.engine.Freeform(r.F.ID)
	if ff == nil {
		return false
	}
	// an objective's audit between turns is the session at work too
	snap := ff.Snapshot()
	return snap.Busy || snap.Auditing
}

// freeformObjective is a freeform session's objective, nil when it has none.
func (m *Shell) freeformObjective(r sessionRow) *domain.Objective {
	if !r.F.IsFreeform() || m.engine == nil {
		return nil
	}
	if ff := m.engine.Freeform(r.F.ID); ff != nil {
		return ff.Snapshot().Objective
	}
	return nil
}

// freeformWatching reports a freeform session with a watch open and no turn in
// flight: the agent will speak up on its own, so the idle row says so.
func (m *Shell) freeformWatching(r sessionRow) bool {
	if !r.F.IsFreeform() || m.engine == nil {
		return false
	}
	ff := m.engine.Freeform(r.F.ID)
	return ff != nil && ff.Watching()
}

// needsAttention reports whether a session has a pending item in the
// needs-attention queue and, if so, the kind-specific glyph attnIcon
// already draws for it in the inbox tab — the same lookup planLoopLeg
// (loopline.go) uses for the dashboard's plan-loop breadcrumb, reached
// here for the workspace row itself.
//
// It is a pure function of (m.inbox, r.F.ID): calling it twice in the
// same frame for the same row returns the same result.
func (m *Shell) needsAttention(r sessionRow) (icon string, ok bool) {
	it, ok := m.inbox.get(r.F.ID)
	if !ok {
		return "", false
	}
	return attnIcon(m.styles, it.Kind), true
}

func attnIcon(s *theme.Styles, k attnKind) string {
	switch k {
	case attnFailure:
		return s.Error.Render("✗")
	case attnQuestion:
		return s.Info.Render("?")
	case attnBudget:
		return s.Warning.Render("$")
	default:
		return s.Warning.Render("✉")
	}
}

// A workspace row leads with what kind of session it is, padded so titles line
// up down the lane: typeNameWidth holds the widest domain.Feature.TypeName
// ("Research"). The session's number is not on the row — a person finds a
// session by its title, and reads its number off the session's own head.
const typeNameWidth = 8

// cardLead is that lead as plain text: "Feature ".
func sessionLead(f domain.Session) string {
	return fmt.Sprintf("%-*s", typeNameWidth, f.TypeName())
}

// cardLine renders one feature session row, truncated to w. A selected row
// is painted as a full-width band (theme.Band) rather than marked by the
// ▸ alone: paneFocused picks the bright band or the quiet one.
//
// The band swallows the faintest text tiers (theme.BandTextDim), so a
// selected row lifts its own metadata — the shortcut number, the profile
// tag, the worktree mark and the cost tick would otherwise be invisible
// on exactly the row the eye was sent to.
func (m *Shell) sessionLine(r sessionRow, shortcut int, selected, paneFocused bool, w int) string {
	s := m.styles
	faint := s.Faint
	if selected {
		faint = s.BandTextDim
	}
	glyph := m.sessionGlyph(r.F)
	// the glyph is never overwritten — busy or not, it stays the session's
	// shape-plus-colour marker.
	loop := ""
	if icon, ok := m.needsAttention(r); ok {
		// needs-you outranks busy: the user can act on a raised gate, not
		// on a check run still going underneath it — showing the spinner
		// here would tell them to wait when they should instead look.
		loop = " " + icon
	} else if m.sessionBusy(r) {
		// only the selected session's glyph advances — the rest freeze to the
		// spinner's first frame so a workspace with several busy sessions reads as
		// busy (mark plus word on every row) without every glyph moving in
		// lockstep off the shared clock.
		loop = " " + s.Info.Render(m.spinnerGlyph(selected)) + " " + faint.Render(m.sessionBusyWord(r))
	} else if m.freeformWatching(r) {
		loop = " " + s.Info.Render("◎") + " " + faint.Render("watching")
	}
	if o := m.freeformObjective(r); o != nil {
		// the objective's mark, coloured by where it stands: running,
		// paused, met, or ended without being met
		mark := s.Info
		switch {
		case o.State == domain.ObjectiveMet:
			mark = s.Success
		case o.State == domain.ObjectivePaused:
			mark = faint
		case o.State.Settled():
			mark = s.Warning
		}
		loop += " " + mark.Render("◆") + " " + faint.Render("objective "+string(o.State))
	}
	// the marker sits flush against the shortcut number, so it can't use
	// BandMarker's padded form — same two styles, one column.
	cursor := " "
	switch {
	case selected && paneFocused:
		cursor = s.SelMarker.Render("▸")
	case selected:
		cursor = s.SelMarkerDim.Render("▸")
	}
	num := faint.Render(shortcutLabel(shortcut))
	// a row leads with what kind of session it is, in
	// the kind's tint: a bug reads warm so bugs stand out among features in
	// the shared workspace.
	tint := s.SessionID
	switch r.F.Kind {
	case domain.KindBug:
		tint = s.Warning
	case domain.KindResearch:
		tint = s.SessionIDResearch
	case domain.KindGoal:
		tint = s.Info
	}
	id := tint.Render(sessionLead(r.F))
	title := s.SessionTitle.Render(r.F.Title)
	// an old database's landed session keeps its mark (Feature.LandedSHA)
	landed := ""
	if r.F.LandedSHA != "" {
		landed = " " + s.Success.Render("landed")
	} else if r.F.HandedOff() {
		// The other half of the same permanent question. Without it a
		// deliberate hand-off and an abandoned session read identically in
		// DONE — both are "done, never landed" — which is the whole
		// distinction the ending was invented to make. It is deliberately
		// not Success paint: nothing merged, and the row should not claim
		// the same outcome as one that did.
		landed = " " + s.Info.Render("handed off")
	}
	disp := ""
	if m.nestedRows[r.F.ID] {
		// the row above is its agent
	} else if r.DispatchedBy != "" {
		disp = " " + faint.Render("from "+m.sessionName(r.DispatchedBy))
	} else if r.Dispatched > 0 {
		disp = " " + faint.Render(fmt.Sprintf("%d started", r.Dispatched))
	}
	cost := ""
	if sp, live := m.envelopeSpend(r.F); !sp.Zero() || live > 0 {
		cost = " " + faint.Render(spendTick(sp, live))
	}
	// The row used to be assembled title-first and cut from the right by a
	// single ansi.Truncate: at narrow widths the title (the one field the
	// user can always re-read on the session page) kept every column it asked
	// for, while the operational-status tail lost badges in append order —
	// landed and the PR link, the two that change what the user should DO
	// with the session, went first. Budget instead: give the non-negotiable
	// prefix and the title what they need, then shed the tail
	// least-important-first until the row fits, landed surviving longest.
	nest := " "
	if m.nestedRows[r.F.ID] {
		nest = faint.Render("└")
	}
	prefix := cursor + num + nest + glyph + " " + id + " "
	tail := func() string { return loop + disp + landed + cost }
	dropOrder := []*string{&cost, &disp, &landed}
	for i := 0; i < len(dropOrder) && ansi.StringWidth(prefix+tail()) > w-8; i++ {
		*dropOrder[i] = ""
	}
	title = ansi.Truncate(title, max(w-ansi.StringWidth(prefix+tail()), 0), "…")
	line := ansi.Truncate(prefix+title+tail(), w, "…")
	if selected {
		return s.Band(line, w, paneFocused)
	}
	return line
}

// workspaceGlyphLegend explains the workspace row's glyph vocabulary, in
// the [][2]string pairs helpRows (keymap.go) produces.
func workspaceGlyphLegend() [][2]string {
	return [][2]string{
		{"● ✔ ○", "a session open · closed · a retired workflow session"},
		{"✗ ? $", "needs you: a run failure · question · budget"},
	}
}

// spendTick is the compact cost marker on a session: Copilot credits when
// any were metered, else BYOK tokens. A "~" prefix flags a credit figure
// that is not the settled total: either a token-derived estimate
// (estMark) or, while live is nonzero, the driving session's own running
// credit-equivalent (Session.SessionSpent, reached through
// Shell.liveSessionSpent — the same accessor the session masthead's budget
// line already reads). Without the live branch the workspace's cost column
// held the row's last-reload snapshot for as long as a turn ran — a
// live drive watched one sit at "~317.4cr" for seven minutes while the
// session page counted the same turn up to 24.7 credits, reading as "nothing
// is happening" on a session that was actively spending. live wins outright
// over the stored figure while a session is running, the same precedence
// budgetSummary (spendformat.go) already gives it for the masthead.
//
// The figure is in dollars, like every other money figure the product
// shows. The column is the first thing cardLine sheds once a row runs
// out of room.
func spendTick(sp domain.Spend, live float64) string {
	if live > 0 {
		return "~" + domain.FormatDollars(live)
	}
	if sp.Credits > 0 {
		return estMark(sp) + domain.FormatDollars(sp.Credits)
	}
	tk := sp.InputTokens + sp.OutputTokens
	if tk >= 1000 {
		return fmt.Sprintf("%.1fktk", float64(tk)/1000)
	}
	return fmt.Sprintf("%dtk", tk)
}

// shortcutLabel shows 1..9 jump keys; features beyond nine get a dot.
func shortcutLabel(n int) string {
	if n >= 1 && n <= 9 {
		return string(rune('0' + n))
	}
	return "·"
}

// workspaceCounts summarizes the workspace for the status bar: how many
// sessions are open and closed, and how many retired rows it still shows.
func (m *Shell) workspaceCounts() string {
	if len(m.rows) == 0 {
		// "sessions", not "features": every other surface calls them sessions,
		// and this pill is the very first words a new user reads under an
		// empty workspace.
		return "no sessions yet"
	}
	counts := map[rowGroup]int{}
	for _, r := range m.rows {
		counts[groupOfRow(r.F)]++
	}
	var parts []string
	for _, g := range rowGroups {
		if n := counts[g]; n > 0 {
			parts = append(parts, strconv.Itoa(n)+" "+groupWord[g])
		}
	}
	return strings.Join(parts, " · ")
}

// groupWord is a group's word, lower-case: the status bar's counts and,
// upper-cased, the workspace's headings.
var groupWord = map[rowGroup]string{groupOpen: "open", groupDone: "done", groupRetired: "retired"}

// openSession opens the selected session's thread view.
func (m *Shell) openSession() tea.Cmd {
	r, ok := m.selected()
	if !ok {
		return nil
	}
	m.clearTransientNotice()
	m.sessionOpen = true
	m.actionCursor = 0
	m.actionsExpanded = false
	m.threadScroll = 0
	m.loadThreadDraft(r.F.ID)
	m.focusThreadInput()
	return m.loadSessionEvents(r.F.ID)
}

// leaveSession returns to the session list, stashing any unsent draft.
func (m *Shell) leaveSession() {
	m.clearTransientNotice()
	if r, ok := m.selected(); ok {
		m.saveThreadDraft(r.F.ID)
	}
	m.sessionOpen = false
	m.blurActions()
}

func (m *Shell) saveThreadDraft(id domain.SessionID) {
	if v := m.threadInput.Value(); v != "" {
		m.threadDrafts[id] = v
	} else {
		delete(m.threadDrafts, id)
	}
}

func (m *Shell) loadThreadDraft(id domain.SessionID) {
	m.threadInput.SetValue(m.threadDrafts[id])
}

func (m *Shell) stepSession(delta int) tea.Cmd {
	if from, ok := m.selected(); ok {
		m.saveThreadDraft(from.F.ID)
	}
	m.moveSel(delta)
	return m.arriveOnSession()
}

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
		notice := m.notice
		cmd := m.openSession()
		m.notice = notice
		return cmd, true
	}
	return m.arriveOnSession(), true
}

func (m *Shell) arriveOnSession() tea.Cmd {
	m.actionCursor = 0
	m.actionsExpanded = false
	m.threadScroll = 0
	r, ok := m.selected()
	if !ok {
		return nil
	}
	m.loadThreadDraft(r.F.ID)
	return m.loadSessionEvents(r.F.ID)
}

// sessionListKey handles navigation between the session list and an open
// session page.
func (m *Shell) sessionListKey(key string) (tea.Cmd, bool) {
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
		m.threadOutputs = !m.threadOutputs
		return nil, true
	case "enter":
		if a, ok := m.sessionActions().Selected(); ok {
			m.clearTransientNotice()
			return m.runSessionAction(a), true
		}
		return nil, true
	}
	return nil, false
}

type sessionListEntry struct {
	header   string
	session  bool
	row      int
	shortcut int
	note     string
}

func (m *Shell) sessionListEntries() []sessionListEntry {
	var out []sessionListEntry
	var last workspaceGroup
	splitDone := m.archiveCount() > 0
	order, nested := m.displayOrderNested()
	m.nestedRows = map[domain.SessionID]bool{}
	for i, idx := range order {
		groupRow := m.rows[idx]
		if parent, ok := nested[idx]; ok {
			groupRow = m.rows[parent]
			m.nestedRows[m.rows[idx].F.ID] = true
		}
		if group := m.groupOf(groupRow, splitDone); i == 0 || group != last {
			if i > 0 {
				out = append(out, sessionListEntry{})
			}
			head := string(group)
			if group == groupArchived {
				head = m.archiveLine()
			}
			out = append(out, sessionListEntry{header: head})
			last = group
		}
		out = append(out, sessionListEntry{session: true, row: idx, shortcut: i + 1})
		if _, waiting := m.inbox.get(m.rows[idx].F.ID); waiting {
			if claims := m.sessionNarration(m.nextInputFor(m.rows[idx])); len(claims) > 0 {
				out = append(out, sessionListEntry{note: claims[0]})
			}
		}
	}
	return out
}

func (m *Shell) sessionListView(w, h int) string {
	s := m.styles
	if len(m.rows) == 0 {
		var b strings.Builder
		b.WriteString("\n " + s.PaneTitleActive.Render("WORKSPACE") + "\n\n")
		b.WriteString(" " + s.Faint.Render("no sessions yet") + "\n")
		b.WriteString(" " + s.Muted.Render("press ") + s.KeyHint.Render("n") + s.Muted.Render(" to start one") + "\n")
		return b.String()
	}

	entries := m.sessionListEntries()
	sel := 0
	for i, e := range entries {
		if e.session && e.row == m.sel {
			sel = i
			break
		}
	}
	body := max(h-2, 1)
	scrolls := len(entries) > body
	if scrolls {
		body = max(h-4, 1)
	}
	start, end := listWindow(len(entries), sel, body)

	var b strings.Builder
	line := func(str string) { b.WriteString(ansi.Truncate(str, w, "…") + "\n") }
	n := len(m.rows)
	line(" " + s.PaneTitleActive.Render("WORKSPACE") + "  " +
		s.Faint.Render(strconv.Itoa(n)+" session"+plural(n)))
	line("")
	if scrolls {
		line(scrollNote(s.Faint.Render, "↑", start))
	}
	for _, e := range entries[start:end] {
		if !e.session {
			if e.note != "" {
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

func listWindow(n, sel, body int) (start, end int) {
	if n <= body {
		return 0, n
	}
	start = clamp(sel-body/2, 0, n-body)
	return start, start + body
}

func scrollNote(render func(...string) string, arrow string, n int) string {
	if n <= 0 {
		return ""
	}
	return "  " + render(arrow+" "+strconv.Itoa(n)+" more")
}

func (m *Shell) sessionPageView(w, h int) string {
	s := m.styles
	if _, ok := m.selected(); !ok {
		return m.sessionListView(w, h)
	}
	order := m.displayOrder()
	pos := 0
	for i, idx := range order {
		if idx == m.sel {
			pos = i + 1
			break
		}
	}
	crumbRows, blank := sessionPageChrome(h)
	out := m.threadView(w, max(h-crumbRows-blank, 1))
	if blank > 0 {
		out += "\n"
	}
	if crumbRows == 0 {
		return out
	}
	step := "J/K"
	if m.threadInput.Focused() {
		step = "alt+j/k"
	}
	crumb := s.Faint.Render("‹ ") + s.KeyHint.Render("esc") + s.Faint.Render(" sessions") +
		s.Faint.Render("  ·  "+strconv.Itoa(pos)+" of "+strconv.Itoa(len(order))) +
		"  " + s.KeyHint.Render(step) + s.Faint.Render(" prev/next")
	return ansi.Truncate(crumb, w, "…") + "\n" + out
}
