package ui

import (
	"context"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/ui/theme"
)

// A new session starts the way a coding agent does: in its conversation,
// not in a dialog. `n` turns the workspace's pane into an empty session — a
// composer with the keyboard, and one strip of settings above it that
// already holds the defaults — and the first message sent is what creates
// the session and its first turn. The web face's draft (session.js) is the
// same idea; this is the terminal's.
//
// The draft holds no rules of its own. Its model is the new-session form
// (sessionform.go) run without its view, the way the web's POST /api/sessions
// runs it (webcreate.go): the budget and the agent are that form's rows,
// its submit is the one
// validation, and createSession/sessionCreated are what follow. What the draft
// adds is the way in: a setting is a chip in the strip, changed by
// shift+tab and the arrows or by a slash command typed in the composer.
//
// There is no name to give: the first line is the title until gummi names
// the session from its first message (engine/sessionname.go), and /rename
// retitles it later.

// sessionDraft is the open draft: the form it drives, and whether the
// keyboard is in the settings strip rather than the composer.
type sessionDraft struct {
	form *sessionForm
	// chips is the strip holding the keyboard; chip is the setting it is
	// on. In the composer, chip still remembers where shift+tab returns.
	chips bool
	chip  draftChip
	// models is whether the model chip is offered: only with an engine
	// that can say which agents this host runs.
	models bool
}

// draftChip is one setting in the strip.
type draftChip int

const (
	chipModel draftChip = iota
	chipBudget
)

// draftPlaceholder is the composer's line while it is empty.
const draftPlaceholder = "What should this session do?"

// openSessionDraft opens the draft, or brings back the one left with
// words in it, and applies preset (the T gesture's session below) to it.
func (m *Shell) openSessionDraft(preset func(*sessionForm)) tea.Cmd {
	m.setTab(TabWorkspace)
	d := m.draft
	if d == nil {
		d = m.draftKept
		m.draftKept = nil
	}
	if d == nil {
		d = m.newSessionDraft()
	}
	m.draft = d
	if preset != nil {
		preset(d.form)
	}
	d.focusComposer()
	return nil
}

// newSessionDraft builds a draft over a fresh form: the composer is the
// thread's own (newThreadInput), so the draft looks like the session it
// becomes, with the form's limit on how much a first message may hold.
func (m *Shell) newSessionDraft() *sessionDraft {
	f := m.openSessionForm()
	in := newThreadInput(m.styles)
	in.CharLimit = f.text.CharLimit
	in.Placeholder = draftPlaceholder
	f.text = in
	d := &sessionDraft{form: f, models: m.engine != nil}
	m.draftDefaultPair(f)
	f.onSubmit = func(res formResult) tea.Cmd {
		create := m.createSession(res)
		return func() tea.Msg {
			msg := create()
			if _, ok := msg.(sessionCreatedMsg); ok {
				return msg
			}
			// no session: the draft comes back with what was typed in it
			return draftFailedMsg{draft: d, msg: msg}
		}
	}
	return d
}

// draftFailedMsg is a draft's create that made no session: the draft and
// the message createSession answered with (a notice saying why).
type draftFailedMsg struct {
	draft *sessionDraft
	msg   tea.Msg
}

// draftFailed reopens the draft that could not be created, the reason
// beside its composer as well as in the notice.
func (m *Shell) draftFailed(msg draftFailedMsg) tea.Cmd {
	if n, ok := msg.msg.(noticeMsg); ok {
		msg.draft.form.errText = n.text
	}
	if m.draft == nil {
		m.draft = msg.draft
		m.setTab(TabWorkspace)
		msg.draft.focusComposer()
	}
	_, cmd := m.update(msg.msg)
	return cmd
}

// leaveDraft puts the draft away. Words in it are kept for the next `n`;
// an empty one is dropped, so the next opens on fresh defaults.
func (m *Shell) leaveDraft() {
	if strings.TrimSpace(m.draft.form.Text()) != "" {
		m.draftKept = m.draft
	}
	m.draft = nil
}

func (d *sessionDraft) focusComposer() {
	d.chips = false
	d.form.focus = sessionStopText
	d.form.env.Blur()
	d.form.text.Focus()
}

