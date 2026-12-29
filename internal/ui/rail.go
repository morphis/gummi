package ui

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/ui/theme"
	"github.com/morphis/gummi/internal/webapi"
)

// The session rail: the workspace's sessions in a priority-grouped left column
// beside the draft or active session thread — matching gummi web's desktop rail.
// Appears automatically on terminals >= 100 columns unless Focus Mode (alt+[)
// collapses it.
const (
	railWidth   = 32
	railMinMain = 68
	// maxReadWidth caps the centered conversation column when the rail is hidden.
	maxReadWidth = 96
)

// railWanted reports whether the frame should carve a left session rail:
// sessions exist, Focus Mode is off, and we are showing a session, draft, or
// focused rail on a wide terminal.
func (m *Shell) railWanted() bool {
	if len(m.rows) == 0 || m.focusMode {
		return false
	}
	return m.sessionOpen || m.draftActive || m.railFocused
}

// railVisible reports whether the rail actually fits at the current width.
func (m *Shell) railVisible() bool {
	return m.railWanted() && m.width >= railWidth+railMinMain
}

// compactMode reports whether the terminal is too narrow for the split rail.
func (m *Shell) compactMode() bool {
	return m.width > 0 && m.width < railWidth+railMinMain
}

// railView draws the left rail w wide and h tall: "+ New session" pinned at the
// top, priority-grouped sessions (NEEDS YOU, RUNNING, OPEN, DONE, RETIRED) in
// the scrollable middle, and "Spend this week" pinned at the bottom.
func (m *Shell) railView(w, h int) string {
	if w <= 0 || h <= 0 {
		return ""
	}
	s := m.styles
	inner := max(w-1, 1)
	rule := s.Separator.Render("│")
	paint := func(str string) string {
		return s.FillBase(str, inner) + s.FillBase(rule, 1)
	}
	paintRaw := func(filledInner string) string {
		return filledInner + s.FillBase(rule, 1)
	}

	// Top: "+ New session" row + subtle divider.
	var top []string
	newActive := m.draftActive && !m.railFocused
	newLeft := " " + s.AccentBold.Render("+") + " " + s.Subtle.Render("New session")
	if newActive {
		newLeft = s.AccentBold.Render("▎") + s.AccentBold.Render("+") + " " + s.Base.Bold(true).Render("New session")
	}
	newRight := s.Faint.Render("n") + " "
	gap := max(inner-ansi.StringWidth(newLeft)-ansi.StringWidth(newRight), 1)
	newLine := newLeft + strings.Repeat(" ", gap) + newRight
	if newActive {
		top = append(top, paintRaw(s.Band(newLine, inner, true)))
	} else {
		top = append(top, paint(newLine))
	}
	m.addHit(uv.Rect(0, m.railOriginY, inner, 1), hitNewSession, 0)
	if h >= 6 {
		top = append(top, paint(s.Separator.Render(strings.Repeat("─", inner))))
	}

	// Bottom: "Spend this week" footer (pinned when terminal has room).
	var foot []string
	if h >= 8 {
		spend := m.weekSpendDisplay()
		fLeft := " " + s.Muted.Render("Spend this week")
		fRight := s.Subtle.Bold(true).Render(spend) + " " + s.Faint.Render("S") + " "
		fgap := max(inner-ansi.StringWidth(fLeft)-ansi.StringWidth(fRight), 1)
		foot = append(foot,
			paint(s.Separator.Render(strings.Repeat("─", inner))),
			paint(fLeft+strings.Repeat(" ", fgap)+fRight),
		)
	}

	// Middle: priority-grouped sessions (virtualized — only visible entries are
	// formatted with webRow/railLines, and keyboard navigation uses smooth
	// keep-in-view scrolling instead of re-centering on every step).
	type railLineMeta struct {
		kind  hitKind
		index int
	}
	entries := m.sessionListEntries()
	offsets := make([]int, len(entries))
	heights := make([]int, len(entries))
	totalRows := 0
	selStart, selEnd := 0, 0
	for i, e := range entries {
		offsets[i] = totalRows
		switch {
		case e.note != "":
			heights[i] = 0
		case e.session:
			hRow := 1
			if m.railRowHasSubLine(e.row) {
				hRow = 2
			}
			heights[i] = hRow
			if !newActive && e.row == m.sel {
				selStart = totalRows
				selEnd = totalRows + hRow
			}
		default:
			heights[i] = 1
		}
		totalRows += heights[i]
	}

	bodyH := max(h-len(top)-len(foot), 0)
	var mid []string
	if bodyH > 0 {
		var start, end int
		maxStart := max(totalRows-bodyH, 0)
		if totalRows <= bodyH {
			start, end = 0, totalRows
			if !m.railScrollPinned {
				m.railScroll = 0
			}
		} else if m.railScrollPinned {
			m.railScroll = clamp(m.railScroll, 0, maxStart)
			start = m.railScroll
			end = min(start+bodyH, totalRows)
		} else {
			start = clamp(m.railScroll, 0, maxStart)
			if selEnd > selStart {
				if selStart < start {
					start = selStart
				} else if selEnd > start+bodyH {
					start = selEnd - bodyH
				}
				start = clamp(start, 0, maxStart)
			}
			m.railScroll = start
			end = min(start+bodyH, totalRows)
		}
		m.hits.railBodyH = bodyH
		m.hits.railRows = totalRows
		m.hits.railStart = start

		var visRows []string
		var visMetas []railLineMeta
		for i, e := range entries {
			eh := heights[i]
			if eh == 0 {
				continue
			}
			eStart := offsets[i]
			eEnd := eStart + eh
			if eEnd <= start {
				continue
			}
			if eStart >= end {
				break
			}
			var rendered []string
			var meta railLineMeta
			switch {
			case e.session:
				selected := !newActive && e.row == m.sel
				rendered = m.railLines(e.row, selected, inner)
				meta = railLineMeta{kind: hitSessionRow, index: e.row}
			case e.fold:
				rendered = []string{paint(" " + s.Faint.Render(e.header))}
				meta = railLineMeta{kind: hitFoldEarlier}
			case e.header == "":
				rendered = []string{paint("")}
			default:
				rendered = []string{paint(renderRailGroupHeader(s, e.group, e.header, e.count, inner))}
			}
			for j, line := range rendered {
				rowIdx := eStart + j
				if rowIdx < start || rowIdx >= end {
					continue
				}
				visRows = append(visRows, line)
				visMetas = append(visMetas, meta)
			}
		}
		if len(visRows) > bodyH {
			visRows = visRows[:bodyH]
			visMetas = visMetas[:bodyH]
		}
		mid = append(mid, visRows...)
		for i, mt := range visMetas {
			if mt.kind != hitNone {
				y := m.railOriginY + len(top) + i
				m.addHit(uv.Rect(0, y, inner, 1), mt.kind, mt.index)
			}
		}
		for len(mid) < bodyH {
			mid = append(mid, paint(""))
		}
	}

	out := make([]string, 0, h)
	out = append(out, top...)
	out = append(out, mid...)
	if len(foot) > 0 {
		spendY := m.railOriginY + len(out) + len(foot) - 1
		if spendY < m.railOriginY+h {
			m.addHit(uv.Rect(0, spendY, inner, 1), hitSpendFooter, 0)
		}
	}
	out = append(out, foot...)
	if len(out) > h {
		out = out[:h]
	}
	for len(out) < h {
		out = append(out, paint(""))
	}
	return strings.Join(out, "\n")
}

