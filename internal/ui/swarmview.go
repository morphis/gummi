package ui

import (
	"context"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/ui/theme"
	"github.com/morphis/gummi/internal/webapi"
)

const (
	swarmTabBoard      = 0
	swarmTabMilestones = 1
	swarmTabMembers    = 2
)

var swarmTabLabels = []string{"1:Board", "2:Milestones", "3:Members"}

type swarmTabHit struct {
	x1, x2 int
	tab    int
}

// swarmOverlayDialog is the lightweight TUI Teamwork/Swarm overlay (g w),
// providing three tabs (Board, Milestones, Members) and Alt+J / J to jump
// straight to the first child/member session waiting on Needs you.
type swarmOverlayDialog struct {
	shell        *Shell
	swarm        webapi.Swarm
	tab          int
	cursor       int
	expandedPost int // post N expanded in full on Board tab (0 = none)
	scroll       int
	rowItems     []int // local Y -> item index (-1 for chrome)
	tabHits      []swarmTabHit
	gPending     bool
}

func newSwarmOverlayDialog(m *Shell, sw webapi.Swarm) *swarmOverlayDialog {
	return &swarmOverlayDialog{
		shell: m,
		swarm: sw,
		tab:   swarmTabBoard,
	}
}

func (*swarmOverlayDialog) ID() string { return "swarm" }

func (d *swarmOverlayDialog) hasTeamwork() bool {
	return d.swarm.Teamwork != nil
}

func (d *swarmOverlayDialog) itemCount() int {
	switch d.tab {
	case swarmTabBoard:
		return len(d.swarm.Posts)
	case swarmTabMilestones:
		if d.swarm.Teamwork == nil {
			return 0
		}
		return len(d.swarm.Teamwork.Milestones)
	case swarmTabMembers:
		return len(d.swarm.Members)
	default:
		return 0
	}
}

func (d *swarmOverlayDialog) clampCursor() {
	n := d.itemCount()
	if n == 0 {
		d.cursor = 0
		d.scroll = 0
		return
	}
	if d.cursor >= n {
		d.cursor = n - 1
	}
	if d.cursor < 0 {
		d.cursor = 0
	}
}

func (d *swarmOverlayDialog) setTab(tab int) {
	if tab == swarmTabMilestones && !d.hasTeamwork() {
		return
	}
	if tab < swarmTabBoard || tab > swarmTabMembers {
		return
	}
	d.tab = tab
	d.cursor = 0
	d.scroll = 0
	d.expandedPost = 0
}

func (d *swarmOverlayDialog) nextTab(delta int) {
	order := []int{swarmTabBoard, swarmTabMembers}
	if d.hasTeamwork() {
		order = []int{swarmTabBoard, swarmTabMilestones, swarmTabMembers}
	}
	idx := 0
	for i, t := range order {
		if t == d.tab {
			idx = i
			break
		}
	}
	idx = (idx + delta + len(order)) % len(order)
	d.setTab(order[idx])
}

// firstNeedsYou returns the session ID of the first roster member waiting on
// "Needs you", or empty string when none is waiting.
func (d *swarmOverlayDialog) firstNeedsYou() domain.SessionID {
	for _, mem := range d.swarm.Members {
		if mem.Session == "" || mem.State == "retired" {
			continue
		}
		sid := domain.SessionID(mem.Session)
		for _, r := range d.shell.rows {
			if r.F.ID == sid {
				if d.shell.webRow(r).Status == webapi.StatusNeeds {
					return sid
				}
				break
			}
		}
	}
	return ""
}

func (d *swarmOverlayDialog) HandleKey(key tea.KeyPressMsg) (bool, tea.Cmd) {
	k := key.String()
	if d.gPending {
		d.gPending = false
		if k == "w" {
			return true, nil
		}
	}
	switch k {
	case "esc", "q":
		return true, nil
	case "g":
		d.gPending = true
		return false, nil
	case "1":
		d.setTab(swarmTabBoard)
		return false, nil
	case "2":
		if d.hasTeamwork() {
			d.setTab(swarmTabMilestones)
		}
		return false, nil
	case "3":
		d.setTab(swarmTabMembers)
		return false, nil
	case "tab":
		d.nextTab(1)
		return false, nil
	case "shift+tab":
		d.nextTab(-1)
		return false, nil
	case "alt+j", "J":
		if sid := d.firstNeedsYou(); sid != "" {
			return true, d.shell.jumpToSession(sid)
		}
		return false, nil
	case "up", "k":
		if d.cursor > 0 {
			d.cursor--
		}
		return false, nil
	case "down", "j":
		if d.cursor < d.itemCount()-1 {
			d.cursor++
		}
		return false, nil
	case "enter":
		switch d.tab {
		case swarmTabBoard:
			if d.cursor >= 0 && d.cursor < len(d.swarm.Posts) {
				n := d.swarm.Posts[d.cursor].N
				if d.expandedPost == n {
					d.expandedPost = 0
				} else {
					d.expandedPost = n
				}
			}
		case swarmTabMembers:
			if d.cursor >= 0 && d.cursor < len(d.swarm.Members) {
				sid := domain.SessionID(d.swarm.Members[d.cursor].Session)
				if sid != "" {
					return true, d.shell.jumpToSession(sid)
				}
			}
		}
		return false, nil
	}
	return false, nil
}

