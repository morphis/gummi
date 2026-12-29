package ui

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/morphis/gummi/internal/decisions"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/ui/theme"
)

type decisionKind string

const (
	decisionAsk     decisionKind = "ask"
	decisionBudget  decisionKind = "budget"
	decisionFailure decisionKind = "failure"
	decisionIdle    decisionKind = "idle"
	// decisionClosed is a session that has ended. It is a decision in the
	// same sense the others are — it names what is true and offers the
	// answers that remain — but the thing it reports has already
	// happened, so its head is a statement rather than a question.
	decisionClosed decisionKind = "closed"
)

// threadDecision is a render-time projection, not a second stored model.
// Step 4 makes open decisions durable; until then asks come from the live
// session and workflow options are regenerated from nextActions.
type threadDecision struct {
	// session is the session the decision is about.
	session  domain.SessionID
	key      string
	kind     decisionKind
	question string
	actions  []nextAction
	ask      *engine.Ask
}

// liveSessionFor is the session's conversation, if one is open: every place that
// answers an ask_user question reaches it through this, and it takes eng
// rather than m so it can run unchanged inside a tea.Cmd closure created
// before the answer.
func liveConversationFor(eng *engine.Engine, r sessionRow) *engine.Conversation {
	if eng == nil || !r.F.IsFreeform() {
		return nil
	}
	if ff := eng.Freeform(r.F.ID); ff != nil {
		return ff.Conversation()
	}
	return nil
}

func (m *Shell) openDecision(r sessionRow) *threadDecision {
	if m.remote != nil {
		if snap, ok := m.remoteSessionSnap(r.F.ID); ok {
			if ask := snap.PendingAsk; ask != nil {
				key := "ask|" + string(r.F.ID) + "|" + ask.CallID + "|" + ask.Question
				return &threadDecision{session: r.F.ID, key: key, kind: decisionAsk, question: ask.Question, ask: ask}
			}
			if snap.Busy {
				return nil
			}
		} else if d := m.remoteDecision(r.F.ID); d != nil {
			if ask := webDecisionToAsk(d); ask != nil {
				key := "ask|" + string(r.F.ID) + "|" + ask.CallID + "|" + ask.Question
				return &threadDecision{session: r.F.ID, key: key, kind: decisionAsk, question: ask.Question, ask: ask}
			}
		}
	}
	// the session agent's own question first, as decisions.Rank ranks it:
	// the agent waits inside ask_user, while a run's question keeps — and
	// shown behind a run's, its answer would go to the run instead
	sess := liveConversationFor(m.engine, r)
	if sess != nil {
		if ask := sess.PendingAsk(); ask != nil {
			key := "ask|" + string(r.F.ID) + "|" + ask.CallID + "|" + ask.Question
			return &threadDecision{session: r.F.ID, key: key, kind: decisionAsk, question: ask.Question, ask: ask}
		}
		if sess.Interactive && sess.Busy() {
			// the architect is mid-turn in this very thread: the composer
			// below is the input to a conversation still going, and there
			// is nothing to decide about work that has not finished. This
			// is §10.19's rule and it reads in one direction only — a bare
			// composer means an agent is working, so the moment one stops
			// working the composer must stop being bare. Suppressing the
			// decision for the whole life of an interactive session, as
			// this did, left a finished spec with no way to approve it on
			// the surface that is supposed to be the way through the
			// workflow.
			return nil
		}
	}

	in := m.nextInputFor(r)
	// stageActions, not nextActions: the picker renders the ANSWER SET —
	// the workflow answers to "what now" — while nextActions is the
	// action inventory's ranking feed and carries the per-session nudges
	// (the PR-review pull) that are reading surfaces rather than answers.
	// Rendering those here is what made the control a flat list of
	// equal-weight options in the first place (nextsteps.go's own doc).
	actions := stageActions(in)
	if len(actions) == 0 {
		return nil
	}
	kind := decisionIdle
	switch {
	// First, because a closed session is not any of the states below and
	// used to be excluded here rather than classified: this arm and
	// stageActions' own closed arm are what put a finished session's ending
	// and its remaining answers on the page at all.
	case in.closed():
		kind = decisionClosed
	case in.attn == attnFailure:
		kind = decisionFailure
	case in.attn == attnBudget:
		kind = decisionBudget
	}
	if kind == decisionIdle && r.F.IsFreeform() && r.F.Stage == domain.StageOpen {
		// A session has nothing to decide in the composer, running or
		// not: it is a conversation, and the composer is the next turn
		// of it. Pinning "choose what happens next" there turned every
		// line into an answer to a menu (DESIGN §19.8), and pinning
		// "stop it here" while a turn runs only duplicated the stop
		// already in that menu — on the web face it read as an answer
		// given "against" a branch revision nothing was actually being
		// decided against. A failure or an empty budget still asks,
		// since those are real decisions.
		return nil
	}
	question := decisionQuestion(kind, r, in)
	ids := make([]string, 0, len(actions))
	for _, action := range actions {
		ids = append(ids, action.id)
	}
	key := strings.Join([]string{string(kind), string(r.F.ID), string(r.F.Stage), strings.Join(ids, ",")}, "|")
	return &threadDecision{session: r.F.ID, key: key, kind: kind, question: question, actions: actions}
}

