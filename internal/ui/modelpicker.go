package ui

import (
	"context"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/morphis/gummi/internal/ui/theme"
	"github.com/morphis/gummi/internal/webapi"
)

type modelCatalogMsg struct {
	models webapi.SessionModels
}

type modelChoice struct {
	backend   string
	model     string
	installed bool
	current   bool
}

// modelPickerDialog is the inline alt+m Model Picker matching gummi web's
// model picker: opens instantly from cached/suggested pairs, streams in live
// CLI catalogs when ready, and allows searching or typing any custom model id.
type modelPickerDialog struct {
	input      textinput.Model
	styledFor  *theme.Styles
	models     webapi.SessionModels
	curBack    string
	curModel   string
	forDraft   bool
	cursor     int
	rowChoices []int // local Y -> choice index (-1 for chrome/headers)
	onPick     func(backend, model string) tea.Cmd
}

func newModelPickerDialog(models webapi.SessionModels, curBack, curModel string, forDraft bool, onPick func(backend, model string) tea.Cmd) *modelPickerDialog {
	in := textinput.New()
	in.Prompt = ""
	in.Placeholder = "Search, or type any model id…"
	in.CharLimit = 120
	in.Focus()
	return &modelPickerDialog{
		input:    in,
		models:   models,
		curBack:  curBack,
		curModel: curModel,
		forDraft: forDraft,
		onPick:   onPick,
	}
}

func (*modelPickerDialog) ID() string { return "model-picker" }

func (d *modelPickerDialog) choices() []modelChoice {
	q := strings.ToLower(strings.TrimSpace(d.input.Value()))
	var out []modelChoice
	seen := map[string]bool{}
	add := func(b, mod string, installed bool) {
		key := b + "\x00" + mod
		if seen[key] {
			return
		}
		if q != "" && !strings.Contains(strings.ToLower(b+" "+mod), q) {
			return
		}
		seen[key] = true
		out = append(out, modelChoice{
			backend:   b,
			model:     mod,
			installed: installed,
			current:   b == d.curBack && mod == d.curModel,
		})
	}
	for _, ag := range d.models.Agents {
		if !ag.Installed {
			continue
		}
		if len(ag.Models) == 0 {
			add(ag.Name, "", true)
			continue
		}
		for _, mod := range ag.Models {
			add(ag.Name, mod, true)
		}
	}
	for _, r := range d.models.Recent {
		add(r.Backend, r.Model, true)
	}
	// If the user typed a custom model id not in the list, offer it directly.
	raw := strings.TrimSpace(d.input.Value())
	if raw != "" {
		b := d.curBack
		if b == "" {
			b = d.models.Default.Backend
		}
		if b == "" {
			for _, ag := range d.models.Agents {
				if ag.Installed {
					b = ag.Name
					break
				}
			}
		}
		if b != "" && !seen[b+"\x00"+raw] {
			out = append(out, modelChoice{backend: b, model: raw, installed: true})
		}
	}
	return out
}

func (d *modelPickerDialog) HandleKey(key tea.KeyPressMsg) (bool, tea.Cmd) {
	ch := d.choices()
	switch key.String() {
	case "esc":
		return true, nil
	case "up", "ctrl+p":
		if len(ch) > 0 && d.cursor > 0 {
			d.cursor--
		}
		return false, nil
	case "down", "ctrl+n":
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
			return true, d.onPick(pick.backend, pick.model)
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

func (d *modelPickerDialog) HandlePaste(msg tea.PasteMsg) tea.Cmd {
	var cmd tea.Cmd
	d.input, cmd = d.input.Update(msg)
	d.cursor = 0
	if cmd != nil {
		cmd = subscription(cmd)
	}
	return cmd
}

func (d *modelPickerDialog) HandleMouse(msg tea.MouseMsg, _, localY int) (bool, tea.Cmd) {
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
					return true, d.onPick(pick.backend, pick.model)
				}
				return true, nil
			}
		}
	}
	return false, nil
}

