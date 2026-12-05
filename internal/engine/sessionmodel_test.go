package engine

import (
	"context"
	"errors"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/agentcli"
	"github.com/morphis/gummi/internal/attachment"
	"github.com/morphis/gummi/internal/domain"
)

// sessionModelEngine is a workspace whose profiles only ever name backend
// "claude", plus a StartAgent that can start "opencode" on demand — the shape
// that makes "a session may pick any installed agent" observable: opencode is
// reachable only through the start, never through the profiles.
func sessionModelEngine(t *testing.T) (*Engine, *recorder, *recorder, *atomic.Int32) {
	t.Helper()
	ws, store := newRepo(t)
	claude := recordingAgent()
	claude.name = "claude"
	opencode := recordingAgent()
	opencode.name = "opencode"
	var starts atomic.Int32
	e := New(Config{
		Agents: map[string]agent.Agent{"": claude, "claude": claude},
		StartAgent: func(name string) (agent.Agent, error) {
			if name != "opencode" {
				return nil, errors.New("not installed")
			}
			starts.Add(1)
			return opencode, nil
		},
		Store: store, Workspace: ws, Backend: "claude", Model: "claude-sonnet-5-5",
	})
	t.Cleanup(func() { e.Close() })
	return e, claude, opencode, &starts
}

