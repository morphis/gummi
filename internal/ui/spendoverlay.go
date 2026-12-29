package ui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/fleetrun"
	"github.com/morphis/gummi/internal/ui/theme"
	"github.com/morphis/gummi/internal/webapi"
)

type spendReportMsg struct {
	preset int
	report *fleetrun.Report
	err    error
}

var spendWindowLabels = []string{"6h", "24h", "7d", "30d", "All"}

// spendOverlayDialog is the workspace-level Spend overview (shortcut S),
// mirroring gummi web's Spend page: window selector, 4-card KPI strip,
// near-budget callout, and per-session bar breakdown with direct u-raise and
// enter-jump.
type spendTabHit struct {
	x1, x2 int
	preset int
}

type spendOverlayDialog struct {
	shell    *Shell
	preset   int
	cursor   int
	report   *fleetrun.Report
	loading  bool
	err      error
	rowItems []int // local Y -> entry index (-1 for chrome)
	tabHits  []spendTabHit
}

func newSpendOverlayDialog(m *Shell, preset int, cached *fleetrun.Report) *spendOverlayDialog {
	return &spendOverlayDialog{
		shell:   m,
		preset:  clamp(preset, 0, len(wsWindows)-1),
		report:  cached,
		loading: cached == nil,
	}
}

// setReport stores a loaded report and clears any loading/error state.
func (d *spendOverlayDialog) setReport(rep *fleetrun.Report) {
	d.report = rep
	d.loading = false
	d.err = nil
}

// setError clears loading and records the error so View displays it instead of
// stale figures under the wrong window label.
func (d *spendOverlayDialog) setError(err error) {
	d.report = nil
	d.loading = false
	d.err = err
}

func (*spendOverlayDialog) ID() string { return "spend" }

type spendSessionEntry struct {
	id       domain.SessionID
	title    string
	spent    float64
	envelope int
	pct      int
	status   string
	near     bool
}

func (d *spendOverlayDialog) entries() []spendSessionEntry {
	m := d.shell
	var out []spendSessionEntry
	for _, r := range m.rows {
		sp, live := m.envelopeSpend(r.F)
		spent := sp.CreditEquivalent()
		if live > 0 {
			spent = live
		}
		if spent <= 0 && r.F.Budget.Envelope <= 0 {
			continue
		}
		pct := 0
		near := false
		if r.F.Budget.Envelope > 0 {
			pct = int((spent / float64(r.F.Budget.Envelope)) * 100)
			near = pct >= 90
		}
		wr := m.webRow(r)
		status := string(wr.Status)
		switch wr.Status {
		case webapi.StatusNeeds:
			status = "needs you"
		case webapi.StatusIdle:
			status = "open"
		}
		out = append(out, spendSessionEntry{
			id:       r.F.ID,
			title:    sanitize(r.F.Title),
			spent:    spent,
			envelope: r.F.Budget.Envelope,
			pct:      pct,
			status:   status,
			near:     near,
		})
	}
	slices.SortStableFunc(out, func(a, b spendSessionEntry) int {
		if a.near != b.near {
			if a.near {
				return -1
			}
			return 1
		}
		if a.spent > b.spent {
			return -1
		}
		if a.spent < b.spent {
			return 1
		}
		return 0
	})
	return out
}

