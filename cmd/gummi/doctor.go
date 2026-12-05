package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/config"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/envprobe"
	"github.com/morphis/gummi/internal/gummidir"
	"github.com/morphis/gummi/internal/sandbox"
	"github.com/morphis/gummi/internal/skillpack"
	"github.com/morphis/gummi/internal/state"
	"github.com/morphis/gummi/internal/ui"
)

// runDoctor implements `gummi doctor [--json] [--deep]` (DESIGN §5, G1): a
// read-only readiness checklist — repo, workspace, backend, profile, auth,
// envelope, lock, plus per-role model reachability under --deep — that the
// skill's first-run setup flow consumes via --json. It constructs no
// engine/agent and holds no lock beyond a momentary probe, so it is safe to
// run while a feature is live. It reports; it never repairs auth or writes
// secrets (G2/G4).
func runDoctor(fl cliFlags) error {
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	report := buildDoctorReport(cwd, doctorOpts{Deep: fl.Bool("deep"), Probe: probeModel})
	if fl.Bool("json") {
		b, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			return err
		}
		fmt.Println(string(b))
	} else {
		renderDoctor(os.Stdout, report)
	}
	if !report.Ready {
		return &exitError{code: doctorNotReadyExit}
	}
	return nil
}

// doctorNotReadyExit is what `gummi doctor` exits with when a check FAILED
// — the workspace is not ready to run.
//
// It sits above 1-6 so it cannot be mistaken for the status codes the
// retired command-line driver used: doctor never drives a card.
//
// The report itself is the message and has already been printed, in both
// output shapes, so this carries no stderr line — it rides the same quiet
// exitError path a driver invocation uses.
//
// Before this, doctor printed "not ready" beside a ✗ and exited 0. The
// documented path parses --json and reads .ready, so a careful caller was
// fine; everyone else — a person at a terminal, a CI step, a
// `gummi doctor && gummi run …` — was told a broken workspace was fine.
// A readiness command whose exit status carries no readiness is a trap set
// for exactly the audience it is written for.
const doctorNotReadyExit = 7

// check statuses. fail blocks readiness; warn/unknown are advisory.
const (
	statusOK      = "ok"
	statusWarn    = "warn"
	statusFail    = "fail"
	statusUnknown = "unknown"
)

// doctorReport is the readiness payload — the JSON schema the skill parses,
// and the source of the text checklist. Ready is false iff any check failed.
type doctorReport struct {
	Ready  bool          `json:"ready"`
	Checks []doctorCheck `json:"checks"`
}

// doctorCheck is one readiness item. Remediation is the concrete next step
// (for auth, the exact command a human runs — gummi never runs it).
type doctorCheck struct {
	Name        string `json:"name"`
	Status      string `json:"status"`
	Detail      string `json:"detail"`
	Remediation string `json:"remediation,omitempty"`
}

// doctorOpts configures buildDoctorReport's reachability probe. Deep turns
// on the live per-role probe; Probe is the injectable seam that runs it
// (tests substitute a stub), defaulting to the real probeModel.
type doctorOpts struct {
	Deep  bool
	Probe ProbeFn
}

// ProbeFn runs one per-role reachability probe against a backend and model,
// bounded by timeout, returning a probeResult.
type ProbeFn func(bi backendInfo, model string, timeout time.Duration) probeResult

