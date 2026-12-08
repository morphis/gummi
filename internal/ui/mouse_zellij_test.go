package ui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/state"
	"github.com/morphis/gummi/internal/ui/theme"
)

func TestViewEnablesMouseModeUnlessDisabledOrHeadless(t *testing.T) {
	m := NewShell(theme.GummiDark(), "v0-test")
	m.width, m.height = 120, 32

	if v := m.View(); v.MouseMode != tea.MouseModeCellMotion {
		t.Fatalf("default MouseMode = %v, want MouseModeCellMotion", v.MouseMode)
	}

	m.SetMouse(false)
	if v := m.View(); v.MouseMode != tea.MouseModeNone {
		t.Fatalf("disabled MouseMode = %v, want MouseModeNone", v.MouseMode)
	}

	m.SetMouse(true)
	m.headless = true
	if v := m.View(); v.MouseMode != tea.MouseModeNone {
		t.Fatalf("headless MouseMode = %v, want MouseModeNone", v.MouseMode)
	}
}

func TestMouseRailClickOpensSessionAndNewSession(t *testing.T) {
	m := populatedShell(120, 34)
	m.OpenNewSession()
	_ = m.View() // populate hits

	// Find a recorded session row hit in the rail and click its center.
	var sessHit hitRegion
	for _, hr := range m.hits.regions {
		if hr.kind == hitSessionRow {
			sessHit = hr
			break
		}
	}
	if sessHit.rect.Empty() {
		t.Fatal("expected at least one hitSessionRow recorded in rail")
	}

	cx := sessHit.rect.Min.X + sessHit.rect.Dx()/2
	cy := sessHit.rect.Min.Y
	_, _ = m.Update(tea.MouseClickMsg(tea.Mouse{X: cx, Y: cy, Button: tea.MouseLeft}))
	if m.draftActive || !m.sessionOpen || m.sel != sessHit.index {
		t.Fatalf("after clicking rail row %d: draft=%v open=%v sel=%d", sessHit.index, m.draftActive, m.sessionOpen, m.sel)
	}

	// Re-render and click "+ New session" at top of rail.
	_ = m.View()
	var newHit hitRegion
	for _, hr := range m.hits.regions {
		if hr.kind == hitNewSession {
			newHit = hr
			break
		}
	}
	if newHit.rect.Empty() {
		t.Fatal("expected hitNewSession recorded in rail")
	}
	_, _ = m.Update(tea.MouseClickMsg(tea.Mouse{X: newHit.rect.Min.X + 2, Y: newHit.rect.Min.Y, Button: tea.MouseLeft}))
	if !m.draftActive {
		t.Fatal("clicking + New session did not enter draft mode")
	}
}

func TestMouseWheelScrollsThread(t *testing.T) {
	m := populatedShell(120, 24)
	m.sessionOpen = true
	m.draftActive = false
	m.sel = 0
	// Seed enough events to overflow the viewport.
	at := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	evs := []state.SessionEvent{{
		Stage: domain.StageImplement, Kind: state.EventStageEnter, At: at, Payload: `{"role":"implementer","model":"m"}`,
	}}
	for i := range 60 {
		evs = append(evs, state.SessionEvent{
			Stage: domain.StageImplement, Kind: state.EventTool, Status: state.StatusOK, At: at,
			Payload: fmt.Sprintf(`{"label":"filler-%d"}`, i),
		})
	}
	m.sessionEvents[m.rows[0].F.ID] = evs
	_ = m.View()

	l := m.computeLayout()
	mx := l.Main.Min.X + l.Main.Dx()/2
	my := l.Main.Min.Y + l.Main.Dy()/2

	_, _ = m.Update(tea.MouseWheelMsg(tea.Mouse{X: mx, Y: my, Button: tea.MouseWheelUp}))
	if m.threadScroll <= 0 {
		t.Fatalf("threadScroll after wheel up = %d, want > 0", m.threadScroll)
	}
	before := m.threadScroll
	_, _ = m.Update(tea.MouseWheelMsg(tea.Mouse{X: mx, Y: my, Button: tea.MouseWheelDown}))
	if m.threadScroll >= before {
		t.Fatalf("threadScroll after wheel down = %d, want < %d", m.threadScroll, before)
	}
}

func TestMouseOverlayClickOutsideDismissesAndWheelMovesCursor(t *testing.T) {
	m := populatedShell(120, 34)
	m.openPalette("")
	_ = m.View() // records overlay lastRect and palette rowItems

	pal, ok := m.Overlay.Top().(*paletteDialog)
	if !ok {
		t.Fatal("palette not on top of overlay stack")
	}
	if pal.cursor != 0 {
		t.Fatalf("initial palette cursor = %d, want 0", pal.cursor)
	}

	// Wheel down inside palette moves cursor.
	_, _ = m.Update(tea.MouseWheelMsg(tea.Mouse{X: 60, Y: 15, Button: tea.MouseWheelDown}))
	if pal.cursor != 1 {
		t.Fatalf("palette cursor after wheel down = %d, want 1", pal.cursor)
	}

	// Left click outside overlay frame (top-left corner) dismisses it.
	_, _ = m.Update(tea.MouseClickMsg(tea.Mouse{X: 0, Y: 0, Button: tea.MouseLeft}))
	if m.Overlay.HasDialogs() {
		t.Fatal("clicking outside overlay did not dismiss palette")
	}
}

