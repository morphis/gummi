package ui

import (
	"fmt"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/ui/theme"
	"github.com/morphis/gummi/internal/webapi"
)

type paletteItem struct {
	section string // "SESSIONS", "THIS SESSION · #3", "WORKSPACE"
	glyph   string // unstyled glyph token
	tone    string // "needs", "run", "ok", "danger", "accent", "muted"
	label   string
	badge   string // quiet status word beside label ("needs you", "running", "open")
	key     string // right-aligned key hint or #num
	search  string // lowercase search haystack
	run     func() tea.Cmd
}

// paletteDialog is the unified ctrl+k Command Palette: fuzzy-jumps to any
// session, runs actions on the active session, or triggers workspace commands
// (new session, spend overview, focus mode, theme switch).
type paletteDialog struct {
	input     textinput.Model
	styledFor *theme.Styles
	items     []paletteItem
	cursor    int
	rowItems  []int // local Y -> filtered item index (-1 for chrome/headers)
}

func newPaletteDialog(items []paletteItem, initialFilter string) *paletteDialog {
	in := textinput.New()
	in.Prompt = ""
	in.Placeholder = "Type to filter sessions, models, actions…"
	in.CharLimit = 120
	if initialFilter != "" {
		in.SetValue(initialFilter)
		in.CursorEnd()
	}
	in.Focus()
	return &paletteDialog{input: in, items: items}
}

func (*paletteDialog) ID() string { return "palette" }

func (d *paletteDialog) filtered() []paletteItem {
	q := strings.ToLower(strings.TrimSpace(d.input.Value()))
	if q == "" {
		return d.items
	}
	terms := strings.Fields(q)
	var out []paletteItem
	for _, it := range d.items {
		match := true
		for _, term := range terms {
			if !strings.Contains(it.search, term) {
				match = false
				break
			}
		}
		if match {
			out = append(out, it)
		}
	}
	return out
}

func (d *paletteDialog) HandleKey(key tea.KeyPressMsg) (bool, tea.Cmd) {
	items := d.filtered()
	switch key.String() {
	case "esc", "ctrl+k":
		return true, nil
	case "up", "ctrl+p":
		if len(items) > 0 && d.cursor > 0 {
			d.cursor--
		}
		return false, nil
	case "down", "ctrl+n":
		if len(items) > 0 && d.cursor < len(items)-1 {
			d.cursor++
		}
		return false, nil
	case "enter":
		if len(items) == 0 {
			return true, nil
		}
		idx := clamp(d.cursor, 0, len(items)-1)
		fn := items[idx].run
		if fn != nil {
			return true, fn()
		}
		return true, nil
	}
	prev := d.input.Value()
	var cmd tea.Cmd
	d.input, cmd = d.input.Update(key)
	if d.input.Value() != prev {
		d.cursor = 0
	}
	if cmd != nil {
		cmd = subscription(cmd)
	}
	return false, cmd
}

func (d *paletteDialog) HandlePaste(msg tea.PasteMsg) tea.Cmd {
	var cmd tea.Cmd
	d.input, cmd = d.input.Update(msg)
	d.cursor = 0
	if cmd != nil {
		cmd = subscription(cmd)
	}
	return cmd
}

func (d *paletteDialog) HandleMouse(msg tea.MouseMsg, _, localY int) (bool, tea.Cmd) {
	items := d.filtered()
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
		if m.Button == tea.MouseLeft && localY >= 0 && localY < len(d.rowItems) {
			if idx := d.rowItems[localY]; idx >= 0 && idx < len(items) {
				d.cursor = idx
				if fn := items[idx].run; fn != nil {
					return true, fn()
				}
				return true, nil
			}
		}
	}
	return false, nil
}

