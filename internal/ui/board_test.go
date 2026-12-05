package ui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/exp/golden"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/state"
	"github.com/morphis/gummi/internal/ui/theme"
)

// fixedTime keeps goldens deterministic.
var fixedTime = time.Date(2026, 7, 3, 12, 0, 0, 0, time.UTC)

func row(num int, title string, stage domain.Stage, _ string, wt bool) featureRow {
	id, _ := domain.NewFeatureID(num)
	slug, _ := domain.Slugify(title)
	f := domain.Feature{
		ID: id, Num: num, Title: title, Slug: slug, Stage: stage,
		CreatedAt: fixedTime, UpdatedAt: fixedTime,
	}
	return featureRow{F: f, HasWorktree: wt}
}

// populatedShell builds a detached shell with a representative board.
func populatedShell(w, h int) *Shell {
	m := NewShell(theme.GummiDark(), "v0.1.0-test")
	m.now = func() time.Time { return fixedTime }
	m.rows = []featureRow{
		row(51, "rate limits", domain.StageTodo, "thrifty", false),
		row(42, "dark mode", domain.StageImplement, "thrifty", true),
		row(47, "csv export", domain.StagePlan, "premium", false),
		row(49, "auth fix", domain.StagePlan, "thrifty", false),
		row(44, "search", domain.StageVerify, "local-heavy", true),
		row(39, "onboarding", domain.StageDone, "premium", false),
		row(46, "billing sync", domain.StageImplement, "thrifty", false),
	}
	m.rows[1].History = []state.TransitionRecord{
		{FeatureID: "FD-042", From: domain.StageTodo, To: domain.StagePlan, Actor: "user", At: fixedTime},
		{FeatureID: "FD-042", From: domain.StagePlan, To: domain.StagePlan, Actor: "user", At: fixedTime},
		{FeatureID: "FD-042", From: domain.StagePlan, To: domain.StagePlan, Actor: "user", At: fixedTime},
		{FeatureID: "FD-042", From: domain.StagePlan, To: domain.StageImplement, Actor: "user", At: fixedTime},
	}
	m.sel = 1
	model, _ := m.Update(tea.WindowSizeMsg{Width: w, Height: h})
	return model.(*Shell)
}

func TestBoardView80(t *testing.T) {
	golden.RequireEqual(t, []byte(populatedShell(80, 24).View().Content))
}

func TestBoardView120(t *testing.T) {
	golden.RequireEqual(t, []byte(populatedShell(120, 34).View().Content))
}

func TestBoardGroupsAndOrder(t *testing.T) {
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

func TestBoardNavigation(t *testing.T) {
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

// boardLine returns the rendered board line that carries id.
func boardLine(t *testing.T, content, id string) string {
	t.Helper()
	for _, line := range strings.Split(content, "\n") {
		if strings.Contains(line, id) {
			return line
		}
	}
	t.Fatalf("no board line carries %s:\n%s", id, content)
	return ""
}

// TestBoardRepoChip: on a board that spans repos, a card in a named repo
// carries a repo chip right after its id, and a default-repo card renders
// none (the default is implicit).
func TestBoardRepoChip(t *testing.T) {
	m := NewShell(theme.GummiDark(), "v0.1.0-test")
	m.now = func() time.Time { return fixedTime }
	named := row(51, "rate limits", domain.StageTodo, "thrifty", false)
	named.F.Repo = "lxd"
	def := row(52, "plain feature", domain.StageTodo, "thrifty", false)
	m.rows = []featureRow{named, def}
	model, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 10})
	m = model.(*Shell)
	content := ansi.Strip(m.View().Content)
	chipped := boardLine(t, content, "rate limits")
	if !strings.Contains(chipped, " lxd ") {
		t.Fatalf("a named-repo card should carry its repo chip:\n%s", chipped)
	}
	if strings.Index(chipped, " lxd ") > strings.Index(chipped, "rate limits") {
		t.Errorf("the repo chip should sit before the title, in its fixed column:\n%s", chipped)
	}
	plain := boardLine(t, content, "plain feature")
	if strings.Contains(plain, "lxd") {
		t.Errorf("a default-repo card should carry no repo chip:\n%s", plain)
	}
}

// TestBoardRepoChipSingleRepo: a board whose cards all share one repo (or
// all sit in the default) has nothing to tell apart, so it shows no chip.
func TestBoardRepoChipSingleRepo(t *testing.T) {
	m := NewShell(theme.GummiDark(), "v0.1.0-test")
	m.now = func() time.Time { return fixedTime }
	a := row(51, "rate limits", domain.StageTodo, "thrifty", false)
	a.F.Repo = "lxd"
	b := row(52, "retry budget", domain.StageTodo, "thrifty", false)
	b.F.Repo = "lxd"
	m.rows = []featureRow{a, b}
	model, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 10})
	m = model.(*Shell)
	if content := ansi.Strip(m.View().Content); strings.Contains(content, " lxd ") {
		t.Errorf("a board that spans one repo should show no repo chip:\n%s", content)
	}
}

