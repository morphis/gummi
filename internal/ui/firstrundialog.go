package ui

// The first-run setup as the terminal draws it: an overlay over the workspace
// with at most two screens — the agent, then its model. The rules (which
// agents, which model is preselected) are internal/firstrun's; this file
// only draws them and moves a cursor.

import (
	"context"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/morphis/gummi/internal/firstrun"
	"github.com/morphis/gummi/internal/ui/theme"
)

type firstRunScreen int

const (
	firstRunAgent firstRunScreen = iota
	firstRunModels
)

type firstRunDialog struct {
	m      *Shell
	w      firstrun.Wizard
	screen firstRunScreen
	// agent indexes w.Agents; model indexes that agent's Models.
	agent, model int
	err          string
	saving       bool
}

func newFirstRunDialog(m *Shell, w firstrun.Wizard) *firstRunDialog {
	d := &firstRunDialog{m: m, w: w}
	for i, a := range w.Agents {
		if a.Name == w.Agent {
			d.agent = i
		}
	}
	d.pick()
	if w.AskAgent {
		d.screen = firstRunAgent
	} else {
		d.screen = firstRunModels
	}
	return d
}

func (d *firstRunDialog) ID() string { return "first-run" }

func (d *firstRunDialog) current() firstrun.Agent {
	if d.agent < len(d.w.Agents) {
		return d.w.Agents[d.agent]
	}
	return firstrun.Agent{}
}

// pick sets the model cursor to the current agent's preselection.
func (d *firstRunDialog) pick() {
	a := d.current()
	d.model = 0
	for i, id := range a.Models {
		if id == a.Model {
			d.model = i
		}
	}
}

func (d *firstRunDialog) usable(i int) bool {
	return i >= 0 && i < len(d.w.Agents) && d.w.Agents[i].Status == firstrun.Usable
}

// answer is what the dialog holds, as the rules take it.
func (d *firstRunDialog) answer() firstrun.Answer {
	a := d.current()
	model := ""
	if d.model < len(a.Models) {
		model = a.Models[d.model]
	}
	return firstrun.Answer{Backend: a.Name, Model: model}
}

func (d *firstRunDialog) HandleKey(key tea.KeyPressMsg) (bool, tea.Cmd) {
	if d.saving {
		return false, nil
	}
	switch key.String() {
	case "esc":
		return true, d.m.skipFirstRun()
	case "backspace":
		if d.screen == firstRunModels && d.w.AskAgent {
			d.screen, d.err = firstRunAgent, ""
		}
		return false, nil
	}
	switch d.screen {
	case firstRunAgent:
		return d.keyAgent(key.String())
	case firstRunModels:
		if key.String() == "enter" {
			d.saving, d.err = true, ""
			return false, d.save()
		}
		d.keyModels(key.String())
	}
	return false, nil
}

func (d *firstRunDialog) keyAgent(k string) (bool, tea.Cmd) {
	step := 0
	switch k {
	case "down", "j", "tab":
		step = 1
	case "up", "k", "shift+tab":
		step = -1
	case "enter":
		if firstrun.Preselected(d.w.Agents, "") == "" {
			return true, d.m.skipFirstRun()
		}
		d.pick()
		d.screen = firstRunModels
		return false, nil
	}
	for i := d.agent + step; step != 0 && i >= 0 && i < len(d.w.Agents); i += step {
		if d.usable(i) {
			d.agent = i
			break
		}
	}
	return false, nil
}

func (d *firstRunDialog) keyModels(k string) {
	n := len(d.current().Models)
	if n == 0 {
		return
	}
	switch k {
	case "up", "k", "left", "h", "shift+tab":
		d.model = (d.model + n - 1) % n
	case "down", "j", "right", "l", "tab":
		d.model = (d.model + 1) % n
	}
}

// save writes the default agent and model off the loop.
func (d *firstRunDialog) save() tea.Cmd {
	ops, w, ans := d.m.firstRunOps(), d.w, d.answer()
	return func() tea.Msg {
		if err := ops.save(context.Background(), w, ans); err != nil {
			return firstRunDoneMsg{err: err}
		}
		return firstRunDoneMsg{notice: firstrun.Saved(ans)}
	}
}

func (d *firstRunDialog) View(s *theme.Styles, w, _ int) string {
	inner := max(min(w-12, 90), 30)
	var b strings.Builder
	total := 2
	if !d.w.AskAgent {
		total = 1
	}
	step := int(d.screen) + 1
	if !d.w.AskAgent {
		step--
	}
	var keys string
	switch d.screen {
	case firstRunAgent:
		b.WriteString(s.Base.Render("Which agent should gummi run?") + "\n\n")
		for i, a := range d.w.Agents {
			mark, style := "  ", s.Base
			if a.Status != firstrun.Usable {
				style = s.Faint
			} else if i == d.agent {
				mark, style = s.BandMarker(true), s.Subtle
			}
			b.WriteString(mark + style.Render(fmt.Sprintf("%-10s %s", a.Name, a.Status)) + "\n")
			if a.Hint != "" {
				b.WriteString(ansi.Truncate("      "+s.Faint.Render(a.Hint), inner, "…") + "\n")
			}
		}
		if firstrun.Preselected(d.w.Agents, "") == "" {
			b.WriteString("\n" + s.Base.Render("No agent is usable yet. Continue leaves the choice to each session.") + "\n")
			keys = "enter continue · esc skip"
		} else {
			keys = "↑/↓ choose · enter continue · esc skip"
		}
	case firstRunModels:
		a := d.current()
		b.WriteString(s.Base.Render("Which model should new sessions run on "+a.Name+"?") + "\n\n")
		for i, id := range a.Models {
			mark, style := "  ", s.Base
			if i == d.model {
				mark, style = s.BandMarker(true), s.Subtle
			}
			b.WriteString(ansi.Truncate(mark+style.Render(id), inner, "…") + "\n")
		}
		b.WriteString("\n" + s.Faint.Render("A session may pick another agent and model when it starts, or switch later.") + "\n")
		if d.saving {
			b.WriteString(s.Faint.Render("saving…") + "\n")
		}
		keys = "↑/↓ model · enter save · backspace back · esc skip"
	}
	if d.err != "" {
		b.WriteString("\n" + s.Error.Render(ansi.Wordwrap(d.err, inner, " ")) + "\n")
	}
	b.WriteString("\n" + s.Faint.Render(keys))
	return closeOutFrame(s, fmt.Sprintf("Set up gummi · %d/%d", step, total), b.String())
}
