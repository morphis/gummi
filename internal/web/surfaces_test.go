package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/coauthor"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/state"
	"github.com/morphis/gummi/internal/ui"
	"github.com/morphis/gummi/internal/ui/theme"
	"github.com/morphis/gummi/internal/webapi"
)

// boardHarness is a server over a whole workspace: a git repository, a
// workspace, a store, a worktree pool and an engine whose agent is the
// in-process fake — everything `gummi web` builds, with no network and no
// real agent anywhere.
// restarts counts the restarts the harness's server was asked for.
var restarts atomic.Int32

type workspaceHarness struct {
	*harness
	root  string
	store *state.Store
	eng   *engine.Engine
	ag    *agent.Fake
	c     *http.Client
}

// proposalJSON is the decomposition the fake architect hands back to an
// ingest pass.
const proposalJSON = `{"features":[` +
	`{"title":"Row loader","one_liner":"load the rows","source_refs":["§1"],"problem":"rows load slowly","acceptance":"fast","open_questions":["cache?"]},` +
	`{"title":"Row cache","one_liner":"cache the rows","source_refs":["§2"],"depends_on":["Row loader"],"problem":"repeat loads"}],` +
	`"coverage":[{"requirement":"load","feature":"Row loader","status":"mapped"},{"requirement":"offline","status":"unmapped","note":"not covered"}]}`