func (d *spendOverlayDialog) HandleKey(key tea.KeyPressMsg) (bool, tea.Cmd) {
	items := d.entries()
	switch key.String() {
	case "esc", "S", "q":
		return true, nil
	case "up", "k":
		if d.cursor > 0 {
			d.cursor--
		}
		return false, nil
	case "down", "j":
		if d.cursor < len(items)-1 {
			d.cursor++
		}
		return false, nil
	case "[", "left", "h":
		if d.preset > 0 {
			d.preset--
			d.report = nil
			d.err = nil
			d.loading = true
			return false, d.shell.fetchSpendReportCmd(d.preset)
		}
		return false, nil
	case "]", "right", "l":
		if d.preset < len(wsWindows)-1 {
			d.preset++
			d.report = nil
			d.err = nil
			d.loading = true
			return false, d.shell.fetchSpendReportCmd(d.preset)
		}
		return false, nil
	case "u":
		if len(items) > 0 {
			e := items[clamp(d.cursor, 0, len(items)-1)]
			if r, ok := d.shell.rowByID(e.id); ok {
				if n := envelopeRefusal(r); n != nil {
					d.shell.notice = *n
					return false, nil
				}
				sp, live := d.shell.envelopeSpend(r.F)
				d.shell.Overlay.Push(newEnvelopeDialog(r.F, func(to int) tea.Cmd {
					return d.shell.setEnvelope(r.F.ID, to)
				}).withSpend(sp, live))
			}
		}
		return false, nil
	case "enter":
		if len(items) > 0 {
			e := items[clamp(d.cursor, 0, len(items)-1)]
			return true, d.shell.jumpToSession(e.id)
		}
		return true, nil
	}
	return false, nil
}

func (d *spendOverlayDialog) HandleMouse(msg tea.MouseMsg, localX, localY int) (bool, tea.Cmd) {
	items := d.entries()
	switch m := msg.(type) {
	case tea.MouseWheelMsg:
		switch m.Button {
		case tea.MouseWheelUp:
			if d.cursor > 0 {
				d.cursor--
			}
		case tea.MouseWheelDown:
			if d.cursor < len(items)-1 {
				d.cursor++
			}
		}
	case tea.MouseClickMsg:
		if m.Button != tea.MouseLeft {
			return false, nil
		}
		if localY == 1 {
			for _, th := range d.tabHits {
				if localX >= th.x1 && localX < th.x2 && th.preset != d.preset {
					d.preset = th.preset
					d.report = nil
					d.err = nil
					d.loading = true
					return false, d.shell.fetchSpendReportCmd(d.preset)
				}
			}
		}
		if localY >= 0 && localY < len(d.rowItems) {
			if idx := d.rowItems[localY]; idx >= 0 && idx < len(items) {
				d.cursor = idx
				return true, d.shell.jumpToSession(items[idx].id)
			}
		}
	}
	return false, nil
}

