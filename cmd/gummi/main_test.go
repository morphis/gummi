package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/config"
	"github.com/morphis/gummi/internal/state"
)

func TestEnsureWorkspaceReportsAFreshConfig(t *testing.T) {
	dir := t.TempDir()
	ws, fresh, err := seedWorkspace(dir)
	if err != nil || !fresh {
		t.Fatalf("first start: fresh=%v err=%v", fresh, err)
	}
	seed, err := os.ReadFile(ws.ConfigFile())
	if err != nil || len(seed) == 0 {
		t.Fatalf("seed not written: %v", err)
	}
	if _, fresh, err = seedWorkspace(dir); err != nil || fresh {
		t.Errorf("second start: fresh=%v err=%v", fresh, err)
	}

	// a config.yaml a person wrote before the first start is left alone
	other := t.TempDir()
	w, err := state.Init(other)
	if err != nil {
		t.Fatal(err)
	}
	mine := []byte("agent:\n  backend: claude\n  model: opus\n")
	if err := os.WriteFile(w.ConfigFile(), mine, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, fresh, err = seedWorkspace(other); err != nil || fresh {
		t.Errorf("existing file: fresh=%v err=%v", fresh, err)
	}
	if got, _ := os.ReadFile(w.ConfigFile()); string(got) != string(mine) {
		t.Errorf("existing config.yaml rewritten: %q", got)
	}
}

// TestDefaultAgent: the environment wins, then config.yaml's agent, then
// the backend found on this host.
func TestDefaultAgent(t *testing.T) {
	clearDoctorEnv(t)
	fake := t.TempDir()
	writeFakeAgentBin(t, fake, "opencode")
	t.Setenv("PATH", fake)
	def := &config.AgentDefault{Backend: "copilot", Model: "gpt-5"}
	if b, m := defaultAgent(nil); b != "opencode" || m != "" {
		t.Errorf("no config = %q %q, want opencode on its own model", b, m)
	}
	if b, m := defaultAgent(def); b != "copilot" || m != "gpt-5" {
		t.Errorf("config = %q %q, want copilot gpt-5", b, m)
	}
	t.Setenv("GUMMI_AGENT", "claude")
	t.Setenv("GUMMI_MODEL", "sonnet")
	if b, m := defaultAgent(def); b != "claude" || m != "sonnet" {
		t.Errorf("env = %q %q, want claude sonnet", b, m)
	}
}

func TestEnsureWorkspaceLazyInit(t *testing.T) {
	dir := t.TempDir() // any directory: a workspace needs no git repository
	ws, err := ensureWorkspace(dir)
	if err != nil {
		t.Fatalf("ensureWorkspace: %v", err)
	}
	for _, p := range []string{ws.GummiDir(), ws.ConfigFile()} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("lazy init did not create %s: %v", p, err)
		}
	}
	// idempotent: an existing config is never clobbered
	if err := os.WriteFile(ws.ConfigFile(), []byte("custom"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ensureWorkspace(dir); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(ws.ConfigFile()); string(b) != "custom" {
		t.Error("ensureWorkspace clobbered an existing config.yaml")
	}
}

func TestRunVersion(t *testing.T) {
	// (no-arg `run` launches the workspace, which needs a repo + TTY, so it
	// isn't exercised here.)
	for _, args := range [][]string{{"version"}, {"--version"}, {"-v"}} {
		rootCmd.SetArgs(args)
		if err := rootCmd.Execute(); err != nil {
			t.Errorf("Execute(%v) = %v, want nil", args, err)
		}
	}
}

func TestRunUnknownCommand(t *testing.T) {
	rootCmd.SetArgs([]string{"frobnicate"})
	if err := rootCmd.Execute(); err == nil {
		t.Fatal("Execute with unknown command: want error, got nil")
	}
}

func TestVersionNonEmpty(t *testing.T) {
	if version() == "" {
		t.Fatal("version() returned empty string")
	}
	old := Version
	defer func() { Version = old }()
	Version = "v1.2.3"
	if got := version(); got != "v1.2.3" {
		t.Fatalf("version() = %q, want ldflags value to win", got)
	}
}

// writeFakeAgentBin drops an executable file named name into dir, so
// agentcli.Detect's exec.LookPath finds it on a fake PATH without
// needing the real CLI installed in this environment.
func writeFakeAgentBin(t *testing.T, dir, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
}

// TestFallbackBackendNameNothingInstalled pins the bare-machine behavior
// this fix must not disturb: no GUMMI_AGENT, no GUMMI_AGENT_CMD, nothing
// on PATH — still "copilot", exactly as the old unconditional fallback
// answered, so a machine with no coding-agent CLI at all sees no new
// error path.
func TestFallbackBackendNameNothingInstalled(t *testing.T) {
	clearDoctorEnv(t)
	t.Setenv("PATH", t.TempDir())
	if got := defaultBackendName(); got != "copilot" {
		t.Fatalf("defaultBackendName() = %q, want copilot (nothing on PATH)", got)
	}
}

// TestFallbackBackendNameOneInstalled proves the fallback now actually
// looks at PATH instead of answering copilot unconditionally: the fixed
// bug was exactly that a resolved-but-absent "copilot" broke every path
// on a machine that had some other CLI instead.
func TestFallbackBackendNameOneInstalled(t *testing.T) {
	clearDoctorEnv(t)
	fake := t.TempDir()
	writeFakeAgentBin(t, fake, "claude")
	t.Setenv("PATH", fake)
	if got := defaultBackendName(); got != "claude" {
		t.Fatalf("defaultBackendName() = %q, want claude (the only installed CLI)", got)
	}
}

// TestFallbackBackendNamePrefersDocumentedOrder proves several installed
// CLIs resolve through the fixed order documented on
// fallbackBackendName (copilot, claude, opencode) rather than
// Go's randomized map iteration, which would make the answer differ
// from run to run for the exact same machine.
func TestFallbackBackendNamePrefersDocumentedOrder(t *testing.T) {
	clearDoctorEnv(t)
	fake := t.TempDir()
	t.Setenv("PATH", fake)

	writeFakeAgentBin(t, fake, "opencode")
	if got := defaultBackendName(); got != "opencode" {
		t.Fatalf("defaultBackendName() = %q, want opencode (the only installed CLI)", got)
	}

	writeFakeAgentBin(t, fake, "claude")
	if got := defaultBackendName(); got != "claude" {
		t.Fatalf("defaultBackendName() = %q, want claude (ahead of opencode once it's installed too)", got)
	}

	writeFakeAgentBin(t, fake, "copilot")
	if got := defaultBackendName(); got != "copilot" {
		t.Fatalf("defaultBackendName() = %q, want copilot (leads the order once it's installed too)", got)
	}
}

// TestFallbackBackendNameGummiAgentWinsRegardlessOfPath proves the
// explicit GUMMI_AGENT rung is untouched by this fix: it wins outright
// even when the name it picks isn't on PATH at all, and even when other
// CLIs are.
func TestFallbackBackendNameGummiAgentWinsRegardlessOfPath(t *testing.T) {
	clearDoctorEnv(t)
	fake := t.TempDir()
	writeFakeAgentBin(t, fake, "copilot")
	writeFakeAgentBin(t, fake, "claude")
	t.Setenv("PATH", fake)
	t.Setenv("GUMMI_AGENT", "opencode")
	if got := defaultBackendName(); got != "opencode" {
		t.Fatalf("defaultBackendName() = %q, want opencode (GUMMI_AGENT wins even though it's not the installed/leading CLI)", got)
	}
}

// TestResolveRoot: the workspace is the nearest directory at or above cwd
// that holds a .gummi, else cwd itself.
func TestResolveRoot(t *testing.T) {
	dir := t.TempDir()
	if got := resolveRoot(dir); got != dir {
		t.Errorf("resolveRoot (no workspace yet) = %q, want %q", got, dir)
	}
	if _, err := state.Init(dir); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(dir, "pkg", "foo")
	if err := os.MkdirAll(sub, 0o750); err != nil {
		t.Fatal(err)
	}
	if got := resolveRoot(sub); got != dir {
		t.Errorf("resolveRoot (below a workspace) = %q, want %q", got, dir)
	}
}

// TestStartDefaultAdapterFallsBackWhenUnpinned proves that when no backend
// was pinned explicitly and the auto-selected leading CLI (copilot) fails to
// start, startup falls back to another installed CLI (opencode) instead of
// leaving the workspace static. An explicitly pinned backend still surfaces
// its own error rather than silently switching.
func TestStartDefaultAdapterFallsBackWhenUnpinned(t *testing.T) {
	clearDoctorEnv(t)
	fake := t.TempDir()
	writeFakeAgentBin(t, fake, "copilot")
	writeFakeAgentBin(t, fake, "opencode")
	t.Setenv("PATH", fake)

	copilotErr := errors.New("starting copilot CLI: SDK protocol version mismatch")
	start := func(name string) (agent.Agent, error) {
		if name == "copilot" {
			return nil, copilotErr
		}
		if name == "opencode" {
			return &agent.Fake{}, nil
		}
		return nil, errors.New("unexpected backend " + name)
	}

	gotBackend, ag, err := startDefaultAdapter("copilot", false, start)
	if err != nil || ag == nil || gotBackend != "opencode" {
		t.Fatalf("unpinned fallback = (%q, %v, %v), want (opencode, non-nil, nil)", gotBackend, ag, err)
	}

	gotBackend, ag, err = startDefaultAdapter("copilot", true, start)
	if !errors.Is(err, copilotErr) || ag != nil || gotBackend != "copilot" {
		t.Fatalf("pinned failure = (%q, %v, %v), want (copilot, nil, copilotErr)", gotBackend, ag, err)
	}

	failAll := func(name string) (agent.Agent, error) {
		if name == "copilot" {
			return nil, copilotErr
		}
		return nil, errors.New("opencode failed")
	}
	if _, _, err := startDefaultAdapter("copilot", false, failAll); !errors.Is(err, copilotErr) {
		t.Fatalf("all-fail err = %v, want primary copilotErr", err)
	}
}
