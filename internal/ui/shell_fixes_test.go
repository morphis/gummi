package ui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/state"
	"github.com/morphis/gummi/internal/ui/overlay"
	"github.com/morphis/gummi/internal/ui/statusbar"
	"github.com/morphis/gummi/internal/ui/theme"
)

func TestMouseReleaseAfterDragInvalidatesCachedView(t *testing.T) {
	m := populatedShell(120, 34)
	m.openSession()
	// Prime cachedView.
	_ = m.View()
	m.viewReusable = false
	m.tsel.active = true
	m.tsel.moved = true

	m.Update(tea.MouseReleaseMsg{Button: tea.MouseLeft, X: 40, Y: 10})
	if m.viewReusable {
		t.Fatalf("MouseReleaseMsg after active drag selection must not reuse cachedView")
	}
}

func TestNoticeBandPaintsGapAndNeverOverwritesHeader(t *testing.T) {
	m := populatedShell(80, 24)
	m.openSession()

	// Build a tall notice that exceeds main pane height.
	lines := make([]string, 40)
	for i := range lines {
		lines[i] = "notice line overflowing terminal height"
	}
	m.notice = noticeMsg{text: strings.Join(lines, "\n"), isErr: true}

	v := m.View()
	plain := ansi.Strip(v.Content)
	rows := strings.Split(plain, "\n")
	if len(rows) != 24 {
		t.Fatalf("got %d rows, want 24", len(rows))
	}
	// Row 0 must remain the header bar, not overwritten by notice lines.
	if strings.Contains(rows[0], "notice line") {
		t.Fatalf("tall notice overwrote header bar row 0: %q", rows[0])
	}

	// Short multi-line notice: verify the 1-row gap above the band uses BgPanel, not BgBase.
	m.notice = noticeMsg{text: "line one\nline two", isErr: true}
	v2 := m.View()
	canvas := uv.NewScreenBuffer(80, 24)
	uv.NewStyledString(v2.Content).Draw(&canvas, canvas.Bounds())
	l := m.computeLayout()
	band := m.noticeBand(max(l.Main.Dx()-4, 0))
	gapY := l.Status.Min.Y - len(band) - 1
	rp, gp, bp, _ := m.styles.Theme.BgPanel.RGBA()
	c := canvas.CellAt(l.Main.Min.X+2, gapY)
	if c == nil || c.Style.Bg == nil {
		t.Fatalf("gap row %d has nil Bg", gapY)
	}
	r, g, b, _ := c.Style.Bg.RGBA()
	if r != rp || g != gp || b != bp {
		t.Fatalf("gap row %d Bg=(%d,%d,%d), want BgPanel (%d,%d,%d)", gapY, r>>8, g>>8, b>>8, rp>>8, gp>>8, bp>>8)
	}
}

func TestHelpDialogFits80x24(t *testing.T) {
	s := theme.New(theme.GummiDark())
	rows := make([][2]string, 30)
	for i := range rows {
		rows[i] = [2]string{"alt+x", "do something helpful on this surface"}
	}
	d := &helpDialog{title: "keys · session", rows: rows}
	rendered := d.View(s, 80, 24)
	lines := strings.Split(rendered, "\n")
	if len(lines) > 24 {
		t.Fatalf("helpDialog.View height=%d exceeds 24", len(lines))
	}
}

func TestConfirmDialogWrapsWithin80Cols(t *testing.T) {
	s := theme.New(theme.GummiDark())
	d := &confirmDialog{
		id:       "confirm-long",
		question: strings.Repeat("really-long-question-segment ", 6),
		detail:   strings.Repeat("detailed explanation text here ", 6),
		option:   strings.Repeat("extra option text ", 4),
	}
	rendered := d.View(s, 80, 24)
	for i, l := range strings.Split(rendered, "\n") {
		if w := ansi.StringWidth(l); w > 80 {
			t.Fatalf("confirmDialog line %d width=%d exceeds 80: %q", i, w, ansi.Strip(l))
		}
	}
}

func TestRailFocusedFromDraftHighlightsSelectedRow(t *testing.T) {
	m := populatedShell(120, 34)
	m.OpenNewSession()
	m.railFocused = true
	m.sel = 0

	rail := ansi.Strip(m.railView(railWidth, 30))
	lines := strings.Split(rail, "\n")
	if len(lines) == 0 {
		t.Fatalf("empty rail")
	}
	if strings.Contains(lines[0], "▎") {
		t.Fatalf("'+ New session' should not carry active bar while railFocused: %q", lines[0])
	}
	if !strings.Contains(rail, "▎"+m.spinner()) && !strings.Contains(rail, "▎●") && !strings.Contains(rail, "▎✓") && !strings.Contains(rail, "▎○") {
		t.Fatalf("selected rail row should show active bar while railFocused:\n%s", rail)
	}
}