func (d *swarmOverlayDialog) HandleMouse(msg tea.MouseMsg, localX, localY int) (bool, tea.Cmd) {
	switch m := msg.(type) {
	case tea.MouseWheelMsg:
		if m.Button == tea.MouseWheelUp && d.cursor > 0 {
			d.cursor--
		} else if m.Button == tea.MouseWheelDown && d.cursor < d.itemCount()-1 {
			d.cursor++
		}
		return false, nil
	case tea.MouseClickMsg:
		if m.Button != tea.MouseLeft {
			return false, nil
		}
		if localY == 1 {
			for _, hit := range d.tabHits {
				if localX >= hit.x1 && localX < hit.x2 {
					d.setTab(hit.tab)
					return false, nil
				}
			}
		}
		if localY >= 0 && localY < len(d.rowItems) {
			if idx := d.rowItems[localY]; idx >= 0 && idx < d.itemCount() {
				d.cursor = idx
				switch d.tab {
				case swarmTabBoard:
					n := d.swarm.Posts[idx].N
					if d.expandedPost == n {
						d.expandedPost = 0
					} else {
						d.expandedPost = n
					}
				case swarmTabMembers:
					if sid := domain.SessionID(d.swarm.Members[idx].Session); sid != "" {
						return true, d.shell.jumpToSession(sid)
					}
				}
			}
		}
	}
	return false, nil
}

