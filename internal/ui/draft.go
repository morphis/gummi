package ui

import (
	"fmt"
	"path/filepath"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/ui/logo"
	"github.com/morphis/gummi/internal/ui/theme"
)

// draftStarters are the quick-start prompts offered on a new-session thread,
// matching the web UI's desktop and phone draft screen.
var draftStarters = []string{
	"Fix a failing test",
	"Explain how this part of the code works",
	"Look after the open pull requests",
}

// OpenNewSession enters the inline new-session draft thread with the composer
// focused and ready to type — zero modal, matching desktop and mobile web.
func (m *Shell) OpenNewSession() {
	if m.sessionOpen {
		if r, ok := m.selected(); ok {
			m.saveThreadDraft(r.F.ID)
		}
	}
	m.clearTransientNotice()
	m.resetCompletions()
	m.draftActive = true
	m.sessionOpen = false
	m.railFocused = false
	m.blurActions()
	if !m.draftEnvSet {
		m.draftEnvelope = m.envelopePrefill()
		m.draftEnvSet = true
	}
	m.threadInput.SetValue(m.draftText)
	m.threadInput.CursorEnd()
	m.threadInput.Focus()
}

// effectiveDraftEnvelope returns the budget in credits for the draft session.
func (m *Shell) effectiveDraftEnvelope() int {
	if m.draftEnvSet {
		return m.draftEnvelope
	}
	return m.envelopePrefill()
}

// draftBudgetWords formats the draft budget concisely ("$20" or "uncapped").
func (m *Shell) draftBudgetWords() string {
	env := m.effectiveDraftEnvelope()
	if env <= 0 {
		return "uncapped"
	}
	return compactDollars(float64(env))
}

// draftModelDisplay returns the backend and short model display name for the
// draft session (falling back to the engine's configured default).
func (m *Shell) draftModelDisplay() (backend, full, short string) {
	b, mod := m.draftBackend, m.draftModel
	if b == "" && mod == "" {
		if m.remote != nil {
			b, mod = m.remote.defaultAgent.Backend, m.remote.defaultAgent.Model
		} else if m.engine != nil {
			b, mod = m.engine.DefaultChoice()
		}
	}
	return formatModelDisplay(b, mod)
}

// sessionModelDisplay returns the backend and display name for an existing session.
func (m *Shell) sessionModelDisplay(f domain.Session) (backend, full, short string) {
	b, mod := f.SessionBackend, f.SessionModel
	if f.IsFreeform() {
		if m.remote != nil {
			if sess, ok := m.remote.sessions[f.ID]; ok && sess.Model != nil {
				b, mod = sess.Model.Backend, sess.Model.Model
			} else if b == "" && mod == "" {
				b, mod = m.remote.defaultAgent.Backend, m.remote.defaultAgent.Model
			}
		} else if m.engine != nil {
			if eb, em := m.engine.SessionModel(f); eb != "" || em != "" {
				b, mod = eb, em
			}
		}
	}
	return formatModelDisplay(b, mod)
}

// formatModelDisplay turns a (backend, model) pair into a readable label
// ("Claude Sonnet 5.5") and a compact chip label ("Sonnet 5.5").
func formatModelDisplay(backend, model string) (b, full, short string) {
	b = backend
	raw := strings.TrimSpace(model)
	if raw == "" {
		if backend == "" {
			return "", "Default agent", "Default"
		}
		pretty := titleWord(backend)
		return backend, pretty, pretty
	}
	// Strip provider prefix like "skoll/" for the compact chip.
	chip := raw
	if idx := strings.LastIndex(chip, "/"); idx >= 0 && idx+1 < len(chip) {
		chip = chip[idx+1:]
	}
	chip = prettifyModelID(chip)
	if backend != "" {
		prefix := titleWord(backend)
		if !strings.HasPrefix(strings.ToLower(chip), strings.ToLower(backend)) {
			full = prefix + " " + chip
		} else {
			full = chip
		}
		// Keep compact chip concise by removing leading backend word if redundant.
		short = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(chip, prefix+" "), strings.ToLower(prefix)+" "))
		if short == "" {
			short = chip
		}
	} else {
		full = chip
		short = chip
	}
	return b, full, short
}