// railRowHasSubLine mirrors railLines's sub-line presence check cheaply
// without calling webRow or styling text, so off-screen rail entries pay zero
// formatting cost.
func (m *Shell) railRowHasSubLine(idx int) bool {
	r := m.rows[idx]
	f := r.F
	if !f.IsFreeform() || f.Stage == domain.StageDone {
		return false
	}
	if it, needs := m.inbox.get(f.ID); needs {
		return cleanNeedsLine(it.Text) != ""
	}
	selfBusy := m.sessionBusy(r)
	if selfBusy {
		return true
	}
	ta := m.teamActivity(r)
	if ta.HasTeam && ta.Working > 0 {
		return true
	}
	if r.Schedule != nil {
		return true
	}
	if m.freeformWatching(r) {
		return true
	}
	if ta.HasTeam {
		return false
	}
	return r.LastReply != ""
}

func renderRailGroupHeader(s *theme.Styles, g priorityGroup, label string, count, inner int) string {
	style := s.PaneTitle
	switch g {
	case prioNeeds:
		style = s.Warning.Bold(true)
	}
	left := " " + style.Render(label)
	right := ""
	if count > 0 {
		right = s.Faint.Render(strconv.Itoa(count)) + " "
	}
	gap := max(inner-ansi.StringWidth(left)-ansi.StringWidth(right), 1)
	return left + strings.Repeat(" ", gap) + right
}

