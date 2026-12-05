package ui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/exp/golden"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/state"
	"github.com/morphis/gummi/internal/ui/theme"
)

// fixedTime keeps goldens deterministic.
var fixedTime = time.Date(2026, 7, 3, 12, 0, 0, 0, time.UTC)

func row(num int, title string, stage domain.Stage, _ string, wt bool) sessionRow {
	id, _ := domain.NewID(domain.KindFeature, num)
	slug, _ := domain.Slugify(title)
	f := domain.Session{
		ID: id, Num: num, Title: title, Slug: slug, Stage: stage,
		CreatedAt: fixedTime, UpdatedAt: fixedTime,
	}
	return sessionRow{F: f}
}

// populatedShell builds a detached shell with a representative workspace.
func populatedShell(w, h int) *Shell {
	m := NewShell(theme.GummiDark(), "v0.1.0-test")
	m.now = func() time.Time { return fixedTime }
	m.rows = []sessionRow{
		row(51, "rate limits", domain.StageTodo, "thrifty", false),
		row(42, "dark mode", domain.StageImplement, "thrifty", true),
		row(47, "csv export", domain.StagePlan, "premium", false),
		row(49, "auth fix", domain.StagePlan, "thrifty", false),
		row(44, "search", domain.StageVerify, "local-heavy", true),
		row(39, "onboarding", domain.StageDone, "premium", false),
		row(46, "billing sync", domain.StageImplement, "thrifty", false),
	}
	m.rows[1].History = []state.TransitionRecord{
		{SessionID: "FD-042", From: domain.StageTodo, To: domain.StagePlan, Actor: "user", At: fixedTime},
		{SessionID: "FD-042", From: domain.StagePlan, To: domain.StagePlan, Actor: "user", At: fixedTime},
		{SessionID: "FD-042", From: domain.StagePlan, To: domain.StagePlan, Actor: "user", At: fixedTime},
		{SessionID: "FD-042", From: domain.StagePlan, To: domain.StageImplement, Actor: "user", At: fixedTime},
	}
	m.sel = 1
	model, _ := m.Update(tea.WindowSizeMsg{Width: w, Height: h})
	return model.(*Shell)
}

func TestWorkspaceView80(t *testing.T) {
	golden.RequireEqual(t, []byte(populatedShell(80, 24).View().Content))
}

func TestWorkspaceView120(t *testing.T) {
	golden.RequireEqual(t, []byte(populatedShell(120, 34).View().Content))
}

func TestWorkspaceGroupsAndOrder(t *testing.T) {
	m := populatedShell(120, 34)
	order := m.displayOrder()
	// grouped: todo(51), in-progress(42,47,49,46), review(44), done(39)
	want := []int{0, 1, 2, 3, 6, 4, 5}
	if len(order) != len(want) {
		t.Fatalf("order len = %d", len(order))
	}
	stages := []domain.SuperState{
		domain.SuperTodo, domain.SuperInProgress, domain.SuperInProgress,
		domain.SuperInProgress, domain.SuperInProgress, domain.SuperReviewVerify, domain.SuperDone,
	}
	for i, idx := range order {
		if got := m.rows[idx].F.Stage.SuperState(); got != stages[i] {
			t.Errorf("position %d: super-state %s, want %s", i, got, stages[i])
		}
	}
}

func TestWorkspaceNavigation(t *testing.T) {
	m := populatedShell(120, 34)
	m.sel = m.displayOrder()[0]
	m.moveSel(1)
	if m.rows[m.sel].F.ID != "FD-042" {
		t.Errorf("j from first should reach FD-042, got %s", m.rows[m.sel].F.ID)
	}
	m.moveSel(-1)
	m.moveSel(-1) // wraps to last
	if m.rows[m.sel].F.ID != "FD-039" {
		t.Errorf("wrap-around should reach FD-039, got %s", m.rows[m.sel].F.ID)
	}
	m.jumpSel(3) // third visible = FD-047
	if m.rows[m.sel].F.ID != "FD-047" {
		t.Errorf("jump 3 should reach FD-047, got %s", m.rows[m.sel].F.ID)
	}
	m.jumpSel(9) // out of range: no move
	if m.rows[m.sel].F.ID != "FD-047" {
		t.Errorf("jump past end moved selection to %s", m.rows[m.sel].F.ID)
	}
}

