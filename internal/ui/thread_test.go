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
	"github.com/morphis/gummi/internal/threadfold"
	"github.com/morphis/gummi/internal/ui/theme"
)

// downScrollMarker matches the thread body's "↓ N more" marker
// (composeThread) — present exactly when something newer than what is on
// screen is scrolled out of view below.
var downScrollMarker = regexp.MustCompile(`↓ \d+ more`)

// upScrollMarker is downScrollMarker's counterpart for older content
// hidden above the window.
var upScrollMarker = regexp.MustCompile(`↑ \d+ more`)

// TestStageSequence checks that the thread's stage strip is derived from
// the workflow package rather than a hardcoded string. One graph serves
// every kind now, so the sequence is one spine and takes no session at all —
// the kinds differ in what each stage does, not in which stages exist.
func TestStageSequence(t *testing.T) {
	want := []domain.Stage{
		domain.StageTodo, domain.StagePlan, domain.StageImplement,
		domain.StageVerify, domain.StageDone,
	}
	got := threadfold.StageSequence()
	if len(got) != len(want) {
		t.Fatalf("threadfold.StageSequence() = %v, want %v", got, want)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Errorf("threadfold.StageSequence()[%d] = %s, want %s (full: %v)", i, got[i], want[i], got)
		}
	}
}

// TestStageStripKeepsCurrentStageVisible is BG-048: a plain left-to-right
// join of stageSequence, cut from the right by threadRender's clip
// (thread.go:142-148), drops the stages closest to done first — exactly
// the stages a session spends the second half of its life in. stageStrip must
// window itself around the current stage instead, so the lit stage
// survives clipping at every width, not just wide ones.
func TestStageStripKeepsCurrentStageVisible(t *testing.T) {
	s := m0Styles()
	f := domain.Session{Kind: domain.KindFeature, Stage: domain.StageVerify}

	// 140 and 62/50/40 land on the full sequence and the windowed-neighbour
	// tiers respectively; 24 reaches the lit-stage-alone tier and 10 the
	// positional-summary/bare-pill tiers, so the sweep exercises every
	// fallback stageStrip documents.
	for _, w := range []int{140, 62, 50, 40, 24, 10} {
		inner := max(w-threadGutter, 8)
		strip := stageStrip(s, f, inner)
		clipped := ansi.Truncate(strip, inner, "…")
		if !strings.Contains(clipped, string(domain.StageVerify)) {
			t.Errorf("w=%d inner=%d: clipped strip lost the current stage: %q", w, inner, clipped)
		}
	}
}

// TestStageSegmentsReconstructsHistory builds a synthetic event log —
// one finished brainstorm generation, one open (unclosed) spec
// generation — and checks stageSegments folds it into exactly what the
// thread's folded receipts and live-stage fallback need.
func TestStageSegmentsReconstructsHistory(t *testing.T) {
	t0 := time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC)
	events := []state.SessionEvent{
		{
			Kind: state.EventStageEnter, Stage: domain.StagePlan, At: t0,
			Payload: `{"role":"architect","model":"fake-model"}`,
		},
		{
			Kind: state.EventMessage, Stage: domain.StagePlan, At: t0.Add(time.Minute),
			Payload: `{"author":"you","content":"hi"}`,
		},
		{
			Kind: state.EventMessage, Stage: domain.StagePlan, At: t0.Add(2 * time.Minute),
			Payload: `{"author":"architect","content":"ok"}`,
		},
		{
			Kind: state.EventStageExit, Stage: domain.StagePlan, At: t0.Add(4 * time.Minute),
			Payload: `{"verdict":"","credits":6}`,
		},
		{
			Kind: state.EventStageEnter, Stage: domain.StagePlan, At: t0.Add(5 * time.Minute),
			Payload: `{"role":"architect","model":"fake-model"}`,
		},
		{
			Kind: state.EventTool, Stage: domain.StagePlan, At: t0.Add(6 * time.Minute), Status: state.StatusOK,
			Payload: `{"label":"edit spec.md"}`,
		},
	}
	segs := threadfold.Segments(events)
	if len(segs) != 2 {
		t.Fatalf("threadfold.Segments() = %d segments, want 2: %+v", len(segs), segs)
	}
	first := segs[0]
	if first.Stage != domain.StagePlan || !first.Exited || first.Credits != 6 {
		t.Errorf("first segment wrong: %+v", first)
	}
	if got := len(first.Events); got != 2 {
		t.Errorf("first segment carries %d events, want 2 (the two messages)", got)
	}
	second := segs[1]
	if second.Stage != domain.StagePlan || second.Exited {
		t.Errorf("second segment should be the open (live) one: %+v", second)
	}
	if len(second.Events) != 1 {
		t.Errorf("second segment carries %d events, want 1 (the tool call)", len(second.Events))
	}
}