func (d *sessionDraft) focusChip(c draftChip) {
	d.chips = true
	d.chip = c
	d.form.text.Blur()
	if c == chipBudget {
		d.form.focus = sessionStopEnvelope
		d.form.env.Focus()
		d.form.env.CursorEnd()
	} else {
		d.form.env.Blur()
	}
}

// syncFocus follows the form where its submit moved focus: to the budget
// it refused over, which is a chip here.
func (d *sessionDraft) syncFocus() {
	switch d.form.focus {
	case sessionStopEnvelope:
		d.focusChip(chipBudget)
	default:
		d.focusComposer()
	}
}

// chipList is the strip's settings in order.
func (d *sessionDraft) chipList() []draftChip {
	if d.models {
		return []draftChip{chipModel, chipBudget}
	}
	return []draftChip{chipBudget}
}

// moveChip steps the strip's cursor by dir, wrapping.
func (d *sessionDraft) moveChip(dir int) {
	list := d.chipList()
	i := 0
	for j, c := range list {
		if c == d.chip {
			i = j
		}
	}
	d.focusChip(list[((i+dir)%len(list)+len(list))%len(list)])
}

// --- keys -------------------------------------------------------------------

// handleDraftKey is the draft's whole keyboard. tab and the alt+digits are
// the shell's, above every surface; everything else lands here.
func (m *Shell) handleDraftKey(msg tea.KeyPressMsg) tea.Cmd {
	d := m.draft
	f := d.form
	switch msg.String() {
	case "shift+tab":
		if d.chips {
			d.focusComposer()
		} else {
			d.focusChip(d.chip)
			if !d.has(d.chip) {
				d.focusChip(d.chipList()[0])
			}
		}
		return nil
	}
	if d.chips {
		return m.draftChipKey(msg)
	}
	switch msg.String() {
	case "esc":
		m.leaveDraft()
		return nil
	case "alt+enter", "ctrl+j":
		f.text.InsertString("\n")
		f.errText = ""
		return nil
	case "enter":
		return m.draftEnter()
	}
	f.text, _ = f.text.Update(msg)
	f.errText = ""
	return nil
}

// has reports whether c is in the strip right now.
func (d *sessionDraft) has(c draftChip) bool {
	for _, x := range d.chipList() {
		if x == c {
			return true
		}
	}
	return false
}

// draftChipKey answers a key while the strip has the keyboard: ←/→ move
// between settings, ↑/↓ and space change the one it is on, the budget
// takes digits as typed, and any other printable key goes back to the
// composer and types there — a person who starts writing while still in
// the strip never changes a setting by accident.
func (m *Shell) draftChipKey(msg tea.KeyPressMsg) tea.Cmd {
	d := m.draft
	f := d.form
	k := msg.String()
	switch k {
	case "esc", "enter":
		d.focusComposer()
		return nil
	case "left":
		d.moveChip(-1)
		return nil
	case "right":
		d.moveChip(1)
		return nil
	}
	if d.chip == chipBudget {
		if k == "up" || k == "down" {
			return nil
		}
		f.env, _ = f.env.Update(msg)
		f.errText = ""
		return nil
	}
	if d.chip == chipModel && (k == "space" || k == "up" || k == "down") {
		return m.openDraftModelPicker()
	}
	if msg.Text != "" && msg.Mod == 0 {
		d.focusComposer()
		f.text, _ = f.text.Update(msg)
		f.errText = ""
	}
	return nil
}

// draftEnter sends the first message — or, when the line is one of the
// draft's own commands, runs that instead.
func (m *Shell) draftEnter() tea.Cmd {
	d := m.draft
	f := d.form
	line := strings.TrimSpace(f.text.Value())
	if strings.HasPrefix(line, "/") && !strings.Contains(line, "\n") {
		name, arg, _ := strings.Cut(strings.TrimPrefix(line, "/"), " ")
		if c, ok := draftCommandNamed(name); ok {
			cmd, err := m.runDraftCommand(c, strings.TrimSpace(arg))
			if err != "" {
				f.errText = err
				return cmd
			}
			f.text.Reset()
			f.errText = ""
			return cmd
		}
		if isWord(name) && arg == "" {
			// a lone /word reads as a command that is not one; anything
			// else — a path, a sentence — is the message itself
			f.errText = "/" + name + " is not a setting here — " + draftCommandNames()
			return nil
		}
	}
	ok, cmd := f.submit()
	if !ok {
		d.syncFocus()
		return nil
	}
	m.draft = nil
	m.draftKept = nil
	return cmd
}