func TestThreadShowsSelected(t *testing.T) {
	m := populatedShell(120, 34)
	golden.RequireEqual(t, []byte(m.threadView(70, 30)))
}

func TestHelpOverlay(t *testing.T) {
	m := populatedShell(80, 24)
	m.Overlay.Push(m.helpOverlay())
	golden.RequireEqual(t, []byte(m.View().Content))
}

func TestConfirmOverlay(t *testing.T) {
	m := populatedShell(80, 24)
	m.Overlay.Push(&confirmDialog{
		id: "confirm-delete", question: "delete FD-042?",
		detail:    "dark mode — removes worktree, branch, and record",
		onConfirm: func() tea.Cmd { return nil },
	})
	golden.RequireEqual(t, []byte(m.View().Content))
}

// TestNeedsAttention: the workspace's lookup agrees with attnIcon's own
// per-kind glyph for every attention kind, and reports ok=false for a
// feature with no pending item.
func TestNeedsAttention(t *testing.T) {
	m := NewShell(theme.GummiDark(), "v0.1.0-test")
	cases := []attnKind{attnGate, attnFailure, attnQuestion, attnBudget}
	for _, kind := range cases {
		t.Run(string(kind), func(t *testing.T) {
			r := row(1, "gated session", domain.StageImplement, "", false)
			m.inbox.add(r.F.ID, kind, "needs a look")
			icon, ok := m.needsAttention(r)
			if !ok {
				t.Fatalf("needsAttention ok = false, want true for kind %s", kind)
			}
			if want := attnIcon(m.styles, kind); icon != want {
				t.Errorf("needsAttention icon = %q, want %q (attnIcon's own output)", icon, want)
			}
			m.inbox.remove(r.F.ID)
		})
	}
	t.Run("no item", func(t *testing.T) {
		r := row(2, "quiet session", domain.StageImplement, "", false)
		if _, ok := m.needsAttention(r); ok {
			t.Error("needsAttention ok = true for a feature with no pending item")
		}
	})
}

// TestCardLineAttentionOutranksBusy is the precedence rule's own repro: a
// session with a question waiting while another process still drives it
// mid-turn must show the needs-you icon, not the busy spinner/word — the
// user can act on the question, not on the turn.
func TestSessionLineAttentionOutranksBusy(t *testing.T) {
	m := NewShell(theme.GummiDark(), "v0.1.0-test")
	r := freeformRow(1, "asking session", true)
	r.DrivenAbroad, r.Foreign = true, state.ForeignDrive{Busy: true}
	m.inbox.add(r.F.ID, attnQuestion, "the agent asked a question")
	if !m.sessionBusy(r) {
		t.Fatal("setup: want cardBusy true (driven mid-turn)")
	}

	line := m.sessionLine(r, 1, false, true, 100)
	want := attnIcon(m.styles, attnQuestion)
	if !strings.Contains(line, want) {
		t.Errorf("session line = %q, want it to contain the attention icon %q", line, want)
	}
	if strings.Contains(line, "running") {
		t.Errorf("session line = %q, want no busy word once attention wins the loop slot", line)
	}
	if strings.Contains(line, m.spinner()) {
		t.Errorf("session line = %q, want no spinner frame once attention wins the loop slot", line)
	}
}