// TestFoldedReceiptLineIsOneLine is the fold's whole point: whatever a
// finished stage carried, it renders as exactly one line.
func TestFoldedReceiptLineIsOneLine(t *testing.T) {
	seg := threadfold.Segment{
		Stage: domain.StagePlan, Role: "architect", Exited: true,
		Credits: 6, ExitAt: time.Date(2026, 8, 1, 12, 4, 0, 0, time.UTC),
		Events: []state.SessionEvent{
			{Kind: state.EventMessage}, {Kind: state.EventMessage}, {Kind: state.EventTool},
		},
	}
	line := ansi.Strip(foldedReceiptLine(m0Styles(), seg, nil, 1, 0, 80))
	if strings.Contains(line, "\n") {
		t.Fatalf("folded receipt spans more than one line: %q", line)
	}
	for _, want := range []string{"plan", "architect", "2 turns", "$0.06", "12:04"} {
		if !strings.Contains(line, want) {
			t.Errorf("folded receipt %q missing %q", line, want)
		}
	}
}

// TestFoldedReceiptFallsBackToEnterTime is BG-047: a design stage
// crossed by an ordinary approval never earns a stage_exit, so seg.exitAt stays zero and the
// receipt used to end on a bare "·" with no time at all. It should fall
// back to the segment's enterAt instead, labeled as a start rather than
// an end so it isn't mistaken for when the stage finished.
func TestFoldedReceiptFallsBackToEnterTime(t *testing.T) {
	seg := threadfold.Segment{
		Stage: domain.StagePlan, Role: "architect", Exited: false,
		EnterAt: time.Date(2026, 8, 1, 20, 35, 0, 0, time.UTC),
		Events: []state.SessionEvent{
			{Kind: state.EventMessage}, {Kind: state.EventMessage},
		},
	}
	line := ansi.Strip(foldedReceiptLine(m0Styles(), seg, nil, 1, 0, 80))
	if !strings.Contains(line, "from 20:35") {
		t.Errorf("folded receipt %q missing the enterAt fallback timestamp", line)
	}
}

