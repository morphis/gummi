package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/state"
	"github.com/morphis/gummi/internal/ui"
	"github.com/morphis/gummi/internal/ui/theme"
	"github.com/morphis/gummi/internal/webapi"
)

// cardBoard is the server over a real workspace: a git repository with a
// gummi workspace, a store and an engine on the fake agent —
// the workspace `gummi web` builds, minus the terminal.
type sessionWorkspace struct {
	*harness
	root      string
	ws        state.Workspace
	store     *state.Store
	eng       *engine.Engine
	shell     *ui.Shell
	workspace *ui.Bridge
	c         *http.Client
}

// newCardBoard builds the workspace; each setup runs on the Shell before its
// program starts and may hand back a change to the server's options.
func newSessionWorkspace(t *testing.T, ag agent.Agent, setup ...func(*ui.Shell) func(*Options)) *sessionWorkspace {
	t.Helper()
	// no test reaches a real opencode: a form read asks every installed
	// backend for its model catalog, and the opencode probe runs a CLI
	// when the workspace holds no adapter for it. The override names a
	// binary that is not there, so the probe fails fast and the picker
	// falls back to the profile ids — exactly what the assertions below
	// pin.
	t.Setenv("GUMMI_OPENCODE_BIN", "opencode-not-in-this-test")
	root, err := filepath.EvalSymlinks(t.TempDir())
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
	eng := engine.New(engine.Config{
		Agents: map[string]agent.Agent{"": ag, ag.Name(): ag},
		Store:  store, Workspace: ws, Model: "fake-model", Persist: true,
	})
	t.Cleanup(func() { eng.Close() })

	shell := ui.NewShell(theme.GummiDark(), "v0-test")
	shell.Attach(store, ws)
	shell.AttachEngine(eng)
	shell.SetCopilotHint(false)
	shell.SetMotion(false)

	var mutate []func(*Options)
	for _, set := range setup {
		if m := set(shell); m != nil {
			mutate = append(mutate, m)
		}
	}
	var publish atomic.Pointer[func(webapi.Change)]
	shell.SetChangeHook(func(c webapi.Change) {
		if p := publish.Load(); p != nil {
			(*p)(c)
		}
	})
	bridge := ui.NewHeadless(shell)
	go func() { _ = bridge.Run() }()
	t.Cleanup(bridge.Stop)

	bh := &sessionWorkspace{root: root, ws: ws, store: store, eng: eng, shell: shell, workspace: bridge}
	bh.harness = newHarness(t, func(o *Options) {
		o.Workspace = bridge
		for _, m := range mutate {
			m(o)
		}
	})
	pub := bh.srv.Publish
	publish.Store(&pub)
	bh.c = bh.client()
	bh.pair(bh.c, "Simon")
	// the workspace's first row load
	deadline := time.Now().Add(10 * time.Second)
	for {
		var b webapi.Workspace
		if bh.call(http.MethodGet, "/api/workspace", nil, &b) == http.StatusOK && b.Rows != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the workspace never loaded")
		}
		time.Sleep(10 * time.Millisecond)
	}
	return bh
}

// call is a JSON request as the paired page makes it; it returns the
// status and decodes the body into out when given.
func (h *sessionWorkspace) call(method, path string, body any, out any) int {
	h.t.Helper()
	return h.callAs(h.c, method, path, body, out)
}

func (h *sessionWorkspace) callAs(c *http.Client, method, path string, body any, out any) int {
	h.t.Helper()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			h.t.Fatal(err)
		}
		rd = strings.NewReader(string(b))
	}
	req, err := http.NewRequest(method, h.http.URL+path, rd)
	if err != nil {
		h.t.Fatal(err)
	}
	if method != http.MethodGet {
		req.Header.Set("Origin", h.http.URL)
	}
	res, err := c.Do(req)
	if err != nil {
		h.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = res.Body.Close() }()
	raw, _ := io.ReadAll(res.Body)
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			h.t.Fatalf("%s %s: decoding %q: %v", method, path, raw, err)
		}
	}
	return res.StatusCode
}

// session reads a session, failing the test on anything but 200.
func (h *sessionWorkspace) session(id string) webapi.Session {
	h.t.Helper()
	var c webapi.Session
	if st := h.call(http.MethodGet, "/api/sessions/"+id, nil, &c); st != http.StatusOK {
		h.t.Fatalf("GET session %s: %d", id, st)
	}
	return c
}

// waitCard polls a session until ok accepts it.
func (h *sessionWorkspace) waitSession(id, what string, ok func(webapi.Session) bool) webapi.Session {
	h.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		var c webapi.Session
		st := h.call(http.MethodGet, "/api/sessions/"+id, nil, &c)
		if st == http.StatusOK && ok(c) {
			return c
		}
		if time.Now().After(deadline) {
			h.t.Fatalf("%s never happened to %s: %+v", what, id, c)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// create mints a session through POST /api/sessions.
func (h *sessionWorkspace) create(req webapi.CreateSessionRequest) webapi.Session {
	h.t.Helper()
	var c webapi.Session
	var e webapi.Error
	var raw json.RawMessage
	st := h.call(http.MethodPost, "/api/sessions", req, &raw)
	if st != http.StatusCreated {
		_ = json.Unmarshal(raw, &e)
		h.t.Fatalf("create %+v: %d %+v", req, st, e)
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		h.t.Fatal(err)
	}
	return c
}

// action runs a menu entry, failing on anything but 200.
func (h *sessionWorkspace) action(id, action string, req webapi.ActionRequest) webapi.Session {
	h.t.Helper()
	if req.Against == "" {
		// as the page does: against the decision it shows, if any
		if d := h.session(id).Decision; d != nil {
			req.Against = d.Against.Token
		}
	}
	var raw json.RawMessage
	st := h.call(http.MethodPost, "/api/sessions/"+id+"/actions/"+action, req, &raw)
	if st != http.StatusOK {
		h.t.Fatalf("action %s on %s: %d %s", action, id, st, raw)
	}
	var c webapi.Session
	_ = json.Unmarshal(raw, &c)
	return c
}

// feature reads a session's record straight from the store.
func (h *sessionWorkspace) record(id string) domain.Session {
	h.t.Helper()
	f, err := h.store.GetSession(context.Background(), domain.SessionID(id))
	if err != nil {
		h.t.Fatal(err)
	}
	return f
}

// option finds a decision's option by id.
func option(t *testing.T, d *webapi.Decision, id string) webapi.Option {
	t.Helper()
	if d == nil {
		t.Fatal("no decision open")
	}
	for _, o := range d.Options {
		if o.ID == id {
			return o
		}
	}
	t.Fatalf("decision %s has no option %q: %+v", d.Ref, id, d.Options)
	return webapi.Option{}
}

func errorOf(t *testing.T, raw json.RawMessage) webapi.Error {
	t.Helper()
	var e webapi.Error
	if err := json.Unmarshal(raw, &e); err != nil {
		t.Fatalf("not an error body: %s", raw)
	}
	return e
}
