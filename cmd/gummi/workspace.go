package main

import (
	"cmp"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/notify"
	"github.com/morphis/gummi/internal/state"
	"github.com/morphis/gummi/internal/ui"
	"github.com/morphis/gummi/internal/ui/theme"
)

// workspaceHost is a workspace built and ready to run: the store,
// engine and the TUI's model wired together, and the workspace's instance
// lock held. The TUI runs Shell under a terminal; `gummi web` runs the same
// Shell with no renderer (DESIGN §20.2). Building both through openWorkspace is
// what keeps "exactly as the TUI builds it" true rather than aspirational.
type workspaceHost struct {
	ws     state.Workspace
	store  *state.Store
	engine *engine.Engine // nil when no agent backend could start
	shell  *ui.Shell

	closers []func()
}

// Close releases everything openWorkspace took, newest first: the engine and
// its agents, the hooks dispatcher, the store, and last the instance lock.
func (h *workspaceHost) Close() {
	for i := len(h.closers) - 1; i >= 0; i-- {
		h.closers[i]()
	}
	h.closers = nil
}

func (h *workspaceHost) onClose(fn func()) { h.closers = append(h.closers, fn) }

// workspaceOpts is what differs between the workspace's two hosts.
type workspaceOpts struct {
	// holder is recorded beside the instance lock (state.AcquireInstance):
	// which host this is and, for the web, where it serves.
	holder state.InstanceHolder
	// notifyDefault is the needs-attention signal when GUMMI_NOTIFY is
	// unset, and notifyOut where it is written.
	notifyDefault notify.Mode
	notifyOut     io.Writer
}

// openWorkspace builds the workspace in the current directory,
// creating the workspace lazily on first run. On error nothing is left
// held; on success the caller owns the host and must Close it.
func openWorkspace(o workspaceOpts) (_ *workspaceHost, err error) {
	cwd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	ws, fresh, err := seedWorkspace(resolveRoot(cwd))
	if err != nil {
		return nil, err
	}
	h := &workspaceHost{ws: ws}
	defer func() {
		if err != nil {
			h.Close()
		}
	}()
	// Hold the workspace's exclusive lock for the host's lifetime so a
	// second interactive workspace — a TUI or a web host — refuses to open
	// while one is up, naming the one that is. It does NOT block headless
	// run/resume/verify/merge/clean: those hold a per-session lock for the
	// session they drive, so independent sessions run while the workspace is open.
	release, err := state.AcquireInstance(ws, o.holder)
	if err != nil {
		return nil, err
	}
	h.onClose(release)
	store, err := state.OpenStore(ws.DBFile())
	if err != nil {
		return nil, err
	}
	h.store = store
	h.onClose(func() { _ = store.Close() })
	hookd := wireHooks(store, ws)
	h.onClose(func() { hookd.Close() })
	// GUMMI_THEME selects the palette (dark|light|neon); default dark.
	th, _ := theme.ByName(cmp.Or(os.Getenv("GUMMI_THEME"), "dark"))
	shell := ui.NewShell(th, version())
	h.shell = shell
	shell.Attach(store, ws)
	// One registry of per-session locks for the whole workspace, shared by the
	// engine (which holds a session while it drives it) and the workspace's own
	// writes to a session, so the two join one lock rather than deadlock.
	locks := state.NewSessionLocks(ws)
	shell.AttachSessionLocks(locks)
	// Wire the agent engine best-effort: a missing/unstartable CLI just
	// leaves the workspace static (chat reports "no agent configured").
	if eng, cleanup, why := buildEngine(store, ws, locks); eng != nil {
		h.engine = eng
		shell.AttachEngine(eng)
		h.onClose(cleanup)
	} else {
		shell.SetEngineUnavailable(why)
	}
	// the start that seeded config.yaml offers the first-run setup
	shell.SetFirstRun(fresh)
	shell.SetFirstRunProbe(ui.FirstRunProbe{Prefer: defaultBackendName()})
	// layer-3 budget: new sessions get this envelope (dollars, held in
	// credits), drawn on by every turn until it runs dry and the person is
	// offered a top-up.
	if v := os.Getenv("GUMMI_ENVELOPE"); v != "" {
		if n, err := domain.ParseDollars(v); err == nil && n > 0 {
			if float64(n) < domain.TurnReserveCredits {
				fmt.Fprintf(os.Stderr, "gummi: GUMMI_ENVELOPE=%s is below one agent turn (~%s); "+
					"a session's budget is floored at one turn and will overshoot the cap\n", v, domain.FormatDollars(domain.TurnReserveCredits))
			}
			shell.SetEnvelope(n)
		}
	}
	// needs-attention notification hook: GUMMI_NOTIFY=bell|desktop|off,
	// defaulting to the host's own choice when unset.
	notifyMode := o.notifyDefault
	if v := os.Getenv("GUMMI_NOTIFY"); v != "" {
		notifyMode = notify.ParseMode(v)
	}
	shell.SetNotifier(notify.New(notifyMode, o.notifyOut))
	// GUMMI_COPILOT_HINT=off hides the status-bar Copilot quota pill
	// (on by default; it needs an authenticated gh CLI to show anything).
	if strings.EqualFold(os.Getenv("GUMMI_COPILOT_HINT"), "off") {
		shell.SetCopilotHint(false)
	}
	// GUMMI_MOTION=off freezes every activity glyph in the UI to its
	// static first frame and stops the shared clock's tick loop from
	// ever starting (on by default).
	if strings.EqualFold(os.Getenv("GUMMI_MOTION"), "off") {
		shell.SetMotion(false)
	}
	configureTerminalModes(shell)
	return h, nil
}

// configureTerminalModes applies terminal-specific toggles shared by the
// standalone TUI and attached-to-web TUI: $ZELLIJ / $ZELLIJ_SESSION_NAME (or
// GUMMI_ZELLIJ) switches displayed key hints to Zellij-safe chords and pauses
// mouse reporting by default so native click-drag text selection works inside
// Zellij. GUMMI_MOUSE=on|off overrides mouse reporting explicitly.
func configureTerminalModes(shell *ui.Shell) {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("GUMMI_ZELLIJ"))) {
	case "on", "1", "true":
		shell.SetZellij(true)
	case "off", "0", "false":
		shell.SetZellij(false)
	case "":
		if os.Getenv("ZELLIJ") != "" || os.Getenv("ZELLIJ_SESSION_NAME") != "" {
			shell.SetZellij(true)
		}
	}
	switch strings.ToLower(strings.TrimSpace(os.Getenv("GUMMI_MOUSE"))) {
	case "off", "0", "false":
		shell.SetMouse(false)
	case "on", "1", "true":
		shell.SetMouse(true)
	case "":
		// Inside Zellij, cell-motion mouse reporting hijacks click-drag text
		// selection; leave it off by default so selecting text works natively
		// (users can still opt in with GUMMI_MOUSE=on or /mouse).
		if shell.Zellij() {
			shell.SetMouse(false)
		}
	}
}