// TestAutopilotLabel: the field is already labelled "autopilot:", so its
// value answers that question — on or off — rather than repeating the
// mode's name back. Empty reads as attended, which is off.
func TestAutopilotLabel(t *testing.T) {
	cases := map[string]string{
		"":                   "off",
		domain.GateAttended:  "off",
		domain.GateAutopilot: "on",
	}
	for in, want := range cases {
		if got := threadfold.AutopilotLabel(in); got != want {
			t.Errorf("threadfold.AutopilotLabel(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestInputBlockAskOnlyForForeignCard: FD-024 — a session another gummi
// process drives gets its composer back, ask-only: the box itself
// renders (never withheld), but its placeholder says the line goes to
// consult, not the live-message placeholder a locally-driven session gets.
func TestInputBlockAskOnlyForForeignSession(t *testing.T) {
	m := NewShell(theme.GummiDark(), "v0-test")
	r := sessionRow{
		F:            domain.Session{ID: "FD-001"},
		DrivenAbroad: true,
		Foreign:      state.ForeignDrive{PID: 4242},
	}
	out := ansi.Strip(m.inputBlock(m0Styles(), r, 60))
	if !strings.Contains(out, "ask a question") {
		t.Errorf("driven-abroad input block = %q, want the ask-only placeholder", out)
	}
	if strings.Contains(out, placeholderText) {
		t.Errorf("driven-abroad input block = %q, should not advertise the verb vocabulary", out)
	}
}

// TestThreadViewDegradesWithoutEvents: a session page opened with nothing
// loaded into the event cache yet must still render the header, the
// pinned spec line and composer, simply omitting the folded
// receipts — and never panic.
func TestThreadViewDegradesWithoutEvents(t *testing.T) {
	m := populatedShell(120, 34)
	view := ansi.Strip(m.threadView(116, 30))
	if !strings.Contains(view, "dark mode") {
		t.Errorf("thread view missing the session identity:\n%s", view)
	}
	if strings.Contains(view, "plan ·") {
		t.Errorf("thread view rendered a folded receipt with no events loaded:\n%s", view)
	}
}

// TestOpenCardLoadsEventsIntoTheThread is the end-to-end wiring check:
// opening the session page fires loadSessionEvents (shell.go), and once it
// lands the thread's folded receipts show a finished stage's history —
// all through the real key-handling path (backlog.go's backlogKey). It
// needs a feature actually persisted in the store (not just an
// in-memory row) — card_events foreign-keys onto it.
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
			Session: id, Kind: state.EventStageExit, Stage: domain.StagePlan, At: t0.Add(3 * time.Minute),
			Payload: `{"verdict":"","credits":4}`,
		},
		{
			Session: id, Kind: state.EventStageEnter, Stage: domain.StagePlan, At: t0.Add(4 * time.Minute),
			Payload: `{"role":"architect","model":"fake-model"}`,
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
	if !strings.Contains(view, "plan ·") {
		t.Errorf("thread view missing the folded plan receipt once events loaded:\n%s", view)
	}
}

// m0Styles is a plain style set for thread-rendering unit tests that
// don't need a whole Shell.
func m0Styles() *theme.Styles { return NewShell(theme.GummiDark(), "test").styles }

// TestFoldedReceiptPrefersPerSegmentSpend: credits shown on a folded
// receipt come from that segment's own stage_exit payload, not the
// stage_spend rollup — stage_spend is keyed by (feature, stage, model,
// role), so it can only answer "what did this stage cost across every
// session", never "what did this one session cost". The rollup is used
// only as a fallback, and only when the stage ran exactly once, for a
// session whose payload predates the credits field.
func TestFoldedReceiptPrefersPerSegmentSpend(t *testing.T) {
	seg := threadfold.Segment{Stage: domain.StageImplement, Role: "implementer", Exited: true, Credits: 6}
	metered := map[domain.Stage]float64{domain.StageImplement: 41}

	// one segment: the payload wins over the rollup even though both exist.
	line := ansi.Strip(foldedReceiptLine(m0Styles(), seg, metered, 1, 0, 80))
	if !strings.Contains(line, "$0.06") {
		t.Errorf("receipt %q did not use the segment's own payload", line)
	}
	if strings.Contains(line, "$0.41") {
		t.Errorf("receipt %q used the stage rollup over the segment", line)
	}

	// no payload (predates the credits field), one segment: the rollup is
	// still better than nothing.
	bare := threadfold.Segment{Stage: domain.StageImplement, Role: "implementer", Exited: true}
	line = ansi.Strip(foldedReceiptLine(m0Styles(), bare, metered, 1, 0, 80))
	if !strings.Contains(line, "$0.41") {
		t.Errorf("receipt %q dropped the rollup fallback", line)
	}

	// no payload, more than one segment for the stage: the rollup cannot
	// be attributed to this session, so nothing is shown rather than a
	// number that may not even be this segment's.
	line = ansi.Strip(foldedReceiptLine(m0Styles(), bare, metered, 2, 0, 80))
	if strings.Contains(line, "$") {
		t.Errorf("receipt %q showed an unattributable rollup across multiple segments", line)
	}
}

// TestFoldedReceiptPerSessionSpendDiffers is the bug this fixes, made
// concrete: a session that bounced through review→fix four times has four
// fix segments, and the stage_spend rollup is one number shared by all
// of them. Printing that rollup on every receipt made a ~172-credit session
// read as 53.5 (whatever the rollup happened to be) four times over.
// Each segment must show its own payload instead.
func TestFoldedReceiptPerSessionSpendDiffers(t *testing.T) {
	rollup := map[domain.Stage]float64{domain.StageImplement: 53.5} // the misleading stage total
	first := threadfold.Segment{Stage: domain.StageImplement, Exited: true, Credits: 12}
	second := threadfold.Segment{Stage: domain.StageImplement, Exited: true, Credits: 34}

	l1 := ansi.Strip(foldedReceiptLine(m0Styles(), first, rollup, 2, 0, 80))
	l2 := ansi.Strip(foldedReceiptLine(m0Styles(), second, rollup, 2, 0, 80))
	if !strings.Contains(l1, "$0.12") {
		t.Errorf("first fix receipt %q did not show its own $0.12", l1)
	}
	if !strings.Contains(l2, "$0.34") {
		t.Errorf("second fix receipt %q did not show its own $0.34", l2)
	}
	if strings.Contains(l1, "53.5") || strings.Contains(l2, "53.5") {
		t.Errorf("a receipt showed the stage rollup instead of its own spend: %q / %q", l1, l2)
	}
}

// TestFoldedReceiptVerdictMarker is BG-045: a review/verify stage that
// exited without a resolved "pass" must not draw the same ✓ as one that
// actually passed. verdict=="" is the shape left behind by a session that
// exited before calling submit_verdict (FD-002's verify run); "changes"
// and "blocked" are real non-pass outcomes from submit_verdict that the
// old two-way switch (only special-cased "fail") swallowed into ✓ too.
// Non-review/verify stages never carry a verdict at all and keep reading
// ✓ on exit, since verdict=="" is their only possible value there.
func TestFoldedReceiptVerdictMarker(t *testing.T) {
	// The ROLE decides, not the stage: a work stage hosts both its writer
	// (implementer, no verdict) and its critique (reviewer, a real one),
	// so keying on the stage would make every finished implement look
	// unverdicted and lose its check.
	tests := []struct {
		name    string
		stage   domain.Stage
		role    string
		verdict string
		want    string // "check", "cross", or "neutral"
	}{
		{"verify empty verdict is neutral, not a pass", domain.StageVerify, "reviewer", "", "neutral"},
		{"critique empty verdict is neutral, not a pass", domain.StageImplement, "reviewer", "", "neutral"},
		{"verify changes is neutral, not a pass", domain.StageVerify, "reviewer", "changes", "neutral"},
		{"verify blocked is neutral, not a pass", domain.StageVerify, "reviewer", "blocked", "neutral"},
		{"verify pass is a check", domain.StageVerify, "reviewer", "pass", "check"},
		{"verify fail is a cross", domain.StageVerify, "reviewer", "fail", "cross"},
		{"critique pass is a check", domain.StageImplement, "reviewer", "pass", "check"},
		{
			"the work stage's own writer still checks on exit despite empty verdict",
			domain.StageImplement, "implementer", "", "check",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			seg := threadfold.Segment{Stage: tt.stage, Role: tt.role, Exited: true, Verdict: tt.verdict, Credits: 18}
			line := ansi.Strip(foldedReceiptLine(m0Styles(), seg, nil, 1, 0, 80))
			hasCheck := strings.Contains(line, "✓")
			hasCross := strings.Contains(line, "✗")
			switch tt.want {
			case "check":
				if !hasCheck {
					t.Errorf("receipt %q: wanted a pass check, got none", line)
				}
			case "cross":
				if !hasCross {
					t.Errorf("receipt %q: wanted a fail cross, got none", line)
				}
			case "neutral":
				if hasCheck || hasCross {
					t.Errorf("receipt %q: wanted the neutral marker, got a resolved one", line)
				}
			}
		})
	}
}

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
	m.sel = 5 // FD-039, done — no open decision, so ↑ is the inventory's door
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

// TestFocusThreadInputGrantedForDrivenAbroad: FD-024 — a session another
// gummi process drives gets the composer's keyboard focus too now, since
// every line it accepts goes straight to that session's consult session
// rather than through anything that would touch the other process's
// lock.
func TestFocusThreadInputGrantedForDrivenAbroad(t *testing.T) {
	m := attachedWorkspace(t, 120, 34)
	m.rows[m.sel].DrivenAbroad = true
	m.rows[m.sel].Foreign = state.ForeignDrive{PID: 99}
	m = press(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if !m.threadInput.Focused() {
		t.Fatal("enter did not focus the input on a session driven by another process")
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

	// a session that ran the whole road and bounced back out of verify, so
	// the folded history holds three receipts with three different roles
	// — the oldest ("plan · architect") is nameable on its own, which is
	// what the scroll tests below assert against.
	roles := []struct {
		stage domain.Stage
		role  string
	}{
		{domain.StagePlan, "architect"},
		{domain.StageImplement, "implementer"},
		{domain.StageVerify, "reviewer"},
	}
	var evs []state.SessionEvent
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
	if strings.Contains(out, "plan · architect") {
		t.Error("the oldest folded receipt is still on screen — the body was not anchored to its end")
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
	if !strings.Contains(up, "plan · architect") {
		t.Error("paging up never reached the oldest receipt")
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

// TestStageEventLineClosedVocabulary is P1: before this fix,
// stageEventLine's default branch — the fallback for a kind it does not
// recognize — caught both park and decision_open, because neither had a
// case of its own, and printed the literal words "park" and
// "decision_open" as lines in a session's conversation. Store.Events
// returns every kind ever recorded (its own doc comment,
// state/sessionevents.go), so any session whose log held either row rendered
// its bare kind word to a person reading the thread.
//
// This guards the fix and the vocabulary both: every kind
// stageEventLine can actually be asked to render — every constant
// declared in state/sessionevents.go except EventStageEnter/EventStageExit,
// which stageSegments consumes before stageEventLine ever sees them (see
// TestStageSegmentsConsumesEnterExit) — is exercised here with a
// representative payload, and none of them may render as its own bare
// kind word. The next kind added to sessionevents.go without a case here
// fails this test the same way park and decision_open did, instead of
// silently printing itself in production.
func TestStageEventLineClosedVocabulary(t *testing.T) {
	s := m0Styles()
	answered := map[string]bool{} // decision_open below is the unanswered case
	cases := []struct {
		kind    string
		payload string
	}{
		{state.EventMessage, `{"author":"user","content":"hello"}`},
		{state.EventTool, `{"label":"running tests"}`},
		{state.EventGate, `{"from":"spec","to":"plan","actor":"user"}`},
		{state.EventAsk, `{"question":"Persist where?","answer":"per-device","actor":"user"}`},
		// EventAutopilot with Event == "" is appendAutopilotEvent's shape
		// (state/sessionevents.go): every SetGateApproval mode change writes
		// one of these, from both the TUI and the headless driver, so
		// real session logs already carry rows exactly this shape — this is
		// a third instance of the bug this test guards, not a
		// hypothetical one.
		{state.EventAutopilot, `{"mode":"full"}`},
		{state.EventPark, `{"reason":"needs-you","detail":"the run failed twice"}`},
		{state.EventDecisionOpen, `{"id":"d1","kind":"gate","question":"advance to plan?"}`},
	}
	for _, c := range cases {
		t.Run(c.kind, func(t *testing.T) {
			ev := state.SessionEvent{Kind: c.kind, Payload: c.payload}
			got := ansi.Strip(stageEventLine(s, ev, 80, "", answered))
			if got == c.kind {
				t.Errorf("stageEventLine(%s) rendered its own bare kind word %q; give it a case", c.kind, got)
			}
		})
	}
}

// TestStageSegmentsConsumesEnterExit documents why EventStageEnter and
// EventStageExit are excluded from TestStageEventLineClosedVocabulary
// above rather than exercised there like every other kind:
// stageSegments consumes both itself, opening and closing a segment on
// them, and only forwards every other kind of event into that segment's
// own events slice (its own switch, thread.go). stageEventLine's default
// branch therefore can never actually be handed either kind in real use
// — there is no line it renders for them to get wrong — and what a
// stage_enter/stage_exit pair said is carried by the segment's own
// fields (boundaryRule, foldedReceiptLine), not by a line stageEventLine
// produces.
func TestStageSegmentsConsumesEnterExit(t *testing.T) {
	events := []state.SessionEvent{
		{Kind: state.EventStageEnter, Stage: domain.StagePlan, Payload: `{"role":"architect"}`},
		{Kind: state.EventMessage, Stage: domain.StagePlan, Payload: `{"author":"user","content":"hi"}`},
		{Kind: state.EventStageExit, Stage: domain.StagePlan, Payload: `{"verdict":"ok"}`},
	}
	segs := threadfold.Segments(events)
	if len(segs) != 1 {
		t.Fatalf("threadfold.Segments() = %d segments, want 1", len(segs))
	}
	if len(segs[0].Events) != 1 || segs[0].Events[0].Kind != state.EventMessage {
		t.Fatalf("segment events = %v, want exactly the one message", segs[0].Events)
	}
	for _, ev := range segs[0].Events {
		if ev.Kind == state.EventStageEnter || ev.Kind == state.EventStageExit {
			t.Errorf("segment retained a %s event; stageSegments should have consumed it", ev.Kind)
		}
	}
}

// TestParkEventLine is P1's fix for EventPark: the line must carry the
// sentence the user was actually shown (ParkPayload.Detail), kept
// verbatim, not the bare word "park" the old default branch produced.
// Only an old row written before ParkPayload carried Detail at all — an
// empty string here — falls back to a sentence derived from Reason.
func TestParkEventLine(t *testing.T) {
	s := m0Styles()
	answered := map[string]bool{}
	cases := []struct {
		name    string
		payload string
		want    string
	}{
		{
			"detail kept verbatim",
			`{"reason":"needs-you","detail":"verify failed twice in a row"}`,
			"parked — verify failed twice in a row",
		},
		{
			"quit, no detail",
			`{"reason":"quit"}`,
			"parked — the workspace quit",
		},
		{
			"gave up, no detail",
			`{"reason":"gave-up"}`,
			"parked — it gave up",
		},
		{
			"needs you, no detail",
			`{"reason":"needs-you"}`,
			"parked — it needs you",
		},
		{
			"unrecognized reason, no detail, reads as needs-you",
			`{"reason":"something-new-later"}`,
			"parked — it needs you",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ev := state.SessionEvent{Kind: state.EventPark, Payload: c.payload}
			got := ansi.Strip(stageEventLine(s, ev, 80, "", answered))
			if !strings.Contains(got, c.want) {
				t.Errorf("park line = %q, want to contain %q", got, c.want)
			}
		})
	}
}

// TestAutopilotEventLine is P1's fix for EventAutopilot. Store.
// SetGateApproval (internal/state/store.go) writes one of these, with
// AutopilotPayload.Event left "", on every gate-approval mode change
// from either the TUI or the headless driver (appendAutopilotEvent,
// state/sessionevents.go), so real session logs already carry this row —
// before this fix, stageEventLine's default branch rendered it as the
// bare word "autopilot", the same bug this whole task is about, just a
// third instance of it. A row with Event set to a took-over/handed-back
// boundary is a different fact — a stretch of unattended driving, not a
// single mode change — and gets its own rendering from a later phase;
// for now it renders as nothing, same as the closed-vocabulary case.
func TestAutopilotEventLine(t *testing.T) {
	s := m0Styles()
	answered := map[string]bool{}
	t.Run("plain mode change", func(t *testing.T) {
		ev := state.SessionEvent{Kind: state.EventAutopilot, Payload: `{"mode":"autopilot"}`}
		got := ansi.Strip(stageEventLine(s, ev, 80, "", answered))
		if !strings.Contains(got, "autopilot set to on") {
			t.Errorf("autopilot line = %q, want to contain %q", got, "autopilot set to on")
		}
	})
	t.Run("a retired spelling in the log still reads correctly", func(t *testing.T) {
		// the event log is history: rows written before three modes
		// collapsed to two carry "full"/"gates"/"caller", and rendering
		// "full" as "off" would invert what actually happened.
		for payload, want := range map[string]string{
			`{"mode":"full"}`:   "autopilot set to on",
			`{"mode":"gates"}`:  "autopilot set to off",
			`{"mode":"caller"}`: "autopilot set to off",
		} {
			ev := state.SessionEvent{Kind: state.EventAutopilot, Payload: payload}
			got := ansi.Strip(stageEventLine(s, ev, 80, "", answered))
			if !strings.Contains(got, want) {
				t.Errorf("%s rendered %q, want %q", payload, got, want)
			}
		}
	})
	t.Run("took-over boundary is drawn as a rule, not a line", func(t *testing.T) {
		ev := state.SessionEvent{
			Kind:    state.EventAutopilot,
			Payload: `{"event":"took-over","reason":"idle","mode":"full"}`,
		}
		if got := stageEventLine(s, ev, 80, "", answered); got != "" {
			t.Errorf("took-over boundary rendered %q, want empty (later phase's job)", got)
		}
	})
	t.Run("handed-back boundary is drawn as a rule, not a line", func(t *testing.T) {
		ev := state.SessionEvent{
			Kind:    state.EventAutopilot,
			Payload: `{"event":"handed-back","mode":"full"}`,
		}
		if got := stageEventLine(s, ev, 80, "", answered); got != "" {
			t.Errorf("handed-back boundary rendered %q, want empty (later phase's job)", got)
		}
	})
}

// TestDecisionOpenEventLine is P1's fix for EventDecisionOpen, and the
// two DESIGN sections it has to satisfy at the same time. §6.3: once a
// decision is answered it collapses into that answer — the gate or ask
// row already rendered beside it — so the decision_open row that opened
// it renders nothing, or the same stop would say itself twice. §10.18:
// nothing may block a session without leaving a row, so a decision that was
// opened and then superseded WITHOUT ever being answered (a later run
// raised a different decision before a human reached this one) must
// still leave a visible trace, because the pinned open-decision control
// only ever shows the current decision — an unanswered, superseded one
// has nowhere else in the session's history to appear.
func TestDecisionOpenEventLine(t *testing.T) {
	s := m0Styles()
	open := state.SessionEvent{
		Kind:    state.EventDecisionOpen,
		Payload: `{"id":"d1","kind":"gate","question":"advance to plan?"}`,
	}
	t.Run("answered collapses into its answer's row, not its own", func(t *testing.T) {
		answered := map[string]bool{"d1": true}
		if got := stageEventLine(s, open, 80, "", answered); got != "" {
			t.Errorf("answered decision_open rendered %q, want empty", got)
		}
	})
	t.Run("unanswered leaves a trace", func(t *testing.T) {
		answered := map[string]bool{} // d1 never answered
		got := ansi.Strip(stageEventLine(s, open, 80, "", answered))
		for _, want := range []string{"advance to plan?", "unanswered", "superseded"} {
			if !strings.Contains(got, want) {
				t.Errorf("unanswered decision_open line %q missing %q", got, want)
			}
		}
	})
}

// TestAnsweredDecisions checks the id set threadRender builds once per
// render and hands down to stageEventLine's decision_open case: every
// GatePayload.ID and AskPayload.ID appearing anywhere in a session's event
// log, per the correlation EventDecisionOpen's own doc comment describes
// (state/sessionevents.go) — and nothing else, so a decision that opened
// but whose id never shows up on a later gate/ask stays unanswered.
func TestAnsweredDecisions(t *testing.T) {
	events := []state.SessionEvent{
		{Kind: state.EventDecisionOpen, Payload: `{"id":"d1","kind":"gate"}`},
		{Kind: state.EventGate, Payload: `{"from":"spec","to":"plan","actor":"user","id":"d1"}`},
		{Kind: state.EventDecisionOpen, Payload: `{"id":"d2","kind":"ask"}`},
		{Kind: state.EventAsk, Payload: `{"question":"q","answer":"a","actor":"user","id":"d2"}`},
		{Kind: state.EventDecisionOpen, Payload: `{"id":"d3","kind":"gate"}`}, // never answered
	}
	got := threadfold.AnsweredDecisions(events)
	if !got["d1"] || !got["d2"] {
		t.Errorf("threadfold.AnsweredDecisions() = %v, want d1 and d2 answered", got)
	}
	if got["d3"] {
		t.Error("threadfold.AnsweredDecisions() marked d3 answered, but nothing in the log ever answered it")
	}
}

// TestReceiptClaimsTheStagesUnaccountedSpend: a session that ended
// without a credits figure in its stage_exit payload printed a receipt
// line with no cost at all, while the masthead counted the money. On the
// lxd autopilot drive's case B that was the session's first plan session —
// 35.1 of the stage's 60.1 credits — and the page's rows summed to 208.6
// against a masthead of 339.4.
func TestReceiptClaimsTheStagesUnaccountedSpend(t *testing.T) {
	rollup := map[domain.Stage]float64{domain.StagePlan: 60.1}
	unclaimed := map[domain.Stage]float64{domain.StagePlan: 60.1 - 25}
	unknown := map[domain.Stage]int{domain.StagePlan: 1}

	bare := threadfold.Segment{Stage: domain.StagePlan, Role: "architect"} // no credits recorded
	known := threadfold.Segment{Stage: domain.StagePlan, Role: "architect", Credits: 25}

	line := ansi.Strip(foldedReceiptLine(m0Styles(), bare, rollup, 2,
		threadfold.Remainder(bare, unclaimed, unknown), 90))
	if !strings.Contains(line, "$0.35") {
		t.Errorf("the unclaimed remainder is still missing from the receipt: %q", line)
	}
	// the segment that knows its own cost is untouched
	line = ansi.Strip(foldedReceiptLine(m0Styles(), known, rollup, 2,
		threadfold.Remainder(known, unclaimed, unknown), 90))
	if !strings.Contains(line, "$0.25") {
		t.Errorf("a segment with its own figure lost it: %q", line)
	}

	// two segments with no figure: neither claims the remainder, because
	// there is no honest way to split it.
	unknown[domain.StagePlan] = 2
	line = ansi.Strip(foldedReceiptLine(m0Styles(), bare, rollup, 2,
		threadfold.Remainder(bare, unclaimed, unknown), 90))
	if strings.Contains(line, "$") {
		t.Errorf("a remainder was split across two segments that cannot be told apart: %q", line)
	}
}

// TestSessionlessSpendGetsItsOwnLine: check discovery and its baseline
// hold a feature rather than a Session, so they fold to no receipt and
// used to appear nowhere on the session page — while being the single
// largest thing most sessions buy (95 to 148 credits on the lxd autopilot
// drive, 14–25% of each session's total).
func TestSessionlessSpendGetsItsOwnLine(t *testing.T) {
	rows := []state.StageSpend{
		{Stage: domain.StageImplement, Role: "scribe", Credits: 94.9},
		{Stage: domain.StageImplement, Role: "implementer", Credits: 39.6},
		{Stage: domain.StageImplement, Role: "helper", Credits: 0.4},
		{Stage: domain.StageImplement, Role: "reviewer", Credits: 50.8},
	}
	segs := []threadfold.Segment{
		{Stage: domain.StageImplement, Role: "implementer", Credits: 39.6},
		{Stage: domain.StageImplement, Role: "reviewer", Credits: 50.8},
	}
	got := threadfold.SessionlessSpend(rows, segs)
	if len(got[domain.StageImplement]) != 2 {
		t.Fatalf("sessionless rows = %+v, want the scribe and the helper", got)
	}
	var names []string
	for _, r := range got[domain.StageImplement] {
		names = append(names, ansi.Strip(sessionlessReceiptLine(m0Styles(), r, 90)))
	}
	joined := strings.Join(names, "\n")
	if !strings.Contains(joined, "checks · discovery and baseline") ||
		!strings.Contains(joined, "$0.95") {
		t.Errorf("check discovery is still unexplained on the page:\n%s", joined)
	}
	if !strings.Contains(joined, "backend's own side model") {
		t.Errorf("the backend's side-model spend has no line:\n%s", joined)
	}
	// a role that did run as a session keeps its own receipt and gets no
	// second line
	if strings.Contains(joined, "implementer") {
		t.Errorf("a role that ran as a session was given a duplicate line:\n%s", joined)
	}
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