func (d *swarmOverlayDialog) View(s *theme.Styles, w, h int) string {
	d.clampCursor()
	boxW := min(max(w-4, 48), 116)
	innerW := max(boxW-2, 24)
	boxH := max(h-2, 12)
	bodyBudget := max(boxH-6, 3)

	bdr := s.Base.Foreground(s.Theme.AccentLine)
	sep := s.Separator
	wrapPanel := func(str string) string {
		return bdr.Render("│") + s.FillPanel(str, innerW) + bdr.Render("│")
	}

	title := d.swarm.Name
	if d.swarm.Teamwork != nil && d.swarm.Teamwork.Project != "" {
		title = d.swarm.Teamwork.Project
	}
	if title == "" {
		title = "swarm"
	}
	headTitle := "Swarm · " + sanitize(title)
	if d.swarm.Teamwork != nil {
		headTitle = "Teamwork · " + sanitize(title)
		if d.swarm.Teamwork.Phase != "" {
			headTitle += " (" + d.swarm.Teamwork.Phase + ")"
		}
	}

	activeTabs := []int{swarmTabBoard, swarmTabMembers}
	if d.hasTeamwork() {
		activeTabs = []int{swarmTabBoard, swarmTabMilestones, swarmTabMembers}
	}
	var tabParts []string
	for _, tid := range activeTabs {
		lbl := "[" + swarmTabLabels[tid] + "]"
		if tid == d.tab {
			tabParts = append(tabParts, s.TagRec.Render(lbl))
		} else {
			tabParts = append(tabParts, s.Faint.Render(lbl))
		}
	}
	hLeft := " " + s.DialogTitle.Render(headTitle)
	hRight := strings.Join(tabParts, " ") + " "
	if ansi.StringWidth(hLeft)+ansi.StringWidth(hRight)+2 > innerW {
		hRight = s.TagRec.Render("["+swarmTabLabels[d.tab]+"]") + " "
		if ansi.StringWidth(hLeft)+ansi.StringWidth(hRight)+2 > innerW {
			hLeft = ansi.Truncate(hLeft, max(innerW-ansi.StringWidth(hRight)-1, 8), "…")
		}
	}
	hGap := max(innerW-ansi.StringWidth(hLeft)-ansi.StringWidth(hRight), 1)
	d.tabHits = nil
	tx := 1 + ansi.StringWidth(hLeft) + hGap
	for _, tid := range activeTabs {
		lbl := "[" + swarmTabLabels[tid] + "]"
		tw := ansi.StringWidth(lbl)
		d.tabHits = append(d.tabHits, swarmTabHit{x1: tx, x2: tx + tw, tab: tid})
		tx += tw + 1
	}

	out := []string{
		bdr.Render("╭" + strings.Repeat("─", innerW) + "╮"),
		wrapPanel(hLeft + strings.Repeat(" ", hGap) + hRight),
		bdr.Render("├") + sep.Render(strings.Repeat("─", innerW)) + bdr.Render("┤"),
	}
	d.rowItems = []int{-1, -1, -1}

	var bodyLines []string
	var bodyIdx []int
	switch d.tab {
	case swarmTabBoard:
		bodyLines, bodyIdx = d.renderBoard(s, innerW, bodyBudget)
	case swarmTabMilestones:
		bodyLines, bodyIdx = d.renderMilestones(s, innerW, bodyBudget)
	case swarmTabMembers:
		bodyLines, bodyIdx = d.renderMembers(s, innerW, bodyBudget)
	}

	// Render body lines, padding to fill bodyBudget for full-height overlay.
	for i, line := range bodyLines {
		idx := -1
		if i < len(bodyIdx) {
			idx = bodyIdx[i]
		}
		if idx >= 0 && idx == d.cursor {
			out = append(out, bdr.Render("│")+s.Band(line, innerW, true)+bdr.Render("│"))
		} else {
			out = append(out, wrapPanel(line))
		}
		d.rowItems = append(d.rowItems, idx)
	}
	for len(out) < boxH-3 {
		out = append(out, wrapPanel(""))
		d.rowItems = append(d.rowItems, -1)
	}

	// Footer hints.
	needsHint := ""
	if d.firstNeedsYou() != "" {
		needsHint = " · " + s.Warning.Render("J/alt+j needs you")
	}
	actionHint := "↵ expand"
	switch d.tab {
	case swarmTabMembers:
		actionHint = "↵ open"
	case swarmTabMilestones:
		actionHint = ""
	}
	fLeft := " " + s.KeyHint.Render("1-3/tab") + " " + s.Faint.Render("views · ") +
		s.KeyHint.Render("↑↓") + " " + s.Faint.Render("select")
	if actionHint != "" {
		fLeft += " · " + s.KeyHint.Render(actionHint)
	}
	fLeft += needsHint
	fRight := s.KeyHint.Render("esc/gw") + " " + s.Faint.Render("close") + " "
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

func (d *swarmOverlayDialog) renderBoard(s *theme.Styles, innerW, budget int) ([]string, []int) {
	posts := d.swarm.Posts
	if len(posts) == 0 {
		return []string{" " + s.Faint.Render("No board posts yet.")}, []int{-1}
	}
	if d.cursor < d.scroll {
		d.scroll = d.cursor
	}
	if d.cursor >= d.scroll+budget {
		d.scroll = d.cursor - budget + 1
	}
	if d.scroll < 0 {
		d.scroll = 0
	}
	var lines []string
	var idxs []int
	for i := d.scroll; i < len(posts) && len(lines) < budget; i++ {
		p := posts[i]
		ment := ""
		if len(p.Mentions) > 0 {
			prefixed := make([]string, len(p.Mentions))
			for j, m := range p.Mentions {
				prefixed[j] = "@" + m
			}
			ment = " → " + strings.Join(prefixed, " ")
		}
		header := fmt.Sprintf("#%d %s%s", p.N, sanitize(p.From), sanitize(ment))
		body := strings.ReplaceAll(sanitize(p.Text), "\n", " ")
		if d.expandedPost == p.N {
			lines = append(lines, " "+s.Accent.Render(header))
			idxs = append(idxs, i)
			wrapped := ansi.Hardwrap(sanitize(p.Text), max(innerW-4, 16), true)
			for _, wl := range strings.Split(wrapped, "\n") {
				if len(lines) >= budget {
					break
				}
				lines = append(lines, "   "+wl)
				idxs = append(idxs, i)
			}
			continue
		}
		row := " " + s.Faint.Render(fmt.Sprintf("#%d", p.N)) + " " + s.Accent.Render(sanitize(p.From)) + s.Faint.Render(sanitize(ment)+": ") + body
		row = ansi.Truncate(row, innerW, "…")
		lines = append(lines, row)
		idxs = append(idxs, i)
	}
	return lines, idxs
}

func (d *swarmOverlayDialog) renderMilestones(s *theme.Styles, innerW, budget int) ([]string, []int) {
	tw := d.swarm.Teamwork
	if tw == nil || len(tw.Milestones) == 0 {
		return []string{" " + s.Faint.Render("No milestones set yet.")}, []int{-1}
	}
	hdr := " " + s.Faint.Render(fmt.Sprintf("%-3s %-8s %-10s %-24s %-10s %s", "N", "STATE", "TRACK", "TITLE", "DEPS", "ASSIGNEES"))
	lines := []string{ansi.Truncate(hdr, innerW, "…")}
	idxs := []int{-1}
	visible := max(budget-1, 1)
	if d.cursor < d.scroll {
		d.scroll = d.cursor
	}
	if d.cursor >= d.scroll+visible {
		d.scroll = d.cursor - visible + 1
	}
	for i := d.scroll; i < len(tw.Milestones) && len(lines) < budget; i++ {
		m := tw.Milestones[i]
		deps := "-"
		if len(m.DependsOn) > 0 {
			ds := make([]string, len(m.DependsOn))
			for j, n := range m.DependsOn {
				ds[j] = fmt.Sprintf("#%d", n)
			}
			deps = strings.Join(ds, ",")
		}
		assignees := "-"
		if len(m.Assignees) > 0 {
			as := make([]string, len(m.Assignees))
			for j, a := range m.Assignees {
				if strings.HasPrefix(a, "@") {
					as[j] = a
				} else {
					as[j] = "@" + a
				}
			}
			assignees = strings.Join(as, ",")
		}
		track := m.Track
		if track == "" {
			track = "-"
		}
		row := fmt.Sprintf(" %-3d %-8s %-10s %-24s %-10s %s",
			m.N,
			truncatePlain(m.State, 8),
			truncatePlain(track, 10),
			truncatePlain(sanitize(m.Title), 24),
			truncatePlain(deps, 10),
			sanitize(assignees),
		)
		lines = append(lines, ansi.Truncate(row, innerW, "…"))
		idxs = append(idxs, i)
	}
	return lines, idxs
}

func (d *swarmOverlayDialog) renderMembers(s *theme.Styles, innerW, budget int) ([]string, []int) {
	members := d.swarm.Members
	if len(members) == 0 {
		return []string{" " + s.Faint.Render("No roster members yet.")}, []int{-1}
	}
	hdr := " " + s.Faint.Render(fmt.Sprintf("%-18s %-15s %-9s %-16s %-14s %s", "MEMBER", "ROLE", "STATE", "ACCESS/OWNS", "MODEL", "SPEND"))
	lines := []string{ansi.Truncate(hdr, innerW, "…")}
	idxs := []int{-1}
	visible := max(budget-1, 1)
	if d.cursor < d.scroll {
		d.scroll = d.cursor
	}
	if d.cursor >= d.scroll+visible {
		d.scroll = d.cursor - visible + 1
	}
	for i := d.scroll; i < len(members) && len(lines) < budget; i++ {
		mem := members[i]
		role := "worker"
		if isSwarmLeadName(mem.Name) {
			role = mem.Name
		}
		state := mem.State
		for _, r := range d.shell.rows {
			if r.F.ID == domain.SessionID(mem.Session) && d.shell.webRow(r).Status == webapi.StatusNeeds {
				state = "needs you"
				break
			}
		}
		access := "rw"
		if mem.ReadOnly {
			access = "read-only"
		} else if len(mem.Owns) > 0 {
			access = strings.Join(mem.Owns, ",")
		}
		model := mem.Model
		if model == "" {
			model = "default"
		}
		spend := fmt.Sprintf("$%.2f", mem.Spent/100)
		row := fmt.Sprintf(" %-18s %-15s %-9s %-16s %-14s %s",
			truncatePlain("@"+sanitize(mem.Name), 18),
			truncatePlain(role, 15),
			truncatePlain(state, 9),
			truncatePlain(access, 16),
			truncatePlain(sanitize(model), 14),
			spend,
		)
		lines = append(lines, ansi.Truncate(row, innerW, "…"))
		idxs = append(idxs, i)
	}
	return lines, idxs
}

func truncatePlain(s string, maxLen int) string {
	if maxLen <= 0 || ansi.StringWidth(s) <= maxLen {
		return s
	}
	return ansi.Truncate(s, maxLen, "…")
}

// openSwarmOverlay opens the Teamwork/Swarm overlay for the selected session,
// if it belongs to a swarm or teamwork.
func (m *Shell) openSwarmOverlay() tea.Cmd {
	if m.Overlay.Contains("swarm") {
		for i := m.Overlay.Len() - 1; i >= 0; i-- {
			if m.Overlay.At(i).ID() == "swarm" {
				m.Overlay.RemoveAt(i)
				return nil
			}
		}
	}
	r, ok := m.selected()
	if !ok {
		return nil
	}
	sw, found, err := m.webSwarm(context.Background(), r.F.ID)
	if err != nil || !found {
		return nil
	}
	m.Overlay.Push(newSwarmOverlayDialog(m, sw))
	return nil
}
