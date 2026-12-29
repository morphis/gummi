package ui

import (
	"fmt"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/ui/theme"
)

const (
	envelopeFieldInput = iota
	envelopeFieldButtons
)

// envelopeDialog is the modernized inline Budget dialog (alt+b / u): shows a
// visual progress meter, Remaining / Tokens breakdown, quick-raise presets
// (+$20, +$10), and a custom dollar input.
type envelopeDialog struct {
	session   domain.Session
	spend     domain.Spend
	live      float64
	input     textinput.Model
	styledFor *theme.Styles
	buttons   *buttonRow
	focus     int
	onSubmit  func(to int) tea.Cmd
	onSpend   func() tea.Cmd
	problem   string
}

func newEnvelopeDialog(f domain.Session, onSubmit func(int) tea.Cmd) *envelopeDialog {
	in := textinput.New()
	in.Prompt = "$ "
	in.Placeholder = "dollars (0 = uncapped)"
	in.CharLimit = 8
	in.SetWidth(24)
	in.Focus()
	return &envelopeDialog{
		session:  f,
		spend:    f.Spend,
		input:    in,
		onSubmit: onSubmit,
		buttons:  newButtonRow(button{label: "Cancel"}, button{label: "Set"}),
	}
}

// withSpend overrides the displayed spend with live + child-folded figures
// (matching the header, rail, and Spend overlay).
func (d *envelopeDialog) withSpend(sp domain.Spend, live float64) *envelopeDialog {
	d.spend = sp
	d.live = live
	return d
}

func (d *envelopeDialog) ID() string { return "envelope" }

func (d *envelopeDialog) submit() (bool, tea.Cmd) {
	raw := strings.TrimSpace(d.input.Value())
	if raw == "" {
		return true, nil
	}
	to, err := domain.ParseDollars(raw)
	if err != nil {
		d.problem = "a dollar amount, like 5 or 12.50"
		return false, nil
	}
	return true, d.onSubmit(to)
}

func (d *envelopeDialog) quickRaise(deltaCredits int) (bool, tea.Cmd) {
	base := d.session.Budget.Envelope
	if base < 0 {
		base = 0
	}
	return true, d.onSubmit(base + deltaCredits)
}

func (d *envelopeDialog) HandleKey(key tea.KeyPressMsg) (bool, tea.Cmd) {
	switch key.String() {
	case "esc":
		return true, nil
	case "S":
		if d.onSpend != nil {
			return true, d.onSpend()
		}
	case "alt+1":
		return d.quickRaise(2000) // +$20
	case "alt+2":
		return d.quickRaise(1000) // +$10
	case "tab", "shift+tab":
		d.setFocus((d.focus + 1) % 2)
		return false, nil
	}
	if d.focus == envelopeFieldButtons {
		switch key.String() {
		case "left", "h":
			d.buttons.Move(-1)
			return false, nil
		case "right", "l":
			d.buttons.Move(1)
			return false, nil
		case "enter":
			if d.buttons.Cursor() == 0 {
				return true, nil
			}
			return d.submit()
		}
		return false, nil
	}
	if key.String() == "enter" {
		return d.submit()
	}
	d.problem = ""
	var cmd tea.Cmd
	d.input, cmd = d.input.Update(key)
	if cmd != nil {
		cmd = subscription(cmd)
	}
	return false, cmd
}

func (d *envelopeDialog) setFocus(f int) {
	d.focus = f
	if f == envelopeFieldInput {
		d.input.Focus()
	} else {
		d.input.Blur()
	}
}

func (d *envelopeDialog) HandlePaste(msg tea.PasteMsg) tea.Cmd {
	if d.focus == envelopeFieldInput {
		var cmd tea.Cmd
		d.input, cmd = d.input.Update(msg)
		if cmd != nil {
			cmd = subscription(cmd)
		}
		return cmd
	}
	return nil
}

