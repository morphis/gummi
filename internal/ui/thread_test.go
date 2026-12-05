package ui

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/state"
	"github.com/morphis/gummi/internal/ui/theme"
)

// downScrollMarker matches the thread body's "↓ N more" marker
// (composeThread) — present exactly when something newer than what is on
// screen is scrolled out of view below.
var downScrollMarker = regexp.MustCompile(`↓ \d+ more`)

// upScrollMarker is downScrollMarker's counterpart for older content
// hidden above the window.
var upScrollMarker = regexp.MustCompile(`↑ \d+ more`)

// TestThreadViewDegradesWithoutEvents: a session page opened with nothing
// loaded into the event cache yet must still render the header and the
// composer, simply omitting any history — and never panic.
func TestThreadViewDegradesWithoutEvents(t *testing.T) {
	m := populatedShell(120, 34)
	view := ansi.Strip(m.threadView(116, 30))
	if !strings.Contains(view, "dark mode") {
		t.Errorf("thread view missing the session identity:\n%s", view)
	}
	if strings.Contains(view, "history") {
		t.Errorf("thread view rendered a history with no events loaded:\n%s", view)
	}
}

// TestOpenCardLoadsEventsIntoTheThread is the end-to-end wiring check:
// opening the session page fires loadSessionEvents (shell.go), and once it
// lands the thread shows a retired session's old conversation, plainly —
// all through the real key-handling path (backlog.go's backlogKey). It
// needs a session actually persisted in the store (not just an in-memory
// row) — card_events foreign-keys onto it.
func TestOpenSessionLoadsEventsIntoTheThread(t *testing.T) {
	ws, store := uiRepo(t)
	m := NewShell(theme.GummiDark(), "v0.1.0-test")
	m.Attach(store, ws)
	model, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 34})
	m = model.(*Shell)

	ctx := context.Background()
	id, err := domain.NewID(domain.KindFeature, 1)
	if err != nil {
		t.Fatal(err)
	}
	f := domain.Session{
		ID: id, Num: 1, Title: "dark mode", Slug: "dark-mode", Stage: domain.StagePlan,
		CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	if err := store.CreateSession(ctx, &f); err != nil {
		t.Fatal(err)
	}

	t0 := time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC)
	seed := []state.SessionEvent{
		{
			Session: id, Kind: state.EventStageEnter, Stage: domain.StagePlan, At: t0,
			Payload: `{"role":"architect","model":"fake-model"}`,
		},
		{
			Session: id, Kind: state.EventMessage, Stage: domain.StagePlan, At: t0.Add(2 * time.Minute),
			Payload: `{"author":"assistant","content":"the plan is written"}`,
		},
		{
			Session: id, Kind: state.EventStageExit, Stage: domain.StagePlan, At: t0.Add(3 * time.Minute),
			Payload: `{"verdict":"","credits":4}`,
		},
	}
	for _, ev := range seed {
		if err := store.AppendEvent(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}

	m = pump(t, m, m.Init())
	if len(m.rows) != 1 || m.rows[0].F.ID != id {
		t.Fatalf("row not loaded for the persisted feature: %+v", m.rows)
	}

	m = press(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if !m.sessionOpen {
		t.Fatal("enter should open the session page")
	}
	if _, ok := m.sessionEvents[id]; !ok {
		t.Fatalf("opening the session page did not load its event log into the cache")
	}

	view := ansi.Strip(m.View().Content)
	if !strings.Contains(view, "the plan is written") || strings.Contains(view, "plan · architect") {
		t.Errorf("thread view missing the old conversation, or still drawing its stage, once events loaded:\n%s", view)
	}
}

// m0Styles is a plain style set for thread-rendering unit tests that
// don't need a whole Shell.
func m0Styles() *theme.Styles { return NewShell(theme.GummiDark(), "test").styles }

// The composer owns the keyboard the moment a session opens, the way a
// coding agent's does: you type your reply, you do not unlock a field
// first — and it keeps the keyboard for as long as the page is open. The
// accelerators are reached by word, by the ↑ inventory or by the / menu,
// never by blurring, and the keys that are not text (enter on an empty
// line, the arrows, the page keys, alt+j/k) work without leaving the line.
// esc is the way off the page, in one press, with the draft kept.
func TestThreadInputOwnsTheKeyboardOnOpen(t *testing.T) {
	m := attachedWorkspace(t, 120, 34)
	m = press(t, m, tea.KeyPressMsg{Code: tea.KeyEnter}) // open the session page
	if !m.sessionOpen {
		t.Fatal("enter did not open the session page")
	}
	if !m.threadInput.Focused() {
		t.Fatal("the composer is not focused on arrival — it has to be ready to type into")
	}

	// letters that used to be accelerators are just letters now
	m = typeString(t, m, "g and v are just letters here")
	if got := m.threadInput.Value(); got != "g and v are just letters here" {
		t.Fatalf("composer = %q, want the typed text verbatim", got)
	}

	// alt+j/alt+k step sessions without leaving the line: J and K are text
	// here, so the pair the blurred layer used to own moved to alt
	before := m.sel
	m = press(t, m, tea.KeyPressMsg{Code: 'j', Mod: tea.ModAlt})
	if m.sel == before {
		t.Fatal("alt+j did not step to the next session")
	}
	// the draft is scoped to the session it was typed on (F5): stepping to a
	// different session must not carry it along, or the letters typed here
	// meant for one session's own line
	if got := m.threadInput.Value(); got != "" {
		t.Fatalf("the previous session's draft bled onto this one: %q", got)
	}
	m = press(t, m, tea.KeyPressMsg{Code: 'k', Mod: tea.ModAlt})
	if m.sel != before {
		t.Fatalf("alt+k did not step back: sel = %d, want %d", m.sel, before)
	}
	if got := m.threadInput.Value(); got != "g and v are just letters here" {
		t.Fatalf("stepping back lost the draft: %q", got)
	}

	// esc leaves the page in one press, without eating the draft — the
	// page hides, it is never discarded
	m = press(t, m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.sessionOpen {
		t.Fatal("esc did not leave the session page")
	}
	if got := m.threadInput.Value(); got != "g and v are just letters here" {
		t.Fatalf("esc discarded the draft: %q", got)
	}
	// BACKLOG was renamed to WORKSPACE: the tab that opens this screen says
	// "workspace" and its own help overlay reads "keys · workspace" already, so
	// the header used to be the odd one out (round 2 UX drive, §6).
	if !strings.Contains(ansi.Strip(m.View().Content), "WORKSPACE") {
		t.Error("esc did not land back on the workspace list")
	}
}

// TestThreadInputUpOpensCardActions: with no decision open, ↑ on an empty
// composer raises the action inventory. The session used here is done — a
// stage with nothing to decide — because while a decision IS open the
// arrows belong to it (TestThreadDecisionOwnsThePickerKeys).
func TestThreadInputUpOpensSessionActions(t *testing.T) {
	m := attachedWorkspace(t, 120, 34)
	m.sel = 5 // FF-039, done — no open decision, so ↑ is the inventory's door
	m = press(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
	m = press(t, m, tea.KeyPressMsg{Code: tea.KeyUp})

	top, ok := m.Overlay.Top().(*sessionActionsDialog)
	if !ok {
		t.Fatalf("up on the empty composer opened %T, want cardActionsDialog", m.Overlay.Top())
	}
	if top.list.Len() != len(top.list.actions) {
		t.Fatalf("popover shows %d navigable rows for %d legal actions", top.list.Len(), len(top.list.actions))
	}
	before := top.list.cursor
	m = press(t, m, tea.KeyPressMsg{Code: tea.KeyDown})
	if top.list.cursor != before+1 {
		t.Fatalf("down moved cursor to %d, want %d", top.list.cursor, before+1)
	}
	m = press(t, m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.Overlay.HasDialogs() {
		t.Fatal("esc did not return from the action pop-over to the composer")
	}

	m = typeString(t, m, "draft")
	m = press(t, m, tea.KeyPressMsg{Code: tea.KeyUp})
	if m.Overlay.HasDialogs() {
		t.Fatal("up opened actions while the composer contained text")
	}
}

// TestThreadInputSurvivesTabSwitch: the unsent buffer has to survive
// leaving and returning to the workspace tab. It always did — the draft is a
// Shell field, not a child of the page — but it used to survive into a
// page that had been closed behind it, so coming back meant finding the
// session again to reach your own half-written line. The page is a workspace
// surface now like every other, hidden on the way out and restored on
// the way in (DESIGN §6), so the draft comes back where it was left.
func TestThreadInputSurvivesTabSwitch(t *testing.T) {
	m := attachedWorkspace(t, 120, 34)
	m = press(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
	m = typeString(t, m, "not sent yet")

	m = press(t, m, tea.KeyPressMsg{Code: '3', Mod: tea.ModAlt}) // -> inbox tab
	if m.tab != TabInbox {
		t.Fatalf("tab = %v, want inbox", m.tab)
	}
	m = press(t, m, tea.KeyPressMsg{Code: '1', Mod: tea.ModAlt}) // -> workspace tab
	if m.tab != TabWorkspace {
		t.Fatalf("tab = %v, want workspace", m.tab)
	}
	if !m.sessionOpen {
		t.Fatal("the session page did not come back with the workspace tab")
	}
	if m.threadInput.Value() != "not sent yet" {
		t.Fatalf("draft lost across a tab switch: %q", m.threadInput.Value())
	}
	// and it is still the composer's, not the accelerators' — the trip
	// restores the page as it was rather than as it opens fresh
	if !m.threadInput.Focused() {
		t.Error("the composer lost the keyboard across the trip")
	}
}

// TestVerbMenuOpensCommandMenuPreFiltered: a bare "/" (already consumed
// by focusThreadInput on the way in, so this covers what happens once the
// user re-types it as content) opens the same command menu workspaceKey's
// space key does, and "/foo" pre-filters it.
func TestVerbMenuOpensCommandMenuPreFiltered(t *testing.T) {
	m := populatedShell(120, 34)

	m.threadInput.SetValue("/")
	m.submitThreadInput(m.rows[m.sel])
	cm, ok := m.Overlay.Top().(*commandMenu)
	if !ok {
		t.Fatalf("bare / did not open the command menu: %T", m.Overlay.Top())
	}
	if cm.filter.Value() != "" {
		t.Fatalf("bare / pre-filtered the menu: %q", cm.filter.Value())
	}
	if m.threadInput.Value() != "" {
		t.Fatalf("submitting the menu line should clear the input: %q", m.threadInput.Value())
	}
	m.Overlay.Pop()

	m.threadInput.SetValue("/appro")
	m.submitThreadInput(m.rows[m.sel])
	cm, ok = m.Overlay.Top().(*commandMenu)
	if !ok {
		t.Fatalf("/appro did not open the command menu: %T", m.Overlay.Top())
	}
	if cm.filter.Value() != "appro" {
		t.Fatalf("menu filter = %q, want the slash remainder", cm.filter.Value())
	}
}

// TestSlashVerbFiresAndBareWordIsProse is the regression for the
// finding: "/" and a bare verb used to be two different vocabularies.
// The sigil rule settles it from one end — a bare word is never a verb,
// so there is only one way to reach one.
//
// What "/" + a verb DOES is the on-screen rule (threadinput.go's
// verbDegrades): it fires when the session is offering that answer, and
// otherwise opens the "/" menu pre-filtered to it, one enter from
// firing. Both are the verb landing somewhere. What must never happen is
// the third thing — the word doing nothing at all — and what must never
// change is that the bare word is prose.
func TestSlashVerbFiresAndBareWordIsProse(t *testing.T) {
	for verb := range verbs {
		t.Run(verb, func(t *testing.T) {
			// attachedBoard, not the bare detached populatedShell: "spec"
			// fires immediately and openSpec touches the real worktree
			// pool unconditionally, which panics on a detached shell.
			slash := attachedWorkspace(t, 120, 34)
			// Research: exercises the worktree-gated verbs' (diff, rebase,
			// land, squash, clean) own "no X" notice uniformly — those are
			// not valid on such a session at all, so they must route to that
			// refusal rather than degrading into an empty menu.
			slash.rows[slash.sel].F.Kind = domain.KindResearch
			// the composer only exists on a session page, and the "/" menu
			// only carries the session's inventory there (globalCommands)
			slash.sessionOpen = true
			slash.threadInput.SetValue("/" + verb)
			pump(t, slash, slash.submitThreadInput(slash.rows[slash.sel]))

			if cm, opened := slash.Overlay.Top().(*commandMenu); opened {
				if cm.filter.Value() != verb {
					t.Fatalf("/%s opened the menu unfiltered (%q) — the degradation has to land on the verb",
						verb, cm.filter.Value())
				}
				if len(cm.visible()) == 0 {
					t.Fatalf("/%s degraded to a menu with no rows — a dead end", verb)
				}
			} else if slash.threadInput.Value() != "" {
				t.Fatalf("/%s neither fired nor opened the menu; the line is still %q",
					verb, slash.threadInput.Value())
			}

			bare := attachedWorkspace(t, 120, 34)
			bare.rows[bare.sel].F.Kind = domain.KindResearch
			bare.sessionOpen = true
			bare.threadInput.SetValue(verb)
			pump(t, bare, bare.submitThreadInput(bare.rows[bare.sel]))

			if _, opened := bare.Overlay.Top().(*commandMenu); opened {
				t.Fatalf("bare %q opened the command menu — a bare word is prose", verb)
			}
			// prose with nowhere to go leaves the line in the composer and
			// says so; a fired or degraded verb clears it. Whatever each
			// does, they must not be the same thing.
			if bare.notice.text == slash.notice.text && bare.threadInput.Value() == slash.threadInput.Value() {
				t.Fatalf("bare %q and /%s did the same thing (%q) — the sigil is not separating them",
					verb, verb, bare.notice.text)
			}
		})
	}
}

// TestSlashMenuIncludesCardActionsOnCardPage covers the other half of the
// fix: words outside the closed verb vocabulary — envelope, duplicate —
// are only ever reachable through the session's own action inventory
// (sessionactions.go, opened by ↑), which the command menu never carried on
// the session's thread page. "/envelope" now finds it there, merged in by
// globalCommands, the same way "/park" now finds its answer in the verb
// route above instead of in this menu.
func TestSlashMenuIncludesSessionActionsOnSessionPage(t *testing.T) {
	m := populatedShell(120, 34)
	m.rows[m.sel] = freeformRow(42, "dark mode", true)
	m.sessionOpen = true

	m.threadInput.SetValue("/envelope")
	m.submitThreadInput(m.rows[m.sel])
	cm, ok := m.Overlay.Top().(*commandMenu)
	if !ok {
		t.Fatalf("/envelope did not open the command menu: %T", m.Overlay.Top())
	}
	// The action's LABEL is "budget" now — a spend cap stopped being called
	// an envelope on every surface a reader meets. Its id and verb name are
	// still "envelope", which is why "/envelope" above still routes here:
	// the word a script or a habit types keeps working, the word on screen
	// is the plain one.
	var found *command
	for i, c := range cm.cmds {
		if c.label == "budget" {
			found = &cm.cmds[i]
		}
	}
	if found == nil {
		t.Fatal("command menu has no budget entry on a session page — sessionactions.go's inventory did not merge in")
	}
	if !found.available {
		t.Fatalf("budget entry = %+v, want available", *found)
	}
	if found.key != "u" {
		t.Fatalf("envelope entry key = %q, want the session action's own key %q", found.key, "u")
	}

	// "i" (the inbox) is both a global command and, worded as a session
	// action, the identical action — it must appear once, not twice.
	inboxCount := 0
	for _, c := range cm.cmds {
		if c.key == "i" {
			inboxCount++
		}
	}
	if inboxCount != 1 {
		t.Fatalf("inbox entries with key \"i\" = %d, want exactly 1 (global and session-action versions must not duplicate)", inboxCount)
	}
}

// TestSlashMenuOmitsCardActionsOffTheCardPage keeps globalCommands' old
// behaviour on the plain workspace dashboard, where the session's actions are
// already on screen inline (globalCommands' own doc comment) — merging
// them into the menu there would only lengthen it for nothing newly
// reachable.
func TestSlashMenuOmitsSessionActionsOffTheSessionPage(t *testing.T) {
	m := populatedShell(120, 34)
	m.sessionOpen = false
	for _, c := range m.globalCommands() {
		if c.label == "envelope" {
			t.Fatalf("envelope leaked into the workspace-level menu with no session page open: %+v", c)
		}
	}
}

// TestPlainMessageRoutesToConsultWithNoLiveSession: prose with no
// matching verb (verbNone) routes to sendThreadMessage exactly like a
// chat send — with nothing live to send to (a detached shell in this
// test), FD-024 routes it to the session's consult channel instead of
// refusing outright; with no engine wired in this test harness, that
// channel has nowhere to go either, so the notice names that instead,
// and — F8's reasoning, carried over — the line the user typed is still
// there afterwards rather than vanishing along with the notice.
func TestPlainMessageRoutesToConsultWithNoLiveSession(t *testing.T) {
	m := populatedShell(120, 34)
	m.threadInput.SetValue("looks good, but verify the padding")
	m.submitThreadInput(m.rows[m.sel])
	if !strings.Contains(m.notice.text, "no agent configured") {
		t.Fatalf("notice = %q, want the no-agent-configured notice from sendConsultMessage", m.notice.text)
	}
	if m.threadInput.Value() != "looks good, but verify the padding" {
		t.Fatalf("a failed send should not have cleared the input: %q", m.threadInput.Value())
	}
}

// TestThreadInputSendsToLiveSession is the end-to-end wiring check: a
// message typed into the thread input, through the real key-handling
// path, reaches the session's live engine session exactly like the chat
// pane's own send did — against a fake agent, never the network.
func TestThreadInputSendsToLiveSession(t *testing.T) {
	m, eng := sessionWorkspace(t, agent.NewFake("sure, got it"))
	waitForTurns(t, eng, 2)
	m = toKeys(t, m) // the accelerator layer; the session and the session page stay
	if m.threadInput.Focused() {
		t.Fatal("toKeys did not blur the thread input")
	}
	if !m.sessionOpen {
		t.Fatal("blurring the composer should not close the session page")
	}
	// '/' refocuses the composer, which is where a message is typed —
	// the layer's only way back into the line (backlog.go keeps it for
	// exactly this reason)
	m = press(t, m, tea.KeyPressMsg{Code: '/'})
	if !m.threadInput.Focused() {
		t.Fatal("/ did not focus the thread input")
	}
	m = typeString(t, m, "quick note from the thread")
	m = press(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
	waitForTurns(t, eng, 4)

	if m.threadInput.Value() != "" {
		t.Fatalf("input not cleared after sending: %q", m.threadInput.Value())
	}
	sess := eng.Freeform(sessionID)
	if sess == nil {
		t.Fatal("the session should still be live")
	}
	snap := sess.Snapshot()
	if len(snap.Transcript) != 4 {
		t.Fatalf("transcript = %+v, want kickoff+reply+user+reply", snap.Transcript)
	}
	if snap.Transcript[2].Author != engine.AuthorUser || snap.Transcript[2].Content != "quick note from the thread" {
		t.Fatalf("user turn wrong: %+v", snap.Transcript[2])
	}
}

// threadWithHistory is a session carrying enough conversation that the
// thread cannot fit a small window — the case the layout exists for.
func threadWithHistory(t *testing.T) *Shell {
	t.Helper()
	m := populatedShell(120, 34)
	id := m.rows[m.sel].F.ID
	at := time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC)
	enter, _ := json.Marshal(map[string]string{"role": "architect", "model": "m"})
	exit, _ := json.Marshal(map[string]any{"verdict": "pass"})

	// an old session that ran the whole road and bounced back out of
	// verify: its history opens with one line nameable on its own, which
	// is what the scroll tests below assert against, then twenty calls.
	roles := []struct {
		stage domain.Stage
		role  string
	}{
		{domain.StagePlan, "architect"},
		{domain.StageImplement, "implementer"},
		{domain.StageVerify, "reviewer"},
	}
	var evs []state.SessionEvent
	evs = append(evs, state.SessionEvent{Stage: domain.StagePlan, Kind: state.EventStageEnter, At: at, Payload: string(enter)},
		state.SessionEvent{Stage: domain.StagePlan, Kind: state.EventMessage, At: at, Payload: `{"author":"assistant","content":"the oldest line"}`})
	for _, r := range roles {
		payload, _ := json.Marshal(map[string]string{"role": r.role, "model": "m"})
		evs = append(evs,
			state.SessionEvent{Stage: r.stage, Kind: state.EventStageEnter, At: at, Payload: string(payload)},
			state.SessionEvent{Stage: r.stage, Kind: state.EventStageExit, At: at, Payload: string(exit)},
		)
	}
	// the bounce back into implement is the open (live) stage
	evs = append(evs, state.SessionEvent{
		Stage: domain.StageImplement, Kind: state.EventStageEnter, At: at, Payload: string(enter),
	})
	for range 20 {
		evs = append(evs, state.SessionEvent{
			Stage: domain.StageImplement, Kind: state.EventTool, Status: state.StatusOK, At: at,
			Payload: `{"label":"edit internal/theme/palette.go"}`,
		})
	}
	m.sessionEvents[id] = evs
	return m
}

// The input is the one row the page cannot do without: it is how you
// reply, and on a short terminal it used to be the first thing dropped,
// because the view was truncated to the window height from the top.
func TestThreadPinsTheInputToTheBottom(t *testing.T) {
	m := threadWithHistory(t)
	for _, size := range []struct{ w, h int }{{40, 20}, {60, 14}, {80, 10}, {100, 8}} {
		lines := strings.Split(ansi.Strip(m.threadView(size.w, size.h)), "\n")
		if len(lines) > size.h {
			t.Errorf("%dx%d rendered %d lines, want at most %d", size.w, size.h, len(lines), size.h)
		}
		last := lines[len(lines)-1]
		if !strings.Contains(last, "┃") {
			t.Errorf("%dx%d: last row is %q, want the input", size.w, size.h, last)
		}
	}
}

// A session opens on its newest event, the way a chat does — the oldest
// stage scrolls off the top, not the live one off the bottom.
// The height matters: with the pinned next block retired the foot is a
// bare composer, and now the pinned decision costs the body window two
// more rows — the heights are the window where the fixture's history
// actually overflows, or these assert nothing.
//
// "Newest on screen" is no longer "the live stage's boundary rule is
// visible": the (now-uncapped, Task 3) live stage's own event list can
// itself run longer than the window, in which case the boundary rule is
// the OLDEST thing in it and is exactly what should have scrolled off —
// see TestPagingUpReachesTheLiveStageBoundary. The honest signal that the
// view is anchored at the end is the absence of a down-scroll marker
// (composeThread only draws one when something newer is off-screen).
func TestThreadOpensAtTheNewestEvent(t *testing.T) {
	m := threadWithHistory(t)
	out := ansi.Strip(m.threadView(80, 20))
	if downScrollMarker.MatchString(out) {
		t.Errorf("a down-scroll marker showed at the newest position — the thread did not open at its end:\n%s", out)
	}
	if !upScrollMarker.MatchString(out) {
		t.Error("expected the fixture's uncapped history to overflow the window and show an up-scroll marker")
	}
	if strings.Contains(out, "the oldest line") {
		t.Error("the oldest line is still on screen — the body was not anchored to its end")
	}
}

// Paging up reaches the history and paging back down returns to the
// newest, clamped at both ends so neither runs into blank space. The
// height is the narrow band where the fixture's history actually
// overflows the window (the pinned decision costs the body two rows) and
// the live-stage boundary still fits the newest view; the scroll amount
// is asserted against the clamp rather than assumed.
//
// The band sits higher than it used to: the page now spends rows on the
// blanks that separate its regions — the conversation from the decision,
// the decision from the composer, and the composer from the status bar
// (thread.go's sep and cardPageChrome) — so the body's own budget at a
// given terminal height is smaller by that many.
func TestThreadScrollsWithPageKeys(t *testing.T) {
	m := threadWithHistory(t)
	m.width, m.height = 80, 25
	w, h := m.threadSize()

	for range 6 { // more pages than the body has, to prove the clamp
		m.scrollThread(true)
	}
	if m.threadScroll != m.maxThreadScroll(w, h) {
		t.Errorf("threadScroll = %d after paging up, want the clamp %d", m.threadScroll, m.maxThreadScroll(w, h))
	}
	up := ansi.Strip(m.threadView(w, h))
	if !strings.Contains(up, "the oldest line") {
		t.Error("paging up never reached the oldest line")
	}

	for range 6 {
		m.scrollThread(false)
	}
	if m.threadScroll != 0 {
		t.Errorf("threadScroll = %d after paging back down, want 0 (pinned to the newest)", m.threadScroll)
	}
	// "back at the newest" is the absence of a down marker, not the
	// presence of "fresh context" — the live stage's own history can be
	// longer than the window (Task 3 removed its cap), so its boundary
	// rule is not necessarily what's newest on screen.
	if down := ansi.Strip(m.threadView(w, h)); downScrollMarker.MatchString(down) {
		t.Errorf("paging back down did not return to the newest — a down marker is still showing:\n%s", down)
	}
}

// TestThreadHoldsPositionWhileOutputArrivesScrolledBack is BG-042's
// regression test. threadScroll counts lines back from the end of the
// body (thread.go:113-117's own doc comment), so when the live stage
// appends new events while the reader is scrolled up, a body that grows
// out from under a fixed offset used to slide the window forward by
// exactly the number of lines that arrived — with no key pressed. The fix
// advances threadScroll by the same amount the body grows, so the window
// holds its ground and only the down-scroll count (how much history now
// sits below it) changes.
func TestThreadHoldsPositionWhileOutputArrivesScrolledBack(t *testing.T) {
	m := threadWithHistory(t)
	id := m.rows[m.sel].F.ID
	m.width, m.height = 80, 25
	w, h := m.threadSize()

	for range 3 {
		m.scrollThread(true)
	}
	if m.threadScroll == 0 {
		t.Fatal("precondition: the thread did not scroll")
	}
	scrollBefore := m.threadScroll
	before := strings.Split(ansi.Strip(m.threadView(w, h)), "\n")

	const arriving = 4
	for range arriving { // simulate output arriving; no key pressed
		m.sessionEvents[id] = append(m.sessionEvents[id], state.SessionEvent{
			Stage: domain.StageImplement, Kind: state.EventTool, Status: state.StatusOK,
			At:      time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC),
			Payload: `{"label":"edit internal/theme/palette.go"}`,
		})
	}

	after := strings.Split(ansi.Strip(m.threadView(w, h)), "\n")
	if want := scrollBefore + arriving; m.threadScroll != want {
		t.Errorf("threadScroll = %d after %d lines arrived, want %d (the offset should grow with the body)", m.threadScroll, arriving, want)
	}
	if len(before) != len(after) {
		t.Fatalf("frame height changed from %d to %d rows", len(before), len(after))
	}
	for i := range before {
		if downScrollMarker.MatchString(before[i]) || downScrollMarker.MatchString(after[i]) {
			continue // more history below is the expected, correct change
		}
		if before[i] != after[i] {
			t.Errorf("row %d moved as output arrived with no key pressed:\nbefore: %q\nafter:  %q", i, before[i], after[i])
		}
	}
}

// Stepping to another session is a different conversation: it opens at its
// own end rather than inheriting how far back the last one was scrolled.
func TestSteppingSessionsResetsTheScroll(t *testing.T) {
	m := threadWithHistory(t)
	m.width, m.height = 80, 19
	m.scrollThread(true)
	if m.threadScroll == 0 {
		t.Fatal("precondition: the thread did not scroll")
	}
	m.stepSession(1)
	if m.threadScroll != 0 {
		t.Errorf("threadScroll = %d after stepping sessions, want 0", m.threadScroll)
	}
}

// --- FINDING 03: "park" must stop the turn in flight, never open
// something unrelated, and every other verbKeys entry has to land on a
// workspaceVerb case whose action matches the word. ---

// TestParkVerbStopsTheTurn: "park" on a session mid-turn stops the turn;
// on a session with nothing running it says so.
func TestParkVerbStopsTheTurn(t *testing.T) {
	t.Run("a turn in flight is stopped", func(t *testing.T) {
		ag := &agent.Fake{Responder: func(opts agent.SessionOpts, msg string) []agent.Event {
			return []agent.Event{
				{Kind: agent.EventMessage, Text: "Wiring the toggle."},
				{Kind: agent.EventToolCall, Tool: "edit theme.go"},
			}
		}}
		ag.Caps.Interrupt = true
		m, eng := sessionWorkspace(t, ag)
		waitForActivity(t, eng)

		m = pump(t, m, m.fireVerb("park", ""))
		deadline := time.After(testWaitTimeout)
		for eng.Freeform(sessionID).Busy() {
			select {
			case <-deadline:
				t.Fatalf("park left the turn running (notice %q)", m.notice.text)
			case <-time.After(10 * time.Millisecond):
			}
		}
	})

	t.Run("nothing running says so", func(t *testing.T) {
		m, _ := agentWorkspace(t, agent.NewFake("hi"))
		pump(t, m, m.fireVerb("park", ""))
		if !strings.Contains(m.notice.text, "nothing running to park") {
			t.Fatalf("notice = %q, want a true explanation", m.notice.text)
		}
	})
}

// A host that came up with no engine knows why — the backend's binary was
// not on its PATH, say — and a refusal for want of an agent has to repeat
// it: "no agent configured" sends the reader to a configuration that is
// fine.
func TestARefusalSaysWhyTheHostHasNoAgent(t *testing.T) {
	m := populatedShell(120, 34)
	if got := m.noAgent(""); !strings.Contains(got, "no agent configured") {
		t.Fatalf("with no reason on record = %q, want the plain no-agent-configured refusal", got)
	}

	const why = `claude binary "claude" not found: exec: "claude": executable file not found in $PATH`
	m.SetEngineUnavailable(why)
	got := m.noAgent("")
	if !strings.Contains(got, why) {
		t.Fatalf("refusal = %q, want it to carry the reason %q", got, why)
	}
	if strings.Contains(got, "no agent configured") {
		t.Fatalf("refusal = %q: an agent that failed to start is not one that was never configured", got)
	}
}