func TestZellijSafeKeybindingsAndAdaptiveHints(t *testing.T) {
	m := populatedShell(120, 34)
	m.SetZellij(true)
	m.sessionOpen = true
	m.draftActive = false
	m.sel = 0
	m.focusThreadInput()

	// ctrl+] toggles Focus Mode (replaces Zellij-colliding alt+[).
	_, _ = m.Update(tea.KeyPressMsg{Code: ']', Mod: tea.ModCtrl})
	if !m.focusMode {
		t.Fatal("ctrl+] did not enable focusMode")
	}
	// f2 toggles Focus Mode back off.
	_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyF2})
	if m.focusMode {
		t.Fatal("f2 did not disable focusMode")
	}

	// ctrl+e toggles tool outputs (replaces Zellij-colliding alt+o).
	_, _ = m.Update(tea.KeyPressMsg{Code: 'e', Mod: tea.ModCtrl})
	if !m.threadOutputs {
		t.Fatal("ctrl+e did not enable threadOutputs")
	}
	// f3 toggles tool outputs back off.
	_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyF3})
	if m.threadOutputs {
		t.Fatal("f3 did not disable threadOutputs")
	}

	// ctrl+down / ctrl+up step between sessions while composing.
	if len(m.rows) >= 2 {
		startSel := m.sel
		_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyDown, Mod: tea.ModCtrl})
		if m.sel == startSel {
			t.Fatal("ctrl+down did not step to next session")
		}
		_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyUp, Mod: tea.ModCtrl})
		if m.sel != startSel {
			t.Fatalf("ctrl+up returned to sel=%d, want %d", m.sel, startSel)
		}
	}

	// f1 opens help and shows the Zellij & Mouse sections.
	_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyF1})
	help, ok := m.Overlay.Top().(*helpDialog)
	if !ok {
		t.Fatal("f1 did not open help dialog")
	}
	var joined strings.Builder
	for _, row := range help.rows {
		joined.WriteString(row[0] + " " + row[1] + "\n")
	}
	txt := joined.String()
	for _, want := range []string{"— MOUSE —", "— ZELLIJ —", "ctrl+]/f2", "ctrl+e/f3"} {
		if !strings.Contains(txt, want) {
			t.Errorf("Zellij help missing %q", want)
		}
	}
	m.Overlay.Pop()

	// Rendered activity box shows ctrl+e instead of alt+o when Zellij mode is active.
	snap := engine.Snapshot{
		Transcript: []engine.Message{
			{Author: engine.AuthorUser, Content: "check"},
			{Author: engine.AuthorTool, Tool: "read", Detail: "main.go"},
		},
	}
	rendered := ansi.Strip(strings.Join(transcriptLinesOptKey(m.styles, snap, 100, false, m.now(), false, m.outputsKeyHint()), "\n"))
	if !strings.Contains(rendered, "ctrl+e") {
		t.Errorf("Zellij activity box = %q, want ctrl+e hint", rendered)
	}
	if strings.Contains(rendered, "alt+o") {
		t.Errorf("Zellij activity box still advertised colliding alt+o: %q", rendered)
	}

	// ctrl+\ toggles focus between composer and rail.
	m.focusMode = false
	m.railFocused = false
	_, _ = m.Update(tea.KeyPressMsg{Code: '\\', Mod: tea.ModCtrl})
	if !m.railFocused {
		t.Fatal("ctrl+\\ did not move focus to rail")
	}
	_, _ = m.Update(tea.KeyPressMsg{Code: '\\', Mod: tea.ModCtrl})
	if m.railFocused {
		t.Fatal("second ctrl+\\ did not return focus to composer")
	}

	// Top bar shows ctrl+] when focusMode is active in Zellij mode.
	m.focusMode = true
	bar := ansi.Strip(m.headerBarView(120))
	if !strings.Contains(bar, "ctrl+] rail hidden") {
		t.Errorf("Zellij top bar = %q, want ctrl+] rail hidden", bar)
	}
}

func TestMouseStarterClickAndActivityToggle(t *testing.T) {
	m := NewShell(theme.GummiDark(), "v0-test")
	m.width, m.height = 120, 34
	m.rows = []sessionRow{{F: domain.Session{ID: "FF-001", Num: 1, Kind: domain.KindFreeform, Title: "Test", Stage: domain.StageOpen}}}
	m.OpenNewSession()
	_ = m.View()

	var starterHit hitRegion
	for _, hr := range m.hits.regions {
		if hr.kind == hitStarter && hr.index == 0 {
			starterHit = hr
			break
		}
	}
	if starterHit.rect.Empty() {
		t.Fatal("expected hitStarter(0) recorded on draft screen")
	}
	// Clicking starter without attached store sets "no workspace attached" notice,
	// proving the hit wired through submitDraft cleanly.
	_, _ = m.Update(tea.MouseClickMsg(tea.Mouse{X: starterHit.rect.Min.X + 4, Y: starterHit.rect.Min.Y, Button: tea.MouseLeft}))
	if !strings.Contains(m.notice.text, "no workspace attached") {
		t.Errorf("starter click notice = %q, want submitDraft invoked", m.notice.text)
	}
}
