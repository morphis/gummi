package agent

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

func buildConfig(t *testing.T, extra []string) map[string]any {
	t.Helper()
	return buildConfigPerm(t, extra, PermissionAllowAll)
}

func buildConfigPerm(t *testing.T, extra []string, permission Permission) map[string]any {
	t.Helper()
	raw, err := buildOpencodeConfig("/tmp/wt", "/tmp/mcp/FD-011.sock", "FD-011", "/opt/gummi", extra, false, nil, permission)
	if err != nil {
		t.Fatalf("buildOpencodeConfig: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("output not valid JSON: %v\n%s", err, raw)
	}
	return m
}

func TestBuildOpencodeConfig(t *testing.T) {
	m := buildConfig(t, nil)
	perm, ok := m["permission"].(map[string]any)
	if !ok {
		t.Fatalf("permission block missing or wrong type: %v", m["permission"])
	}
	for _, key := range []string{"edit", "write"} {
		b := perm[key].(map[string]any)
		if got := b["/tmp/wt/**"]; got != "allow" {
			t.Errorf("%s[/tmp/wt/**] = %v, want allow", key, got)
		}
		if got := b["*"]; got != "deny" {
			t.Errorf("%s[*] = %v, want deny", key, got)
		}
	}
	if perm["external_directory"] != "deny" {
		t.Errorf("external_directory = %v, want deny", perm["external_directory"])
	}
	if _, present := perm["read"]; present {
		t.Errorf("read block present without extraReadAllows: %v", perm["read"])
	}
	// The catch-all rules everything the cage does not name: allow-all
	// auto-approves it (what `--auto` did), so no call is ever held.
	if perm["*"] != "allow" {
		t.Errorf("permission[*] = %v, want allow in allow-all mode", perm["*"])
	}

	mcp, ok := m["mcp"].(map[string]any)
	if !ok {
		t.Fatalf("mcp block missing: %v", m["mcp"])
	}
	gummi := mcp["gummi"].(map[string]any)
	if gummi["type"] != "local" {
		t.Errorf("mcp.gummi.type = %v, want local", gummi["type"])
	}
	if !reflect.DeepEqual(gummi["command"], []any{"/opt/gummi", "__mcp", "--session", "FD-011"}) {
		t.Errorf("mcp.gummi.command = %v, want [/opt/gummi __mcp --feature FD-011]", gummi["command"])
	}
	env := gummi["environment"].(map[string]any)
	if env["GUMMI_MCP_SOCK"] != "/tmp/mcp/FD-011.sock" {
		t.Errorf("mcp.gummi.environment.GUMMI_MCP_SOCK = %v, want /tmp/mcp/FD-011.sock", env["GUMMI_MCP_SOCK"])
	}
	// a call to gummi may be a question waiting on a person: opencode's
	// own bound on an MCP request (a minute) must not apply to it
	if got, _ := gummi["timeout"].(float64); got < float64((24 * time.Hour).Milliseconds()) {
		t.Errorf("mcp.gummi.timeout = %v ms, want at least a day", gummi["timeout"])
	}
}

func TestBuildOpencodeConfigNoMCP(t *testing.T) {
	// an empty feature id or mcp sock must omit the whole mcp block, so a
	// transient session never spawns a __mcp child with empty flags.
	for name, args := range map[string][2]string{
		"no feature": {"", "/tmp/mcp/FD-011.sock"},
		"no sock":    {"FD-011", ""},
	} {
		t.Run(name, func(t *testing.T) {
			raw, err := buildOpencodeConfig("/tmp/wt", args[1], args[0], "/opt/gummi", nil, false, nil, PermissionAllowAll)
			if err != nil {
				t.Fatal(err)
			}
			var m map[string]any
			if err := json.Unmarshal(raw, &m); err != nil {
				t.Fatal(err)
			}
			if _, present := m["mcp"]; present {
				t.Errorf("mcp block present for featureID=%q sock=%q", args[0], args[1])
			}
			if _, present := m["permission"]; !present {
				t.Errorf("permission block missing")
			}
		})
	}
}

func TestBuildOpencodeConfigExtraReads(t *testing.T) {
	extra := []string{"/ws/.gummi/specs/FD-011-artifact.md"}
	m := buildConfig(t, extra)
	perm := m["permission"].(map[string]any)
	if perm["external_directory"] != "allow" {
		t.Errorf("external_directory = %v, want allow with extraReadAllows", perm["external_directory"])
	}
	for _, key := range []string{"edit", "write"} {
		b := perm[key].(map[string]any)
		if b["/tmp/wt/**"] != "allow" {
			t.Errorf("%s[/tmp/wt/**] changed with extraReadAllows = %v", key, b["/tmp/wt/**"])
		}
		if b["*"] != "deny" {
			t.Errorf("%s[*] = %v, want deny", key, b["*"])
		}
	}
	read, ok := perm["read"].(map[string]any)
	if !ok {
		t.Fatalf("read block missing: %v", perm["read"])
	}
	if read["/tmp/wt/**"] != "allow" {
		t.Errorf("read[/tmp/wt/**] = %v, want allow", read["/tmp/wt/**"])
	}
	if read[extra[0]] != "allow" {
		t.Errorf("read[%s] = %v, want allow", extra[0], read[extra[0]])
	}
	if read["*"] != "deny" {
		t.Errorf("read[*] = %v, want deny", read["*"])
	}
}

// A ReadOnly research session runs in the main checkout with no worktree:
// edit and write are pinned to "deny" outright (never a worktree-shaped
// pattern map), while read stays open — the deny is structural, so
// enforce/warn/off sandbox modes cannot re-arm the write tools.
func TestBuildOpencodeConfigReadOnly(t *testing.T) {
	raw, err := buildOpencodeConfig("/tmp/wt", "/tmp/mcp/FD-011.sock", "FD-011", "/opt/gummi", nil, true, nil, PermissionAllowAll)
	if err != nil {
		t.Fatalf("buildOpencodeConfig: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("output not valid JSON: %v\n%s", err, raw)
	}
	perm := m["permission"].(map[string]any)
	for _, key := range []string{"edit", "write"} {
		if perm[key] != "deny" {
			t.Errorf("%s = %v, want deny for a ReadOnly session", key, perm[key])
		}
	}
	if perm["external_directory"] != "deny" {
		t.Errorf("external_directory = %v, want deny", perm["external_directory"])
	}
}

// The generated config never carries a skills block: opencode merges this
// file over the operator's own opencode.jsonc, so a `skills` key here
// would replace their skills config — the config gummi writes is a
// per-session addition, never a reset of what the operator set up.
func TestOpencodeConfigNeverSetsSkills(t *testing.T) {
	m := buildConfig(t, nil)
	if _, present := m["skills"]; present {
		t.Errorf("skills block present: %v", m["skills"])
	}
}

// The stage hints send a session to the session's scratch directory for
// throwaway files, so the cage must let it in: external_directory opens
// for that directory alone, and edit/write allow it beside the worktree.
// A cage that denied it answered a followed instruction with a refusal.
func TestBuildOpencodeConfigOpensTheScratchDir(t *testing.T) {
	const scratch = "/ws/.gummi/state/scratch/FD-025"
	perm := func(readOnly bool, extra []string) map[string]any {
		t.Helper()
		raw, err := buildOpencodeConfig("/tmp/wt", "", "FD-025", "/opt/gummi", extra, readOnly, []string{scratch}, PermissionAllowAll)
		if err != nil {
			t.Fatalf("buildOpencodeConfig: %v", err)
		}
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatalf("output not valid JSON: %v\n%s", err, raw)
		}
		return m["permission"].(map[string]any)
	}

	p := perm(false, nil)
	ext, ok := p["external_directory"].(map[string]any)
	if !ok || ext["*"] != "deny" || ext[scratch+"/**"] != "allow" || len(ext) != 2 {
		t.Errorf("external_directory = %v, want the scratch dir allowed and nothing else", p["external_directory"])
	}
	for _, key := range []string{"edit", "write"} {
		m, _ := p[key].(map[string]any)
		if m[scratch+"/**"] != "allow" || m["/tmp/wt/**"] != "allow" || m["*"] != "deny" {
			t.Errorf("%s = %v, want worktree and scratch allowed, the rest denied", key, p[key])
		}
	}

	// a read-only session still may not write, scratch or not
	p = perm(true, nil)
	if p["edit"] != "deny" || p["write"] != "deny" {
		t.Errorf("read-only edit/write = %v/%v, want deny", p["edit"], p["write"])
	}

	// a caged read must not shut the scratch dir out
	p = perm(false, []string{"/ws/.gummi/specs/FD-025.md"})
	if r, _ := p["read"].(map[string]any); r[scratch+"/**"] != "allow" {
		t.Errorf("read = %v, want the scratch dir readable", p["read"])
	}
}

func TestWorktreeCageAllowsRelativeInWorktreePaths(t *testing.T) {
	// opencode checks an in-worktree file by its path relative to the
	// project root, so the cage must allow that form, while still refusing
	// relative escapes and every absolute path outside the worktree.
	m := buildConfig(t, []string{"/ws/.gummi/specs/FD-011-artifact.md"})
	perm := m["permission"].(map[string]any)
	for _, key := range []string{"edit", "write", "read"} {
		b := perm[key].(map[string]any)
		if b["**"] != "allow" {
			t.Errorf("%s[**] = %v, want allow", key, b["**"])
		}
		if b["../**"] != "deny" {
			t.Errorf("%s[../**] = %v, want deny", key, b["../**"])
		}
		if b["/**"] != "deny" {
			t.Errorf("%s[/**] = %v, want deny", key, b["/**"])
		}
	}
}

// Guarded adds only the ask-on-request behavior on top of the cage: with
// everything else byte-identical, the catch-all asks instead of allows,
// so the server surfaces what the cage does not name. The cage itself —
// edit, write, external_directory, read — must not move.
func TestBuildOpencodeConfigGuardedOnlyAsksOnTopOfTheCage(t *testing.T) {
	allow := buildConfig(t, []string{"/ws/.gummi/specs/FD-011-artifact.md"})
	guarded := buildConfigPerm(t, []string{"/ws/.gummi/specs/FD-011-artifact.md"}, PermissionGuarded)
	permAllow := allow["permission"].(map[string]any)
	permGuarded := guarded["permission"].(map[string]any)
	if permGuarded["*"] != "ask" {
		t.Errorf("guarded permission[*] = %v, want ask", permGuarded["*"])
	}
	for key, v := range permAllow {
		if key == "*" {
			continue
		}
		if !reflect.DeepEqual(v, permGuarded[key]) {
			t.Errorf("cage rule %s moved between modes: %v vs %v", key, v, permGuarded[key])
		}
	}
	if len(permAllow) != len(permGuarded) {
		t.Errorf("permission keys %v vs %v — the modes must differ in the catch-all alone", keys(permAllow), keys(permGuarded))
	}
}

// opencode's question tool holds a turn until an answer comes through an
// API gummi does not drive, so it is denied in both modes — after the
// catch-all, since the last matching rule wins and guarded's "*": "ask"
// would otherwise reach it.
func TestBuildOpencodeConfigDeniesTheQuestionTool(t *testing.T) {
	for _, mode := range []Permission{PermissionAllowAll, PermissionGuarded} {
		raw, err := buildOpencodeConfig("/tmp/wt", "", "", "/opt/gummi", nil, false, nil, mode)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatal(err)
		}
		if got := m["permission"]["question"]; got != "deny" {
			t.Errorf("%s: permission.question = %v, want deny", mode, got)
		}
		s := string(raw)
		if strings.Index(s, `"question"`) < strings.Index(s, `"*":`) {
			t.Errorf("%s: question rule precedes the catch-all, which would override it: %s", mode, s)
		}
	}
}