// buildDoctorReport assembles the checklist from the environment, the
// workspace, and the filesystem — no engine, no network (auth is probed
// offline; interactive-login backends degrade to "unknown"). It is the
// testable core: tests call it with a temp repo root and env.
func buildDoctorReport(cwd string, opts doctorOpts) doctorReport {
	var checks []doctorCheck
	add := func(name, status, detail, remediation string) {
		checks = append(checks, doctorCheck{Name: name, Status: status, Detail: detail, Remediation: remediation})
	}

	// 0. resolve the workspace root (where .gummi lives) and the managed
	// repository set — the default plus any named `repos:`. A misconfigured
	// key is a clear fail naming the offending repo, never a downstream
	// worktree error.
	wsRoot, defaultRoot, namedRepos, rerr := resolveAllRoots(cwd)
	if rerr != nil {
		wsRoot, defaultRoot = cwd, cwd
	}

	// 1. repo — one check per configured managed repository, each naming
	// its repo (the default keeps the bare "repo" name for compatibility).
	// A repos:-only workspace has no default: report only the named repos,
	// and never require the workspace root to be a git toplevel.
	if rerr != nil {
		// resolveAllRoots loads the config before it resolves anything, so
		// a config that does not parse arrives here looking like a repo
		// problem. It is not: say what is actually wrong and leave the
		// error itself to config:load below, whose remedy fits it.
		if configLoadErr(cwd) != nil {
			add("repo", statusFail, "the configuration does not load, so the managed repository set is unknown",
				"fix the offending config file — see config:load below")
		} else {
			add("repo", statusFail, rerr.Error(), "set `repo:` (and `repos:`) in .gummi/config.yaml to git toplevels inside the workspace")
		}
	} else {
		if defaultRoot != "" {
			if isGitRepoRoot(defaultRoot) {
				add("repo", statusOK, "git repository at "+defaultRoot+" (workspace at "+wsRoot+")", "")
			} else {
				add("repo", statusFail, defaultRoot+" is not a git repository", "set `repo:` in .gummi/config.yaml to a git toplevel root, or remove it to manage the workspace root")
			}
		}
		for _, n := range namedRepos {
			add("repo:"+n.Name, statusOK, "git repository at "+n.Root+" (workspace at "+wsRoot+")", "")
		}
		// discovery's leftovers: folder names more than one checkout claims
		if set, err := loadRepoSet(wsRoot); err == nil {
			names := make([]string, 0, len(set.Ambiguous))
			for name := range set.Ambiguous {
				names = append(names, name)
			}
			sort.Strings(names)
			for _, name := range names {
				add("repo:"+name, statusWarn, "discovered checkouts share the folder name: "+strings.Join(set.Ambiguous[name], ", "),
					"pin the one you mean under `repos:` in .gummi/config.yaml; cards cannot name an ambiguous repository")
			}
		}
	}

	// 1b. git identity — one check per managed repository (the default
	// plus every named one, mirroring the repo check above), gated the
	// same way: only a root the repo check itself already confirmed is a
	// git toplevel is worth asking. A workspace with no repo resolved at
	// all (rerr != nil) has nothing to check here either.
	if rerr == nil {
		if defaultRoot != "" && isGitRepoRoot(defaultRoot) {
			c := gitIdentityCheck("git-identity", defaultRoot)
			add(c.Name, c.Status, c.Detail, c.Remediation)
		}
		for _, n := range namedRepos {
			c := gitIdentityCheck("git-identity:"+n.Name, n.Root)
			add(c.Name, c.Status, c.Detail, c.Remediation)
		}
	}

	// 2. workspace
	ws, wsErr := state.Open(wsRoot, defaultRoot)
	if wsErr == nil {
		add("workspace", statusOK, ".gummi workspace present", "")
	} else {
		ws = state.Workspace{Root: cwd} // path-only fallback for later checks
		add("workspace", statusWarn, "no .gummi workspace yet", "created automatically the first time `gummi` or `gummi web` opens the board")
	}

	// 2b. env prerequisites — operator-configured probes reported as
	// status, never readiness. A missing/absent prerequisite is legitimate.
	userPath, upErr := config.UserConfigPath()
	if upErr != nil {
		add("config:user-path", statusWarn, upErr.Error(), "set XDG_CONFIG_HOME or ensure HOME is available")
		userPath = ""
	}
	wsCfg, sources, cfgErr := config.LoadLayered(userPath, ws.ConfigFile())
	if cfgErr != nil {
		add("config:load", statusFail, cfgErr.Error(), "fix the offending config file")
		wsCfg = config.Config{}
		sources = map[string]string{}
	}
	checks = append(checks, envChecks(wsCfg, defaultRoot)...)
	checks = append(checks, configLayeringChecks(wsCfg, sources, userPath, ws.ConfigFile(), ws.Root)...)

	// 3. agent — the backend and model a session starts on when nobody
	// picked one (config.yaml's agent block, or GUMMI_AGENT), the one
	// backend the board starts up front. Any other a session picks starts
	// when it is first asked for.
	def, model := defaultAgent(wsCfg.Agent)
	bi := backendInfoFor(def)
	switch {
	case bi.bin == "":
		add("backend:"+bi.name, statusFail, "headless backend required but GUMMI_AGENT_CMD is empty", "set GUMMI_AGENT_CMD to the agent command line")
	case onPath(bi.bin):
		add("backend:"+bi.name, statusOK, fmt.Sprintf("%s (%s found on PATH)", bi.name, bi.bin), "")
	default:
		add("backend:"+bi.name, statusFail, fmt.Sprintf("%s backend selected but %q is not on PATH", bi.name, bi.bin), bi.installHint(true))
	}
	if model == "" {
		add("agent", statusOK, "sessions start on "+def+" with its own default model", "pick a model from the board's settings to pin one")
	} else {
		add("agent", statusOK, "sessions start on "+def+" with "+model, "")
	}

	// consult — whether a card's consult runs read-only on the backend
	// that answers it, or can write to the checkout.
	checks = append(checks, consultChecks(def)...)

	// skills — the workspace skill pack, its curator, and whether the
	// default backend's sessions run without it (DESIGN §23.2). Read-only:
	// doctor never makes the pack.
	checks = append(checks, skillPackChecks(context.Background(), wsCfg, ws, []string{def})...)

	// sandbox — the resolved mode, and a coverage gap on the default backend.
	checks = append(checks, sandboxChecks(wsCfg, def)...)

	// guarded — when permissions: guarded is set, whether the default
	// backend can honor it.
	checks = append(checks, guardedChecks(wsCfg, def)...)

	// 5. auth (offline) — pairing with the backend check above.
	checks = append(checks, authCheck(bi, opts))

	// 5b. reach — the default model on the default backend. Offline these
	// are unknown ("not probed") and never touch a backend or the cache;
	// --deep runs a live, TTL-cached probe.
	checks = append(checks, reachCheck(ws, bi, model, opts, time.Now()))

	// 6. budget (GUMMI_ENVELOPE)
	checks = append(checks, envelopeCheck())

	// 7. lock (only meaningful once a workspace exists)
	if wsErr == nil {
		checks = append(checks, lockCheck(ws))
	} else {
		add("lock", statusOK, "n/a — no workspace to lock yet", "")
	}

	// 9. decoy database — an empty .gummi/gummi.db beside the real one.
	// Advisory (warn): it breaks nothing, it just lies to whoever opens it.
	// Unconditional: this only stats paths, and ws is a usable path-only
	// value even when the workspace has not been initialized — a stray file
	// in a .gummi that predates `gummi init` is worth naming too.
	dc := decoyDBCheck(ws)
	add(dc.Name, dc.Status, dc.Detail, dc.Remediation)

	ready := true
	for _, c := range checks {
		if c.Status == statusFail {
			ready = false
		}
	}
	return doctorReport{Ready: ready, Checks: checks}
}