func (d *paletteDialog) View(s *theme.Styles, w, h int) string {
	boxW := min(max(w-6, 42), 68)
	innerW := max(boxW-2, 20)
	bdr := s.Base.Foreground(s.Theme.AccentLine)
	sep := s.Separator
	wrapPanel := func(str string) string {
		return bdr.Render("│") + s.FillPanel(str, innerW) + bdr.Render("│")
	}
	wrapSunk := func(str string) string {
		return bdr.Render("│") + s.FillSunk(str, innerW) + bdr.Render("│")
	}

	// Style search input once per theme.
	d.input.SetWidth(max(innerW-5, 12))
	if d.styledFor != s {
		st := d.input.Styles()
		st.Focused.Text = s.Base
		st.Focused.Placeholder = s.Faint
		st.Cursor.Color = s.Theme.Accent
		d.input.SetStyles(st)
		d.styledFor = s
	}

	// Header row.
	hLeft := " " + s.DialogTitle.Render("Command Palette")
	hRight := s.Faint.Render("jump to a session or run an action") + " "
	if ansi.StringWidth(hLeft)+ansi.StringWidth(hRight)+2 > innerW {
		hRight = ""
	}
	hGap := max(innerW-ansi.StringWidth(hLeft)-ansi.StringWidth(hRight), 1)

	// Build display rows (section headers + filtered items).
	items := d.filtered()
	if len(items) > 0 {
		d.cursor = clamp(d.cursor, 0, len(items)-1)
	} else {
		d.cursor = 0
	}
	type dispRow struct {
		isSec bool
		sec   string
		idx   int
		item  paletteItem
	}
	var rows []dispRow
	selRow := 0
	lastSec := ""
	for i, it := range items {
		if it.section != lastSec {
			rows = append(rows, dispRow{isSec: true, sec: it.section})
			lastSec = it.section
		}
		if i == d.cursor {
			selRow = len(rows)
		}
		rows = append(rows, dispRow{idx: i, item: it})
	}

	maxList := max(min(h-9, 18), 4)
	start, end := listWindow(len(rows), selRow, maxList)
	// Ensure section header directly above selection stays visible when possible.
	if start > 0 && selRow == start && rows[start-1].isSec && end-start < maxList {
		start--
	}

	out := []string{
		bdr.Render("╭" + strings.Repeat("─", innerW) + "╮"),
		wrapPanel(hLeft + strings.Repeat(" ", hGap) + hRight),
		bdr.Render("├") + sep.Render(strings.Repeat("─", innerW)) + bdr.Render("┤"),
		wrapSunk(" " + s.AccentBold.Render(">") + " " + d.input.View()),
		bdr.Render("├") + sep.Render(strings.Repeat("─", innerW)) + bdr.Render("┤"),
	}
	d.rowItems = []int{-1, -1, -1, -1, -1}

	if len(items) == 0 {
		out = append(out, wrapPanel("  "+s.Faint.Render("No matching sessions or commands.")))
		d.rowItems = append(d.rowItems, -1)
	} else {
		for _, r := range rows[start:end] {
			if r.isSec {
				out = append(out, wrapPanel(" "+s.PaneTitle.Render(r.sec)))
				d.rowItems = append(d.rowItems, -1)
				continue
			}
			it := r.item
			isSel := r.idx == d.cursor
			g := renderPaletteGlyph(s, it.glyph, it.tone)
			lblStyle := s.Subtle
			if it.tone == "danger" {
				lblStyle = s.Error
			} else if isSel {
				lblStyle = s.Base.Bold(true)
			}
			badge := ""
			if it.badge != "" {
				badge = " " + renderPaletteBadge(s, it.badge, it.tone)
			}
			right := ""
			if it.key != "" {
				kStyle := s.Faint
				if isSel {
					kStyle = s.BandTextDim
				}
				right = " " + kStyle.Render(it.key) + " "
			}
			lead := " " + g + " "
			avail := max(innerW-ansi.StringWidth(lead)-ansi.StringWidth(badge)-ansi.StringWidth(right)-1, 6)
			lbl := lblStyle.Render(ansi.Truncate(it.label, avail, "…"))
			left := lead + lbl + badge
			gap := max(innerW-ansi.StringWidth(left)-ansi.StringWidth(right), 0)
			line := left + strings.Repeat(" ", gap) + right
			if isSel {
				out = append(out, bdr.Render("│")+s.Band(line, innerW, true)+bdr.Render("│"))
			} else {
				out = append(out, wrapPanel(line))
			}
			d.rowItems = append(d.rowItems, r.idx)
		}
	}

	fLeft := " " + s.KeyHint.Render("↑↓") + " " + s.Faint.Render("move · ") + s.KeyHint.Render("↵") + " " + s.Faint.Render("run · ") + s.KeyHint.Render("esc") + " " + s.Faint.Render("close")
	fRight := s.KeyHint.Render("ctrl+k") + " " + s.Faint.Render("anytime") + " "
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

func mousePaletteLabel(enabled bool) string {
	if enabled {
		return "Disable mouse reporting (plain drag copy)"
	}
	return "Enable mouse reporting (click & wheel)"
}

func renderPaletteGlyph(s *theme.Styles, glyph, tone string) string {
	switch tone {
	case "needs":
		return s.Warning.Render(glyph)
	case "run":
		return s.Info.Render(glyph)
	case "ok":
		return s.Success.Render(glyph)
	case "danger":
		return s.Error.Render(glyph)
	case "accent":
		return s.AccentBold.Render(glyph)
	default:
		return s.Muted.Render(glyph)
	}
}

func renderPaletteBadge(s *theme.Styles, text, tone string) string {
	switch tone {
	case "needs":
		return s.Warning.Render(text)
	case "run":
		return s.Info.Render(text)
	case "ok":
		return s.Success.Render(text)
	default:
		return s.Faint.Render(text)
	}
}

// openPalette builds and pushes the unified Command Palette onto the overlay
// stack, reading strictly from in-memory Shell state (0ms, zero IO).
func (m *Shell) openPalette(initialFilter string) {
	var items []paletteItem

	// 1. Sessions (in priority order, capped to keep top results snappy; filter searches all).
	order := m.displayOrder()
	for _, idx := range order {
		r := m.rows[idx]
		wr := m.webRow(r)
		glyph, tone, badge := "●", "muted", "open"
		switch wr.Status {
		case webapi.StatusNeeds:
			glyph, tone, badge = "●", "needs", "needs you"
		case webapi.StatusRunning:
			glyph, tone, badge = "⠋", "run", "running"
		case webapi.StatusDone:
			glyph, tone, badge = "✓", "ok", "done"
		case webapi.StatusRetired:
			glyph, tone, badge = "○", "muted", "retired"
		}
		id := r.F.ID
		items = append(items, paletteItem{
			section: "SESSIONS",
			glyph:   glyph,
			tone:    tone,
			label:   sanitize(r.F.Title),
			badge:   badge,
			key:     id.Ref(),
			search:  strings.ToLower(r.F.Title + " " + string(id) + " " + id.Ref() + " " + badge),
			run: func() tea.Cmd {
				return m.jumpToSession(id)
			},
		})
	}

	// 2. Active session actions (only when viewing an existing session).
	if !m.draftActive && m.sessionOpen {
		if r, ok := m.selected(); ok {
			sec := fmt.Sprintf("THIS SESSION · %s", r.F.ID.Ref())
			for _, a := range sessionActionsFor(m.nextInputFor(r), r) {
				act := a
				glyph, tone, hint := "·", "muted", act.key
				switch act.id {
				case "model":
					glyph, tone, hint = "◆", "accent", "alt+m"
				case "effort":
					glyph, tone, hint = "◈", "accent", "alt+e"
				case "envelope":
					glyph, tone, hint = "◔", "muted", "alt+b"
				case "pause":
					glyph, tone, hint = "■", "danger", "alt+s"
				case "attach":
					glyph, tone, hint = "⌘", "muted", "a"
				case "close":
					glyph, tone, hint = "✓", "muted", "h"
				case "delete":
					glyph, tone, hint = "✗", "danger", "D"
				case "heartbeat", "objective", allowSessionsID:
					glyph = "↻"
				case "topup":
					glyph, tone = "$", "needs"
				}
				if act.danger {
					tone = "danger"
				}
				items = append(items, paletteItem{
					section: sec,
					glyph:   glyph,
					tone:    tone,
					label:   paletteActionLabel(act),
					key:     hint,
					search:  strings.ToLower(act.label + " " + act.id + " " + act.why + " " + sessionCommandNames[act.id]),
					run: func() tea.Cmd {
						m.clearTransientNotice()
						return m.runSessionAction(act)
					},
				})
			}
			items = append(items,
				paletteItem{
					section: sec, glyph: "⌕", tone: "muted", label: "Search conversation", key: "ctrl+f",
					search: "search find conversation thread text match", run: func() tea.Cmd { m.startFind(); return nil },
				},
				paletteItem{
					section: sec, glyph: "⧉", tone: "muted", label: "Copy last agent message", key: "alt+y",
					search: "copy clipboard last agent message osc52", run: func() tea.Cmd { return m.copyLastAgent() },
				},
				paletteItem{
					section: sec, glyph: "⧉", tone: "muted", label: "Select message or code block to copy", key: "alt+c",
					search: "copy select code block message clipboard", run: func() tea.Cmd { m.startSelect(); return nil },
				},
			)
		}
	}

	// 3. Workspace commands.
	items = append(items,
		paletteItem{
			section: "WORKSPACE",
			glyph:   "+",
			tone:    "accent",
			label:   "New session thread",
			key:     "n",
			search:  "new session draft start create",
			run: func() tea.Cmd {
				m.OpenNewSession()
				return nil
			},
		},
		paletteItem{
			section: "WORKSPACE",
			glyph:   "$",
			tone:    "muted",
			label:   "Spend overview",
			key:     "S",
			search:  "spend cost stats budget money overview week today",
			run: func() tea.Cmd {
				return m.openSpendOverlay()
			},
		},
		paletteItem{
			section: "WORKSPACE",
			glyph:   "❖",
			tone:    "muted",
			label:   "Swarm / teamwork overlay",
			key:     "g w",
			search:  "swarm teamwork board milestones members overlay roster",
			run: func() tea.Cmd {
				return m.openSwarmOverlay()
			},
		},
		paletteItem{
			section: "WORKSPACE",
			glyph:   "◧",
			tone:    "muted",
			label:   "Toggle session rail (Focus mode)",
			key:     m.focusKeyHint(),
			search:  "focus mode rail hide show sidebar toggle zellij",
			run: func() tea.Cmd {
				m.toggleFocusMode()
				return nil
			},
		},
		paletteItem{
			section: "WORKSPACE",
			glyph:   "▸",
			tone:    "muted",
			label:   "Toggle tool outputs / activity",
			key:     m.outputsKeyHint(),
			search:  "tool output activity expand collapse toggle",
			run: func() tea.Cmd {
				m.threadOutputs = !m.threadOutputs
				return nil
			},
		},
		paletteItem{
			section: "WORKSPACE",
			glyph:   "◎",
			tone:    "muted",
			label:   mousePaletteLabel(m.mouseEnabled),
			search:  "mouse scroll click copy select drag toggle zellij",
			run: func() tea.Cmd {
				m.toggleMouse()
				return nil
			},
		},
		paletteItem{
			section: "WORKSPACE",
			glyph:   "◐",
			tone:    "muted",
			label:   "Switch theme (" + m.nextThemeName() + ")",
			search:  "theme dark light neon color palette appearance",
			run: func() tea.Cmd {
				m.cycleTheme()
				return nil
			},
		},
		paletteItem{
			section: "WORKSPACE",
			glyph:   "?",
			tone:    "muted",
			label:   "Keyboard shortcuts & help",
			key:     m.helpKeyHint(),
			search:  "help keys shortcuts bindings legend zellij",
			run: func() tea.Cmd {
				m.Overlay.Push(m.helpOverlay())
				return nil
			},
		},
	)
	if m.draftActive {
		items = append(items,
			paletteItem{
				section: "NEW SESSION",
				glyph:   "◆",
				tone:    "accent",
				label:   "Switch agent / model…",
				key:     "alt+m",
				search:  "model agent switch backend claude copilot opencode antigravity codex",
				run: func() tea.Cmd {
					return m.openModelPicker()
				},
			},
			paletteItem{
				section: "NEW SESSION",
				glyph:   "◈",
				tone:    "accent",
				label:   "Set reasoning effort…",
				key:     "alt+e",
				search:  "effort reasoning thinking low medium high xhigh max default",
				run: func() tea.Cmd {
					return m.openEffortPicker()
				},
			},
			paletteItem{
				section: "NEW SESSION",
				glyph:   "◔",
				tone:    "muted",
				label:   "Set draft budget…",
				key:     "alt+b",
				search:  "budget envelope dollars cap",
				run: func() tea.Cmd {
					m.openDraftBudgetDialog()
					return nil
				},
			},
		)
	}

	m.Overlay.Push(newPaletteDialog(items, initialFilter))
}

func paletteActionLabel(a sessionAction) string {
	switch a.id {
	case "model":
		return "Switch agent / model…"
	case "effort":
		return "Set reasoning effort…"
	case "envelope":
		return "Raise or set budget…"
	case "attach":
		return "Attach raw terminal agent in workspace"
	case "close":
		return "Close session"
	case "delete":
		return "Delete session…"
	case "pause":
		return "Stop running turn"
	default:
		return titleWord(a.label)
	}
}

// nextThemeName returns the theme cycleTheme will advance to next.
func (m *Shell) nextThemeName() string {
	names := theme.Names()
	cur := m.currentThemeName()
	for i, n := range names {
		if n == cur {
			return names[(i+1)%len(names)]
		}
	}
	return names[0]
}

func (m *Shell) currentThemeName() string {
	if m.themeName != "" {
		return m.themeName
	}
	switch m.styles.Theme.Name {
	case "gummi-light":
		return "light"
	case "gummi-neon":
		return "neon"
	default:
		return "dark"
	}
}

// cycleTheme switches between dark, light, and neon instantly.
func (m *Shell) cycleTheme() {
	next := m.nextThemeName()
	th, _ := theme.ByName(next)
	m.themeName = next
	m.styles = theme.New(th)
	// Re-apply composer theme colors while keeping its current text & focus.
	val := m.threadInput.Value()
	focused := m.threadInput.Focused()
	m.threadInput = newThreadInput(m.styles)
	m.threadInput.SetValue(val)
	m.threadInput.CursorEnd()
	if focused {
		m.threadInput.Focus()
	}
	m.notice = noticeMsg{text: "theme switched to " + next}
}

// suppress unused domain import check if any
var _ domain.SessionID
