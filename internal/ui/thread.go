package ui

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/state"
	"github.com/morphis/gummi/internal/threadfold"
	"github.com/morphis/gummi/internal/ui/theme"
)

// The session thread: a single scrollable surface a session's page opens onto.
// Top to bottom it renders the session's identity and type, a retired
// session's old conversation (historyBlock), the session's own
// conversation (freeformBlock) or a retired one's consult, a pinned open
// decision when the session needs one, and the input.
//
// The thread never blocks a frame on IO: a retired session's history comes
// from featureRow.Events, populated lazily and only for the selected
// session (msgs.go, shell.go's loadSessionEvents). With nothing loaded yet it
// simply omits it and falls back to whatever a live engine session already
// holds in memory.

// threadGutter is the space the thread keeps clear on its right, in
// columns. The pane already insets the surface from the left; without a
// matching gutter the block rules and the input all ran flush into the terminal edge, so the page read as
// pinned on one side and floating on the other. Reserving it here rather
// than trimming afterwards means each block lays itself out inside the
// width it will actually occupy.
const threadGutter = 2

// composerBlankRows is the thread's own row budget at which the composer
// keeps the blank row beneath it, and cardCrumbRows is the session page's
// budget at which it keeps its crumb. Both are the same fact counted from
// different sides: a twelve-row terminal spends one row on the tab bar
// and one on the status bar, leaving the page ten and the thread — once
// the crumb has taken one — nine. Below that the page is one you are
// operating rather than reading, and chrome yields to the control.
const (
	composerBlankRows = 9
	sessionCrumbRows  = 10
)

// headerGap separates the masthead's fields. Two spaces was not enough to
// read them as separate facts — the id, the profile, the mode, the spend
// and the round badge ran together as one long line, which is the one
// place on the page where five unrelated things sit side by side. Three
// is the design's own spacing, and it is what "generous padding" (§6.2)
// buys here.
const headerGap = "   "

// cardPageChrome reports how many of the session page's rows go to chrome
// rather than to the thread: the crumb above it, and below it the blank
// row that stops the composer from reading as part of the status bar —
// two chrome-coloured rows stacked with nothing between them come across
// as one control. Each is present only when the page can afford to spend
// a row on it; on a short terminal an option you can see is worth more
// than air, and the two rows touch again.
//
// Both sessionPageView and threadSize resolve it here, so the height the
// thread is rendered at and the height its scroll clamp is measured
// against can never disagree — a clamp computed from a different budget
// than the render uses stops paging in the wrong place.
// crumb counts the rows the way-back line costs: one. The row of air
// between it and the tab bar is the layout's, which every surface gets
// (layout.Compute), so the page does not spend one of its own.
func sessionPageChrome(h int) (crumb, blank int) {
	if h >= sessionCrumbRows {
		crumb = 1
	}
	if h-crumb >= composerBlankRows {
		blank = 1
	}
	return crumb, blank
}

// threadView renders the selected session's thread into the session page.
//
// The surface is four regions, not one list. The masthead and the pinned
// spec line hold the top; an open decision and the input hold the bottom;
// the conversation scrolls between them. That split is what
// makes the page usable on a short terminal: the old single list was
// truncated to the window height from the top, so the first thing lost
// on a small screen was the input box — the one part you always need.
//
// The body is anchored to its END, so opening a session lands on the newest
// event the way a chat does, and threadScroll counts lines back from
// there rather than forward from the start. Keeping the offset relative
// to the bottom means arriving output does not shove the view upward
// while you are reading the latest of it.
func (m *Shell) threadView(w, h int) string { return m.threadRender(w, h, false) }

