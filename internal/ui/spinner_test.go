package ui

import (
	"strings"
	"testing"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/ui/theme"
)

// TestSpinnerGlyph proves spinnerGlyph(false) is pinned to the spinner's
// first frame regardless of m.frame, while spinnerGlyph(true) tracks the
// live, advancing frame.
func TestSpinnerGlyph(t *testing.T) {
	m := NewShell(theme.GummiDark(), "v0-test")

	if got := m.spinnerGlyph(false); got != spinnerFrames[0] {
		t.Errorf("spinnerGlyph(false) = %q, want %q", got, spinnerFrames[0])
	}
	if got := m.spinnerGlyph(true); got != m.spinner() {
		t.Errorf("spinnerGlyph(true) = %q, want %q", got, m.spinner())
	}

	m.frame = 3
	if got := m.spinnerGlyph(false); got != spinnerFrames[0] {
		t.Errorf("spinnerGlyph(false) = %q after frame advance, want constant %q", got, spinnerFrames[0])
	}
	if got := m.spinnerGlyph(true); got != m.spinner() {
		t.Errorf("spinnerGlyph(true) = %q, want %q to track m.spinner()", got, m.spinner())
	}
}

// TestSpinnerLifecycle drives the shared spinner clock through a full
// cycle: idle (no loop), activity appears (one loop starts, frames
// advance), activity ends (the next tick winds the loop down).
func TestSpinnerLifecycle(t *testing.T) {
	m := NewShell(theme.GummiDark(), "v0-test")

	// idle: an ordinary message must not start the clock
	_, cmd := m.Update(noticeMsg{text: "hi"})
	if m.spinning || cmd != nil {
		t.Fatal("spinner started with nothing animating")
	}

	// activity appears (a line on its way): the next update
	// starts exactly one tick loop
	m.turnSending = map[domain.SessionID]string{"FF-001": "hi"}
	_, cmd = m.Update(noticeMsg{text: "merging"})
	if !m.spinning || cmd == nil {
		t.Fatal("spinner did not start when activity appeared")
	}
	_, cmd = m.Update(noticeMsg{text: "again"})
	if cmd != nil {
		t.Fatal("a second tick loop was started while one is live")
	}

	// ticks advance the frame and keep the loop alive
	before := m.spinner()
	_, cmd = m.Update(spinnerTickMsg{})
	if cmd == nil {
		t.Fatal("tick did not reschedule while active")
	}
	if m.spinner() == before {
		t.Error("tick did not advance the frame")
	}

	// activity ends: the next tick stops the loop without advancing
	m.turnSending = nil
	frame := m.frame
	_, cmd = m.Update(spinnerTickMsg{})
	if m.spinning || cmd != nil {
		t.Fatal("tick loop kept running after activity stopped")
	}
	if m.frame != frame {
		t.Error("winding-down tick advanced the frame")
	}

	// activity returns: the clock restarts
	m.turnSending = map[domain.SessionID]string{"FF-001": "hi"}
	_, cmd = m.Update(noticeMsg{text: "back"})
	if !m.spinning || cmd == nil {
		t.Fatal("spinner did not restart on new activity")
	}
}

// TestSpinnerMotionOff proves the global motion switch stops the clock
// even while a real busy source is present: an otherwise-idle workspace must
// schedule no repeating wake-up when motion is disabled.
func TestSpinnerMotionOff(t *testing.T) {
	m := NewShell(theme.GummiDark(), "v0-test")
	m.SetMotion(false)
	m.turnSending = map[domain.SessionID]string{"FF-001": "hi"}

	_, cmd := m.Update(noticeMsg{text: "merging"})
	if m.spinning || cmd != nil {
		t.Fatal("spinner started with motion disabled")
	}
	if m.spinnerActive() {
		t.Fatal("spinnerActive true with motion disabled")
	}
}

// TestSpinnerAnimatesLocalBusySession verifies that a standalone TUI with a
// running local engine session keeps the spinner clock alive after
// turnSending clears — advancing the glyph rendered next to "Working…" —
// while a headless Shell (web bridge) never schedules ticks.
func TestSpinnerAnimatesLocalBusySession(t *testing.T) {
	ag := &agent.Fake{Responder: func(opts agent.SessionOpts, msg string) []agent.Event {
		return []agent.Event{
			{Kind: agent.EventMessage, Text: "Working on it."},
			{Kind: agent.EventToolCall, Tool: "edit theme.go"},
		}
	}}
	m, eng := sessionWorkspace(t, ag)
	waitForActivity(t, eng)
	m.turnSending = nil

	if !m.spinnerActive() {
		t.Fatal("spinnerActive false for a busy local session with turnSending cleared")
	}
	_, cmd := m.Update(noticeMsg{text: "tick-check"})
	if !m.spinning || cmd == nil {
		t.Fatal("spinner did not start for a busy local session")
	}

	snap := eng.Freeform(sessionID).Snapshot()
	before := m.liveWorkingLine(m.styles, m.rows[0], snap, 80)
	if !strings.Contains(before, "Working…") || !strings.Contains(before, spinnerFrames[0]) {
		t.Fatalf("initial Working line = %q, want %q and Working…", before, spinnerFrames[0])
	}

	_, cmd = m.Update(spinnerTickMsg{})
	if cmd == nil {
		t.Fatal("spinner tick did not reschedule while local session is busy")
	}
	after := m.liveWorkingLine(m.styles, m.rows[0], snap, 80)
	if after == before || !strings.Contains(after, spinnerFrames[1]) {
		t.Errorf("Working line after tick = %q, want frame advanced to %q", after, spinnerFrames[1])
	}

	// Headless bridge Shells never render a terminal spinner, so they stay quiet.
	m.headless = true
	if m.spinnerActive() {
		t.Fatal("spinnerActive true on a headless Shell")
	}
}
