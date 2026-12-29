package ui

import (
	"fmt"
	"sort"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/ui/theme"
)

// The dashboard's "next" block (nextsteps.go) is read-only guidance; this
// file turns it into the thing you actually operate — the full menu of
// what → can do to the selected session, focusable and runnable. cardAction
// is deliberately label-first (the interface) with the key demoted to a
// right-aligned accelerator, so the list teaches the shortcut instead of
// requiring it memorized up front.

// sepPrefix marks the danger separator row so the windowing can tell a
// structural line from an action when counting what is hidden. It is a
// zero-width joiner: invisible in the rendered pane, and no action label
// starts with one.
const sepPrefix = "\u200d"

// cardAction is one invokable action on the selected session.
type sessionAction struct {
	id     string // stable identifier the Shell switches on to run it
	key    string // accelerator shown right-aligned; "" when there is none
	label  string // imperative, user-facing; the interface
	why    string // one-line explainer shown under the list for the focused row
	danger bool   // destroys work / spends irrecoverably: tinted, sorted last, label gets "…"
	folded bool   // legal here but not advice: hidden behind the fold row
}

// expandID is the synthetic row that opens and closes the folded tail.
// It is not a session verb, so runSessionAction answers it directly rather
// than routing it through workspaceVerb.
const expandID = "expand"

// foldMin is the shortest tail worth folding. Below it the fold row
// would cost as many lines as it saves, and "2 more actions" is a worse
// row than the two actions themselves.
const foldMin = 3

// cardActionList is the focusable list rendered under the selected session
// (→ to focus, ↑/↓ to move, enter to run, ←/esc back to the session list).
type sessionActionList struct {
	actions  []sessionAction
	cursor   int
	expanded bool // the folded tail is showing
}

// newSessionActionList wraps a pre-built action set for focus/cursor
// tracking.
func newSessionActionList(actions []sessionAction) *sessionActionList {
	return &sessionActionList{actions: actions}
}

// foldRow builds the row that stands in for the folded tail. Its why
// carries the fact that makes folding safe: nothing was taken away, and
// every hidden action still answers its accelerator from the workspace.
func foldRow(n int, expanded bool) sessionAction {
	if expanded {
		return sessionAction{
			id:    expandID,
			label: "fewer actions",
			why:   "fold the rarely-used actions away again",
		}
	}
	return sessionAction{
		id:    expandID,
		label: itoa(n) + " more actions",
		why:   "legal here but rarely the move — each still runs from its key without expanding",
	}
}

// rows is what the list navigates and draws: the promoted actions, then
// the fold row whenever there is a tail, then the tail itself once
// expanded. Every cursor operation goes through it, so the fold row is a
// row you land on and press enter — not a caption the cursor skips.
func (l *sessionActionList) rows() []sessionAction {
	tail := 0
	for _, a := range l.actions {
		if a.folded {
			tail++
		}
	}
	if tail == 0 {
		return l.actions
	}
	out := make([]sessionAction, 0, len(l.actions)+1)
	for _, a := range l.actions {
		if !a.folded {
			out = append(out, a)
		}
	}
	out = append(out, foldRow(tail, l.expanded))
	if l.expanded {
		for _, a := range l.actions {
			if a.folded {
				out = append(out, a)
			}
		}
	}
	return out
}

// Move shifts the cursor by delta, clamped to the list's bounds — a list
// you can overshoot into is worse than one that just stops.
func (l *sessionActionList) Move(delta int) {
	n := len(l.rows())
	if n == 0 {
		return
	}
	l.cursor += delta
	if l.cursor < 0 {
		l.cursor = 0
	}
	if l.cursor > n-1 {
		l.cursor = n - 1
	}
}

// Selected returns the cursor's action, or false when the list is empty.
func (l *sessionActionList) Selected() (sessionAction, bool) {
	rows := l.rows()
	if l.cursor < 0 || l.cursor >= len(rows) {
		return sessionAction{}, false
	}
	return rows[l.cursor], true
}

func (l *sessionActionList) Len() int { return len(l.rows()) }

// actionSpec is one candidate action before validity/ordering are
// resolved — the fixed half of a cardAction plus the gate that decides
// whether this session, right now, actually offers it.
type actionSpec struct {
	id     string
	key    string
	label  string
	why    string // fallback why, used when nextActions(in) has nothing better
	danger bool
	valid  bool
}

