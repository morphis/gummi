package agentcli

import (
	"os"
	"path/filepath"
	"testing"
)

// writeFakeBin drops an executable file named name into dir so
// exec.LookPath can find it without needing the real CLI installed in
// this environment, and returns its full path.
func writeFakeBin(t *testing.T, dir, name string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestDetectRespectsPathAndBinOverrides proves detection uses a fake
// PATH (never the real host's) and honors a *_BIN override even when
// that override points outside PATH entirely.
func TestDetectRespectsPathAndBinOverrides(t *testing.T) {
	fakePath := t.TempDir()
	writeFakeBin(t, fakePath, "claude")
	elsewhere := t.TempDir()
	opencodeOverride := writeFakeBin(t, elsewhere, "my-opencode")

	t.Setenv("PATH", fakePath)
	t.Setenv("GUMMI_OPENCODE_BIN", opencodeOverride)
	t.Setenv("GUMMI_CLAUDE_BIN", "")

	got := map[string]AgentCLI{}
	for _, a := range Detect() {
		got[a.Name] = a
	}
	if !got["claude"].Installed || got["claude"].Path != filepath.Join(fakePath, "claude") {
		t.Errorf("claude detection = %+v, want installed at %s", got["claude"], filepath.Join(fakePath, "claude"))
	}
	if !got["opencode"].Installed || got["opencode"].Path != opencodeOverride {
		t.Errorf("opencode detection = %+v, want installed via GUMMI_OPENCODE_BIN at %s", got["opencode"], opencodeOverride)
	}
	for _, name := range []string{"copilot"} {
		if got[name].Installed || got[name].Path != "" {
			t.Errorf("%s should not be detected (not on the fake PATH, no override): %+v", name, got[name])
		}
	}
}

// TestDetectKnownSet pins the known set's names, independent of what
// happens to be installed — a regression here silently drops a backend
// from the picker.
func TestDetectKnownSet(t *testing.T) {
	want := map[string]bool{"copilot": true, "claude": true, "opencode": true, "antigravity": true, "codex": true}
	agents := Known()
	if len(agents) != len(want) {
		t.Fatalf("Known has %d entries, want %d", len(agents), len(want))
	}
	for _, a := range agents {
		if !want[a.Name] {
			t.Errorf("unexpected agent CLI %q", a.Name)
		}
		delete(want, a.Name)
	}
	if len(want) != 0 {
		t.Errorf("missing agent CLIs: %v", want)
	}
	// headless is a real engine backend (capsBase, defaultAttachCommand)
	// but not an installable CLI — it must never appear here.
	for _, a := range agents {
		if a.Name == "headless" {
			t.Error("headless should not be a picker candidate")
		}
	}
}

// TestBinaryUnknownName proves an unrecognized name (a stale or
// hand-typo'd config `agent:` value) is reported as not-ok rather than
// silently resolving to some default binary.
func TestBinaryUnknownName(t *testing.T) {
	if _, ok := Binary("not-a-real-backend"); ok {
		t.Error("unknown name should not resolve")
	}
	t.Setenv("GUMMI_CLAUDE_BIN", "")
	if bin, ok := Binary("claude"); !ok || bin != "claude" {
		t.Errorf("Binary(claude) = (%q, %v), want (claude, true)", bin, ok)
	}
	t.Setenv("GUMMI_CLAUDE_BIN", "/opt/claude/bin/claude")
	if bin, ok := Binary("claude"); !ok || bin != "/opt/claude/bin/claude" {
		t.Errorf("Binary(claude) with override = (%q, %v), want override honored", bin, ok)
	}
}
