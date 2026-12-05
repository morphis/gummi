package engine

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/state"
)

// testWaitTimeout bounds the poll loops that wait for an engine event or
// state change. It only ever runs out on a broken test, so it is sized for
// the slowest CI shape (race detector plus coverage on a loaded shared
// runner), not for the happy path — those loops return as soon as the
// condition holds. Negative assertions ("nothing more arrives") keep their
// own short windows.
const testWaitTimeout = 30 * time.Second

// newRepo builds a throwaway workspace — a plain directory with .gummi in
// it, no git — and its store.
func newRepo(t *testing.T) (state.Workspace, *state.Store) {
	t.Helper()
	root := t.TempDir()
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	ws, err := state.Init(root)
	if err != nil {
		t.Fatal(err)
	}
	store, err := state.OpenStore(ws.DBFile())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	return ws, store
}

func session(num int, title string, stage domain.Stage) domain.Session {
	id, _ := domain.NewID(domain.KindFeature, num)
	slug, _ := domain.Slugify(title)
	now := time.Now()
	return domain.Session{
		ID: id, Num: num, Title: title, Slug: slug, Stage: stage,
		CreatedAt: now, UpdatedAt: now,
	}
}

func waitFor(t *testing.T, e *Engine, kind EventKind) Event {
	t.Helper()
	deadline := time.After(testWaitTimeout)
	for {
		select {
		case ev := <-e.Events():
			if ev.Kind == kind {
				return ev
			}
		case <-deadline:
			t.Fatalf("timed out waiting for %s", kind)
		}
	}
}

// waitIdle waits for a session's conversation to finish the turn it is on.
func waitIdle(t *testing.T, e *Engine, id domain.SessionID) {
	t.Helper()
	deadline := time.After(testWaitTimeout)
	for {
		if s := liveConversation(e, id); s != nil && !s.Busy() && len(s.Snapshot().Transcript) > 0 {
			return
		}
		select {
		case <-deadline:
			t.Fatalf("%s never went idle", id)
		case <-time.After(5 * time.Millisecond):
		}
	}
}

// waitTurn waits until every session the engine holds has finished the
// turn it is on: what a stage's EventIdle used to announce, which a
// session reports only as a not-busy session with something said.
func waitTurn(t *testing.T, e *Engine) {
	t.Helper()
	deadline := time.After(testWaitTimeout)
	for {
		e.mu.Lock()
		ffs := make([]*FreeformSession, 0, len(e.freeform))
		for _, ff := range e.freeform {
			ffs = append(ffs, ff)
		}
		e.mu.Unlock()
		idle := len(ffs) > 0
		for _, ff := range ffs {
			s := ff.Conversation()
			if s == nil || s.Busy() || len(s.Snapshot().Transcript) == 0 {
				idle = false
			}
		}
		if idle {
			return
		}
		select {
		case <-deadline:
			t.Fatal("timed out waiting for the turn to end")
		case <-time.After(5 * time.Millisecond):
		}
	}
}

// waitErr waits until a session's conversation records an error.
func waitErr(t *testing.T, e *Engine, id domain.SessionID) {
	t.Helper()
	deadline := time.After(testWaitTimeout)
	for {
		if s := liveConversation(e, id); s != nil && s.Snapshot().Err != nil {
			return
		}
		select {
		case <-deadline:
			t.Fatalf("%s never recorded an error", id)
		case <-time.After(5 * time.Millisecond):
		}
	}
}

// liveSession is the session a session's conversation runs on, nil before
// its first turn starts one.
func liveConversation(e *Engine, id domain.SessionID) *Conversation {
	if ff := e.Freeform(id); ff != nil {
		return ff.Conversation()
	}
	return nil
}