func keys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// A workflow step's run directory (SessionOpts.WriteDirs) is opened beside
// the scratch dir, to edit, write, read and external_directory alike, so
// the step can write the artifacts its brief names; nothing else outside
// the worktree is.
func TestBuildOpencodeConfigOpensAStepsRunDir(t *testing.T) {
	const scratch, runDir = "/ws/.gummi/state/scratch/FF-002", "/ws/.gummi/runs/FF-001/2"
	raw, err := buildOpencodeConfig("/tmp/wt", "", "FF-002", "/opt/gummi", []string{"/ws/skill"}, false, []string{scratch, runDir}, PermissionAllowAll)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	p := m["permission"].(map[string]any)
	for _, key := range []string{"edit", "write", "read"} {
		cage, _ := p[key].(map[string]any)
		if cage[runDir+"/**"] != "allow" || cage[scratch+"/**"] != "allow" || cage["/**"] != "deny" {
			t.Errorf("%s = %v, want the run dir and scratch allowed, every other absolute path denied", key, p[key])
		}
	}
	// external_directory is "allow" outright with read allowances, as before;
	// without them it opens the two directories alone
	raw, _ = buildOpencodeConfig("/tmp/wt", "", "FF-002", "/opt/gummi", nil, false, []string{"", runDir}, PermissionAllowAll)
	_ = json.Unmarshal(raw, &m)
	ext, _ := m["permission"].(map[string]any)["external_directory"].(map[string]any)
	if ext["*"] != "deny" || ext[runDir+"/**"] != "allow" || len(ext) != 2 {
		t.Errorf("external_directory = %v, want the run dir alone", ext)
	}
}