// TestSwitchingASessionsModelCarriesTheConversation: switching mid-session
// stores the new pair on the session, and the next turn runs on it with the
// conversation so far replayed rather than resumed, since the old
// backend's conversation id is not the new one's.
func TestSwitchingASessionsModelCarriesTheConversation(t *testing.T) {
	e, _, opencode, _ := sessionModelEngine(t)
	ctx := context.Background()

	f := freeformSession(4, "fix the flaky retry")
	createSession(t, e.cfg.Store, f)
	ff, err := e.OpenFreeform(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	if err := ff.Send(ctx, "find out why TestRetry flakes"); err != nil {
		t.Fatal(err)
	}
	waitFreeformIdle(t, ff)

	if err := e.SwitchSessionModel(ctx, f.ID, "opencode", "openai/gpt-5"); err != nil {
		t.Fatal(err)
	}
	row, err := e.cfg.Store.GetSession(ctx, f.ID)
	if err != nil {
		t.Fatal(err)
	}
	if row.SessionBackend != "opencode" || row.SessionModel != "openai/gpt-5" {
		t.Errorf("the session holds %q/%q after the switch, want opencode/openai/gpt-5", row.SessionBackend, row.SessionModel)
	}
	if !strings.Contains(transcriptText(ff.Snapshot()), "Switched to openai/gpt-5 on opencode") {
		t.Errorf("the thread does not say the model changed:\n%s", transcriptText(ff.Snapshot()))
	}

	if err := ff.Send(ctx, "now make the cap configurable"); err != nil {
		t.Fatal(err)
	}
	waitFreeformIdle(t, ff)
	opts := opencode.opts()
	if opts.Model != "openai/gpt-5" {
		t.Errorf("the turn after the switch ran on %q, want openai/gpt-5", opts.Model)
	}
	if opts.ResumeID != "" {
		t.Errorf("the new backend was asked to resume %q, a conversation that belongs to the old one", opts.ResumeID)
	}
	if hints := strings.Join(opts.SystemHints, "\n"); !strings.Contains(hints, "find out why TestRetry flakes") {
		t.Errorf("the conversation so far did not go with the switch:\n%s", hints)
	}
}

// TestASessionSwitchIsRefusedWhereItCannotApply: a session in the workflow
// takes its agents from its profile, a pair no session could run is
// refused before it is stored, and a turn in flight keeps the model it
// started on.
func TestASessionSwitchIsRefusedWhereItCannotApply(t *testing.T) {
	ag := &agent.Fake{Responder: func(agent.SessionOpts, string) []agent.Event {
		// No idle: the turn is still in flight when the switch arrives.
		return []agent.Event{{Kind: agent.EventTextDelta, Text: "working"}}
	}}
	ag.Caps = agent.Capabilities{UsageEvents: true, Interrupt: true}
	ws, store := newRepo(t)
	e := New(Config{Agents: singleAgent(ag), Store: store, Workspace: ws, Model: "m"})
	t.Cleanup(func() { e.Close() })
	ctx := context.Background()

	stage := session(5, "a stage session", domain.StageImplement)
	createSession(t, store, stage)
	if err := e.SwitchSessionModel(ctx, stage.ID, "opencode", "openai/gpt-5"); err == nil {
		t.Error("a session in the workflow was given a session model")
	}

	f := freeformSession(6, "busy session")
	createSession(t, store, f)
	for _, bad := range [][2]string{{"nonesuch", "m"}, {"opencode", ""}, {"claude", "gpt-5"}, {"claude", "claude-haiku-4.5"}} {
		if err := e.SwitchSessionModel(ctx, f.ID, bad[0], bad[1]); err == nil {
			t.Errorf("switching to %s/%q was accepted", bad[0], bad[1])
		}
	}
	ff, err := e.OpenFreeform(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	if err := ff.Send(ctx, "go slowly"); err != nil {
		t.Fatal(err)
	}
	if err := e.SwitchSessionModel(ctx, f.ID, "opencode", "openai/gpt-5"); !errors.Is(err, ErrSessionBusy) {
		t.Errorf("a switch mid-turn = %v, want ErrSessionBusy", err)
	}
	row, err := store.GetSession(ctx, f.ID)
	if err != nil {
		t.Fatal(err)
	}
	if row.SessionBackend != "" || row.SessionModel != "" {
		t.Errorf("a refused switch was stored anyway: %q/%q", row.SessionBackend, row.SessionModel)
	}
}

// TestASessionStartsFromItsWholeOpeningMessage: the message a session was
// started with is its first turn verbatim, every line of it — the session
// itself keeps only a title, which is what a multi-line opening used to be
// cut down to.
func TestASessionStartsFromItsWholeOpeningMessage(t *testing.T) {
	r := recordingAgent()
	ws, store := newRepo(t)
	e := New(Config{Agents: singleAgent(r), Store: store, Workspace: ws, Model: "m"})
	t.Cleanup(func() { e.Close() })
	ctx := context.Background()

	opening := "The retry test flakes on CI.\n\nFind out why, and keep the fix small."
	f := freeformSession(7, "The retry test flakes on CI")
	createSession(t, store, f)
	ff, err := e.OpenFreeform(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	if err := ff.KickoffWith(ctx, opening); err != nil {
		t.Fatal(err)
	}
	waitFreeformIdle(t, ff)
	if got := transcriptText(ff.Snapshot()); !strings.Contains(got, "keep the fix small") {
		t.Errorf("the opening message was cut short:\n%s", got)
	}
}

// TestAClosedSessionKeepsItsConversation: a session that ended — landed,
// handed off, continued as a spec — is still the record of what was said
// about its work, so its conversation stays readable on the
// closed session, with what became of it, here and after a restart.
func TestAClosedSessionKeepsItsConversation(t *testing.T) {
	ws, store := newRepo(t)
	ctx := context.Background()
	f := freeformSession(30, "closed but not forgotten")
	createSession(t, store, f)

	e1 := New(Config{Agents: singleAgent(agent.NewFake("Added pty.go.")), Store: store, Workspace: ws, Model: "m", Persist: true})
	ff, err := e1.OpenFreeform(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	if err := ff.Send(ctx, "drop the leaked pty fd"); err != nil {
		t.Fatal(err)
	}
	waitFreeformIdle(t, ff)
	if err := ff.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CloseSession(ctx, f.ID, "t"); err != nil {
		t.Fatal(err)
	}
	if e1.Freeform(f.ID) != nil {
		t.Fatal("a closed session is still open in the engine")
	}
	snap, ok := e1.FreeformHistory(f.ID)
	if !ok || !strings.Contains(transcriptText(snap), "drop the leaked pty fd") {
		t.Fatalf("the closed session's conversation is not readable (ok=%v):\n%s", ok, transcriptText(snap))
	}
	if err := e1.Close(); err != nil {
		t.Fatal(err)
	}

	e2 := New(Config{Agents: singleAgent(recordingAgent()), Store: store, Workspace: ws, Model: "m", Persist: true})
	t.Cleanup(func() { e2.Close() })
	if err := e2.Restore(ctx); err != nil {
		t.Fatal(err)
	}
	if e2.Freeform(f.ID) != nil {
		t.Error("a closed session came back open after a restart")
	}
	snap, ok = e2.FreeformHistory(f.ID)
	if !ok || !strings.Contains(transcriptText(snap), "drop the leaked pty fd") || !strings.Contains(transcriptText(snap), "Added pty.go.") {
		t.Errorf("the closed session's conversation did not survive a restart (ok=%v):\n%s", ok, transcriptText(snap))
	}
}

// catalogAgent wraps a fake with its own model answer and counts the
// asks, so a test can watch the catalog cache work.
type catalogAgent struct {
	*agent.Fake
	mu     sync.Mutex
	calls  int
	models []string
	// gate, when set, holds every ask open until it is closed
	gate chan struct{}
}

func (c *catalogAgent) ModelCatalog(ctx context.Context) ([]string, error) {
	c.mu.Lock()
	c.calls++
	gate := c.gate
	c.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.models, nil
}

// answer sets what the agent says it offers from its next ask on.
func (c *catalogAgent) answer(models ...string) {
	c.mu.Lock()
	c.models = models
	c.mu.Unlock()
}

// asked is how many times the agent has been asked so far.
func (c *catalogAgent) asked() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

// TestSessionModelChoicesWithoutAnAgent: nil-safe on every axis — no
// profiles, no agent, no probe — and still offers the model a session on
// the agent is pinned to, the first-run preselection.
func TestSessionModelChoicesWithoutAnAgent(t *testing.T) {
	old := agent.ClaudeModelCatalog
	t.Cleanup(func() { agent.ClaudeModelCatalog = old })
	agent.ClaudeModelCatalog = func(context.Context, string) ([]string, error) {
		return nil, errors.New("no claude CLI in this test")
	}
	e := &Engine{cfg: Config{Model: "fallback"}}
	if got := e.SessionModelChoices(context.Background(), "claude"); !slices.Equal(got, []string{"sonnet"}) {
		t.Errorf("choices = %v, want the pinned [sonnet]", got)
	}
}

// TestClaudeModelsAreListedInThePicker: a workspace whose profiles name no
// claude model still lists claude's models in the picker — the claude
// CLI's own answer about itself (a list_models control request a
// stream-json child answers without a turn), the same offer copilot and
// opencode pickers give. Skips where the CLI is not installed, like any
// probe that needs a binary.
func TestClaudeModelsAreListedInThePicker(t *testing.T) {
	bin, ok := agentcli.Binary("claude")
	if !ok {
		t.Skip("claude is not a known backend")
	}
	if _, err := exec.LookPath(bin); err != nil {
		t.Skip("claude CLI not installed")
	}
	claude, err := agent.NewClaudeCode(bin)
	if err != nil {
		t.Skipf("claude CLI unusable: %v", err)
	}
	t.Cleanup(func() { _ = claude.Close() })
	e := &Engine{cfg: Config{Agents: map[string]agent.Agent{"claude": claude}, Model: "fallback"}}

	got := e.SessionModelChoices(context.Background(), "claude")
	if len(got) == 0 {
		t.Errorf("claude choices = %v, want the claude CLI's own models listed", got)
	}
}

// TestSessionModelCatalogCachesTheAsk: the probe is a subprocess or RPC
// read a picker repeats, so the answer — including a backend's refusal to
// answer — is trusted for its TTL. Past it the old answer is still served
// at once while one refresh asks again in the background, and a caller
// that stops waiting gets nothing but does not stop the probe: its answer
// is cached for the next caller.
func TestSessionModelCatalogCachesTheAsk(t *testing.T) {
	e, _, _, _ := sessionModelEngine(t)
	ag := &catalogAgent{Fake: agent.NewFake("ok")}
	ag.Caps = agent.Capabilities{ReadOnlyEnforce: true}
	ag.answer("fake-large")
	e.cfg.Agents["fake"] = ag
	e.cfg.Agents[""] = ag
	ctx := context.Background()

	if _, ok := e.SessionModelCatalog(ctx, "fake"); !ok {
		t.Fatal("the staged agent's catalog was not offered")
	}
	if n := ag.asked(); n != 1 {
		t.Fatalf("the agent was asked %d times for the first read", n)
	}
	if _, ok := e.SessionModelCatalog(ctx, "fake"); !ok || ag.asked() != 1 {
		t.Errorf("a repeat ask re-probed (ok=%v, calls=%d): the cache is not doing its job", ok, ag.asked())
	}

	// past the TTL the old answer comes back at once, and the agent is
	// asked again behind it — once, however many callers read meanwhile
	ag.answer()
	oldNow := catalogNow
	catalogNow = func() time.Time { return oldNow().Add(6 * time.Minute) }
	t.Cleanup(func() { catalogNow = oldNow })
	if ids, ok := e.SessionModelCatalog(ctx, "fake"); !ok || !slices.Equal(ids, []string{"fake-large"}) {
		t.Errorf("past the TTL the read waited or lost the old answer (ids=%v, ok=%v)", ids, ok)
	}
	waitCatalog(t, e, "fake", false)
	if n := ag.asked(); n != 2 {
		t.Errorf("the refresh asked %d times in all, want 2", n)
	}
	// the refusal it brought back is cached negative for its own span
	if _, ok := e.SessionModelCatalog(ctx, "fake"); ok || ag.asked() != 2 {
		t.Errorf("a refusal was not cached (ok=%v, calls=%d)", ok, ag.asked())
	}

	// a caller that stops waiting goes without, and the probe it started
	// still answers the next caller from the cache
	other := &catalogAgent{Fake: agent.NewFake("ok"), gate: make(chan struct{})}
	other.answer("other-large")
	e.cfg.Agents["other"] = other
	short, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel()
	if ids, ok := e.SessionModelCatalog(short, "other"); ok || ids != nil {
		t.Errorf("a caller past its deadline was handed a catalog (ids=%v, ok=%v)", ids, ok)
	}
	close(other.gate)
	waitCatalog(t, e, "other", true)
	if _, ok := e.SessionModelCatalog(ctx, "other"); !ok || other.asked() != 1 {
		t.Errorf("the probe a short caller started was not kept (ok=%v, calls=%d)", ok, other.asked())
	}
}

// TestWarmModelCatalogsAsksAheadOfTheFirstRead: warming asks each backend
// in the background, so the first read finds the answer already cached.
func TestWarmModelCatalogsAsksAheadOfTheFirstRead(t *testing.T) {
	e, _, _, _ := sessionModelEngine(t)
	ag := &catalogAgent{Fake: agent.NewFake("ok")}
	ag.answer("fake-large")
	e.cfg.Agents["fake"] = ag
	e.WarmModelCatalogs("fake")
	waitCatalog(t, e, "fake", true)
	if _, ok := e.SessionModelCatalog(context.Background(), "fake"); !ok || ag.asked() != 1 {
		t.Errorf("the first read after warming re-probed (ok=%v, calls=%d)", ok, ag.asked())
	}
}

// TestSessionModelCatalogJoinsTheAskUnderWay: a read that finds a probe
// already running (the workspace's warm-up) waits for it instead of starting
// the backend's CLI a second time.
func TestSessionModelCatalogJoinsTheAskUnderWay(t *testing.T) {
	e, _, _, _ := sessionModelEngine(t)
	ag := &catalogAgent{Fake: agent.NewFake("ok"), gate: make(chan struct{})}
	ag.answer("fake-large")
	e.cfg.Agents["fake"] = ag
	e.WarmModelCatalogs("fake")
	deadline := time.Now().Add(5 * time.Second)
	for ag.asked() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	got := make(chan bool, 1)
	go func() {
		_, ok := e.SessionModelCatalog(context.Background(), "fake")
		got <- ok
	}()
	// the read is waiting on the warm-up's probe, not asking itself
	time.Sleep(50 * time.Millisecond)
	if n := ag.asked(); n != 1 {
		t.Fatalf("a read during the warm-up asked again: %d asks", n)
	}
	close(ag.gate)
	if ok := <-got; !ok {
		t.Error("the read that joined the warm-up got no catalog")
	}
	if n := ag.asked(); n != 1 {
		t.Errorf("the agent was asked %d times, want once", n)
	}
}

// TestClosingStopsTheCatalogProbes: a probe runs on the engine's own
// context, not its caller's, so closing the workspace cancels one still under
// way and waits for it — its process group goes with the workspace instead of
// outliving it.
func TestClosingStopsTheCatalogProbes(t *testing.T) {
	e, _, _, _ := sessionModelEngine(t)
	ag := &catalogAgent{Fake: agent.NewFake("ok"), gate: make(chan struct{})}
	ag.answer("fake-large")
	e.cfg.Agents["fake"] = ag
	e.WarmModelCatalogs("fake")
	deadline := time.Now().Add(5 * time.Second)
	for ag.asked() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	stopped := make(chan struct{})
	go func() {
		e.stopCatalogProbes()
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("closing waited on a probe it never cancelled")
	}
	e.catalogMu.Lock()
	running := len(e.catalogAsk)
	e.catalogMu.Unlock()
	if running != 0 {
		t.Errorf("%d probes still under way after closing", running)
	}
	// and nothing new is asked once the workspace is closing
	if _, ok := e.SessionModelCatalog(context.Background(), "other"); ok {
		t.Error("a closed workspace started a probe")
	}
}

// waitCatalog waits until backend's cached answer says ok and no refresh
// of it is still running.
func waitCatalog(t *testing.T, e *Engine, backend string, ok bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		e.catalogMu.Lock()
		c, had := e.modelCatalog[backend]
		busy := e.catalogAsk[backend] != nil
		e.catalogMu.Unlock()
		if had && c.ok == ok && !busy {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("%s's catalog never settled at ok=%v", backend, ok)
}

// TestSessionModelCatalogAsksOpencodeWithoutStartingIt: opencode answers
// without an adapter to start — its no-adapter probe is asked directly,
// rebindable like every seam the engine reads — so a picker offers its
// catalog on a workspace that runs none of it, and the probe spawns nothing
// here.
func TestSessionModelCatalogAsksOpencodeWithoutStartingIt(t *testing.T) {
	var starts atomic.Int32
	e := New(Config{
		Agents: map[string]agent.Agent{},
		StartAgent: func(string) (agent.Agent, error) {
			starts.Add(1)
			return nil, errors.New("not installed")
		},
		Model: "fallback",
	})
	t.Cleanup(func() { e.Close() })
	old := agent.OpencodeModelCatalog
	t.Cleanup(func() { agent.OpencodeModelCatalog = old })
	agent.OpencodeModelCatalog = func(context.Context, string) ([]string, error) {
		return []string{"opencode/claude-sonnet-5-5", "opencode/gpt-5"}, nil
	}

	ids, ok := e.SessionModelCatalog(context.Background(), "opencode")
	if !ok || !slices.Equal(ids, []string{"opencode/claude-sonnet-5-5", "opencode/gpt-5"}) {
		t.Fatalf("opencode catalog = %v (ok=%v), want the probe's own ids", ids, ok)
	}
	if starts.Load() != 0 {
		t.Errorf("the probe started a backend to ask it")
	}
}

// TestSessionModelCatalogAsksClaudeWithoutStartingIt: claude answers without
// an adapter to start — its no-adapter probe is asked directly, rebindable
// like opencode's — so a picker offers the CLI's own models on a workspace whose
// profiles name no claude model, and the probe spawns nothing here.
func TestSessionModelCatalogAsksClaudeWithoutStartingIt(t *testing.T) {
	var starts atomic.Int32
	e := New(Config{
		Agents: map[string]agent.Agent{},
		StartAgent: func(string) (agent.Agent, error) {
			starts.Add(1)
			return nil, errors.New("not installed")
		},
		Model: "fallback",
	})
	t.Cleanup(func() { e.Close() })
	old := agent.ClaudeModelCatalog
	t.Cleanup(func() { agent.ClaudeModelCatalog = old })
	agent.ClaudeModelCatalog = func(context.Context, string) ([]string, error) {
		return []string{"sonnet", "claude-sonnet-5-5", "haiku"}, nil
	}

	ids, ok := e.SessionModelCatalog(context.Background(), "claude")
	if !ok || !slices.Equal(ids, []string{"sonnet", "claude-sonnet-5-5", "haiku"}) {
		t.Fatalf("claude catalog = %v (ok=%v), want the probe's own ids", ids, ok)
	}
	if starts.Load() != 0 {
		t.Errorf("the probe started a backend to ask it")
	}
}

// TestASessionOpeningCarriesItsAttachedImage: an image attached to a
// session's first message rides that turn natively and shows on the user's
// line in the thread.
func TestASessionOpeningCarriesItsAttachedImage(t *testing.T) {
	r := recordingAgent()
	r.Caps.Images = true
	unregister := agent.RegisterCapabilities("fake", r.Caps)
	defer unregister()
	ws, store := newRepo(t)
	e := New(Config{Agents: singleAgent(r), Store: store, Workspace: ws, Model: "m"})
	t.Cleanup(func() { e.Close() })
	ctx := context.Background()

	ref := putTestImage(t, e)
	opening := "What is wrong here?\n\n" + attachment.Link(attachment.Ref{ID: ref.ID, Name: ref.Name, MediaType: ref.MediaType, Size: ref.Size})
	f := freeformSession(8, "What is wrong here?")
	createSession(t, store, f)
	ff, err := e.OpenFreeform(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	if err := ff.KickoffWith(ctx, opening); err != nil {
		t.Fatal(err)
	}
	waitFreeformIdle(t, ff)
	var got []AttachmentRef
	for _, m := range ff.Snapshot().Transcript {
		if m.Author == AuthorUser {
			got = m.Images
		}
	}
	if len(got) != 1 || got[0].ID != ref.ID {
		t.Fatalf("the opening line's images = %+v, want %+v", got, ref)
	}
}

// TestASessionRunsOnTheModelItNamed: a freeform session that names its own
// agent and model runs on them, not on the workspace default — and an
// agent the workspace did not start is started for it, once.
func TestASessionRunsOnTheModelItNamed(t *testing.T) {
	e, claude, opencode, starts := sessionModelEngine(t)
	ctx := context.Background()

	f := freeformSession(1, "tidy the help text")
	f.SessionBackend, f.SessionModel = "opencode", "openai/gpt-5"
	createSession(t, e.cfg.Store, f)
	if _, err := e.OpenFreeform(ctx, f); err != nil {
		t.Fatal(err)
	}
	if got := opencode.opts().Model; got != "openai/gpt-5" {
		t.Errorf("the session ran on model %q, want the openai/gpt-5 it named", got)
	}
	if claude.count() != 0 {
		t.Error("the default agent was started for a session that named its own agent")
	}

	g := freeformSession(2, "a second opencode session")
	g.SessionBackend, g.SessionModel = "opencode", "openai/gpt-5"
	createSession(t, e.cfg.Store, g)
	if _, err := e.OpenFreeform(ctx, g); err != nil {
		t.Fatal(err)
	}
	if n := starts.Load(); n != 1 {
		t.Errorf("opencode was started %d times for two sessions, want once", n)
	}
	if backend, model := e.SessionModel(g); backend != "opencode" || model != "openai/gpt-5" {
		t.Errorf("SessionModel = %s/%s, want opencode/openai/gpt-5", backend, model)
	}

	// A session that names nothing runs on the workspace default.
	h := freeformSession(3, "a default session")
	if backend, model := e.SessionModel(h); backend != "claude" || model != "claude-sonnet-5-5" {
		t.Errorf("SessionModel for a session naming nothing = %s/%s, want the default claude/claude-sonnet-5-5", backend, model)
	}
}

// TestAModelIsAlwaysNamed: gummi never hands an agent "no model", so it can
// always say which model runs. A named model is kept; else the workspace's
// default model on the default agent; else the first-run preselection for
// the agent, out of its catalog once the engine holds one.
func TestAModelIsAlwaysNamed(t *testing.T) {
	e := &Engine{cfg: Config{Backend: "claude", Model: "opus"}}
	if got := e.concreteModel("claude", "haiku"); got != "haiku" {
		t.Errorf("a named model became %q", got)
	}
	if got := e.concreteModel("claude", ""); got != "opus" {
		t.Errorf("the default agent ran %q, want the workspace's opus", got)
	}
	if got := e.concreteModel("copilot", ""); got != "claude-sonnet-5" {
		t.Errorf("copilot with no catalog ran %q, want its preselection", got)
	}
	e.modelCatalog = map[string]modelCatalogEntry{"copilot": {ids: []string{"gpt-5-mini", "o9"}, ok: true}}
	if got := e.concreteModel("copilot", ""); got != "gpt-5-mini" {
		t.Errorf("copilot ran %q, want the preselection its catalog offers", got)
	}
	e.cfg.Model = ""
	if b, m := e.DefaultChoice(); b != "claude" || m != "sonnet" {
		t.Errorf("DefaultChoice = %q/%q, want claude/sonnet", b, m)
	}
}