// promotedActions are the ids that stay above the fold whatever the
// stage. The action pop-over has no permanent promotions: sessionActionsFor
// promotes the visible tier only from its rank map, so whatever
// nextActions recommends for this exact state is what reads as "what to
// do now" and the fold holds what is merely legal.
//
// This is also how an action that is valid but never the advice stays
// out of the way without being gated out: merge and rebase on a
// mid-implement session, the envelope, attach, duplicate. Gating them out
// would put the table back at odds with the key handler (see below);
// folding leaves them in the list, on their key, one row away.
var promotedActions = map[string]bool{}

// closeHelp is the one sentence the close verb wears everywhere.
const closeHelp = "end the session — what it left in the workspace stays"

// allowSessionsID is the agent's allowance to start sessions (DESIGN §29).
const allowSessionsID = "allow-sessions"

func allowSessionsLabel(on bool) string {
	if on {
		return "stop letting it start sessions"
	}
	return "let it start sessions"
}

func allowSessionsDetail(on bool) string {
	if on {
		return "take back the agent's standing allowance: session_start is refused until you give it again"
	}
	return "a standing allowance: the agent may start sessions in the workspace with session_start, each paid from its own budget"
}

// sessionActionsFor is the full set of actions valid for this session right
// now — the focusable list's contents. Ordering: recommended first (the
// same entries nextActions surfaces in the read-only block, in its
// order, with its why text), then the remaining valid actions in workspace
// order, then danger actions last regardless of recommendation — a
// destructive action never gets to be the thing enter runs by default.
// Promoted actions come before folded ones, each half keeping that
// normal-then-danger shape.
//
// Validity mirrors workspaceBindings() and the workspace's key handler exactly
// (shell.go's handleKey): a research session carries no branch, so
// diff/rebase/merge/clean — branch-gated — never appear for one, the
// same way keymap.go filters them from the
// status bar and help overlay. Here that filtering doubles as the
// availability check itself, so "not shown" and "not available" can't
// diverge the way they used to when the handler answered a key the
// table didn't advertise.
func sessionActionsFor(in nextInput, r sessionRow) []sessionAction {
	// A retired workflow session (anything but a session) is read-only: it
	// keeps the verbs that read it and put it away, and none that would
	// run it — "not shown" and "not available" must not diverge.
	freeform := in.kind == domain.KindFreeform
	doneStage := in.stage == domain.StageDone
	// A closed session — done — has no
	// work left for the verbs that steer work. Each one's key refuses the
	// same way (closedRefusal).
	closed := in.closed()

	specs := []actionSpec{
		// a turn in flight is what p stops
		{
			"pause", "p", "stop this turn", "stop it mid-turn — whatever it has written stays in the workspace", false,
			in.freeformBusy,
		},
		{
			// a session runs on the agent and model its person picked
			// (DESIGN §19.8). Keyless like the other setting changes; the
			// picker asks the agent what models it provides, which is IO,
			// so it is fetched off the loop (sessionmodel.go).
			"model", "", "model", "switch the agent and model this session runs on — from its next turn, with the conversation so far", false,
			freeform && in.stage == domain.StageOpen && in.agentWired,
		},
		{
			"effort", "", "effort", "set reasoning effort for this session's model", false,
			freeform && in.stage == domain.StageOpen && in.agentWired,
		},
		{
			// the id and the dialog it opens (envelope.go) both keep the old
			// name internally; the label and why are the only parts a reader
			// sees.
			"envelope", "u", "budget", "set the session's budget (dollars; 0 = uncapped)", false,
			freeform && envelopeRefusal(r) == nil,
		},
		// no accelerator: u is the budget DIALOG on the workspace, and this
		// is the one-keystroke top-up the inbox reaches with its own u,
		// offered at the stop instead of behind a pointer to another tab.
		{
			"topup", "", "top up", "raise the budget so the session can carry on", false,
			in.attn == attnBudget,
		},
		{
			"attach", "a", "attach", "open a terminal agent in the workspace", false,
			freeform && !closed,
		},
		{
			// Only the person can say when a session's work is finished,
			// and saying so IS the ending (DESIGN §29): it goes to done.
			// Never while a turn is in flight.
			"close", "h", "close", closeHelp, false,
			freeform && !closed && !in.freeformBusy,
		},
		{
			// a person's standing allowance (DESIGN §30): the session's
			// session_start then starts sessions with no confirm of its own
			allowSessionsID, "", allowSessionsLabel(r.MayStartSessions), allowSessionsDetail(r.MayStartSessions), false,
			freeform && !r.F.IsChild() && !closed,
		},
		{
			// keyless like the other setting changes: it defines a
			// heartbeat (DESIGN §19.9) aimed at this session and turns it on,
			// the same schedule the Schedules view defines by hand
			"heartbeat", "", "heartbeat", "come back to this session on a cadence — a recurring turn, spent from its own budget", false,
			freeform && in.stage == domain.StageOpen && in.agentWired,
		},
		{
			// keyless, like objective: the TUI hands it to the composer as
			// /rename and the web page asks for the title (sessionname.go)
			"rename", "", "rename…", "retitle the session", false,
			freeform && in.stage == domain.StageOpen && in.agentWired && !r.F.IsChild(),
		},
		{
			// keyless, like heartbeat: the session keeps going on its own
			// until an auditor finds the objective met (DESIGN §19.11). The
			// TUI hands it to the composer as /objective; the web page asks
			// for the text, or a verb its strip sends
			"objective", "", "objective…", "keep the session going until something is done — an auditor judges each turn, and gummi sends the next", false,
			freeform && in.stage == domain.StageOpen && in.agentWired,
		},
		// no accelerator: y is "yes" in the confirm this very action raises,
		// so binding it here made one letter mean two things one keystroke
		// apart. The list and the command menu are how you reach it now.
		{
			"duplicate", "", "duplicate", "duplicate as a fresh session (this session stays)", false,
			freeform,
		},
		// Offered only once the session has ended, which is the whole point
		// of it: before then, work that is not this session's opens a new
		// session through the composer. Afterwards this is the only door
		// left. Keyless for the same reason duplicate is.
		{
			"newbug", "", "start a follow-up session",
			followUpDetail(in.kind), false,
			doneStage && in.kind != domain.KindGoal,
		},
		{
			"delete", "D", "delete", "remove its record and thread — irrecoverable; the workspace is left as it is", true,
			true,
		},
	}

	// seed ordering and why text from the ranked suggestions: first
	// occurrence of a key wins, so the recommendation (steps[0]) always
	// out-ranks a same-keyed entry appended later in the same call.
	steps := nextActions(in)
	rank := make(map[string]int, len(steps))
	detail := make(map[string]string, len(steps))
	for i, st := range steps {
		if _, ok := rank[st.id]; !ok {
			rank[st.id] = i
			detail[st.id] = st.detail
		}
	}

	type ordered struct {
		action sessionAction
		order  int
	}
	var normal, danger []ordered
	for i, sp := range specs {
		if !sp.valid {
			continue
		}
		w := sp.why
		order := len(steps) + i // canonical fallback order, after every recommendation
		folded := !promotedActions[sp.id]
		if r, ok := rank[sp.id]; ok {
			w = detail[sp.id]
			order = r
			folded = false // recommended for this state: it belongs on screen
		}
		label := sp.label
		if sp.danger {
			label += "…"
		}
		o := ordered{sessionAction{id: sp.id, key: sp.key, label: label, why: w, danger: sp.danger, folded: folded}, order}
		if sp.danger {
			danger = append(danger, o)
		} else {
			normal = append(normal, o)
		}
	}
	sort.SliceStable(normal, func(a, b int) bool { return normal[a].order < normal[b].order })
	sort.SliceStable(danger, func(a, b int) bool { return danger[a].order < danger[b].order })

	out := make([]sessionAction, 0, len(normal)+len(danger))
	for _, o := range normal {
		out = append(out, o.action)
	}
	for _, o := range danger {
		out = append(out, o.action)
	}

	// hoist the promoted half in front, each half keeping the ordering
	// settled above. A tail too short to be worth a fold row is simply
	// unfolded — a session in todo offers little enough that hiding any of
	// it buys nothing.
	head := make([]sessionAction, 0, len(out))
	tail := make([]sessionAction, 0, len(out))
	for _, a := range out {
		if a.folded {
			tail = append(tail, a)
		} else {
			head = append(head, a)
		}
	}
	if len(tail) < foldMin {
		for i := range out {
			out[i].folded = false
		}
		return out
	}
	return append(head, tail...)
}