// threadRender is threadView with the measure pass split out. Measuring
// renders the whole thread — the body unwindowed and the decision
// unbounded — so the scroll clamp counts every row there is to reach,
// but it must still lay the head and the foot out at the height the
// screen will actually use: a decoration that appears only above a
// certain height (the head's leading blank, the composer's own) has to
// be counted by the measure exactly when the render will draw it.
// Measuring at a height of zero, as this used to, made the two disagree
// by a row and left the oldest line unreachable.
func (m *Shell) threadRender(w, h int, measure bool) string {
	if m.sel < 0 || m.sel >= len(m.rows) {
		return ""
	}
	s := m.styles
	r := m.rows[m.sel]
	// Events is populated for the selected session only, lazily (msgs.go's
	// doc comment on featureRow.Events) — apply the cache here rather
	// than on every row at load time, which would be the unbounded IO
	// the row snapshot exists to avoid.
	r.Events = m.sessionEvents[r.F.ID]
	f := r.F

	inner := max(w-threadGutter, 8)
	clip := func(str string) string {
		if strings.TrimSpace(str) == "" {
			return "" // a blank row is blank, not a run of spaces
		}
		return ansi.Truncate(str, inner, "…")
	}

	// The page's regions are separated by a blank row apiece, so the
	// conversation, the decision it ends in and the line you type on read
	// as three things rather than one wall of text running into the
	// chrome. They are decorations: on a short page the rows buy an
	// option instead, which is why the 36×9 frame has none of them.
	sep := 0
	if h >= composerBlankRows {
		sep = 1
	}

	// --- head: pinned to the top, most important row first ---
	// The order is the order it yields in: composeThread trims the head to
	// a prefix, so whatever must survive a short terminal has to come
	// first. That is the session's own identity — being told which session you
	// are deciding about is worth more than the type line, the spec line or
	// the spacing around them.
	buildHead := func(sep int) []string {
		var head []string
		for i, l := range threadHeader(s, m, r, inner) {
			// a row between the session's title and its type line: stacked
			// flush they read as one block of small print.
			if i > 0 {
				head = append(head, make([]string, sep)...)
			}
			head = append(head, clip(l))
		}
		head = append(head, "")
		if sep > 0 && len(head) > 0 {
			// the leading blank separates the masthead from the page's crumb
			// above it.
			head = append([]string{""}, head...)
		}
		return head
	}
	head := buildHead(sep)
	// headMin is head with its own sep-gated separators — the leading
	// blank and the one between the identity line and the type line — given
	// up. composeThread falls back to it, and to decisionMin/footMin
	// below, whenever the full layout does not fit at h, which is what
	// keeps the rail from being sacrificed just to buy back the air sep
	// switched on (BG-050).
	headMin := head
	if sep > 0 {
		headMin = buildHead(0)
	}

	// --- body: the conversation, scrollable ---
	var body []string
	// bodyEventAt tags each row of body with the history item (or tool
	// call) that rendered it, or -1 — add's and blank's
	// own rows are always -1, and the history block below overwrites its
	// own span with whatever historyBlock reported. A resize (BG-057) reads it to find which
	// event the reader was looking at before the reflow and put it back
	// at the top of the window afterwards, since threadScroll alone is
	// just a row count with no memory of what it was pointing at.
	var bodyEventAt []int
	add := func(str string) { body = append(body, clip(str)); bodyEventAt = append(bodyEventAt, -1) }
	blank := func() { body = append(body, ""); bodyEventAt = append(bodyEventAt, -1) }

	// A retired session's old conversation, drawn plainly from the same
	// fold the page reads (threadfold.Items).
	if hl, at := m.historyBlock(s, r.Events, inner); len(hl) > 0 {
		base := len(body)
		for i, l := range hl {
			add(l)
			bodyEventAt[base+i] = at[i]
		}
		blank()
	}

	// A freeform session's whole conversation. It is drawn in the same slot
	// the consult exchange uses, and exactly one of the two ever returns
	// anything: a freeform session has no consult session, and no other kind
	// has a freeform one.
	if fl := m.freeformBlock(s, r, inner); len(fl) > 0 {
		for _, l := range fl {
			add(l)
		}
		blank()
	}

	// The session's consult exchange, if any — appended after the
	// history block, not interleaved with it: the two are logically
	// separate conversations a line addresses one at a time (arming
	// decides which), so this always renders last regardless of which
	// side started more recently (History, Chosen approach).
	if cl := m.consultBlock(s, r, inner); len(cl) > 0 {
		for _, l := range cl {
			add(l)
		}
		blank()
	}

	// with nothing run yet there is no conversation or decision to fill
	// the body, so without this it was ~25 blank rows between the head
	// and the composer.
	if len(body) == 0 {
		add(threadEmptyLine(s, f))
	}
	body = trimTrailingBlanks(body)
	// trimTrailingBlanks only ever shortens from the end, so re-slicing
	// bodyEventAt to the same length keeps every row's tag lined up with
	// the row it was appended for.
	bodyEventAt = bodyEventAt[:len(body)]

	// threadScroll is a distance from the end of body, so an appended line
	// would otherwise slide the window forward by one for every line that
	// arrives, even though the reader pressed nothing (BG-042). Advancing
	// threadScroll by the same amount the body grew keeps the window's
	// absolute position instead — the fix only applies while scrolled back
	// (up == 0 already tail-follows correctly) and only against the same
	// session's own previous frame, so switching sessions or the measure pass
	// never perturbs it.
	if !measure {
		if m.threadBodySession == f.ID && m.threadScroll > 0 && len(body) > m.threadBodyLen {
			m.threadScroll += len(body) - m.threadBodyLen
		}
		m.threadBodySession = f.ID
		m.threadBodyLen = len(body)
	}

	// --- foot: pinned to the bottom ---
	// footMin is foot without its own sep-gated lead-in blank — the foot's
	// share of headMin's treatment, for the same reason (BG-050).
	var footMin []string
	// the input is a multi-row widget: clip each row, or a stray tail of
	// the second one lands on the first.
	for _, l := range strings.Split(m.inputBlock(s, r, inner), "\n") {
		footMin = append(footMin, clip(l))
	}
	foot := footMin
	if sep > 0 {
		foot = append(make([]string, sep), footMin...)
	}

	// --- the live strip: a line directly above the composer. It is the
	// first of the pinned rows to yield: it takes its row from the body,
	// and composeThread drops it before the head, the decision or the
	// composer give up a row of theirs. Nothing fills it today.
	var strip []string

	// --- decision: pinned directly above the composer while open ---
	// its row budget is everything the foot leaves: the decision may not
	// be squeezed out by the body (the body yields first), and within the
	// budget windowDecisionBlock keeps the question and the highlighted
	// answer visible however many options the legal set holds. The h<=0
	// measure pass (maxThreadScroll) renders it unbounded, so the scroll
	// clamp counts the whole control rather than its narrow-terminal
	// window.
	budget := 0
	if h > 0 && !measure {
		// One row is reserved for the head before the decision takes the
		// rest. Without it a tall decision fills a short page entirely and
		// the session being decided about goes unnamed — at 36×9 the masthead
		// was the first thing to go and the question the last, which is
		// backwards: you can answer a question you can see on a session you
		// cannot identify, but you should not have to. The question and the
		// highlighted answer still never yield; windowDecisionBlock gives
		// up unfocused options instead.
		reserve := 0
		if len(head) > 0 {
			reserve = 1
		}
		// sep is subtracted too: the decision's own separator is a row it
		// will occupy, so budgeting without it would let the block grow
		// one row past what the page can hold.
		budget = max(h-len(foot)-reserve-sep, 1)
	}
	// decisionMin is the decision's content with its own sep-gated lead-in
	// blank given up — headMin's and footMin's treatment, applied here too
	// (BG-050).
	decisionMin := m.openDecisionBlock(s, r, inner, budget)
	if !measure {
		// the measure pass forces budget to 0, which openDecisionBlock
		// (via windowDecisionBlock) reads as "unbounded" rather than
		// "dropped" — it is not a real render of this row at this height,
		// so it must never overwrite what the last real one found (BG-058).
		m.decisionDrawn = len(decisionMin) > 0
	}
	for i := range decisionMin {
		decisionMin[i] = clip(decisionMin[i])
	}
	decision := decisionMin
	if len(decisionMin) > 0 && sep > 0 {
		decision = append(make([]string, sep), decisionMin...)
	}

	// BG-057: threadScroll is a row count with no memory of what it points
	// at, so a resize that rewraps body — changing its length — leaves it
	// indexing different content with no key pressed and no notice drawn.
	// pendingScrollAnchor is the WindowSizeMsg handler's request, made
	// just before it applied the new width, to put the event that was at
	// the top of the window back at the top again; threadTopEvent is then
	// refreshed here, on every real render, so the next resize always has
	// a fresh row to ask for. The measure pass is skipped: it renders
	// unwindowed (composeH below) and would only report the newest event
	// as "at the top", which is never what a scrolled-back reader sees.
	if !measure {
		bodyBudget := bodyWindowBudget(head, headMin, decision, decisionMin, strip, foot, footMin, len(body), h)
		if m.pendingScrollAnchor && m.pendingScrollAnchorSession == f.ID {
			m.pendingScrollAnchor = false
			if target := m.pendingScrollAnchorEvent; target >= 0 {
				for row, ev := range bodyEventAt {
					if ev == target {
						maxUp := max(len(body)-bodyBudget, 0)
						m.threadScroll = clamp(len(body)-bodyBudget-row, 0, maxUp)
						break
					}
				}
			}
		}
		m.threadTopEvent = -1
		if len(body) > 0 {
			maxUp := max(len(body)-bodyBudget, 0)
			start := (len(body) - clamp(m.threadScroll, 0, maxUp)) - bodyBudget
			m.threadTopEvent = bodyEventAt[clamp(start, 0, len(body)-1)]
		}
	}

	// the measure wants every row there is, so it composes at zero — the
	// unwindowed branch — having laid the regions out at the real height.
	// That branch never scrolls, so it never spends a row on the markers
	// composeThread's windowed branch adds below; maxThreadScroll adds
	// their cost back in rather than leaving the clamp two rows short of
	// the oldest line.
	composeH := h
	if measure {
		composeH = 0
	}
	return strings.Join(composeThread(s, head, headMin, body, decision, decisionMin, strip, foot, footMin, composeH, m.threadScroll, inner), "\n")
}

