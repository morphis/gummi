// Command gummi is a meta-harness for coding agents: it drives a fleet of
// agents in one workspace, from one TUI.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/agentcli"
	"github.com/morphis/gummi/internal/config"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/gummidir"
	"github.com/morphis/gummi/internal/hooks"
	"github.com/morphis/gummi/internal/notify"
	"github.com/morphis/gummi/internal/state"
)

// Version is the release version, injected via -ldflags at build time.
// When built without ldflags (go run, go install), it falls back to the
// module version recorded by the Go toolchain, or "devel".
var Version = ""

func version() string {
	if Version != "" {
		return Version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return "devel"
}

func main() {
	err := run(os.Args[1:])
	if err == nil {
		err = restartIfRequested()
	}
	if err != nil {
		// A driver invocation reports its typed exit via exitError, having
		// already told the story on the NDJSON stream — exit with that code
		// and stay quiet. Everything else is a setup/usage failure.
		var ec *exitError
		if errors.As(err, &ec) {
			os.Exit(ec.code)
		}
		fmt.Fprintln(os.Stderr, "gummi:", err)
		os.Exit(1)
	}
}

// exitError carries a driver invocation's typed exit code up to main
// without a stderr line — the NDJSON stream is the report.
type exitError struct{ code int }

func (e *exitError) Error() string { return fmt.Sprintf("exit status %d", e.code) }

// run executes the CLI for args, delegating dispatch to the cobra command
// tree (root.go). It stays a standalone function taking explicit args so the
// tests and any embedder can drive the CLI without touching os.Args. `gummi`
// with no arguments launches the workspace, creating the .gummi workspace lazily
// on first run.
func run(args []string) error {
	// everything this process starts — an agent backend and its shell
	// above all — inherits the marker
	_ = os.Setenv(spawnedMarker, "1")
	resetFlags(rootCmd)
	rootCmd.SetArgs(args)
	return rootCmd.Execute()
}

// spawnedMarker is set in the environment of everything a gummi process
// starts — agent backends and their shells included — so a session's own
// tools can tell they run under gummi.
const spawnedMarker = "GUMMI_SPAWNED"

// wireHooks loads the layered hooks config and installs the dispatcher on
// the store (committed session events).
// It returns the dispatcher for the caller to Close — nil-safe — and nil
// itself when no hooks are configured. Loading here, at each command's
// store-construction site, is what keeps the TUI, the headless driver and
// the CLI verbs on one hook surface; the store reports its own writes, so
// each process fires only for what it drove.
func wireHooks(st *state.Store, ws state.Workspace) *hooks.Dispatcher {
	userPath, err := config.UserConfigPath()
	if err != nil {
		fmt.Fprintln(os.Stderr, "gummi:", err)
		userPath = ""
	}
	cfg, _, err := config.LoadLayered(userPath, ws.ConfigFile())
	if err != nil {
		fmt.Fprintln(os.Stderr, "gummi:", err)
		return nil
	}
	d := hooks.New(cfg.Hooks, ws.Root, st)
	st.SetObserver(d.Observe)
	return d
}

// runWorkspace is `gummi` with no arguments: the workspace in this terminal.
// When `gummi web` already holds this workspace locally, it attaches the TUI
// to the running web server instead of refusing with a lock error.
func runWorkspace() error {
	h, err := openWorkspace(workspaceOpts{
		holder: state.InstanceHolder{Host: state.HostTUI},
		// bell when GUMMI_NOTIFY is unset. Escapes go to stderr so they
		// reach the terminal without disturbing the render surface.
		notifyDefault: notify.Bell,
		notifyOut:     os.Stderr,
	})
	if err != nil {
		var held *state.InstanceHeldError
		if errors.As(err, &held) && held.Holder != nil && held.Holder.Host == state.HostWeb {
			if attachErr, ok := tryAttachWeb(held); ok {
				return attachErr
			}
		}
		return err
	}
	defer h.Close()
	h.shell.SetRestartHook(requestRestart)
	h.shell.WarmModelCatalogs()
	h.shell.OpenNewSession()
	p := tea.NewProgram(h.shell)
	defer quitOnHangup(p)()
	defer restartOnSignal(p.Quit)()
	_, err = p.Run()
	clearScreenOnExit(os.Stdout)
	return err
}

// clearScreenOnExit resets attributes and clears the terminal screen when w is
// an interactive terminal, leaving a clean screen after the TUI exits.
func clearScreenOnExit(w io.Writer) {
	f, ok := w.(*os.File)
	if !ok {
		return
	}
	fi, err := f.Stat()
	if err != nil || fi.Mode()&os.ModeCharDevice == 0 {
		return
	}
	_, _ = io.WriteString(f, "\x1b[0m\x1b[2J\x1b[H")
}

// quitOnHangup makes SIGHUP — the terminal closed, the tmux pane killed —
// quit the workspace the way SIGTERM does (Bubble Tea handles that one), so
// Run returns and openWorkspace's host is closed: the instance record removed
// and the lock released. Left to the default, SIGHUP kills the process
// where it stands and the record outlives it. A program that cannot quit
// cleanly on a terminal that is gone is killed after webGrace, which
// still returns from Run. The returned func stops listening.
func quitOnHangup(p *tea.Program) func() {
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	done := make(chan struct{})
	go func() {
		select {
		case <-hup:
			p.Quit()
		case <-done:
			return
		}
		select {
		case <-time.After(webGrace):
			p.Kill()
		case <-done:
		}
	}()
	return func() {
		signal.Stop(hup)
		close(done)
	}
}

// buildEngine constructs the agent orchestrator from environment
// config. Returns (nil, nil) when no agent can be started, so the workspace
// degrades to static rather than failing to launch.
//
// Env config (over config.yaml's agent block):
//
//	GUMMI_MODEL             model id a session starts on when nobody picked
//	                        one (default none: the backend's own default)
//	GUMMI_AGENT             default backend (copilot|claude|opencode|headless)
//	GUMMI_HEADLESS_CREDITS_PER_1K
//	                        headless adapter's token→credit rate, for a
//	                        local endpoint (llama.cpp) that the engine
//	                        still needs to meter against a credit budget
//
// With no engine, why says what stopped it, for the workspace to repeat when
// a session is asked to run: the line on stderr is gone by then, and on a
// web host was never in front of the person asking.
func buildEngine(store *state.Store, ws state.Workspace, locks *state.SessionLocks) (_ *engine.Engine, cleanup func(), why string) {
	eng, agents, why := engineFromEnv(store, ws)
	if eng == nil {
		return nil, nil, why
	}
	// The workspace drives sessions for as long as it is open, so it takes each
	// session's lock before the first session, so a second workspace (or
	// `gummi web`) on the same session is refused rather than racing it.
	eng.UseSessionLocks(locks)
	// reload any sessions from a previous run so the workspace shows where
	// each one left off.
	if err := eng.Restore(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, "gummi: restoring sessions:", err)
	}
	return eng, func() {
		_ = eng.Close()
		closeAgents(agents)
	}, ""
}