// TestCardLineForeignRows goldens the two foreign-driven session states this
// feature adds: a foreign-busy row (elsewhere badge + spinner + the
// fixed "running" word) and elsewhere-idle (elsewhere badge + a plain,
// still stage glyph — owned by another process but not currently
// moving). Pinning both keeps elsewhere-idle from later being mistaken
// for a missing or broken marker: it renders identically to a session that
// never spun, which is correct, but is a distinct case worth keeping a
// test on.
func TestSessionLineForeignRows(t *testing.T) {
	m := NewShell(theme.GummiDark(), "v0.1.0-test")
	busy := row(4, "foreign busy session", domain.StageImplement, "", false)
	busy.DrivenAbroad = true
	busy.Foreign = state.ForeignDrive{Busy: true}
	idle := row(5, "foreign idle session", domain.StageImplement, "", false)
	idle.DrivenAbroad = true
	idle.Foreign = state.ForeignDrive{Busy: false}

	busyLine := m.sessionLine(busy, 1, false, true, 80)
	if !strings.Contains(busyLine, "◉ elsewhere") {
		t.Errorf("foreign-busy session line missing the elsewhere badge: %q", busyLine)
	}
	if !strings.Contains(busyLine, "running") {
		t.Errorf("foreign-busy session line missing the running word: %q", busyLine)
	}
	if !strings.Contains(busyLine, m.spinner()) {
		t.Errorf("foreign-busy session line missing the spinner frame: %q", busyLine)
	}

	idleLine := m.sessionLine(idle, 2, false, true, 80)
	if !strings.Contains(idleLine, "◉ elsewhere") {
		t.Errorf("elsewhere-idle session line missing the elsewhere badge: %q", idleLine)
	}
	if !strings.Contains(idleLine, stageGlyph(idle.F.Stage)) {
		t.Errorf("elsewhere-idle session line dropped the still stage glyph: %q", idleLine)
	}
	if strings.Contains(idleLine, "running") {
		t.Errorf("elsewhere-idle session line must not show a busy word: %q", idleLine)
	}
	if strings.Contains(idleLine, m.spinner()) {
		t.Errorf("elsewhere-idle session line must not show a spinner: %q", idleLine)
	}

	golden.RequireEqual(t, []byte(m.sessionLine(busy, 1, false, true, 80)+"\n"+m.sessionLine(idle, 2, false, true, 80)))
}

func TestWorkspaceCostColumnGolden(t *testing.T) {
	m := populatedShell(120, 34)
	m.rows[1].F.Spend = domain.Spend{Credits: 12.4, InputTokens: 3200, OutputTokens: 1800} // FD-042
	m.rows[4].F.Spend = domain.Spend{OutputTokens: 45000}                                  // FD-044, BYOK tokens
	golden.RequireEqual(t, []byte(populatedShellView(m)))
}

func TestThreadSpendGolden(t *testing.T) {
	m := populatedShell(120, 34)
	m.sel = 1
	m.rows[1].F.Spend = domain.Spend{Credits: 12.4, InputTokens: 3200, OutputTokens: 1800}
	golden.RequireEqual(t, []byte(populatedShellView(m)))
}

// TestEstimatedSpendGolden covers the estimate labeling: a feature whose
// credits are token-derived (no provider-metered cost) shows "~" on the
// workspace tick, the spent/budget lines, and the stage breakdown, plus the
// one-line legend explaining the marker.
func TestEstimatedSpendGolden(t *testing.T) {
	m := populatedShell(120, 34)
	m.sel = 1
	m.rows[1].F.Spend = domain.Spend{Credits: 163.8, EstimatedCredits: 163.8, OutputTokens: 327539}
	m.rows[1].StageSpend = []state.StageSpend{
		{
			Stage: domain.StageImplement, Model: "claude-sonnet-4.6", Role: "implementer",
			Credits: 61.6, EstimatedCredits: 61.6, OutputTokens: 123219, UpdatedAt: time.Date(2026, 7, 9, 14, 0, 0, 0, time.UTC),
		},
		{
			Stage: domain.StageVerify, Model: "claude-sonnet-4.6", Role: "reviewer",
			Credits: 11.1, EstimatedCredits: 11.1, OutputTokens: 22266, UpdatedAt: time.Date(2026, 7, 10, 8, 0, 0, 0, time.UTC),
		},
	}
	golden.RequireEqual(t, []byte(populatedShellView(m)))
}

// TestMeteredSpendGolden is the settled sibling: every estimate has been
// reconciled to the provider's actual cost (adapters settle each turn),
// so no tilde appears and the legend says the figures are metered.
func TestMeteredSpendGolden(t *testing.T) {
	m := populatedShell(120, 34)
	m.sel = 1
	m.rows[1].F.Spend = domain.Spend{Credits: 163.8, OutputTokens: 327539}
	m.rows[1].StageSpend = []state.StageSpend{
		{
			Stage: domain.StageImplement, Model: "claude-sonnet-4.6", Role: "implementer",
			Credits: 61.6, OutputTokens: 123219, UpdatedAt: time.Date(2026, 7, 9, 14, 0, 0, 0, time.UTC),
		},
		{
			Stage: domain.StageVerify, Model: "claude-sonnet-4.6", Role: "reviewer",
			Credits: 11.1, OutputTokens: 22266, UpdatedAt: time.Date(2026, 7, 10, 8, 0, 0, 0, time.UTC),
		},
	}
	golden.RequireEqual(t, []byte(populatedShellView(m)))
}