// bodyWindowBudget reports how many body rows composeThread has room to
// show at height h once head, decision and foot have taken their share —
// the same number composeThread's own windowing arithmetic below derives,
// pulled out here so BG-057's resize anchor can predict a scroll window
// without rendering one. Keep this in sync with composeThread: it mirrors
// that function's layout branches (the Min swap, the decision and head
// clamps) up to but not including the two rows composeThread spends on
// scroll markers once it actually clips the body, which the anchor math
// accounts for on its own.
func bodyWindowBudget(head, headMin, decision, decisionMin, strip, foot, footMin []string, bodyLen, h int) int {
	if h <= 0 {
		return bodyLen
	}
	if len(foot) >= h {
		return 0
	}
	if len(foot)+len(decision)+len(head)+len(strip) > h {
		head, decision, foot = headMin, decisionMin, footMin
	}
	remaining := h - len(foot)
	if len(decision) > remaining {
		return 0
	}
	remaining -= len(decision)
	if len(head) > remaining {
		return 0
	}
	remaining -= len(head)
	if len(strip) <= remaining {
		remaining -= len(strip)
	}
	if bodyLen > remaining && remaining >= 2 {
		return remaining - 2
	}
	if bodyLen > remaining {
		return remaining
	}
	return bodyLen
}