// visibleDecision is openDecision narrowed to a decision that currently fits
// on screen: nil both when there is no open decision and when there is one
// but windowDecisionBlock/framedDecisionCard drops it for lack of room (F21).
// The bar and every key handler that acts on a decision gate on this rather
// than bare openDecision(r) != nil, or they act on a picker the reader cannot
// see (BG-058).
//
// This computes visibility from the exact thread box geometry (header +
// composer + decision block) in O(1) without rendering the conversation body
// or mutating hitboxes / scroll state.
func (m *Shell) visibleDecision(r sessionRow) *threadDecision {
	d := m.openDecision(r)
	if d == nil {
		return nil
	}
	if m.width <= 0 || m.height <= 0 {
		// nothing has rendered at all yet (pre-WindowSizeMsg) — View()
		// itself refuses to draw at this size, so nothing is on screen.
		return nil
	}
	w, h := m.sessionThreadSize()
	if w <= 0 || h <= 0 {
		return nil
	}
	inner := m.threadInnerWidth(w)
	sep := 0
	if h >= composerBlankRows {
		sep = 1
	}
	footMin := strings.Count(m.inputBlock(m.styles, r, inner, h), "\n") + 1
	footLen := footMin + sep
	if footLen >= h {
		return nil
	}
	// threadHeader always emits at least 1 row for a valid session row.
	reserve := 1
	budget := max(h-footLen-reserve-sep, 1)
	lines, _ := m.openDecisionBlockWithMap(m.styles, r, inner, budget, false)
	if len(lines) == 0 {
		return nil
	}
	return d
}

// sessionThreadSize is the width and height threadView is actually given
// when it paints the open session's page: the main pane less any notice band
// Draw reserves before calling mainView, then sessionPageView's chrome rows.
func (m *Shell) sessionThreadSize() (int, int) {
	l := m.computeLayout()
	w := l.Main.Dx()
	h := l.Main.Dy()
	if band := m.noticeBand(max(l.Main.Dx()-4, 0)); len(band) > 0 {
		h = max(h-len(band)-1, 0)
	}
	crumb, blank := sessionPageChrome(h)
	return w, max(h-crumb-blank, 1)
}

// wordConsumer is the index of the option that consumes the composer's
// line, or -1 when none does: the follow-up session, whose row IS the
// composer's words — on a closed session the line someone types is what is
// wrong with the work, and the follow-up session is where that sentence
// belongs. Everything else has nowhere to spend words, so a typed line
// sends as a turn instead (DESIGN §6.3: prose is always accepted and
// always safe; it becomes a turn, never an action nobody offered).
func (d *threadDecision) wordConsumer() int {
	if d == nil || d.ask != nil {
		return -1
	}
	for i, action := range d.actions {
		if action.id == "newbug" {
			return i
		}
	}
	return -1
}

// optionCount is the number of rows the picker shows for this decision —
// the workflow actions, or a live ask's options plus the synthetic "Chat
// about this" row decisions.AskOptions appends. It is the one place that
// counts rows, so every bound check (↑↓, digit-select, the o-key's
// landing, answerDecision's enter guard) agrees on where the synthetic
// row lives without a shared constant (invariant, Considered approaches).
func (d *threadDecision) optionCount() int {
	if d.ask != nil {
		return len(d.askOptions())
	}
	return len(d.actions)
}

// askOptions is an ask-shaped decision's rows (decisions.AskOptions).
// Both faces read it.
func (d *threadDecision) askOptions() []decisions.Option {
	return decisions.AskOptions(d.ask)
}

// pickerView is the shared inline decision picker. The session thread feeds
// it a live ask_user question; it also renders regenerated workflow
// actions. Selection state is explicit so neither caller has to fake the
// other's model merely to reuse its renderer.
// pickerQuestionLines caps how far a question may wrap onto its own
// rows. A cap is still what stops a long one from eating the answers it
// is asking about; two was the wrong number for it.
//
// "Two is enough for the questions the guide actually poses" was this
// constant's justification and it did not survive contact: all four
// ask_user questions in round 3's drive overran it, and in three of them
// what fell off the end was the actual question — the summary was on
// screen and "Ready to move on to diagnosing the root cause?" was not,
// along with the question mark. Nothing else carries the text either: the
// inbox row is one line, pgup scrolls the transcript and leaves the pinned
// block alone, and only the card_events row has it in full. A control
// whose whole job is to ask something must be able to finish the sentence.
//
// Four is sized off those four questions (the longest needed three at 120
// columns) with one row of slack, and it is still a cap — the options
// underneath are what the reader cannot do without, and expandHighlighted
// spends what is left on the selected one.
const pickerQuestionLines = 4

// pickerHead renders the control's opening rows: the title, with the
// question beside it when it fits and beneath it when it does not.
//
// The question is what the control is for, so it is never the thing that
// gives up width. At the widths the thread is actually driven at, keeping
// it on the title's line meant truncating it away — "review is ready for
// y…" — which is the one row on the page that has to survive.
func pickerHead(s *theme.Styles, title, question string, width int) []string {
	t, q := sanitize(title), sanitize(question)
	if ansi.StringWidth(q) <= max(width-ansi.StringWidth(t)-2, 0) {
		return []string{s.Muted.Render(t) + "  " + s.Base.Render(q)}
	}
	out := []string{s.Muted.Render(t)}
	wrapped := strings.Split(wrapText(q, max(width-1, 8)), "\n")
	if len(wrapped) > pickerQuestionLines {
		wrapped = wrapped[:pickerQuestionLines]
		wrapped[pickerQuestionLines-1] = ansi.Truncate(wrapped[pickerQuestionLines-1], max(width-2, 4), "") + "…"
	}
	for _, l := range wrapped {
		out = append(out, " "+s.Base.Render(l))
	}
	return out
}