// TestNeedsAttention: the board's lookup agrees with attnIcon's own
// per-kind glyph for every attention kind, and reports ok=false for a
// feature with no pending item.
func TestNeedsAttention(t *testing.T) {
	m := NewShell(theme.GummiDark(), "v0.1.0-test")
	cases := []attnKind{attnGate, attnFailure, attnQuestion, attnBudget}
	for _, kind := range cases {
		t.Run(string(kind), func(t *testing.T) {
			r := row(1, "gated card", domain.StageImplement, "", false)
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
		r := row(2, "quiet card", domain.StageImplement, "", false)
		if _, ok := m.needsAttention(r); ok {
			t.Error("needsAttention ok = true for a feature with no pending item")
		}
	})
}

// TestCardLineAttentionOutranksBusy is the precedence rule's own repro: a
// card with a question waiting while another process still drives it
// mid-turn must show the needs-you icon, not the busy spinner/word — the
// user can act on the question, not on the turn.
func TestCardLineAttentionOutranksBusy(t *testing.T) {
	m := NewShell(theme.GummiDark(), "v0.1.0-test")
	r := freeformRow(1, "asking card", true)
	r.DrivenAbroad, r.Foreign = true, state.ForeignDrive{Busy: true}
	m.inbox.add(r.F.ID, attnQuestion, "the agent asked a question")
	if !m.cardBusy(r) {
		t.Fatal("setup: want cardBusy true (driven mid-turn)")
	}

	line := m.cardLine(r, 1, false, true, 100)
	want := attnIcon(m.styles, attnQuestion)
	if !strings.Contains(line, want) {
		t.Errorf("card line = %q, want it to contain the attention icon %q", line, want)
	}
	if strings.Contains(line, "running") {
		t.Errorf("card line = %q, want no busy word once attention wins the loop slot", line)
	}
	if strings.Contains(line, m.spinner()) {
		t.Errorf("card line = %q, want no spinner frame once attention wins the loop slot", line)
	}
}

// TestCardLineForeignRows goldens the two foreign-driven card states this
// feature adds: a foreign-busy row (elsewhere badge + spinner + the
// fixed "running" word) and elsewhere-idle (elsewhere badge + a plain,
// still stage glyph — owned by another process but not currently
// moving). Pinning both keeps elsewhere-idle from later being mistaken
// for a missing or broken marker: it renders identically to a card that
// never spun, which is correct, but is a distinct case worth keeping a
// test on.
func TestCardLineForeignRows(t *testing.T) {
	m := NewShell(theme.GummiDark(), "v0.1.0-test")
	busy := row(4, "foreign busy card", domain.StageImplement, "", false)
	busy.DrivenAbroad = true
	busy.Foreign = state.ForeignDrive{Busy: true}
	idle := row(5, "foreign idle card", domain.StageImplement, "", false)
	idle.DrivenAbroad = true
	idle.Foreign = state.ForeignDrive{Busy: false}

	busyLine := m.cardLine(busy, 1, false, true, 80)
	if !strings.Contains(busyLine, "◉ elsewhere") {
		t.Errorf("foreign-busy card line missing the elsewhere badge: %q", busyLine)
	}
	if !strings.Contains(busyLine, "running") {
		t.Errorf("foreign-busy card line missing the running word: %q", busyLine)
	}
	if !strings.Contains(busyLine, m.spinner()) {
		t.Errorf("foreign-busy card line missing the spinner frame: %q", busyLine)
	}

	idleLine := m.cardLine(idle, 2, false, true, 80)
	if !strings.Contains(idleLine, "◉ elsewhere") {
		t.Errorf("elsewhere-idle card line missing the elsewhere badge: %q", idleLine)
	}
	if !strings.Contains(idleLine, stageGlyph(idle.F.Stage)) {
		t.Errorf("elsewhere-idle card line dropped the still stage glyph: %q", idleLine)
	}
	if strings.Contains(idleLine, "running") {
		t.Errorf("elsewhere-idle card line must not show a busy word: %q", idleLine)
	}
	if strings.Contains(idleLine, m.spinner()) {
		t.Errorf("elsewhere-idle card line must not show a spinner: %q", idleLine)
	}

	golden.RequireEqual(t, []byte(m.cardLine(busy, 1, false, true, 80)+"\n"+m.cardLine(idle, 2, false, true, 80)))
}

func TestBoardCostColumnGolden(t *testing.T) {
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
// board tick, the spent/budget lines, and the stage breakdown, plus the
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

// bugRow builds a bug card parked at Todo with the given severity for
// cardLine tests.
func bugRow(num int, title string, sev domain.Severity) featureRow {
	id, _ := domain.NewID(domain.KindBug, num)
	slug, _ := domain.Slugify(title)
	f := domain.Feature{
		ID: id, Num: num, Kind: domain.KindBug, Title: title, Slug: slug,
		Stage: domain.StageTodo, Severity: sev, CreatedAt: fixedTime, UpdatedAt: fixedTime,
	}
	r := featureRow{F: f}
	return r
}

// TestBoardCardLineSeverity golden-captures the severity badge rendering
// for each canonical level plus the unclassified (empty) case.
func TestBoardCardLineSeverity(t *testing.T) {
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
		b.WriteString(m.cardLine(r, 1, false, true, 80) + "\n\n")
	}
	golden.RequireEqual(t, []byte(b.String()))
}

// TestBoardBusyMarkersGolden golden-captures cardLine's busy rendering:
// the stage glyph is kept (never swapped for the spinner) and the busy
// word trails it in the loop slot. A live engine session is exercised as
// a plain assertion test (run_test.go's TestCardBusyStateSession) rather than here — an in-flight fake
// agent turn is inherently async and would make a byte-diffed golden
// flaky. This golden instead pins a deterministic busy source (a card
// another process drives mid-turn) beside an idle card.
func TestBoardBusyMarkersGolden(t *testing.T) {
	m := NewShell(theme.GummiDark(), "v0.1.0-test")
	idle := freeformRow(1, "idle card", true)
	driven := freeformRow(2, "driven card", true)
	driven.DrivenAbroad, driven.Foreign = true, state.ForeignDrive{Busy: true}

	var b strings.Builder
	b.WriteString("idle\n" + m.cardLine(idle, 1, false, true, 80) + "\n\n")
	b.WriteString("driven elsewhere, mid-turn\n" + m.cardLine(driven, 2, false, true, 80) + "\n\n")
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
// error raised about one card rode forward across every later view change,
// including onto an unrelated card's surface.
func TestBG038ClearTransientNoticeScopesErrorToFeature(t *testing.T) {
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

// TestBoardOpensAtTheTopOfTheList: the cursor starts on the first card in
// the order the board paints, not on m.rows[0]. Those are different rows
// and were never meant to be the same one — rows arrive ORDER BY num, so
// row zero is the oldest card, and on any board with history the oldest
// card is finished. The board opened parked on done work.
func TestBoardOpensAtTheTopOfTheList(t *testing.T) {
	m := populatedShell(120, 34)
	// arrange the fixture the way a real board ages: the lowest-numbered
	// card is long done, and it is the one the store returns first.
	m.rows = []featureRow{
		row(1, "the first thing we ever shipped", domain.StageDone, "thrifty", false),
		row(7, "dark mode", domain.StageImplement, "thrifty", true),
		row(9, "rate limits", domain.StageTodo, "thrifty", false),
	}
	m.selectFirstDisplayed()

	got := m.rows[m.sel].F
	if got.Stage == domain.StageDone {
		t.Fatalf("the board opened on a done card (%s)", got.ID)
	}
	// todo leads the display order, so that is where the cursor belongs
	if got.Stage != domain.StageTodo {
		t.Errorf("opened on %s at %s, want the first card in display order (todo)", got.ID, got.Stage)
	}
}

// TestSelectionSurvivesAReload: the cursor is kept on its card by id. It
// used to be an index clamped to the new length, so a reload that added
// or removed a row sliding underneath it moved the cursor onto a
// different card with no keypress — while the user was reading it.
func TestSelectionSurvivesAReload(t *testing.T) {
	m := populatedShell(120, 34)
	m.rows = []featureRow{
		row(7, "dark mode", domain.StageImplement, "thrifty", true),
		row(9, "rate limits", domain.StageTodo, "thrifty", false),
	}
	m.selectFirstDisplayed()
	watching := m.rows[m.sel].F.ID

	// a card lands ahead of it in the store's order, as a fresh one does
	was := m.selectedID()
	m.rows = []featureRow{
		row(2, "brand new", domain.StageTodo, "thrifty", false),
		row(7, "dark mode", domain.StageImplement, "thrifty", true),
		row(9, "rate limits", domain.StageTodo, "thrifty", false),
	}
	m.restoreSel(was)

	if got := m.rows[m.sel].F.ID; got != watching {
		t.Errorf("the reload moved the cursor from %s to %s", watching, got)
	}

	// and when the card really is gone, it falls to the top of the list
	was = m.selectedID()
	m.rows = []featureRow{row(2, "brand new", domain.StageTodo, "thrifty", false)}
	m.restoreSel(was)
	if m.sel != 0 || m.rows[m.sel].F.ID != "FD-002" {
		t.Errorf("a deleted selection did not fall to the top: sel=%d", m.sel)
	}
}

// TestCardLineNarrowWidthGolden locks in BG-037's shed order: as the row
// runs out of room, cost goes first, then the worktree mark. The title
// gives up columns before any badge does.
func TestCardLineNarrowWidthGolden(t *testing.T) {
	m := NewShell(theme.GummiDark(), "v0.1.0-test")
	r := row(3, "Warn when a profile is applied across projects", domain.StageImplement, "thrifty", true)
	r.F.Spend.Credits = 1.23

	var b strings.Builder
	for _, w := range []int{62, 50, 40} {
		b.WriteString(m.cardLine(r, 3, false, true, w) + "\n")
	}
	golden.RequireEqual(t, []byte(b.String()))
}