func (d *modelPickerDialog) View(s *theme.Styles, w, h int) string {
	boxW := min(max(w-6, 40), 62)
	innerW := max(boxW-2, 20)
	bdr := s.Base.Foreground(s.Theme.AccentLine)
	sep := s.Separator
	wrapPanel := func(str string) string {
		return bdr.Render("│") + s.FillPanel(str, innerW) + bdr.Render("│")
	}
	wrapSunk := func(str string) string {
		return bdr.Render("│") + s.FillSunk(str, innerW) + bdr.Render("│")
	}

	d.input.SetWidth(max(innerW-5, 12))
	if d.styledFor != s {
		st := d.input.Styles()
		st.Focused.Text = s.Base
		st.Focused.Placeholder = s.Faint
		st.Cursor.Color = s.Theme.Accent
		d.input.SetStyles(st)
		d.styledFor = s
	}

	title := "Model"
	if d.curBack != "" {
		title = "Model · " + titleWord(d.curBack)
	}
	hLeft := " " + s.DialogTitle.Render(title)
	hRight := s.Faint.Render("alt+m") + " "
	hGap := max(innerW-ansi.StringWidth(hLeft)-ansi.StringWidth(hRight), 1)

	ch := d.choices()
	if len(ch) > 0 {
		d.cursor = clamp(d.cursor, 0, len(ch)-1)
	} else {
		d.cursor = 0
	}

	type dispRow struct {
		isSec bool
		sec   string
		idx   int
		c     modelChoice
	}
	var rows []dispRow
	selRow := 0
	lastBack := ""
	for i, c := range ch {
		sec := strings.ToUpper(c.backend)
		if sec == "" {
			sec = "AGENT"
		}
		if sec != lastBack {
			rows = append(rows, dispRow{isSec: true, sec: sec})
			lastBack = sec
		}
		if i == d.cursor {
			selRow = len(rows)
		}
		rows = append(rows, dispRow{idx: i, c: c})
	}

	maxList := max(min(h-9, 14), 4)
	start, end := listWindow(len(rows), selRow, maxList)

	out := []string{
		bdr.Render("╭" + strings.Repeat("─", innerW) + "╮"),
		wrapPanel(hLeft + strings.Repeat(" ", hGap) + hRight),
		bdr.Render("├") + sep.Render(strings.Repeat("─", innerW)) + bdr.Render("┤"),
		wrapSunk(" " + s.AccentBold.Render(">") + " " + d.input.View()),
		bdr.Render("├") + sep.Render(strings.Repeat("─", innerW)) + bdr.Render("┤"),
	}
	d.rowChoices = []int{-1, -1, -1, -1, -1}

	if len(ch) == 0 {
		out = append(out, wrapPanel("  "+s.Faint.Render("No installed agents found.")))
		d.rowChoices = append(d.rowChoices, -1)
	} else {
		for _, r := range rows[start:end] {
			if r.isSec {
				out = append(out, wrapPanel(" "+s.PaneTitle.Render(r.sec)))
				d.rowChoices = append(d.rowChoices, -1)
				continue
			}
			c := r.c
			isSel := r.idx == d.cursor
			dot := s.ModelDot.Render("■")
			if c.backend == "opencode" || c.backend == "copilot" {
				dot = s.Info.Render("■")
			}
			label := c.model
			if label == "" {
				label = c.backend + " (default)"
			}
			lblStyle := s.Subtle
			if isSel {
				lblStyle = s.Base.Bold(true)
			}
			tag := ""
			if c.current {
				tag = " " + s.Faint.Render("current") + " "
				if isSel {
					tag = " " + s.BandTextDim.Render("current") + " "
				}
			}
			lead := " " + dot + " "
			avail := max(innerW-ansi.StringWidth(lead)-ansi.StringWidth(tag)-1, 6)
			left := lead + lblStyle.Render(ansi.Truncate(label, avail, "…"))
			gap := max(innerW-ansi.StringWidth(left)-ansi.StringWidth(tag), 0)
			line := left + strings.Repeat(" ", gap) + tag
			if isSel {
				out = append(out, bdr.Render("│")+s.Band(line, innerW, true)+bdr.Render("│"))
			} else {
				out = append(out, wrapPanel(line))
			}
			d.rowChoices = append(d.rowChoices, r.idx)
		}
	}

	verb := "switch (next turn)"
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

// openModelPicker opens the Model Picker instantly from in-memory choices and
// launches an async background refresh for installed CLI model catalogs.
func (m *Shell) openModelPicker() tea.Cmd {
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
		m.Overlay.Push(newModelPickerDialog(models, curB, curM, true, func(backend, model string) tea.Cmd {
			if m.remote == nil {
				if problem := m.checkSessionPick(backend, model); problem != "" {
					m.notice = noticeMsg{text: problem, isErr: true}
					return nil
				}
			}
			m.draftBackend, m.draftModel = backend, strings.TrimSpace(model)
			if m.draftEffort != "" {
				if _, problem := m.checkSessionEffortPick(m.draftBackend, m.draftModel, m.draftEffort); problem != "" {
					m.draftEffort = ""
				}
			}
			_, full, _ := formatModelDisplay(m.draftBackend, m.draftModel)
			m.notice = noticeMsg{text: "new session model set to " + full}
			return nil
		}))
	} else if r, ok := m.selected(); ok {
		if !r.F.IsFreeform() || (m.engine == nil && m.remote == nil) {
			m.notice = noticeMsg{text: m.noAgent(" — cannot switch model"), isErr: true}
			return nil
		}
		var curB, curM string
		if m.remote != nil {
			curB, curM = r.F.SessionBackend, r.F.SessionModel
			if sess, ok := m.remote.sessions[r.F.ID]; ok && sess.Model != nil {
				curB, curM = sess.Model.Backend, sess.Model.Model
			}
		} else {
			curB, curM = m.engine.SessionModel(r.F)
		}
		id := r.F.ID
		m.Overlay.Push(newModelPickerDialog(models, curB, curM, false, func(backend, model string) tea.Cmd {
			if m.remote == nil {
				if problem := m.checkSessionPick(backend, model); problem != "" {
					m.notice = noticeMsg{text: problem, isErr: true, id: id}
					return nil
				}
			}
			return m.switchSessionModel(id, backend, model)
		}))
	} else {
		return nil
	}
	return m.fetchModelCatalogCmd(models)
}

func (m *Shell) fetchModelCatalogCmd(base webapi.SessionModels) tea.Cmd {
	if m.remote != nil {
		return m.remoteLoadFormCmd()
	}
	if m.engine == nil {
		return nil
	}
	eng := m.engine
	return func() tea.Msg {
		sm := base
		sm.Agents = append([]webapi.SessionAgent(nil), base.Agents...)
		mergeSessionCatalogWithin(context.Background(), eng, &sm, modelPickerCatalogWait)
		return modelCatalogMsg{models: sm}
	}
}