func (d *spendOverlayDialog) View(s *theme.Styles, w, h int) string {
	boxW := min(max(w-4, 52), 108)
	innerW := max(boxW-2, 24)
	bdr := s.Base.Foreground(s.Theme.AccentLine)
	sep := s.Separator
	wrapPanel := func(str string) string {
		return bdr.Render("│") + s.FillPanel(str, innerW) + bdr.Render("│")
	}
	wrapSunk := func(str string) string {
		return bdr.Render("│") + s.FillSunk(str, innerW) + bdr.Render("│")
	}

	// Header with window tabs.
	var tabs []string
	for i, lbl := range spendWindowLabels {
		if i == d.preset {
			tabs = append(tabs, s.TagRec.Render("["+lbl+"]"))
		} else {
			tabs = append(tabs, s.Faint.Render("["+lbl+"]"))
		}
	}
	hLeft := " " + s.DialogTitle.Render("Workspace Spend · "+d.shell.workspaceName())
	hRight := strings.Join(tabs, " ") + " "
	showAllTabs := ansi.StringWidth(hLeft)+ansi.StringWidth(hRight)+2 <= innerW
	if !showAllTabs {
		hRight = s.TagRec.Render("["+spendWindowLabels[d.preset]+"]") + " "
	}
	hGap := max(innerW-ansi.StringWidth(hLeft)-ansi.StringWidth(hRight), 1)
	d.tabHits = nil
	if showAllTabs {
		// Left border is 1 cell wide, then hLeft + hGap before the tabs.
		tx := 1 + ansi.StringWidth(hLeft) + hGap
		for i := range spendWindowLabels {
			tw := ansi.StringWidth(tabs[i])
			d.tabHits = append(d.tabHits, spendTabHit{x1: tx, x2: tx + tw, preset: i})
			tx += tw + 1
		}
	}

	items := d.entries()
	if len(items) > 0 {
		d.cursor = clamp(d.cursor, 0, len(items)-1)
	} else {
		d.cursor = 0
	}

	// Compute summary numbers (prefer loaded fleetrun report when available).
	windowTotal := 0.0
	activeSessions := len(items)
	if d.report != nil {
		windowTotal = d.report.Credits
		activeSessions = len(d.report.Lanes)
	} else {
		for _, it := range items {
			windowTotal += it.spent
		}
	}
	todayTotal := d.shell.today.credits
	nearCount := 0
	nearName := ""
	for _, it := range items {
		if it.near {
			nearCount++
			if nearName == "" {
				nearName = fmt.Sprintf("%s (%d%%)", ansi.Truncate(it.title, 18, "…"), it.pct)
			}
		}
	}

	// Summary KPI strip (1 compact row when narrow, 2-line rich KPI strip when wide).
	out := []string{
		bdr.Render("╭" + strings.Repeat("─", innerW) + "╮"),
		wrapPanel(hLeft + strings.Repeat(" ", hGap) + hRight),
		bdr.Render("├") + sep.Render(strings.Repeat("─", innerW)) + bdr.Render("┤"),
	}

	winLbl := strings.ToUpper(spendWindowLabels[d.preset])
	kpi1 := s.Muted.Render(winLbl+": ") + s.Base.Bold(true).Render(domain.FormatDollars(windowTotal)) + s.Faint.Render(fmt.Sprintf(" (%d sessions)", activeSessions))
	kpi2 := s.Muted.Render("TODAY: ") + s.Base.Bold(true).Render(domain.FormatDollars(todayTotal))
	kpi3 := s.Muted.Render("NEAR BUDGET: ") + s.Faint.Render("none")
	if nearCount > 0 {
		kpi3 = s.TagNeeds.Render(fmt.Sprintf("NEAR BUDGET: %d · %s", nearCount, nearName))
	}
	summary := " " + kpi1 + "   " + kpi2 + "   " + kpi3
	if d.err != nil {
		summary = " " + s.Error.Render("Error loading "+winLbl+" spend: "+sanitize(d.err.Error()))
	} else if d.loading {
		summary = " " + s.Muted.Render(winLbl+": ") + s.Faint.Render("loading…") + "   " + kpi2 + "   " + kpi3
	}
	out = append(out, wrapSunk(ansi.Truncate(summary, innerW, "…")))
	if d.report != nil && len(d.report.ByModel) > 0 {
		var mParts []string
		for i, bm := range d.report.ByModel {
			if i >= 3 {
				break
			}
			_, _, short := formatModelDisplay("", bm.Name)
			mParts = append(mParts, s.Subtle.Render(short)+" "+s.Muted.Render(domain.FormatDollars(bm.Credits)))
		}
		out = append(out, wrapSunk(" "+s.Faint.Render("BY MODEL  ")+strings.Join(mParts, s.Faint.Render("  ·  "))))
	}
	out = append(out, bdr.Render("├")+sep.Render(strings.Repeat("─", innerW))+bdr.Render("┤"))
	d.rowItems = make([]int, len(out))
	for i := range d.rowItems {
		d.rowItems[i] = -1
	}

	// Per-session breakdown rows with Unicode progress bars.
	maxRows := max(min(h-10, 12), 3)
	if len(items) == 0 {
		out = append(out, wrapPanel("  "+s.Faint.Render("No session spend recorded yet.")))
		d.rowItems = append(d.rowItems, -1)
	} else {
		start, end := listWindow(len(items), d.cursor, maxRows)
		barW := 14
		if innerW < 70 {
			barW = 8
		}
		titleW := min(max(innerW-barW-36, 14), 30)
		for i := start; i < end; i++ {
			it := items[i]
			isSel := i == d.cursor
			ring := s.Accent.Render(budgetRingGlyph(it.pct))
			if it.near {
				ring = s.Warning.Render("◕")
			}
			tStyle := s.Subtle
			if isSel {
				tStyle = s.Base.Bold(true)
			}
			title := padRight(tStyle.Render(ansi.Truncate(it.title, titleW, "…")), titleW)
			bar := renderProgressBar(s, it.pct, barW, it.near)
			amt := domain.FormatDollars(it.spent)
			if it.envelope > 0 {
				amt += " / " + compactDollars(float64(it.envelope))
			}
			amtStyle := s.Muted
			if it.near {
				amtStyle = s.Warning.Bold(true)
			}
			amtCell := padRight(amtStyle.Render(amt), 15)
			note := s.Faint.Render(fmt.Sprintf("%s · %d%%", it.status, it.pct))
			if it.envelope == 0 {
				note = s.Faint.Render(it.status)
			} else if it.near {
				note = s.Warning.Render("near limit · u raise")
			}
			right := ""
			if isSel && innerW >= 78 {
				right = " " + s.BandTextDim.Render("↵ open") + " "
			}
			left := " " + ring + " " + title + " " + bar + " " + amtCell + " " + note
			avail := max(innerW-ansi.StringWidth(right), 8)
			left = ansi.Truncate(left, avail, "…")
			gap := max(innerW-ansi.StringWidth(left)-ansi.StringWidth(right), 0)
			row := left + strings.Repeat(" ", gap) + right
			if isSel {
				out = append(out, bdr.Render("│")+s.Band(row, innerW, true)+bdr.Render("│"))
			} else {
				out = append(out, wrapPanel(row))
			}
			d.rowItems = append(d.rowItems, i)
		}
	}

	fLeft := " " + s.KeyHint.Render("[/]") + " " + s.Faint.Render("window · ") +
		s.KeyHint.Render("↑↓") + " " + s.Faint.Render("select · ") +
		s.KeyHint.Render("u") + " " + s.Faint.Render("raise · ") +
		s.KeyHint.Render("↵") + " " + s.Faint.Render("open")
	fRight := s.KeyHint.Render("esc") + " " + s.Faint.Render("back") + " "
	if ansi.StringWidth(fLeft)+ansi.StringWidth(fRight)+2 > innerW {
		fRight = ""
	}
	fGap := max(innerW-ansi.StringWidth(fLeft)-ansi.StringWidth(fRight), 1)
	out = append(out,
		bdr.Render("├")+sep.Render(strings.Repeat("─", innerW))+bdr.Render("┤"),
		wrapPanel(fLeft+strings.Repeat(" ", fGap)+fRight),
		bdr.Render("╰"+strings.Repeat("─", innerW)+"╯"),
	)
	return strings.Join(out, "\n")
}