// prettifyModelID turns "claude-sonnet-5-5" into "Claude Sonnet 5.5" while
// preserving non-dash or custom ids cleanly.
func prettifyModelID(id string) string {
	lower := strings.ToLower(id)
	if !strings.HasPrefix(lower, "claude-") {
		return id
	}
	parts := strings.Split(id, "-")
	var words []string
	for i := 0; i < len(parts); i++ {
		p := parts[i]
		// Combine trailing numeric version pairs like "5", "5" -> "5.5"
		if i+1 < len(parts) && isDigits(p) && isDigits(parts[i+1]) && len(parts[i+1]) <= 2 {
			words = append(words, p+"."+parts[i+1])
			i++
			continue
		}
		// Drop 8-digit date suffix like 20251001.
		if len(p) == 8 && isDigits(p) {
			continue
		}
		words = append(words, titleWord(p))
	}
	return strings.Join(words, " ")
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func titleWord(s string) string {
	if s == "" {
		return ""
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// workspaceName returns the short workspace directory name (or instance name).
func (m *Shell) workspaceName() string {
	if m.name != "" {
		return m.name
	}
	if m.ws.Root != "" {
		return filepath.Base(m.ws.Root)
	}
	return "workspace"
}

// draftTitle returns the live title preview from the first line of the draft
// composer, and whether it is still untitled.
func (m *Shell) draftTitle() (string, bool) {
	t, _, _ := domain.SplitFreeform(m.threadInput.Value())
	t = strings.TrimSpace(sanitize(t))
	if t == "" {
		return "New session", true
	}
	return t, false
}

// handleDraftKey handles keys while the inline new-session draft thread has
// keyboard focus.
func (m *Shell) handleDraftKey(msg tea.KeyPressMsg) tea.Cmd {
	if m.handleCompletionKey(msg.String(), nil) {
		return nil
	}
	switch msg.String() {
	case "alt+m":
		return m.openModelPicker()
	case "alt+b":
		m.openDraftBudgetDialog()
		return nil
	case "alt+[":
		m.focusMode = !m.focusMode
		return nil
	case "alt+j":
		if len(m.rows) > 0 {
			m.draftText = m.threadInput.Value()
			m.draftActive = false
			return m.openSession()
		}
		return nil
	case "alt+k":
		if len(m.rows) > 0 {
			m.draftText = m.threadInput.Value()
			m.draftActive = false
			m.moveSel(-1)
			return m.openSession()
		}
		return nil
	case "alt+1", "alt+2", "alt+3":
		idx := int(msg.String()[len(msg.String())-1] - '1')
		if idx >= 0 && idx < len(draftStarters) {
			return m.submitDraft(draftStarters[idx])
		}
		return nil
	case "shift+enter", "alt+enter":
		m.threadInput.InsertString("\n")
		return nil
	case "esc":
		m.draftText = m.threadInput.Value()
		if len(m.rows) > 0 {
			if m.railVisible() {
				m.railFocused = true
				m.threadInput.Blur()
				return nil
			}
			m.draftActive = false
			m.threadInput.Blur()
			return nil
		}
		m.threadInput.Blur()
		return nil
	case "enter":
		m.resetCompletions()
		text := strings.TrimSpace(m.threadInput.Value())
		if text == "" {
			return nil
		}
		if strings.HasPrefix(text, "/") {
			if cmd, handled := m.runDraftSlashBuiltin(text); handled {
				return cmd
			}
			filter := strings.TrimSpace(text[1:])
			m.threadInput.Reset()
			m.draftText = ""
			m.openPalette(filter)
			return nil
		}
		return m.submitDraft(text)
	}
	cmd := m.updateThreadInput(msg)
	m.draftText = m.threadInput.Value()
	if ccmd := m.refreshCompletions(nil); ccmd != nil {
		return tea.Batch(cmd, ccmd)
	}
	return cmd
}

// submitDraft validates and mints a new session from the draft thread.
func (m *Shell) submitDraft(text string) tea.Cmd {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	if !m.attached() {
		m.notice = noticeMsg{text: "no workspace attached", isErr: true}
		return nil
	}
	title, _, _ := domain.SplitFreeform(text)
	if _, err := domain.Slugify(title); err != nil {
		m.notice = noticeMsg{text: "the first line needs a letter or digit to make a title", isErr: true}
		return nil
	}
	env := m.effectiveDraftEnvelope()
	m.draftText = ""
	m.threadInput.Reset()
	m.draftActive = false
	m.railFocused = false
	return m.createSession(formResult{
		Desc:           text,
		Envelope:       &env,
		SessionBackend: m.draftBackend,
		SessionModel:   m.draftModel,
	})
}

// openDraftBudgetDialog opens the Budget dialog targeting the draft session.
func (m *Shell) openDraftBudgetDialog() {
	fake := domain.Session{
		Title: "New session",
		Budget: domain.Budget{
			Envelope: m.effectiveDraftEnvelope(),
		},
	}
	m.Overlay.Push(newEnvelopeDialog(fake, func(to int) tea.Cmd {
		m.draftEnvelope = to
		m.draftEnvSet = true
		return nil
	}))
}

// draftView renders the inline new-session draft thread (both populated
// workspace with rail beside it and empty workspace with wordmark).
func (m *Shell) draftView(w, h int) string {
	if w <= 0 || h <= 0 {
		return ""
	}
	s := m.styles
	emptyWS := len(m.rows) == 0
	compact := m.compactMode()

	// Center reading column when no rail is beside us on wide terminals.
	colW := w
	padL := 0
	if !m.railVisible() && w > maxReadWidth {
		colW = maxReadWidth
		padL = (w - colW) / 2
	}
	inner := max(colW-4, 16)
	if compact {
		inner = max(colW-2, 16)
	}
	sidePad := strings.Repeat(" ", padL+max((colW-inner)/2, 0))

	// Build head rows.
	var head []string
	_, fullModel, shortModel := m.draftModelDisplay()
	repo := m.workspaceName()
	if !emptyWS {
		if compact {
			// Compact <100: title + budget live in top bar; 1-line subheader here.
			left := s.Muted.Render("in " + repo)
			right := s.Faint.Render("alt+b budget · alt+m model")
			gap := max(inner-ansi.StringWidth(left)-ansi.StringWidth(right), 1)
			head = append(head,
				s.FillPanel(sidePad+left+strings.Repeat(" ", gap)+right, w),
				s.FillPanel(sidePad+s.Separator.Render(strings.Repeat("─", inner)), w),
			)
		} else {
			title, untitled := m.draftTitle()
			tStyled := s.Title.Render(title)
			if untitled {
				tStyled = s.Muted.Render(title)
			}
			bRight := s.Muted.Render("Budget ") + s.Subtle.Bold(true).Render(m.draftBudgetWords()) + " " + s.Faint.Render("(alt+b)")
			tRoom := max(inner-ansi.StringWidth(bRight)-2, 8)
			tStyled = ansi.Truncate(tStyled, tRoom, "…")
			gap := max(inner-ansi.StringWidth(tStyled)-ansi.StringWidth(bRight), 1)
			line1 := tStyled + strings.Repeat(" ", gap) + bRight
			line2 := s.Muted.Render("in "+repo) + s.Faint.Render(" · ") + s.Muted.Render(fullModel) + " " + s.Faint.Render("(alt+m to switch)")
			head = append(head,
				s.FillPanel(sidePad+line1, w),
				s.FillPanel(sidePad+ansi.Truncate(line2, inner, "…"), w),
				s.FillPanel(sidePad+s.Separator.Render(strings.Repeat("─", inner)), w),
			)
		}
	}

	// Build framed composer footer.
	compLeft := s.ModelDot.Render("■") + " " + s.Subtle.Render(shortModel) + " " + s.Faint.Render("alt+m")
	if !compact {
		compLeft += s.Faint.Render(" · ") + s.Muted.Render("Budget "+m.draftBudgetWords()) + " " + s.Faint.Render("alt+b")
	}
	compRight := s.ComposerCTA.Render("↵ start")
	if !compact {
		compRight += s.Faint.Render(" · ") + s.Muted.Render("shift+↵") + s.Faint.Render(" newline · ") + s.Muted.Render("/") + s.Faint.Render(" commands")
	}
	m.threadInput.Placeholder = "What should it do? The first line becomes the title…"
	if compact {
		m.threadInput.Placeholder = "What should it do? First line is title…"
	}
	compLines := m.framedComposerLines(s, inner, h, !m.railFocused && m.threadInput.Focused(), compLeft, compRight)
	popupBudget := max(h-len(head)-len(compLines)-2, 4)
	popup := m.completionBlock(s, inner, popupBudget)
	foot := make([]string, 0, len(popup)+len(compLines)+1)
	for _, pl := range popup {
		foot = append(foot, s.FillPanel(sidePad+pl, w))
	}
	for _, cl := range compLines {
		foot = append(foot, s.FillPanel(sidePad+cl, w))
	}

	// Build starter block.
	bodyBudget := max(h-len(head)-len(foot), 0)
	cardW := min(inner, 66)
	cardPad := sidePad
	if emptyWS && inner > cardW {
		cardPad = strings.Repeat(" ", padL+max((colW-cardW)/2, 0))
	}
	var starters []string
	if emptyWS && h >= 18 {
		for _, wl := range strings.Split(logo.Render(s, cardW), "\n") {
			starters = append(starters, s.FillPanel(cardPad+wl, w))
		}
		starters = append(starters, s.FillPanel("", w))
	}
	starters = append(starters,
		s.FillPanel(cardPad+s.Title.Render("What should we work on?"), w),
		s.FillPanel(cardPad+s.Muted.Render("An agent starts in ")+s.Subtle.Bold(true).Render(repo)+s.Muted.Render(" as soon as you send."), w),
		s.FillPanel("", w),
	)
	cardInnerW := max(cardW-2, 10)
	frameCard := bodyBudget >= len(draftStarters)+2
	if frameCard {
		starters = append(starters, s.FillPanel(cardPad+s.Border.Render("╭"+strings.Repeat("─", cardInnerW)+"╮"), w))
	}
	for i, st := range draftStarters {
		key := fmt.Sprintf("%d", i+1)
		hint := ""
		if !compact && cardW >= 48 {
			hint = fmt.Sprintf("alt+%d", i+1)
		}
		starters = append(starters, renderStarterRow(s, key, st, hint, cardW, cardPad, w, frameCard))
	}
	if frameCard {
		starters = append(starters, s.FillPanel(cardPad+s.Border.Render("╰"+strings.Repeat("─", cardInnerW)+"╯"), w))
	}

	// Assemble vertical layout into exactly h rows.
	var body []string
	if len(starters) > bodyBudget {
		starters = starters[len(starters)-bodyBudget:]
	}
	if emptyWS {
		topPad := (bodyBudget - len(starters)) / 2
		for range topPad {
			body = append(body, s.FillPanel("", w))
		}
		body = append(body, starters...)
		for len(body) < bodyBudget {
			body = append(body, s.FillPanel("", w))
		}
	} else {
		// Bottom-align starters just above the composer (with 1 blank breathing row when room allows).
		bottomGap := 0
		if bodyBudget-len(starters) >= 1 {
			bottomGap = 1
		}
		topPad := max(bodyBudget-len(starters)-bottomGap, 0)
		for range topPad {
			body = append(body, s.FillPanel("", w))
		}
		body = append(body, starters...)
		for len(body) < bodyBudget {
			body = append(body, s.FillPanel("", w))
		}
	}

	out := make([]string, 0, h)
	out = append(out, head...)
	out = append(out, body...)
	out = append(out, foot...)
	if len(out) > h {
		out = out[:h]
	}
	for len(out) < h {
		out = append(out, s.FillPanel("", w))
	}
	return strings.Join(out, "\n")
}

// renderStarterRow renders one compact starter prompt row on BgBase inside the
// BgPanel draft canvas.
func renderStarterRow(s *theme.Styles, num, text, hint string, cardW int, cardPad string, totalW int, framed bool) string {
	bdr := s.Border
	left := " " + s.AccentBold.Render(num) + "  " + s.Subtle.Render(text)
	right := ""
	if hint != "" {
		right = s.Faint.Render(hint) + " "
	}
	if !framed {
		innerW := max(cardW-1, 10)
		avail := max(innerW-ansi.StringWidth(right)-1, 4)
		left = ansi.Truncate(left, avail, "…")
		gap := max(innerW-ansi.StringWidth(left)-ansi.StringWidth(right), 0)
		row := s.FillBase(bdr.Render("▎")+left+strings.Repeat(" ", gap)+right, cardW)
		return s.FillPanel(cardPad+row, totalW)
	}
	innerW := max(cardW-2, 10)
	avail := max(innerW-ansi.StringWidth(right)-1, 4)
	left = ansi.Truncate(left, avail, "…")
	gap := max(innerW-ansi.StringWidth(left)-ansi.StringWidth(right), 0)
	row := bdr.Render("│") + s.FillBase(left+strings.Repeat(" ", gap)+right, innerW) + bdr.Render("│")
	return s.FillPanel(cardPad+row, totalW)
}

// compactDollars formats credits as "$20" for round dollars and "$1.42"
// otherwise, matching the web UI's compact budget readout.
func compactDollars(credits float64) string {
	s := domain.FormatDollars(credits)
	if strings.HasSuffix(s, ".00") {
		return strings.TrimSuffix(s, ".00")
	}
	return s
}
