package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/state"
)

// freeformSession builds a freeform work item (FF-NNN) at the one stage such
// a session ever holds, with an envelope, since the envelope is the single
// floor a freeform session keeps.
func freeformSession(num int, title string) domain.Session {
	id, _ := domain.NewID(domain.KindFreeform, num)
	slug, _ := domain.Slugify(title)
	now := time.Now()
	return domain.Session{
		ID: id, Num: num, Kind: domain.KindFreeform, Title: title, Slug: slug,
		Stage: domain.StageOpen, Budget: domain.Budget{Envelope: 400},
		CreatedAt: now, UpdatedAt: now,
	}
}

func waitFreeformIdle(t *testing.T, ff *FreeformSession) {
	t.Helper()
	deadline := time.After(testWaitTimeout)
	for {
		if !ff.Snapshot().Busy {
			return
		}
		select {
		case <-deadline:
			t.Fatal("freeform session never went idle")
		case <-time.After(5 * time.Millisecond):
		}
	}
}

// TestSessionTakesImagesChecksFreeformToo: a session's conversation is
// never in e.live (OpenFreeform's doc comment), so SessionTakesImages —
// what the web composer's attach control reads — must still find it
// through the freeform registry, or the control would stay hidden on
// every freeform session regardless of backend. A session nothing has been
// sent to yet — a restart before its first turn — has no session at all:
// the pair its open would use answers structurally, or the control would
// be hidden on the very first message too.
func TestSessionTakesImagesChecksFreeformToo(t *testing.T) {
	ctx := context.Background()
	for _, images := range []bool{true, false} {
		ag := agent.NewFake("ack")
		ag.Caps.Images = images
		unregister := agent.RegisterCapabilities("fake", ag.Caps)
		ws, store := newRepo(t)
		e := New(Config{Agents: singleAgent(ag), Store: store, Workspace: ws, Model: "m"})
		f := freeformSession(1, "poke at the attachments")
		createSession(t, store, f)

		if got := e.SessionTakesImages(ctx, f.ID); got != images {
			t.Errorf("SessionTakesImages = %v before any session opened, want %v (the pair its open would use, structurally)", got, images)
		}
		if _, err := e.OpenFreeform(ctx, f); err != nil {
			t.Fatal(err)
		}
		if got := e.SessionTakesImages(ctx, f.ID); got != images {
			t.Errorf("SessionTakesImages = %v for a freeform session with its session open, want %v", got, images)
		}
		unregister()
		e.Close()
	}

	// a landed session is closed, and its open refuses a closed session: the
	// control is hidden there whatever the backend can do
	ag := agent.NewFake("ack")
	ag.Caps.Images = true
	unregister := agent.RegisterCapabilities("fake", ag.Caps)
	defer unregister()
	ws, store := newRepo(t)
	e := New(Config{Agents: singleAgent(ag), Store: store, Workspace: ws, Model: "m"})
	t.Cleanup(func() { e.Close() })
	f := freeformSession(2, "landed already")
	f.Stage = domain.StageDone
	createSession(t, store, f)
	if e.SessionTakesImages(ctx, f.ID) {
		t.Errorf("SessionTakesImages = true on a landed session, want false: its open refuses a closed session")
	}
}

// TestAFreeformSessionGetsNoArtifact: a freeform session has no document, so
// the session must not be handed one — a backend told where its artifact
// is would go and look for a file that does not exist.
func TestAFreeformSessionGetsNoArtifact(t *testing.T) {
	r := recordingAgent()
	ws, store := newRepo(t)
	e := New(Config{Agents: singleAgent(r), Store: store, Workspace: ws, Model: "m"})
	t.Cleanup(func() { e.Close() })
	ctx := context.Background()

	f := freeformSession(3, "no document here")
	createSession(t, store, f)
	if _, err := e.OpenFreeform(ctx, f); err != nil {
		t.Fatal(err)
	}
	opts := r.opts()
	if opts.WorkDir != ws.Root {
		t.Errorf("WorkDir = %q, want the workspace %q", opts.WorkDir, ws.Root)
	}
	// The envelope is the one floor it keeps, so the cap must be real.
	if opts.MaxCredits <= 0 {
		t.Errorf("MaxCredits = %v, want the session's envelope enforced", opts.MaxCredits)
	}
	// No hint may name an artifact path: there is no file to name, and a
	// session pointed at one would go looking for it.
	for _, h := range opts.SystemHints {
		if strings.Contains(h, ".gummi/specs") || strings.Contains(h, f.SpecPath()) {
			t.Errorf("a freeform hint points at an artifact:\n%s", h)
		}
	}
}