// closedRefusal is the answer a verb that steers work gets on a session whose
// work is over — at done, or with its branch already on its base — or nil
// on any other session. what says what that leaves for the verb to do. The
// menu withholds the same verbs on the same test (sessionActionsFor's
// closed), so a row that is not listed is a key that says why.
func closedRefusal(r sessionRow, what string) *noticeMsg {
	if r.F.Stage != domain.StageDone {
		return nil
	}
	return &noticeMsg{text: r.F.Name() + " is done — " + what, isErr: true, id: r.F.ID}
}

// envelopeRefusal is closedRefusal for the budget: a closed session spends
// nothing more, except a done research session, whose g re-runs decompose.
func envelopeRefusal(r sessionRow) *noticeMsg {
	if r.F.Kind == domain.KindResearch && r.F.Stage == domain.StageDone {
		return nil
	}
	return closedRefusal(r, "nothing is left for a budget to pay for")
}

// markerWidth is the width of the per-row cursor marker ("▸ " / "  ");
// keyGap is the minimum space between the widest label and the key
// column. Together with the widest label and key they give the list its
// own width, independent of the pane it is drawn into.
const (
	markerWidth = 2
	keyGap      = 2
)

// keyColumn is the width a label/accelerator list needs to align its keys
// against its own content: marker + widest label + gap + widest key,
// never wider than the available width w.
//
// Aligning to w instead — the pane the list happens to sit in — is what
// this replaces. The dashboard's main pane is 60+ columns, so "spec" sat
// at column 2 and its "s" at column 68, with nothing in between for the
// eye to follow. The column is worth keeping (it is what lets you scan
// the accelerators vertically and graduate from reading labels to typing
// letters); it just has to be a column of the list, not of the terminal.
func keyColumn(w int, labels, keys []string) int {
	labelW, keyW := 0, 0
	for _, l := range labels {
		labelW = max(labelW, ansi.StringWidth(l))
	}
	for _, k := range keys {
		keyW = max(keyW, ansi.StringWidth(k))
	}
	return min(markerWidth+labelW+keyGap+keyW, w)
}