// --- slash commands -----------------------------------------------------------

// draftCommand is one of the draft's own slash commands: a setting named
// in words, for a person who would rather type it than walk the strip.
type draftCommand struct {
	name, arg, help string
}

var draftCommands = []draftCommand{
	{"model", "", "the agent and model it runs on"},
	{"budget", "<dollars>", "what it may spend — 0 is uncapped"},
}

func draftCommandNamed(name string) (draftCommand, bool) {
	for _, c := range draftCommands {
		if c.name == name {
			return c, true
		}
	}
	return draftCommand{}, false
}

func draftCommandNames() string {
	names := make([]string, len(draftCommands))
	for i, c := range draftCommands {
		names[i] = "/" + c.name
	}
	return strings.Join(names, " ")
}

// runDraftCommand applies c with arg. A setting named with no value puts
// the strip on that setting instead, where the arrows show what there is.
// The second result is the refusal, "" when it applied.
func (m *Shell) runDraftCommand(c draftCommand, arg string) (tea.Cmd, string) {
	d := m.draft
	f := d.form
	switch c.name {
	case "model":
		if !d.models {
			return nil, "no agent is set up on this workspace to pick a model from"
		}
		return m.openDraftModelPicker(), ""
	case "budget":
		if arg == "" {
			d.focusChip(chipBudget)
			return nil, ""
		}
		if _, err := domain.ParseDollars(arg); err != nil {
			return nil, "budget must be a dollar amount, like 5 or 12.50 (0 = uncapped)"
		}
		f.env.SetValue(strings.TrimPrefix(arg, "$"))
	}
	return nil, ""
}

// --- the model -----------------------------------------------------------------

// openDraftModelPicker is the session page's model picker (sessionmodel.go)
// for a session that does not exist yet: the agent tier, then that
// agent's models, and the pick lands on the draft instead of a session.
func (m *Shell) openDraftModelPicker() tea.Cmd {
	if m.engine == nil || m.draft == nil {
		return nil
	}
	cur := m.draft.form.sessionBackend
	var rows []command
	if m.engine != nil {
		b, mo := m.engine.DefaultChoice()
		rows = append(rows, command{id: "draft-backend:", label: pairWords(b, mo) + " — the workspace's default", available: true})
	}
	for _, name := range engine.SessionBackends {
		if name != cur && m.signedOut(name) {
			continue
		}
		installed := m.engine.HasAgent(name) || agentInstalled(name)
		label := name
		if name == cur {
			label += " · current"
		} else if !installed {
			label += " — not installed"
		}
		rows = append(rows, command{id: "draft-backend:" + name, label: label, available: installed})
	}
	m.Overlay.Push(newCommandMenu(rows, m.runDraftBackend))
	return nil
}

// runDraftBackend answers the agent tier: no agent is the default, and
// any other probes that agent's models off the loop.
func (m *Shell) runDraftBackend(id string) tea.Cmd {
	backend, ok := strings.CutPrefix(id, "draft-backend:")
	if !ok || m.draft == nil {
		return nil
	}
	if backend == "" {
		m.draftDefaultPair(m.draft.form)
		return nil
	}
	eng := m.engine
	return func() tea.Msg {
		return sessionModelsMsg{
			draft:   true,
			backend: backend,
			models:  eng.SessionModelChoices(context.Background(), backend),
		}
	}
}

// openDraftModelMenu is the model tier for the draft.
func (m *Shell) openDraftModelMenu(backend string, models []string) {
	if m.draft == nil || m.engine == nil {
		return
	}
	f := m.draft.form
	var rows []command
	for _, model := range models {
		rows = append(rows, m.sessionModelRow(backend, model, f.sessionBackend, f.sessionModel, model))
	}
	menu := newCommandMenu(rows, func(rowID string) tea.Cmd {
		model, ok := strings.CutPrefix(rowID, "session-model:")
		if !ok {
			if model, ok = strings.CutPrefix(rowID, "session-model-typed:"); !ok {
				return nil
			}
		}
		if problem := m.checkSessionPick(backend, model); problem != "" {
			m.notice = noticeMsg{text: sanitize(problem), isErr: true}
			return nil
		}
		if m.draft != nil {
			m.draft.form.sessionBackend, m.draft.form.sessionModel = backend, model
		}
		return nil
	})
	menu.dynamic = func(q string) []command {
		return []command{{id: "session-model-typed:" + q, label: "use " + q + " on " + backend, available: true}}
	}
	m.Overlay.Push(menu)
}

