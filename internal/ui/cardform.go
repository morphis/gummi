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

// cardForm is the model of a new session: what it asks, where it runs,
// what it forks from, its budget and profile, and the one set of rules
// that refuses or creates it (submit). It draws nothing and reads no
// keys: the terminal's draft in the board pane (sessiondraft.go) and the
// web page's create (webcreate.go's webFill) both drive it, so the two
// faces cannot disagree about what a new session may be.
//
// Rule 0: it never acts on its own. A pasted issue reference is an offer;
// alt+g accepts it (github); enter only ever creates. Labels an import
// brings back are reported, never applied.
type cardForm struct {
	// sessionBackend and sessionModel are the agent and model a freeform
	// card's session will run on. The form has no row for them — the web
	// face's session draft picks them in its composer and webFill sets
	// them — so a card made in the terminal leaves both empty and runs on
	// the workspace's default.
	sessionBackend, sessionModel string

	repo repoPicker

	// name is the session's title when the person gives it one before it
	// starts; empty, the text's first line is the title.
	name textinput.Model
	text textarea.Model
	env  textinput.Model

	// base is the branch the card's work forks from, and baseCands the
	// branches the chosen repo actually has. An empty base means "what
	// the checkout has out", which is the default and what every card
	// did before bases were selectable.
	base       string
	baseCands  []string
	baseCursor int
	// checkedOut and branchesOf are the board's per-repo branch facts
	// (setRepoData), kept so a repo picked by hand offers its own branches.
	checkedOut map[string]string
	branchesOf map[string][]string
	// mainCheckout is the freeform kind's "runs in" choice: the session
	// works in the repository's main checkout instead of its own worktree
	// — no branch cut, no worktree created, nothing isolated. Selecting
	// it clears the fork-from row, which names a branch such a
	// session does not have; moving the kind row off freeform clears it,
	// because the row that sets it goes with the kind.
	mainCheckout bool
	// home is the row's third cell: an agent, working in a home of its
	// own (domain.Feature.Home). It is set with mainCheckout, never
	// without it — the home is the checkout the agent runs in — so every
	// rule above about a session with no branch holds for it unasked.
	home bool

	// focus names the setting a refusal is about (a cardStop), so the
	// draft can move its own cursor there (sessionDraft.syncFocus)
	focus   int
	errText string

	onSubmit func(formResult) tea.Cmd
}

// The settings a refusal can name (cardForm.focus), so a face can move
// its cursor to the one that needs changing.
const (
	cardStopRepo = iota
	cardStopName
	cardStopText
	cardStopEnvelope
	cardStopBase
)

// newCardForm builds the model of a new session (an agent is the
// session's "where" choice). repos and hasDefault shape the repository
// setting as in every other creation dialog;
// lastRepo preselects the repo chosen last time this session (a name
// that is not configured is ignored); defaultEnvelope prefills the budget.
func newCardForm(repos []string, hasDefault bool, lastRepo string, defaultEnvelope int, onSubmit func(formResult) tea.Cmd) *cardForm {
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

	repo := newRepoPicker(repos, hasDefault)
	for i, name := range repo.options() {
		if lastRepo != "" && name == lastRepo && repo.multi() {
			repo.idx = i
		}
	}
	d := &cardForm{
		repo: repo,
		name: name, text: text, env: env,
		onSubmit: onSubmit,
	}
	// the repository is the one field with no default, so a form that
	// still needs one opens on it; everything else opens in the text.
	if d.asksRepo() && d.repo.needsChoice() {
		d.focus = cardStopRepo
	} else {
		d.focus = cardStopText
	}
	d.text.Placeholder = cardPlaceholder
	return d
}

// cardPlaceholder is what the web's create offers a session as: say
// what you want done.
const cardPlaceholder = "Say what you want done. The first line is the title, unless you name it."

// Text is the box's current content.
func (d *cardForm) Text() string { return d.text.Value() }

// asksRepo reports whether the dialog has a repository to ask for: only
// in a workspace with more than one.
func (d *cardForm) asksRepo() bool {
	// an agent is in no repository, so a workspace of several asks none
	return d.repo.multi() && !d.home
}

// formRepo is the repository the card is created in: the chosen one.
func (d *cardForm) formRepo() string {
	return d.repo.name()
}