// View renders the action list: cursor marker left, label left, key
// right-aligned in a column sized to the list's own content (keyColumn,
// capped at w), danger rows tinted and set off by a separator,
// and a trailing explainer for whatever row the cursor sits on (shown
// whether or not the list itself has focus — the same continuity the old
// read-only "next" block gave the top suggestion).
//
// maxRows caps the rendered rows: the dashboard also carries stage,
// branch, budget, spend, the live activity feed and the history, and a
// session mid-implement offers a dozen actions — unbounded, the list pushed
// all of that off a short terminal. The window follows the cursor so the
// row you are on is always visible, and the count of what is hidden is
// stated rather than silently dropped. maxRows <= 0 means no cap.
func (l *sessionActionList) View(s *theme.Styles, w, maxRows int, focused bool) string {
	rows := l.rows()
	if len(rows) == 0 {
		return ""
	}
	labels := make([]string, len(rows))
	keys := make([]string, len(rows))
	for i, a := range rows {
		labels[i], keys[i] = a.label, a.key
	}
	width := keyColumn(w, labels, keys)

	var lines []string
	cursorLine := 0
	for i, a := range rows {
		// a rule opens each contiguous danger run rather than only the
		// first: the fold can put a recommended danger (clean up, on a
		// landed session) above the fold row and delete below it, and the
		// second run needs the boundary just as much as the first.
		if a.danger && (i == 0 || !rows[i-1].danger) {
			// the rule marks the danger boundary within the list, so it spans
			// the list's width rather than the pane's.
			lines = append(lines, sepPrefix+s.Separator.Render(strings.Repeat("─", max(min(width, 40), 0))))
		}
		// the marker shows on the cursor row either way — the explainer
		// below describes that row, so hiding the marker while unfocused
		// left the explanation pointing at nothing. The band behind it is
		// what says whether this list holds focus or is only remembering
		// where the cursor was.
		marker := "  "
		banded := false
		if i == l.cursor {
			cursorLine = len(lines) // the separator shifts rows, so track it here
			marker = s.BandMarker(focused)
			banded = true
		}
		keyStr := s.KeyHint.Render(a.key)
		avail := width - ansi.StringWidth(marker) - ansi.StringWidth(keyStr) - 1
		label := a.label
		if ansi.StringWidth(label) > avail {
			label = ansi.Truncate(label, max(avail, 0), "…")
		}
		pad := avail - ansi.StringWidth(label)
		if pad < 0 {
			pad = 0
		}
		labelStyle := s.Base
		switch {
		case a.danger:
			labelStyle = s.Destructive
		case a.id == expandID:
			// structural, not an action: it reads one tier down from the
			// rows it stands for. On the band s.Faint lands near 1.2:1, so
			// the banded row steps up to Muted rather than vanishing.
			labelStyle = s.Faint
			if banded {
				labelStyle = s.Muted
			}
		}
		row := marker + labelStyle.Render(label) + strings.Repeat(" ", pad) + " " + keyStr
		if banded {
			row = s.Band(row, w, focused)
		}
		lines = append(lines, row)
	}
	// the explainer belongs to the row it describes, not to whichever row
	// happens to render last — insert it right after the highlighted row's
	// own line so it travels with that row through folding and windowing
	// alike (BG-053). It carries sepPrefix for the same reason the danger
	// rule does: so the counting below can tell it apart from an action.
	if a, ok := l.Selected(); ok {
		why := sepPrefix + s.Faint.Render(ansi.Truncate("  ↳ "+a.why, w, "…"))
		insertAt := cursorLine + 1
		lines = append(lines[:insertAt:insertAt], append([]string{why}, lines[insertAt:]...)...)
	}
	// the "…N more" line is the only thing left outside the windowed
	// block now that the why line moved inside it, so the reserve the
	// caller granted only has to hold room for that one line.
	rowBudget := maxRows
	if rowBudget > 0 {
		rowBudget = max(rowBudget-1, 1)
	}
	shown := lines
	hidden := 0
	if rowBudget > 0 && len(lines) > rowBudget {
		shown = windowLines(lines, cursorLine, rowBudget)
		// count hidden *actions*, not hidden lines: the danger separator
		// and the why line are lines but not something ↑↓ can reach, so
		// counting them made the tally too high whenever they fell
		// outside the window.
		shownActions := 0
		for _, l := range shown {
			if !strings.HasPrefix(l, sepPrefix) {
				shownActions++
			}
		}
		hidden = len(rows) - shownActions
	}
	// copy before appending: windowLines returns a slice of lines, so
	// appending in place would scribble over the row after the window.
	out := make([]string, 0, len(shown)+1)
	out = append(out, shown...)
	if hidden > 0 {
		out = append(out, s.Faint.Render(fmt.Sprintf("  …%d more — ↑↓ to reach them", hidden)))
	}
	return strings.Join(out, "\n")
}