// engineFromEnv constructs the orchestrator and its agents from the
// environment, without restoring prior sessions; buildEngine wraps it for
// the workspace (adding Restore + a combined cleanup). On a nil engine, why
// says what kept every agent from starting: a string rather than an error
// because it is not one to its callers — a workspace with no agent is a
// static workspace, which is allowed.
func engineFromEnv(store *state.Store, ws state.Workspace) (_ *engine.Engine, _ map[string]agent.Agent, why string) {
	var instructions []string
	var curator *config.Curator
	var swarmCfg *config.Swarm
	triage := true
	var def *config.AgentDefault
	userPath, err := config.UserConfigPath()
	if err != nil {
		fmt.Fprintln(os.Stderr, "gummi:", err)
		userPath = ""
	}
	if cfg, _, err := config.LoadLayered(userPath, ws.ConfigFile()); err != nil {
		fmt.Fprintln(os.Stderr, "gummi:", err)
	} else {
		def = cfg.Agent
		instructions = cfg.Instructions
		curator = cfg.Curator
		swarmCfg = cfg.Swarm
		triage = cfg.TriageOn()
		codexSandbox = cfg.CodexSandbox()
	}
	backend, model := defaultAgent(def)
	pinned := explicitAgent(def)
	// The default backend starts now; any other a session picks starts
	// when it is first asked for (startSessionAdapter). When no backend was
	// explicitly configured and the auto-selected one fails to start, fall
	// back through the other installed CLIs so one broken CLI does not leave
	// the whole workspace static.
	startedBackend, ag, err := startDefaultAdapter(backend, pinned, startAdapter)
	if err != nil {
		fmt.Fprintln(os.Stderr, "gummi:", err)
		return nil, nil, err.Error()
	}
	if startedBackend != backend {
		backend = startedBackend
		model = ""
	}
	agents := map[string]agent.Agent{backend: ag, "": ag}
	var sessionBudget float64
	if v := os.Getenv("GUMMI_SESSION_BUDGET"); v != "" {
		if b, err := strconv.ParseFloat(v, 64); err == nil && b > 0 {
			sessionBudget = b
		}
	}
	// one turn's credits, the floor for envelope-derived session budgets
	// (default domain.TurnReserveCredits; override for unusual models)
	var turnReserve float64
	if v := os.Getenv("GUMMI_TURN_RESERVE"); v != "" {
		if b, err := strconv.ParseFloat(v, 64); err == nil && b > 0 {
			turnReserve = b
		}
	}
	var effort string
	if def != nil && startedBackend == backend {
		effort = strings.TrimSpace(def.Effort)
	}
	eng := engine.New(engine.Config{
		Agents: agents, Store: store, Workspace: ws,
		Backend: backend, Model: model, Effort: effort, Persist: true,
		StageBudget: sessionBudget, TurnReserve: turnReserve,
		Instructions: instructions,
		Curator:      curator, Swarm: swarmCfg, Triage: triage,
		// A session may run on any installed agent, not only the default
		// (DESIGN §19.8); this is how the workspace starts one it did not launch.
		StartAgent: startSessionAdapter,
	})
	return eng, agents, ""
}