func TestResizeBelow100ClearsRailFocus(t *testing.T) {
	m := populatedShell(120, 34)
	m.openSession()
	m.railFocused = true
	m.blurThreadInput()

	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	if m.railFocused {
		t.Fatalf("railFocused should clear when resizing below 100 cols")
	}
	if !m.threadInput.Focused() {
		t.Fatalf("composer should refocus when rail disappears on resize")
	}
}

func TestConflictBusyRestoreOnlySameSessionAndNotDraft(t *testing.T) {
	m := populatedShell(120, 34)
	if len(m.rows) < 2 {
		t.Fatalf("need at least 2 rows")
	}
	m.sel = 0
	m.openSession()
	m.threadInput.Reset()
	otherID := m.rows[1].F.ID

	m.Update(noticeMsg{text: "busy", restore: "lost message", id: otherID})
	if m.threadInput.Value() != "" {
		t.Fatalf("restore leaked across sessions: got %q", m.threadInput.Value())
	}

	m.draftActive = true
	m.Update(noticeMsg{text: "busy", restore: "lost draft", id: m.rows[0].F.ID})
	if m.threadInput.Value() != "" {
		t.Fatalf("restore leaked into draft: got %q", m.threadInput.Value())
	}

	m.draftActive = false
	m.Update(noticeMsg{text: "busy", restore: "same session line", id: m.rows[0].F.ID})
	if m.threadInput.Value() != "same session line" {
		t.Fatalf("restore failed for matching session: got %q", m.threadInput.Value())
	}
}

func TestMoveSelFromHiddenTeamChildAndCounts(t *testing.T) {
	m := populatedShell(120, 34)
	m.inbox = newInbox(m.now)
	m.rows[0].TeamChild = true
	m.sel = 0

	counts := m.workspaceCounts()
	if strings.Contains(counts, "2 open") && len(m.rows) == 2 {
		t.Fatalf("workspaceCounts included hidden TeamChild: %q", counts)
	}

	order := m.displayOrder()
	if len(order) == 0 {
		t.Fatalf("expected visible rows")
	}
	m.moveSel(1)
	if m.sel != order[0] {
		t.Fatalf("moveSel(+1) from hidden TeamChild landed on %d, want order[0]=%d", m.sel, order[0])
	}

	m.sel = 0
	m.moveSel(-1)
	if m.sel != order[len(order)-1] {
		t.Fatalf("moveSel(-1) from hidden TeamChild landed on %d, want last=%d", m.sel, order[len(order)-1])
	}
}

func TestRailScrollUnpinsOnJumpAndPgUpDown(t *testing.T) {
	m := populatedShell(120, 34)
	m.railScrollPinned = true
	m.jumpSel(1)
	if m.railScrollPinned {
		t.Fatalf("jumpSel should unpin railScrollPinned")
	}
	m.railScrollPinned = true
	m.workspaceVerb("pgdown")
	if m.railScrollPinned {
		t.Fatalf("pgdown should unpin railScrollPinned")
	}
	m.railScrollPinned = true
	m.workspaceVerb("pgup")
	if m.railScrollPinned {
		t.Fatalf("pgup should unpin railScrollPinned")
	}
}

type testMouseDialog struct {
	called bool
}

func (*testMouseDialog) ID() string                                { return "test-mouse" }
func (*testMouseDialog) HandleKey(tea.KeyPressMsg) (bool, tea.Cmd) { return false, nil }
func (*testMouseDialog) View(*theme.Styles, int, int) string       { return "hi" }
func (d *testMouseDialog) HandleMouse(tea.MouseMsg, int, int) (bool, tea.Cmd) {
	d.called = true
	return false, nil
}

func TestOverlayClearsLastRectAndSkipsUnpositionedMouse(t *testing.T) {
	var st overlay.Stack
	d := &testMouseDialog{}
	st.Push(d)
	consumed, _ := st.HandleMouse(tea.MouseClickMsg{Button: tea.MouseLeft, X: 10, Y: 10})
	if !consumed {
		t.Fatalf("overlay should consume mouse when dialog open")
	}
	if d.called {
		t.Fatalf("HandleMouse must not receive raw screen coords when lastRect is empty")
	}
}