// cardActionsDialog gives the session's complete legal action inventory a
// visible keyboard surface. The list itself remains the source of cursor,
// folding, filtering, and rendering behaviour; the dialog only provides a
// frame and routes modal keys to it.
type sessionActionsDialog struct {
	session   string
	list      *sessionActionList
	onMove    func(cursor int, expanded bool)
	onRun     func(sessionAction) tea.Cmd
	rowOffset int
	rowIdx    []int // action index for each rendered list row, or -1 for separators/why
}

func newSessionActionsDialog(session string, list *sessionActionList, onMove func(int, bool), onRun func(sessionAction) tea.Cmd) *sessionActionsDialog {
	// Folding protects an inline list's scarce rows. A modal is the explicit
	// request for the whole inventory, so expose every action and let View's
	// height window state exactly how many remain off-screen.
	for i := range list.actions {
		list.actions[i].folded = false
	}
	list.expanded = false
	list.cursor = clamp(list.cursor, 0, list.Len()-1)
	return &sessionActionsDialog{session: session, list: list, onMove: onMove, onRun: onRun}
}

// ID implements overlay.Dialog.
func (d *sessionActionsDialog) ID() string { return "session-actions" }

// HandleKey implements overlay.Dialog.
func (d *sessionActionsDialog) HandleKey(key tea.KeyPressMsg) (bool, tea.Cmd) {
	switch key.String() {
	case "esc":
		return true, nil
	case "up", "k":
		d.list.Move(-1)
		d.onMove(d.list.cursor, d.list.expanded)
	case "down", "j":
		d.list.Move(1)
		d.onMove(d.list.cursor, d.list.expanded)
	case "enter":
		a, ok := d.list.Selected()
		if !ok {
			return true, nil
		}
		if a.id == expandID {
			d.list.expanded = !d.list.expanded
			d.list.cursor = clamp(d.list.cursor, 0, d.list.Len()-1)
			d.onMove(d.list.cursor, d.list.expanded)
			return false, nil
		}
		return true, d.onRun(a)
	}
	return false, nil
}

