package ui

import (
	"fmt"
	"strconv"
	"strings"

	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/ui/theme"
)

// cardForm is the model of a new session: what it asks, its name and its
// budget, and the one set of rules
// that refuses or creates it (submit). It draws nothing and reads no
// keys: the terminal's draft in the workspace pane (sessiondraft.go) and the
// web page's create (webcreate.go's webFill) both drive it, so the two
// faces cannot disagree about what a new session may be.
//
// Rule 0: it never acts on its own. A pasted issue reference is an offer;
// alt+g accepts it (github); enter only ever creates. Labels an import
// brings back are reported, never applied.
type sessionForm struct {
	// sessionBackend and sessionModel are the agent and model a freeform
	// session's conversation will run on. The form has no row for them — the web
	// face's session draft picks them in its composer and webFill sets
	// them — so a session made in the terminal leaves both empty and runs on
	// the workspace's default.
	sessionBackend, sessionModel string

	// name is the session's title when the person gives it one before it
	// starts; empty, the text's first line is the title.
	name textinput.Model
	text textarea.Model
	env  textinput.Model

	// focus names the setting a refusal is about (a cardStop), so the
	// draft can move its own cursor there (sessionDraft.syncFocus)
	focus   int
	errText string

	onSubmit func(formResult) tea.Cmd
}

// The settings a refusal can name (cardForm.focus), so a face can move
// its cursor to the one that needs changing.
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

// cardPlaceholder is what the web's create offers a session as: say
// what you want done.
const sessionPlaceholder = "Say what you want done. The first line is the title, unless you name it."

// Text is the box's current content.
func (d *sessionForm) Text() string { return d.text.Value() }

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
		SessionBackend: d.sessionBackend, SessionModel: d.sessionModel,
	}
	if d.onSubmit == nil {
		return true, nil
	}
	return true, d.onSubmit(res)
}

// --- rendering ---

const sessionLabelW = 9 // "becomes" plus two spaces, the widest label

// A row of options is a horizontal list, and its length is the
// caller's to decide. On one line that list set the dialog's own width —
// a frame is as wide as its widest line no matter how wide the terminal
// is — so a long list opened a dialog wider than the screen, and the
// overlay clipped whatever hung off the edge. Rows that can grow that way fold instead (choiceRowLines):
// as many lines as they need, then windowed around the selection.
const (
	// choiceSep is the gap between two options laid out side by side.
	choiceSep = "    "
	// choiceMinWidth is the narrowest budget a folded row's options ever
	// get. A dialog drawn into a terminal narrower than its own floor
	// would otherwise hand the row a negative width and fold every option
	// onto a line of its own.
	choiceMinWidth = 16
)

// choiceCells renders each option as its own cell, in cycle order, with
// the unset chip ahead of them while nothing is chosen.
func choiceCells(s *theme.Styles, focused bool, opts []string, idx int, unsetLabel string, numbered bool) []string {
	cells := make([]string, 0, len(opts)+1)
	if idx < 0 {
		if focused {
			cells = append(cells, s.Band(" "+unsetLabel+" ", 0, true))
		} else {
			cells = append(cells, s.Error.Render(unsetLabel))
		}
	}
	for i, o := range opts {
		num := ""
		if numbered && i < 9 {
			num = s.Faint.Render(strconv.Itoa(i+1)) + " "
		}
		switch {
		case i == idx && focused:
			cells = append(cells, num+s.Band(s.BandMarker(true)+s.BandText.Render(o)+" ", 0, true))
		case i == idx:
			cells = append(cells, num+s.KeyHint.Render("▸ ")+s.Base.Render(o))
		default:
			cells = append(cells, num+s.Faint.Render(o))
		}
	}
	return cells
}

// packChoices folds cells into lines at most width columns wide, and
// reports the line each cell landed on. A cell wider than the whole
// budget is truncated rather than allowed to set the width.
func packChoices(cells []string, width int, sep string) (lines []string, lineOf []int) {
	if width < 1 {
		width = 1
	}
	lineOf = make([]int, len(cells))
	cur, curW := "", 0
	for i, c := range cells {
		cw := ansi.StringWidth(c)
		if cw > width {
			c = ansi.Truncate(c, width, "…")
			cw = ansi.StringWidth(c)
		}
		switch {
		case cur == "":
			cur, curW = c, cw
		case curW+ansi.StringWidth(sep)+cw <= width:
			cur += sep + c
			curW += ansi.StringWidth(sep) + cw
		default:
			lines = append(lines, cur)
			cur, curW = c, cw
		}
		lineOf[i] = len(lines)
	}
	if cur != "" {
		lines = append(lines, cur)
	}
	return lines, lineOf
}