// composeThread lays the four regions into h rows: head at the top, foot
// at the bottom, a pinned open decision immediately above it, and as much
// of the end of body as fits between them, scrolled back by up lines.
//
// When the window cannot hold everything, the foot wins. The input and
// the actions beside it are what the page is for, and a terminal too
// short for the masthead is still perfectly usable without it. Priority
// is foot, decision, head, body. The decision arrives already windowed
// to what the foot leaves it (windowDecisionBlock), so the trim below is
// only a safety net for a caller that skipped that step.
//
// headMin, decisionMin and footMin are head, decision and foot with their
// own sep-gated separator rows already given up — the four blanks sep
// switches on together, rather than any row that carries content. Below,
// if foot, decision and head do not fit h between them as a whole, the
// three Min variants are used instead, all at once. Each of the four
// separators is exactly as expendable as the other three, so this is the
// row a separator loses to content, not a row of content losing to one:
// trying the with-separator layout only when it fits h means a separator
// can never survive at a row of content's expense. Without this, a raw
// prefix cut of the with-separator head could land between two of its
// own separators and cut the strip to pay for rows that carry nothing —
// and dropping the terminal further below the height that first forces
// this would flip sep back to 0 and give the strip back, which is
// BG-050: the shed was not monotone. The trim beneath this only runs
// when even the separator-free layout does not fit.
func composeThread(s *theme.Styles, head, headMin, body, decision, decisionMin, strip, foot, footMin []string, h, up, w int) []string {
	if h <= 0 {
		out := append(append(append([]string{}, head...), body...), decision...)
		return append(append(out, strip...), foot...)
	}
	if len(foot) >= h {
		return foot[len(foot)-h:]
	}
	if len(foot)+len(decision)+len(head)+len(strip) > h {
		head, decision, foot = headMin, decisionMin, footMin
	}
	remaining := h - len(foot)
	if len(decision) > remaining {
		decision = decision[:remaining]
		head, body = nil, nil
		remaining = 0
	} else {
		remaining -= len(decision)
	}
	if len(head) > remaining {
		// trailing blanks go with the trim: a head cut short mid-way should
		// not spend its last surviving row on the space under a row that no
		// longer fits. head is already the separator-free headMin here —
		// the swap above ran, or this call's head had none to begin with —
		// so what is left to trim is content, not decoration.
		head = trimTrailingBlanks(head[:remaining])
		body = nil
		remaining = 0
	} else {
		remaining -= len(head)
	}
	// the live strip comes out of what the body would have had, and goes
	// when there is not a row left for it
	if len(strip) > remaining {
		strip = nil
	} else {
		remaining -= len(strip)
	}

	window := body
	if len(body) > remaining && remaining >= 2 {
		// the body is clipped in one direction or both, and gives no other
		// sign of it — no position, no "more below the fold" — so a reader
		// paging up cannot tell a short conversation from one cut off
		// mid-scroll. Both marker slots come out of the body's own budget,
		// spent together the way scrollNote (backlog.go) spends the
		// backlog's: text on the side that is actually hidden, a blank row
		// on the other, so the row count — and with it what maxThreadScroll
		// has to clamp against — does not change with scroll position.
		budget := remaining - 2
		up = clamp(up, 0, len(body)-budget)
		end := len(body) - up
		start := end - budget
		// The marker names the key, not just the direction. In a list the
		// arrow is the answer — the backlog's own scrollNote can leave it
		// at that, since ↑↓ move the list — but in the thread ↑ and ↓
		// belong to the composer's line: they walk a pinned decision's
		// options, and off the top they open the action inventory. So a
		// reader who follows the arrow here moves the highlight instead of
		// the window. The bar's "pgup/pgdn scroll" row says so too, but it
		// is one of the first hints width pressure sheds, and this marker
		// is on screen exactly when the need arises.
		mark := func(arrow, key string, n int) string {
			note := scrollNote(s.Faint.Render, arrow, n)
			if note != "" {
				note += s.Faint.Render(" · ") + s.KeyHint.Render(key)
			}
			return ansi.Truncate(note, w, "…")
		}
		window = append([]string{mark("↑", "pgup", start)}, body[start:end]...)
		window = append(window, mark("↓", "pgdn", len(body)-end))
	} else if len(body) > remaining {
		// too little room to spend two of it on markers (an extreme-short
		// terminal): fall back to a plain, unmarked window rather than
		// letting the reservation eat the only row or two the body has.
		up = clamp(up, 0, len(body)-remaining)
		end := len(body) - up
		window = body[end-remaining : end]
	}

	out := append([]string{}, head...)
	out = append(out, window...)
	// pad so the foot sits on the last row rather than floating up under
	// a short conversation
	for len(out)+len(decision)+len(strip)+len(foot) < h {
		out = append(out, "")
	}
	out = append(out, decision...)
	// the strip sits directly on the composer: under the foot's own
	// lead-in blank, when it kept one
	lead := len(foot) - len(footMin)
	out = append(out, foot[:lead]...)
	out = append(out, strip...)
	return append(out, foot[lead:]...)
}