// authCheck reports auth readiness without spawning anything for most
// backends (confirmed offline). Provider config lives in each backend's
// native store now (Claude Code login, `opencode auth`, headless child's
// env), so an interactive-login backend degrades to "unknown" with the exact
// command a human runs (G2); a headless backend delegates to its own child.
func authCheck(bi backendInfo, _ doctorOpts) doctorCheck {
	if bi.headless {
		return doctorCheck{Name: "auth:" + bi.name, Status: statusOK, Detail: "handled by the headless command (" + bi.bin + ")"}
	}
	return doctorCheck{
		Name: "auth:" + bi.name, Status: statusUnknown, Detail: bi.name + " auth state is not checked offline",
		Remediation: "if runs fail on auth, have the human run: " + bi.login,
	}
}

// reachCheck is the reach check for the default backend and model.
// Offline (no --deep) it is unknown ("not probed") and no backend is ever
// constructed. Under --deep it probes the pair: a fresh TTL cache hit
// reuses the recorded result (skipping the live call), otherwise
// opts.Probe runs a real turn and the outcome is recorded. A fail flips
// readiness; unknown never does.
func reachCheck(ws state.Workspace, bi backendInfo, model string, opts doctorOpts, now time.Time) doctorCheck {
	name := "reach:" + bi.name
	shown := model
	if shown == "" {
		shown = "its default model"
	}
	// A model id the backend refuses by its spelling alone needs no live
	// probe to call.
	if suggest, bad := modelIDRefused(bi, model); bad {
		return doctorCheck{
			Name:        name,
			Status:      statusFail,
			Detail:      fmt.Sprintf("%s is not a model id the %s CLI accepts — it spells versions with dashes", model, bi.name),
			Remediation: fmt.Sprintf("pick %s in the board's settings (agent.model in .gummi/config.yaml)", suggest),
		}
	}
	if !opts.Deep {
		return doctorCheck{
			Name:        name,
			Status:      statusUnknown,
			Detail:      "not probed — run gummi doctor --deep",
			Remediation: "run `gummi doctor --deep` to probe the default model's reachability",
		}
	}
	probe := opts.Probe
	if probe == nil {
		probe = probeModel // documented default: doctorOpts.Probe
	}
	cachePath := filepath.Join(ws.GummiDir(), probeCacheFile)
	var res probeResult
	key := probeCacheKey(bi.name, model)
	if cache, err := loadProbeCache(cachePath); err == nil && now.Sub(cache[key].ProbedAt) < probeCacheTTL {
		res = reachFail
		if cache[key].OK {
			res = reachOK
		}
	} else {
		res = probe(bi, model, probeTimeout)
		// Only definitive outcomes (ok/fail) are cached; an inconclusive
		// probe (timeout, closed stream, missing binary, auth-blocked
		// interactive backend) always re-probes and reports unknown.
		if res == reachOK || res == reachFail {
			_ = recordProbe(cachePath, key, res == reachOK, now)
		}
	}
	switch res {
	case reachOK:
		return doctorCheck{Name: name, Status: statusOK, Detail: fmt.Sprintf("%s on %s is servable", shown, bi.name)}
	case reachFail:
		return doctorCheck{
			Name:        name,
			Status:      statusFail,
			Detail:      fmt.Sprintf("%s on %s is not servable", shown, bi.name),
			Remediation: "pick another model in the board's settings, or fix the backend's provider/auth config",
		}
	}
	return doctorCheck{Name: name, Status: statusUnknown, Detail: fmt.Sprintf("could not probe %s on %s", shown, bi.name)}
}

// modelIDRefused reports a model id the backend is known to refuse by its
// spelling, and the spelling it takes (agent.ClaudeModelIDHint). Only the
// claude backend has such a rule: the same models are spelled with a dot
// by other CLIs, so a profile moved between backends carries ids its new
// one rejects.
func modelIDRefused(bi backendInfo, model string) (string, bool) {
	if bi.name != "claude" {
		return "", false
	}
	return agent.ClaudeModelIDHint(model)
}

// consultChecks emits the consult:<backend> check for the backend that
// answers a card's consult. A consult runs in the main checkout, so it is
// read-only only where the backend can strip its own write tools
// (engine.ConsultConfined); on any other it still runs and can write
// there, which is worth a warning. A backend gummi has no capabilities for
// is not reported either way.
func consultChecks(def string) []doctorCheck {
	caps, ok := agent.CapabilitiesFor(def)
	if !ok {
		return nil
	}
	if engine.ConsultConfined(caps) {
		return []doctorCheck{{
			Name: "consult:" + def, Status: statusOK,
			Detail: "consult runs read-only on " + def + ": its write tools are stripped",
		}}
	}
	return []doctorCheck{{
		Name: "consult:" + def, Status: statusWarn, Detail: engine.ConsultNotice(def),
		Remediation: "run sessions on claude or opencode to confine a consult, or treat a consult there as able to write",
	}}
}

