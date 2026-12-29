package ui

import (
	"fmt"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/ui/theme"
	"github.com/morphis/gummi/internal/webapi"
)

// rowGroup is which of the workspace's three domain groups a row sits in:
// open, closed, or retired workflow rows left in an old database.
type rowGroup int

const (
	groupOpen rowGroup = iota
	groupDone
	groupRetired
)

// rowGroups are the workspace's domain groups in display order.
var rowGroups = []rowGroup{groupOpen, groupDone, groupRetired}

// groupOfRow is the domain group f sits in.
func groupOfRow(f domain.Session) rowGroup {
	switch {
	case !f.IsFreeform():
		return groupRetired
	case f.Stage == domain.StageDone:
		return groupDone
	}
	return groupOpen
}

// priorityGroup is the triage display bucket matching gummi web's rail:
// NEEDS YOU -> RUNNING -> OPEN -> DONE -> RETIRED.
type priorityGroup int

const (
	prioNeeds priorityGroup = iota
	prioRunning
	prioOpen
	prioDone
	prioRetired
)

var priorityGroups = []priorityGroup{prioNeeds, prioRunning, prioOpen, prioDone, prioRetired}

var priorityLabel = map[priorityGroup]string{
	prioNeeds:   "NEEDS YOU",
	prioRunning: "RUNNING",
	prioOpen:    "OPEN",
	prioDone:    "DONE",
	prioRetired: "RETIRED",
}

func (m *Shell) priorityOfRow(r sessionRow) priorityGroup {
	switch groupOfRow(r.F) {
	case groupRetired:
		return prioRetired
	case groupDone:
		return prioDone
	}
	if _, needs := m.inbox.get(r.F.ID); needs {
		return prioNeeds
	}
	if m.sessionBusy(r) || m.teamActivity(r).Working > 0 {
		return prioRunning
	}
	return prioOpen
}

// sessionGlyph is the session marker, readable by shape as well as colour:
// a filled circle for open, a checkmark for closed, and an empty circle for
// a retired row.
func (m *Shell) sessionGlyph(f domain.Session) string {
	s := m.styles
	switch groupOfRow(f) {
	case groupDone:
		return s.Success.Render("✓")
	case groupRetired:
		return s.Faint.Render("○")
	}
	return s.Faint.Render("●")
}

// sessionBusy reports whether a session has a real busy source: a turn is
// being sent or its session is mid-turn / auditing.
func (m *Shell) sessionBusy(r sessionRow) bool {
	if m.turnSending[r.F.ID] != "" {
		return true
	}
	return m.freeformTurnBusy(r)
}

func (m *Shell) freeformTurnBusy(r sessionRow) bool {
	if !r.F.IsFreeform() {
		return false
	}
	if m.remote != nil {
		return m.remoteRowBusy(r.F.ID)
	}
	if m.engine == nil {
		return false
	}
	ff := m.engine.Freeform(r.F.ID)
	if ff == nil {
		return false
	}
	busy, auditing := ff.BusyOrAuditing()
	return busy || auditing
}

func (m *Shell) freeformObjective(r sessionRow) *domain.Objective {
	if !r.F.IsFreeform() {
		return nil
	}
	if m.remote != nil {
		if snap, ok := m.remoteSessionSnap(r.F.ID); ok && snap.Objective != nil {
			return snap.Objective
		}
		if wr, ok := m.remote.rows[r.F.ID]; ok && wr.Objective != "" {
			return &domain.Objective{State: domain.ObjectiveState(wr.Objective)}
		}
		return nil
	}
	if m.engine == nil {
		return nil
	}
	if ff := m.engine.Freeform(r.F.ID); ff != nil {
		return ff.Objective()
	}
	return nil
}

func (m *Shell) freeformWatching(r sessionRow) bool {
	if !r.F.IsFreeform() {
		return false
	}
	if m.remote != nil {
		return m.remoteRowWatching(r.F.ID)
	}
	if m.engine == nil {
		return false
	}
	ff := m.engine.Freeform(r.F.ID)
	return ff != nil && ff.Watching()
}

