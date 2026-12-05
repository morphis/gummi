package ui

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/notify"
)

// The transient notice is the reading surface's own channel: with a session
// page open, an engine-raised failure or budget stop about a *different*
// session must not overwrite it — that event already reaches the channels
// that own it (the inbox item, the bell/desktop hook, the workspace row's
// glyph, the session's own thread). These tests pin the drop on the open
// session, every carve-out that keeps a notice (no session page open, the
// event's own session, a notice not bound to a session), and the channels
// still firing on every suppressed event.

// twoSessionWorkspace is a chatWorkspace workspace with a second session (FD-002, in
// todo) beside the fixture's FD-001 (in plan), the bell's buffer
// attached, and the notice line zeroed so a test asserts exactly what its
// pumped event wrote. Tests pick which session's page is open from here.
func twoSessionWorkspace(t *testing.T) (*Shell, *bytes.Buffer) {
	t.Helper()
	m, _ := chatWorkspace(t, agent.NewFake("hi"))
	mkSession(t, m.store, 2, "Second session", domain.StageTodo)
	m = pump(t, m, m.loadRows)
	var buf bytes.Buffer
	m.SetNotifier(notify.New(notify.Bell, &buf))
	m.notice = noticeMsg{}
	return m, &buf
}

func TestCrossSessionOpen(t *testing.T) {
	m := populatedShell(120, 34) // the cursor sits on FF-042
	m.sessionOpen = true
	if !m.crossSessionOpen("FF-047") {
		t.Error("FF-042's page open: an event about FF-047 is cross-session, want true")
	}
	if m.crossSessionOpen("FF-042") {
		t.Error("FF-042's page open: an event about FF-042 is its own session's, want false")
	}
	m.sessionOpen = false
	if m.crossSessionOpen("FF-047") {
		t.Error("no session page open: the workspace tab keeps every notice, want false")
	}
	m.sessionOpen = true
	if m.crossSessionOpen("") {
		t.Error("empty id: a notice not bound to a session is never cross-session, want false")
	}
}

func TestCrossSessionFailureStaysOffTheOpenSession(t *testing.T) {
	t.Run("dropped on the open session, the channels still fire", func(t *testing.T) {
		m, buf := twoSessionWorkspace(t)
		selectRow(t, m, "FD-001")
		m.sessionOpen = true
		m = pump(t, m, m.handleEngineEvent(engine.Event{
			Kind: engine.EventError, Session: "FD-002",
			Err: errors.New("the implement session stopped: backend exited"),
		}))
		if m.notice.text != "" || m.notice.isErr {
			t.Errorf("notice = %q (err=%v), want none on a page reading FD-001", m.notice.text, m.notice.isErr)
		}
		if it, ok := m.inbox.get("FD-002"); !ok || it.Kind != attnFailure {
			t.Errorf("FD-002's inbox item = %+v (present %v), want the failure raised anyway", it, ok)
		}
		if buf.String() != "\a" {
			t.Errorf("bell fired %q, want one BEL", buf.String())
		}
	})
	t.Run("the open session's own inline rendering still suppresses", func(t *testing.T) {
		m, eng := sessionWorkspace(t, agent.NewFake("hi"))
		settleChat(t, eng)
		m.notice = noticeMsg{}
		m = pump(t, m, m.handleEngineEvent(engine.Event{
			Kind: engine.EventError, Session: sessionID, Err: errors.New("backend refused"),
		}))
		if m.notice.text != "" || m.notice.isErr {
			t.Errorf("notice = %q (err=%v), want none — the thread renders this failure inline", m.notice.text, m.notice.isErr)
		}
		if !hasAttn(m, attnFailure) {
			t.Error("no failure item raised beside the inline rendering")
		}
	})
}

func TestWorkspaceTabKeepsCrossSessionNotices(t *testing.T) {
	t.Run("failure", func(t *testing.T) {
		m, buf := twoSessionWorkspace(t)
		m = pump(t, m, m.handleEngineEvent(engine.Event{
			Kind: engine.EventError, Session: "FD-002",
			Err: errors.New("the implement session stopped: backend exited"),
		}))
		if !m.notice.isErr || !strings.Contains(m.notice.text, "backend exited") {
			t.Errorf("notice = %q (err=%v), want the failure written with no session page open", m.notice.text, m.notice.isErr)
		}
		if it, ok := m.inbox.get("FD-002"); !ok || it.Kind != attnFailure {
			t.Errorf("FD-002's inbox item = %+v (present %v), want the failure raised", it, ok)
		}
		if buf.String() != "\a" {
			t.Errorf("bell fired %q, want one BEL", buf.String())
		}
	})
	t.Run("budget stop", func(t *testing.T) {
		m, buf := twoSessionWorkspace(t)
		m = pump(t, m, m.handleEngineEvent(engine.Event{
			Kind: engine.EventExhausted, Session: "FD-002", Stage: domain.StagePlan, Committed: false,
		}))
		if !m.notice.isErr || !strings.Contains(m.notice.text, "budget exhausted") {
			t.Errorf("notice = %q (err=%v), want the budget stop written with no session page open", m.notice.text, m.notice.isErr)
		}
		if it, ok := m.inbox.get("FD-002"); !ok || it.Kind != attnBudget {
			t.Errorf("FD-002's inbox item = %+v (present %v), want the budget stop raised", it, ok)
		}
		if buf.String() != "\a" {
			t.Errorf("bell fired %q, want one BEL", buf.String())
		}
	})
}