// defaultBackendName returns the backend name selected by GUMMI_AGENT
// (or fallbackBackendName's answer when unset). For back-compat,
// GUMMI_AGENT_CMD without GUMMI_AGENT selects headless. These explicit
// rungs are unconditional — set GUMMI_AGENT=claude and that's the
// answer whether or not claude is actually installed, exactly as
// before; only the last-resort fallback below is allowed to look at
// what's on PATH.
func defaultBackendName() string {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("GUMMI_AGENT"))) {
	case "claude":
		return "claude"
	case "opencode":
		return "opencode"
	case "antigravity":
		return "antigravity"
	case "codex":
		return "codex"
	case "headless":
		return "headless"
	}
	if strings.TrimSpace(os.Getenv("GUMMI_AGENT_CMD")) != "" {
		return "headless"
	}
	return fallbackBackendName()
}

// fallbackBackendName is defaultBackendName's last rung: nothing named
// in GUMMI_AGENT, no GUMMI_AGENT_CMD either. It used to return "copilot"
// unconditionally — not "copilot if present", just copilot — so a
// machine without it installed had every path silently resolve to a
// missing binary, discovered only when startAdapter tried to run it.
// internal/agentcli's picker made that failure mode visible for the
// engine's own backend selection, and this closes the same hole by
// picking something that actually exists.
//
// The preference order among several installed CLIs comes from
// agentcli.Known()/Detect(), not map iteration (which Go randomizes per
// run and would make the choice differ between two otherwise identical
// invocations): copilot first, so a machine that has it keeps behaving
// exactly as every prior release did, then claude and opencode in
// agentcli's own declaration order. copilot remains the answer when
// nothing at all is detected — a bare machine's behavior, and the error
// path startAdapter("copilot") takes from there, are both unchanged.
func fallbackBackendName() string {
	for _, a := range agentcli.Detect() {
		if a.Installed {
			return a.Name
		}
	}
	return "copilot"
}

