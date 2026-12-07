package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/state"
	"github.com/morphis/gummi/internal/ui"
	"github.com/morphis/gummi/internal/ui/theme"
	"github.com/morphis/gummi/internal/web"
	"github.com/morphis/gummi/internal/webclient"
)

func startTestWebServer(t *testing.T, openAccess bool) (ws state.Workspace, srv *web.Server, ts *httptest.Server, pairing *web.Pairing, devices *web.Devices) {
	t.Helper()
	root := t.TempDir()
	ws, err := state.Init(root)
	if err != nil {
		t.Fatal(err)
	}
	store, err := state.OpenStore(ws.DBFile())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	fake := agent.NewFake("ok")
	eng := engine.New(engine.Config{
		Agents:    map[string]agent.Agent{"fake": fake, "": fake},
		Store:     store,
		Workspace: ws,
		Backend:   "fake",
		Persist:   true,
	})
	t.Cleanup(func() { _ = eng.Close() })

	th, _ := theme.ByName("dark")
	sh := ui.NewShell(th, "test")
	sh.Attach(store, ws)
	sh.AttachEngine(eng)
	sh.SetCopilotHint(false)
	sh.SetMotion(false)
	bridge := ui.NewHeadless(sh)
	go func() { _ = bridge.Run() }()
	t.Cleanup(bridge.Stop)

	devices, err = web.OpenDevices(filepath.Join(ws.WebDir(), "devices.json"), nil)
	if err != nil {
		t.Fatal(err)
	}
	pairing = web.NewPairing(nil)
	srv, err = web.New(web.Options{
		Workspace:  bridge,
		Devices:    devices,
		Pairing:    pairing,
		Repo:       "demo",
		Host:       "box",
		Version:    "test",
		WebDir:     ws.WebDir(),
		OpenAccess: openAccess,
		Coalesce:   10 * time.Millisecond,
		Log:        func(string, ...any) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	sh.SetChangeHook(srv.Publish)
	ts = httptest.NewServer(srv.Handler())
	t.Cleanup(func() {
		srv.Close()
		ts.Close()
	})
	return ws, srv, ts, pairing, devices
}

func TestEnsureAttachedAuthOpenAccess(t *testing.T) {
	ws, _, ts, _, _ := startTestWebServer(t, true)
	addr := strings.TrimPrefix(ts.URL, "http://")
	client, err := webclient.New(webclient.Config{Addr: addr, HTTPClient: ts.Client(), StreamClient: ts.Client()})
	if err != nil {
		t.Fatal(err)
	}
	tokens := webclient.NewTokenStore(filepath.Join(t.TempDir(), "tui-tokens.json"))
	var out bytes.Buffer
	if err := ensureAttachedAuth(context.Background(), client, tokens, ws.Root, strings.NewReader(""), &out); err != nil {
		t.Fatalf("ensureAttachedAuth(open): %v", err)
	}
	if out.Len() != 0 {
		t.Errorf("open access printed unexpected prompt: %q", out.String())
	}
}

func TestEnsureAttachedAuthPairsOnceAndRemembers(t *testing.T) {
	ws, _, ts, pairing, devices := startTestWebServer(t, false)
	code, _, err := pairing.Mint()
	if err != nil {
		t.Fatal(err)
	}
	addr := strings.TrimPrefix(ts.URL, "http://")
	tokens := webclient.NewTokenStore(filepath.Join(t.TempDir(), "tui-tokens.json"))

	// First attach: redeems startup code and persists token.
	c1, err := webclient.New(webclient.Config{Addr: addr, HTTPClient: ts.Client(), StreamClient: ts.Client()})
	if err != nil {
		t.Fatal(err)
	}
	var out1 bytes.Buffer
	if err := ensureAttachedAuth(context.Background(), c1, tokens, ws.Root, strings.NewReader(code+"\nAlice\n"), &out1); err != nil {
		t.Fatalf("first attach: %v", err)
	}
	if tok := tokens.Get(ws.Root, c1.HostOrigin()); tok == "" {
		t.Fatal("first attach did not persist device token")
	}
	devs := devices.List()
	if len(devs) != 1 || devs[0].Person != "Alice" || !strings.Contains(devs[0].Name, "TUI") {
		t.Errorf("paired devices = %+v, want Alice on *TUI", devs)
	}

	// Second attach: uses remembered token with zero prompt.
	c2, err := webclient.New(webclient.Config{Addr: addr, HTTPClient: ts.Client(), StreamClient: ts.Client()})
	if err != nil {
		t.Fatal(err)
	}
	var out2 bytes.Buffer
	if err := ensureAttachedAuth(context.Background(), c2, tokens, ws.Root, strings.NewReader(""), &out2); err != nil {
		t.Fatalf("second attach: %v", err)
	}
	if out2.Len() != 0 {
		t.Errorf("second attach prompted unexpectedly: %q", out2.String())
	}
}

func TestEnsureAttachedAuthWaitsForApprovalWhenAnotherDeviceExists(t *testing.T) {
	ws, _, ts, pairing, devices := startTestWebServer(t, false)
	addr := strings.TrimPrefix(ts.URL, "http://")

	// Pair a first browser device so a subsequent CLI/browser-requested code
	// enters pending approval.
	bootCode, _, err := pairing.Mint()
	if err != nil {
		t.Fatal(err)
	}
	browser, err := webclient.New(webclient.Config{
		Addr:         addr,
		UserAgent:    "Mozilla/5.0 (Macintosh) Chrome/130.0",
		HTTPClient:   ts.Client(),
		StreamClient: ts.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := browser.Pair(context.Background(), bootCode, "Alice"); err != nil {
		t.Fatalf("browser pair: %v", err)
	}

	// Mint a second code via CLI origin so the attaching TUI waits for approval.
	cliCode, _, err := pairing.MintFor("")
	if err != nil {
		t.Fatal(err)
	}

	tuiClient, err := webclient.New(webclient.Config{Addr: addr, HTTPClient: ts.Client(), StreamClient: ts.Client()})
	if err != nil {
		t.Fatal(err)
	}
	tokens := webclient.NewTokenStore(filepath.Join(t.TempDir(), "tui-tokens.json"))

	// Approve the pending TUI device from the paired browser as soon as it appears.
	go func() {
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			for _, d := range devices.List() {
				if d.Status == web.StatusPending {
					req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, ts.URL+"/api/devices/"+d.ID+"/approve", nil)
					req.Header.Set("Origin", ts.URL)
					req.AddCookie(&http.Cookie{Name: "gummi_web", Value: browser.Token()})
					res, err := ts.Client().Do(req)
					if err == nil {
						_ = res.Body.Close()
						return
					}
				}
			}
			time.Sleep(15 * time.Millisecond)
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var out bytes.Buffer
	if err := ensureAttachedAuth(ctx, tuiClient, tokens, ws.Root, strings.NewReader(cliCode+"\nBob\n"), &out); err != nil {
		t.Fatalf("pending attach failed: %v\noutput: %s", err, out.String())
	}
	if !strings.Contains(out.String(), "waiting for approval") {
		t.Errorf("expected waiting message, got %q", out.String())
	}
	if tok := tokens.Get(ws.Root, tuiClient.HostOrigin()); tok == "" {
		t.Error("approved TUI token was not persisted")
	}
}
