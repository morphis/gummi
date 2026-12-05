package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// fakeAgyScript is a minimal `agy acp`: it answers the handshake with the
// shapes agy 1.5.12 sends, logs every message it receives to $AGY_LOG, and
// plays a scripted turn per prompt text:
//
//   - "hi": a thought, two text chunks, a tool call and its result, usage;
//   - "slow": holds the prompt until session/cancel, then ends cancelled;
//   - "ask": asks permission for a command, and ends with the option chosen;
//   - "die": exits mid-turn.
//
// session/resume knows only the id "known"; session/set_model only the
// ids it lists.
const fakeAgyScript = `import sys, json, os
log = open(os.environ["AGY_LOG"], "a")
def send(o):
    sys.stdout.write(json.dumps(o) + "\n"); sys.stdout.flush()
def upd(sid, u):
    send({"jsonrpc":"2.0","method":"session/update","params":{"sessionId":sid,"update":u}})
models = {"currentModelId":"gemini-4-neon-high","availableModels":[{"modelId":"gemini-4-neon-high"},{"modelId":"gemini-4-neon-low"}]}
pending = None
for line in sys.stdin:
    m = json.loads(line); log.write(line); log.flush()
    meth = m.get("method"); i = m.get("id")
    if meth == "initialize":
        send({"jsonrpc":"2.0","id":i,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":True}}})
    elif meth == "session/new":
        send({"jsonrpc":"2.0","id":i,"result":{"sessionId":"new-1","models":models}})
        upd("new-1", {"sessionUpdate":"available_commands_update","availableCommands":[{"name":"compact"},{"name":"plan"}]})
    elif meth == "session/resume":
        if m["params"]["sessionId"] == "known":
            send({"jsonrpc":"2.0","id":i,"result":{"sessionId":"known","models":models}})
        else:
            send({"jsonrpc":"2.0","id":i,"error":{"code":-32603,"message":"Failed to read session"}})
    elif meth == "session/set_model":
        if m["params"]["modelId"] in ("gemini-4-neon-high","gemini-4-neon-low"):
            send({"jsonrpc":"2.0","id":i,"result":{}})
        else:
            send({"jsonrpc":"2.0","id":i,"error":{"code":-32602,"message":"unknown model"}})
    elif meth == "session/prompt":
        sid = m["params"]["sessionId"]; text = m["params"]["prompt"][0]["text"]
        if text == "hi":
            upd(sid, {"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"pondering"}})
            upd(sid, {"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Let me "}})
            upd(sid, {"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"check."}})
            upd(sid, {"sessionUpdate":"tool_call","toolCallId":"c1","name":"run_command","title":"echo hello","status":"in_progress","kind":"execute","rawInput":{"CommandLine":"echo hello"}})
            upd(sid, {"sessionUpdate":"tool_call_update","toolCallId":"c1","name":"run_command","status":"completed","rawOutput":{"output":"hello\n","exit_code":0}})
            upd(sid, {"sessionUpdate":"tool_call_update","toolCallId":"c1","name":"run_command","status":"completed","rawOutput":{"output":"hello\n","exit_code":0}})
            upd(sid, {"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"done"}})
            upd(sid, {"sessionUpdate":"usage_update","used":9086,"size":1048576})
            send({"jsonrpc":"2.0","id":i,"result":{"stopReason":"end_turn","usage":{"inputTokens":100,"outputTokens":20,"cachedReadTokens":300,"cachedWriteTokens":5,"thoughtTokens":7,"totalTokens":425}}})
        elif text == "slow":
            pending = i
        elif text == "ask":
            pending = i
            send({"jsonrpc":"2.0","id":"perm-1","method":"session/request_permission","params":{"sessionId":sid,"toolCall":{"toolCallId":"c2","name":"run_command","title":"rm -rf build","rawInput":{"CommandLine":"rm -rf build"}},"options":[{"optionId":"allow","kind":"allow_once"},{"optionId":"deny","kind":"reject_once"}]}})
        elif text == "die":
            sys.stderr.write("agy: quota exhausted\n"); sys.stderr.flush(); sys.exit(3)
    elif meth == "session/cancel":
        if pending is not None:
            send({"jsonrpc":"2.0","id":pending,"result":{"stopReason":"cancelled"}}); pending = None
    elif meth is None and i == "perm-1":
        upd("new-1", {"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"chose " + json.dumps(m["result"]["outcome"])}})
        send({"jsonrpc":"2.0","id":pending,"result":{"stopReason":"end_turn"}}); pending = None
`

