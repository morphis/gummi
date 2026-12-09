package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadMissingIsDefault(t *testing.T) {
	c, err := Load(filepath.Join(t.TempDir(), "nope.yaml"))
	if err != nil {
		t.Fatalf("missing config should be default, not error: %v", err)
	}
	if !c.TriageOn() {
		t.Error("missing config should default to triage on")
	}
}

// TestAStalePermissionsKeyIsIgnored: permissions: guarded is gone; existing
// configs carrying any permissions: value still load cleanly.
func TestAStalePermissionsKeyIsIgnored(t *testing.T) {
	for _, val := range []string{"guarded", "allow-all", "yolo"} {
		dir := t.TempDir()
		p := filepath.Join(dir, "config.yaml")
		if err := os.WriteFile(p, []byte("permissions: "+val+"\ntriage: off\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		c, err := Load(p)
		if err != nil {
			t.Fatalf("permissions: %s must not fail the load: %v", val, err)
		}
		if c.Triage != "off" {
			t.Errorf("triage = %q, want off: the other keys still load", c.Triage)
		}
	}
}

func TestTemplateParses(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(p, []byte(Template), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(p); err != nil {
		t.Fatalf("template does not parse: %v", err)
	}
}

// TestAStaleSandboxKeyIsIgnored: a config.yaml written while gummi still
// had a sandbox mode loads, and the key is simply unread.
func TestAStaleSandboxKeyIsIgnored(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(p, []byte("triage: off\nsandbox: enforce\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(p)
	if err != nil {
		t.Fatalf("a stale sandbox key must not fail the load: %v", err)
	}
	if c.Triage != "off" {
		t.Errorf("triage = %q, want off: the other keys still load", c.Triage)
	}
}

func TestLoadIgnoresRetiredRepoKeys(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.yaml")
	old := "repo: git/lxd\nrepos:\n  lxd: git/lxd\ndiscover: [\"*\"]\n"
	if err := os.WriteFile(p, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(p); err != nil {
		t.Fatalf("a config with the retired repo keys does not load: %v", err)
	}
}

// TestLoadIgnoresTheRetiredEnvKey: `env:` probes are gone. An old config
// that still carries it loads, even with entries the old validation refused.
func TestLoadIgnoresTheRetiredEnvKey(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.yaml")
	content := "env:\n  docker:\n    probe: \"\"\n    describe: local Docker daemon\ntriage: off\n"
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(p)
	if err != nil {
		t.Fatalf("a config with the retired env key did not load: %v", err)
	}
	if c.Triage != "off" {
		t.Errorf("triage = %q, want off: the other keys still load", c.Triage)
	}
}

func TestUserConfigPath(t *testing.T) {
	t.Run("XDG_CONFIG_HOME", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", dir)
		got, err := UserConfigPath()
		if err != nil {
			t.Fatal(err)
		}
		if want := filepath.Join(dir, "gummi", "config.yaml"); got != want {
			t.Errorf("path = %q, want %q", got, want)
		}
	})
	t.Run("home fallback", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", "")
		t.Setenv("HOME", dir)
		got, err := UserConfigPath()
		if err != nil {
			t.Fatal(err)
		}
		if want := filepath.Join(dir, ".config", "gummi", "config.yaml"); got != want {
			t.Errorf("path = %q, want %q", got, want)
		}
	})
}

func TestLoadRejectsRelativeInstructionPath(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(p, []byte("instructions:\n  - ./tips.md\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Load(p)
	if err == nil || !strings.Contains(err.Error(), p) || !strings.Contains(err.Error(), "not an absolute path") {
		t.Fatalf("expected absolute-path error naming file, got: %v", err)
	}
}

// The retired skills.forward key is refused by name, never ignored: a
// config that forwarded skills must not load and quietly lose them —
// whatever shape the value has. A bare `skills:` carries nothing to lose.
func TestLoadRejectsRemovedSkillsKey(t *testing.T) {
	for _, body := range []string{
		"skills:\n  forward:\n    - container-env\n",
		"skills: [container-env]\n",
		"skills: {}\n",
	} {
		p := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := Load(p)
		if err == nil || !strings.Contains(err.Error(), p) || !strings.Contains(err.Error(), "skills: this key was removed") {
			t.Errorf("%q: expected removed-key error naming file, got: %v", body, err)
		}
	}
	p := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(p, []byte("skills:\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(p); err != nil {
		t.Errorf("an empty skills key should load: %v", err)
	}
}

func TestLoadLayeredScalarPrecedence(t *testing.T) {
	dir := t.TempDir()
	userPath := filepath.Join(dir, "user.yaml")
	wsPath := filepath.Join(dir, "ws.yaml")
	if err := os.WriteFile(userPath, []byte("triage: off\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wsPath, []byte("triage: on\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	merged, sources, err := LoadLayered(userPath, wsPath)
	if err != nil {
		t.Fatal(err)
	}
	if merged.Triage != "on" {
		t.Errorf("triage = %q, want on", merged.Triage)
	}
	if sources["triage"] != wsPath {
		t.Errorf("triage source = %q, want %q", sources["triage"], wsPath)
	}
}

func TestLoadLayeredUserScalarUsedWhenWorkspaceUnset(t *testing.T) {
	dir := t.TempDir()
	userPath := filepath.Join(dir, "user.yaml")
	wsPath := filepath.Join(dir, "ws.yaml")
	if err := os.WriteFile(userPath, []byte("triage: off\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wsPath, []byte("instructions: [/x.md]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	merged, sources, err := LoadLayered(userPath, wsPath)
	if err != nil {
		t.Fatal(err)
	}
	if merged.Triage != "off" || sources["triage"] != userPath {
		t.Errorf("triage = %q source %q, want off from %q", merged.Triage, sources["triage"], userPath)
	}
	if sources["instructions"] != wsPath {
		t.Errorf("instructions source = %q, want %q", sources["instructions"], wsPath)
	}
}

func TestLoadLayeredDefaults(t *testing.T) {
	dir := t.TempDir()
	wsPath := filepath.Join(dir, "ws.yaml")
	if err := os.WriteFile(wsPath, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, sources, err := LoadLayered(filepath.Join(dir, "missing.yaml"), wsPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"triage", "instructions"} {
		if sources[key] != "default" {
			t.Errorf("%s source = %q, want default", key, sources[key])
		}
	}
}

// TestLoadIgnoresTheRetiredChecksKey: `checks:` fed a workflow session's
// verify stage, which is gone. An old config that still carries it loads,
// even with entries the old validation refused.
func TestLoadIgnoresTheRetiredChecksKey(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.yaml")
	content := "checks:\n  default:\n    - name: build\n      cmd: \"\"\n      timeout: soon\ntriage: \"off\"\n"
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(p)
	if err != nil {
		t.Fatalf("a config with the retired checks key did not load: %v", err)
	}
	if c.Triage != "off" {
		t.Errorf("the rest of the config was not read: triage = %q", c.Triage)
	}
}

func TestLoadLayeredInstructionsConcat(t *testing.T) {
	dir := t.TempDir()
	userPath := filepath.Join(dir, "user.yaml")
	wsPath := filepath.Join(dir, "ws.yaml")
	if err := os.WriteFile(userPath, []byte("instructions:\n  - /u/a.md\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wsPath, []byte("instructions:\n  - /w/b.md\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	merged, sources, err := LoadLayered(userPath, wsPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(merged.Instructions) != 2 || merged.Instructions[0] != "/u/a.md" || merged.Instructions[1] != "/w/b.md" {
		t.Errorf("instructions = %v, want [/u/a.md /w/b.md]", merged.Instructions)
	}
	if sources["instructions"] != userPath+","+wsPath {
		t.Errorf("instructions source = %q, want %s,%s", sources["instructions"], userPath, wsPath)
	}
}

func TestLoadHooks(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.yaml")
	content := `hooks:
  - run: ~/bin/gummi-hook
  - run: page-oncall.sh
    events: [gate.waiting, budget.exhausted]
`
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Hooks) != 2 {
		t.Fatalf("got %d hooks, want 2", len(c.Hooks))
	}
	if c.Hooks[0].Run != "~/bin/gummi-hook" || len(c.Hooks[0].Events) != 0 {
		t.Errorf("hook 0 = %+v, want the catch-all", c.Hooks[0])
	}
	if c.Hooks[1].Run != "page-oncall.sh" ||
		len(c.Hooks[1].Events) != 2 || c.Hooks[1].Events[0] != "gate.waiting" || c.Hooks[1].Events[1] != "budget.exhausted" {
		t.Errorf("hook 1 = %+v", c.Hooks[1])
	}
}

func TestLoadHooksRejectsEmptyRun(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(p, []byte("hooks:\n  - events: [gate.waiting]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Load(p)
	if err == nil || !strings.Contains(err.Error(), p) || !strings.Contains(err.Error(), "entry 0 has an empty run") {
		t.Fatalf("expected empty-run error naming file, got: %v", err)
	}
}

func TestLoadHooksRejectsUnknownEvent(t *testing.T) {
	for _, ev := range []string{"session", "gate-waiting", "Session.Created", "stage.exit"} {
		dir := t.TempDir()
		p := filepath.Join(dir, "config.yaml")
		body := fmt.Sprintf("hooks:\n  - run: x.sh\n    events: [%q]\n", ev)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := Load(p)
		if err == nil || !strings.Contains(err.Error(), p) || !strings.Contains(err.Error(), "unknown event") {
			t.Fatalf("event %q: expected unknown-event error naming file, got: %v", ev, err)
		}
	}
}

func TestLoadLayeredHooksConcat(t *testing.T) {
	dir := t.TempDir()
	userPath := filepath.Join(dir, "user.yaml")
	wsPath := filepath.Join(dir, "ws.yaml")
	if err := os.WriteFile(userPath, []byte("hooks:\n  - run: personal.sh\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wsPath, []byte("hooks:\n  - run: pipeline.sh\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	merged, sources, err := LoadLayered(userPath, wsPath)
	if err != nil {
		t.Fatal(err)
	}
	// both layers run, user first: a personal pager beside the
	// workspace's own pipeline is two hooks, not a conflict
	if len(merged.Hooks) != 2 || merged.Hooks[0].Run != "personal.sh" || merged.Hooks[1].Run != "pipeline.sh" {
		t.Errorf("hooks = %+v, want personal then pipeline", merged.Hooks)
	}
	if sources["hooks"] != userPath+","+wsPath {
		t.Errorf("hooks source = %q, want %s,%s", sources["hooks"], userPath, wsPath)
	}
}

// TestAStaleAutopilotLanesKeyIsIgnored: a config.yaml written before the
// autopilot_lanes key was removed still loads, and the key is simply unread.
func TestAStaleAutopilotLanesKeyIsIgnored(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(p, []byte("triage: off\nautopilot_lanes: 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(p)
	if err != nil {
		t.Fatalf("a stale autopilot_lanes key must not fail the load: %v", err)
	}
	if c.Triage != "off" {
		t.Errorf("triage = %q, want off: the other keys still load", c.Triage)
	}
}

func TestSetNameKeepsTheRestOfTheFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".gummi", "config.yaml")
	if err := SetName(path, "  east  "); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil || c.Name != "east" {
		t.Fatalf("Load = %+v, %v", c, err)
	}
	raw, _ := os.ReadFile(path)
	raw = append([]byte("# keep me\n"), raw...)
	raw = append(raw, []byte("triage: off # and me\n")...)
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := SetName(path, "west"); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(path)
	for _, want := range []string{"# keep me", "triage: off # and me", "name: west"} {
		if !strings.Contains(string(got), want) {
			t.Errorf("config lost %q:\n%s", want, got)
		}
	}
	if err := SetName(path, ""); err != nil {
		t.Fatal(err)
	}
	if c, _ := Load(path); c.Name != "" || c.Triage != "off" {
		t.Errorf("after clearing: %+v", c)
	}
	if err := SetName(path, "two\nlines"); err == nil {
		t.Error("a name with a newline was accepted")
	}
}

func TestNameIsWorkspaceOnly(t *testing.T) {
	dir := t.TempDir()
	user, ws := filepath.Join(dir, "u.yaml"), filepath.Join(dir, "w.yaml")
	if err := os.WriteFile(user, []byte("name: x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadLayered(user, ws); err == nil {
		t.Fatal("a name in the user config was accepted")
	}
}

// TestTriageIsOnUnlessOff: triage reads a session's first request unless
// a config says off, the workspace's word over the user's, and a value
// that is neither is refused.
func TestTriageIsOnUnlessOff(t *testing.T) {
	dir := t.TempDir()
	userPath := filepath.Join(dir, "user.yaml")
	wsPath := filepath.Join(dir, "ws.yaml")
	if err := os.WriteFile(userPath, []byte("triage: off\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	merged, sources, err := LoadLayered(userPath, filepath.Join(dir, "absent.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if merged.TriageOn() || sources["triage"] != userPath {
		t.Errorf("triage on %v from %q, want off from %q", merged.TriageOn(), sources["triage"], userPath)
	}
	if err := os.WriteFile(wsPath, []byte("triage: on\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if merged, _, _ = LoadLayered(userPath, wsPath); !merged.TriageOn() {
		t.Error("the workspace's triage: on did not win over the user's off")
	}
	if !(Config{}).TriageOn() {
		t.Error("triage is off by default")
	}
	if err := os.WriteFile(wsPath, []byte("triage: sometimes\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(wsPath); err == nil || !strings.Contains(err.Error(), "triage must be") {
		t.Errorf("Load(triage: sometimes) = %v", err)
	}
}

func TestCodexSandbox(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	if got := (Config{}).CodexSandbox(); got != CodexSandboxWorkspaceWrite {
		t.Errorf("default = %q, want workspace-write", got)
	}

	full := write("full.yaml", "codex:\n  sandbox: danger-full-access\n")
	c, err := Load(full)
	if err != nil {
		t.Fatal(err)
	}
	if got := c.CodexSandbox(); got != CodexSandboxDangerFullAccess {
		t.Errorf("sandbox = %q, want danger-full-access", got)
	}

	if _, err := Load(write("bad.yaml", "codex:\n  sandbox: read-only\n")); err == nil ||
		!strings.Contains(err.Error(), "codex.sandbox") {
		t.Errorf("read-only: err = %v, want a codex.sandbox error", err)
	}

	// The workspace wins over the user config; an unset workspace leaves the user's.
	ws := write("ws.yaml", "codex:\n  sandbox: workspace-write\n")
	empty := write("empty.yaml", "triage: on\n")
	merged, sources, err := LoadLayered(full, ws)
	if err != nil {
		t.Fatal(err)
	}
	if merged.CodexSandbox() != CodexSandboxWorkspaceWrite || sources["codex.sandbox"] != ws {
		t.Errorf("ws over user: %q from %q", merged.CodexSandbox(), sources["codex.sandbox"])
	}
	merged, sources, err = LoadLayered(full, empty)
	if err != nil {
		t.Fatal(err)
	}
	if merged.CodexSandbox() != CodexSandboxDangerFullAccess || sources["codex.sandbox"] != full {
		t.Errorf("user only: %q from %q", merged.CodexSandbox(), sources["codex.sandbox"])
	}
}
