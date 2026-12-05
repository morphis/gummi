package engine

import (
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

const testSession = "ENVIRONMENT SESSION: this repo is built inside a container; the real hardware is a remote ARM dev VM at 10.0.0.7."

func writeEnvironmentNote(t *testing.T, wsRoot, content string) {
	t.Helper()
	p := filepath.Join(wsRoot, ".gummi", "environment.md")
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestEnvironmentNoteAbsent(t *testing.T) {
	rec := recordingAgent()
	e := newEngine(t, rec)

	attach(t, e, freeformSession(1, "x"))
	waitTurn(t, e)

	for _, h := range rec.opts().SystemHints {
		if h == testSession {
			t.Errorf("absent environment.md still injected the session as a hint")
		}
	}
}

func TestEnvironmentNoteIsFirstHint(t *testing.T) {
	ws, store := newRepo(t)
	writeEnvironmentNote(t, ws.Root, testSession)
	rec := recordingAgent()
	e := New(Config{Agents: singleAgent(rec), Store: store, Workspace: ws, Model: "m"})
	t.Cleanup(func() { e.Close() })

	attach(t, e, freeformSession(1, "x"))
	waitTurn(t, e)

	hints := rec.opts().SystemHints
	if len(hints) == 0 {
		t.Fatal("no SystemHints captured")
	}
	if hints[0] != testSession {
		t.Errorf("SystemHints[0] = %q, want %q", hints[0], testSession)
	}
}

func TestEnvironmentNoteOversizeTruncates(t *testing.T) {
	ws, store := newRepo(t)
	oversize := strings.Repeat("x", maxEnvironmentNote+100)
	writeEnvironmentNote(t, ws.Root, oversize)

	rec := recordingAgent()
	e := New(Config{Agents: singleAgent(rec), Store: store, Workspace: ws, Model: "m"})
	t.Cleanup(func() { e.Close() })

	var warnings int32
	e.envWarn = func(msg string) {
		atomic.AddInt32(&warnings, 1)
		e.envMu.Lock()
		e.envNotices = append(e.envNotices, msg)
		e.envMu.Unlock()
	}

	// Repeated calls must still only warn once because the read sits under
	// envOnce.
	for i := 0; i < 3; i++ {
		session := e.environmentNote()
		if len(session) != maxEnvironmentNote {
			t.Errorf("call %d: len(session) = %d, want %d", i, len(session), maxEnvironmentNote)
		}
		if session != strings.Repeat("x", maxEnvironmentNote) {
			t.Errorf("call %d: session is not the expected prefix", i)
		}
	}
	if atomic.LoadInt32(&warnings) != 1 {
		t.Errorf("warnings = %d, want 1", atomic.LoadInt32(&warnings))
	}
}

func TestEnvironmentNoteOversizeSurfacesOnNextSession(t *testing.T) {
	ws, store := newRepo(t)
	oversize := strings.Repeat("x", maxEnvironmentNote+100)
	writeEnvironmentNote(t, ws.Root, oversize)

	rec := recordingAgent()
	e := New(Config{Agents: singleAgent(rec), Store: store, Workspace: ws, Model: "m"})
	t.Cleanup(func() { e.Close() })

	// Trigger the lazy read (and warning) without a session that flushes.
	_ = e.environmentNote()

	f := freeformSession(1, "x")
	s := attach(t, e, f)
	waitTurn(t, e)

	acts := s.Snapshot().Activity
	found := false
	for _, a := range acts {
		if strings.Contains(a, "environment session") && strings.Contains(a, "exceeds") {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("oversize warning not found in activity feed: %v", acts)
	}
}

func TestEnvironmentNoteAppendsInstructions(t *testing.T) {
	ws, store := newRepo(t)
	writeEnvironmentNote(t, ws.Root, testSession)

	inst := filepath.Join(t.TempDir(), "extra.md")
	if err := os.WriteFile(inst, []byte("EXTRA: use the staging DB."), 0o600); err != nil {
		t.Fatal(err)
	}

	rec := recordingAgent()
	e := New(Config{Agents: singleAgent(rec), Store: store, Workspace: ws, Model: "m", Instructions: []string{inst}})
	t.Cleanup(func() { e.Close() })

	attach(t, e, freeformSession(1, "x"))
	waitTurn(t, e)

	hints := rec.opts().SystemHints
	if len(hints) == 0 {
		t.Fatal("no SystemHints captured")
	}
	want := testSession + "\n\nEXTRA: use the staging DB."
	if hints[0] != want {
		t.Errorf("SystemHints[0] = %q, want %q", hints[0], want)
	}
}

func TestEnvironmentNoteCapWithInstructions(t *testing.T) {
	ws, store := newRepo(t)
	prefix := strings.Repeat("a", maxEnvironmentNote-50)
	writeEnvironmentNote(t, ws.Root, prefix)

	inst := filepath.Join(t.TempDir(), "extra.md")
	if err := os.WriteFile(inst, []byte(strings.Repeat("b", 200)), 0o600); err != nil {
		t.Fatal(err)
	}

	rec := recordingAgent()
	e := New(Config{Agents: singleAgent(rec), Store: store, Workspace: ws, Model: "m", Instructions: []string{inst}})
	t.Cleanup(func() { e.Close() })

	var warnings int32
	e.envWarn = func(msg string) {
		atomic.AddInt32(&warnings, 1)
	}

	session := e.environmentNote()
	if len(session) != maxEnvironmentNote {
		t.Errorf("len(session) = %d, want %d", len(session), maxEnvironmentNote)
	}
	if atomic.LoadInt32(&warnings) != 1 {
		t.Errorf("warnings = %d, want 1", atomic.LoadInt32(&warnings))
	}
}

func TestEnvironmentNoteMissingInstructionWarns(t *testing.T) {
	ws, store := newRepo(t)
	writeEnvironmentNote(t, ws.Root, testSession)

	rec := recordingAgent()
	e := New(Config{Agents: singleAgent(rec), Store: store, Workspace: ws, Model: "m", Instructions: []string{"/no/such/file.md"}})
	t.Cleanup(func() { e.Close() })

	var warnings int32
	e.envWarn = func(msg string) {
		atomic.AddInt32(&warnings, 1)
	}

	session := e.environmentNote()
	if session != testSession {
		t.Errorf("session = %q, want %q", session, testSession)
	}
	if atomic.LoadInt32(&warnings) != 1 {
		t.Errorf("warnings = %d, want 1", atomic.LoadInt32(&warnings))
	}
}