func TestStripRecommendedTagTrimmed(t *testing.T) {
	got, ok := stripRecommendedTag("  Use SQLite (Recommended)  ")
	if !ok || got != "Use SQLite" {
		t.Fatalf("got (%q, %v), want (%q, true)", got, ok, "Use SQLite")
	}
	got2, ok2 := stripRecommendedTag("  (Recommended) Use Postgres  ")
	if !ok2 || got2 != "Use Postgres" {
		t.Fatalf("got (%q, %v), want (%q, true)", got2, ok2, "Use Postgres")
	}
}

func TestSyncDecisionNoOptionsNeverNegativeCursor(t *testing.T) {
	m := populatedShell(120, 34)
	d := &threadDecision{key: "k1", kind: decisionAsk, ask: &engine.Ask{Question: "Any thoughts?"}}
	m.decisionAimed = true
	m.decisionAimBase = 0
	m.syncDecision(d)
	if m.decisionCursor < 0 {
		t.Fatalf("decisionCursor became negative: %d", m.decisionCursor)
	}
}

func TestNoOptionAskFooterMapAndShortTerminal(t *testing.T) {
	m := populatedShell(80, 24)
	m.openSession()
	r := m.rows[m.sel]
	d := &threadDecision{
		key:      "no-opt",
		kind:     decisionAsk,
		question: "What should we name the file?",
		ask:      &engine.Ask{Question: "What should we name the file?"},
	}
	m.decisionCursor = 0
	lines, rowMap := m.framedDecisionCard(m.styles, d, r, d.askOptions(), false, 70, 9, true)
	if len(lines) == 0 {
		t.Fatalf("expected framedDecisionCard for no-option ask on maxRows=9")
	}
	foundZero := false
	for _, idx := range rowMap {
		if idx == 0 {
			foundZero = true
			break
		}
	}
	if !foundZero {
		t.Fatalf("no-option ask footer should map to index 0, got rowMap=%v", rowMap)
	}
}

func TestRefreshInboxReconcilesFailureAndUpdatesChangedDecision(t *testing.T) {
	m := populatedShell(120, 34)
	id1 := m.rows[0].F.ID
	m.inbox = newInbox(m.now)
	m.inbox.add(id1, attnFailure, "old failure")
	m.refreshInboxFromDecisions(map[domain.SessionID][]state.OpenDecision{})
	if _, ok := m.inbox.get(id1); ok {
		t.Fatalf("stale attnFailure should be removed when absent from open decisions")
	}

	m.inbox.add(id1, attnQuestion, "old question")
	m.refreshInboxFromDecisions(map[domain.SessionID][]state.OpenDecision{
		id1: {{Kind: state.DecisionKindBudget, Question: "budget hit", At: time.Now()}},
	})
	it, ok := m.inbox.get(id1)
	if !ok || it.Kind != attnBudget || it.Text != "budget hit" {
		t.Fatalf("expected updated inbox item (budget, 'budget hit'), got %+v (ok=%v)", it, ok)
	}
}

func TestZellijHintsAndDraftBindings(t *testing.T) {
	m := populatedShell(120, 34)
	if m.modelKeyHint() != "alt+m" || m.budgetKeyHint() != "alt+b" {
		t.Fatalf("non-Zellij hints unexpected: model=%q budget=%q", m.modelKeyHint(), m.budgetKeyHint())
	}
	m.SetZellij(true)
	if m.modelKeyHint() != "f4" || m.budgetKeyHint() != "f5" {
		t.Fatalf("Zellij hints unexpected: model=%q budget=%q", m.modelKeyHint(), m.budgetKeyHint())
	}
	for _, b := range m.draftBindings() {
		if b.key == "g w" {
			t.Fatalf("unreachable 'g w' should be removed from draftBindings")
		}
	}
}

func TestStatusbarRequiresTwoSpaceGap(t *testing.T) {
	s := theme.New(theme.GummiDark())
	pills := []statusbar.Pill{{Text: "SESSIONS", Kind: statusbar.KindMode}, {Text: "1 open", Kind: statusbar.KindQuiet}}
	hints := []statusbar.Hint{{Key: "enter", Label: "send"}}
	// Compute tight width where +1 gap would fit but +2 forces shedding or exact 2-space gap.
	row := ansi.Strip(statusbar.Render(s, 32, pills, hints))
	if strings.Contains(row, "open enter") {
		t.Fatalf("statusbar left pills and right hints merged with only 1 space: %q", row)
	}
}