// renderProgressBar draws a pure Unicode block meter (█/░), amber when near limit.
func renderProgressBar(s *theme.Styles, pct, width int, near bool) string {
	if width <= 0 {
		return ""
	}
	clamped := clamp(pct, 0, 100)
	filled := (clamped * width) / 100
	if clamped > 0 && filled == 0 {
		filled = 1
	}
	fillStyle := s.Accent
	if near {
		fillStyle = s.Warning
	}
	return fillStyle.Render(strings.Repeat("█", filled)) + s.Faint.Render(strings.Repeat("░", width-filled))
}

func (m *Shell) openSpendOverlay() tea.Cmd {
	preset := m.spendWindow
	if preset == 0 && m.spendReport == nil {
		preset = 2 // default to 7d ("This week") matching web Spend page
	}
	m.spendWindow = preset
	m.Overlay.Push(newSpendOverlayDialog(m, preset, m.spendReport))
	return m.fetchSpendReportCmd(preset)
}

func (m *Shell) fetchSpendReportCmd(preset int) tea.Cmd {
	if m.remote != nil {
		return m.remoteFetchSpendReportCmd(preset)
	}
	if m.store == nil {
		return nil
	}
	p := clamp(preset, 0, len(wsWindows)-1)
	dur := wsWindows[p]
	now := m.now()
	var from time.Time
	if dur > 0 {
		from = now.Add(-dur)
	}
	store := m.store
	rows := append([]sessionRow(nil), m.rows...)
	children := m.children
	busy := m.workspaceBusy()
	eng := m.engine
	return func() tea.Msg {
		rep, err := buildFleetReport(context.Background(), store, rows, children, fleetrun.Window{From: from, To: now}, now, busy, curatorRuns(eng))
		return spendReportMsg{preset: p, report: rep, err: err}
	}
}