func populatedShellView(m *Shell) string { return m.View().Content }

// bugRow builds a bug session parked at Todo with the given severity for
// cardLine tests.
func bugRow(num int, title string, sev domain.Severity) sessionRow {
	id, _ := domain.NewID(domain.KindBug, num)
	slug, _ := domain.Slugify(title)
	f := domain.Session{
		ID: id, Num: num, Kind: domain.KindBug, Title: title, Slug: slug,
		Stage: domain.StageTodo, Severity: sev, CreatedAt: fixedTime, UpdatedAt: fixedTime,
	}
	r := sessionRow{F: f}
	return r
}

// TestBoardCardLineSeverity golden-captures the severity badge rendering
// for each canonical level plus the unclassified (empty) case.
func TestWorkspaceSessionLineSeverity(t *testing.T) {
	m := NewShell(theme.GummiDark(), "v0.1.0-test")
	cases := []struct {
		name string
		sev  domain.Severity
	}{
		{"critical", domain.SeverityCritical},
		{"high", domain.SeverityHigh},
		{"medium", domain.SeverityMedium},
		{"low", domain.SeverityLow},
		{"empty", ""},
	}
	var b strings.Builder
	for _, c := range cases {
		b.WriteString(c.name + "\n")
		r := bugRow(1, c.name, c.sev)
		b.WriteString(m.sessionLine(r, 1, false, true, 80) + "\n\n")
	}
	golden.RequireEqual(t, []byte(b.String()))
}

// TestBoardBusyMarkersGolden golden-captures cardLine's busy rendering:
// the stage glyph is kept (never swapped for the spinner) and the busy
// word trails it in the loop slot. A live engine session is exercised as
// a plain assertion test (run_test.go's TestCardBusyStateSession) rather than here — an in-flight fake
// agent turn is inherently async and would make a byte-diffed golden
// flaky. This golden instead pins a deterministic busy source (a session
// another process drives mid-turn) beside an idle session.
func TestWorkspaceBusyMarkersGolden(t *testing.T) {
	m := NewShell(theme.GummiDark(), "v0.1.0-test")
	idle := freeformRow(1, "idle session", true)
	driven := freeformRow(2, "driven session", true)
	driven.DrivenAbroad, driven.Foreign = true, state.ForeignDrive{Busy: true}

	var b strings.Builder
	b.WriteString("idle\n" + m.sessionLine(idle, 1, false, true, 80) + "\n\n")
	b.WriteString("driven elsewhere, mid-turn\n" + m.sessionLine(driven, 2, false, true, 80) + "\n\n")
	golden.RequireEqual(t, []byte(b.String()))
}

// TestLongErrorNoticeUsesBand: a long error/remedy renders wrapped in the
// band above the status bar (not truncated to a one-line pill), and is
// omitted from the pill row so it isn't shown twice.
func TestLongErrorNoticeUsesBand(t *testing.T) {
	m := populatedShell(120, 34)
	remedy := "guarded mode denied the write — set permissions: allow-all in .gummi/config.yaml, or approve the request from the inbox, then re-run the stage"
	m.notice = noticeMsg{text: remedy, isErr: true}
	if !m.noticeInBand() {
		t.Fatal("a long error notice should render in the band")
	}
	band := m.noticeBand(90)
	if len(band) < 2 {
		t.Fatalf("band should wrap to multiple lines, got %d", len(band))
	}
	joined := stripANSI(strings.Join(band, " "))
	if !strings.Contains(joined, "allow-all in .gummi/config.yaml") {
		t.Errorf("band dropped the middle of the remedy:\n%s", joined)
	}
	// a short notice stays a pill, not the band
	m.notice = noticeMsg{text: "FD-001 queued"}
	if m.noticeInBand() {
		t.Error("a short notice should stay a status pill")
	}
}

