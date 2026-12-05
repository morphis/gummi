package driver

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/state"
	"github.com/morphis/gummi/internal/worktree"
)

// harness is one throwaway repository with a gummi workspace, and the
// engine a `gummi run` process would build over it.
type harness struct {
	t     *testing.T
	root  string
	ws    state.Workspace
	store *state.Store
	wt    *worktree.Manager
	fake  *sessionFake
	eng   *engine.Engine
	buf   *bytes.Buffer
}

func newHarness(t *testing.T, fake *sessionFake) *harness {
	t.Helper()
	root := gitRepo(t)
	ws, err := state.Init(root, root)
	if err != nil {
		t.Fatal(err)
	}
	store, err := state.OpenStore(ws.DBFile())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	wt, err := worktree.NewManager(context.Background(), root, root)
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, root: root, ws: ws, store: store, wt: wt, fake: fake, buf: &bytes.Buffer{}}
	fake.h = h
	h.newEngine()
	t.Cleanup(func() { fake.Close() })
	return h
}

// newEngine builds the engine a run process would.
func (h *harness) newEngine() {
	h.eng = engine.New(engine.Config{
		Agents: map[string]agent.Agent{"": h.fake, h.fake.Name(): h.fake},
		Store:  h.store, Worktrees: h.wt, Workspace: h.ws,
		Persist: true, Model: "test-model",
	})
	eng := h.eng
	h.t.Cleanup(func() { eng.Close() })
}

func (h *harness) driver(opts Options) *Driver {
	if opts.Timeout == 0 {
		opts.Timeout = 30 * time.Second
	}
	return New(h.eng, h.store, h.ws, h.buf, opts)
}

// run is `gummi run`.
func (h *harness) run(opts Options, prompt string) (Outcome, domain.Feature) {
	h.t.Helper()
	out, err := h.driver(opts).Run(context.Background(), prompt)
	if err != nil && out.Status != StatusError {
		h.t.Fatalf("Run: %v", err)
	}
	var f domain.Feature
	if out.ID != "" {
		if f, err = h.store.GetFeature(context.Background(), out.ID); err != nil {
			h.t.Fatal(err)
		}
	}
	return out, f
}

func (h *harness) events() []map[string]any {
	var out []map[string]any
	for _, line := range bytes.Split(bytes.TrimSpace(h.buf.Bytes()), []byte("\n")) {
		if len(line) == 0 {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal(line, &m); err != nil {
			h.t.Fatalf("bad NDJSON line %q: %v", line, err)
		}
		out = append(out, m)
	}
	return out
}

func (h *harness) eventKinds() []string {
	var out []string
	for _, e := range h.events() {
		out = append(out, e["event"].(string))
	}
	return out
}

// last returns the newest event of kind, or nil.
func (h *harness) last(kind string) map[string]any {
	evs := h.events()
	for i := len(evs) - 1; i >= 0; i-- {
		if evs[i]["event"] == kind {
			return evs[i]
		}
	}
	return nil
}

func gitRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) {
		t.Helper()
		if out, err := exec.CommandContext(context.Background(), "git",
			append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q", "-b", "main")
	git("config", "user.name", "t")
	git("config", "user.email", "t@e.invalid")
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", ".")
	git("commit", "-q", "-m", "init")
	return root
}

// --- the fake agent -----------------------------------------------------

// sessionFake answers a session. Its turns are scripted by first: what
// the first turn does (reply, ask, spend); later turns just acknowledge.
type sessionFake struct {
	*agent.Fake
	h *harness

	mu      sync.Mutex
	first   string // "reply" | "ask" | "spend"
	session []string
}

func newSessionFake(first string) *sessionFake {
	sf := &sessionFake{Fake: agent.NewFake(""), first: first}
	sf.Caps = agent.Capabilities{ClientTools: true, UsageEvents: true, Interrupt: true}
	sf.Responder = sf.respond
	// an answered ask_user carries its turn on, as a real backend's does
	sf.OnResolve = func(_, result string) []agent.Event { return say("ok: " + firstLine(result)) }
	return sf
}

func usage() agent.Event {
	return agent.Event{Kind: agent.EventUsage, Usage: agent.Usage{Credits: 2, Model: "m"}}
}

func toolCall(id, name string, args any) agent.Event {
	raw, _ := json.Marshal(args)
	return agent.Event{Kind: agent.EventClientToolCall, ToolCall: &agent.ToolCall{ID: id, Name: name, Args: raw}}
}

func say(text string) []agent.Event {
	return []agent.Event{usage(), {Kind: agent.EventMessage, Text: text}, {Kind: agent.EventIdle}}
}

func (sf *sessionFake) respond(_ agent.SessionOpts, msg string) []agent.Event {
	sf.mu.Lock()
	sf.session = append(sf.session, msg)
	turn := len(sf.session)
	sf.mu.Unlock()
	if turn > 1 {
		return say("ok: " + firstLine(msg))
	}
	switch sf.first {
	case "hang":
		// spends, then never goes idle: the drive times out on it
		return []agent.Event{usage()}
	case "spend":
		return []agent.Event{
			{Kind: agent.EventUsage, Usage: agent.Usage{Credits: 5000, Model: "m"}},
			{Kind: agent.EventMessage, Text: "that was expensive"},
			{Kind: agent.EventIdle},
		}
	case "ask":
		return []agent.Event{
			usage(),
			toolCall("a1", "ask_user", map[string]any{
				"question": "Which format?",
				"options":  []map[string]any{{"label": "json"}, {"label": "yaml"}},
			}),
		}
	}
	return say("done: " + firstLine(msg))
}