func pickerView(s *theme.Styles, title, question string, options []decisions.Option, selected int, picked map[int]bool, multi bool, w int, armed bool) string {
	width := max(w-2, 10)
	var b strings.Builder
	for _, l := range pickerHead(s, title, question, width) {
		b.WriteString(l + "\n")
	}
	for i, option := range options {
		// maxExtra 0: pickerView renders every option at once with no
		// notion of the vertical budget the caller actually has, so it
		// can only ever afford the one truncated line it always has
		// (F20's wrap is openDecisionBlock's own call to make, once it
		// knows what's left over — expandHighlighted, below).
		for _, l := range pickerOptionLines(s, option, i, selected, picked, multi, width, 0, armed) {
			b.WriteString(l + "\n")
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// pickerOptionLines renders one option's row. With maxExtra 0 (every
// caller but expandHighlighted) it is exactly one line, truncated — the
// marker, the multi-pick box, the number, the label and its detail, cut
// off mid-word if they don't fit, the way this whole row has always
// rendered.
//
// With maxExtra > 0 — asked only of the highlighted option, and only when
// windowDecisionBlock found the block genuinely had rows to spare (F20) —
// a row too long for one line spills its detail onto up to maxExtra
// continuation lines instead of losing the tail to "…". The label and the
// row's own furniture stay on the first line unchanged; only the detail,
// the part that actually runs long ("please point me at the rig…"),
// wraps.
//
// armed says whether enter actually answers this picker right now
// (decisionArmed): the highlighted row wears its bright marker and title
// paint only while armed. The moment something else has taken the
// composer's line — a verb, the confirm chip, an armed free-form channel
// — the row falls back to the same dim, unfocused paint workspace.go gives a
// remembered-but-not-armed cursor (SelMarkerDim, s.Base, no bright band),
// so the picker never keeps claiming enter after the bar has already
// named a different destination for it.
func pickerOptionLines(s *theme.Styles, option decisions.Option, i, selected int, picked map[int]bool, multi bool, width, maxExtra int, armed bool) []string {
	marker := "  "
	label := s.Base
	if i == selected {
		if armed {
			marker = s.KeyHint.Render("▸ ")
			label = s.Title
		} else {
			marker = s.SelMarkerDim.Render("▸ ")
			label = s.Base
		}
	}
	tick := ""
	if multi && !option.Chat {
		box := "○ "
		if picked[i] {
			box = "● "
		}
		tick = s.Faint.Render(box)
	}
	head := fmt.Sprintf("%s%s%d. %s", marker, tick, i+1, sanitize(option.Label))
	if option.Danger && i != selected {
		label = s.Error
	}
	full := head
	if option.Detail != "" {
		full += s.Faint.Render(" — " + sanitize(option.Detail))
	}
	rendered := label.Render(full)
	if maxExtra <= 0 || option.Detail == "" || ansi.StringWidth(ansi.Strip(rendered)) <= width {
		return []string{ansi.Truncate(rendered, width, "…")}
	}
	wrapWidth := max(width-2, 8)
	wrapped := strings.Split(wrapText(sanitize(option.Detail), wrapWidth), "\n")
	// maxExtra is the rows this option may GROW by, and the head row it
	// grows from is already spent — so the detail gets maxExtra rows, not
	// maxExtra+1. Budgeting the wrap as if the head were free let a
	// one-row allowance turn one row into three, which at 36×9 pushed the
	// masthead off the page and left the session being decided about unnamed
	// — the exact trade thread.go reserves a head row to prevent.
	if len(wrapped) > maxExtra {
		wrapped = wrapped[:maxExtra]
		last := maxExtra - 1
		wrapped[last] = ansi.Truncate(wrapped[last], wrapWidth, "") + "…"
	}
	out := []string{ansi.Truncate(label.Render(head), width, "…")}
	for _, l := range wrapped {
		out = append(out, ansi.Truncate("  "+s.Faint.Render(l), width, "…"))
	}
	return out
}

// endingWord is the ending as the head of a closed decision says it —
// the same word the workspace badges, so the row and the page a reader opens
// from it agree. Spelled out rather than taken from the domain constant
// because handed_off is a wire value and this is a sentence.
func endingWord(e domain.Ending) string {
	switch e {
	case domain.EndingLanded:
		return "landed"
	case domain.EndingHandedOff:
		return "handed off"
	}
	return "nothing landed"
}

func decisionQuestion(kind decisionKind, r sessionRow, in nextInput) string {
	switch kind {
	case decisionClosed:
		// A statement, not a question. Every other head here asks a
		// person for something; this one tells them what happened and
		// then offers whatever is still open. Phrasing it as a question
		// ("what now?") would invite a decision the session no longer has.
		return r.F.Name() + " is closed — " + endingWord(in.ending) + "."
	case decisionBudget:
		if r.F.IsFreeform() {
			// a session's stage is the "open" it holds all its life, not
			// a stop on the way: "open ran out of budget" reads as nonsense
			return "It ran out of budget."
		}
		return string(r.F.Stage) + " ran out of budget."
	case decisionFailure:
		// names what happened rather than reusing the idle sentence
		// (F9): this prints directly under the failure block the thread
		// already rendered, and offers that failure's own options
		// (re-run, attach the agent CLI) — "nothing is running" would be
		// a lie one line above an explanation of why nothing is.
		// The cause goes in the question: in the thread alone it was one
		// scroll away from the options that answer it, and a reader who
		// opened the session on its decision never saw why it failed.
		if cause := strings.TrimSpace(in.attnText); cause != "" {
			return string(r.F.Stage) + " failed: " + cause + " — choose what happens next."
		}
		return string(r.F.Stage) + " failed — choose what happens next."
	default:
		return "nothing is running — choose what happens next."
	}
}

// wordAim is the composer's emptiness driving the highlight (DESIGN
// §6.3): while a decision is open, a typed prose line aims the cursor at
// the option that consumes words, so the screen always states what enter
// is about to do with them before it does. A "/verb" line never aims —
// the sigil makes it a command the parser owns, so it leaves the
// highlight where the user put it.
func (m *Shell) wordAim(d *threadDecision) int {
	if d == nil {
		return -1
	}
	text := strings.TrimSpace(m.threadInput.Value())
	if text == "" || parseInput(text).Kind != verbNone {
		return -1
	}
	if d.ask != nil {
		// the synthetic "Chat about this" row, which every ask carries
		return len(d.ask.Options)
	}
	return d.wordConsumer()
}

// decisionArmed reports whether enter, right now, would actually answer
// this picker: false the moment the composer's line has been claimed by
// something else — a "/verb" line (the parser's own, regardless of what
// the decision offers), or an armed free-form answer channel. Threaded
// into the picker's paint
// (openDecisionBlock through pickerOptionLines) so it never disagrees
// with the bar, which asks this exact question in threadInputBindings to
// name enter's real destination (F7) — one control claims enter at a
// time, and while a verb is pending that control is the composer, not
// the picker's highlighted row.
func (m *Shell) decisionArmed(d *threadDecision) bool {
	if d.ask != nil && m.threadFreeForm {
		return false
	}
	text := strings.TrimSpace(m.threadInput.Value())
	if text == "" {
		return true
	}
	if parseInput(text).Kind != verbNone {
		return false
	}
	// Prose in front of an open question is the answer now — the words,
	// not the highlighted row (submitThreadLine). So the row must stop
	// claiming enter, exactly as it does for the armed free-form channel
	// above: one control owns enter at a time, and here it is the
	// composer.
	return d.ask == nil
}

func (m *Shell) syncDecision(d *threadDecision) {
	if d == nil {
		m.decisionKey, m.decisionCursor, m.decisionPicked = "", 0, nil
		m.decisionAimed = false
		m.threadFreeForm = false
		return
	}
	if d.key != m.decisionKey {
		m.decisionKey = d.key
		m.decisionCursor = 0
		m.decisionPicked = map[int]bool{}
		m.decisionAimed = false
		// a different question invalidates the armed free-form channel —
		// it belonged to the answer that is gone
		m.threadFreeForm = false
	}
	n := d.optionCount()
	if n == 0 {
		m.decisionCursor = 0
	} else {
		m.decisionCursor = clamp(m.decisionCursor, 0, n-1)
	}
	if i := m.wordAim(d); i >= 0 {
		if !m.decisionAimed {
			m.decisionAimed = true
			m.decisionAimBase = m.decisionCursor
		}
		m.decisionCursor = i
	} else if m.decisionAimed {
		// the composer that was driving the aim emptied out (or turned into
		// a command) — withdraw to the position the aim overrode, not
		// unconditionally to 0, so a manual pick made before the user
		// started typing prose survives.
		m.decisionAimed = false
		if n == 0 {
			m.decisionCursor = 0
		} else {
			m.decisionCursor = clamp(m.decisionAimBase, 0, n-1)
		}
	}
}

func (m *Shell) openDecisionBlock(s *theme.Styles, r sessionRow, w, maxRows int) []string {
	lines, rowMap := m.openDecisionBlockWithMap(s, r, w, maxRows, true)
	m.decisionRowMap = rowMap
	return lines
}

func (m *Shell) openDecisionBlockWithMap(s *theme.Styles, r sessionRow, w, maxRows int, syncState bool) ([]string, []int) {
	d := m.openDecision(r)
	if syncState {
		m.syncDecision(d)
	}
	if d == nil {
		return nil, nil
	}
	title := "gummi"
	options := make([]decisions.Option, 0, len(d.actions))
	multi := false
	question := d.question
	if d.ask != nil {
		title = r.F.Name() + " asks"
		if m.threadFreeForm || m.proseAnswersAsk() {
			title += " · your line is the answer"
		}
		options = d.askOptions()
		multi = d.ask.MultiPick
	} else {
		aim := m.wordAim(d)
		for i, action := range d.actions {
			label := action.label
			if i == aim {
				label += " with your words"
			}
			options = append(options, decisions.Option{
				Label: label, Detail: action.detail, Danger: action.danger,
			})
		}
	}
	armed := m.decisionArmed(d)

	// Normal terminals (including 80×24): render the amber-framed decision card
	// matching gummi web's inline ask card. Ultra-short terminals (<7 rows)
	// fall back to the compact borderless picker below so 36×9 stays usable.
	if w >= 28 && (maxRows == 0 || maxRows >= 7) {
		if card, rowMap := m.framedDecisionCard(s, d, r, options, multi, w, maxRows, armed); len(card) > 0 {
			return card, rowMap
		}
	}

	width := max(w-2, 10)
	lines := strings.Split(pickerView(s, title, question, options,
		m.decisionCursor, m.decisionPicked, multi, w, armed), "\n")
	head := len(pickerHead(s, title, question, width))

	narr := m.narrationBlock(s, d, r, width)
	rows := maxRows
	if maxRows > 0 {
		narr = fitNarration(narr, maxRows-head-1)
		rows = max(maxRows-len(narr), 1)
	}

	windowed := windowDecisionBlock(s, lines, head, len(options), m.decisionCursor, rows)
	block := expandHighlighted(s, windowed, lines, head, options, m.decisionCursor, m.decisionPicked, multi, width, rows, armed)
	if len(block) == 0 {
		return nil, nil
	}
	return append(narr, block...), nil
}

// framedDecisionCard renders the hero decision card with a rounded amber
// (or red/neutral) border, tinted header bar, bold question, full-width banded
// active option with optional "Recommended" badge, and quiet free-form footer.
func (m *Shell) framedDecisionCard(s *theme.Styles, d *threadDecision, r sessionRow, options []decisions.Option, multi bool, w, maxRows int, armed bool) ([]string, []int) {
	innerW := max(w-2, 16)

	// Pick border + header tone by decision kind.
	borderCol := s.Theme.WarningLine
	headBg := s.Theme.WarningSoft
	headFg := s.Warning.Bold(true)
	headLabel := "? The agent is waiting on you"
	if innerW < 54 {
		headLabel = "? Waiting on you"
	}
	switch d.kind {
	case decisionAsk:
		if m.threadFreeForm || m.proseAnswersAsk() {
			headLabel = "? Waiting on you · your line is the answer"
		}
	case decisionBudget:
		headLabel = "$ Budget exhausted"
	case decisionFailure:
		borderCol = s.Theme.Error
		headBg = s.Theme.ErrorSoft
		headFg = s.Error.Bold(true)
		headLabel = "✗ Turn failed"
	case decisionClosed:
		borderCol = s.Theme.Separator
		headBg = s.Theme.BgSurface
		headFg = s.Subtle.Bold(true)
		headLabel = "✓ Session closed"
	default:
		borderCol = s.Theme.Separator
		headBg = s.Theme.BgSurface
		headFg = s.Subtle.Bold(true)
		headLabel = "● Choose next step"
	}
	bdr := s.Base.Foreground(borderCol)
	wrapPanel := func(str string) string {
		return bdr.Render("│") + s.FillPanel(str, innerW) + bdr.Render("│")
	}

	// Card header bar with timestamp ("asked 2m ago").
	when := ""
	if it, ok := m.inbox.get(r.F.ID); ok && !it.At.IsZero() {
		age := compactAge(m.now(), it.At)
		if age != "" && age != "now" {
			if innerW >= 54 {
				when = "asked " + age + " ago"
			} else {
				when = age + " ago"
			}
		} else if age == "now" {
			when = "just now"
		}
	}
	hLeft := " " + headFg.Render(headLabel)
	hRight := ""
	if when != "" {
		switch d.kind {
		case decisionFailure:
			hRight = s.Error.Render(when) + " "
		case decisionClosed, decisionIdle:
			hRight = s.Faint.Render(when) + " "
		default:
			hRight = s.Warning.Render(when) + " "
		}
	}
	hGap := max(innerW-ansi.StringWidth(hLeft)-ansi.StringWidth(hRight), 1)
	headRow := bdr.Render("│") + s.Fill(hLeft+strings.Repeat(" ", hGap)+hRight, innerW, headBg) + bdr.Render("│")

	// Filter synthetic Chat option out of the numbered rows in the card: the
	// footer inside the card explicitly tells the user they can type directly.
	visibleOpts := options
	chatIdx := -1
	if d.ask != nil {
		chatIdx = len(d.ask.Options)
		visibleOpts = make([]decisions.Option, 0, len(options))
		for _, o := range options {
			if o.Chat {
				continue
			}
			visibleOpts = append(visibleOpts, o)
		}
	}

	// Build question lines; expand beyond pickerQuestionLines when vertical
	// space permits so long questions aren't permanently truncated.
	qWrapped := strings.Split(wrapText(sanitize(d.question), max(innerW-2, 10)), "\n")
	var qCap int
	if maxRows == 0 {
		qCap = len(qWrapped)
	} else if maxRows <= 12 {
		qCap = 2
	} else {
		optReserve := min(len(visibleOpts), 4)
		footReserve := 0
		if d.ask != nil {
			footReserve = 2
		}
		qCap = max(pickerQuestionLines, maxRows-4-footReserve-optReserve)
	}
	if len(qWrapped) > qCap {
		qWrapped = qWrapped[:qCap]
		qWrapped[qCap-1] = ansi.Truncate(qWrapped[qCap-1], max(innerW-3, 6), "") + "…"
	}
	var qRows []string
	for _, ql := range qWrapped {
		qRows = append(qRows, wrapPanel(" "+s.Base.Bold(true).Render(ql)))
	}

	// Footer line inside the card (for asks). When the cursor lands on the
	// synthetic "Chat about this" option (index len(d.ask.Options)), highlight
	// this footer row so keyboard navigation never lands on an invisible state.
	// Also show the footer on short terminals (7 <= maxRows < 10) when the
	// cursor sits on it or when there are no numbered options.
	var footRows []string
	var footMap []int
	showFoot := d.ask != nil && (maxRows == 0 || maxRows >= 10 || m.decisionCursor == chatIdx || len(visibleOpts) == 0)
	if showFoot {
		chatSel := m.decisionCursor == chatIdx
		ft := " Or type your own answer below — goes straight to the agent."
		if innerW < 62 {
			ft = " Or type your own answer below."
		}
		footRows = append(footRows, bdr.Render("├")+s.Separator.Render(strings.Repeat("─", innerW))+bdr.Render("┤"))
		footMap = append(footMap, -1)
		if chatSel {
			marker := s.SelMarkerDim.Render("▸ ")
			if armed {
				marker = s.SelMarker.Render("▸ ")
			}
			line := " " + marker + s.Base.Bold(true).Render(ansi.Truncate(strings.TrimSpace(ft), max(innerW-4, 8), "…"))
			footRows = append(footRows, bdr.Render("│")+s.Band(line, innerW, armed)+bdr.Render("│"))
		} else {
			footRows = append(footRows, wrapPanel(s.Faint.Render(ansi.Truncate(ft, innerW, "…"))))
		}
		footMap = append(footMap, chatIdx)
	}

	// Reserve chrome rows: top border + header + header divider + qRows + footRows + bottom border.
	chromeRows := 3 + len(qRows) + len(footRows) + 1
	optBudget := 999
	if maxRows > 0 {
		optBudget = maxRows - chromeRows
		if (len(visibleOpts) > 0 && optBudget <= 0) || (len(visibleOpts) == 0 && optBudget < 0) {
			return nil, nil
		}
	}

	// Decide whether we can afford detail lines for options.
	showAllDetails := optBudget >= len(visibleOpts)*2
	showSelDetail := optBudget >= len(visibleOpts)+1
	extraDetailRows := 0
	if maxRows > 0 && len(visibleOpts) > 0 {
		baseUsed := len(visibleOpts)
		if showAllDetails {
			for _, o := range visibleOpts {
				if strings.TrimSpace(o.Detail) != "" {
					baseUsed++
				}
			}
		} else if showSelDetail && m.decisionCursor >= 0 && m.decisionCursor < len(visibleOpts) && strings.TrimSpace(visibleOpts[m.decisionCursor].Detail) != "" {
			baseUsed++
		}
		extraDetailRows = max(optBudget-baseUsed, 0)
	} else if maxRows == 0 {
		extraDetailRows = 8
	}

	renderOpt := func(i int, opt decisions.Option, withDetail bool) []string {
		isSel := i == m.decisionCursor
		marker := "  "
		if isSel {
			if armed {
				marker = s.SelMarker.Render("▸ ")
			} else {
				marker = s.SelMarkerDim.Render("▸ ")
			}
		}
		tick := ""
		if multi && !opt.Chat {
			if m.decisionPicked[i] {
				tick = s.AccentBold.Render("[✓] ")
			} else {
				tick = s.Faint.Render("[ ] ")
			}
		}
		cleanLabel, isRec := stripRecommendedTag(sanitize(opt.Label))
		numStyle := s.Muted.Bold(true)
		if isSel && armed {
			numStyle = s.AccentBold
		}
		lblStyle := s.Base.Bold(true)
		if opt.Danger && !isSel {
			lblStyle = s.Error.Bold(true)
		}
		recBadge := ""
		if isRec {
			tag := "Recommended"
			if innerW < 54 {
				tag = "Rec"
			}
			recBadge = " " + s.TagRec.Render(tag) + " "
		}
		left := " " + marker + tick + numStyle.Render(fmt.Sprintf("[%d]", i+1)) + " " + lblStyle.Render(cleanLabel)
		avail := max(innerW-ansi.StringWidth(recBadge)-1, 8)
		left = ansi.Truncate(left, avail, "…")
		gap := max(innerW-ansi.StringWidth(left)-ansi.StringWidth(recBadge), 0)
		l1 := left + strings.Repeat(" ", gap) + recBadge

		var rows []string
		if isSel {
			rows = append(rows, bdr.Render("│")+s.Band(l1, innerW, armed)+bdr.Render("│"))
		} else {
			rows = append(rows, wrapPanel(l1))
		}
		if withDetail && strings.TrimSpace(opt.Detail) != "" {
			indent := "       "
			if multi {
				indent = "           "
			}
			detStyle := s.Muted
			if isSel {
				detStyle = s.BandTextDim
			}
			detMaxW := max(innerW-len(indent)-1, 8)
			detLines := strings.Split(wrapText(sanitize(opt.Detail), detMaxW), "\n")
			detCap := 1
			if isSel && extraDetailRows > 0 {
				detCap = 1 + min(extraDetailRows, 3)
			}
			if len(detLines) > detCap {
				detLines = detLines[:detCap]
				detLines[detCap-1] = ansi.Truncate(detLines[detCap-1], max(detMaxW-1, 6), "") + "…"
			}
			for _, dl := range detLines {
				det := indent + detStyle.Render(dl)
				if isSel {
					rows = append(rows, bdr.Render("│")+s.Band(det, innerW, armed)+bdr.Render("│"))
				} else {
					rows = append(rows, wrapPanel(det))
				}
			}
		}
		return rows
	}

	var optRows []string
	var optMap []int
	if len(visibleOpts) <= optBudget {
		for i, o := range visibleOpts {
			wantDet := showAllDetails || (showSelDetail && i == m.decisionCursor)
			ro := renderOpt(i, o, wantDet)
			optRows = append(optRows, ro...)
			for range ro {
				optMap = append(optMap, i)
			}
		}
	} else {
		// Window options around cursor so the highlighted option is always visible.
		slots := max(optBudget-1, 1)
		start := clamp(m.decisionCursor-slots/2, 0, max(len(visibleOpts)-slots, 0))
		end := min(start+slots, len(visibleOpts))
		for i := start; i < end; i++ {
			ro := renderOpt(i, visibleOpts[i], false)
			optRows = append(optRows, ro...)
			for range ro {
				optMap = append(optMap, i)
			}
		}
		if hidden := len(visibleOpts) - (end - start); hidden > 0 {
			optRows = append(optRows, wrapPanel("   "+s.Faint.Render(fmt.Sprintf("…%d more — ↑↓ to reach them", hidden))))
			optMap = append(optMap, -1)
		}
	}

	out := make([]string, 0, chromeRows+len(optRows))
	out = append(out,
		bdr.Render("╭"+strings.Repeat("─", innerW)+"╮"),
		headRow,
		bdr.Render("├"+strings.Repeat("─", innerW)+"┤"),
	)
	out = append(out, qRows...)
	rowMap := make([]int, len(out))
	for i := range rowMap {
		rowMap[i] = -1
	}
	out = append(out, optRows...)
	rowMap = append(rowMap, optMap...)
	out = append(out, footRows...)
	rowMap = append(rowMap, footMap...)
	out = append(out, bdr.Render("╰"+strings.Repeat("─", innerW)+"╯"))
	rowMap = append(rowMap, -1)
	return out, rowMap
}

// stripRecommendedTag extracts a "(Recommended)" / "(recommended)" marker from
// an option label so it renders as a crisp right-aligned badge.
func stripRecommendedTag(label string) (string, bool) {
	trimmed := strings.TrimSpace(label)
	lower := strings.ToLower(trimmed)
	for _, suf := range []string{" (recommended)", " [recommended]"} {
		if strings.HasSuffix(lower, suf) {
			return strings.TrimSpace(trimmed[:len(trimmed)-len(suf)]), true
		}
	}
	for _, pre := range []string{"(recommended) ", "[recommended] "} {
		if strings.HasPrefix(lower, pre) {
			return strings.TrimSpace(trimmed[len(pre):]), true
		}
	}
	return trimmed, false
}

// narrationBlock renders the stop's paragraph — the rows that sit above
// the answers — or nil when there is nothing to say.
//
// A live ask gets none. The question IS the narration there, printed as
// the control's own head, and a sentence saying "the agent asked a
// question" directly above the question would be the page explaining
// itself to itself. It is also the settled answer to whether a pending
// ask keeps the full answer set: it replaces it, narration included.
func (m *Shell) narrationBlock(s *theme.Styles, d *threadDecision, r sessionRow, width int) []string {
	if d == nil || d.ask != nil {
		return nil
	}
	claims := m.sessionNarration(m.nextInputFor(r))
	if len(claims) == 0 {
		return nil
	}
	var out []string
	for _, c := range claims {
		for _, l := range strings.Split(wrapText(sanitize(c), max(width-1, 8)), "\n") {
			out = append(out, " "+s.Base.Render(l))
		}
	}
	// the blank that separates the paragraph from the answers. It is part
	// of the narration's cost, so it is shed with the sentence it follows
	// rather than surviving as a stray row above the picker.
	return append(out, "")
}

// fitNarration sheds the paragraph from the END until it fits budget,
// dropping whole rows rather than truncating a sentence mid-word — a
// half-claim about why a session stopped is worse than no claim.
//
// budget is what is left once the picker's head and its highlighted
// answer are paid for, so a page too short for both simply has no
// paragraph. It never returns a lone trailing blank: shedding down to
// just the separator would spend a row on the gap between a paragraph
// that is not there and the answers.
func fitNarration(narr []string, budget int) []string {
	blank := func(l string) bool { return strings.TrimSpace(ansi.Strip(l)) == "" }
	body := narr
	for len(body) > 0 && blank(body[len(body)-1]) {
		body = body[:len(body)-1]
	}
	// budget-1, not budget: the separator below the paragraph is a row
	// the block will occupy, so trimming to the full budget and then
	// appending it would put the block one row over what it was given.
	if len(body) > budget-1 {
		body = body[:max(budget-1, 0)]
	}
	for len(body) > 0 && blank(body[len(body)-1]) {
		body = body[:len(body)-1]
	}
	if len(body) == 0 {
		return nil
	}
	return append(body, "")
}

// expandHighlighted spends any vertical budget windowDecisionBlock left
// unused on wrapping the highlighted option's detail instead of leaving
// the rows blank (F20): the answers get one line each however
// consequential today, which is what cuts a live ask's detail off mid-word
// ("please point me at the rig…") even on a page tall enough to spare the
// row.
//
// It only ever fires when windowDecisionBlock returned every line
// untouched — the moment it had to shrink or mark options hidden,
// len(windowed) already equals the budget exactly and there is nothing
// left over to spend (the F21 drop-the-block case returns nil here too,
// short-circuited by the length check below). So the wrap only ever grows
// into rows the block's own budget already owned and was not going to use
// for anything else — never the foot's, and never another option's.
func expandHighlighted(s *theme.Styles, windowed, lines []string, headRows int, options []decisions.Option, cursor int, picked map[int]bool, multi bool, width, maxRows int, armed bool) []string {
	if maxRows <= 0 || len(windowed) == 0 || len(windowed) != len(lines) {
		return windowed
	}
	leftover := maxRows - len(windowed)
	if leftover <= 0 || cursor < 0 || cursor >= len(options) {
		return windowed
	}
	i := headRows + cursor
	if i < 0 || i >= len(windowed) {
		return windowed
	}
	wrapped := pickerOptionLines(s, options[cursor], cursor, cursor, picked, multi, width, leftover, armed)
	if len(wrapped) <= 1 {
		// the row already said everything on one line — nothing to gain
		return windowed
	}
	out := make([]string, 0, len(windowed)+len(wrapped)-1)
	out = append(out, windowed[:i]...)
	out = append(out, wrapped...)
	out = append(out, windowed[i+1:]...)
	return out
}

// windowDecisionBlock keeps a decision taller than its row budget usable:
// the question keeps its row, the option rows window around the cursor so
// the highlighted answer is always on screen, and whatever is hidden is
// stated rather than silently dropped — the same contract the action
// list's fold honours (sessionactions.go), and the shape the design's 36×9
// frame shows. composeThread would otherwise trim from the bottom, which
// can leave the cursor on an option that is no longer visible.
func windowDecisionBlock(s *theme.Styles, lines []string, headRows, nOptions, cursor, maxRows int) []string {
	if maxRows <= 0 || len(lines) <= maxRows {
		return lines
	}
	// lines[:headRows] are the title and the question (one row when the
	// two fit together, more when the question wrapped onto its own);
	// lines[headRows:] are one row per option.
	rows := maxRows - headRows
	if rows <= 0 {
		// no room for even the highlighted answer: a title nobody can act
		// on is worse than no decision block at all (F21) — the row goes
		// back to conversation (or stays blank) instead. This used to keep
		// the question (and as much of it as fit) on its own, which is how
		// 20×5 degraded to the bare word "gummi" with no option row, and
		// 18×4 to that word being the whole block — a control whose
		// highlighted answer you cannot see is not one you can answer
		// either, so there is nothing honest left to render.
		return nil
	}
	marker := nOptions > rows
	if marker {
		rows-- // one row for the "…N more" count
		if rows <= 0 {
			// no room for both a count and an option: the highlighted
			// answer is worth more than knowing how many options exist
			rows, marker = 1, false
		}
	}
	out := make([]string, 0, rows+headRows+1)
	out = append(out, lines[:headRows]...)
	out = append(out, windowLines(lines[headRows:], cursor, rows)...)
	if marker {
		out = append(out, s.Faint.Render(fmt.Sprintf("  …%d more — ↑↓ to reach them", nOptions-rows)))
	}
	return out
}

// moveDecision steps the highlight through the decision's options. It does
// not wrap: ↑ escaping off the top is handleThreadInputKey's route into the
// action inventory (F11), which only makes sense if the top is really the
// top, and ↓ on the last option has nowhere honest to go either — wrapping
// there would suggest a fourth option cycling back into a three-option
// gate.
func (m *Shell) moveDecision(d *threadDecision, delta int) {
	n := d.optionCount()
	if n == 0 {
		return
	}
	m.decisionCursor = clamp(m.decisionCursor+delta, 0, n-1)
	m.decisionAimed = false
}

// proseAnswersAsk reports whether the composer currently holds a line
// that would be delivered as the open ask's answer: prose, not a verb.
// The picker's title and its armed paint both read it, so what the screen
// says about enter and what enter does cannot drift apart.
func (m *Shell) proseAnswersAsk() bool {
	text := strings.TrimSpace(m.threadInput.Value())
	return text != "" && parseInput(text).Kind == verbNone
}

// answerAskWith delivers free-form prose as the answer to the open ask —
// the chat pane's 'o' channel, which the composer makes always-on. Every
// question invites it (DESIGN §6.3): the line is the answer, whatever
// options were offered beside it. Same live-session guard as the picker
// path, and the same F8 shape as sendThreadMessage: the nil check that used to
// run only once the returned command executed is done up front instead,
// so the composer (and the free-form arming) clears only once a session
// is confirmed live — a line typed with nothing to answer stays put
// rather than vanishing under the notice explaining why it wasn't sent.
func (m *Shell) answerAskWith(r sessionRow, text string) tea.Cmd {
	if m.remote != nil {
		m.threadFreeForm = false
		return m.remoteSendLine(r.F, text, nil)
	}
	sess := liveConversationFor(m.engine, r)
	if sess == nil {
		m.notice = noticeMsg{text: r.F.Name() + ": no live session to answer — attach first (enter)"}
		return nil
	}
	m.threadInput.Reset()
	m.threadFreeForm = false
	eng, actor := m.engine, m.humanActor()
	return func() tea.Msg {
		if liveConversationFor(eng, r) != sess {
			return noticeMsg{text: "session is no longer active", isErr: true}
		}
		if err := eng.AnswerAs(context.Background(), r.F.ID, text, actor); err != nil {
			return noticeMsg{text: sanitize(err.Error()), isErr: true}
		}
		// the question is answered: it is no longer something that needs
		// you, and EventQuestion now queues every ask (shell.go) rather
		// than guessing from where the reader happened to be looking.
		return noticeMsg{clearInbox: r.F.ID, reseedInbox: true}
	}
}

func (m *Shell) answerDecision(r sessionRow, d *threadDecision) tea.Cmd {
	return m.answerDecisionAt(r, d, m.decisionCursor, m.decisionPicked)
}

// answerDecisionAt answers d with the option at cursor (and, for a
// multi-pick ask, the picked set) — enter's body on the session page, and
// the web face's answer. The answer is recorded as the person acting
// (humanActor).
func (m *Shell) answerDecisionAt(r sessionRow, d *threadDecision, cursor int, picked map[int]bool) tea.Cmd {
	if d.ask != nil {
		if cursor == len(d.ask.Options) {
			// the synthetic "Chat about this" row is selected: there is no
			// entry in ask.Options at this index for decisions.AnswerText to
			// resolve, so enter arms the free-form channel instead of
			// silently no-oping — the same effect pressing 'o' has.
			m.threadFreeForm = true
			return nil
		}
		answer := decisions.AnswerText(d.ask, cursor, picked)
		if answer == "" {
			// Belt to parseAsk's braces. Nothing that reaches here should
			// be able to resolve to an empty answer, but if it ever does,
			// say so: a picker that swallows enter and leaves the session
			// parked on an unanswerable question is the worst outcome
			// available, and strictly worse than an error the reader can
			// act on.
			return func() tea.Msg {
				return noticeMsg{text: "that option carries no answer text — the question cannot be answered as asked", isErr: true}
			}
		}
		if m.remote != nil {
			optID := strconv.Itoa(cursor)
			if d.ask.MultiPick && len(picked) > 0 {
				var ids []string
				for i := range d.ask.Options {
					if picked[i] {
						ids = append(ids, strconv.Itoa(i))
					}
				}
				if len(ids) > 0 {
					optID = strings.Join(ids, ",")
				}
			}
			return m.remoteAnswerAsk(r.F.ID, optID, "")
		}
		sess := liveConversationFor(m.engine, r)
		eng, actor := m.engine, m.humanActor()
		return func() tea.Msg {
			if sess == nil || liveConversationFor(eng, r) != sess {
				return noticeMsg{text: "session is no longer active", isErr: true}
			}
			if err := eng.AnswerAs(context.Background(), r.F.ID, answer, actor); err != nil {
				return noticeMsg{text: sanitize(err.Error()), isErr: true}
			}
			return noticeMsg{clearInbox: r.F.ID, reseedInbox: true}
		}
	}
	if cursor < 0 || cursor >= len(d.actions) {
		return nil
	}
	action := d.actions[cursor]
	m.clearTransientNotice()
	return m.runSessionAction(sessionAction{
		id: action.id, key: action.key, label: action.label,
		why: action.detail, danger: action.danger,
	})
}