func newWorkspaceHarness(t *testing.T) *workspaceHarness {
	t.Helper()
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
	ag := &agent.Fake{
		Caps: agent.Capabilities{Interrupt: true, UsageEvents: true},
		Responder: func(_ agent.SessionOpts, msg string) []agent.Event {
			if strings.Contains(msg, "decompose it into a set") {
				return []agent.Event{
					{Kind: agent.EventMessage, Text: "Here it is:\n```gummi-propose\n" + proposalJSON + "\n```\n"},
					{Kind: agent.EventIdle},
				}
			}
			return []agent.Event{
				{Kind: agent.EventMessage, Text: "ack: " + strings.TrimSpace(msg)},
				{Kind: agent.EventUsage, Usage: agent.Usage{Credits: 1, OutputTokens: 4}},
				{Kind: agent.EventIdle},
			}
		},
	}
	eng := engine.New(engine.Config{
		Agents: map[string]agent.Agent{"": ag, "fake": ag, "claude": ag}, Store: store, Workspace: ws, Backend: "fake", Model: "fake-model",
	})
	t.Cleanup(func() { eng.Close() })

	shell := ui.NewShell(theme.GummiDark(), "v0-test")
	shell.Attach(store, ws)
	shell.AttachSessionLocks(state.NewSessionLocks(ws))
	shell.AttachEngine(eng)
	shell.SetEnvelope(500)
	shell.SetCopilotHint(false)
	shell.SetMotion(false)
	var publish atomic.Pointer[func(webapi.Change)]
	shell.SetChangeHook(func(c webapi.Change) {
		if p := publish.Load(); p != nil {
			(*p)(c)
		}
	})
	bridge := ui.NewHeadless(shell)
	go func() { _ = bridge.Run() }()
	t.Cleanup(bridge.Stop)

	devices, err := OpenDevices(filepath.Join(t.TempDir(), "web", "devices.json"), nil)
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, bridge: bridge, pairing: NewPairing(nil), devices: devices}
	srv, err := New(Options{
		Workspace: bridge, Devices: devices, Pairing: h.pairing, Repo: "demo", Host: "box", Version: "v0-test",
		Coalesce: 5 * time.Millisecond, Log: func(string, ...any) {},
		Restart: func() { restarts.Add(1) },
		Doctor: func(r *http.Request) webapi.Doctor {
			return webapi.Doctor{Ready: r.URL.Query().Get("deep") != "1", Checks: []webapi.DoctorCheck{{Name: "repo", Status: "ok", Detail: "git repository"}}}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	pub := srv.Publish
	publish.Store(&pub)
	h.srv = srv
	h.http = httptestServer(t, srv)
	b := &workspaceHarness{harness: h, root: root, store: store, eng: eng, ag: ag}
	b.c = h.client()
	h.pair(b.c, "Simon")
	return b
}

// call is h.do with a JSON body built from v, decoding the answer into out.
func (b *workspaceHarness) call(method, path string, v, out any) int {
	b.t.Helper()
	body := ""
	if v != nil {
		raw, err := json.Marshal(v)
		if err != nil {
			b.t.Fatal(err)
		}
		body = string(raw)
	}
	req, err := http.NewRequest(method, b.http.URL+path, strings.NewReader(body))
	if err != nil {
		b.t.Fatal(err)
	}
	if method != http.MethodGet {
		req.Header.Set("Origin", b.http.URL)
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := b.c.Do(req)
	if err != nil {
		b.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			b.t.Fatalf("%s %s: decoding %q: %v", method, path, raw, err)
		}
	}
	return res.StatusCode
}

// must is call, failing the test on any status but want.
func (b *workspaceHarness) must(want int, method, path string, v, out any) {
	b.t.Helper()
	var raw json.RawMessage
	got := b.call(method, path, v, &raw)
	if got != want {
		b.t.Fatalf("%s %s = %d, want %d: %s", method, path, got, want, raw)
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			b.t.Fatal(err)
		}
	}
}

// session mints a session straight into the store and has the workspace read it.
func (b *workspaceHarness) session(num int, title string, stage domain.Stage) domain.Session {
	b.t.Helper()
	slug, err := domain.Slugify(title)
	if err != nil {
		b.t.Fatal(err)
	}
	f := domain.Session{
		ID: domain.SessionID(fmt.Sprintf("FD-%03d", num)), Num: num, Title: title, Slug: slug,
		Kind: domain.KindFeature, Stage: stage,
	}
	if err := b.store.CreateSession(context.Background(), &f); err != nil {
		b.t.Fatal(err)
	}
	b.reload()
	return f
}

func (b *workspaceHarness) reload() {
	b.t.Helper()
	if err := b.bridge.Reload(context.Background()); err != nil {
		b.t.Fatal(err)
	}
}

func TestSettingsNameThroughTheWorkspace(t *testing.T) {
	b := newWorkspaceHarness(t)
	var got webapi.Settings
	b.must(http.StatusOK, http.MethodPut, "/api/settings", webapi.SettingsRequest{Name: " east "}, &got)
	if got.Name != "east" || got.MaxName == 0 {
		t.Fatalf("settings = %+v", got)
	}
	var workspace webapi.Workspace
	b.must(http.StatusOK, http.MethodGet, "/api/workspace", nil, &workspace)
	if workspace.Name != "east" {
		t.Fatalf("workspace name = %q", workspace.Name)
	}
	if code := b.call(http.MethodPut, "/api/settings", webapi.SettingsRequest{Name: strings.Repeat("x", 99)}, nil); code != http.StatusBadRequest {
		t.Fatalf("a too long name = %d, want 400", code)
	}
}

// The co-authors set from the page are the workspace's config, and what
// this process's commits name from then on.
func TestCoAuthorsThroughTheWorkspace(t *testing.T) {
	b := newWorkspaceHarness(t)
	t.Cleanup(func() { coauthor.UseCoAuthors(nil) })
	var got webapi.Settings
	b.must(http.StatusOK, http.MethodGet, "/api/settings", nil, &got)
	if got.CoAuthors == nil || len(got.CoAuthors) != 0 || got.MaxCoAuthors == 0 {
		t.Fatalf("settings before = %+v", got)
	}
	want := []string{"Ada Lovelace <ada@example.com>", "Grace Hopper <grace@example.com>"}
	b.must(http.StatusOK, http.MethodPut, "/api/settings/coauthors",
		webapi.CoAuthorsRequest{CoAuthors: []string{" Ada Lovelace <ada@example.com> ", "Co-authored-by: Grace Hopper <grace@example.com>"}}, &got)
	if !slices.Equal(got.CoAuthors, want) || !slices.Equal(coauthor.CoAuthors(), want) {
		t.Fatalf("co-authors = %q, in use %q", got.CoAuthors, coauthor.CoAuthors())
	}
	raw, err := os.ReadFile(filepath.Join(b.root, ".gummi", "config.yaml"))
	if err != nil || !strings.Contains(string(raw), "- Grace Hopper <grace@example.com>") {
		t.Fatalf("the workspace config = %q, %v", raw, err)
	}
	if code := b.call(http.MethodPut, "/api/settings/coauthors", webapi.CoAuthorsRequest{CoAuthors: []string{"nobody"}}, nil); code != http.StatusBadRequest {
		t.Fatalf("a co-author with no email = %d, want 400", code)
	}
	b.must(http.StatusOK, http.MethodPut, "/api/settings/coauthors", webapi.CoAuthorsRequest{}, &got)
	if len(got.CoAuthors) != 0 || len(coauthor.CoAuthors()) != 0 {
		t.Fatalf("after clearing = %q, in use %q", got.CoAuthors, coauthor.CoAuthors())
	}
}

func TestDoctorThroughTheWorkspace(t *testing.T) {
	b := newWorkspaceHarness(t)
	var d webapi.Doctor
	b.must(http.StatusOK, http.MethodGet, "/api/doctor", nil, &d)
	if !d.Ready || len(d.Checks) != 1 || d.Checks[0].Name != "repo" || d.Checks[0].Status != "ok" {
		t.Fatalf("doctor = %+v", d)
	}
	// the deep run spends model turns: never on a GET, which passes no
	// same-origin check, and never on a write from another origin
	if got := b.call(http.MethodGet, "/api/doctor?deep=1", nil, nil); got != http.StatusMethodNotAllowed {
		t.Fatalf("GET ?deep=1 = %d, want 405", got)
	}
	if res, _ := b.do(b.c, http.MethodPost, "/api/doctor?deep=1", "{}", "Origin", "http://evil.example"); res.StatusCode != http.StatusForbidden {
		t.Fatalf("a cross-origin deep run = %d, want 403", res.StatusCode)
	}
	b.must(http.StatusOK, http.MethodPost, "/api/doctor?deep=1", nil, &d)
	if d.Ready {
		t.Fatal("?deep=1 did not reach the checklist's builder")
	}
}

func TestRestartThroughTheWorkspace(t *testing.T) {
	b := newWorkspaceHarness(t)
	before := restarts.Load()
	// a write from another origin must not restart the server
	if res, _ := b.do(b.c, http.MethodPost, "/api/restart", "{}", "Origin", "http://evil.example"); res.StatusCode != http.StatusForbidden {
		t.Fatalf("a cross-origin restart = %d, want 403", res.StatusCode)
	}
	if restarts.Load() != before {
		t.Fatal("a refused restart reached the host")
	}
	b.must(http.StatusAccepted, http.MethodPost, "/api/restart", nil, nil)
	if got := restarts.Load() - before; got != 1 {
		t.Fatalf("restarts asked of the host = %d, want 1", got)
	}
}

func httptestServer(t *testing.T, srv *Server) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(srv.Handler())
	t.Cleanup(func() {
		srv.Close()
		s.Close()
	})
	return s
}
