// Command gummi is a meta-harness for coding agents: it drives a fleet of
// agents through a spec-driven workflow across git worktrees, from one TUI.
package main

import (
	"context"
	"errors"
	"fmt"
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
	"github.com/morphis/gummi/internal/worktree"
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
// with no arguments launches the board, creating the .gummi workspace lazily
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
// the store (committed card events) and the pool (squash-merge landings).
// It returns the dispatcher for the caller to Close — nil-safe — and nil
// itself when no hooks are configured. Loading here, at each command's
// store-construction site, is what keeps the TUI, the headless driver and
// the CLI verbs on one hook surface; the store reports its own writes, so
// each process fires only for what it drove.
func wireHooks(st *state.Store, pool *worktree.Pool, ws state.Workspace) *hooks.Dispatcher {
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

// runBoard is `gummi` with no arguments: the board in this terminal.
func runBoard() error {
	h, err := openBoard(boardOpts{
		holder: state.InstanceHolder{Host: state.HostTUI},
		// bell when GUMMI_NOTIFY is unset. Escapes go to stderr so they
		// reach the terminal without disturbing the render surface.
		notifyDefault: notify.Bell,
		notifyOut:     os.Stderr,
	})
	if err != nil {
		return err
	}
	defer h.Close()
	h.shell.SetRestartHook(requestRestart)
	p := tea.NewProgram(h.shell)
	defer quitOnHangup(p)()
	defer restartOnSignal(p.Quit)()
	_, err = p.Run()
	return err
}

// quitOnHangup makes SIGHUP — the terminal closed, the tmux pane killed —
// quit the board the way SIGTERM does (Bubble Tea handles that one), so
// Run returns and openBoard's host is closed: the instance record removed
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
// config. Returns (nil, nil) when no agent can be started, so the board
// degrades to static rather than failing to launch.
//
// Env config (M1 stand-in for profiles):
//
//	GUMMI_MODEL             model id for a role no profile covers (default
//	                        none: the backend's own default model)
//	GUMMI_AGENT             default backend (copilot|claude|opencode|headless)
//	GUMMI_HEADLESS_CREDITS_PER_1K
//	                        headless adapter's token→credit rate, for a
//	                        local endpoint (llama.cpp) that the engine
//	                        still needs to meter against a credit budget
//
// With no engine, why says what stopped it, for the board to repeat when
// a card is asked to run: the line on stderr is gone by then, and on a
// web host was never in front of the person asking.
func buildEngine(store *state.Store, pool *worktree.Pool, ws state.Workspace, locks *state.CardLocks) (_ *engine.Engine, cleanup func(), why string) {
	eng, agents, why, err := engineFromEnv(store, pool, ws)
	if err != nil {
		fmt.Fprintln(os.Stderr, "gummi:", err)
		why = err.Error()
	}
	if eng == nil {
		return nil, nil, why
	}
	// The board drives cards for as long as it is open, so it takes each
	// card's lock before the first session, so a second board (or
	// `gummi web`) on the same card is refused rather than racing it.
	eng.UseCardLocks(locks)
	// reload any sessions from a previous run so the board shows where
	// each feature left off.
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
// the board (adding Restore + a combined cleanup). On a nil engine with a
// nil error, why says what kept every agent from starting: a string rather
// than a second error because it is not one to its callers — a board with
// no agent is a static board, which is allowed.
// The error is non-nil only when permissions: guarded is paired with a
// backend that can't honor it (agent.GuardedSupport); every other
// nil-engine path keeps returning a nil error.
func engineFromEnv(store *state.Store, pool *worktree.Pool, ws state.Workspace) (_ *engine.Engine, _ map[string]agent.Agent, why string, _ error) {
	// Honor the repo's permission mode from config.yaml. Without this the
	// parsed value was inert and "permissions: guarded" silently ran allow-all.
	// Loaded before buildAgents so a guarded/backend mismatch is caught
	// before any backend process starts.
	perm := agent.PermissionAllowAll
	var sandboxMode string
	var instructions []string
	var curator *config.Curator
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
		if cfg.Guarded() {
			perm = agent.PermissionGuarded
		}
		sandboxMode = cfg.Sandbox
		instructions = cfg.Instructions
		curator = cfg.Curator
		triage = cfg.TriageOn()
	}
	backend, model := defaultAgent(def)
	if perm == agent.PermissionGuarded {
		if support, known := agent.GuardedSupport(backend); known && !support {
			return nil, nil, "", fmt.Errorf("permissions: guarded is incompatible with the default backend %q", backend)
		}
	}
	// The default backend starts now; any other a session picks starts
	// when it is first asked for (startSessionAdapter).
	ag, err := startAdapter(backend)
	if err != nil {
		fmt.Fprintln(os.Stderr, "gummi:", err)
		return nil, nil, err.Error(), nil
	}
	agents := map[string]agent.Agent{backend: ag, "": ag}
	var stageBudget float64
	if v := os.Getenv("GUMMI_STAGE_BUDGET"); v != "" {
		if b, err := strconv.ParseFloat(v, 64); err == nil && b > 0 {
			stageBudget = b
		}
	}
	// one turn's credits, the floor for envelope-derived stage budgets
	// (default domain.TurnReserveCredits; override for unusual models)
	var turnReserve float64
	if v := os.Getenv("GUMMI_TURN_RESERVE"); v != "" {
		if b, err := strconv.ParseFloat(v, 64); err == nil && b > 0 {
			turnReserve = b
		}
	}
	eng := engine.New(engine.Config{
		Agents: agents, Store: store, Pool: pool, Workspace: ws,
		Backend: backend, Model: model, Persist: true,
		StageBudget: stageBudget, TurnReserve: turnReserve,
		Permission: perm, Sandbox: sandboxMode, Instructions: instructions,
		Curator: curator, Triage: triage,
		// A session may run on any installed agent, not only the default
		// (DESIGN §19.8); this is how the board starts one it did not launch.
		StartAgent: startSessionAdapter,
	})
	return eng, agents, "", nil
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

// startAdapter starts one named backend. Command lines for headless are
// split on spaces (operator config, not untrusted input); use a wrapper
// script for arguments containing spaces.
func startAdapter(name string) (agent.Agent, error) {
	switch name {
	case "claude":
		return agent.NewClaudeCode(os.Getenv("GUMMI_CLAUDE_BIN"))
	case "opencode":
		return agent.NewOpencode(os.Getenv("GUMMI_OPENCODE_BIN"))
	case "headless":
		return agent.NewHeadless(strings.Fields(os.Getenv("GUMMI_AGENT_CMD")))
	case "copilot":
		return agent.NewCopilot(context.Background(), agent.CopilotOptions{LogLevel: "error"})
	}
	return nil, fmt.Errorf("unknown backend %q", name)
}

// startSessionAdapter starts a backend a session asked for that the board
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

// newPool builds the per-repository manager pool from the workspace root,
// the default repo root, and the configured named roots, then keeps .gummi
// out of each product repo's tracking (exclude + untrack-if-tracked) as
// each manager is created — the default eagerly, named repos lazily on
// first use. Exclusion is a no-op for a repo that does not contain .gummi,
// and exclusion problems warn rather than block the launch.
//
// A workspace with no default repository has its named set rescanned
// (worktree.Pool.SetDiscover): a `discover:` checkout cloned, or a `repos:`
// entry added, after launch is reachable without a restart.
func newPool(ctx context.Context, ws, defaultRoot string, named []worktree.NamedRepo, exclude bool) (*worktree.Pool, error) {
	pool, err := worktree.NewPool(ctx, ws, defaultRoot, named, exclude)
	if err != nil {
		return pool, err
	}
	if defaultRoot != "" {
		return pool, nil
	}
	if err := pool.SetDiscover(func() ([]worktree.NamedRepo, map[string][]string, error) {
		set, err := loadRepoSet(ws)
		if err != nil {
			return nil, nil, err
		}
		return toNamedRepos(set.Named), set.Ambiguous, nil
	}); err != nil {
		return nil, err
	}
	return pool, nil
}

// loadRepoSet loads ws's layered config and resolves its repository set.
func loadRepoSet(ws string) (config.RepoSet, error) {
	userPath, err := config.UserConfigPath()
	if err != nil {
		fmt.Fprintln(os.Stderr, "gummi:", err)
		userPath = ""
	}
	cfg, _, err := config.LoadLayered(userPath, filepath.Join(gummidir.Resolve(ws), "config.yaml"))
	if err != nil {
		return config.RepoSet{}, err
	}
	return config.ResolveRepoSet(ws, cfg)
}

func toNamedRepos(list []config.NamedRepo) []worktree.NamedRepo {
	var named []worktree.NamedRepo
	for _, n := range list {
		named = append(named, worktree.NamedRepo{Name: n.Name, Root: n.Root})
	}
	return named
}

// ensureWorkspace returns the .gummi workspace at ws, creating it (and
// scaffolding config.yaml + profiles.yaml) on first run. repo is the git
// repository root gummi manages, validated by state.Init. Idempotent: an
// existing workspace and its files are left untouched.
func ensureWorkspace(ws, repo string) (state.Workspace, error) {
	w, _, err := seedWorkspace(ws, repo)
	return w, err
}

// seedWorkspace is ensureWorkspace that also says whether this call wrote
// config.yaml — the start the first-run wizard shows on.
func seedWorkspace(ws, repo string) (_ state.Workspace, fresh bool, _ error) {
	w, err := state.Init(ws, repo)
	if err != nil {
		return state.Workspace{}, false, err
	}
	if _, err := os.Stat(w.ConfigFile()); os.IsNotExist(err) {
		if err := os.WriteFile(w.ConfigFile(), []byte(config.Template), 0o600); err != nil {
			return state.Workspace{}, false, fmt.Errorf("writing %s: %w", filepath.Base(w.ConfigFile()), err)
		}
		fresh = true
	}
	worktree.UseCoAuthorHooks(w.HooksDir(), w.Root)
	useCoAuthors(w)
	return w, fresh, nil
}

// useCoAuthors names the workspace's configured co-authors for every
// commit this process makes. A config that does not load names none here:
// the command that reads it for its own purposes reports why. A hook that
// cannot be written costs the trailer on an agent's commits only, and the
// settings report it where a person saves the list.
func useCoAuthors(w state.Workspace) {
	userPath, err := config.UserConfigPath()
	if err != nil {
		userPath = ""
	}
	cfg, _, err := config.LoadLayered(userPath, w.ConfigFile())
	if err != nil {
		_ = worktree.UseCoAuthors(nil)
		return
	}
	_ = worktree.UseCoAuthors(cfg.CoAuthors)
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
// the nearest enclosing git checkout, else dir itself. ok is false when
// $GUMMI_DIR does not exist yet (a first run); the caller falls back to dir.
func customGummiRoot(dir string) (string, bool) {
	if fi, err := os.Lstat(gummidir.Resolve(dir)); err != nil || fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return "", false
	}
	for d := dir; ; d = filepath.Dir(d) {
		if _, err := os.Stat(filepath.Join(d, ".git")); err == nil {
			return d, true
		}
		if filepath.Dir(d) == d {
			return dir, true
		}
	}
}

// resolveAllRoots resolves the workspace root (where .gummi lives), the
// default managed repo root, and the ordered list of named repositories from
// cwd. The workspace root is the nearest ancestor of cwd (cwd included) that
// already has a .gummi directory, falling back to cwd itself when none
// exists yet — the state the first board and doctor, which tolerate an
// absent workspace, rely on. The repo roots come from
// config.yaml's `repo:`, `repos:` and `discover:` keys, defaulting to the
// workspace root — or to the checkouts under it when it is not one itself.
// A configured root that escapes the workspace, or that is not a git
// toplevel, is a resolution-time config error naming the offending repo.
func resolveAllRoots(cwd string) (ws, defaultRoot string, named []worktree.NamedRepo, err error) {
	ws = cwd
	if found, ok := findGummiRoot(cwd); ok {
		ws = found
	}
	set, err := loadRepoSet(ws)
	if err != nil {
		return "", "", nil, err
	}
	return ws, set.Default, toNamedRepos(set.Named), nil
}
