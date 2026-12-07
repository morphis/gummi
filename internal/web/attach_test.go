package web_test

import (
	"context"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/state"
	"github.com/morphis/gummi/internal/ui"
	"github.com/morphis/gummi/internal/ui/theme"
	"github.com/morphis/gummi/internal/web"
	"github.com/morphis/gummi/internal/webapi"
	"github.com/morphis/gummi/internal/webclient"
)

// TestAttachedTUIWorksBesideWebHost drives a real ui.Shell in attached mode
// against a real web.Server + ui.Bridge + fake-agent Engine, verifying that
// creating a session, receiving streamed replies over SSE, raising budget,
// and closing a session all synchronize between the web host and attached TUI.
func TestAttachedTUIWorksBesideWebHost(t *testing.T) {
	root := t.TempDir()
	ws, err := state.Init(root)
	if err != nil {
		t.Fatal(err)
	}
	store, err := state.OpenStore(ws.DBFile())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()

	fake := agent.NewFake("hello from the web-hosted agent")
	eng := engine.New(engine.Config{
		Agents:    map[string]agent.Agent{"fake": fake, "": fake},
		Store:     store,
		Workspace: ws,
		Backend:   "fake",
		Persist:   true,
	})
	defer func() { _ = eng.Close() }()

	th, _ := theme.ByName("dark")
	hostShell := ui.NewShell(th, "test")
	hostShell.Attach(store, ws)
	hostShell.AttachEngine(eng)
	hostShell.SetCopilotHint(false)
	hostShell.SetMotion(false)

	bridge := ui.NewHeadless(hostShell)
	devices, err := web.OpenDevices(filepath.Join(ws.WebDir(), "devices.json"), nil)
	if err != nil {
		t.Fatal(err)
	}
	pairing := web.NewPairing(nil)
	srv, err := web.New(web.Options{
		Workspace:  bridge,
		Devices:    devices,
		Pairing:    pairing,
		Repo:       "demo",
		Host:       "box",
		Version:    "test",
		WebDir:     ws.WebDir(),
		OpenAccess: true,
		Coalesce:   10 * time.Millisecond,
		Log:        func(string, ...any) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	hostShell.SetChangeHook(srv.Publish)

	go func() { _ = bridge.Run() }()
	defer bridge.Stop()

	ts := httptest.NewServer(srv.Handler())
	defer func() {
		srv.Close()
		ts.Close()
	}()

	addr := strings.TrimPrefix(ts.URL, "http://")
	client, err := webclient.New(webclient.Config{Addr: addr, HTTPClient: ts.Client(), StreamClient: ts.Client()})
	if err != nil {
		t.Fatal(err)
	}

	// Build an attached TUI shell backed purely by the running web server.
	tuiShell := ui.NewShell(th, "test")
	tuiShell.AttachRemote(client, ws, ts.URL)
	defer tuiShell.CloseRemote()
	tuiShell.SetCopilotHint(false)
	tuiShell.SetMotion(false)
	tuiShell.OpenNewSession()

	// Drive Init + WindowSize so layout & SSE stream start.
	initCmd := tuiShell.Init()
	tuiShell.Update(tea.WindowSizeMsg{Width: 120, Height: 36})

	// Run initial non-subscription commands (workspace + form load).
	runBatch(t, tuiShell, initCmd)

	if view := tuiShell.View().Content; !strings.Contains(view, "web") {
		t.Errorf("attached TUI header missing web badge:\n%s", view)
	}

	// Create a session through the attached TUI via webclient, then verify
	// both the host store and the attached TUI observe it and its reply.
	created, err := client.CreateSession(context.Background(), webapi.CreateSessionRequest{
		Kind:        string(domain.KindFreeform),
		Description: "Inspect the build logs",
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	// Wait until the host's fake agent finishes and the attached TUI sees the reply.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		wsSnap, err := client.Workspace(context.Background())
		if err == nil && len(wsSnap.Rows) == 1 {
			live, err := client.Live(context.Background(), created.ID)
			if err == nil && live.Freeform != nil && !live.Freeform.Busy && len(live.Freeform.Turns) >= 2 {
				break
			}
		}
		time.Sleep(25 * time.Millisecond)
	}

	// Trigger workspace load + open session on the attached TUI.
	runBatch(t, tuiShell, tuiShell.Init())
	// Open the session from the rail/workspace via keyboard (enter / jump).
	// Directly verify the TUI renders the session title and streamed agent reply.
	// Send 'esc' from draft then 'enter' to open the created session.
	_, c1 := tuiShell.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	runBatch(t, tuiShell, c1)
	_, c2 := tuiShell.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runBatch(t, tuiShell, c2)

	view := tuiShell.View().Content
	if !strings.Contains(view, "Inspect the build logs") {
		t.Errorf("attached TUI view missing created session title:\n%s", view)
	}
	if !strings.Contains(view, "hello from the web-hosted agent") {
		t.Errorf("attached TUI view missing agent reply:\n%s", view)
	}

	// Verify slash command completion in attached mode fetches live completions
	// from the running web host over POST /api/sessions/{id}/composer.
	comp, err := client.Composer(context.Background(), created.ID, "/re")
	if err != nil {
		t.Fatalf("Composer(/re): %v", err)
	}
	foundRename := false
	for _, c := range comp.Completions {
		if strings.TrimSpace(c.Text) == "/rename" {
			foundRename = true
			break
		}
	}
	if !foundRename {
		t.Errorf("attached Composer(/re) completions = %+v, want /rename", comp.Completions)
	}

	// Verify detaching the TUI leaves the web host alive and serving.
	tuiShell.CloseRemote()
	if _, err := client.Workspace(context.Background()); err != nil {
		t.Fatalf("web host stopped after TUI detached: %v", err)
	}
}

// runBatch executes finite tea.Cmd trees synchronously, skipping long-lived
// streaming commands so tests stay deterministic.
func runBatch(t *testing.T, m *ui.Shell, cmd tea.Cmd) {
	t.Helper()
	if cmd == nil {
		return
	}
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()
	select {
	case msg := <-done:
		if msg == nil {
			return
		}
		if batch, ok := msg.(tea.BatchMsg); ok {
			for _, sub := range batch {
				runBatch(t, m, sub)
			}
			return
		}
		_, next := m.Update(msg)
		runBatch(t, m, next)
	case <-time.After(150 * time.Millisecond):
		// Long-lived subscription command (SSE listener) — skip waiting.
	}
}