// railLines renders one session on the rail in 1–2 lines, matching the web
// rail's shape: status glyph, truncated title, relative age, and a quiet second
// line with question/live tool/last reply preview.
func (m *Shell) railLines(idx int, selected bool, inner int) []string {
	s := m.styles
	r := m.rows[idx]
	wr := m.webRow(r)
	rule := s.FillBase(s.Separator.Render("│"), 1)
	nested := m.nestedRows[r.F.ID]

	isNeeds := wr.Status == webapi.StatusNeeds
	isRun := wr.Status == webapi.StatusRunning
	isDone := wr.Status == webapi.StatusDone || wr.Status == webapi.StatusRetired

	mark := s.Faint.Render("●")
	switch {
	case isNeeds:
		mark = s.Warning.Render("●")
	case isRun:
		mark = s.Info.Bold(true).Render(m.spinnerGlyph(m.motionEnabled))
	case wr.Status == webapi.StatusDone:
		mark = s.Success.Render("✓")
	case wr.Status == webapi.StatusRetired:
		mark = s.Faint.Render("○")
	}

	gutter := " "
	if selected {
		gutter = s.AccentBold.Render("▎")
	}
	lead := gutter + mark + " "
	subIndent := gutter + "  "
	if nested {
		lead = gutter + " " + s.Faint.Render("└") + " " + mark + " "
		subIndent = gutter + "    "
	}

	age := compactAge(m.now(), wr.ActiveAt)
	right := ""
	if age != "" {
		right = " " + s.Faint.Render(age) + " "
	}

	titleStyle := s.SessionTitle
	if selected {
		titleStyle = s.Base.Bold(true)
	} else if isDone {
		titleStyle = s.Muted
	}
	titleW := max(inner-ansi.StringWidth(lead)-ansi.StringWidth(right), 4)
	title := titleStyle.Render(ansi.Truncate(sanitize(r.F.Title), titleW, "…"))
	gap := max(inner-ansi.StringWidth(lead)-ansi.StringWidth(title)-ansi.StringWidth(right), 0)
	line1 := lead + title + strings.Repeat(" ", gap) + right

	// Line 2: question preview, live tool, schedule, or last reply.
	sub := ""
	subStyle := s.Muted
	switch {
	case isNeeds && wr.Needs != nil:
		sub = cleanNeedsLine(wr.Needs.Question)
		subStyle = s.Warning
	case isRun:
		sub = wr.Line
		if sub == "" {
			sub = m.sessionBusyWord(r)
		}
	case wr.Status == webapi.StatusWatching:
		sub = "◎ watching"
	case wr.Schedule != nil && !isDone:
		sub = "↻ " + wr.Schedule.Cadence
		if !wr.Schedule.Next.IsZero() {
			sub += " · " + compactUntil(m.now(), wr.Schedule.Next)
		}
	case !isDone && wr.Line != "":
		sub = wr.Line
	}

	rawLines := []string{line1}
	if sub != "" {
		if selected && !isNeeds && !isRun {
			subStyle = s.BandTextDim
		}
		subW := max(inner-ansi.StringWidth(subIndent)-1, 4)
		rawLines = append(rawLines, subIndent+subStyle.Render(ansi.Truncate(sanitize(oneLineText(sub)), subW, "…")))
	}

	out := make([]string, len(rawLines))
	for i, l := range rawLines {
		var painted string
		switch {
		case isNeeds:
			painted = s.NeedsBand(l, inner, selected)
		case selected:
			painted = s.Band(l, inner, m.railFocused || !m.draftActive)
		default:
			painted = s.FillBase(l, inner)
		}
		out[i] = painted + rule
	}
	return out
}

// cleanNeedsLine formats an inbox text for compact rail display.
func cleanNeedsLine(text string) string {
	t := strings.TrimSpace(sanitize(oneLineText(text)))
	if strings.HasPrefix(strings.ToLower(t), "asks: ") {
		return "Asks: " + strings.TrimSpace(t[6:])
	}
	return t
}

// compactAge formats a timestamp relative to now ("2m", "4h", "Yest", "Mon").
func compactAge(now, at time.Time) string {
	if at.IsZero() {
		return ""
	}
	d := now.Sub(at)
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	case d < 48*time.Hour:
		return "Yest"
	case d < 7*24*time.Hour:
		return at.Format("Mon")
	default:
		return at.Format("Jan 2")
	}
}

// compactUntil formats a future schedule time ("next in 14h").
func compactUntil(now, next time.Time) string {
	d := next.Sub(now)
	if d <= 0 {
		return "due"
	}
	switch {
	case d < time.Hour:
		return fmt.Sprintf("in %dm", max(int(d.Minutes()), 1))
	case d < 24*time.Hour:
		return fmt.Sprintf("in %dh", int(d.Hours()))
	default:
		return fmt.Sprintf("in %dd", int(d.Hours()/24))
	}
}

// weekSpendDisplay returns the formatted 7-day workspace spend for the rail
// footer (falling back to the visible rows' spend before measureToday lands).
func (m *Shell) weekSpendDisplay() string {
	if m.today.measured && m.today.week > 0 {
		return domain.FormatDollars(m.today.week)
	}
	var sum float64
	for _, r := range m.rows {
		sp, live := m.envelopeSpend(r.F)
		if live > 0 {
			sum += live
		} else {
			sum += sp.CreditEquivalent()
		}
	}
	return domain.FormatDollars(sum)
}
