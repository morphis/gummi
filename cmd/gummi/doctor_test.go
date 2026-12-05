package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/config"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/skillpack"
	"github.com/morphis/gummi/internal/state"
	"github.com/morphis/gummi/internal/worktree"
)

// clearDoctorEnv neutralizes every environment variable buildDoctorReport
// reads, so a test sees exactly what it sets (the suite runs inside other
// agents whose env would otherwise leak in). t.Setenv also restores them.
func clearDoctorEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{
		"GUMMI_AGENT", "GUMMI_AGENT_CMD", "GUMMI_CLAUDE_BIN", "GUMMI_OPENCODE_BIN",
		"GUMMI_ENVELOPE",
	} {
		t.Setenv(k, "")
	}
}

func TestConfigLayeringChecksSourceFiles(t *testing.T) {
	clearDoctorEnv(t)
	wsDir := gitRepo(t)
	userPath := filepath.Join(t.TempDir(), "user.yaml")
	wsPath := filepath.Join(wsDir, ".gummi", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(wsPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(userPath, []byte("permissions: guarded\nenv:\n  docker:\n    probe: docker info\n    describe: Docker\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wsPath, []byte("permissions: allow-all\nenv:\n  docker:\n    probe: docker version\n    describe: Docker daemon\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, sources, err := config.LoadLayered(userPath, wsPath)
	if err != nil {
		t.Fatal(err)
	}
	checks := configLayeringChecks(cfg, sources, userPath, wsPath, wsDir)
	c := checkByName(doctorReport{Checks: checks}, "config:permissions")
	if c.Status != statusOK || !strings.Contains(c.Detail, "workspace: "+wsPath) {
		t.Errorf("permissions check = %+v", c)
	}
	c = checkByName(doctorReport{Checks: checks}, "config:env.docker")
	if c.Status != statusOK || !strings.Contains(c.Detail, "workspace: "+wsPath) {
		t.Errorf("env.docker check = %+v", c)
	}
	c = checkByName(doctorReport{Checks: checks}, "config:repo")
	if c.Status != statusOK || !strings.Contains(c.Detail, "(default)") {
		t.Errorf("repo check = %+v", c)
	}
}

func TestConfigLayeringChecksMissingInstruction(t *testing.T) {
	clearDoctorEnv(t)
	wsDir := gitRepo(t)
	wsPath := filepath.Join(wsDir, ".gummi", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(wsPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wsPath, []byte("instructions:\n  - /no/such/file.md\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, sources, err := config.LoadLayered(filepath.Join(t.TempDir(), "missing.yaml"), wsPath)
	if err != nil {
		t.Fatal(err)
	}
	checks := configLayeringChecks(cfg, sources, "", wsPath, wsDir)
	c := checkByName(doctorReport{Checks: checks}, "config:instructions./no/such/file.md")
	if c.Status != statusFail || !strings.Contains(c.Detail, "/no/such/file.md") {
		t.Errorf("missing instruction check = %+v", c)
	}
}

func TestDoctorConfigLoadErrorProducesFailingCheck(t *testing.T) {
	clearDoctorEnv(t)
	wsDir := gitRepo(t)
	wsPath := filepath.Join(wsDir, ".gummi", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(wsPath), 0o755); err != nil {
		t.Fatal(err)
	}
	// Invalid YAML triggers a config:load fail, but the rest of the report
	// still renders (workspace falls back to empty config).
	if err := os.WriteFile(wsPath, []byte("permissions: yolo\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	r := buildDoctorReport(wsDir, doctorOpts{})
	if c := checkByName(r, "config:load"); c.Status != statusFail || !strings.Contains(c.Detail, "permissions") {
		t.Errorf("config:load check = %+v", c)
	}
	if c := checkByName(r, "config:permissions"); c.Status != statusOK {
		t.Errorf("config:permissions should still render, got %+v", c)
	}
}

// gitRepo makes a temp dir a real, minimal git repository with a local
// commit identity configured. Most of buildDoctorReport only stats .git
// and never shells out, but the git-identity check does run real git
// against the resolved repo root, so a fixture merely named ".git" is no
// longer enough — this gives every caller a repo git will actually work
// with, identity included, for free.
func gitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		if out, err := exec.CommandContext(context.Background(), "git",
			append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q", "-b", "main")
	git("config", "user.name", "t")
	git("config", "user.email", "t@e.invalid")
	return dir
}

// fakeAgentOnPath drops an executable named bin into a fresh dir and puts
// that dir on PATH, so a headless backend check finds it hermetically.
func fakeAgentOnPath(t *testing.T, bin string) {
	t.Helper()
	fakeAgentsOnPath(t, bin)
}

// fakeAgentsOnPath drops several executables into one fresh dir and puts
// that dir on PATH, so a report can probe multiple backends at once.
func fakeAgentsOnPath(t *testing.T, bins ...string) {
	t.Helper()
	dir := t.TempDir()
	for _, bin := range bins {
		p := filepath.Join(dir, bin)
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// The whole point of a hermetic PATH is that only these named fakes
	// are found — a real backend binary the dev/CI machine happens to have
	// installed must not leak into a check's result. git-identity now
	// shells out to real git regardless, though, so a symlink to the real
	// `git` joins the fakes: real git init/config, still nothing else on
	// PATH. Best-effort — a caller with no git on its own PATH gets the
	// hermetic dir unchanged, same as before this check existed.
	if realGit, err := exec.LookPath("git"); err == nil {
		_ = os.Symlink(realGit, filepath.Join(dir, "git"))
	}
	t.Setenv("PATH", dir)
}

func checkByName(r doctorReport, name string) doctorCheck {
	for _, c := range r.Checks {
		if c.Name == name {
			return c
		}
	}
	return doctorCheck{}
}

// A repo with a present headless backend binary and a healthy envelope
// reports ready (workspace warns don't block). auth is handled
// by the headless child, so it reads as ok.
func TestDoctorReadyWithHeadlessAuth(t *testing.T) {
	clearDoctorEnv(t)
	repo := gitRepo(t)
	fakeAgentOnPath(t, "fakeagent")
	t.Setenv("GUMMI_AGENT", "headless")
	t.Setenv("GUMMI_AGENT_CMD", "fakeagent --serve")
	t.Setenv("GUMMI_ENVELOPE", "500")

	r := buildDoctorReport(repo, doctorOpts{})
	if !r.Ready {
		t.Fatalf("expected ready, got not ready: %+v", r.Checks)
	}
	if c := checkByName(r, "backend:headless"); c.Status != statusOK {
		t.Errorf("backend = %+v, want ok", c)
	}
	if c := checkByName(r, "auth:headless"); c.Status != statusOK {
		t.Errorf("auth = %+v, want ok", c)
	}
	if c := checkByName(r, "budget"); c.Status != statusOK {
		t.Errorf("envelope = %+v, want ok", c)
	}
}

// A selected backend whose binary is absent fails readiness.
func TestDoctorBackendMissingBinary(t *testing.T) {
	clearDoctorEnv(t)
	t.Setenv("GUMMI_AGENT", "claude")
	t.Setenv("GUMMI_CLAUDE_BIN", "gummi-no-such-binary-xyz")

	r := buildDoctorReport(gitRepo(t), doctorOpts{})
	if c := checkByName(r, "backend:claude"); c.Status != statusFail {
		t.Errorf("backend = %+v, want fail", c)
	}
	if r.Ready {
		t.Error("report is ready with a missing backend binary")
	}
}

// An unset envelope warns but does not block readiness (a run can still pass
// --envelope); a sub-turn envelope also warns.
func TestDoctorEnvelopeWarnDoesNotBlock(t *testing.T) {
	clearDoctorEnv(t)
	repo := gitRepo(t)
	fakeAgentOnPath(t, "fakeagent")
	t.Setenv("GUMMI_AGENT", "headless")
	t.Setenv("GUMMI_AGENT_CMD", "fakeagent")
	// no envelope, no BYOK (auth becomes n/a for headless).

	r := buildDoctorReport(repo, doctorOpts{})
	if c := checkByName(r, "budget"); c.Status != statusWarn {
		t.Errorf("envelope = %+v, want warn", c)
	}
	if !r.Ready {
		t.Errorf("an unset envelope should not block readiness: %+v", r.Checks)
	}

	t.Setenv("GUMMI_ENVELOPE", "0.05") // below one turn
	r = buildDoctorReport(gitRepo(t), doctorOpts{})
	if c := checkByName(r, "budget"); c.Status != statusWarn {
		t.Errorf("sub-turn envelope = %+v, want warn", c)
	}
}

// A non-repo directory fails the repo check and blocks readiness.
func TestDoctorNoRepoFails(t *testing.T) {
	clearDoctorEnv(t)
	r := buildDoctorReport(t.TempDir(), doctorOpts{})
	if c := checkByName(r, "repo"); c.Status != statusFail {
		t.Errorf("repo = %+v, want fail", c)
	}
	if r.Ready {
		t.Error("report is ready outside a git repo")
	}
}

// A repo whose git identity cannot be resolved in any scope fails the
// git-identity check and blocks readiness — the gap that let a full run
// reach the final keystroke of its squash merge before discovering "***
// Please tell me who you are.", after every credit had already been spent.
func TestDoctorGitIdentityFails(t *testing.T) {
	clearDoctorEnv(t)
	repo := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		if out, err := exec.CommandContext(context.Background(), "git",
			append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q", "-b", "main")
	// Isolate every scope git would otherwise resolve an identity from —
	// this test must not pass or fail depending on whatever global/system
	// config happens to exist on the machine running it.
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, k := range []string{"GIT_AUTHOR_NAME", "GIT_AUTHOR_EMAIL", "GIT_COMMITTER_NAME", "GIT_COMMITTER_EMAIL"} {
		t.Setenv(k, "")
	}

	r := buildDoctorReport(repo, doctorOpts{})
	c := checkByName(r, "git-identity")
	if c.Status != statusFail {
		t.Fatalf("git-identity = %+v, want fail", c)
	}
	if !strings.Contains(c.Detail, "ident") {
		t.Errorf("detail %q should surface git's own identity error", c.Detail)
	}
	if !strings.Contains(c.Remediation, "git") || !strings.Contains(c.Remediation, "config") {
		t.Errorf("remediation %q should name the git config commands to run", c.Remediation)
	}
	if r.Ready {
		t.Error("report is ready with no resolvable git identity")
	}
}

// A repo with a configured local identity reports ok and names it —
// repo-local is one of the three scopes (local/global/system) that all
// count.
func TestDoctorGitIdentityOK(t *testing.T) {
	clearDoctorEnv(t)
	repo := gitRepo(t) // configures user.name "t", user.email "t@e.invalid"
	r := buildDoctorReport(repo, doctorOpts{})
	c := checkByName(r, "git-identity")
	if c.Status != statusOK || !strings.Contains(c.Detail, "t@e.invalid") {
		t.Fatalf("git-identity = %+v, want ok naming the configured identity", c)
	}
}

// writeConfig writes a config.yaml under the repo's .gummi dir so tests can
// set the workspace sandbox default doctor judges.
func writeConfig(t *testing.T, repo, body string) {
	t.Helper()
	dir := filepath.Join(repo, ".gummi")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestDoctorGuardedSilentOnAllowAll: with permissions: allow-all, no
// guarded:* check is emitted at all, even with a claude role present.
func TestDoctorGuardedSilentOnAllowAll(t *testing.T) {
	clearDoctorEnv(t)
	repo := gitRepo(t)
	writeConfig(t, repo, "permissions: allow-all\n")
	r := buildDoctorReport(repo, doctorOpts{})
	for _, c := range r.Checks {
		if strings.HasPrefix(c.Name, "guarded:") {
			t.Errorf("unexpected guarded check emitted under allow-all: %+v", c)
		}
	}
}

// stubBackendBins puts no-op executables for the named backends on PATH.
//
// doctor's backend check asks whether the CLI sessions start on is
// actually reachable, which is exactly right in production and a coupling
// in a test: whether the host running `go test` happens to have copilot or
// claude installed has nothing to do with the check under test. Two tests
// asserting that an ADVISORY finding does not clear readiness failed on any
// machine without a copilot binary, for a reason neither test was about.
func stubBackendBins(t *testing.T, names ...string) {
	t.Helper()
	dir := t.TempDir()
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// config.yaml's agent names opencode, so doctor judges only opencode and
// reports ready despite copilot being absent from PATH.
func TestDoctorJudgesTheConfiguredAgent(t *testing.T) {
	clearDoctorEnv(t)
	repo := gitRepo(t)
	writeConfig(t, repo, "agent:\n  backend: opencode\n")
	fakeAgentOnPath(t, "opencode") // PATH has opencode but not copilot

	r := buildDoctorReport(repo, doctorOpts{})
	if !r.Ready {
		t.Fatalf("expected ready, got not ready: %+v", r.Checks)
	}
	if c := checkByName(r, "backend:opencode"); c.Status != statusOK {
		t.Errorf("backend:opencode = %+v, want ok", c)
	}
	for _, c := range r.Checks {
		if strings.HasPrefix(c.Name, "backend:copilot") || strings.HasPrefix(c.Name, "auth:copilot") {
			t.Errorf("unexpected check for the unused default backend: %q", c.Name)
		}
	}
}

// The default backend is required and still probed.
func TestDoctorDefaultBackendRequired(t *testing.T) {
	clearDoctorEnv(t)
	t.Setenv("GUMMI_AGENT", "claude")
	t.Setenv("GUMMI_CLAUDE_BIN", "gummi-no-such-binary-xyz")

	r := buildDoctorReport(gitRepo(t), doctorOpts{})
	if c := checkByName(r, "backend:claude"); c.Status != statusFail {
		t.Errorf("backend:claude = %+v, want fail", c)
	}
	if r.Ready {
		t.Error("report is ready with a missing default backend binary")
	}
}

// doctorFixture is a real repo + gummi workspace + store + worktree manager,
// the shape buildDoctorReport reads against live.
type doctorFixture struct {
	root  string
	store *state.Store
	wt    *worktree.Manager
}

func newDoctorFixture(t *testing.T) *doctorFixture {
	t.Helper()
	root := t.TempDir()
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) {
		t.Helper()
		if out, err := exec.CommandContext(context.Background(), "git",
			append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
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

	ws, err := state.Init(root, root)
	if err != nil {
		t.Fatal(err)
	}
	store, err := state.OpenStore(ws.DBFile())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	wt, err := worktree.NewManager(context.Background(), root, root)
	if err != nil {
		t.Fatal(err)
	}
	return &doctorFixture{root: root, store: store, wt: wt}
}

func (f *doctorFixture) feature() domain.Feature {
	id, _ := domain.NewFeatureID(1)
	slug, _ := domain.Slugify("drift me")
	now := time.Now()
	feat := domain.Feature{
		ID: id, Num: 1, Kind: domain.KindFeature, Title: "Drift me", Slug: slug,
		Stage: domain.StagePlan, CreatedAt: now, UpdatedAt: now,
	}
	if err := f.store.CreateFeature(context.Background(), &feat); err != nil {
		panic(err)
	}
	return feat
}

// rewindMain rewinds main to an unrelated lineage under the feature's
// worktree, so the recorded fork is no longer an ancestor of main's HEAD.
func (f *doctorFixture) rewindMain() {
	git := func(args ...string) {
		if err := exec.CommandContext(context.Background(), "git",
			append([]string{"-C", f.root}, args...)...).Run(); err != nil {
			panic(err)
		}
	}
	if err := os.WriteFile(filepath.Join(f.root, "rewound.ts"), []byte("rewound\n"), 0o600); err != nil {
		panic(err)
	}
	git("add", ".")
	git("checkout", "-q", "--orphan", "tmp-rewound")
	git("commit", "-q", "-m", "rewound main")
	git("branch", "-M", "tmp-rewound", "main")
}

// --deep defaults off, so the default `gummi doctor` stays cheap and
// offline, and parses through the command that actually runs it.
func TestDoctorDeepFlag(t *testing.T) {
	resetFlags(rootCmd)
	t.Cleanup(func() { resetFlags(rootCmd) })
	cmd, _, err := rootCmd.Find([]string{"doctor"})
	if err != nil {
		t.Fatalf("finding doctor: %v", err)
	}
	if cmdFlags(cmd).Bool("deep") {
		t.Fatal("deep defaults on")
	}
	if err := cmd.Flags().Parse([]string{"--deep"}); err != nil {
		t.Fatal(err)
	}
	if !cmdFlags(cmd).Bool("deep") {
		t.Fatal("--deep did not parse")
	}
}

// headless has no model to reach (the role routes through the env command),
// so its probe is trivially satisfied without constructing anything.
func TestProbeModelHeadless(t *testing.T) {
	clearDoctorEnv(t)
	bi := backendInfoFor("headless")
	if r := probeModel(bi, "qwen", time.Second); r != reachOK {
		t.Fatalf("headless probe = %q, want reachOK", r)
	}
}

// An opencode backend with no binary on PATH is unknown, not fail: the
// backend:<name> check owns "not on PATH". No network is touched.
func TestProbeModelUnknownOnMissingBackend(t *testing.T) {
	clearDoctorEnv(t)
	t.Setenv("PATH", t.TempDir())
	bi := backendInfoFor("opencode")
	if r := probeModel(bi, "m", time.Second); r != reachUnknown {
		t.Fatalf("probe = %q, want reachUnknown (no binary, no network)", r)
	}
}

// A plain second TUI — no GUMMI_MCP_SOCK in its environment — still gets
// told to close the other TUI, named by its holder record; a lock with no
// record (an older gummi) is reported without guessing which host it is.
func TestLockCheckSecondTUI(t *testing.T) {
	t.Setenv("GUMMI_MCP_SOCK", "")
	dir := t.TempDir()
	ws := state.Workspace{Root: dir}

	release, err := state.AcquireLock(ws.LockFile())
	if err != nil {
		t.Fatalf("AcquireLock: %v", err)
	}

	c := lockCheck(ws)
	if c.Status != statusWarn || !strings.Contains(c.Detail, "another gummi board holds it") {
		t.Fatalf("lockCheck = %+v, want the busy warning", c)
	}

	// with the holder's record beside the lock, it is named
	release()
	release, err = state.AcquireInstance(ws, state.InstanceHolder{Host: state.HostTUI, PID: 4242, Hostname: "box"})
	if err != nil {
		t.Fatalf("AcquireInstance: %v", err)
	}
	defer release()
	c = lockCheck(ws)
	if c.Status != statusWarn || !strings.Contains(c.Detail, "another TUI holds it (pid 4242 on box)") {
		t.Fatalf("lockCheck = %+v, want the second-TUI warning naming its pid", c)
	}
	if !strings.Contains(c.Remediation, "close the other TUI") {
		t.Fatalf("lockCheck remediation = %q, want it to name closing the other TUI", c.Remediation)
	}
}

// `gummi web` holds the same lock as the TUI. doctor must say that it is
// the web host that has the board, and where, rather than send the reader
// looking for a TUI that is not running.
func TestLockCheckNamesTheWebHost(t *testing.T) {
	t.Setenv("GUMMI_MCP_SOCK", "")
	ws := state.Workspace{Root: t.TempDir()}
	release, err := state.AcquireInstance(ws, state.InstanceHolder{Host: state.HostWeb, URL: "http://127.0.0.1:4711/", PID: 99, Hostname: "box"})
	if err != nil {
		t.Fatalf("AcquireInstance: %v", err)
	}
	defer release()

	c := lockCheck(ws)
	if c.Status != statusWarn || !strings.Contains(c.Detail, "gummi web serves this board at http://127.0.0.1:4711/ (pid 99 on box)") {
		t.Fatalf("lockCheck = %+v, want the web host named with its URL and pid", c)
	}
	if strings.Contains(c.Detail+c.Remediation, "TUI holds") || !strings.Contains(c.Remediation, "http://127.0.0.1:4711/") {
		t.Fatalf("lockCheck = %+v, want a remediation that points at the web board", c)
	}
}

// gummi web's own Doctor view runs doctor inside the process that holds
// the lock. It used to warn the reader to "stop gummi web before opening
// the TUI" — about the page they were reading. The board's own lock is
// expected, and says so.
func TestLockCheckHeldByThisBoardIsOK(t *testing.T) {
	t.Setenv("GUMMI_MCP_SOCK", "")
	ws := state.Workspace{Root: t.TempDir()}
	release, err := state.AcquireInstance(ws, state.InstanceHolder{Host: state.HostWeb, URL: "http://127.0.0.1:4711/"})
	if err != nil {
		t.Fatalf("AcquireInstance: %v", err)
	}
	defer release()

	c := lockCheck(ws)
	if c.Status != statusOK || !strings.Contains(c.Detail, "held by this board") || !strings.Contains(c.Detail, "http://127.0.0.1:4711/") {
		t.Fatalf("lockCheck = %+v, want ok, held by this board, naming where it serves", c)
	}
	if strings.Contains(c.Remediation, "stop gummi web") {
		t.Fatalf("lockCheck still tells the web board to stop itself: %+v", c)
	}
}

// A claude-backed role spelled the way another CLI spells the model
// (claude-haiku-4.5) is refused by the claude CLI on its first turn. The
// checklist says so without --deep, and names the spelling that works.
func TestDoctorFlagsAClaudeModelIDTheCLIRefuses(t *testing.T) {
	clearDoctorEnv(t)
	t.Setenv("GUMMI_AGENT", "claude")
	root := gitRepo(t)
	if err := os.MkdirAll(filepath.Join(root, ".gummi"), 0o750); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GUMMI_MODEL", "claude-haiku-4.5")
	r := buildDoctorReport(root, doctorOpts{})
	if c := checkByName(r, "reach:claude"); c.Status != statusFail || !strings.Contains(c.Remediation, "claude-haiku-4-5") {
		t.Fatalf("reach = %+v, want a failure naming claude-haiku-4-5", c)
	}
	if r.Ready {
		t.Error("doctor reports ready while the default model id is one the backend refuses")
	}
	t.Setenv("GUMMI_MODEL", "claude-sonnet-5")
	if c := checkByName(buildDoctorReport(root, doctorOpts{}), "reach:claude"); c.Status != statusUnknown {
		t.Errorf("reach = %+v, want the ordinary not-probed line for a well-formed id", c)
	}
}

// The default (non-deep) doctor reports every reach:* as unknown ("not
// probed"), stays ready, and never creates the probe-cache sidecar — the
// offline invariant.
func TestDoctorReachUnknownWhenNotDeep(t *testing.T) {
	clearDoctorEnv(t)
	repo := gitRepo(t)
	fakeAgentOnPath(t, "fakeagent")
	t.Setenv("GUMMI_AGENT", "headless")
	t.Setenv("GUMMI_AGENT_CMD", "fakeagent")
	t.Setenv("GUMMI_ENVELOPE", "500")

	r := buildDoctorReport(repo, doctorOpts{})
	var reach []string
	for _, c := range r.Checks {
		if strings.HasPrefix(c.Name, "reach:") {
			reach = append(reach, c.Name)
		}
	}
	if len(reach) != 1 {
		t.Fatalf("expected one reach check, got %v", reach)
	}
	for _, c := range r.Checks {
		if strings.HasPrefix(c.Name, "reach:") {
			if c.Status != statusUnknown {
				t.Errorf("%s = %s, want unknown (not probed)", c.Name, c.Status)
			}
			if !strings.Contains(c.Detail, "not probed") {
				t.Errorf("%s detail %q should say not probed", c.Name, c.Detail)
			}
		}
	}
	if !r.Ready {
		t.Errorf("default doctor should stay ready with reach unknown: %+v", r.Checks)
	}
	if _, err := os.Stat(filepath.Join(repo, ".gummi", probeCacheFile)); !os.IsNotExist(err) {
		t.Errorf("non-deep doctor must not create the probe cache sidecar (err=%v)", err)
	}
}

// An inconclusive probe (unknown) is never cached, so it is not replayed as
// a hard fail on a later --deep run: a transient timeout, closed stream, or
// auth-blocked interactive backend must report unknown, not fail. The sidecar
// is left without the key (or uncreated) so the next deep run re-probes.
func TestProbeUnknownNotCachedAsFail(t *testing.T) {
	clearDoctorEnv(t)
	fakeAgentOnPath(t, "opencode")
	repo := gitRepo(t)
	r := buildDoctorReport(repo, doctorOpts{Deep: true, Probe: func(bi backendInfo, model string, timeout time.Duration) probeResult {
		return reachUnknown
	}})
	for _, c := range r.Checks {
		if strings.HasPrefix(c.Name, "reach:") && c.Status != statusUnknown {
			t.Errorf("%s = %s, want unknown (an inconclusive probe is never fail)", c.Name, c.Status)
		}
	}
	if !r.Ready {
		t.Errorf("unknown reach checks must not flip Ready: %+v", r.Checks)
	}
	// The inconclusive result must not be persisted: a corrupt or absent
	// sidecar degrades to a live probe, and a stale ok:false would be
	// replayed as a fail. Here the sidecar must be absent (or lack the key).
	if raw, err := os.ReadFile(filepath.Join(repo, ".gummi", probeCacheFile)); err == nil {
		m := map[string]probeCacheEntry{}
		if uerr := json.Unmarshal(raw, &m); uerr != nil {
			t.Fatalf("sidecar unreadable: %v", uerr)
		}
		for k, e := range m {
			if !e.OK {
				t.Errorf("inconclusive probe persisted as ok:false for %q; would replay as a fail", k)
			}
		}
	}
}

// TestDoctorNestedReady: a correctly configured nested layout — .gummi at
// ws, the git repo at ws/git/lxd — reports ready and names both roots.
func TestDoctorNestedReady(t *testing.T) {
	clearDoctorEnv(t)
	ws := t.TempDir()
	repo := filepath.Join(ws, "git", "lxd")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) {
		t.Helper()
		if out, err := exec.CommandContext(context.Background(), "git",
			append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q", "-b", "main")
	git("config", "user.name", "t")
	git("config", "user.email", "t@e.invalid")
	writeConfig(t, ws, "repo: git/lxd\n")
	fakeAgentOnPath(t, "fakeagent")
	t.Setenv("GUMMI_AGENT", "headless")
	t.Setenv("GUMMI_AGENT_CMD", "fakeagent --serve")
	t.Setenv("GUMMI_ENVELOPE", "500")

	r := buildDoctorReport(ws, doctorOpts{})
	if !r.Ready {
		t.Fatalf("nested layout not ready: %+v", r.Checks)
	}
	c := checkByName(r, "repo")
	if c.Status != statusOK || !strings.Contains(c.Detail, repo) || !strings.Contains(c.Detail, ws) {
		t.Errorf("repo check = %+v, want ok naming repo %s and workspace %s", c, repo, ws)
	}
	if c := checkByName(r, "workspace"); c.Status != statusOK {
		t.Errorf("workspace check = %+v, want ok", c)
	}
}

// TestDoctorNestedRepoNotToplevel: a repo: key pointing at a directory with
// no .git is a clear fail naming the offending root, not a downstream error.
func TestDoctorNestedRepoNotToplevel(t *testing.T) {
	clearDoctorEnv(t)
	ws := t.TempDir()
	writeConfig(t, ws, "repo: git/lxd\n") // no .git under it
	fakeAgentOnPath(t, "fakeagent")
	t.Setenv("GUMMI_AGENT", "headless")
	t.Setenv("GUMMI_AGENT_CMD", "fakeagent --serve")
	t.Setenv("GUMMI_ENVELOPE", "500")

	r := buildDoctorReport(ws, doctorOpts{})
	c := checkByName(r, "repo")
	if c.Status != statusFail || !strings.Contains(c.Detail, "not the root of a git repository") {
		t.Errorf("repo check = %+v, want fail for a repo without .git", c)
	}
}

// TestDoctorNestedRepoEscapesWorkspace: a repo: key that escapes the
// workspace is a clear fail at resolve time.
func TestDoctorNestedRepoEscapesWorkspace(t *testing.T) {
	clearDoctorEnv(t)
	ws := t.TempDir()
	writeConfig(t, ws, "repo: ../outside\n")
	fakeAgentOnPath(t, "fakeagent")
	t.Setenv("GUMMI_AGENT", "headless")
	t.Setenv("GUMMI_AGENT_CMD", "fakeagent --serve")
	t.Setenv("GUMMI_ENVELOPE", "500")

	r := buildDoctorReport(ws, doctorOpts{})
	c := checkByName(r, "repo")
	if c.Status != statusFail || !strings.Contains(c.Remediation, "repo:") {
		t.Errorf("repo check = %+v, want a fail with repo: remediation for an escaping root", c)
	}
}

func TestDoctorEnvSection(t *testing.T) {
	clearDoctorEnv(t)
	repo := gitRepo(t)
	writeConfig(t, repo, `env:
  present-tool:
    probe: "true"
    describe: a tool that is present
  absent-tool:
    probe: "false"
    describe: a tool that is absent
`)
	// Put a fake headless agent on PATH without stripping /bin/sh.
	agentDir := t.TempDir()
	p := filepath.Join(agentDir, "fakeagent")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", agentDir+":"+os.Getenv("PATH"))
	t.Setenv("GUMMI_AGENT", "headless")
	t.Setenv("GUMMI_AGENT_CMD", "fakeagent --serve")
	t.Setenv("GUMMI_ENVELOPE", "500")

	r := buildDoctorReport(repo, doctorOpts{})
	if !r.Ready {
		t.Fatalf("env section must not flip readiness: %+v", r.Checks)
	}

	present := checkByName(r, "env:present-tool")
	if present.Status != statusOK {
		t.Errorf("present env check = %+v, want ok", present)
	}
	if !strings.Contains(present.Detail, "a tool that is present") || !strings.Contains(present.Detail, "PRESENT") {
		t.Errorf("present env detail = %q, want describe and PRESENT", present.Detail)
	}

	absent := checkByName(r, "env:absent-tool")
	if absent.Status != statusWarn {
		t.Errorf("absent env check = %+v, want warn", absent)
	}
	if !strings.Contains(absent.Detail, "a tool that is absent") || !strings.Contains(absent.Detail, "ABSENT") {
		t.Errorf("absent env detail = %q, want describe and ABSENT", absent.Detail)
	}
}

// An empty .gummi/gummi.db is a decoy: gummi's store is at
// .gummi/state/gummi.db, and sqlite3 creates the shorter path for anyone
// who types it. doctor must name both paths, so the reader learns which
// one holds the data rather than concluding the data is missing.
func TestDoctorFlagsDecoyDatabase(t *testing.T) {
	clearDoctorEnv(t)
	// a workspace that is otherwise ready, so the readiness assertion at
	// the end is about the decoy file and nothing else
	t.Setenv("GUMMI_AGENT", "headless")
	t.Setenv("GUMMI_AGENT_CMD", "fakeagent --serve")
	t.Setenv("GUMMI_ENVELOPE", "500")
	stubBackendBins(t, "fakeagent")
	repo := gitRepo(t)
	if r := buildDoctorReport(repo, doctorOpts{}); checkByName(r, "decoy-db").Status != statusOK {
		t.Fatalf("decoy-db = %+v on a clean workspace, want ok", checkByName(r, "decoy-db"))
	}

	decoy := filepath.Join(repo, ".gummi", "gummi.db")
	if err := os.MkdirAll(filepath.Dir(decoy), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(decoy, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	c := checkByName(buildDoctorReport(repo, doctorOpts{}), "decoy-db")
	if c.Status != statusWarn {
		t.Fatalf("decoy-db = %+v, want warn", c)
	}
	if !strings.Contains(c.Detail, filepath.Join(".gummi", "state", "gummi.db")) {
		t.Errorf("detail %q must point at the real store", c.Detail)
	}
	if !strings.Contains(c.Remediation, "sqlite3") {
		t.Errorf("remediation %q should say what created the file", c.Remediation)
	}
	// advisory only: a stray file must not block readiness
	if !buildDoctorReport(repo, doctorOpts{}).Ready {
		t.Error("a decoy database blocked readiness; it is advisory")
	}
}

// doctor reads the skill pack back without making it, reads a configured
// curator back, and names each routed backend whose sessions run without
// the pack (DESIGN §23.2) — advisory until there is a pack to miss.
func TestDoctorSkillPackSection(t *testing.T) {
	clearDoctorEnv(t)
	repo := gitRepo(t)
	fakeAgentOnPath(t, "fakeagent")
	t.Setenv("GUMMI_AGENT", "headless")
	t.Setenv("GUMMI_AGENT_CMD", "fakeagent --serve")
	pack := skillpack.New(filepath.Join(repo, ".gummi"), filepath.Join(repo, ".gummi", "state"))

	r := buildDoctorReport(repo, doctorOpts{})
	if c := checkByName(r, "skills:pack"); c.Status != statusOK || !strings.Contains(c.Detail, "no skill pack yet") {
		t.Errorf("skills:pack = %+v", c)
	}
	if pack.Exists() {
		t.Fatal("doctor made the skill pack")
	}
	if c := checkByName(r, "skills:curator"); c.Status != statusOK || !strings.Contains(c.Detail, "no curator configured") {
		t.Errorf("skills:curator = %+v", c)
	}
	if c := checkByName(r, "skills:headless"); c.Status != statusOK || !strings.Contains(c.Detail, "run without it") {
		t.Errorf("with no pack, skills:headless = %+v, want an ok line", c)
	}

	// A published skill and a curator: the gap is now worth a warning.
	ctx := context.Background()
	if l, err := pack.Write(ctx, skillpack.Draft{
		Name: "make-test", Description: "Use when running this repository's tests.", Body: "Run `make test`.",
	}, nil, "write make-test"); err != nil || !l.OK() {
		t.Fatalf("writing a skill: %v %s", err, l.String())
	}
	cfg := "curator:\n  backend: headless\n  model: qwen\n  budget: 50\n  monthly: 500\n  schedule: \"@weekly\"\n"
	if err := os.WriteFile(filepath.Join(repo, ".gummi", "config.yaml"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	r = buildDoctorReport(repo, doctorOpts{})
	if c := checkByName(r, "skills:pack"); c.Status != statusOK || !strings.Contains(c.Detail, "1 skill published at "+pack.Published(ctx)[:12]) {
		t.Errorf("skills:pack = %+v", c)
	}
	want := "curator on headless (qwen), 50 credits per run, 500 credits a month, schedule @weekly"
	if c := checkByName(r, "skills:curator"); c.Status != statusOK || c.Detail != want {
		t.Errorf("skills:curator = %+v, want %q", c, want)
	}
	c := checkByName(r, "skills:headless")
	if c.Status != statusWarn || !strings.Contains(c.Detail, "headless is not one of the backends gummi delivers the skill pack to, so its sessions run without it") ||
		c.Remediation == "" {
		t.Errorf("skills:headless = %+v, want a warning naming who routes there", c)
	}
	if !r.Ready {
		t.Errorf("the skill section blocked readiness: %+v", r.Checks)
	}

	// A curator on a backend that cannot reach gummi's tools cannot curate.
	defer agent.RegisterCapabilities("toolless", agent.Capabilities{})()
	if c := curatorCheck(&config.Curator{Backend: "toolless", Budget: 10}); c.Status != statusWarn || !strings.Contains(c.Detail, "cannot curate") {
		t.Errorf("a tool-less curator = %+v", c)
	}
	if c := curatorCheck(&config.Curator{Backend: "claude", Budget: 10, Schedule: "not a schedule"}); c.Status != statusWarn || !strings.Contains(c.Detail, "schedule does not compile") {
		t.Errorf("a bad schedule = %+v", c)
	}
}

// probeCacheCalls runs the deep reach check against a cache entry recorded
// at, and counts the live probes it made.
func probeCacheCalls(t *testing.T, recorded time.Time, now time.Time) (doctorCheck, int) {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".gummi"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := recordProbe(filepath.Join(dir, ".gummi", probeCacheFile), probeCacheKey("opencode", "m"), true, recorded); err != nil {
		t.Fatal(err)
	}
	calls := 0
	probe := func(bi backendInfo, model string, timeout time.Duration) probeResult {
		calls++
		return reachFail
	}
	c := reachCheck(state.Workspace{Root: dir}, backendInfo{name: "opencode"}, "m", doctorOpts{Deep: true, Probe: probe}, now)
	return c, calls
}

func TestProbeCacheFreshHit(t *testing.T) {
	now := time.Now()
	c, calls := probeCacheCalls(t, now, now)
	if calls != 0 {
		t.Fatalf("fresh cache hit should skip the live probe, got %d calls", calls)
	}
	if c.Status != statusOK {
		t.Fatalf("reach = %+v, want ok from cache", c)
	}
}

func TestProbeCacheExpired(t *testing.T) {
	now := time.Now()
	c, calls := probeCacheCalls(t, now.Add(-probeCacheTTL-time.Minute), now)
	if calls != 1 {
		t.Fatalf("expired cache should trigger a live probe, got %d calls", calls)
	}
	if c.Status != statusFail {
		t.Fatalf("reach = %+v, want fail", c)
	}
}

func TestDoctorSandboxFail(t *testing.T) {
	clearDoctorEnv(t)
	unreg := agent.RegisterCapabilities("uncovered", agent.Capabilities{})
	defer unreg()
	c := checkByName(doctorReport{Checks: sandboxChecks(config.Config{Sandbox: "enforce"}, "uncovered")}, "sandbox")
	if c.Status != statusFail || !strings.Contains(c.Detail, "uncovered") {
		t.Fatalf("sandbox = %+v, want a fail naming uncovered", c)
	}
}

func TestGuardedChecks(t *testing.T) {
	guarded := config.Config{Permissions: "guarded"}
	if c := guardedChecks(guarded, "claude"); len(c) != 1 || c[0].Status != statusFail {
		t.Errorf("guarded on claude = %+v, want a fail", c)
	}
	if c := guardedChecks(guarded, "copilot"); len(c) != 1 || c[0].Status != statusOK {
		t.Errorf("guarded on copilot = %+v, want ok", c)
	}
	if c := guardedChecks(guarded, "headless"); len(c) != 1 || c[0].Status != statusOK {
		t.Errorf("guarded on headless = %+v, want ok (not in the matrix)", c)
	}
	if c := guardedChecks(config.Config{}, "claude"); c != nil {
		t.Errorf("allow-all = %+v, want no check", c)
	}
}
