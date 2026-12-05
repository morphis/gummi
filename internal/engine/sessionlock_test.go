package engine

import (
	"context"
	"errors"
	"testing"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/state"
)

// lockingEngine is newEngine with session locking on — the workspace's shape,
// where one long-lived process drives many sessions and must exclude
// headless drives of the same session.
func lockingEngine(t *testing.T, ag agent.Agent) (*Engine, state.Workspace) {
	t.Helper()
	ws, store := newRepo(t)
	e := New(Config{
		Agents: singleAgent(ag), Store: store, Workspace: ws,
		Model:        "fake-model",
		SessionLocks: state.NewSessionLocks(ws),
	})
	t.Cleanup(func() { e.Close() })
	return e, ws
}

// heldFake is a fake whose turn stays open until the test ends, so a run
// started on it is still running whenever the test comes to look. One
// that answers at once has finished its stage by then on a slow machine.
func heldFake(t *testing.T) *agent.Fake {
	t.Helper()
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	return &agent.Fake{Responder: func(agent.SessionOpts, string) []agent.Event {
		<-release
		return []agent.Event{{Kind: agent.EventIdle}}
	}}
}

// foreignHold stands in for another gummi process: the flock a headless
// run/resume/merge takes around its command.
func foreignHold(t *testing.T, ws state.Workspace, id domain.SessionID) func() {
	t.Helper()
	release, err := state.AcquireLock(ws.SessionLockFile(id))
	if err != nil {
		t.Fatalf("taking the foreign hold on %s: %v", id, err)
	}
	return release
}

// The same for an interactive attach: the backend spawn (seconds, and a
// real process in the worktree) never happens on a session we don't hold.
func TestAttachRefusesSessionHeldElsewhere(t *testing.T) {
	e, ws := lockingEngine(t, agent.NewFake("hi"))
	f := freeformSession(1, "held")

	release := foreignHold(t, ws, f.ID)
	createSession(t, e.cfg.Store, f)
	if _, err := e.OpenFreeform(context.Background(), f); !errors.Is(err, state.ErrLocked) {
		t.Fatalf("opening a session held by another process = %v, want ErrLocked", err)
	}
	release()

	if _, err := e.OpenFreeform(context.Background(), f); err != nil {
		t.Fatalf("opening after the other process released: %v", err)
	}
}

// While the engine drives a session, a headless drive of it is refused —
// the other half of the exclusion, and the half the workspace never had.
func TestDrivingHoldsTheSessionLock(t *testing.T) {
	e, ws := lockingEngine(t, agent.NewFake("hi"))
	f := freeformSession(1, "mine")

	attach(t, e, f)
	if _, err := state.AcquireLock(ws.SessionLockFile(f.ID)); !errors.Is(err, state.ErrLocked) {
		t.Fatalf("a headless drive acquired a session the workspace is driving (%v)", err)
	}

	// closing the session frees the session.
	if err := e.Freeform(f.ID).Close(); err != nil {
		t.Fatal(err)
	}
	release, err := state.AcquireLock(ws.SessionLockFile(f.ID))
	if err != nil {
		t.Fatalf("the session lock outlived the session that held it: %v", err)
	}
	release()
}

// With no registry configured — the headless driver, which holds the
// session's lock around the whole command, and every test scaffold — the
// engine takes no session locks at all, so it cannot deadlock against its
// own caller.
func TestNoSessionLockingByDefault(t *testing.T) {
	e := newEngine(t, agent.NewFake("hi"))
	ws := e.cfg.Workspace
	f := freeformSession(1, "unlocked")

	// the caller holds the session, exactly as cmd/gummi does around a drive.
	release := foreignHold(t, ws, f.ID)
	defer release()
	attach(t, e, f)
}