// skillPackChecks reports the workspace skill pack (DESIGN §23): whether it
// exists and what sessions read from it, whether a curator is configured
// and can run, and — once, here rather than on every session — each
// backend sessions run on that the pack is not delivered to, whose
// sessions run without the pack. It reads the pack and never makes it.
func skillPackChecks(ctx context.Context, cfg config.Config, ws state.Workspace, backends []string) []doctorCheck {
	var checks []doctorCheck
	pack := skillpack.New(ws.GummiDir(), ws.StateDir())
	inUse := false
	switch rev := pack.Published(ctx); {
	case !pack.Exists():
		checks = append(checks, doctorCheck{
			Name: "skills:pack", Status: statusOK,
			Detail: "no skill pack yet — it is made at " + pack.Dir + " on the curator's first run",
		})
	case rev == "":
		checks = append(checks, doctorCheck{
			Name: "skills:pack", Status: statusWarn,
			Detail:      "the skill pack at " + pack.Dir + " has no published revision, so no session gets it",
			Remediation: "run the curator from the board (E, or Skills on the web page), or point " + skillpack.PublishedRef + " at the pack's tip",
		})
	default:
		skills, err := pack.Skills(ctx, rev)
		if err != nil {
			checks = append(checks, doctorCheck{
				Name: "skills:pack", Status: statusWarn,
				Detail:      "the skill pack's published revision cannot be read, so no session gets it: " + err.Error(),
				Remediation: "inspect the repository at " + pack.Dir,
			})
			break
		}
		inUse = len(skills) > 0
		checks = append(checks, doctorCheck{
			Name: "skills:pack", Status: statusOK,
			Detail: fmt.Sprintf("skill pack at %s: %d skill%s published at %s", pack.Dir, len(skills), plural(len(skills)), shortRev(rev)),
		})
	}

	if c := cfg.Curator; c == nil {
		checks = append(checks, doctorCheck{
			Name: "skills:curator", Status: statusOK,
			Detail: "no curator configured — nothing distils sessions into the pack and nothing spends on it",
		})
	} else {
		inUse = true
		checks = append(checks, curatorCheck(c))
	}

	// Sessions on a backend the pack is not delivered to (§23.2) run without
	// the pack. Only worth a warning once there is a pack to miss.
	for _, name := range backends {
		caps, ok := agent.CapabilitiesFor(name)
		if !ok || caps.SkillDirs {
			continue
		}
		detail := name + " is not one of the backends gummi delivers the skill pack to, so its sessions run without it"
		chk := doctorCheck{Name: "skills:" + name, Status: statusOK, Detail: detail}
		if inUse {
			chk.Status = statusWarn
			chk.Remediation = "run sessions on claude, copilot or opencode for them to get the pack"
		}
		checks = append(checks, chk)
	}
	return checks
}

// curatorCheck reads a configured curator back: what it runs on, what it
// may spend, when it runs, and whether its backend can reach the tools it
// curates through.
func curatorCheck(c *config.Curator) doctorCheck {
	model := cmp.Or(c.Model, "the backend's default model")
	monthly := "no monthly cap"
	if c.Monthly > 0 {
		monthly = fmt.Sprintf("%g credits a month", c.Monthly)
	}
	sched := cmp.Or(strings.TrimSpace(c.Schedule), config.DefaultCuratorSchedule)
	detail := fmt.Sprintf("curator on %s (%s), %g credits per run, %s, schedule %s", c.Backend, model, c.Budget, monthly, sched)
	chk := doctorCheck{Name: "skills:curator", Status: statusOK, Detail: detail}
	if _, err := engine.CuratorCron(c); err != nil {
		chk.Status = statusWarn
		chk.Detail += " — the schedule does not compile, so it never runs on its own: " + err.Error()
		chk.Remediation = "fix curator.schedule in .gummi/config.yaml (a cron line or @daily, @weekly, …)"
		return chk
	}
	caps, known := agent.CapabilitiesFor(c.Backend)
	switch {
	case !known:
		chk.Status = statusWarn
		chk.Detail += " — gummi does not know backend " + c.Backend
		chk.Remediation = "set curator.backend in .gummi/config.yaml to claude, copilot, opencode or headless"
	case !caps.ClientTools && !caps.MCPTools:
		chk.Status = statusWarn
		chk.Detail += " — " + c.Backend + " cannot reach gummi's tools, so it cannot curate"
		chk.Remediation = "set curator.backend in .gummi/config.yaml to a backend that reaches gummi's tools"
	default:
		switch bi := backendInfoFor(c.Backend); {
		case bi.bin == "":
			chk.Status = statusWarn
			chk.Detail += " — GUMMI_AGENT_CMD is empty, so its runs fail"
			chk.Remediation = "set GUMMI_AGENT_CMD to the agent command line, or set curator.backend in .gummi/config.yaml to another backend"
		case !onPath(bi.bin):
			chk.Status = statusWarn
			chk.Detail += fmt.Sprintf(" — %q is not on PATH, so its runs fail", bi.bin)
			chk.Remediation = "install " + bi.bin + ", or set curator.backend in .gummi/config.yaml to another backend"
		}
	}
	return chk
}

func shortRev(rev string) string {
	if len(rev) > 12 {
		return rev[:12]
	}
	return rev
}

// The check REPORTS itself as "budget", not "envelope". The env var and
// the flag keep their names — they are an API scripts already call — but
// the word a human reads is the plain one, matching the TUI, which stopped
// calling a spend cap an "envelope" for the same reason: nobody outside
// this codebase knows what an envelope is.
func envelopeCheck() doctorCheck {
	v := strings.TrimSpace(os.Getenv("GUMMI_ENVELOPE"))
	if v == "" {
		return doctorCheck{
			Name: "budget", Status: statusWarn,
			Detail:      fmt.Sprintf("GUMMI_ENVELOPE is unset — no default spend budget (the board prefills %s; headless runs have none)", domain.FormatDollars(ui.DefaultEnvelopeCredits)),
			Remediation: "pass --envelope <dollars> per run, or export GUMMI_ENVELOPE=<dollars> (headless runs refuse to start without a budget)",
		}
	}
	n, err := domain.ParseDollars(v)
	if err != nil || n <= 0 {
		return doctorCheck{
			Name: "budget", Status: statusWarn, Detail: "GUMMI_ENVELOPE=" + v + " is not a positive dollar amount",
			Remediation: "set GUMMI_ENVELOPE to a positive dollar amount, like 5 or 12.50",
		}
	}
	if float64(n) < domain.TurnReserveCredits {
		return doctorCheck{
			Name: "budget", Status: statusWarn,
			Detail:      fmt.Sprintf("GUMMI_ENVELOPE=%s is below one agent turn (~%s)", domain.FormatDollars(float64(n)), domain.FormatDollars(domain.TurnReserveCredits)),
			Remediation: "raise it so stage budgets aren't floored at a single turn and overshoot the cap",
		}
	}
	return doctorCheck{Name: "budget", Status: statusOK, Detail: fmt.Sprintf("spend budget: %s per run", domain.FormatDollars(float64(n)))}
}