// TestBG038ClearTransientNoticeScopesErrorToFeature: a routine status
// notice clears when the user opens another surface; an error notice
// stamped with the selected feature's id is kept while that feature stays
// selected, but has no standing once the selection moves elsewhere. Before
// the fix, clearTransientNotice exempted every error unconditionally, so an
// error raised about one session rode forward across every later view change,
// including onto an unrelated session's surface.
func TestBG038ClearTransientNoticeScopesErrorToSession(t *testing.T) {
	m := populatedShell(120, 34)
	m.notice = noticeMsg{text: "critiquing"}
	m.clearTransientNotice()
	if m.notice.text != "" {
		t.Errorf("transient status not cleared: %q", m.notice.text)
	}
	selected := m.rows[m.sel].F.ID
	m.notice = noticeMsg{text: "merge failed", isErr: true, id: selected}
	m.clearTransientNotice()
	if m.notice.text == "" {
		t.Error("an error notice about the selected feature must survive a view change on that feature")
	}
	m.sel = 0
	if m.rows[m.sel].F.ID == selected {
		t.Fatalf("test fixture assumption broken: row 0 is still %s", selected)
	}
	m.clearTransientNotice()
	if m.notice.text != "" {
		t.Errorf("error notice about %s must not survive moving selection to %s, got %q", selected, m.rows[0].F.ID, m.notice.text)
	}
}

// TestBoardOpensAtTheTopOfTheList: the cursor starts on the first session in
// the order the workspace paints, not on m.rows[0]. Those are different rows
// and were never meant to be the same one — rows arrive ORDER BY num, so
// row zero is the oldest session, and on any workspace with history the oldest
// session is finished. The workspace opened parked on done work.
func TestWorkspaceOpensAtTheTopOfTheList(t *testing.T) {
	m := populatedShell(120, 34)
	// arrange the fixture the way a real workspace ages: the lowest-numbered
	// session is long done, and it is the one the store returns first.
	m.rows = []sessionRow{
		row(1, "the first thing we ever shipped", domain.StageDone, "thrifty", false),
		row(7, "dark mode", domain.StageImplement, "thrifty", true),
		row(9, "rate limits", domain.StageTodo, "thrifty", false),
	}
	m.selectFirstDisplayed()

	got := m.rows[m.sel].F
	if got.Stage == domain.StageDone {
		t.Fatalf("the workspace opened on a done session (%s)", got.ID)
	}
	// todo leads the display order, so that is where the cursor belongs
	if got.Stage != domain.StageTodo {
		t.Errorf("opened on %s at %s, want the first session in display order (todo)", got.ID, got.Stage)
	}
}

// TestSelectionSurvivesAReload: the cursor is kept on its session by id. It
// used to be an index clamped to the new length, so a reload that added
// or removed a row sliding underneath it moved the cursor onto a
// different session with no keypress — while the user was reading it.
func TestSelectionSurvivesAReload(t *testing.T) {
	m := populatedShell(120, 34)
	m.rows = []sessionRow{
		row(7, "dark mode", domain.StageImplement, "thrifty", true),
		row(9, "rate limits", domain.StageTodo, "thrifty", false),
	}
	m.selectFirstDisplayed()
	watching := m.rows[m.sel].F.ID

	// a session lands ahead of it in the store's order, as a fresh one does
	was := m.selectedID()
	m.rows = []sessionRow{
		row(2, "brand new", domain.StageTodo, "thrifty", false),
		row(7, "dark mode", domain.StageImplement, "thrifty", true),
		row(9, "rate limits", domain.StageTodo, "thrifty", false),
	}
	m.restoreSel(was)

	if got := m.rows[m.sel].F.ID; got != watching {
		t.Errorf("the reload moved the cursor from %s to %s", watching, got)
	}

	// and when the session really is gone, it falls to the top of the list
	was = m.selectedID()
	m.rows = []sessionRow{row(2, "brand new", domain.StageTodo, "thrifty", false)}
	m.restoreSel(was)
	if m.sel != 0 || m.rows[m.sel].F.ID != "FD-002" {
		t.Errorf("a deleted selection did not fall to the top: sel=%d", m.sel)
	}
}

// TestCardLineNarrowWidthGolden locks in BG-037's shed order: as the row
// runs out of room, cost goes first, then the worktree mark. The title
// gives up columns before any badge does.
func TestSessionLineNarrowWidthGolden(t *testing.T) {
	m := NewShell(theme.GummiDark(), "v0.1.0-test")
	r := row(3, "Warn when a profile is applied across projects", domain.StageImplement, "thrifty", true)
	r.F.Spend.Credits = 1.23

	var b strings.Builder
	for _, w := range []int{62, 50, 40} {
		b.WriteString(m.sessionLine(r, 3, false, true, w) + "\n")
	}
	golden.RequireEqual(t, []byte(b.String()))
}
