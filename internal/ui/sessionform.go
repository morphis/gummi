package ui

import (
	"fmt"
	"strings"

	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/ui/theme"
)

// sessionForm is the model of a new session: what it asks, its name and its
// budget, and the one set of rules that refuses or creates it (submit).
// Both the minimal TUI overlay and the web face (webcreate.go's webFill)
// drive it, so the two faces cannot disagree about what a new session may be.
type sessionForm struct {
	sessionBackend, sessionModel, sessionEffort string

	name textinput.Model
	text textarea.Model
	env  textinput.Model

	focus   int
	errText string

	onSubmit func(formResult) tea.Cmd
}

const (
	sessionStopName = iota
	sessionStopText
	sessionStopEnvelope
)

// newSessionForm builds the model of a new session; defaultEnvelope prefills
// the budget.
func newSessionForm(defaultEnvelope int, onSubmit func(formResult) tea.Cmd) *sessionForm {
	text := textarea.New()
	text.CharLimit = threadInputCharLimit
	text.ShowLineNumbers = false
	text.SetWidth(descWidthMin)
	text.SetHeight(descHeightMin)
	text.Focus()
	name := textinput.New()
	name.Prompt = ""
	name.CharLimit = 200
	name.Placeholder = "optional — the first line of the text otherwise"
	env := textinput.New()
	env.SetWidth(12)
	env.CharLimit = 12
	env.SetValue(domain.DollarsInput(defaultEnvelope))

	d := &sessionForm{
		name: name, text: text, env: env,
		focus:    sessionStopText,
		onSubmit: onSubmit,
	}
	d.text.Placeholder = sessionPlaceholder
	return d
}

// sessionPlaceholder is what new-session creation offers as placeholder.
const sessionPlaceholder = "Say what you want done. The first line is the title, unless you name it."

// Text is the box's current content.
func (d *sessionForm) Text() string { return d.text.Value() }

func (d *sessionForm) named() string { return strings.TrimSpace(d.name.Value()) }

func (d *sessionForm) title() string {
	if n := d.named(); n != "" {
		return n
	}
	t, _, _ := domain.SplitFreeform(d.text.Value())
	return t
}

// submit validates and fires onSubmit.
func (d *sessionForm) submit() (bool, tea.Cmd) {
	desc := strings.TrimSpace(d.text.Value())
	if desc == "" {
		d.errText = "description must not be empty"
		return false, nil
	}
	if _, err := domain.Slugify(d.title()); err != nil {
		d.errText = "the first line needs a letter or digit to make a title"
		if d.named() != "" {
			d.errText = "the name needs a letter or digit to make a title"
			d.focus = sessionStopName
		}
		return false, nil
	}
	var env *int
	trimmed := strings.TrimSpace(d.env.Value())
	if trimmed != "" {
		n, err := domain.ParseDollars(trimmed)
		if err != nil {
			d.errText = "budget must be a dollar amount, like 5 or 12.50 (0 = uncapped)"
			return false, nil
		}
		env = &n
	}
	res := formResult{
		Desc: desc, Name: d.named(), Envelope: env,
		SessionBackend: d.sessionBackend, SessionModel: d.sessionModel, SessionEffort: d.sessionEffort,
	}
	if d.onSubmit == nil {
		return true, nil
	}
	return true, d.onSubmit(res)
}

// ID implements overlay.Dialog.
func (d *sessionForm) ID() string { return "new-session" }

// HandleKey implements overlay.Dialog for the minimal TUI new-session modal.
func (d *sessionForm) HandleKey(key tea.KeyPressMsg) (bool, tea.Cmd) {
	switch key.String() {
	case "esc":
		return true, nil
	case "ctrl+s", "enter":
		return d.submit()
	case "shift+enter", "alt+enter":
		d.text.InsertString("\n")
		return false, nil
	}
	d.errText = ""
	var cmd tea.Cmd
	d.text, cmd = d.text.Update(key)
	if cmd != nil {
		cmd = subscription(cmd)
	}
	return false, cmd
}

// HandlePaste implements overlay.Paster.
func (d *sessionForm) HandlePaste(msg tea.PasteMsg) tea.Cmd {
	d.errText = ""
	var cmd tea.Cmd
	d.text, cmd = d.text.Update(msg)
	if cmd != nil {
		cmd = subscription(cmd)
	}
	return cmd
}

// View implements overlay.Dialog.
func (d *sessionForm) View(s *theme.Styles, w, h int) string {
	styleFormTextarea(&d.text, s)
	dw, dh := dialogDescSize(w, h, 8)
	d.text.SetWidth(dw)
	d.text.SetHeight(dh)
	var b strings.Builder
	b.WriteString(s.DialogTitle.Render("new session") + "\n\n")
	b.WriteString(d.text.View() + "\n")
	if d.errText != "" {
		b.WriteString("\n" + s.Error.Render(d.errText) + "\n")
	}
	b.WriteString("\n" + s.Faint.Render("enter start · shift+enter newline · esc cancel"))
	return s.RenderDialog(b.String(), 0)
}

func styleFormTextarea(in *textarea.Model, s *theme.Styles) {
	if s == nil {
		return
	}
	plain := lipgloss.NewStyle()
	st := in.Styles()
	st.Focused.Base = plain
	st.Focused.CursorLine = plain
	st.Focused.EndOfBuffer = plain
	st.Focused.Text = s.Base
	st.Focused.Placeholder = s.Faint
	st.Focused.Prompt = s.KeyHint
	st.Blurred.Base = plain
	st.Blurred.CursorLine = plain
	st.Blurred.EndOfBuffer = plain
	st.Blurred.Text = s.Subtle
	st.Blurred.Placeholder = s.Faint
	st.Blurred.Prompt = s.Faint
	st.Cursor.Color = s.Theme.Accent
	in.SetStyles(st)
}

// openSessionForm builds the new-session form. It does not push it.
func (m *Shell) openSessionForm() *sessionForm {
	return newSessionForm(m.envelopePrefill(), m.createSession)
}

// sessionCreated is what the shell does once a session exists.
func (m *Shell) sessionCreated(msg sessionCreatedMsg) tea.Cmd {
	m.notice = noticeMsg{text: fmt.Sprintf("%s created", msg.f.Name())}
	if msg.open {
		m.openOnLoad = msg.f.ID
	}
	cmds := []tea.Cmd{m.loadRows}
	if msg.f.IsFreeform() {
		m.openOnLoad = msg.f.ID
		return tea.Batch(append(cmds, m.startFreeform(msg.f, msg.opening))...)
	}
	return tea.Batch(cmds...)
}