// foldChoices lays cells out over at most maxLines lines of width
// columns. When they don't all fit it keeps the window around the cell
// at sel — the selected option is the one that must always be on screen
// — and tails the last line with how many the window leaves off, so a
// short row never reads as the whole list.
func foldChoices(s *theme.Styles, cells []string, sel, width, maxLines int, sep string) []string {
	if len(cells) == 0 {
		return nil
	}
	lines, _ := packChoices(cells, width, sep)
	if len(lines) <= maxLines {
		return lines
	}
	// the tail's room has to come out of the cells' budget, so pack again
	// against the narrower width before choosing the window.
	var lineOf []int
	lines, lineOf = packChoices(cells, width-ansi.StringWidth(choiceTail(s, len(cells))), sep)
	if len(lines) <= maxLines {
		return lines
	}
	start := clamp(lineOf[clamp(sel, 0, len(cells)-1)]-maxLines/2, 0, len(lines)-maxLines)
	hidden := 0
	for _, l := range lineOf {
		if l < start || l >= start+maxLines {
			hidden++
		}
	}
	out := append([]string(nil), lines[start:start+maxLines]...)
	if hidden > 0 {
		out[len(out)-1] += choiceTail(s, hidden)
	}
	return out
}

// choiceTail names what a windowed row is not showing.
func choiceTail(s *theme.Styles, n int) string {
	return s.Faint.Render(fmt.Sprintf("  +%d", n))
}

// choiceRowLines is choiceRow for a row whose options may not fit beside
// each other in width columns: the row folds, continuation lines
// indented under the first option so the label still reads as one row's.
func choiceRowLines(s *theme.Styles, focused bool, label string, opts []string, idx int, unsetLabel string, numbered bool, width, maxLines int) []string {
	return foldedRow(s, sessionLabel(s, label), sessionLabelW+2, choiceCells(s, focused, opts, idx, unsetLabel, numbered), idx, width, maxLines)
}

// foldReadout folds an already-labelled row — the draft's `from`, a
// dialog's labelled value — to width, indenting its continuation lines
// under the value (the label column, cardLabelW, plus its margin) so the
// row still reads as one. It wraps rather than truncates: the
// `becomes` line carries the derived title with DeriveTitle's own
// ellipsis where a long first line was cut to maxTitleLen, and that cut
// is the whole reason the title is shown there at all — a second,
// width-driven ellipsis on top of it would hide exactly what the line
// exists to say.
func foldReadout(line string, width int) []string {
	const indent = sessionLabelW + 2
	if width < 1 || ansi.StringWidth(line) <= width {
		return []string{line}
	}
	rows := strings.Split(ansi.Wrap(line, max(width-indent, choiceMinWidth), " -·"), "\n")
	for i := 1; i < len(rows); i++ {
		rows[i] = strings.Repeat(" ", indent) + rows[i]
	}
	return rows
}

// wrapHint folds a key line to width. The hints are " · "-separated
// lists of "key does thing", and the text-row hint alone is over a
// hundred columns — on an 80-column terminal it, not the form, was what
// set the dialog's width, and the frame ran off both edges of the
// screen whatever the repo row did. Breaks land only on a separator, so
// a key never ends up on a different line from what it does.
func wrapHint(hint string, width int) []string {
	const sep = " · "
	if width < 1 || ansi.StringWidth(hint) <= width {
		return []string{hint}
	}
	var lines []string
	cur := ""
	for _, part := range strings.Split(hint, sep) {
		switch {
		case cur == "":
			cur = part
		case ansi.StringWidth(cur)+ansi.StringWidth(sep)+ansi.StringWidth(part) <= width:
			cur += sep + part
		default:
			lines = append(lines, cur)
			cur = part
		}
	}
	if cur != "" {
		lines = append(lines, cur)
	}
	return lines
}

// named is the name the person typed, "" for none.
func (d *sessionForm) named() string { return strings.TrimSpace(d.name.Value()) }

// title is the session's title as Create would mint it: the name the person
// gave it, else the text's first line (sessionmint.Mint).
func (d *sessionForm) title() string {
	if n := d.named(); n != "" {
		return domain.DeriveTitle(n)
	}
	title, _, _ := domain.SplitFreeform(strings.TrimSpace(d.text.Value()))
	return title
}

func sessionLabel(s *theme.Styles, label string) string {
	return "  " + s.Faint.Render(fmt.Sprintf("%-*s", sessionLabelW, label))
}

// foldedRow prefixes a folded option row with its already-rendered
// label, indenting the continuation lines by the label cell's width
// (indent, which differs between the top-level rows and the expanded
// option rows under "runs as").
func foldedRow(s *theme.Styles, prefix string, indent int, cells []string, sel, width, maxLines int) []string {
	lines := foldChoices(s, cells, sel, max(width-indent, choiceMinWidth), maxLines, choiceSep)
	if len(lines) == 0 {
		return []string{prefix}
	}
	rows := make([]string, len(lines))
	for i, ln := range lines {
		if i == 0 {
			rows[i] = prefix + ln
			continue
		}
		rows[i] = strings.Repeat(" ", indent) + ln
	}
	return rows
}