// explicitAgent reports whether the default backend was chosen explicitly
// by the operator (via GUMMI_AGENT, GUMMI_AGENT_CMD, or config.yaml's
// agent.backend) rather than auto-selected by fallbackBackendName.
func explicitAgent(def *config.AgentDefault) bool {
	if strings.TrimSpace(os.Getenv("GUMMI_AGENT")) != "" || strings.TrimSpace(os.Getenv("GUMMI_AGENT_CMD")) != "" {
		return true
	}
	return def != nil && strings.TrimSpace(def.Backend) != ""
}

// startDefaultAdapter starts the chosen default backend. When pinned is false
// (the backend was auto-selected from PATH rather than configured explicitly)
// and starting it fails, it tries the remaining installed CLIs in detection
// order (signed-in ones first) before giving up and returning the primary error.
func startDefaultAdapter(backend string, pinned bool, start func(string) (agent.Agent, error)) (string, agent.Agent, error) {
	ag, err := start(backend)
	if err == nil || pinned {
		return backend, ag, err
	}
	var signedIn, signedOut []string
	for _, a := range agentcli.Detect() {
		if !a.Installed || a.Name == backend {
			continue
		}
		if agentcli.SignedOut(a.Name) {
			signedOut = append(signedOut, a.Name)
		} else {
			signedIn = append(signedIn, a.Name)
		}
	}
	for _, cand := range append(signedIn, signedOut...) {
		if alt, altErr := start(cand); altErr == nil {
			fmt.Fprintf(os.Stderr, "gummi: %s failed to start (%v); falling back to %s\n", backend, err, cand)
			return cand, alt, nil
		}
	}
	return backend, nil, err
}

// codexSandbox is the codex sandbox mode startAdapter hands the codex
// adapter: config's codex.sandbox, set by engineFromEnv before any adapter
// starts; workspace-write until then.
var codexSandbox = config.CodexSandboxWorkspaceWrite

// startAdapter starts one named backend. Command lines for headless are
// split on spaces (operator config, not untrusted input); use a wrapper
// script for arguments containing spaces.
func startAdapter(name string) (agent.Agent, error) {
	switch name {
	case "claude":
		return agent.NewClaudeCode(os.Getenv("GUMMI_CLAUDE_BIN"))
	case "opencode":
		return agent.NewOpencode(os.Getenv("GUMMI_OPENCODE_BIN"))
	case "antigravity":
		return agent.NewAntigravity(os.Getenv("GUMMI_ANTIGRAVITY_BIN"))
	case "codex":
		return agent.NewCodex(os.Getenv("GUMMI_CODEX_BIN"), codexSandbox)
	case "headless":
		return agent.NewHeadless(strings.Fields(os.Getenv("GUMMI_AGENT_CMD")))
	case "copilot":
		return agent.NewCopilot(context.Background(), agent.CopilotOptions{LogLevel: "error"})
	}
	return nil, fmt.Errorf("unknown backend %q", name)
}