// submit validates and fires onSubmit.
func (d *cardForm) submit() (bool, tea.Cmd) {
	if d.asksRepo() && d.repo.needsChoice() {
		d.errText = repoUnchosenErr
		d.focus = cardStopRepo
		return false, nil
	}
	desc := strings.TrimSpace(d.text.Value())
	if desc == "" {
		d.errText = "description must not be empty"
		return false, nil
	}
	if _, err := domain.Slugify(d.title()); err != nil {
		d.errText = "the first line needs a letter or digit to make a title"
		if d.named() != "" {
			d.errText = "the name needs a letter or digit to make a title"
			d.focus = cardStopName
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
		Repo:           d.formRepo(),
		Base:           d.base,
		SessionBackend: d.sessionBackend, SessionModel: d.sessionModel,
		MainCheckout: d.mainCheckout, Home: d.home,
	}
	if d.onSubmit == nil {
		return true, nil
	}
	return true, d.onSubmit(res)
}

// --- rendering ---

const cardLabelW = 9 // "becomes" plus two spaces, the widest label

// A row of options is a horizontal list, and its length is the
// workspace's to decide: `repos:` names, profiles.yaml presets. On one
// line that list set the dialog's own width — a frame is as wide as its
// widest line no matter how wide the terminal is — so a workspace with a
// handful of repositories opened a new-card dialog wider than the
// screen, and the overlay clipped whatever hung off the edge (including,
// past a certain count, the options themselves and the box's right
// border). Rows that can grow that way fold instead (choiceRowLines):
// as many lines as they need, up to choiceMaxLines, then windowed
// around the selection.
const (
	// choiceSep is the gap between two options laid out side by side.
	choiceSep = "    "
	// choiceMaxLines caps how tall one folded row may get before it
	// windows instead of growing further. Three lines holds a dozen-odd
	// names at a usual dialog width and still leaves the description box
	// its own rows in a 24-row terminal; past that the row scrolls rather
	// than pushing the box under the fold. A short terminal tightens the
	// budget further — see cardForm.View.
	choiceMaxLines = 3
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
	return foldedRow(s, cardLabel(s, label), cardLabelW+2, choiceCells(s, focused, opts, idx, unsetLabel, numbered), idx, width, maxLines)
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
	const indent = cardLabelW + 2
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
func (d *cardForm) named() string { return strings.TrimSpace(d.name.Value()) }

// title is the card's title as Create would mint it: the name the person
// gave it, else the text's first line (cardmint.Mint).
func (d *cardForm) title() string {
	if n := d.named(); n != "" {
		return domain.DeriveTitle(n)
	}
	title, _, _ := domain.SplitFreeform(strings.TrimSpace(d.text.Value()))
	return title
}

// --- base and stack ------------------------------------------------------

// setBaseCands installs the branches the chosen repo has, with cur (the
// branch it currently has out) first so the row opens on the default.
// A repo with one branch offers no choice and the row is not a stop.
func (d *cardForm) setBaseCands(branches []string, cur string) {
	d.baseCands = branches
	d.baseCursor = 0
	for i, b := range branches {
		if b == cur {
			d.baseCursor = i
			break
		}
	}
	// The default is "whatever the checkout has out", which is stored as
	// an empty base rather than as the branch's name: a card that named
	// the branch explicitly would keep forking from it after the reader
	// moved the checkout on, which is not what "the default" means.
	d.base = ""
}

// baseChoices are the row's cells: the default first, then each branch.
func (d *cardForm) baseChoices() []string {
	out := make([]string, 0, len(d.baseCands)+1)
	out = append(out, "checked-out")
	return append(out, d.baseCands...)
}

// baseIdx is the selected cell of baseChoices.
func (d *cardForm) baseIdx() int {
	if d.base == "" {
		return 0
	}
	for i, b := range d.baseCands {
		if b == d.base {
			return i + 1
		}
	}
	return 0
}

// whereIdx is the selected cell of whereChoices.
func (d *cardForm) whereIdx() int {
	switch {
	case d.home:
		return 2
	case d.mainCheckout:
		return 1
	}
	return 0
}

// cycleWhere moves the "runs in" row. The main checkout has no branch,
// so moving onto it clears the fork-from row — a base names a branch
// this session will never have, and the readout above stops showing it
// the same frame. Moving back restores
// nothing: the rows open on their defaults, as a fresh form would.
func (d *cardForm) cycleWhere(dir int) {
	n := len(d.whereChoices())
	i := (d.whereIdx() + dir) % n
	if i < 0 {
		i += n
	}
	d.mainCheckout, d.home = i >= 1, i == 2
	if d.mainCheckout {
		d.base = ""
	}
}

// setRepoData hands the form the board's branch facts (each repo's checked-out
// branch and its branch list) and offers the selected repo's base candidates.
func (d *cardForm) setRepoData(checkedOut map[string]string, branches map[string][]string) {
	d.checkedOut, d.branchesOf = checkedOut, branches
	d.setBaseCands(branches[d.repo.name()], checkedOut[d.repo.name()])
}

// moveRepo runs move, a change of the repo row made by hand, and when it
// lands on a different repo offers that repo's own branches. Choosing the
// repo already selected leaves the base row as it was.
func (d *cardForm) moveRepo(move func()) {
	before := d.repo.name()
	move()
	if d.repo.name() != before {
		d.setRepoData(d.checkedOut, d.branchesOf)
	}
}

// setRepoChoices re-offers the repositories after a rescan (repoChoices). The
// base cursor stays on the branch it was on when that branch still exists,
// and an explicit base the user chose is kept.
func (d *cardForm) setRepoChoices(names []string, base map[string]string, branches map[string][]string) {
	prev := ""
	if d.baseCursor < len(d.baseCands) {
		prev = d.baseCands[d.baseCursor]
	}
	explicit := d.base
	d.repo.rechoose(names)
	d.setRepoData(base, branches)
	for i, b := range d.baseCands {
		if b == prev {
			d.baseCursor = i
			break
		}
	}
	d.base = explicit
}

// digitKey returns 1–9 for a bare digit key, else 0.
func digitKey(key tea.KeyPressMsg) int {
	if key.Mod != 0 || len(key.Text) != 1 || key.Text[0] < '1' || key.Text[0] > '9' {
		return 0
	}
	return int(key.Text[0] - '0')
}

func cardLabel(s *theme.Styles, label string) string {
	return "  " + s.Faint.Render(fmt.Sprintf("%-*s", cardLabelW, label))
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

// whereChoices is the "runs in" row's cells: the card's own worktree,
// which is what nearly every session wants and what every card minted
// before the choice existed got, then the main checkout, then an agent,
// in no repository at all.
func (d *cardForm) whereChoices() []string {
	return []string{"its own worktree", "the main checkout", "an agent"}
}