// attach mints f in the engine's store when it is not there yet, opens
// its session and sends its opening turn, and returns the session that
// turn runs on.
func attach(t *testing.T, e *Engine, f domain.Session) *Conversation {
	t.Helper()
	ctx := context.Background()
	if _, err := e.cfg.Store.GetSession(ctx, f.ID); err != nil {
		createSession(t, e.cfg.Store, f)
	}
	ff, err := e.OpenFreeform(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	if err := ff.Kickoff(ctx); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(testWaitTimeout)
	for ff.Conversation() == nil {
		select {
		case <-deadline:
			t.Fatalf("%s never started its session", f.ID)
		case <-time.After(5 * time.Millisecond):
		}
	}
	return ff.Conversation()
}

// newEngine builds an engine over one fake agent. Tests that need more
// than one run construct New directly.
func newEngine(t *testing.T, ag agent.Agent) *Engine {
	t.Helper()
	ws, store := newRepo(t)
	e := New(Config{Agents: singleAgent(ag), Store: store, Workspace: ws, Model: "fake-model"})
	t.Cleanup(func() { e.Close() })
	return e
}

// TestSessionWorksInTheWorkspace: a session's agent runs in the workspace
// root, the one directory every session shares.
func TestSessionWorksInTheWorkspace(t *testing.T) {
	ws, store := newRepo(t)
	rec := recordingAgent()
	e := New(Config{Agents: singleAgent(rec), Store: store, Workspace: ws, Model: "m"})
	t.Cleanup(func() { e.Close() })

	f := freeformSession(1, "impl me")
	attach(t, e, f)
	waitIdle(t, e, "FF-001")

	if rec.opts().WorkDir != ws.Root {
		t.Errorf("workdir = %s, want the workspace %s", rec.opts().WorkDir, ws.Root)
	}
	if rec.opts().Role != agent.RoleImplementer {
		t.Errorf("role = %s, want implementer", rec.opts().Role)
	}
}

// recorder is an Agent that captures the last SessionOpts and counts
// how many sessions it was asked to start — enough to assert that a
// profile's backend field routed to the right adapter. name overrides
// the underlying Fake's default "fake" identity when a test needs it to
// match a specific backend key ("copilot", "headless").
type recorder struct {
	*agent.Fake
	mu       sync.Mutex
	lastOpts agent.SessionOpts
	sessions int
	name     string
}

func recordingAgent() *recorder {
	f := agent.NewFake("ok")
	// research sessions are read-only; advertise the fake can enforce it,
	// or the engine's fail-closed gate would refuse the session outright.
	f.Caps.ReadOnlyEnforce = true
	return &recorder{Fake: f}
}

func (r *recorder) Name() string {
	if r.name != "" {
		return r.name
	}
	return r.Fake.Name()
}

func (r *recorder) NewSession(ctx context.Context, opts agent.SessionOpts) (agent.Session, error) {
	r.mu.Lock()
	r.lastOpts = opts
	r.sessions++
	r.mu.Unlock()
	return r.Fake.NewSession(ctx, opts)
}

func (r *recorder) opts() agent.SessionOpts {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lastOpts
}

func (r *recorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.sessions
}

// Every session must bind an inbound MCP endpoint and carry the feature
// id on SessionOpts, for both a ClientTools backend and an MCPTools
// (opencode-style) backend. The MCPTools backend must also still receive
// the session's client tools and tool hint, since it consumes the tools
// over MCP rather than through opts.Tools.
func TestNewAgentSessionAlwaysBindsMCPAndSessionID(t *testing.T) {
	for name, caps := range map[string]agent.Capabilities{
		"clientTools": {ClientTools: true},
		"mcpTools":    {MCPTools: true},
	} {
		t.Run(name, func(t *testing.T) {
			var mu sync.Mutex
			var got agent.SessionOpts
			ag := &agent.Fake{Caps: caps, Responder: func(opts agent.SessionOpts, _ string) []agent.Event {
				mu.Lock()
				got = opts
				mu.Unlock()
				return []agent.Event{{Kind: agent.EventIdle}}
			}}
			ws, store := newRepo(t)
			e := New(Config{Agents: singleAgent(ag), Store: store, Workspace: ws, Model: "m"})
			t.Cleanup(func() { e.Close() })

			f := freeformSession(1, "x")
			attach(t, e, f)
			waitTurn(t, e)
			mu.Lock()
			defer mu.Unlock()
			if got.MCPSockPath == "" {
				t.Errorf("%s: MCPSockPath empty", name)
			}
			if got.GummiSessionID != string(f.ID) {
				t.Errorf("%s: FeatureID = %q, want %q", name, got.GummiSessionID, string(f.ID))
			}
			if len(got.Tools) == 0 {
				t.Errorf("%s: Tools empty", name)
			}
			if !strings.Contains(strings.Join(got.SystemHints, "\n"), freeformToolHint) {
				t.Errorf("%s: SystemHints missing the session's tool hint", name)
			}
		})
	}
}

// TestConsultAndFreeformSessionsCarryTheCardScratchDir: every long-lived
// session kind stamps the session's scratch-files dir on SessionOpts — the
// anchor a backend that derives a per-session config home needs — matching
// what the stage sessions have always stamped. The one-shot kinds
// deliberately carry none (they never resume; their fallback is a temp
// home).
func TestConsultAndFreeformSessionsCarryTheSessionScratchDir(t *testing.T) {
	ctx := context.Background()

	r := recordingAgent()
	e := newEngine(t, r)
	f := freeformSession(3, "scratch anchor")
	createSession(t, e.cfg.Store, f)
	if _, err := e.OpenConsult(ctx, f); err != nil {
		t.Fatal(err)
	}
	if want := e.cfg.Workspace.ScratchFilesDir(f.ID); r.opts().ScratchDir != want {
		t.Fatalf("consult ScratchDir = %q, want the session's scratch dir %q", r.opts().ScratchDir, want)
	}

	r2 := recordingAgent()
	e2 := newEngine(t, r2)
	f2 := freeformSession(4, "freeform scratch anchor")
	createSession(t, e2.cfg.Store, f2)
	if _, err := e2.OpenFreeform(ctx, f2); err != nil {
		t.Fatal(err)
	}
	if want := e2.cfg.Workspace.ScratchFilesDir(f2.ID); r2.opts().ScratchDir != want {
		t.Fatalf("freeform ScratchDir = %q, want the session's scratch dir %q", r2.opts().ScratchDir, want)
	}
}