// maxThreadScroll is how far back the body can be scrolled for a given
// window — the clamp the key handler needs so paging up stops at the
// first line instead of running off into blank space.
func (m *Shell) maxThreadScroll(w, h int) int {
	if m.sel < 0 || m.sel >= len(m.rows) {
		return 0
	}
	// rendering is the only honest measure of how tall the body is: it
	// depends on wrapping, fold state and whether a session is live.
	full := len(strings.Split(m.threadRender(w, h, true), "\n"))
	if full <= h {
		return 0
	}
	// the measure pass renders unwindowed, so it never draws the two rows
	// composeThread spends on the scroll markers once anything scrolls;
	// without adding them back here, paging to this clamp would leave the
	// window still short of the two rows the markers themselves occupy,
	// stopping short of the oldest line rather than reaching it.
	//
	// The +2 is a flat add even on the rare terminal too short for
	// composeThread to afford both marker rows (its own remaining>=2
	// fallback): that only makes this clamp too generous there, never too
	// stingy, because composeThread reclamps up to whatever the real
	// remaining allows on every render regardless of what this function
	// suggested. A too-generous ceiling just makes a few extra pgup
	// presses no-ops once the true oldest line is already on screen; a
	// too-stingy one is the actual bug this function exists to prevent
	// (the oldest line staying forever out of reach), so generous is the
	// side to err on.
	return full - h + 2
}