// lockCheck probes the workspace's exclusive lock and releases it
// immediately — reporting "busy" when another board host (a TUI or
// `gummi web`) holds it, so a caller learns a second board would refuse
// before opening one. Headless drives hold per-card locks (not this
// one), so a live run does not show up here.
func lockCheck(ws state.Workspace) doctorCheck {
	release, err := state.AcquireLock(ws.LockFile())
	switch {
	case errors.Is(err, state.ErrLocked):
		return lockHeldCheck(ws)
	case err != nil:
		return doctorCheck{Name: "lock", Status: statusWarn, Detail: "could not probe the workspace lock: " + err.Error()}
	default:
		release()
		return doctorCheck{Name: "lock", Status: statusOK, Detail: "workspace is free"}
	}
}

// lockHeldCheck is lockCheck's warning for a lock someone else holds,
// naming the holder from the record the board host keeps beside the lock
// (state.InstanceHolder): a TUI and `gummi web` are both board hosts, and
// telling someone to "close the other TUI" while a browser has the board
// sends them looking for a terminal that does not exist.
func lockHeldCheck(ws state.Workspace) doctorCheck {
	h, err := state.ReadInstanceHolder(ws)
	if err != nil {
		// An older gummi, or a holder caught between taking the lock and
		// writing its record: all that is known is that something has it.
		return doctorCheck{
			Name: "lock", Status: statusWarn, Detail: "workspace busy — another gummi board holds it",
			Remediation: "close the other board (a TUI, or stop gummi web) before opening one here",
		}
	}
	where := fmt.Sprintf("pid %d", h.PID)
	if h.Hostname != "" {
		where += " on " + h.Hostname
	}
	// A doctor served by the board that holds the lock — gummi web's own
	// Doctor view — is looking at itself. Telling it to stop gummi web
	// before opening the TUI warned the reader about the page they were
	// reading, as the one non-ok line on an otherwise ready board.
	if h.PID == os.Getpid() && (h.Hostname == "" || h.Hostname == thisHost()) {
		detail := "held by this board"
		if h.Host == state.HostWeb {
			detail += " — gummi web serves it"
			if h.URL != "" {
				detail += " at " + h.URL
			}
		}
		return doctorCheck{
			Name: "lock", Status: statusOK, Detail: detail + " (" + where + ")",
			Remediation: "a second board here would be refused while this one runs; status/spec/diff/watch/doctor take no lock",
		}
	}
	if h.Host == state.HostWeb {
		detail := "workspace busy — gummi web serves this board"
		fix := "open the board in the browser, or stop gummi web before opening the TUI"
		if h.URL != "" {
			detail += " at " + h.URL
			fix = "open the board at " + h.URL + ", or stop gummi web before opening the TUI"
		}
		return doctorCheck{Name: "lock", Status: statusWarn, Detail: detail + " (" + where + ")", Remediation: fix}
	}
	return doctorCheck{
		Name: "lock", Status: statusWarn, Detail: "workspace busy — another TUI holds it (" + where + ")",
		Remediation: "close the other TUI before opening the board",
	}
}

// thisHost is this machine's hostname, "" when it cannot be read.
func thisHost() string {
	h, _ := os.Hostname()
	return h
}

// backendInfo describes the selected agent backend without starting it — the
// binary it needs, whether it is a generic headless command, and the
// interactive login command to hand a human if auth is missing.
type backendInfo struct {
	name     string
	bin      string // primary binary the adapter needs ("" = headless with an empty command)
	login    string // interactive login command surfaced to the human
	headless bool
}

func (bi backendInfo) installHint(isDefault bool) string {
	if bi.headless {
		return "install " + bi.bin + " (the GUMMI_AGENT_CMD agent), or point GUMMI_AGENT_CMD at an available one"
	}
	if !isDefault {
		return "install the " + bi.name + " CLI (" + bi.bin + "), or re-point the roles that need it in .gummi/profiles.yaml"
	}
	return "install the " + bi.name + " CLI (" + bi.bin + "), or select another backend via GUMMI_AGENT"
}

// backendInfoFor describes one named backend — the same mapping
// startAdapter (main.go) uses, without constructing the agent, so doctor
// can report each required backend offline.
func backendInfoFor(name string) backendInfo {
	switch name {
	case "claude":
		return backendInfo{name: "claude", bin: cmp.Or(os.Getenv("GUMMI_CLAUDE_BIN"), "claude"), login: "authenticate the Claude Code CLI (`claude`)"}
	case "opencode":
		return backendInfo{name: "opencode", bin: cmp.Or(os.Getenv("GUMMI_OPENCODE_BIN"), "opencode"), login: "opencode auth login"}
	case "headless":
		return backendInfo{name: "headless", bin: firstField(os.Getenv("GUMMI_AGENT_CMD")), headless: true}
	case "copilot":
		return backendInfo{name: "copilot", bin: "copilot", login: "gh auth login  (authenticate GitHub Copilot)"}
	}
	return backendInfo{name: ""}
}

func firstField(s string) string {
	if f := strings.Fields(s); len(f) > 0 {
		return f[0]
	}
	return ""
}

