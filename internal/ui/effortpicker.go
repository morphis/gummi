package ui

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/ui/theme"
	"github.com/morphis/gummi/internal/webapi"
)

type effortChoice struct {
	value   string // "" = model default
	label   string
	detail  string
	current bool
}

// effortPickerDialog is the inline alt+e / `/effort` Reasoning Effort Picker,
// matching modelPickerDialog and gummi web's effort popover: lists the model
// default plus the selected model's supported reasoning effort levels.
type effortPickerDialog struct {
	models     webapi.SessionModels
	backend    string
	model      string
	curEffort  string
	forDraft   bool
	cursor     int
	rowChoices []int
	onPick     func(effort string) tea.Cmd
}

func newEffortPickerDialog(models webapi.SessionModels, backend, model, curEffort string, forDraft bool, onPick func(effort string) tea.Cmd) *effortPickerDialog {
	d := &effortPickerDialog{
		models:    models,
		backend:   backend,
		model:     model,
		curEffort: strings.TrimSpace(curEffort),
		forDraft:  forDraft,
		onPick:    onPick,
	}
	ch := d.choices()
	for i, c := range ch {
		if c.current {
			d.cursor = i
			break
		}
	}
	return d
}

func (*effortPickerDialog) ID() string { return "effort-picker" }

// effortLevelsFor resolves the effort levels to offer for (backend, model)
// from a SessionModels catalog: (levels, known, supported).
func effortLevelsFor(models webapi.SessionModels, backend, model string) (levels []string, known, supported bool) {
	b := backend
	if b == "" {
		b = models.Default.Backend
	}
	m := strings.TrimSpace(model)
	if m == "" && b == models.Default.Backend {
		m = models.Default.Model
	}
	for _, ag := range models.Agents {
		if ag.Name != b {
			continue
		}
		if !ag.Effort {
			return nil, true, false
		}
		if ag.ModelEfforts != nil && m != "" {
			if lvls, ok := ag.ModelEfforts[m]; ok {
				return slices.Clone(lvls), true, len(lvls) > 0
			}
		}
		return slices.Clone(agent.DefaultEffortLevels), false, true
	}
	if b != "" {
		if caps, ok := agent.CapabilitiesFor(b); ok && !caps.Effort {
			return nil, true, false
		}
	}
	return slices.Clone(agent.DefaultEffortLevels), false, true
}

func (d *effortPickerDialog) choices() []effortChoice {
	levels, known, supported := effortLevelsFor(d.models, d.backend, d.model)
	if known && !supported {
		return nil
	}
	out := make([]effortChoice, 0, len(levels)+1)
	out = append(out, effortChoice{
		value:   "",
		label:   "default",
		detail:  "model's own default",
		current: d.curEffort == "",
	})
	for _, lvl := range levels {
		out = append(out, effortChoice{
			value:   lvl,
			label:   lvl,
			detail:  effortLevelHint(lvl),
			current: d.curEffort == lvl,
		})
	}
	return out
}

func effortLevelHint(level string) string {
	switch level {
	case "none":
		return "disable reasoning"
	case "minimal":
		return "minimal reasoning"
	case "low":
		return "faster, lighter reasoning"
	case "medium":
		return "balanced reasoning"
	case "high":
		return "deeper reasoning"
	case "xhigh":
		return "extra-high reasoning"
	case "max":
		return "maximum reasoning"
	default:
		return ""
	}
}

func (d *effortPickerDialog) HandleKey(key tea.KeyPressMsg) (bool, tea.Cmd) {
	ch := d.choices()
	switch key.String() {
	case "esc":
		return true, nil
	case "up", "k", "ctrl+p":
		if len(ch) > 0 && d.cursor > 0 {
			d.cursor--
		}
		return false, nil
	case "down", "j", "ctrl+n":
		if len(ch) > 0 && d.cursor < len(ch)-1 {
			d.cursor++
		}
		return false, nil
	case "enter":
		if len(ch) == 0 {
			return true, nil
		}
		pick := ch[clamp(d.cursor, 0, len(ch)-1)]
		if d.onPick != nil {
			return true, d.onPick(pick.value)
		}
		return true, nil
	}
	return false, nil
}