// needsAttention reports whether a session has a pending item in the
// needs-attention queue and its glyph.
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
		return s.Warning.Render("●")
	case attnBudget:
		return s.Warning.Render("$")
	default:
		return s.Warning.Render("●")
	}
}

// isNearBudget reports whether a budgeted session has reached >= 90% of its envelope.
func (m *Shell) isNearBudget(f domain.Session) bool {
	if r, ok := m.rowByID(f.ID); ok && r.DispatchedBy != "" {
		return false
	}
	if f.Budget.Envelope <= 0 {
		return false
	}
	sp, live := m.envelopeSpend(f)
	spent := sp.CreditEquivalent()
	if live > 0 {
		spent = live
	}
	return spent/float64(f.Budget.Envelope) >= 0.90
}

// sessionLine renders one session row for the full-width session list (used on
// compact <100 col terminals and list views), matching the web UI: no type
// badge column, priority status glyph, title, and right-aligned spend + age.
func (m *Shell) sessionLine(r sessionRow, shortcut int, selected, paneFocused bool, w int) string {
	s := m.styles
	wr := m.webRow(r)
	isNeeds := wr.Status == webapi.StatusNeeds
	isRun := wr.Status == webapi.StatusRunning
	isDone := wr.Status == webapi.StatusDone || wr.Status == webapi.StatusRetired
	nested := m.nestedRows[r.F.ID]

	faint := s.Faint
	if selected {
		faint = s.BandTextDim
	}

	// Leading cursor / shortcut slot.
	cursor := faint.Render(shortcutLabel(shortcut))
	if selected {
		if paneFocused {
			cursor = s.SelMarker.Render("▸")
		} else {
			cursor = s.SelMarkerDim.Render("▸")
		}
	}

	// Status glyph (amber for needs-you, blue spinner for running, green ✓ for done).
	glyph := m.sessionGlyph(r.F)
	switch {
	case isNeeds:
		glyph = s.Warning.Render("●")
	case isRun:
		glyph = s.Info.Bold(true).Render(m.spinnerGlyph(m.motionEnabled))
	}

	nest := " "
	if nested {
		nest = s.Faint.Render("└") + " "
	}

	// Right-aligned metadata: budget/spend (amber when >=90%), schedule, or age.
	var metaParts []string
	if m.isNearBudget(r.F) {
		sp, live := m.envelopeSpend(r.F)
		spent := sp.CreditEquivalent()
		if live > 0 {
			spent = live
		}
		metaParts = append(metaParts, s.Warning.Render(compactDollars(spent)+"/"+compactDollars(float64(r.F.Budget.Envelope))))
	} else {
		if sp, live := m.envelopeSpend(r.F); !sp.Zero() || live > 0 {
			metaParts = append(metaParts, faint.Render(spendTick(sp, live)))
		}
		if wr.Schedule != nil && !isDone {
			metaParts = append(metaParts, faint.Render("↻ "+wr.Schedule.Cadence))
		} else if age := compactAge(m.now(), wr.ActiveAt); age != "" {
			metaParts = append(metaParts, faint.Render(age))
		}
	}
	right := ""
	if len(metaParts) > 0 {
		right = " " + strings.Join(metaParts, faint.Render(" · ")) + " "
	}

	// Optional busy word, parent/child, objective, or retired type hint inline.
	extra := ""
	if isRun {
		extra = " " + s.Info.Render(m.sessionBusyWord(r))
	} else if !nested && r.Dispatched > 0 {
		extra = " " + faint.Render(fmt.Sprintf("%d started", r.Dispatched))
	} else if o := m.freeformObjective(r); o != nil {
		extra = " " + s.Info.Render("◆") + " " + faint.Render("objective "+string(o.State))
	} else if ta := m.teamActivity(r); ta.HasTeam {
		label := "◈ " + ta.Kind
		mark := faint.Render(label)
		if ta.Working > 0 {
			mark = s.Info.Render(label)
		}
		extra = " " + mark + " " + faint.Render("· "+ta.Summary)
	} else if wr.Status == webapi.StatusWatching {
		extra = " " + s.Info.Render("◎") + " " + faint.Render("watching")
	} else if r.F.LandedSHA != "" {
		extra = " " + s.Success.Render("landed")
	} else if !r.F.IsFreeform() {
		extra = " " + faint.Render(r.F.TypeName())
	}

	prefix := " " + cursor + " " + nest + glyph + " "
	if !nested {
		prefix = " " + cursor + " " + glyph + " "
	}

	titleStyle := s.SessionTitle
	if isDone {
		titleStyle = s.Muted
	} else if selected || isRun {
		titleStyle = s.Base.Bold(true)
	}

	// Shed extra/right if ultra-narrow.
	if ansi.StringWidth(prefix+extra+right) > w-8 {
		extra = ""
	}
	if ansi.StringWidth(prefix+right) > w-8 {
		right = ""
	}

	titleRoom := max(w-ansi.StringWidth(prefix)-ansi.StringWidth(extra)-ansi.StringWidth(right), 4)
	title := titleStyle.Render(ansi.Truncate(sanitize(r.F.Title), titleRoom, "…"))
	left := prefix + title + extra
	gap := max(w-ansi.StringWidth(left)-ansi.StringWidth(right), 0)
	line := ansi.Truncate(left+strings.Repeat(" ", gap)+right, w, "…")

	switch {
	case isNeeds:
		return s.NeedsBand(line, w, selected)
	case selected:
		return s.Band(line, w, paneFocused)
	default:
		return s.FillPanel(line, w)
	}
}