func newFakeAgy(t *testing.T) (*Antigravity, string) {
	t.Helper()
	log := filepath.Join(t.TempDir(), "agy.log")
	t.Setenv("AGY_LOG", log)
	ag, err := NewAntigravity(writeFakeClaude(t, fakeAgyScript))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ag.Close() })
	return ag, log
}

// agyReceived is every message the fake received with the given method.
func agyReceived(t *testing.T, log, method string) []map[string]any {
	t.Helper()
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	var out []map[string]any
	for line := range strings.Lines(string(b)) {
		var m map[string]any
		if json.Unmarshal([]byte(line), &m) == nil && m["method"] == method {
			out = append(out, m)
		}
	}
	return out
}

// collectTurn reads events until the turn ends (idle or error).
func collectTurn(t *testing.T, s Session) []Event {
	t.Helper()
	var evs []Event
	timeout := time.After(10 * time.Second)
	for {
		select {
		case e, ok := <-s.Events():
			if !ok {
				t.Fatalf("events closed mid-turn; got %+v", evs)
			}
			evs = append(evs, e)
			if e.Kind == EventIdle || e.Kind == EventError {
				return evs
			}
		case <-timeout:
			t.Fatalf("turn did not end; got %+v", evs)
		}
	}
}

func agyKinds(evs []Event) []EventKind {
	var k []EventKind
	for _, e := range evs {
		k = append(k, e.Kind)
	}
	return k
}