func (d *envelopeDialog) View(s *theme.Styles, w, _ int) string {
	boxW := min(max(w-6, 44), 60)
	innerW := max(boxW-2, 24)
	bdr := s.Base.Foreground(s.Theme.AccentLine)
	sep := s.Separator
	wrapPanel := func(str string) string {
		return bdr.Render("│") + s.FillPanel(str, innerW) + bdr.Render("│")
	}
	wrapSunk := func(str string) string {
		return bdr.Render("│") + s.FillSunk(str, innerW) + bdr.Render("│")
	}

	spent := d.spend.CreditEquivalent()
	if d.live > 0 {
		spent = d.live
	}
	env := float64(d.session.Budget.Envelope)
	pct := 0
	near := false
	now := "uncapped"
	if d.session.Budget.Envelope > 0 {
		now = domain.FormatDollars(env)
		pct = int((spent / env) * 100)
		near = pct >= 90
	}

	// Header row.
	hLeft := " " + s.DialogTitle.Render("Budget · "+ansi.Truncate(d.session.Name(), max(innerW-22, 10), "…"))
	hRight := ""
	if d.session.Budget.Envelope > 0 {
		pctStr := fmt.Sprintf("%d%% used", min(pct, 999))
		if near {
			hRight = s.Warning.Bold(true).Render(pctStr) + " "
		} else {
			hRight = s.Faint.Render(pctStr) + " "
		}
	}
	hGap := max(innerW-ansi.StringWidth(hLeft)-ansi.StringWidth(hRight), 1)

	// Big figure + Unicode progress bar.
	spentStr := estMark(d.spend) + domain.FormatDollars(spent)
	fig := " " + s.Base.Bold(true).Render(spentStr) + " " + s.Muted.Render("of "+now+" budget")
	barW := max(innerW-9, 12)
	barRow := " " + renderProgressBar(s, pct, barW, near) + " "
	if near {
		barRow += s.Warning.Bold(true).Render(fmt.Sprintf("%d%%", min(pct, 999)))
	} else {
		barRow += s.Muted.Render(fmt.Sprintf("%d%%", min(pct, 999)))
	}

	// Stats row (Remaining + Tokens).
	remStr := "uncapped"
	if d.session.Budget.Envelope > 0 {
		rem := max(env-spent, 0)
		remStr = domain.FormatDollars(rem)
	}
	remStyled := s.Base.Bold(true).Render(remStr)
	if near {
		remStyled = s.Warning.Bold(true).Render(remStr)
	}
	stat1 := " " + s.Muted.Render("Remaining ") + remStyled
	if d.spend.InputTokens > 0 || d.spend.OutputTokens > 0 {
		toks := fmt.Sprintf("%s in · %s out", humanTokens(d.spend.InputTokens), humanTokens(d.spend.OutputTokens))
		stat1 += "   " + s.Muted.Render("Tokens ") + s.Subtle.Render(toks)
	}

	// Quick raise chips.
	next20 := compactDollars(env + 2000)
	next10 := compactDollars(env + 1000)
	presets := " " + s.TagRec.Render("+$20 ("+next20+") alt+1") + "  " + s.TopMuted.Render("+$10 ("+next10+") alt+2")

	// Input styling (apply once per theme).
	d.input.SetWidth(max(innerW-14, 10))
	if d.styledFor != s {
		st := d.input.Styles()
		st.Focused.Text = s.Base
		st.Focused.Placeholder = s.Faint
		st.Focused.Prompt = s.AccentBold
		st.Cursor.Color = s.Theme.Accent
		d.input.SetStyles(st)
		d.styledFor = s
	}

	inLine := " " + s.Muted.Render("Custom: ") + d.input.View()

	out := []string{
		bdr.Render("╭" + strings.Repeat("─", innerW) + "╮"),
		wrapPanel(hLeft + strings.Repeat(" ", hGap) + hRight),
		bdr.Render("├") + sep.Render(strings.Repeat("─", innerW)) + bdr.Render("┤"),
		wrapPanel(fig),
		wrapPanel(barRow),
		wrapPanel(ansi.Truncate(stat1, innerW, "…")),
		bdr.Render("├") + sep.Render(strings.Repeat("─", innerW)) + bdr.Render("┤"),
		wrapPanel(presets),
		wrapSunk(inLine),
	}
	if d.problem != "" {
		out = append(out, wrapPanel(" "+s.Error.Render(d.problem)))
	}
	out = append(out,
		wrapPanel(" "+d.buttons.View(s, d.focus == envelopeFieldButtons)),
		bdr.Render("├")+sep.Render(strings.Repeat("─", innerW))+bdr.Render("┤"),
		wrapPanel(" "+s.KeyHint.Render("↵")+" "+s.Faint.Render("set · ")+s.KeyHint.Render("alt+1/2")+" "+s.Faint.Render("quick raise · ")+s.KeyHint.Render("S")+" "+s.Faint.Render("spend · ")+s.KeyHint.Render("esc")+" "+s.Faint.Render("cancel")),
		bdr.Render("╰"+strings.Repeat("─", innerW)+"╯"),
	)
	return strings.Join(out, "\n")
}