// startSessionAdapter starts a backend a session asked for that the workspace
// did not launch. It refuses an agent CLI that is not on PATH by name,
// before the adapter's own lookup fails with a less direct message, and
// headless without the command line that is its whole definition.
func startSessionAdapter(name string) (agent.Agent, error) {
	if bin, ok := agentcli.Binary(name); ok {
		if _, err := exec.LookPath(bin); err != nil {
			return nil, fmt.Errorf("%s is not installed on this host (no %s on PATH)", name, bin)
		}
	}
	if name == "headless" && strings.TrimSpace(os.Getenv("GUMMI_AGENT_CMD")) == "" {
		return nil, errors.New("headless needs GUMMI_AGENT_CMD")
	}
	return startAdapter(name)
}

// defaultAgent is the backend and model a session starts on when nobody
// picked one. GUMMI_AGENT (or GUMMI_AGENT_CMD) named in the environment
// wins, with GUMMI_MODEL as its model; otherwise config.yaml's agent block;
// otherwise the backend found on this host, on its own default model.
func defaultAgent(def *config.AgentDefault) (backend, model string) {
	if strings.TrimSpace(os.Getenv("GUMMI_AGENT")) != "" || strings.TrimSpace(os.Getenv("GUMMI_AGENT_CMD")) != "" {
		return defaultBackendName(), os.Getenv("GUMMI_MODEL")
	}
	if def != nil && strings.TrimSpace(def.Backend) != "" {
		return strings.TrimSpace(def.Backend), strings.TrimSpace(def.Model)
	}
	return defaultBackendName(), os.Getenv("GUMMI_MODEL")
}

// ensureWorkspace returns the .gummi workspace at ws, creating it (and
// scaffolding config.yaml) on first run. Idempotent: an existing
// workspace and its files are left untouched.
func ensureWorkspace(ws string) (state.Workspace, error) {
	w, _, err := seedWorkspace(ws)
	return w, err
}

// seedWorkspace is ensureWorkspace that also says whether this call wrote
// config.yaml — the start the first-run wizard shows on.
func seedWorkspace(ws string) (_ state.Workspace, fresh bool, _ error) {
	w, err := state.Init(ws)
	if err != nil {
		return state.Workspace{}, false, err
	}
	if _, err := os.Stat(w.ConfigFile()); os.IsNotExist(err) {
		if err := os.WriteFile(w.ConfigFile(), []byte(config.Template), 0o600); err != nil {
			return state.Workspace{}, false, fmt.Errorf("writing %s: %w", filepath.Base(w.ConfigFile()), err)
		}
		fresh = true
	}
	return w, fresh, nil
}

// findGummiRoot searches upward from dir (dir included) for the nearest
// ancestor holding a real .gummi directory — never a symlink, matching the
// anti-symlink-smuggle convention used elsewhere for the same directory
// (state.enclosingWorkspace). ok is false when no ancestor up to the
// filesystem root has one.
func findGummiRoot(dir string) (root string, ok bool) {
	dir = filepath.Clean(dir)
	if _, ok := gummidir.Custom(); ok {
		return customGummiRoot(dir)
	}
	for {
		fi, err := os.Lstat(filepath.Join(dir, gummidir.Name))
		if err == nil && fi.IsDir() && fi.Mode()&os.ModeSymlink == 0 {
			return dir, true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false
		}
		dir = parent
	}
}

// customGummiRoot is the workspace root when $GUMMI_DIR names the gummi
// directory: no ancestor can be recognised by holding one, so the root is
// dir itself. ok is false when $GUMMI_DIR does not exist yet (a first
// run); the caller falls back to dir.
func customGummiRoot(dir string) (string, bool) {
	if fi, err := os.Lstat(gummidir.Resolve(dir)); err != nil || fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return "", false
	}
	return dir, true
}

// resolveRoot resolves the workspace from cwd: the nearest ancestor of
// cwd (cwd included) that already has a .gummi directory, falling back to
// cwd itself when none exists yet — the state the first workspace and doctor,
// which tolerate an absent workspace, rely on. Any directory will do: a
// git checkout or not (DESIGN §30).
func resolveRoot(cwd string) string {
	if found, ok := findGummiRoot(cwd); ok {
		return found
	}
	return cwd
}