func TestAntigravityTurn(t *testing.T) {
	ag, log := newFakeAgy(t)
	antigravityExecPath = func() (string, error) { return "/usr/bin/gummi", nil }
	t.Cleanup(func() { antigravityExecPath = os.Executable })
	s, err := ag.NewSession(context.Background(), SessionOpts{
		WorkDir: t.TempDir(), Model: "gemini-4-neon-low", SystemHints: []string{"be brief", "be kind"},
		MCPSockPath: "/run/gummi.sock", GummiSessionID: "FF-7",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := s.(Identified).SessionID(); got != "new-1" {
		t.Errorf("SessionID = %q, want new-1", got)
	}
	if err := s.Send(context.Background(), "hi"); err != nil {
		t.Fatal(err)
	}
	evs := collectTurn(t, s)
	want := []EventKind{EventReasoningDelta, EventTextDelta, EventTextDelta, EventMessage, EventToolCall, EventToolResult, EventTextDelta, EventContext, EventMessage, EventUsage, EventIdle}
	if !slices.Equal(agyKinds(evs), want) {
		t.Fatalf("kinds = %v\nwant    %v", agyKinds(evs), want)
	}
	if evs[3].Text != "Let me check." || evs[8].Text != "done" {
		t.Errorf("messages = %q, %q", evs[3].Text, evs[8].Text)
	}
	if tc := evs[4]; tc.Tool != "run_command" || tc.CallID != "c1" || tc.Detail != "echo hello" {
		t.Errorf("tool call = %+v", tc)
	}
	if tr := evs[5]; !tr.Result.OK || tr.Result.Output != "hello\n" {
		t.Errorf("tool result = %+v", tr.Result)
	}
	if c := evs[7].Context; c.Tokens != 9086 || c.Limit != 1048576 {
		t.Errorf("context = %+v", c)
	}
	if u := evs[9].Usage; u.InputTokens != 105 || u.OutputTokens != 20 || u.CachedTokens != 300 || u.Model != "gemini-4-neon-low" {
		t.Errorf("usage = %+v", u)
	}
	if got := s.(Commander).SlashCommands(); !slices.Equal(got, []string{"compact", "plan"}) {
		t.Errorf("SlashCommands = %v", got)
	}

	news := agyReceived(t, log, "session/new")
	if len(news) != 1 {
		t.Fatalf("session/new sent %d times", len(news))
	}
	p := news[0]["params"].(map[string]any)
	appendText := p["_meta"].(map[string]any)["antigravity"].(map[string]any)["systemPrompt"].(map[string]any)["append"]
	if appendText != "be brief\n\nbe kind" {
		t.Errorf("system prompt append = %q", appendText)
	}
	mcp, _ := json.Marshal(p["mcpServers"])
	if want := `[{"args":["__mcp","--session","FF-7"],"command":"/usr/bin/gummi","env":[{"name":"GUMMI_MCP_SOCK","value":"/run/gummi.sock"}],"name":"gummi"}]`; string(mcp) != want {
		t.Errorf("mcpServers = %s\nwant %s", mcp, want)
	}
	if sm := agyReceived(t, log, "session/set_model"); len(sm) != 1 || sm[0]["params"].(map[string]any)["modelId"] != "gemini-4-neon-low" {
		t.Errorf("set_model = %v", sm)
	}
}

func TestAntigravityUnknownModelFailsAtStart(t *testing.T) {
	ag, _ := newFakeAgy(t)
	_, err := ag.NewSession(context.Background(), SessionOpts{WorkDir: t.TempDir(), Model: "gpt-9"})
	if err == nil || !strings.Contains(err.Error(), `no model "gpt-9"`) || !strings.Contains(err.Error(), "gemini-4-neon-low") {
		t.Fatalf("err = %v, want a refusal naming the offered models", err)
	}
}

func TestAntigravityResume(t *testing.T) {
	ag, log := newFakeAgy(t)
	s, err := ag.NewSession(context.Background(), SessionOpts{WorkDir: t.TempDir(), ResumeID: "known"})
	if err != nil {
		t.Fatal(err)
	}
	if got := s.(Identified).SessionID(); got != "known" {
		t.Errorf("resumed SessionID = %q", got)
	}
	if n := len(agyReceived(t, log, "session/new")); n != 0 {
		t.Errorf("session/new sent %d times on a resumable id", n)
	}
	// An id agy no longer holds opens fresh rather than failing.
	s2, err := ag.NewSession(context.Background(), SessionOpts{WorkDir: t.TempDir(), ResumeID: "gone"})
	if err != nil {
		t.Fatal(err)
	}
	if got := s2.(Identified).SessionID(); got != "new-1" {
		t.Errorf("fallback SessionID = %q, want new-1", got)
	}
}

func TestAntigravityInterruptEndsIdle(t *testing.T) {
	ag, log := newFakeAgy(t)
	s, err := ag.NewSession(context.Background(), SessionOpts{WorkDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Send(context.Background(), "slow"); err != nil {
		t.Fatal(err)
	}
	if err := s.Send(context.Background(), "again"); !errors.Is(err, ErrBusy) {
		t.Errorf("second Send = %v, want ErrBusy", err)
	}
	if err := s.Interrupt(context.Background()); err != nil {
		t.Fatal(err)
	}
	evs := collectTurn(t, s)
	if last := evs[len(evs)-1]; last.Kind != EventIdle {
		t.Fatalf("interrupted turn ended %+v", last)
	}
	if n := len(agyReceived(t, log, "session/cancel")); n != 1 {
		t.Errorf("session/cancel sent %d times", n)
	}
	// The session takes the next turn.
	if err := s.Send(context.Background(), "hi"); err != nil {
		t.Fatal(err)
	}
	if last := collectTurn(t, s); last[len(last)-1].Kind != EventIdle {
		t.Fatalf("turn after interrupt ended %+v", last[len(last)-1])
	}
}

func TestAntigravityAllowAllApproves(t *testing.T) {
	ag, _ := newFakeAgy(t)
	s, err := ag.NewSession(context.Background(), SessionOpts{WorkDir: t.TempDir(), Permission: PermissionAllowAll})
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Send(context.Background(), "ask")
	evs := collectTurn(t, s)
	for _, e := range evs {
		if e.Kind == EventPermission {
			t.Fatalf("allow-all surfaced a permission: %+v", e)
		}
	}
	if !strings.Contains(evs[len(evs)-2].Text, `"optionId": "allow"`) {
		t.Errorf("fake saw %q, want the allow option", evs[len(evs)-2].Text)
	}
}

func TestAntigravityGuardedSurfacesPermission(t *testing.T) {
	ag, _ := newFakeAgy(t)
	s, err := ag.NewSession(context.Background(), SessionOpts{WorkDir: t.TempDir(), Permission: PermissionGuarded})
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Send(context.Background(), "ask")
	var perm Event
	select {
	case perm = <-s.Events():
	case <-time.After(10 * time.Second):
		t.Fatal("no permission event")
	}
	if perm.Kind != EventPermission || perm.Tool != "run_command" || perm.Detail != "rm -rf build" {
		t.Fatalf("permission event = %+v", perm)
	}
	if err := s.(PermissionResolver).ResolvePermission(context.Background(), perm.CallID, false); err != nil {
		t.Fatal(err)
	}
	evs := collectTurn(t, s)
	if !strings.Contains(evs[len(evs)-2].Text, `"optionId": "deny"`) {
		t.Errorf("fake saw %q, want the deny option", evs[len(evs)-2].Text)
	}
}

func TestAntigravityCrashIsRunFailure(t *testing.T) {
	ag, _ := newFakeAgy(t)
	s, err := ag.NewSession(context.Background(), SessionOpts{WorkDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Send(context.Background(), "die")
	evs := collectTurn(t, s)
	var rf *RunFailure
	if last := evs[len(evs)-1]; last.Kind != EventError || !errors.As(last.Err, &rf) {
		t.Fatalf("crash ended %+v", last)
	}
	if !rf.FirstTurn || !strings.Contains(rf.Diagnostic, "quota exhausted") {
		t.Errorf("RunFailure = %+v", rf)
	}
}

func TestAntigravityRefusesReadOnly(t *testing.T) {
	ag, _ := newFakeAgy(t)
	if _, err := ag.NewSession(context.Background(), SessionOpts{WorkDir: t.TempDir(), ReadOnly: true}); err == nil {
		t.Fatal("a read-only session started")
	}
}

func TestParseAgyModels(t *testing.T) {
	out := "Fetching available models...\ngemini-4-neon-high\tGemini 4 Neon (High)\nclaude-opus-5-5-low\tClaude Opus 5.5 (Low)\n"
	if got := parseAgyModels(out); !slices.Equal(got, []string{"gemini-4-neon-high", "claude-opus-5-5-low"}) {
		t.Errorf("parseAgyModels = %v", got)
	}
}

func TestAntigravitySkillPack(t *testing.T) {
	pack := t.TempDir()
	for _, name := range []string{"gummi-one", "gummi-two"} {
		if err := os.MkdirAll(filepath.Join(pack, name, "refs"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(pack, name, "SKILL.md"), []byte("---\nname: "+name+"\n---\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(pack, name, "refs", "x.md"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ag, log := newFakeAgy(t)
	s, err := ag.NewSession(context.Background(), SessionOpts{
		WorkDir: t.TempDir(), SkillDirs: []string{filepath.Join(pack, "gummi-one"), filepath.Join(pack, "gummi-two")},
	})
	if err != nil {
		t.Fatal(err)
	}
	p := agyReceived(t, log, "session/new")[0]["params"].(map[string]any)
	dirs, _ := p["additionalDirectories"].([]any)
	if len(dirs) != 1 {
		t.Fatalf("additionalDirectories = %v", p["additionalDirectories"])
	}
	root := dirs[0].(string)
	for _, f := range []string{"gummi-one/SKILL.md", "gummi-one/refs/x.md", "gummi-two/SKILL.md"} {
		fi, err := os.Lstat(filepath.Join(root, ".agents", "skills", f))
		if err != nil || !fi.Mode().IsRegular() {
			t.Errorf("%s is not a copied file: %v", f, err)
		}
	}
	_ = s.Close()
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Errorf("skill directory %s outlived the session: %v", root, err)
	}
}

func TestAntigravityNoSkillsNoDirectory(t *testing.T) {
	ag, log := newFakeAgy(t)
	if _, err := ag.NewSession(context.Background(), SessionOpts{WorkDir: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	if p := agyReceived(t, log, "session/new")[0]["params"].(map[string]any); p["additionalDirectories"] != nil {
		t.Errorf("additionalDirectories = %v with no skills", p["additionalDirectories"])
	}
}