// TestOpenFreeformIsIdempotentPerCard: one session per session, so a second
// caller (the diff surface sending comments while the session page is open)
// reaches the session that holds the session rather than spawning a
// second writer into it.
func TestOpenFreeformIsIdempotentPerSession(t *testing.T) {
	r := recordingAgent()
	ws, store := newRepo(t)
	e := New(Config{Agents: singleAgent(r), Store: store, Workspace: ws, Model: "m"})
	t.Cleanup(func() { e.Close() })
	ctx := context.Background()

	f := freeformSession(4, "one session only")
	createSession(t, store, f)
	a, err := e.OpenFreeform(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	b, err := e.OpenFreeform(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	if a != b {
		t.Fatal("OpenFreeform returned a second session for the same session")
	}
	if r.count() != 1 {
		t.Errorf("backend spawned %d times, want 1", r.count())
	}
	if got := e.Freeform(f.ID); got != a {
		t.Errorf("Freeform(id) = %p, want %p", got, a)
	}
}

// TestAFreeformSendTurnRefusedImagesNotRecorded asserts that a freeform
// turn's images, refused only once the send actually reaches the backend
// (a live per-model check checkImageCapable's structural gate cannot see
// — simulated via Fake.RefuseImages), are never durably recorded: not in
// the persisted session row a restart would restore from, and not as an
// echo in the session's own live transcript.
func TestAFreeformSendTurnRefusedImagesNotRecorded(t *testing.T) {
	ctx := context.Background()
	ws, store := newRepo(t)
	ag := agent.NewFake("ack")
	ag.Caps.Images = true
	ag.RefuseImages = true
	unregister := agent.RegisterCapabilities("fake", ag.Caps)
	defer unregister()
	e := New(Config{Agents: singleAgent(ag), Store: store, Workspace: ws, Model: "m", Persist: true})
	t.Cleanup(func() { e.Close() })

	f := freeformSession(4, "image refusal")
	createSession(t, store, f)
	ff, err := e.OpenFreeform(ctx, f)
	if err != nil {
		t.Fatal(err)
	}

	ref := putTestImage(t, e)
	before := len(ff.Snapshot().Transcript)
	err = ff.SendTurn(ctx, "look at this", []AttachmentRef{ref})
	if !errors.Is(err, agent.ErrImagesUnsupported) {
		t.Fatalf("err = %v, want ErrImagesUnsupported", err)
	}
	if after := len(ff.Snapshot().Transcript); after != before {
		t.Fatalf("refused turn changed the freeform transcript: %d -> %d entries", before, after)
	}

	snaps, err := store.LoadConversations(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, snap := range snaps {
		for _, m := range snap.Transcript {
			if m.Content == "look at this" {
				t.Fatalf("refused turn was persisted: %+v", m)
			}
		}
	}
}

// TestAFreeformSessionRefusesACardInTheWorkflow: the session has no
// stage, no verdict and no gate, so opening one on a feature would be a
// second way to run that session which skips all three.
func TestAFreeformSessionRefusesASessionInTheWorkflow(t *testing.T) {
	r := recordingAgent()
	ws, store := newRepo(t)
	e := New(Config{Agents: singleAgent(r), Store: store, Workspace: ws, Model: "m"})
	t.Cleanup(func() { e.Close() })

	f := session(9, "a real feature", domain.StageImplement)
	createSession(t, store, f)
	if _, err := e.OpenFreeform(context.Background(), f); err == nil {
		t.Fatal("OpenFreeform accepted a feature session")
	}
	if r.count() != 0 {
		t.Errorf("a backend was spawned for a refused session (%d sessions)", r.count())
	}
}

// TestAFreeformCardHoldsItsCardLock: the hold spans the conversation, not
// one turn — a second gummi driving the same session between two turns is
// what the lock excludes. Dropping it is Close's job.
func TestAFreeformSessionHoldsItsSessionLock(t *testing.T) {
	r := recordingAgent()
	ws, store := newRepo(t)
	e := New(Config{
		Agents: singleAgent(r), Store: store, Workspace: ws, Model: "m",
		SessionLocks: state.NewSessionLocks(ws),
	})
	t.Cleanup(func() { e.Close() })
	ctx := context.Background()

	f := freeformSession(5, "locked while open")
	createSession(t, store, f)
	ff, err := e.OpenFreeform(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	// A second holder outside this process's refcounted pool is excluded
	// while the session lives.
	if release, err := state.AcquireLock(ws.SessionLockFile(f.ID)); err == nil {
		release()
		t.Fatal("the session lock was free while its freeform session was open")
	}
	if err := ff.Close(); err != nil {
		t.Fatal(err)
	}
	release, err := state.AcquireLock(ws.SessionLockFile(f.ID))
	if err != nil {
		t.Fatalf("the session lock was still held after Close: %v", err)
	}
	release()
}

// TestAFreeformCardsToolSurfaceIsAskOnly pins what a freeform session may
// reach for by default: ask_user, a plain coding-agent session's way of
// stopping for a decision. No spec tools, since there is no artifact.
func TestAFreeformSessionsToolSurfaceIsAskOnly(t *testing.T) {
	tools := freeformTools()
	if len(tools) != 1 || tools[0].Name != askToolName {
		var names []string
		for _, td := range tools {
			names = append(names, td.Name)
		}
		t.Fatalf("freeform tools = %v, want [%s]", names, askToolName)
	}
}

// TestAFreeformCardCarriesOnAfterATopUp: the envelope is the one floor a
// freeform session keeps, so running into it must be a stop rather than an
// ending. The exhaustion latch lives on the backend, so a topped-up session
// gets a fresh one — otherwise "raise the envelope to carry on" would be a
// sentence with nothing behind it.
func TestAFreeformSessionCarriesOnAfterATopUp(t *testing.T) {
	ag := agent.NewFake("ok")
	ag.Caps = agent.Capabilities{UsageEvents: true, Interrupt: true}
	ws, store := newRepo(t)
	e := New(Config{Agents: singleAgent(ag), Store: store, Workspace: ws, Model: "m"})
	t.Cleanup(func() { e.Close() })
	ctx := context.Background()

	f := freeformSession(8, "spend it all")
	createSession(t, store, f)
	ff, err := e.OpenFreeform(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	// Stand in for the spend: latch the backend exhausted the way an
	// over-budget usage event would.
	ff.mu.Lock()
	spent := ff.sess
	ff.mu.Unlock()
	if !spent.markExhausted() {
		t.Fatal("precondition: the session was already exhausted")
	}

	// With nothing left, the turn is refused and says what would unblock it.
	if err := store.AddSpend(ctx, f.ID, 500, 0, 0, 0); err != nil {
		t.Fatal(err)
	}
	setEnvelope(t, store, f.ID, 100)
	err = ff.Send(ctx, "carry on")
	if err == nil {
		t.Fatal("an exhausted freeform session took another turn with nothing left")
	}
	if !strings.Contains(err.Error(), "raise it") {
		t.Errorf("the refusal does not say what would unblock it: %v", err)
	}

	// Topped up, the same session carries on — on a fresh backend that keeps
	// the conversation.
	setEnvelope(t, store, f.ID, 4000)
	if err := ff.Send(ctx, "carry on"); err != nil {
		t.Fatalf("a topped-up freeform session still refuses turns: %v", err)
	}
	waitFreeformIdle(t, ff)
	ff.mu.Lock()
	fresh := ff.sess
	ff.mu.Unlock()
	if fresh == spent {
		t.Error("the exhausted backend was reused; its cap is still the spent one")
	}
	var saw bool
	for _, m := range fresh.Snapshot().Transcript {
		if strings.Contains(m.Content, "carry on") {
			saw = true
		}
	}
	if !saw {
		t.Error("the respawned backend did not carry the conversation")
	}
}

// setEnvelope writes a session's envelope straight to the store, standing in
// for a top-up at the workspace without RaiseEnvelope's floor arithmetic (the
// point here is a spent envelope, which that floor exists to prevent).
func setEnvelope(t *testing.T, store *state.Store, id domain.SessionID, to int) {
	t.Helper()
	ctx := context.Background()
	f, err := store.GetSession(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	f.Budget.Envelope = to
	if err := store.UpdateSession(ctx, &f); err != nil {
		t.Fatal(err)
	}
}

// TestAFreeformSessionIsNotToldTheWorkflowGovernsIt guards a contradiction
// the pty drive found: the repo-precedence hint every stage session gets
// asserts that gummi governs "the stage, the gates" and that "the workflow
// wins", and a freeform session has none of those — so on such a session that
// paragraph contradicts, in the same prompt, its own contract saying there
// is no gate and no verdict. What must survive is the half that is true of
// every session: never run a second gummi.
func TestAFreeformSessionIsNotToldTheWorkflowGovernsIt(t *testing.T) {
	r := recordingAgent()
	ws, store := newRepo(t)
	e := New(Config{Agents: singleAgent(r), Store: store, Workspace: ws, Model: "m"})
	t.Cleanup(func() { e.Close() })

	f := freeformSession(9, "no contradictions")
	createSession(t, store, f)
	if _, err := e.OpenFreeform(context.Background(), f); err != nil {
		t.Fatal(err)
	}
	hints := strings.Join(r.opts().SystemHints, "\n")
	for _, forbidden := range []string{"the workflow wins", "the stage, the gates", "skip review for small changes"} {
		if strings.Contains(hints, forbidden) {
			t.Errorf("a freeform session is told %q, which is not true of it:\n%s", forbidden, hints)
		}
	}
	for _, want := range []string{"never run another gummi"} {
		if !strings.Contains(hints, want) {
			t.Errorf("the freeform precedence hint drops %q, which holds on every session", want)
		}
	}
}

// TestInterruptingAFreeformTurnLeavesWhatItWrote: a turn a reader stops
// has still written whatever it wrote before being stopped, and it stays
// in the workspace. The pty drive found the stop unreachable at all; this
// pins it, and that the conversation goes on after it.
func TestInterruptingAFreeformTurnLeavesWhatItWrote(t *testing.T) {
	var interrupted, wrote atomic.Bool
	ag := &agent.Fake{Responder: func(opts agent.SessionOpts, _ string) []agent.Event {
		// Only the turn that gets stopped writes: the closing turn's
		// responder may run after the test has ended and its tree is gone.
		if wrote.CompareAndSwap(false, true) {
			if err := os.WriteFile(filepath.Join(opts.WorkDir, "half.txt"), []byte("half\n"), 0o600); err != nil {
				t.Error(err)
			}
		}
		// No idle: the turn is still in flight when the reader stops it.
		return []agent.Event{{Kind: agent.EventTextDelta, Text: "working"}}
	}}
	ag.Caps = agent.Capabilities{UsageEvents: true, Interrupt: true}
	ag.OnInterrupt = func() { interrupted.Store(true) }
	ws, store := newRepo(t)
	e := New(Config{Agents: singleAgent(ag), Store: store, Workspace: ws, Model: "m"})
	t.Cleanup(func() { e.Close() })
	ctx := context.Background()

	f := freeformSession(10, "stop me")
	createSession(t, store, f)
	ff, err := e.OpenFreeform(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	if err := ff.Send(ctx, "go slowly"); err != nil {
		t.Fatal(err)
	}
	if !ff.Snapshot().Busy {
		t.Fatal("precondition: the session is not busy")
	}
	// The stand-in writes on its own goroutine, so wait for the turn to
	// have actually written something before stopping it — otherwise the
	// test asserts on a file that did not exist yet, and only loses that
	// race under load.
	waitForFile(t, filepath.Join(ws.Root, "half.txt"))
	if err := e.InterruptFreeform(ctx, f.ID); err != nil {
		t.Fatal(err)
	}
	if !interrupted.Load() {
		t.Error("the backend was never interrupted")
	}
	if ff.Snapshot().Busy {
		t.Error("the session still reports itself busy after the stop")
	}
	if _, err := os.Stat(filepath.Join(ws.Root, "half.txt")); err != nil {
		t.Errorf("the interrupted turn's work is gone from the workspace: %v", err)
	}
	// And the conversation survives the stop: the backend is kept, so the
	// next turn continues rather than starting a new session.
	if err := ff.Send(ctx, "carry on"); err != nil {
		t.Errorf("the session refuses turns after a stop: %v", err)
	}
}

// TestALongFreeformTurnOutlivesTheIdleTimeout: the idle clock is armed when
// a turn is sent, and a turn that runs past it is still working, not idle.
// Closing its backend there killed the agent mid tool call, with no reply
// and nothing in the thread to say why.
func TestALongFreeformTurnOutlivesTheIdleTimeout(t *testing.T) {
	ag := &agent.Fake{Responder: func(agent.SessionOpts, string) []agent.Event {
		// No idle: the turn is still in flight for the whole test.
		return []agent.Event{{Kind: agent.EventTextDelta, Text: "working"}}
	}}
	ag.Caps = agent.Capabilities{UsageEvents: true, Interrupt: true}
	ws, store := newRepo(t)
	e := New(Config{Agents: singleAgent(ag), Store: store, Workspace: ws, Model: "m"})
	t.Cleanup(func() { e.Close() })
	e.freeformIdleTimeout = 10 * time.Millisecond
	ctx := context.Background()

	f := freeformSession(11, "a long turn")
	createSession(t, store, f)
	ff, err := e.OpenFreeform(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	if err := ff.Send(ctx, "take your time"); err != nil {
		t.Fatal(err)
	}
	ff.mu.Lock()
	sess := ff.sess
	ff.mu.Unlock()

	time.Sleep(20 * e.freeformIdleTimeout)
	if !sess.Live() {
		t.Fatal("the idle timeout closed a backend that was mid-turn")
	}
	if !ff.Snapshot().Busy {
		t.Error("the session no longer reports the turn in flight")
	}
}

type bgWorkAgent struct {
	*agent.Fake
	active *atomic.Bool
}

func (a *bgWorkAgent) NewSession(ctx context.Context, opts agent.SessionOpts) (agent.Session, error) {
	s, err := a.Fake.NewSession(ctx, opts)
	if err != nil {
		return nil, err
	}
	return &bgWorkSession{Session: s, active: a.active}, nil
}

type bgWorkSession struct {
	agent.Session
	active *atomic.Bool
}

func (s *bgWorkSession) HasBackgroundWork() bool { return s.active.Load() }

// TestBackgroundWorkOutlivesFreeformIdleTimeout: a backend with active child
// subagents (agent.BackgroundWork) must not be reaped by the idle timer after
// the parent turn idles, and is reaped once that background work finishes.
func TestBackgroundWorkOutlivesFreeformIdleTimeout(t *testing.T) {
	var active atomic.Bool
	active.Store(true)
	fake := &agent.Fake{Responder: func(agent.SessionOpts, string) []agent.Event {
		return []agent.Event{{Kind: agent.EventMessage, Text: "spawned"}, {Kind: agent.EventIdle}}
	}}
	fake.Caps = agent.Capabilities{UsageEvents: true, Interrupt: true}
	ag := &bgWorkAgent{Fake: fake, active: &active}

	ws, store := newRepo(t)
	e := New(Config{Agents: singleAgent(ag), Store: store, Workspace: ws, Model: "m"})
	t.Cleanup(func() { e.Close() })
	e.freeformIdleTimeout = 15 * time.Millisecond
	ctx := context.Background()

	f := freeformSession(12, "background subagents")
	createSession(t, store, f)
	ff, err := e.OpenFreeform(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	if err := ff.Send(ctx, "fan out"); err != nil {
		t.Fatal(err)
	}
	waitFreeformIdle(t, ff)
	ff.mu.Lock()
	sess := ff.sess
	ff.mu.Unlock()

	time.Sleep(10 * e.freeformIdleTimeout)
	if !sess.Live() {
		t.Fatal("idle timeout closed a backend with active background work")
	}

	active.Store(false)
	deadline := time.Now().Add(testWaitTimeout)
	for sess.Live() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if sess.Live() {
		t.Fatal("backend was not closed after background work finished")
	}
}

type interruptTrackingAgent struct {
	*agent.Fake
	interrupted *atomic.Bool
}

func (a *interruptTrackingAgent) NewSession(ctx context.Context, opts agent.SessionOpts) (agent.Session, error) {
	s, err := a.Fake.NewSession(ctx, opts)
	if err != nil {
		return nil, err
	}
	return &interruptTrackingSession{Session: s, interrupted: a.interrupted}, nil
}

type interruptTrackingSession struct {
	agent.Session
	interrupted *atomic.Bool
}

func (s *interruptTrackingSession) Interrupt(ctx context.Context) error {
	s.interrupted.Store(true)
	return s.Session.Interrupt(ctx)
}

// TestExhaustFreeformInterruptsTurn: hitting the envelope mid-turn interrupts
// the backend instead of clearing Busy while the backend keeps running.
func TestExhaustFreeformInterruptsTurn(t *testing.T) {
	var interrupted atomic.Bool
	fake := &agent.Fake{Responder: func(agent.SessionOpts, string) []agent.Event {
		return []agent.Event{
			{Kind: agent.EventUsage, Usage: agent.Usage{Credits: 500, InputTokens: 1000, OutputTokens: 100}},
		}
	}}
	fake.Caps = agent.Capabilities{UsageEvents: true, Interrupt: true}
	ag := &interruptTrackingAgent{Fake: fake, interrupted: &interrupted}

	ws, store := newRepo(t)
	e := New(Config{Agents: singleAgent(ag), Store: store, Workspace: ws, Model: "m"})
	t.Cleanup(func() { e.Close() })
	ctx := context.Background()

	f := freeformSession(13, "exhaust mid-turn")
	f.Budget.Envelope = 100
	createSession(t, store, f)
	ff, err := e.OpenFreeform(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	if err := ff.Send(ctx, "do work"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(testWaitTimeout)
	for !interrupted.Load() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !interrupted.Load() {
		t.Fatal("exhaustFreeform did not interrupt the in-flight backend turn")
	}
}

// waitForFile polls until path exists. The stand-in agents write on their
// own goroutines, so a test that asserts what a turn left behind has to
// wait for the turn to have left it — a check that only fails under load
// is worse than no check.
func waitForFile(t *testing.T, path string) {
	t.Helper()
	deadline := time.After(testWaitTimeout)
	for {
		if _, err := os.Stat(path); err == nil {
			return
		}
		select {
		case <-deadline:
			t.Fatalf("%s never appeared", path)
		case <-time.After(5 * time.Millisecond):
		}
	}
}

// TestAFreeformConversationSurvivesARestart is the requirement this
// persistence exists for: a person who comes back finds the conversation
// they left, and — the half that matters more — the agent continues with
// it rather than answering as though nothing had been said.
//
// It drives two engines over one store, which is what a workspace restart is.
func TestAFreeformConversationSurvivesARestart(t *testing.T) {
	ws, store := newRepo(t)
	ctx := context.Background()
	f := freeformSession(20, "remember me")
	createSession(t, store, f)

	// --- the workspace that does the work
	first := agent.NewFake("Added pty.go — the fd is still leaked on the error path.")
	first.Caps = agent.Capabilities{UsageEvents: true, Interrupt: true}
	e1 := New(Config{
		Agents: singleAgent(first), Store: store, Workspace: ws,
		Model: "m", Persist: true,
	})
	ff, err := e1.OpenFreeform(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	if err := ff.Send(ctx, "drop the leaked pty fd"); err != nil {
		t.Fatal(err)
	}
	waitFreeformIdle(t, ff)
	if err := e1.Close(); err != nil {
		t.Fatal(err)
	}

	// --- the workspace that comes back
	second := recordingAgent()
	second.Caps = agent.Capabilities{UsageEvents: true, Interrupt: true} // no Resume: a BYOK backend
	e2 := New(Config{
		Agents: singleAgent(second), Store: store, Workspace: ws,
		Model: "m", Persist: true,
	})
	t.Cleanup(func() { e2.Close() })
	if err := e2.Restore(ctx); err != nil {
		t.Fatal(err)
	}

	// The session is back, with the conversation, and nothing was spawned
	// to get it: a workspace that opens on ten freeform sessions must not start
	// ten agents.
	back := e2.Freeform(f.ID)
	if back == nil {
		t.Fatal("the freeform session did not survive the restart")
	}
	if second.count() != 0 {
		t.Errorf("restoring spawned %d backend(s); it must wait for a turn", second.count())
	}
	said := transcriptText(back.Snapshot())
	for _, want := range []string{"drop the leaked pty fd", "Added pty.go"} {
		if !strings.Contains(said, want) {
			t.Errorf("the restored conversation is missing %q:\n%s", want, said)
		}
	}
	// The session lock is free while no backend runs, so a landing from
	// elsewhere is not blocked by a workspace that merely has the session open.
	if release, err := state.AcquireLock(ws.SessionLockFile(f.ID)); err != nil {
		t.Errorf("a restored session with no backend still holds the session lock: %v", err)
	} else {
		release()
	}

	// And the next turn carries the context to the model. This backend
	// cannot resume its own conversation, so the transcript is replayed
	// into its prompt — without that the thread would show a history the
	// model does not share.
	if err := back.Send(ctx, "now fix it"); err != nil {
		t.Fatal(err)
	}
	waitFreeformIdle(t, back)
	hints := strings.Join(second.opts().SystemHints, "\n")
	if !strings.Contains(hints, "conversation so far") {
		t.Errorf("the respawned backend was given no conversation:\n%s", hints)
	}
	for _, want := range []string{"drop the leaked pty fd", "Added pty.go"} {
		if !strings.Contains(hints, want) {
			t.Errorf("the replayed conversation is missing %q:\n%s", want, hints)
		}
	}
}

// TestAResumingBackendIsNotAlsoHandedTheReplay: a backend that continues
// its OWN conversation already has these turns; replaying them on top
// would state everything twice, once as history and once as its own
// memory, and pay for the larger prompt every turn after a restart.
func TestAResumingBackendIsNotAlsoHandedTheReplay(t *testing.T) {
	seed := []Message{
		{Author: AuthorUser, Content: "drop the leaked pty fd"},
		{Author: AuthorAssistant, Content: "Added pty.go."},
	}
	if got := freeformReplayHint(seed, true); got != "" {
		t.Errorf("a resuming backend was handed a replay:\n%s", got)
	}
	got := freeformReplayHint(seed, false)
	if !strings.Contains(got, "them: drop the leaked pty fd") || !strings.Contains(got, "you: Added pty.go.") {
		t.Errorf("the replay does not read as the session's own conversation:\n%s", got)
	}
	if freeformReplayHint(nil, false) != "" {
		t.Error("an empty conversation produced a replay hint")
	}
}

// TestTheReplayKeepsTheNewestTurnsWithinItsBudget: a long session can hold
// hundreds of turns, and a replay that grows without limit makes every
// turn after a restart the most expensive one of the session. What survives
// the budget is the newest end — the work in front of the person — and the
// reader is told the rest was dropped rather than left to assume it was
// all there.
func TestTheReplayKeepsTheNewestTurnsWithinItsBudget(t *testing.T) {
	var seed []Message
	for i := range 200 {
		seed = append(seed,
			Message{Author: AuthorUser, Content: fmt.Sprintf("turn %d: %s", i, strings.Repeat("x", 80))},
			Message{Author: AuthorAssistant, Content: fmt.Sprintf("done %d", i)})
	}
	got := freeformReplayHint(seed, false)
	if len(got) > freeformReplayBudget*2 {
		t.Errorf("the replay is %d bytes for a %d-byte budget", len(got), freeformReplayBudget)
	}
	if !strings.Contains(got, "done 199") {
		t.Errorf("the newest turn was dropped:\n%s", got[:min(len(got), 400)])
	}
	if strings.Contains(got, "turn 0:") {
		t.Error("the oldest turn survived a budget that should have dropped it")
	}
	if !strings.Contains(got, "earlier turns are not replayed") {
		t.Error("the replay does not say that it is partial")
	}
}

// transcriptText flattens a snapshot's transcript for assertions.
func transcriptText(snap Snapshot) string {
	var b strings.Builder
	for _, m := range snap.Transcript {
		b.WriteString(string(m.Author) + ": " + m.Content + "\n")
	}
	return b.String()
}

// TestTheReplayCarriesWhatWasSaidAndNotWhatGummiDid: the transcript keeps
// tool lines for the reader, and two kinds live there — the backend's own
// calls and gummi's own activity notes. A restored row cannot tell them
// apart, and the pty drive caught the consequence: "you ran: worktree
// committed", which the session did not do and which contradicts the
// contract telling it gummi commits for it.
func TestTheReplayCarriesWhatWasSaidAndNotWhatGummiDid(t *testing.T) {
	seed := []Message{
		{Author: AuthorUser, Content: "drop the leaked pty fd"},
		{Author: AuthorThinking, Content: "the fd is opened in spawn"},
		{Author: AuthorTool, Content: "write  pty.go"},
		{Author: AuthorAssistant, Content: "Added pty.go."},
		{Author: AuthorTool, Content: "worktree committed: FF-001: turn checkpoint"},
	}
	got := freeformReplayHint(seed, false)
	for _, want := range []string{"them: drop the leaked pty fd", "you: Added pty.go."} {
		if !strings.Contains(got, want) {
			t.Errorf("the replay drops what was said (%q):\n%s", want, got)
		}
	}
	for _, unwanted := range []string{"worktree committed", "write  pty.go", "opened in spawn"} {
		if strings.Contains(got, unwanted) {
			t.Errorf("the replay carries %q, which is not conversation:\n%s", unwanted, got)
		}
	}
}

// TestAFreeformTurnShowsItsThinking: reasoning a backend streams is kept
// as one thinking entry ahead of the reply, not dropped — and it does not
// leak into the reply it came before.
func TestAFreeformTurnShowsItsThinking(t *testing.T) {
	ag := &agent.Fake{Responder: func(agent.SessionOpts, string) []agent.Event {
		return []agent.Event{
			{Kind: agent.EventReasoningDelta, Text: "the fd is "},
			{Kind: agent.EventReasoningDelta, Text: "opened in spawn"},
			{Kind: agent.EventTextDelta, Text: "Closed it."},
			{Kind: agent.EventMessage, Text: "Closed it."},
			{Kind: agent.EventIdle},
		}
	}}
	ag.Caps = agent.Capabilities{UsageEvents: true, Interrupt: true}
	ws, store := newRepo(t)
	e := New(Config{Agents: singleAgent(ag), Store: store, Workspace: ws, Model: "m"})
	t.Cleanup(func() { e.Close() })
	ctx := context.Background()
	f := freeformSession(1, "poke at the pty leak")
	createSession(t, store, f)
	ff, err := e.OpenFreeform(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	if err := ff.Send(ctx, "drop the leaked fd"); err != nil {
		t.Fatal(err)
	}
	waitFreeformIdle(t, ff)

	var got []string
	for _, m := range ff.Conversation().Snapshot().Transcript {
		got = append(got, string(m.Author)+":"+m.Content)
	}
	want := []string{"user:drop the leaked fd", "thinking:the fd is opened in spawn", "assistant:Closed it."}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("transcript = %q, want %q", got, want)
	}
}

// TestAnOpenWatchKeepsTheBackendUp: a backend idling out with a watch still
// running would end the watch silently while the page says "watching", so
// the idle close waits while one is open — and closes once it has settled.
func TestAnOpenWatchKeepsTheBackendUp(t *testing.T) {
	ag := &agent.Fake{Responder: func(agent.SessionOpts, string) []agent.Event {
		return []agent.Event{
			{Kind: agent.EventToolCall, Tool: "Monitor", Detail: "tail build.log", CallID: "w1"},
			{Kind: agent.EventMessage, Text: "watching the build"},
			{Kind: agent.EventIdle},
		}
	}}
	ag.Caps = agent.Capabilities{UsageEvents: true, Interrupt: true}
	ws, store := newRepo(t)
	e := New(Config{Agents: singleAgent(ag), Store: store, Workspace: ws, Model: "m"})
	t.Cleanup(func() { e.Close() })
	e.freeformIdleTimeout = 20 * time.Millisecond
	ctx := context.Background()
	f := freeformSession(1, "watch the build")
	createSession(t, store, f)
	ff, err := e.OpenFreeform(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	if err := ff.Send(ctx, "tell me when it breaks"); err != nil {
		t.Fatal(err)
	}
	waitFreeformIdle(t, ff)
	sess := ff.Conversation()
	time.Sleep(100 * time.Millisecond)
	if !sess.Live() {
		t.Fatal("the backend idled out with a watch still open")
	}
	sess.resolveToolResult("w1", true, "build failed")
	deadline := time.Now().Add(2 * time.Second)
	for sess.Live() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if sess.Live() {
		t.Error("the backend stayed up after its watch settled")
	}
}

// TestAnOpenWatchIsListedUntilItSettles: a session whose agent has a watch
// open but no turn in flight still reads as watching, on the workspace and in
// the thread's own list, and stops reading so once the watch settles.
func TestAnOpenWatchIsListedUntilItSettles(t *testing.T) {
	ag := &agent.Fake{Responder: func(agent.SessionOpts, string) []agent.Event {
		return []agent.Event{
			{Kind: agent.EventToolCall, Tool: "Monitor", Detail: "tail build.log", CallID: "w1"},
			{Kind: agent.EventMessage, Text: "watching the build"},
			{Kind: agent.EventIdle},
		}
	}}
	ag.Caps = agent.Capabilities{UsageEvents: true, Interrupt: true}
	ws, store := newRepo(t)
	e := New(Config{Agents: singleAgent(ag), Store: store, Workspace: ws, Model: "m"})
	t.Cleanup(func() { e.Close() })
	ctx := context.Background()
	f := freeformSession(1, "watch the build")
	createSession(t, store, f)
	ff, err := e.OpenFreeform(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	if err := ff.Send(ctx, "tell me when it breaks"); err != nil {
		t.Fatal(err)
	}
	waitFreeformIdle(t, ff)
	if !ff.Watching() {
		t.Fatal("an open watch does not read as watching with the turn over")
	}
	listed := false
	for _, w := range ff.Snapshot().Watches {
		listed = listed || strings.Contains(w, "tail build.log")
	}
	if !listed {
		t.Errorf("snapshot watches = %q, want the open Monitor listed", ff.Snapshot().Watches)
	}
	ff.Conversation().resolveToolResult("w1", true, "build failed")
	if ff.Watching() {
		t.Error("a settled watch still reads as watching")
	}
}

// TestAFreeformTurnSentMidTurnIsQueued: a line sent while the agent is on
// a turn waits instead of being refused, can be taken back, and what is
// left goes to the agent as one turn once the turn in flight ends.
func TestAFreeformTurnSentMidTurnIsQueued(t *testing.T) {
	release := make(chan struct{})
	var mu sync.Mutex
	var prompts []string
	ag := &agent.Fake{Responder: func(_ agent.SessionOpts, prompt string) []agent.Event {
		mu.Lock()
		prompts = append(prompts, prompt)
		first := len(prompts) == 1
		mu.Unlock()
		if first {
			<-release
		}
		return []agent.Event{{Kind: agent.EventMessage, Text: "ok"}, {Kind: agent.EventIdle}}
	}}
	ag.Caps = agent.Capabilities{UsageEvents: true, Interrupt: true}
	ws, store := newRepo(t)
	e := New(Config{Agents: singleAgent(ag), Store: store, Workspace: ws, Model: "m"})
	t.Cleanup(func() { e.Close() })
	ctx := context.Background()
	f := freeformSession(1, "fix the leak")
	createSession(t, store, f)
	ff, err := e.OpenFreeform(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = ff.Send(ctx, "first") }()
	deadline := time.Now().Add(testWaitTimeout)
	for !ff.Busy() {
		if time.Now().After(deadline) {
			t.Fatal("the first turn never started")
		}
		time.Sleep(5 * time.Millisecond)
	}
	for _, line := range []string{"second", "never mind", "third"} {
		if err := ff.Send(ctx, line); err != nil {
			t.Fatalf("send %q mid-turn: %v", line, err)
		}
	}
	if got := ff.Snapshot().Queued; strings.Join(got, "|") != "second|never mind|third" {
		t.Fatalf("Queued = %q", got)
	}
	if text, ok := ff.Unqueue(1); !ok || text != "never mind" {
		t.Fatalf("Unqueue = %q, %v", text, ok)
	}
	if _, ok := ff.Unqueue(5); ok {
		t.Error("unqueued a line that was never there")
	}
	close(release)
	for {
		mu.Lock()
		n := len(prompts)
		mu.Unlock()
		if n == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the queue was never sent")
		}
		time.Sleep(5 * time.Millisecond)
	}
	waitFreeformIdle(t, ff)
	mu.Lock()
	defer mu.Unlock()
	if !strings.Contains(prompts[1], "second\n\nthird") || strings.Contains(prompts[1], "never mind") {
		t.Errorf("queued turn = %q", prompts[1])
	}
	if q := ff.Queued(); len(q) != 0 {
		t.Errorf("queue left after sending = %q", q)
	}
}

// TestATurnTheBackendStartsItselfIsBusy: a backend that wakes by itself
// (a Monitor firing) is working until that turn's idle — a line sent
// meanwhile queues behind it instead of being written into the middle of
// it, and goes once it ends.
func TestATurnTheBackendStartsItselfIsBusy(t *testing.T) {
	ag := &agent.Fake{}
	ws, store := newRepo(t)
	e := New(Config{Agents: singleAgent(ag), Store: store, Workspace: ws, Model: "m"})
	t.Cleanup(func() { e.Close() })
	ctx := context.Background()
	f := freeformSession(1, "watch the build")
	createSession(t, store, f)
	ff, err := e.OpenFreeform(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	if err := ff.Send(ctx, "start watching"); err != nil {
		t.Fatal(err)
	}
	waitFreeformIdle(t, ff)
	pusher, ok := ff.Conversation().agent().(interface{ Push(...agent.Event) })
	if !ok {
		t.Fatal("the fake session cannot push")
	}
	pusher.Push(agent.Event{Kind: agent.EventTurnStarted}, agent.Event{Kind: agent.EventTextDelta, Text: "the build failed"})
	deadline := time.After(testWaitTimeout)
	for !ff.Busy() {
		select {
		case <-deadline:
			t.Fatal("the self-started turn never made the session busy")
		case <-time.After(5 * time.Millisecond):
		}
	}
	if err := ff.Send(ctx, "what failed?"); err != nil {
		t.Fatal(err)
	}
	if q := ff.Queued(); len(q) != 1 {
		t.Fatalf("queued = %q, want the line held behind the turn", q)
	}
	pusher.Push(agent.Event{Kind: agent.EventMessage, Text: "the build failed"}, agent.Event{Kind: agent.EventIdle})
	for {
		var said []string
		for _, m := range ff.Snapshot().Transcript {
			if m.Author == AuthorUser {
				said = append(said, m.Content)
			}
		}
		if len(said) == 2 && said[1] == "what failed?" {
			break
		}
		select {
		case <-deadline:
			t.Fatalf("the queued line never went: %q", said)
		case <-time.After(5 * time.Millisecond):
		}
	}
}

// TestAFreeformLineWhileAskOpenIsRefusedNotTurned: a freeform session's
// person typing while the agent is blocked on a question must be refused
// the way a stage session refuses it, not delivered as a turn. A turn
// reaches the agent without closing the decision, so the session keeps
// showing an open question that was already answered in the thread.
func TestAFreeformLineWhileAskOpenIsRefusedNotTurned(t *testing.T) {
	ag := agent.NewFake("ack")
	ws, store := newRepo(t)
	e := New(Config{Agents: singleAgent(ag), Store: store, Workspace: ws, Model: "m"})
	t.Cleanup(func() { e.Close() })
	ctx := context.Background()

	f := freeformSession(2, "wire up the picker")
	createSession(t, store, f)
	ff, err := e.OpenFreeform(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	if err := ff.Send(ctx, "start"); err != nil {
		t.Fatal(err)
	}
	waitFreeformIdle(t, ff)
	sess := ff.Conversation()
	sess.setPendingAsk(&Ask{Question: "Which picker?", DecisionID: "call:1:mcp-1"})

	const line = "Yes"
	err = ff.Send(ctx, line)
	if !errors.Is(err, agent.ErrBusy) {
		t.Fatalf("a line with a question open returned %v, want ErrBusy", err)
	}
	if snap := sess.Snapshot(); snap.PendingAsk == nil {
		t.Fatal("the refusal dropped the question it was refusing on behalf of")
	}
	for _, m := range sess.Snapshot().Transcript {
		if m.Content == line {
			t.Fatalf("a refused line is in the transcript as if it had been delivered: %+v", m)
		}
	}
}

// TestAFreeformQuestionSurvivesItsBackendIdlingOut: a person may answer a
// question long after the backend that asked it idled out. The respawned
// session has to hold the question, so the answer reaches the agent as a
// turn; before it did, the answer was refused with "no open question" and
// the session stopped showing one, so the next line typed went in as plain
// prose and the agent was never told what was decided.
func TestAFreeformQuestionSurvivesItsBackendIdlingOut(t *testing.T) {
	ag := agent.NewFake("ack")
	ws, store := newRepo(t)
	e := New(Config{Agents: singleAgent(ag), Store: store, Workspace: ws, Model: "m"})
	t.Cleanup(func() { e.Close() })
	ctx := context.Background()

	f := freeformSession(3, "wire up the picker")
	createSession(t, store, f)
	ff, err := e.OpenFreeform(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	if err := ff.Send(ctx, "start"); err != nil {
		t.Fatal(err)
	}
	waitFreeformIdle(t, ff)
	old := ff.Conversation()
	old.setPendingAsk(&Ask{Question: "Which picker?", DecisionID: "call:1:mcp-1", Outlived: true})

	ff.onIdleTimeout()
	if old.Live() {
		t.Fatal("the idle timeout left the backend up")
	}

	if err := e.Answer(ctx, f.ID, "the dropdown"); err != nil {
		t.Fatalf("answering after the backend idled out: %v", err)
	}
	if ff.Conversation().Snapshot().PendingAsk != nil {
		t.Error("the question is still open after it was answered")
	}
	var turn string
	for _, m := range ff.Conversation().Snapshot().Transcript {
		if m.Author == AuthorUser {
			turn = m.Content
		}
	}
	if turn != "the dropdown" {
		t.Errorf("the answer is not in the thread as the last user line, got %q", turn)
	}
}

// TestTheFreeformContractPromisesNoCeremony pins what the session's own hint
// says, and mostly what it does not: a session told to emit a verdict, fill
// a section or wait at a gate would invent the ceremony this kind exists to
// do without.
func TestTheFreeformContractPromisesNoCeremony(t *testing.T) {
	f := freeformSession(11, "no ceremony")
	hint := freeformContractHint(f, "/tmp/wt")
	// The conversation is the record: no document to write besides it.
	if !strings.Contains(hint, "conversation you are in is the whole of its record") {
		t.Errorf("the freeform contract never says the conversation is the record:\n%s", hint)
	}
	// What it must never carry is the verdict grammar itself: a session
	// shown "VERDICT: pass" will emit one, and nothing here parses it.
	if strings.Contains(hint, "VERDICT:") {
		t.Errorf("the freeform contract shows the verdict grammar:\n%s", hint)
	}
	for _, want := range []string{string(f.ID), "/tmp/wt", "no branch, no worktree"} {
		if !strings.Contains(hint, want) {
			t.Errorf("the freeform contract never names %q — the session has no other way to learn it:\n%s", want, hint)
		}
	}
}