// HandleMouse implements overlay.MouseHandler.
func (d *sessionActionsDialog) HandleMouse(msg tea.MouseMsg, _, localY int) (bool, tea.Cmd) {
	switch ev := msg.(type) {
	case tea.MouseWheelMsg:
		switch ev.Button {
		case tea.MouseWheelUp:
			d.list.Move(-1)
			d.onMove(d.list.cursor, d.list.expanded)
		case tea.MouseWheelDown:
			d.list.Move(1)
			d.onMove(d.list.cursor, d.list.expanded)
		}
	case tea.MouseClickMsg:
		if ev.Button != tea.MouseLeft {
			return false, nil
		}
		// d.rowOffset tracks the exact offset from dialog top to the first list row.
		rel := localY - d.rowOffset
		if rel < 0 || rel >= len(d.rowIdx) {
			return false, nil
		}
		idx := d.rowIdx[rel]
		if idx < 0 {
			return false, nil
		}
		rows := d.list.rows()
		if idx >= len(rows) {
			return false, nil
		}
		d.list.cursor = idx
		d.onMove(d.list.cursor, d.list.expanded)
		a := rows[idx]
		if a.id == expandID {
			d.list.expanded = !d.list.expanded
			d.list.cursor = clamp(d.list.cursor, 0, d.list.Len()-1)
			d.onMove(d.list.cursor, d.list.expanded)
			return false, nil
		}
		return true, d.onRun(a)
	}
	return false, nil
}

// View implements overlay.Dialog.
func (d *sessionActionsDialog) View(s *theme.Styles, w, h int) string {
	frameW := min(max(w-4, 8), 76)
	innerW := max(frameW-6, 1) // border plus two-cell padding on each side
	listRows := max(h-8, 3)
	footer := "↑↓ choose · enter run · esc back to the line"
	if ansi.StringWidth(footer) > innerW {
		footer = "↑↓ · enter run · esc back"
	}
	listView := d.list.View(s, innerW, listRows, true)
	d.rowIdx = d.actionRowMap(innerW, listRows)
	// Title line (1) + blank line (1) inside RenderDialog (1 border + 1 top padding = 2).
	d.rowOffset = 4
	body := s.DialogTitle.Render("actions · "+d.session) + "\n\n" +
		listView + "\n\n" +
		s.Faint.Render(footer)
	return s.RenderDialog(body, frameW)
}

func (d *sessionActionsDialog) actionRowMap(_, maxRows int) []int {
	rows := d.list.rows()
	if len(rows) == 0 {
		return nil
	}
	var ids []int
	cursorLine := 0
	for i, a := range rows {
		if a.danger && (i == 0 || !rows[i-1].danger) {
			ids = append(ids, -1)
		}
		if i == d.list.cursor {
			cursorLine = len(ids)
		}
		ids = append(ids, i)
	}
	// Explainer row inserted right after the cursor row.
	insertAt := cursorLine + 1
	if insertAt <= len(ids) {
		ids = append(ids[:insertAt:insertAt], append([]int{-1}, ids[insertAt:]...)...)
	}
	rowBudget := maxRows
	if rowBudget > 0 {
		rowBudget = max(rowBudget-1, 1)
	}
	if rowBudget > 0 && len(ids) > rowBudget {
		start := 0
		if cursorLine >= rowBudget {
			start = cursorLine - rowBudget + 1
		}
		if start+rowBudget > len(ids) {
			start = len(ids) - rowBudget
		}
		return ids[start : start+rowBudget]
	}
	return ids
}