func (d *effortPickerDialog) HandleMouse(msg tea.MouseMsg, _, localY int) (bool, tea.Cmd) {
	ch := d.choices()
	switch m := msg.(type) {
	case tea.MouseWheelMsg:
		switch m.Button {
		case tea.MouseWheelUp:
			if d.cursor > 0 {
				d.cursor--
			}
		case tea.MouseWheelDown:
			if d.cursor < len(ch)-1 {
				d.cursor++
			}
		}
	case tea.MouseClickMsg:
		if m.Button == tea.MouseLeft && localY >= 0 && localY < len(d.rowChoices) {
			if idx := d.rowChoices[localY]; idx >= 0 && idx < len(ch) {
				d.cursor = idx
				pick := ch[idx]
				if d.onPick != nil {
					return true, d.onPick(pick.value)
				}
				return true, nil
			}
		}
	}
	return false, nil
}

func (d *effortPickerDialog) View(s *theme.Styles, w, h int) string {
	boxW := min(max(w-6, 40), 56)
	innerW := max(boxW-2, 20)
	bdr := s.Base.Foreground(s.Theme.AccentLine)
	sep := s.Separator
	wrapPanel := func(str string) string {
		return bdr.Render("│") + s.FillPanel(str, innerW) + bdr.Render("│")
	}

	_, fullModel, _ := formatModelDisplay(d.backend, d.model)
	title := "Effort"
	if fullModel != "" {
		title = "Effort · " + fullModel
	}
	hRight := s.Faint.Render("alt+e") + " "
	hLeftMax := max(innerW-ansi.StringWidth(hRight)-2, 8)
	hLeft := " " + s.DialogTitle.Render(ansi.Truncate(title, hLeftMax, "…"))
	hGap := max(innerW-ansi.StringWidth(hLeft)-ansi.StringWidth(hRight), 1)

	ch := d.choices()
	if len(ch) > 0 {
		d.cursor = clamp(d.cursor, 0, len(ch)-1)
	} else {
		d.cursor = 0
	}

	out := []string{
		bdr.Render("╭" + strings.Repeat("─", innerW) + "╮"),
		wrapPanel(hLeft + strings.Repeat(" ", hGap) + hRight),
		bdr.Render("├") + sep.Render(strings.Repeat("─", innerW)) + bdr.Render("┤"),
	}
	d.rowChoices = []int{-1, -1, -1}

	if len(ch) == 0 {
		out = append(out, wrapPanel("  "+s.Faint.Render("This model does not support configurable effort.")))
		d.rowChoices = append(d.rowChoices, -1)
	} else {
		for i, c := range ch {
			isSel := i == d.cursor
			marker := "  "
			lblStyle := s.Subtle
			detStyle := s.Faint
			if isSel {
				marker = s.SelMarker.Render("▸ ")
				lblStyle = s.BandText
				detStyle = s.BandTextDim
			}
			tag := ""
			if c.current {
				tag = " " + s.Faint.Render("current") + " "
				if isSel {
					tag = " " + s.BandTextDim.Render("current") + " "
				}
			}
			left := " " + marker + lblStyle.Render(c.label)
			if c.detail != "" {
				rem := innerW - ansi.StringWidth(left) - ansi.StringWidth(tag) - 3
				if rem >= 6 {
					left += "  " + detStyle.Render(ansi.Truncate(c.detail, rem, "…"))
				}
			}
			gap := max(innerW-ansi.StringWidth(left)-ansi.StringWidth(tag), 0)
			line := left + strings.Repeat(" ", gap) + tag
			if isSel {
				out = append(out, bdr.Render("│")+s.Band(line, innerW, true)+bdr.Render("│"))
			} else {
				out = append(out, wrapPanel(line))
			}
			d.rowChoices = append(d.rowChoices, i)
		}
	}

	verb := "apply"
	if d.forDraft {
		verb = "use for new session"
	}
	fLeft := " " + s.KeyHint.Render("↑↓") + " " + s.Faint.Render("pick · ") + s.KeyHint.Render("↵") + " " + s.Faint.Render(verb)
	fRight := s.KeyHint.Render("esc") + " " + s.Faint.Render("cancel") + " "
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

// openEffortPicker opens the Reasoning Effort Picker for the current draft or
// selected freeform session, refreshing live model effort catalogs in the
// background.
func (m *Shell) openEffortPicker() tea.Cmd {
	var models webapi.SessionModels
	if m.modelCatalog != nil {
		models = *m.modelCatalog
	} else {
		models = m.webSessionModels()
		sm := models
		m.modelCatalog = &sm
	}
	if m.draftActive {
		curB, curM := m.draftBackend, m.draftModel
		if curB == "" && curM == "" {
			curB, curM = models.Default.Backend, models.Default.Model
		}
		m.Overlay.Push(newEffortPickerDialog(models, curB, curM, m.draftEffort, true, func(effort string) tea.Cmd {
			norm, problem := m.checkSessionEffortPick(curB, curM, effort)
			if problem != "" {
				m.notice = noticeMsg{text: problem, isErr: true}
				return nil
			}
			m.draftEffort = norm
			m.notice = noticeMsg{text: "new session effort set to " + agent.EffortLabel(norm)}
			return nil
		}))
	} else if r, ok := m.selected(); ok {
		if !r.F.IsFreeform() || (m.engine == nil && m.remote == nil) {
			m.notice = noticeMsg{text: m.noAgent(" — cannot set effort"), isErr: true}
			return nil
		}
		curB, curM, curE := m.sessionModelTriple(r.F)
		id := r.F.ID
		m.Overlay.Push(newEffortPickerDialog(models, curB, curM, curE, false, func(effort string) tea.Cmd {
			if m.remote == nil {
				if _, problem := m.checkSessionEffortPick(curB, curM, effort); problem != "" {
					m.notice = noticeMsg{text: problem, isErr: true, id: id}
					return nil
				}
			}
			return m.switchSessionEffort(id, effort)
		}))
	} else {
		return nil
	}
	return m.fetchModelCatalogCmd(models)
}

// sessionModelTriple returns the resolved (backend, model, effort) for f.
func (m *Shell) sessionModelTriple(f domain.Session) (backend, model, effort string) {
	backend, model, effort = f.SessionBackend, f.SessionModel, f.SessionEffort
	if !f.IsFreeform() {
		return backend, model, effort
	}
	if m.remote != nil {
		if sess, ok := m.remote.sessions[f.ID]; ok && sess.Model != nil {
			return sess.Model.Backend, sess.Model.Model, sess.Model.Effort
		}
		if backend == "" && model == "" {
			return m.remote.defaultAgent.Backend, m.remote.defaultAgent.Model, effort
		}
		return backend, model, effort
	}
	if m.engine != nil {
		backend, model = m.engine.SessionModel(f)
		effort = m.engine.SessionEffort(f)
	}
	return backend, model, effort
}

// effortArgCompletions returns `/effort <level>` completions for a composer
// line starting with `/effort ` (in draft or on an open freeform session).
func (m *Shell) effortArgCompletions(r *sessionRow, prefix string) []webapi.Completion {
	var models webapi.SessionModels
	if m.modelCatalog != nil {
		models = *m.modelCatalog
	} else {
		models = m.webSessionModels()
	}
	var backend, model, curEffort string
	if r != nil {
		backend, model, curEffort = m.sessionModelTriple(r.F)
	} else {
		backend, model, curEffort = m.draftBackend, m.draftModel, m.draftEffort
		if backend == "" && model == "" {
			backend, model = models.Default.Backend, models.Default.Model
		}
	}
	var levels []string
	var known, supported bool
	if m.engine != nil {
		levels, known = m.engine.SessionModelEfforts(backend, model)
		supported = !known || len(levels) > 0
	} else {
		levels, known, supported = effortLevelsFor(models, backend, model)
	}
	if known && !supported {
		return nil
	}
	lower := strings.ToLower(strings.TrimSpace(prefix))
	type cand struct {
		name   string
		detail string
		cur    bool
	}
	cands := make([]cand, 0, len(levels)+1)
	cands = append(cands, cand{name: "default", detail: "model's own default", cur: curEffort == ""})
	for _, lvl := range levels {
		cands = append(cands, cand{name: lvl, detail: effortLevelHint(lvl), cur: curEffort == lvl})
	}
	var out []webapi.Completion
	for _, c := range cands {
		if lower != "" && !strings.HasPrefix(strings.ToLower(c.name), lower) {
			continue
		}
		det := c.detail
		if c.cur {
			if det != "" {
				det += " (current)"
			} else {
				det = "current"
			}
		}
		out = append(out, webapi.Completion{
			Text:   "/effort " + c.name,
			Detail: det,
			Group:  "session",
		})
	}
	return out
}

// effortArgPrefix checks whether text is an `/effort <arg>` completion context
// (i.e. `/effort ` followed by at most one partial word).
func effortArgPrefix(text string) (string, bool) {
	trimmedLeft := strings.TrimLeft(text, " \t\n")
	if !strings.HasPrefix(strings.ToLower(trimmedLeft), "/effort") {
		return "", false
	}
	rest := trimmedLeft[len("/effort"):]
	if rest == "" || (rest[0] != ' ' && rest[0] != '\t') {
		return "", false
	}
	arg := strings.TrimLeft(rest, " \t")
	if strings.ContainsAny(arg, " \t\n") {
		return "", false
	}
	return arg, true
}