func trimTrailingBlanks(lines []string) []string {
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// threadHeader is the thread's masthead: identity, profile, autopilot
// mode, spend and the active loop's round badge, then the stage strip —
// always two lines.
//
// The badge cluster is measured first and the title is truncated to
// whatever room is left, rather than the other way round: the title is
// already shown one row up in the crumb and one keystroke away on the
// workspace, but the autopilot mode and the remaining credits are the two
// operational facts this row alone carries, and a positional cut blind
// to field boundaries was losing them first (BG-049). Below the width
// where even a minimal title fits beside the full badge cluster, badges
// are shed least-important-first — profile tag (already shown in the
// crumb, same as the title), then skips (rare, static), then round and
// corrective last (the only badges that signal active rework in
// progress) — with autopilot mode and budget/spend never dropped, since
// those are the two facts the masthead exists to protect. The title
// can shrink all the way to nothing before any of that shedding starts
// eating into them.
//
// The row never wraps the badge cluster onto a line of its own: this
// masthead is also the head composeThread trims first when the frame
// is too short, and that trim keeps a prefix of whatever rows it is
// given. A badge row placed behind the title would lose exactly the
// race BG-049 was filed over, just on the height axis instead of the
// width one — the id survives a short frame and the credits vanish
// again. Keeping id, title and badges on the single row that
// composeThread's height trim never has reason to cut is what makes
// that row's survival cover the badges too.
func threadHeader(s *theme.Styles, m *Shell, r sessionRow, inner int) []string {
	f := r.F

	id := s.Title.Render(f.ID.Ref())
	title := s.Base.Render("· " + f.Title)

	budget := ""
	sp, live := m.envelopeSpend(f)
	if f.Budget.Envelope > 0 {
		pooled := f
		pooled.Spend = sp
		budget = headerGap + s.Faint.Render(budgetSummary(pooled, live))
	} else if !sp.Zero() {
		budget = headerGap + s.Faint.Render(sessionSpend(sp))
	}
	badges := func() string { return budget }

	room := max(inner-ansi.StringWidth(id)-1-ansi.StringWidth(badges()), 0)
	return []string{id + " " + ansi.Truncate(title, room, "…") + badges(), typeLine(s, f)}
}

// typeLine is the row under a session's title: "session" for a session
// or an agent, and for a row of a retired kind what it was and that it is
// read-only — no stage: nothing runs it through one any more.
func typeLine(s *theme.Styles, f domain.Session) string {
	if f.IsFreeform() {
		return s.Pill.Render("session")
	}
	return s.Pill.Render("retired "+strings.ToLower(f.TypeName())) + s.Faint.Render(" · read-only")
}

// threadEmptyLine is the body's one line when nothing else fills it: a
// session's own one-liner from the creation form, or a plain admission that
// no session has run yet. It only ever shows up alongside an absent
// pinned spec line, which is why the body cannot just stay empty.
func threadEmptyLine(s *theme.Styles, f domain.Session) string {
	if f.OneLiner != "" {
		return s.Base.Render(f.OneLiner)
	}
	return s.Faint.Render("nothing has run yet")
}

// historyBlock is a retired session's old conversation: a rule, then
// every item threadfold.Items folds its log to — messages, tool calls and
// one plain line per ask, park or pause — but its consult turns, which
// consultBlock draws. at tags each returned line with the item (and, in a
// tool group, the call) that rendered it, or -1 for the rule and its blank. A resize
// (BG-057) uses it to find whichever item was at the top of the scrolled
// window before the reflow, so it can ask for that same item again after.
func (m *Shell) historyBlock(s *theme.Styles, events []state.SessionEvent, w int) (lines []string, at []int) {
	for i, it := range threadfold.Items(events) {
		if it.Via == threadfold.ViaConsult {
			continue
		}
		if len(lines) == 0 {
			lines = append(lines, boundaryRule(s, "history", "", "", it.At, w), "")
			at = append(at, -1, -1)
		}
		if it.T != threadfold.ItemTools {
			for _, l := range historyItemLines(s, it, w-2, m.threadOutputs) {
				lines = append(lines, "  "+l)
				at = append(at, i*historyCallSlots)
			}
			continue
		}
		// a tool group is tagged call by call, so a resize can put back the
		// very call that was at the top, not the head of a long group
		for j, c := range it.Tools {
			one := it
			one.Tools = []threadfold.ToolCall{c}
			for _, l := range historyItemLines(s, one, w-2, m.threadOutputs) {
				lines = append(lines, "  "+l)
				at = append(at, i*historyCallSlots+min(j, historyCallSlots-1))
			}
		}
	}
	return lines, at
}

// historyCallSlots spaces historyBlock's tags so each call of a tool group
// has a tag of its own: item i's calls are tagged i*historyCallSlots + j.
const historyCallSlots = 1 << 16

// historyItemLines renders one history item as lines: a turn as its
// author's label over its wrapped text, the way the live transcript draws
// one (transcript.go); a tool group as a line per call, with a failed
// call's output beneath it (everything with alt+o); a note as one line.
func historyItemLines(s *theme.Styles, it threadfold.Item, w int, showOutput bool) []string {
	switch it.T {
	case threadfold.ItemMessage, threadfold.ItemYou:
		body := s.Subtle
		if it.T == threadfold.ItemYou {
			body = s.Base
		}
		label := it.Author
		if !it.At.IsZero() {
			label += "  " + it.At.Format("15:04")
		}
		out := []string{s.Faint.Render(label)}
		for _, l := range strings.Split(wrapText(it.Text, max(w-4, 8)), "\n") {
			out = append(out, "  "+body.Render(l))
		}
		return out
	case threadfold.ItemTools:
		var out []string
		for _, c := range it.Tools {
			out = append(out, subagentIndent(s, c.Parent)+eventMarker(s, c.Status)+toolLineView(s, c.Label, max(w-4-subagentIndentW(c.Parent), 8)))
			if c.Output != "" {
				status := engine.ToolPending
				switch c.Status {
				case state.StatusOK:
					status = engine.ToolOK
				case state.StatusFail:
					status = engine.ToolFail
				}
				out = append(out, toolOutputLines(s, status, c.Output, w+2, showOutput)...)
			}
		}
		return out
	default:
		return []string{eventMarker(s, "") + s.Subtle.Render(ansi.Truncate(it.Text, max(w, 8), "…"))}
	}
}

// consultBlock renders the session's consult exchange, if any, as its own
// visually distinct, captioned segment — keeping a consult exchange
// recognizably not the stage's. It never spawns a session by being
// drawn: m.consultFor is a lookup only, so a session nobody has asked
// anything renders nothing here at all.
func (m *Shell) consultBlock(s *theme.Styles, r sessionRow, w int) []string {
	// A freeform session's conversation is its freeform session, drawn by
	// freeformBlock. It never has a consult session — the composer routes
	// its lines to the session that can actually act on the session — and
	// both blocks read the same in-flight marker, so without this the line
	// on its way would be drawn twice.
	if r.F.IsFreeform() {
		return nil
	}
	c := m.consultFor(r.F.ID)
	asking := m.consultSending[r.F.ID]
	if c == nil {
		if asking == "" {
			// No session in this process — a restart, or a consult asked
			// from another workspace — but the session's log keeps what was asked
			// and answered (EventConsult), so the exchange is still drawn,
			// in the same slot, from there.
			return m.recordedConsultLines(s, r, w)
		}
		// A line on its way to a session that does not exist yet. It is
		// drawn without the caption because there is no snapshot to write
		// one from — and it is drawn at all because the alternative is a
		// composer that has just emptied itself into nothing visible.
		return m.askingLines(s, asking, w)
	}
	snap := c.Snapshot()
	if len(snap.Transcript) == 0 && asking == "" {
		return nil
	}
	lines := consultHead(s, snap, c.Notice(), w)
	lines = append(lines, transcriptLines(s, snap, w, m.threadOutputs)...)
	if snap.Err != nil {
		for _, l := range strings.Split(wrapError(snap.Err.Error(), max(w-2, 4)), "\n") {
			lines = append(lines, "  "+s.Error.Render(l))
		}
	}
	if asking != "" && !delivered(snap, asking) {
		// delivered, not settled: the session records the turn before its
		// send returns, so for the moment between the two the transcript
		// and the marker would show the same sentence twice.
		lines = append(lines, m.askingLines(s, asking, w)...)
	}
	if snap.Busy {
		lines = append(lines, "  "+s.Info.Render(m.spinner()+" thinking…"))
	}
	return lines
}

// consultHead is a live consult's caption, followed by the engine's
// notice when the backend it runs on cannot confine it — said where the
// consult opens, in place of a read-only claim it could not keep.
func consultHead(s *theme.Styles, snap engine.Snapshot, notice string, w int) []string {
	if notice == "" {
		return []string{consultCaption(s, snap, "read-only", w), ""}
	}
	lines := []string{consultCaption(s, snap, "not confined", w)}
	for _, l := range strings.Split(wrapText(notice, max(w-4, 8)), "\n") {
		lines = append(lines, "  "+s.Warning.Render(l))
	}
	return append(lines, "")
}

// recordedConsultLines is the consult exchange as the session's log recorded
// it, for a session with no consult session in this process: the same
// caption and the same transcript rendering, over the recorded turns.
func (m *Shell) recordedConsultLines(s *theme.Styles, r sessionRow, w int) []string {
	var tr []engine.Message
	for _, ev := range r.Events {
		if ev.Kind != state.EventConsult {
			continue
		}
		var p threadfold.MessagePayload
		if json.Unmarshal([]byte(ev.Payload), &p) != nil || p.Content == "" {
			continue
		}
		tr = append(tr, engine.Message{Author: engine.Author(p.Author), Content: p.Content, By: p.By, At: ev.At})
	}
	if len(tr) == 0 {
		return nil
	}
	snap := engine.Snapshot{Role: agent.RoleConsult, Transcript: tr}
	lines := []string{consultCaption(s, snap, "", w), ""}
	return append(lines, transcriptLines(s, snap, w, m.threadOutputs)...)
}

// freeformBlock renders a freeform session's conversation — the whole of its
// thread, since such a session has no stages to fold into receipts and no
// event log of crossings to draw. consultBlock's shape, for the same
// reason: both are non-stage conversations that render from a session
// snapshot rather than from the session's history.
//
// It never spawns a session by being drawn. Engine.Freeform is a lookup,
// so a session whose page is merely open costs nothing, and the session is
// started by an action instead — creating the session, typing a line, or
// sending the diff's comments.
func (m *Shell) freeformBlock(s *theme.Styles, r sessionRow, w int) []string {
	if !r.F.IsFreeform() {
		return nil
	}
	// The engine check guards the LOOKUP, not the block: a detached workspace
	// (no agent configured) still has to tell the reader what this session is
	// and where its work is, which is the one thing they cannot work out
	// from a page with nothing on it.
	var ff *engine.FreeformSession
	if m.engine != nil {
		ff = m.engine.Freeform(r.F.ID)
	}
	sending := m.consultSending[r.F.ID]
	if ff == nil {
		if sending != "" {
			// A line on its way to a session that does not exist yet, drawn
			// so the composer is not seen to empty itself into nothing.
			return m.askingLines(s, sending, w)
		}
		return m.freeformAbsentLines(s, r, w)
	}
	snap := ff.Snapshot()
	if len(snap.Transcript) == 0 && sending == "" {
		return m.freeformAbsentLines(s, r, w)
	}
	return m.conversationLines(s, snap, w, sending)
}

// conversationLines is a freeform session's conversation as the thread
// draws it: its turns, its error, the line on its way to it and the
// working line while it works.
func (m *Shell) conversationLines(s *theme.Styles, snap engine.Snapshot, w int, sending string) []string {
	lines := transcriptLines(s, snap, w, m.threadOutputs)
	if snap.Err != nil {
		for _, l := range strings.Split(wrapError(snap.Err.Error(), max(w-2, 4)), "\n") {
			lines = append(lines, "  "+s.Error.Render(l))
		}
	}
	if sending != "" && !delivered(snap, sending) {
		lines = append(lines, m.askingLines(s, sending, w)...)
	}
	// an objective's audit is not the session's own session working, so the
	// busy word names it rather than the bare "working"
	if snap.Auditing && !snap.Busy {
		lines = append(lines, "  "+s.Info.Render(m.spinner()+" "+engine.ObjectiveAuditing+"…"))
	} else if snap.Busy {
		lines = append(lines, "  "+s.Info.Render(m.spinner()+" working…"))
	}
	return lines
}

// freeformAbsentLines is what a freeform session's thread says when no
// conversation is on screen. There are two ways to get here and they need
// different sentences, because one is a session nobody has started and the
// other is one whose work is real and whose transcript simply did not
// outlive the workspace that held it (a freeform session is not persisted —
// see Engine.persist). Saying nothing in the second case is what would
// read as "my session is gone".
func (m *Shell) freeformAbsentLines(s *theme.Styles, r sessionRow, w int) []string {
	if r.F.Stage == domain.StageDone {
		return nil // the closing block already says how it ended
	}
	said := []string{"type below to start"}
	out := make([]string, 0, len(said))
	for _, l := range said {
		out = append(out, "  "+s.Faint.Render(ansi.Truncate(l, max(w-2, 8), "…")))
	}
	return out
}

// delivered reports whether the consult session's transcript already
// holds text as the reader's own newest turn.
func delivered(snap engine.Snapshot, text string) bool {
	for i := len(snap.Transcript) - 1; i >= 0; i-- {
		if msg := snap.Transcript[i]; msg.Author == engine.AuthorUser {
			return msg.Content == text
		}
	}
	return false
}

// askingLines is the marker for a line handed to the consult session and
// not yet delivered: the spinner every busy marker in the package shares,
// and the line itself, so a reader can see WHICH line is in flight rather
// than only that something is. It comes down the moment the session has
// the line — from then on the transcript renders it, and rendering both
// would show the same sentence twice.
func (m *Shell) askingLines(s *theme.Styles, text string, w int) []string {
	out := []string{"  " + s.Info.Render(m.spinner()+" asking…")}
	for _, l := range strings.Split(wrapText(oneLineText(text), max(w-4, 8)), "\n") {
		out = append(out, "    "+s.Subtle.Render(l))
	}
	return out
}

// consultCaption is the consult block's own boundary line: dash-dot
// filled (┄, never boundaryRule's solid ──) so it reads as a different
// KIND of divider on sight, not just a differently-worded one — a stage
// boundary marks a fresh context in the same conversation; this marks a
// second, entirely separate one. mode is what the consult may do —
// "read-only" or "not confined" for a live session, which knows; empty
// for one drawn from the session's log, which does not record it.
func consultCaption(s *theme.Styles, snap engine.Snapshot, mode string, w int) string {
	label := "asked"
	if mode != "" {
		label += " · " + mode
	}
	if mdl := runModel(snap); mdl != "" {
		label += " · " + mdl
	}
	if sp := spendSummary(snap); sp != "" {
		label += " · " + sp
	}
	head := "┄┄ " + label + " "
	fill := max(w-ansi.StringWidth(head)-2, 0)
	return s.Warning.Render(head) + s.Separator.Render(strings.Repeat("┄", fill))
}

// boundaryRule is a block's head rule: its label (and the role and model
// that spoke, with "fresh context", where one is named), dash-filled to w
// with the time it began on the right.
func boundaryRule(s *theme.Styles, stage, role, model string, at time.Time, w int) string {
	label := stage
	if role != "" {
		label += " · " + role
	}
	if model != "" {
		label += " · " + model
	}
	// "fresh context" is a fact about a session: every stage session
	// starts one, since the artifact rather than a transcript carries
	// context between stages, which is why it is otherwise
	// unconditional. A block for a stage that never opened a session at
	// all (BG-093) has no role and no model because none was ever
	// chosen, and claiming a fresh context for it would describe
	// something that did not happen.
	if role != "" || model != "" {
		label += " · fresh context"
	}
	ts := ""
	if !at.IsZero() {
		ts = at.Format("15:04")
	}
	head := "── " + label + " "
	// With no time known the rule simply runs to the edge; a stray " ──"
	// hanging off the end reads as a missing value rather than as one
	// that was never relevant.
	tail := "──"
	if ts != "" {
		tail = " " + ts + " ──"
	}
	fill := max(w-ansi.StringWidth(head)-ansi.StringWidth(tail), 0)
	return s.Faint.Render(head + strings.Repeat("─", fill) + tail)
}

// eventMarker is toolMarker's (transcript.go) counterpart for a logged
// call's stored status string rather than a live engine.ToolStatus.
func eventMarker(s *theme.Styles, status string) string {
	switch status {
	case state.StatusOK:
		return s.Success.Render("✓ ")
	case state.StatusFail:
		return s.Error.Render("✗ ")
	case threadfold.StatusWatching:
		return s.Info.Render("◎ ")
	default:
		return s.Faint.Render("· ")
	}
}