// --- view -----------------------------------------------------------------------

// draftPrompt is what a draft is called before anything is typed in it,
// in the head and the session list: a question, not "new session".
const draftPrompt = "what should we work on?"

// draftLine is the first line of what is typed in a draft: the session's
// title until gummi names it from its first message.
func draftLine(text string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	return strings.TrimSpace(line)
}

// draftHeadline is the draft's head: the first line typed, named the way the
// session will be, or — nothing typed yet — the question it starts from.
func draftHeadline(s *theme.Styles, text string, w int) string {
	line := draftLine(text)
	if line == "" {
		return s.DialogTitle.Render(draftPrompt) + s.Faint.Render("  ·  your first message starts it")
	}
	return s.DialogTitle.Render(ansi.Truncate(line, max(w, 1), "…"))
}

// draftView draws the draft over the whole pane: a head saying what this
// is, the room the conversation will fill, and at the bottom — where the
// session's own composer will be — the settings strip and the composer.
func (m *Shell) draftView(w, h int) string {
	s := m.styles
	d := m.draft
	f := d.form

	head := []string{
		draftHeadline(s, f.Text(), max(w, 0)),
		s.Faint.Render(strings.Repeat("─", max(w, 0))),
	}

	var foot []string
	if f.errText != "" {
		for _, row := range strings.Split(ansi.Wrap(f.errText, max(w-2, 1), " -"), "\n") {
			foot = append(foot, "  "+s.Error.Render(row))
		}
	}
	// the strip sits a blank row above the composer, and the composer a
	// blank row above the status bar — the room the session page's own
	// composer has — so settings, message and keys read as three things
	for _, row := range m.draftStrip(w - 1) {
		// one column in, so a setting's words start under the message's
		// rather than under the composer's bar
		foot = append(foot, " "+row)
	}
	foot = append(foot, "")
	f.text.SetWidth(max(w, 1))
	foot = append(foot, strings.Split(f.text.View(), "\n")...)
	foot = append(foot, "")
	// the status bar names the message's keys; the row here says only
	// what it does not: a setting's keys
	if d.chips {
		foot = append(foot, s.Faint.Render(ansi.Truncate(d.hint(), max(w, 0), "…")))
	}

	room := h - len(head) - len(foot)
	body := d.body(s, w)
	if len(body) > room {
		body = body[:max(room, 0)]
	}
	out := append([]string{}, head...)
	out = append(out, body...)
	for i := len(body); i < room; i++ {
		out = append(out, "")
	}
	out = append(out, foot...)
	if len(out) > h {
		out = out[len(out)-max(h, 0):]
	}
	return strings.Join(out, "\n")
}

// body is what the empty conversation says: how a session works, or —
// while the composer holds a slash — the draft's commands.
func (d *sessionDraft) body(s *theme.Styles, w int) []string {
	f := d.form
	line := strings.TrimSpace(f.text.Value())
	if strings.HasPrefix(line, "/") && !strings.Contains(line, "\n") {
		typed, _, _ := strings.Cut(strings.TrimPrefix(line, "/"), " ")
		var rows []string
		for _, c := range draftCommands {
			if !strings.HasPrefix(c.name, typed) {
				continue
			}
			cmd := "/" + c.name
			if c.arg != "" {
				cmd += " " + c.arg
			}
			rows = append(rows, "  "+s.KeyHint.Render(fmt.Sprintf("%-24s", cmd))+s.Faint.Render(c.help))
		}
		if len(rows) > 0 {
			return append([]string{""}, rows...)
		}
	}
	says := []string{
		"It works in the workspace beside every other session, and starts as soon as you send.",
	}
	says = append(says, "", "Paste #123 or an issue link on the first line to start from that issue.",
		"shift+tab or a / command changes a setting below.")
	out := []string{""}
	for _, l := range says {
		for _, row := range strings.Split(ansi.Wrap(l, max(w-4, 1), " "), "\n") {
			out = append(out, "  "+s.Faint.Render(row))
		}
	}
	return out
}