func isDir(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

func isFile(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir()
}

// envChecks emits one env:<name> check per configured prerequisite,
// probing it in dir. The result is advisory: PRESENT maps to ok, while
// ABSENT or errored maps to warn so that missing machinery never flips
// doctor's Ready bit.
func envChecks(cfg config.Config, dir string) []doctorCheck {
	if len(cfg.Env) == 0 {
		return nil
	}
	results := envprobe.Run(context.Background(), dir, cfg.Env)
	checks := make([]doctorCheck, 0, len(results))
	for _, r := range results {
		status := statusWarn
		if r.Present && r.Err == nil {
			status = statusOK
		}
		probe := cfg.Env[r.Name].Probe
		detail := fmt.Sprintf("%s — probe: %s — %s", r.Describe, probe, envprobe.StatusString(r))
		checks = append(checks, doctorCheck{Name: "env:" + r.Name, Status: status, Detail: detail})
	}
	return checks
}

// sandboxChecks reports the workspace's resolved sandbox mode against the
// default backend, from the static agent.CapabilitiesFor view rather than
// a live adapter, so doctor never constructs an engine or backend. enforce
// with a coverage gap fails; everything else reports ok with the mode.
func sandboxChecks(cfg config.Config, def string) []doctorCheck {
	c, _ := agent.CapabilitiesFor(def)
	caps := map[string]agent.Capabilities{def: c}
	res := sandbox.Resolve(sandbox.Mode(cfg.Sandbox), []string{def}, caps)
	detail := "mode=" + string(res.Mode)
	sb := doctorCheck{Name: "sandbox", Status: statusOK, Detail: detail}
	if res.Mode == sandbox.ModeEnforce && len(res.Gaps) > 0 {
		sb = doctorCheck{
			Name:        "sandbox",
			Status:      statusFail,
			Detail:      detail + " — no tool coverage on " + def,
			Remediation: "run sessions on a backend that reaches gummi's tools (ClientTools or MCPTools), or lower sandbox to warn/off",
		}
	}
	return []doctorCheck{sb, writeCageCheck(def, c)}
}

// writeCageCheck reports how far the default backend confines its own
// file writes — the fact an operator needs before picking it, not after a
// run goes wrong.
//
// It exists because "sandbox: enforce" reads like a promise it does not
// make. That mode refuses backends without tool coverage; it confines
// nothing. What actually keeps a role's writes in its worktree is the
// backend's own file-tool policy,
// and that varies: claude and opencode pin their file tools to the
// session's working directory, while copilot and headless are
// merely started there. A weaker model routed at the second tier is held
// by the prompt alone — which is how a reviewer once wrote a feature's
// files into the operator's main checkout.
//
// Warn, never fail: the cwd tier is a legitimate configuration, and this
// check's job is to make the choice visible, not to make it for the
// operator. And the caveat rides on every backend, including a fully
// caged one: NO backend confines shell commands.
func writeCageCheck(def string, caps agent.Capabilities) doctorCheck {
	const shellNote = "no backend cages shell commands on any tier — nothing at all backstops a shell write outside the worktree"
	if caps.WriteCage == agent.WriteCagePaths {
		return doctorCheck{
			Name:   "write-cage",
			Status: statusOK,
			Detail: def + "'s file tools are caged to the session's worktree; " + shellNote,
		}
	}
	return doctorCheck{
		Name:   "write-cage",
		Status: statusWarn,
		Detail: def + "'s file tools are uncaged — started in the worktree, free to write outside it; " + shellNote,
		Remediation: "run sessions on a backend that pins its file tools to the working directory (claude, opencode) " +
			"if you want worktree discipline held by the harness rather than by the model",
	}
}

// guardedChecks reports, when permissions: guarded is set, whether the
// default backend can honor it; with allow-all there is nothing to check.
// A backend absent from agent.GuardedSupport's matrix is never flagged.
func guardedChecks(cfg config.Config, def string) []doctorCheck {
	if !cfg.Guarded() {
		return nil
	}
	if support, known := agent.GuardedSupport(def); known && !support {
		return []doctorCheck{{
			Name:        "guarded",
			Status:      statusFail,
			Detail:      fmt.Sprintf("backend %q cannot honor guarded permissions", def),
			Remediation: "run sessions on a guarded-capable backend (copilot), or set permissions: allow-all",
		}}
	}
	return []doctorCheck{{Name: "guarded", Status: statusOK, Detail: "guarded permissions honored by " + def}}
}

// configLayeringChecks renders one line per top-level config field showing
// which file supplied the winning value, plus one existence check per
// configured instruction path so bad entries are visible rather than silently
// skipped.
func configLayeringChecks(cfg config.Config, sources map[string]string, userPath, workspacePath, wsRoot string) []doctorCheck {
	var checks []doctorCheck

	sourceLabel := func(src string) string {
		switch src {
		case "default":
			return "default"
		case userPath:
			return "user: " + userPath
		case workspacePath:
			return "workspace: " + workspacePath
		default:
			// Instructions concatenates both layers; render the combined
			// source as explicit user/workspace labels to match scalar fields.
			parts := strings.Split(src, ",")
			labels := make([]string, 0, len(parts))
			for _, p := range parts {
				switch p {
				case userPath:
					labels = append(labels, "user: "+p)
				case workspacePath:
					labels = append(labels, "workspace: "+p)
				default:
					labels = append(labels, "source: "+p)
				}
			}
			return strings.Join(labels, ", ")
		}
	}

	render := func(key string) {
		src := sources[key]
		if src == "" {
			src = "default"
		}
		var value string
		switch key {
		case "permissions":
			value = cfg.Permissions
		case "sandbox":
			value = cfg.Sandbox
		case "repo":
			value = cfg.Repo
		case "repos":
			value = strings.Join(sortedStringKeys(cfg.Repos), ", ")
		case "instructions":
			value = strings.Join(cfg.Instructions, ", ")
		}
		if value == "" {
			value = "(unset)"
		}
		detail := fmt.Sprintf("%s (%s)", value, sourceLabel(src))
		checks = append(checks, doctorCheck{Name: "config:" + key, Status: statusOK, Detail: detail})
	}

	render("permissions")
	render("sandbox")
	render("repo")
	render("repos")
	render("instructions")

	var envKeys []string
	for k := range cfg.Env {
		envKeys = append(envKeys, k)
	}
	sort.Strings(envKeys)
	for _, k := range envKeys {
		src := sources["env."+k]
		if src == "" {
			src = "default"
		}
		detail := cfg.Env[k].Describe
		if detail == "" {
			detail = cfg.Env[k].Probe
		}
		detail += " (" + sourceLabel(src) + ")"
		checks = append(checks, doctorCheck{Name: "config:env." + k, Status: statusOK, Detail: detail})
	}

	for _, inst := range cfg.Instructions {
		var status, detail string
		if _, err := os.Stat(inst); err != nil {
			status = statusFail
			detail = fmt.Sprintf("%s: %v", inst, err)
		} else {
			status = statusOK
			detail = inst + " exists"
		}
		detail += " (" + sourceLabel(sources["instructions"]) + ")"
		checks = append(checks, doctorCheck{Name: "config:instructions." + inst, Status: status, Detail: detail})
	}

	// A hook line is a shell command, so most of it cannot be checked
	// ahead of time — but the common shape is a path to a script, and a
	// typo there is otherwise invisible forever: the dispatcher discards
	// what the shell says about it. So when the line starts with
	// something path-shaped, stat it. A workspace with no hooks stays
	// silent: reporting "(unset)" for an opt-in surface is noise.
	for i, h := range cfg.Hooks {
		status, remedy := statusOK, ""
		detail := h.Describe()
		if path, ok := hookScriptPath(h.Run, wsRoot); ok {
			switch info, err := os.Stat(path); {
			case err != nil:
				status = statusFail
				detail += " — " + path + " is not there"
				remedy = "fix the path, or drop the entry: a hook that cannot start fails silently"
			case info.Mode()&0o111 == 0:
				status = statusFail
				detail += " — " + path + " is not executable"
				remedy = "chmod +x " + path
			}
		}
		checks = append(checks, doctorCheck{
			Name:        fmt.Sprintf("config:hooks.%d", i),
			Status:      status,
			Detail:      detail + " (" + sourceLabel(sources["hooks"]) + ")",
			Remediation: remedy,
		})
	}

	return checks
}

// configLoadErr reports the error, if any, from loading the layered config
// for the workspace containing cwd — the same load resolveAllRoots does
// before it resolves anything. It exists so the repo check can tell "the
// config does not load" from "the config loads and names a bad repo".
func configLoadErr(cwd string) error {
	ws := cwd
	if found, ok := findGummiRoot(cwd); ok {
		ws = found
	}
	userPath, err := config.UserConfigPath()
	if err != nil {
		userPath = ""
	}
	_, _, err = config.LoadLayered(userPath, filepath.Join(gummidir.Resolve(ws), "config.yaml"))
	return err
}

// shellMeta are the characters that would make a `run:` line's first word
// something other than the literal program the shell starts — an
// expansion, a quote, a subshell, an assignment prefix. Only the first
// word is scanned: whatever follows it (arguments, a pipe, a redirect,
// `&&`) does not change which program runs first, and the documented
// shape forwards the event as "$1" after the script name.
const shellMeta = "$`\\\"'|&;<>(){}[]*?!#=\n"

// shellBuiltins are first words that name no file: statting or looking them
// up would fail on a perfectly good hook line.
var shellBuiltins = map[string]bool{
	":": true, ".": true, "true": true, "false": true, "echo": true, "printf": true,
	"cd": true, "exec": true, "eval": true, "exit": true, "export": true, "read": true,
	"set": true, "unset": true, "shift": true, "test": true, "trap": true, "wait": true,
	"source": true, "if": true, "for": true, "while": true, "until": true, "case": true,
}

// hookScriptPath resolves the file a hook line will run, when that can be
// known without running it: a path-shaped first word (absolute, ~-relative,
// ./-relative, or any word with a slash) resolved against wsRoot — the
// dispatcher's own working directory — or a bare command name looked up on
// PATH. It gives up (false) on anything the shell could reinterpret, which
// is the honest answer for a surface whose whole point is shell freedom.
func hookScriptPath(run, wsRoot string) (string, bool) {
	first, _, _ := strings.Cut(strings.TrimSpace(run), " ")
	if first == "" || shellBuiltins[first] || strings.ContainsAny(first, shellMeta) {
		return "", false
	}
	if !strings.Contains(first, "/") {
		path, err := exec.LookPath(first)
		if err != nil {
			return first, true // reported as "not there", which is what sh will say
		}
		return path, true
	}
	if strings.HasPrefix(first, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", false
		}
		first = filepath.Join(home, first[2:])
	}
	if !filepath.IsAbs(first) {
		first = filepath.Join(wsRoot, first)
	}
	return first, true
}

func sortedStringKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// forkDriftStatus reports whether any feature's recorded fork point is no
// longer an ancestor of its own repository's main HEAD. It is read-only and
// decoyDBCheck reports an empty .gummi/gummi.db sitting beside the real
// store at .gummi/state/gummi.db. gummi never creates that path — sqlite3
// does, silently, for anyone who types the shorter one:
//
//	sqlite3 .gummi/gummi.db "select ..."   # creates an empty db, returns nothing
//
// The query then succeeds with no rows, and the file stays behind to make
// the same promise to the next reader. It has already cost one session a
// wrong conclusion (per-stage spend read as absent when it was merely in
// the other file), which is exactly the failure a decoy produces: not an
// error, an answer that is quietly empty. Advisory, and never removed
// automatically — deleting a file that might be someone's own is not
// doctor's call.
func decoyDBCheck(ws state.Workspace) doctorCheck {
	decoy := filepath.Join(ws.GummiDir(), "gummi.db")
	ok := doctorCheck{Name: "decoy-db", Status: statusOK, Detail: "no stray database beside the state store"}
	fi, err := os.Lstat(decoy)
	if err != nil || fi.IsDir() {
		return ok
	}
	// A non-empty file at that path is somebody's real database, not the
	// accident this check is about; say so rather than calling it a decoy.
	what := "an empty"
	if fi.Size() > 0 {
		what = fmt.Sprintf("a %d-byte", fi.Size())
	}
	return doctorCheck{
		Name:   "decoy-db",
		Status: statusWarn,
		Detail: fmt.Sprintf("%s is %s file; the real state store is %s", decoy, what, ws.DBFile()),
		Remediation: fmt.Sprintf("a tool was pointed at the wrong path (sqlite3 creates the file it cannot find). "+
			"Query %s instead, and `rm %s` once you have checked it holds nothing you want", ws.DBFile(), decoy),
	}
}