// workspaceGlyphLegend explains the workspace row's glyph vocabulary.
func workspaceGlyphLegend() [][2]string {
	return [][2]string{
		{"● ⠋ ✓ ○", "open · running · done · retired"},
		{"● ✗ $", "needs you: question · run failure · budget"},
		{"◔ ◕", "session budget · amber at ≥90%"},
	}
}

// spendTick is the compact cost marker on a session.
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

func shortcutLabel(n int) string {
	if n >= 1 && n <= 9 {
		return string(rune('0' + n))
	}
	return "·"
}

// workspaceCounts summarizes the workspace for the bottom status bar.
func (m *Shell) workspaceCounts() string {
	if len(m.rows) == 0 {
		return "No sessions yet"
	}
	counts := map[rowGroup]int{}
	for _, r := range m.rows {
		if r.TeamChild && m.priorityOfRow(r) != prioNeeds {
			continue
		}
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

var groupWord = map[rowGroup]string{groupOpen: "open", groupDone: "done", groupRetired: "retired"}

// openSession opens the selected session's thread view and focuses its composer.
func (m *Shell) openSession() tea.Cmd {
	r, ok := m.selected()
	if !ok {
		return nil
	}
	m.clearTransientNotice()
	m.resetCompletions()
	m.resetHistory()
	if m.draftActive {
		m.draftText = m.threadInput.Value()
	}
	m.draftActive = false
	m.sessionOpen = true
	m.railFocused = false
	m.actionCursor = 0
	m.actionsExpanded = false
	m.threadScroll = 0
	m.loadThreadDraft(r.F.ID)
	m.focusThreadInput()
	return m.loadSessionEvents(r.F.ID)
}

// leaveSession leaves the active session composer: on wide terminals with the
// rail visible, focus shifts cleanly to the rail while keeping the split
// preview alive; on compact terminals (<100 cols), it returns to the full-screen
// session list.
func (m *Shell) leaveSession() tea.Cmd {
	m.clearTransientNotice()
	m.resetCompletions()
	m.resetHistory()
	if r, ok := m.selected(); ok {
		m.saveThreadDraft(r.F.ID)
	}
	if m.railVisible() {
		m.railFocused = true
		m.threadInput.Blur()
		m.blurActions()
		return nil
	}
	m.sessionOpen = false
	m.railFocused = false
	m.threadInput.Blur()
	m.blurActions()
	if m.remote != nil {
		return m.remoteSyncFocusCmd()
	}
	return nil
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
	m.threadInput.CursorEnd()
}

func (m *Shell) stepSession(delta int) tea.Cmd {
	if m.draftActive {
		m.draftText = m.threadInput.Value()
		m.draftActive = false
		m.sessionOpen = true
		if delta < 0 {
			m.moveSel(-1)
		}
		return m.arriveOnSession()
	}
	if from, ok := m.selected(); ok {
		m.saveThreadDraft(from.F.ID)
	}
	m.moveSel(delta)
	return m.arriveOnSession()
}

func (m *Shell) jumpToSession(id domain.SessionID) tea.Cmd {
	at := -1
	for i := range m.rows {
		if m.rows[i].F.ID == id {
			at = i
			break
		}
	}
	if at < 0 {
		return nil
	}
	if m.draftActive {
		m.draftText = m.threadInput.Value()
		m.draftActive = false
	} else if from, ok := m.selected(); ok && from.F.ID != id {
		m.saveThreadDraft(from.F.ID)
	}
	m.sel = at
	m.railFocused = false
	if !m.sessionOpen {
		notice := m.notice
		cmd := m.openSession()
		m.notice = notice
		return cmd
	}
	return m.arriveOnSession()
}

func (m *Shell) arriveOnSession() tea.Cmd {
	m.resetCompletions()
	m.resetHistory()
	m.actionCursor = 0
	m.actionsExpanded = false
	m.threadScroll = 0
	r, ok := m.selected()
	if !ok {
		return nil
	}
	m.loadThreadDraft(r.F.ID)
	if !m.railFocused {
		m.focusThreadInput()
	}
	return m.loadSessionEvents(r.F.ID)
}

// sessionListKey handles navigation between the session list / rail and an
// open session page.
func (m *Shell) sessionListKey(key string) (tea.Cmd, bool) {
	if m.railFocused || !m.sessionOpen {
		switch key {
		case "f":
			m.toggleArchive()
			return nil, true
		case "enter", "right", "l", "/":
			return m.openSession(), true
		case "esc":
			if m.railFocused {
				if m.draftActive {
					m.railFocused = false
					m.threadInput.Focus()
					return nil, true
				}
				if m.sessionOpen {
					m.railFocused = false
					m.focusThreadInput()
					return nil, true
				}
			}
		case "j", "down":
			m.moveSel(1)
			if m.railFocused && m.sessionOpen {
				return m.arriveOnSession(), true
			}
			return nil, true
		case "k", "up":
			m.moveSel(-1)
			if m.railFocused && m.sessionOpen {
				return m.arriveOnSession(), true
			}
			return nil, true
		}
		return nil, false
	}
	switch key {
	case "esc", "left":
		return m.leaveSession(), true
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
	case "alt+o", "ctrl+e", "f3":
		m.threadOutputs = !m.threadOutputs
		return nil, true
	case "alt+t", "f10":
		m.toggleTodos()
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
	group    priorityGroup
	count    int
	session  bool
	row      int
	shortcut int
	note     string
	fold     bool
}

func (m *Shell) sessionListEntries() []sessionListEntry {
	var out []sessionListEntry
	order, nested, prios := m.displayOrderNestedWithPrios()
	m.nestedRows = map[domain.SessionID]bool{}

	// Pre-count visible items per priority group for clean header badges.
	groupCounts := [5]int{}
	for _, idx := range order {
		g := prios[idx]
		if parent, ok := nested[idx]; ok {
			g = prios[parent]
		}
		groupCounts[g]++
	}
	archCount := m.archiveCount()
	if !m.archiveOpen && archCount > 0 {
		groupCounts[prioDone] += archCount
	}

	var last priorityGroup
	haveLast := false
	doneEmitted := false
	for i, idx := range order {
		g := prios[idx]
		if parent, ok := nested[idx]; ok {
			g = prios[parent]
			m.nestedRows[m.rows[idx].F.ID] = true
		}
		if !haveLast || g != last {
			if haveLast {
				out = append(out, sessionListEntry{})
			}
			out = append(out, sessionListEntry{
				header: priorityLabel[g],
				group:  g,
				count:  groupCounts[g],
			})
			last = g
			haveLast = true
			if g == prioDone {
				doneEmitted = true
			}
		}
		out = append(out, sessionListEntry{session: true, row: idx, shortcut: i + 1})
		if it, waiting := m.inbox.get(m.rows[idx].F.ID); waiting {
			note := cleanNeedsLine(it.Text)
			if note != "" {
				out = append(out, sessionListEntry{note: note})
			}
		}
	}

	// Fold row under DONE when archived sessions exist.
	if archCount > 0 {
		if !doneEmitted {
			if haveLast {
				out = append(out, sessionListEntry{})
			}
			out = append(out, sessionListEntry{
				header: priorityLabel[prioDone],
				group:  prioDone,
				count:  groupCounts[prioDone],
			})
		}
		foldText := fmt.Sprintf("▸ Show %d earlier (f)", archCount)
		if m.archiveOpen {
			foldText = fmt.Sprintf("▾ Hide %d earlier (f)", archCount)
		}
		out = append(out, sessionListEntry{header: foldText, fold: true})
	}
	return out
}

func (m *Shell) sessionListView(w, h int) string {
	if w <= 0 || h <= 0 {
		return ""
	}
	s := m.styles
	if len(m.rows) == 0 {
		return m.draftView(w, h)
	}

	entries := m.sessionListEntries()
	sel := 0
	for i, e := range entries {
		if e.session && e.row == m.sel {
			sel = i
			break
		}
	}
	body := max(h, 1)
	scrolls := len(entries) > body
	if scrolls {
		body = max(h-2, 1)
	}
	start, end := listWindow(len(entries), sel, body)

	var lines []string
	if scrolls {
		lines = append(lines, s.FillPanel(scrollNote(s.Faint.Render, "↑", start), w))
	}
	for _, e := range entries[start:end] {
		lineY := m.mainOriginY + len(lines)
		if !e.session {
			switch {
			case e.note != "":
				sub := "     " + s.Warning.Render(ansi.Truncate(sanitize(e.note), max(w-6, 8), "…"))
				lines = append(lines, s.FillPanel(sub, w))
			case e.fold:
				m.addHit(uv.Rect(m.mainOriginX, lineY, w, 1), hitFoldEarlier, 0)
				lines = append(lines, s.FillPanel(" "+s.Faint.Render(e.header), w))
			case e.header == "":
				lines = append(lines, s.FillPanel("", w))
			default:
				lines = append(lines, s.FillPanel(renderRailGroupHeader(s, e.group, e.header, e.count, w), w))
			}
			continue
		}
		m.addHit(uv.Rect(m.mainOriginX, lineY, w, 1), hitSessionRow, e.row)
		lines = append(lines, m.sessionLine(m.rows[e.row], e.shortcut, e.row == m.sel, m.workspacePaneFocused(), w))
	}
	if scrolls {
		lines = append(lines, s.FillPanel(scrollNote(s.Faint.Render, "↓", len(entries)-end), w))
	}
	for len(lines) < h {
		lines = append(lines, s.FillPanel("", w))
	}
	if len(lines) > h {
		lines = lines[:h]
	}
	return strings.Join(lines, "\n")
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

// sessionPageView renders the selected session's thread cleanly into w×h
// (no old breadcrumb line — identity, status, and budget sit in the 2-line
// session header and 1-line top bar).
func (m *Shell) sessionPageView(w, h int) string {
	if _, ok := m.selected(); !ok {
		return m.sessionListView(w, h)
	}
	return m.threadView(w, h)
}
