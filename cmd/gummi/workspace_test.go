package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/morphis/gummi/internal/state"
	"github.com/morphis/gummi/internal/ui"
	"github.com/morphis/gummi/internal/ui/theme"
)

// boardRepo makes a one-commit git repo, chdirs into it, and keeps any
// agent backend from starting so a workspace built there stays static.
func workspaceRepo(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) {
		t.Helper()
		if out, err := exec.CommandContext(context.Background(), "git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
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
	t.Chdir(root)
	// No backend on PATH and none named: buildEngine leaves the workspace
	// static rather than starting a real agent.
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Dir(gitPath))
	t.Setenv("GUMMI_AGENT", "")
	t.Setenv("GUMMI_NOTIFY", "off")
	return root
}

// The TUI refuses to open over a web host, and says where the workspace is.
func TestRunWorkspaceNamesTheWebHostHoldingTheLock(t *testing.T) {
	root := workspaceRepo(t)
	ws, err := ensureWorkspace(root)
	if err != nil {
		t.Fatal(err)
	}
	release, err := state.AcquireInstance(ws, state.InstanceHolder{Host: state.HostWeb, URL: "http://127.0.0.1:7878", PID: 4411})
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	err = runWorkspace()
	if err == nil {
		t.Fatal("runBoard opened a second workspace over a web host")
	}
	want := "this workspace is served by gummi web at http://127.0.0.1:7878 ("
	if !strings.HasPrefix(err.Error(), want) || !strings.Contains(err.Error(), "pid 4411). Open it there, or stop it.") {
		t.Errorf("runBoard err = %q, want it to name the web host", err)
	}
}

// openBoard holds the lock and the holder record for as long as the host
// is open, and Close gives both back.
func TestOpenWorkspaceHoldsTheInstanceUntilClosed(t *testing.T) {
	root := workspaceRepo(t)
	h, err := openWorkspace(workspaceOpts{holder: state.InstanceHolder{Host: state.HostWeb, URL: "http://x"}})
	if err != nil {
		t.Fatal(err)
	}
	if h.shell == nil || h.store == nil {
		t.Fatalf("host missing parts: %+v", h)
	}
	if h.ws.Root != root {
		t.Errorf("workspace root = %q, want %q", h.ws.Root, root)
	}
	got, err := state.ReadInstanceHolder(h.ws)
	if err != nil || got.Host != state.HostWeb || got.URL != "http://x" {
		t.Errorf("holder = %+v, %v; want the web host recorded", got, err)
	}
	if _, err := openWorkspace(workspaceOpts{holder: state.InstanceHolder{Host: state.HostTUI}}); err == nil ||
		!strings.Contains(err.Error(), "served by gummi web at http://x") {
		t.Errorf("second openBoard err = %v, want a refusal naming the first", err)
	}
	h.Close()
	if _, err := os.Stat(h.ws.InstanceFile()); !os.IsNotExist(err) {
		t.Errorf("holder record survives Close: %v", err)
	}
	h2, err := openWorkspace(workspaceOpts{holder: state.InstanceHolder{Host: state.HostTUI}})
	if err != nil {
		t.Fatalf("reopen after Close: %v", err)
	}
	h2.Close()
}

func TestClearScreenOnExitSkipsNonTerminalFiles(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "out")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	clearScreenOnExit(f)
	b, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	if len(b) != 0 {
		t.Errorf("clearScreenOnExit wrote %q to a regular file", b)
	}
}

func TestConfigureTerminalModes(t *testing.T) {
	t.Setenv("GUMMI_MOUSE", "off")
	t.Setenv("GUMMI_ZELLIJ", "")
	t.Setenv("ZELLIJ", "0")
	t.Setenv("ZELLIJ_SESSION_NAME", "work")

	sh := ui.NewShell(theme.GummiDark(), "v0-test")
	configureTerminalModes(sh)
	if sh.MouseEnabled() {
		t.Error("GUMMI_MOUSE=off did not disable mouse reporting")
	}
	if !sh.Zellij() {
		t.Error("ZELLIJ env did not enable Zellij hint mode")
	}

	t.Setenv("GUMMI_MOUSE", "")
	t.Setenv("GUMMI_ZELLIJ", "off")
	sh2 := ui.NewShell(theme.GummiDark(), "v0-test")
	configureTerminalModes(sh2)
	if !sh2.MouseEnabled() {
		t.Error("mouse reporting should default on outside Zellij")
	}
	if sh2.Zellij() {
		t.Error("GUMMI_ZELLIJ=off did not override ZELLIJ env")
	}

	// Inside Zellij with GUMMI_MOUSE unset, mouse reporting starts paused so
	// native click-drag text selection works without gummi intercepting drags.
	t.Setenv("GUMMI_MOUSE", "")
	t.Setenv("GUMMI_ZELLIJ", "")
	sh3 := ui.NewShell(theme.GummiDark(), "v0-test")
	configureTerminalModes(sh3)
	if !sh3.Zellij() {
		t.Error("ZELLIJ env did not enable Zellij mode")
	}
	if sh3.MouseEnabled() {
		t.Error("mouse reporting should default off inside Zellij for text selection")
	}

	// Explicit GUMMI_MOUSE=on opts back into mouse reporting inside Zellij.
	t.Setenv("GUMMI_MOUSE", "on")
	sh4 := ui.NewShell(theme.GummiDark(), "v0-test")
	configureTerminalModes(sh4)
	if !sh4.MouseEnabled() {
		t.Error("GUMMI_MOUSE=on did not enable mouse reporting inside Zellij")
	}
}