// repoLabel renders a card's repository name for doctor's fork-drift
// report; the empty name (the workspace default) reads as "default".
func repoLabel(name string) string {
	if name == "" {
		return "default"
	}
	return name
}

// gitIdentityCheck resolves whether root can author a commit — a
// repo-local, global, or system user.name/user.email all count, since any
// of them lets a squash merge in this repo succeed. `git var
// GIT_AUTHOR_IDENT` performs the exact resolution git itself runs
// immediately before writing a commit (checking with git rather than
// reading a config file ourselves, so a scope this process doesn't know
// to look at — global, system, an include.path — still counts). A repo
// with no identity anywhere fails here exactly the way a real squash
// merge would — "*** Please tell me who you are." — but for free, before
// any stage has run or any credit has been spent, instead of at the last
// keystroke of a full run.
//
// A *git that ran* and said so (an *exec.ExitError) is a confirmed gap and
// fails readiness; anything else — git missing from PATH, unreadable
// worktree, some other launch failure — is a probe limitation doctor
// cannot tell apart from a healthy repo, and reads unknown rather than
// asserting a fail it did not actually establish (mirroring reach's own
// unknown-never-blocks rule).
func gitIdentityCheck(name, root string) doctorCheck {
	out, err := exec.CommandContext(context.Background(), "git", "-C", root, "var", "GIT_AUTHOR_IDENT").Output()
	if err != nil {
		ee, ok := err.(*exec.ExitError)
		if !ok {
			return doctorCheck{
				Name: name, Status: statusUnknown,
				Detail: "could not probe git identity: " + err.Error(),
			}
		}
		detail := "git cannot resolve a commit identity"
		if line := lastNonEmptyLine(string(ee.Stderr)); line != "" {
			detail = line
		}
		return doctorCheck{
			Name:   name,
			Status: statusFail,
			Detail: detail,
			Remediation: fmt.Sprintf(
				"run `git -C %s config user.name \"Your Name\"` and `git -C %s config user.email you@example.com` (add --global to set it once for every repo)",
				root, root),
		}
	}
	return doctorCheck{
		Name:   name,
		Status: statusOK,
		Detail: "commits will be authored as " + identNameEmail(strings.TrimSpace(string(out))),
	}
}

// identNameEmail trims GIT_AUTHOR_IDENT's trailing "<epoch> <tz>" down to
// "Name <email>" for a readable check detail.
func identNameEmail(ident string) string {
	if i := strings.Index(ident, ">"); i >= 0 {
		return strings.TrimSpace(ident[:i+1])
	}
	return ident
}

// lastNonEmptyLine returns the last non-blank line of s, trimmed. git's own
// missing-identity error is a multi-line nudge ("*** Please tell me who you
// are." plus the two commands to run) ending in the one line — `fatal:
// empty ident name ...` — worth surfacing in a one-line check detail.
func lastNonEmptyLine(s string) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" {
			return l
		}
	}
	return ""
}

// isGitRepoRoot reports whether dir looks like a git working-tree root:
// .git is either a directory (normal checkout) or a gitdir-pointer file
// (worktrees, submodules).
func isGitRepoRoot(dir string) bool {
	return isDir(filepath.Join(dir, ".git")) || isFile(filepath.Join(dir, ".git"))
}

// isAncestorFailure reports whether err means "not an ancestor" (git's
// --is-ancestor exit status 1) rather than "could not run / unreadable
// repo". Only the former is treated as drift; anything else degrades to a
// readable-but-quiet ok.
func isAncestorFailure(err error) bool {
	if ee, ok := err.(*exec.ExitError); ok {
		return ee.ExitCode() == 1
	}
	return false
}

// renderDoctor prints the human-readable checklist with a status glyph and
// an indented remediation line where present.
func renderDoctor(w io.Writer, r doctorReport) {
	head := "not ready"
	if r.Ready {
		head = "ready"
	}
	fmt.Fprintf(w, "gummi doctor — %s\n", head)
	for _, c := range r.Checks {
		fmt.Fprintf(w, "  %s %-10s %s\n", statusGlyph(c.Status), c.Name, c.Detail)
		if c.Remediation != "" && c.Status != statusOK {
			fmt.Fprintf(w, "      → %s\n", c.Remediation)
		}
	}
}

func statusGlyph(status string) string {
	switch status {
	case statusOK:
		return "✓"
	case statusWarn:
		return "!"
	case statusFail:
		return "✗"
	default:
		return "?"
	}
}