// draftStrip is the settings, one chip each, folded to the pane's width.
func (m *Shell) draftStrip(w int) []string {
	s := m.styles
	d := m.draft
	var cells []string
	sel := 0
	off := len(cells)
	for i, c := range d.chipList() {
		i += off
		label, value := d.chipText(c)
		focused := d.chips && d.chip == c
		if focused {
			sel = i
			if c == chipBudget {
				value = d.form.env.View()
			}
			cells = append(cells, s.Band(" "+label+" "+value+" ", 0, true))
			continue
		}
		cells = append(cells, " "+s.Faint.Render(label)+" "+value+" ")
	}
	// a faint dot between settings, not the form's wide gap: the cells
	// carry a space each side already, so the strip reads as one line of
	// settings rather than columns of a table
	return foldChoices(s, cells, sel, max(w, 1), 3, s.Faint.Render("·"))
}

// draftDefaultPair puts the workspace's default agent and model on a draft's
// form, both named (Engine.DefaultChoice), so its strip shows the model the
// session will run on rather than "the default".
func (m *Shell) draftDefaultPair(f *sessionForm) {
	if m.engine == nil {
		f.sessionBackend, f.sessionModel = "", ""
		return
	}
	f.sessionBackend, f.sessionModel = m.engine.DefaultChoice()
}

// pairWords is an agent and model as a person reads them: "sonnet · claude",
// or the agent alone when gummi knows no model for it.
func pairWords(backend, model string) string {
	if model == "" {
		return backend
	}
	return model + " · " + backend
}

// chipText is a chip's label and its value as the strip shows it.
func (d *sessionDraft) chipText(c draftChip) (string, string) {
	f := d.form
	switch c {
	case chipModel:
		switch {
		case f.sessionBackend == "":
			return "model", "the default"
		case f.sessionModel == "":
			return "model", f.sessionBackend
		}
		return "model", f.sessionBackend + " · " + f.sessionModel
	case chipBudget:
		env := strings.TrimSpace(f.env.Value())
		switch env {
		case "":
			return "budget", "the default"
		case "0":
			return "budget", "uncapped"
		}
		return "budget", "$" + strings.TrimPrefix(env, "$")
	}
	return "", ""
}

// hint is the line under the composer: the keys for where the keyboard is.
func (d *sessionDraft) hint() string {
	if d.chips {
		switch d.chip {
		case chipBudget:
			return "type a dollar amount · ←/→ setting · enter back to the message · esc back"
		case chipModel:
			return "space choose the model · ←/→ setting · enter back to the message · esc back"
		}
		return "↑/↓ choose · ←/→ setting · enter back to the message · esc back"
	}
	return "enter start · alt+enter newline · shift+tab settings · / commands · esc leave"
}

// draftBindings is the draft's key table, for help and the status bar.
func (m *Shell) draftBindings() []binding {
	return withHelpKey([]binding{
		{key: "enter", label: "start", help: "send the first message: the session is created and starts on it", bar: true},
		{key: "shift+tab", label: "settings", help: "move between the message and its settings (←/→ setting, ↑/↓ change)", bar: true},
		{key: "/", label: "commands", help: "type a setting instead: " + draftCommandNames()},
		{key: "alt+g", label: "import", help: "import the issue the first line names"},
		{key: "alt+enter", label: "newline", help: "a new line in the message"},
		{key: "esc", label: "leave", help: "leave the draft; what you typed is kept for the next n", bar: true},
	})
}

// draftPaste lands pasted text where the draft's keyboard is.
func (m *Shell) draftPaste(msg tea.PasteMsg) tea.Cmd {
	d := m.draft
	switch {
	case d.chips && d.chip == chipBudget:
		d.form.env, _ = d.form.env.Update(msg)
	case d.chips:
		d.focusComposer()
		fallthrough
	default:
		d.form.text, _ = d.form.text.Update(msg)
		d.form.errText = ""
	}
	return nil
}

// typing reports whether the draft's keyboard is taking free text,
// for the ? that would otherwise open help.
func (d *sessionDraft) typing() bool { return !d.chips || d.chip == chipBudget }

// isWord reports whether s is letters and dashes only.
func isWord(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && r != '-' {
			return false
		}
	}
	return true
}