func TestCrossSessionBudgetStaysOffTheOpenSession(t *testing.T) {
	setup := func(t *testing.T) (*Shell, *bytes.Buffer) {
		t.Helper()
		m, buf := twoSessionWorkspace(t)
		selectRow(t, m, "FD-001")
		m.sessionOpen = true
		return m, buf
	}
	t.Run("committed work", func(t *testing.T) {
		m, buf := setup(t)
		m = pump(t, m, m.handleEngineEvent(engine.Event{
			Kind: engine.EventExhausted, Session: "FD-002", Stage: domain.StagePlan, Committed: true,
		}))
		if m.notice.text != "" || m.notice.isErr {
			t.Errorf("notice = %q (err=%v), want none on a page reading FD-001", m.notice.text, m.notice.isErr)
		}
		if it, ok := m.inbox.get("FD-002"); !ok || it.Kind != attnBudget {
			t.Errorf("FD-002's inbox item = %+v (present %v), want the budget stop raised anyway", it, ok)
		}
		if buf.String() != "\a" {
			t.Errorf("bell fired %q, want one BEL", buf.String())
		}
	})
	t.Run("uncommitted work", func(t *testing.T) {
		m, buf := setup(t)
		m = pump(t, m, m.handleEngineEvent(engine.Event{
			Kind: engine.EventExhausted, Session: "FD-002", Stage: domain.StagePlan, Committed: false,
		}))
		if m.notice.text != "" || m.notice.isErr {
			t.Errorf("notice = %q (err=%v), want none on a page reading FD-001", m.notice.text, m.notice.isErr)
		}
		if it, ok := m.inbox.get("FD-002"); !ok || it.Kind != attnBudget {
			t.Errorf("FD-002's inbox item = %+v (present %v), want the budget stop raised anyway", it, ok)
		}
		if buf.String() != "\a" {
			t.Errorf("bell fired %q, want one BEL", buf.String())
		}
	})
}

func TestSameSessionBudgetNoticeStays(t *testing.T) {
	setup := func(t *testing.T) *Shell {
		t.Helper()
		m, _ := twoSessionWorkspace(t)
		selectRow(t, m, "FD-001")
		m.sessionOpen = true
		return m
	}
	t.Run("committed work", func(t *testing.T) {
		m := setup(t)
		m = pump(t, m, m.handleEngineEvent(engine.Event{
			Kind: engine.EventExhausted, Session: "FD-001", Stage: domain.StagePlan, Committed: true,
		}))
		if m.notice.isErr || !strings.Contains(m.notice.text, "reached its budget (work committed)") {
			t.Errorf("notice = %q (err=%v), want the committed wrap-up on its own session", m.notice.text, m.notice.isErr)
		}
	})
	t.Run("uncommitted work", func(t *testing.T) {
		m := setup(t)
		m = pump(t, m, m.handleEngineEvent(engine.Event{
			Kind: engine.EventExhausted, Session: "FD-001", Stage: domain.StagePlan, Committed: false,
		}))
		if !m.notice.isErr || !strings.Contains(m.notice.text, "budget exhausted at plan") {
			t.Errorf("notice = %q (err=%v), want the budget stop on its own session", m.notice.text, m.notice.isErr)
		}
	})
}

func TestCrossSessionSkipsNoticesWithoutASessionID(t *testing.T) {
	m, _ := twoSessionWorkspace(t)
	selectRow(t, m, "FD-001")
	m.sessionOpen = true
	m = pump(t, m, m.handleEngineEvent(engine.Event{
		Kind: engine.EventError, Err: errors.New("ingest: no agent to decompose with"),
	}))
	if !m.notice.isErr || !strings.Contains(m.notice.text, "ingest") {
		t.Errorf("notice = %q (err=%v), want written — a notice not bound to a session has no cross-session case", m.notice.text, m.notice.isErr)
	}
}
