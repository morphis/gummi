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
)

// fakeCodexScript is a minimal `codex app-server`: it logs its argv to
// $CODEX_ARGV_LOG and every received JSON-RPC message to $CODEX_LOG,
// implements initialize/initialized, model/list (paginated), thread/start,
// thread/resume ("known" succeeds, anything else errors), turn/start,
// turn/interrupt and thread/compact/start.
const fakeCodexScript = `import sys, json, os

argv_log = os.environ.get("CODEX_ARGV_LOG")
if argv_log:
    with open(argv_log, "a") as f:
        f.write(json.dumps(sys.argv[1:]) + "\n")

log = open(os.environ["CODEX_LOG"], "a")

def send(o):
    sys.stdout.write(json.dumps(o) + "\n")
    sys.stdout.flush()

def notif(method, params):
    send({"method": method, "params": params})

active_turn = None
active_thread = None
approval_stage = None

for line in sys.stdin:
    line = line.strip()
    if not line:
        continue
    m = json.loads(line)
    log.write(line + "\n")
    log.flush()
    meth = m.get("method")
    rid = m.get("id")
    params = m.get("params") or {}

    if meth == "initialize":
        send({"id": rid, "result": {"userAgent": "codex-fake/1.0"}})
    elif meth == "initialized":
        pass
    elif meth == "model/list":
        cursor = params.get("cursor")
        if not cursor:
            send({"id": rid, "result": {
                "data": [
                    {"id": "gpt-5.3-codex", "model": "gpt-5.3-codex", "hidden": False},
                    {"id": "internal-hidden", "model": "internal-hidden", "hidden": True},
                ],
                "nextCursor": "page-2",
            }})
        else:
            send({"id": rid, "result": {
                "data": [
                    {"id": "gpt-5.4", "model": "gpt-5.4", "hidden": False},
                    {"id": "gpt-5.3-codex", "model": "gpt-5.3-codex", "hidden": False},
                ],
                "nextCursor": None,
            }})
    elif meth == "thread/start":
        active_thread = "thr-new-1"
        model = params.get("model") or "gpt-5.3-codex"
        send({"id": rid, "result": {"thread": {"id": active_thread}, "model": model}})
    elif meth == "thread/resume":
        tid = params.get("threadId")
        if tid == "known":
            active_thread = tid
            model = params.get("model") or "gpt-5.3-codex"
            send({"id": rid, "result": {"thread": {"id": tid}, "model": model}})
        else:
            send({"id": rid, "error": {"code": -32603, "message": "thread not found"}})
    elif meth == "turn/start":
        tid = params["threadId"]
        inp = params.get("input") or []
        text = ""
        for part in inp:
            if part.get("type") == "text":
                text = part.get("text", "")
                break
        turn_id = "turn-1"
        active_turn = turn_id
        send({"id": rid, "result": {"turn": {"id": turn_id, "status": "inProgress"}}})
        notif("turn/started", {"threadId": tid, "turn": {"id": turn_id, "status": "inProgress"}})

        if text == "hi":
            notif("item/reasoning/summaryTextDelta", {"threadId": tid, "turnId": turn_id, "itemId": "r1", "delta": "thinking..."})
            notif("item/completed", {"threadId": tid, "turnId": turn_id, "item": {"type": "reasoning", "id": "r1", "summary": ["thinking..."]}})
            notif("item/agentMessage/delta", {"threadId": tid, "turnId": turn_id, "itemId": "m1", "delta": "Let me "})
            notif("item/agentMessage/delta", {"threadId": tid, "turnId": turn_id, "itemId": "m1", "delta": "check."})
            notif("item/completed", {"threadId": tid, "turnId": turn_id, "item": {"type": "agentMessage", "id": "m1", "text": "Let me check."}})
            notif("item/started", {"threadId": tid, "turnId": turn_id, "item": {"type": "commandExecution", "id": "c1", "command": "echo hello", "status": "inProgress"}})
            notif("item/completed", {"threadId": tid, "turnId": turn_id, "item": {"type": "commandExecution", "id": "c1", "command": "echo hello", "status": "completed", "exitCode": 0, "aggregatedOutput": "hello\n"}})
            notif("item/started", {"threadId": tid, "turnId": turn_id, "item": {"type": "fileChange", "id": "f1", "status": "inProgress", "changes": [{"path": "foo.go", "kind": {"type": "update"}}]}})
            notif("item/completed", {"threadId": tid, "turnId": turn_id, "item": {"type": "fileChange", "id": "f1", "status": "completed", "changes": [{"path": "foo.go", "kind": {"type": "update"}}]}})
            notif("item/started", {"threadId": tid, "turnId": turn_id, "item": {"type": "mcpToolCall", "id": "mc1", "server": "gummi", "tool": "memory_read", "status": "inProgress", "arguments": {"path": "memory"}}})
            notif("item/completed", {"threadId": tid, "turnId": turn_id, "item": {"type": "mcpToolCall", "id": "mc1", "server": "gummi", "tool": "memory_read", "status": "completed", "result": {"content": [{"type": "text", "text": "ok"}]}}})
            notif("item/agentMessage/delta", {"threadId": tid, "turnId": turn_id, "itemId": "m2", "delta": "done"})
            notif("item/completed", {"threadId": tid, "turnId": turn_id, "item": {"type": "agentMessage", "id": "m2", "text": "done"}})
            # Step 1 usage
            u1 = {"totalTokens": 420, "inputTokens": 400, "cachedInputTokens": 300, "cacheWriteInputTokens": 5, "outputTokens": 20}
            notif("thread/tokenUsage/updated", {"threadId": tid, "turnId": turn_id, "tokenUsage": {"total": u1, "last": u1, "modelContextWindow": 200000}})
            # Duplicate notification with same total -> should not double-bill usage
            notif("thread/tokenUsage/updated", {"threadId": tid, "turnId": turn_id, "tokenUsage": {"total": u1, "last": u1, "modelContextWindow": 200000}})
            # Step 2 usage (cumulative total increases by 50 fresh input, 10 cached, 15 output)
            u2_total = {"totalTokens": 495, "inputTokens": 460, "cachedInputTokens": 310, "cacheWriteInputTokens": 5, "outputTokens": 35}
            u2_last = {"totalTokens": 75, "inputTokens": 60, "cachedInputTokens": 10, "cacheWriteInputTokens": 0, "outputTokens": 15}
            notif("thread/tokenUsage/updated", {"threadId": tid, "turnId": turn_id, "tokenUsage": {"total": u2_total, "last": u2_last, "modelContextWindow": 200000}})
            notif("turn/completed", {"threadId": tid, "turn": {"id": turn_id, "status": "completed"}})
            active_turn = None
        elif text == "resumed-usage":
            # Prior turns on the resumed thread already accumulated 50000 tokens;
            # this new call used only 120 tokens (100 input, 20 cached, 20 output).
            u_total = {"totalTokens": 50120, "inputTokens": 40100, "cachedInputTokens": 30020, "outputTokens": 10020}
            u_last = {"totalTokens": 120, "inputTokens": 100, "cachedInputTokens": 20, "outputTokens": 20}
            notif("thread/tokenUsage/updated", {"threadId": tid, "turnId": turn_id, "tokenUsage": {"total": u_total, "last": u_last, "modelContextWindow": 200000}})
            notif("turn/completed", {"threadId": tid, "turn": {"id": turn_id, "status": "completed"}})
            active_turn = None
        elif text == "slow":
            pass
        elif text == "ask":
            approval_stage = "cmd"
            send({"id": "appr-1", "method": "item/commandExecution/requestApproval", "params": {"threadId": tid, "turnId": turn_id, "itemId": "c2", "command": "rm -rf build"}})
        elif text == "fail":
            notif("error", {"threadId": tid, "turnId": turn_id, "willRetry": False, "error": {"message": "rate limit exceeded"}})
            notif("turn/completed", {"threadId": tid, "turn": {"id": turn_id, "status": "failed", "error": {"message": "rate limit exceeded"}}})
            active_turn = None
        elif text == "die":
            sys.stderr.write("codex: auth expired\n")
            sys.stderr.flush()
            sys.exit(3)
        else:
            notif("item/completed", {"threadId": tid, "turnId": turn_id, "item": {"type": "agentMessage", "id": "m-echo", "text": "ok"}})
            notif("turn/completed", {"threadId": tid, "turn": {"id": turn_id, "status": "completed"}})
            active_turn = None
    elif meth == "turn/steer":
        if active_turn is None or params.get("expectedTurnId") != active_turn:
            send({"id": rid, "error": {"code": -32602, "message": "turn mismatch"}})
        else:
            send({"id": rid, "result": {"turnId": active_turn}})
            notif("item/completed", {"threadId": params["threadId"], "turnId": active_turn, "item": {"type": "agentMessage", "id": "m-steer", "text": "steered"}})
            notif("turn/completed", {"threadId": params["threadId"], "turn": {"id": active_turn, "status": "completed"}})
            active_turn = None
    elif meth == "turn/interrupt":
        send({"id": rid, "result": {}})
        if active_turn is not None:
            notif("turn/completed", {"threadId": params["threadId"], "turn": {"id": active_turn, "status": "interrupted"}})
            active_turn = None
    elif meth == "thread/compact/start":
        tid = params["threadId"]
        turn_id = "compact-1"
        active_turn = turn_id
        send({"id": rid, "result": {}})
        notif("turn/started", {"threadId": tid, "turn": {"id": turn_id, "status": "inProgress"}})
        notif("item/started", {"threadId": tid, "turnId": turn_id, "item": {"type": "contextCompaction", "id": "cmp1"}})
        notif("item/completed", {"threadId": tid, "turnId": turn_id, "item": {"type": "contextCompaction", "id": "cmp1"}})
        notif("turn/completed", {"threadId": tid, "turn": {"id": turn_id, "status": "completed"}})
        active_turn = None
    elif meth is None and rid == "appr-1":
        decision = (m.get("result") or {}).get("decision")
        if approval_stage == "cmd":
            approval_stage = "file"
            send({"id": "appr-2", "method": "item/fileChange/requestApproval", "params": {"threadId": active_thread, "turnId": active_turn, "itemId": "f2"}})
    elif meth is None and rid == "appr-2":
        decision = (m.get("result") or {}).get("decision")
        notif("item/completed", {"threadId": active_thread, "turnId": active_turn, "item": {"type": "agentMessage", "id": "m-appr", "text": "approved:" + str(decision)}})
        notif("turn/completed", {"threadId": active_thread, "turn": {"id": active_turn, "status": "completed"}})
        active_turn = None
`

func newFakeCodex(t *testing.T) (ag *Codex, logPath, argvLogPath, binPath string) {
	t.Helper()
	dir := t.TempDir()
	logPath = filepath.Join(dir, "codex.log")
	argvLogPath = filepath.Join(dir, "codex-argv.log")
	t.Setenv("CODEX_LOG", logPath)
	t.Setenv("CODEX_ARGV_LOG", argvLogPath)
	binPath = writeFakeClaude(t, fakeCodexScript)
	ag, err := NewCodex(binPath, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ag.Close() })
	return ag, logPath, argvLogPath, binPath
}

func codexReceived(t *testing.T, logPath, method string) []map[string]any {
	t.Helper()
	b, err := os.ReadFile(logPath)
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

func TestCodexTurn(t *testing.T) {
	ag, logPath, argvLogPath, _ := newFakeCodex(t)
	codexExecPath = func() (string, error) { return "/usr/bin/gummi", nil }
	t.Cleanup(func() { codexExecPath = os.Executable })

	wd := t.TempDir()
	s, err := ag.NewSession(context.Background(), SessionOpts{
		WorkDir:        wd,
		Model:          "gpt-5.4",
		SystemHints:    []string{"be brief", "be kind"},
		MCPSockPath:    "/run/gummi.sock",
		GummiSessionID: "FF-7",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := s.(Identified).SessionID(); got != "thr-new-1" {
		t.Errorf("SessionID = %q, want thr-new-1", got)
	}
	if pid := s.(OSProcess).Pid(); pid <= 0 {
		t.Errorf("Pid = %d, want > 0", pid)
	}

	if err := s.Send(context.Background(), "hi"); err != nil {
		t.Fatal(err)
	}
	evs := collectTurn(t, s)
	want := []EventKind{
		EventReasoningDelta,
		EventTextDelta, EventTextDelta, EventMessage,
		EventToolCall, EventToolResult, // command
		EventToolCall, EventToolResult, // fileChange
		EventToolCall, EventToolResult, // mcpToolCall
		EventTextDelta, EventMessage,
		EventContext, EventUsage,
		EventContext,             // duplicate total skips usage
		EventContext, EventUsage, // incremental delta
		EventIdle,
	}
	if got := agyKinds(evs); !slices.Equal(got, want) {
		t.Fatalf("kinds = %v\nwant    %v", got, want)
	}
	if evs[3].Text != "Let me check." || evs[11].Text != "done" {
		t.Errorf("messages = %q, %q", evs[3].Text, evs[11].Text)
	}
	if tc := evs[4]; tc.Tool != "command" || tc.CallID != "c1" || tc.Detail != "echo hello" {
		t.Errorf("command tool call = %+v", tc)
	}
	if tr := evs[5]; !tr.Result.OK || tr.Result.Output != "hello\n" {
		t.Errorf("command tool result = %+v", tr.Result)
	}
	if tc := evs[6]; tc.Tool != "file change" || tc.Detail != "update foo.go" {
		t.Errorf("fileChange tool call = %+v", tc)
	}
	if tc := evs[8]; tc.Tool != "gummi.memory_read" || tc.Detail != "memory" {
		t.Errorf("mcp tool call = %+v", tc)
	}
	if tr := evs[9]; !tr.Result.OK || tr.Result.Output != "ok" {
		t.Errorf("mcp tool result = %+v", tr.Result)
	}
	if c := evs[12].Context; c.Tokens != 420 || c.Limit != 200000 {
		t.Errorf("context = %+v", c)
	}
	if u := evs[13].Usage; u.InputTokens != 105 || u.CachedTokens != 300 || u.OutputTokens != 20 || u.Model != "gpt-5.4" {
		t.Errorf("usage[0] = %+v, want input=105 cached=300 output=20 model=gpt-5.4", u)
	}
	if u := evs[16].Usage; u.InputTokens != 50 || u.CachedTokens != 10 || u.OutputTokens != 15 || u.Model != "gpt-5.4" {
		t.Errorf("usage[1] = %+v, want input=50 cached=10 output=15 model=gpt-5.4", u)
	}

	// Verify argv carried -c mcp_servers.gummi=... before app-server.
	rawArgv, err := os.ReadFile(argvLogPath)
	if err != nil {
		t.Fatal(err)
	}
	var argv []string
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(rawArgv))), &argv); err != nil {
		t.Fatal(err)
	}
	if len(argv) != 3 || argv[0] != "-c" || argv[2] != "app-server" ||
		!strings.Contains(argv[1], `mcp_servers.gummi={command="/usr/bin/gummi",args=["__mcp","--session","FF-7"],env={GUMMI_MCP_SOCK="/run/gummi.sock"},tool_timeout_sec=`) {
		t.Errorf("argv = %q", argv)
	}

	// Verify thread/start params.
	starts := codexReceived(t, logPath, "thread/start")
	if len(starts) != 1 {
		t.Fatalf("thread/start sent %d times", len(starts))
	}
	p := starts[0]["params"].(map[string]any)
	if p["cwd"] != wd || p["model"] != "gpt-5.4" || p["approvalPolicy"] != "never" || p["sandbox"] != "workspace-write" {
		t.Errorf("thread/start params = %v", p)
	}
	if p["developerInstructions"] != "be brief\n\nbe kind" {
		t.Errorf("developerInstructions = %v", p["developerInstructions"])
	}
}

// TestCodexSandboxMode: the mode NewCodex was given reaches codex on both
// thread/resume and thread/start, so a config of danger-full-access turns
// codex's sandbox off for resumed sessions too.
func TestCodexSandboxMode(t *testing.T) {
	ag, logPath, _, binPath := newFakeCodex(t)
	if ag.sandbox != "workspace-write" {
		t.Errorf("default sandbox = %q, want workspace-write", ag.sandbox)
	}
	full, err := NewCodex(binPath, "danger-full-access")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = full.Close() })
	if _, err := full.NewSession(context.Background(), SessionOpts{WorkDir: t.TempDir(), ResumeID: "known"}); err != nil {
		t.Fatal(err)
	}
	if _, err := full.NewSession(context.Background(), SessionOpts{WorkDir: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"thread/resume", "thread/start"} {
		got := codexReceived(t, logPath, method)
		if len(got) != 1 {
			t.Fatalf("%s sent %d times, want 1", method, len(got))
		}
		if p := got[0]["params"].(map[string]any); p["sandbox"] != "danger-full-access" {
			t.Errorf("%s sandbox = %v, want danger-full-access", method, p["sandbox"])
		}
	}
}

func TestCodexResume(t *testing.T) {
	ag, logPath, _, _ := newFakeCodex(t)
	s, err := ag.NewSession(context.Background(), SessionOpts{WorkDir: t.TempDir(), ResumeID: "known"})
	if err != nil {
		t.Fatal(err)
	}
	if got := s.(Identified).SessionID(); got != "known" {
		t.Errorf("resumed SessionID = %q", got)
	}
	if n := len(codexReceived(t, logPath, "thread/start")); n != 0 {
		t.Errorf("thread/start sent %d times on resumable id", n)
	}

	// First usage on a resumed thread must bill only `last`, never the prior cumulative `total`.
	if err := s.Send(context.Background(), "resumed-usage"); err != nil {
		t.Fatal(err)
	}
	evs := collectTurn(t, s)
	var gotUsage *Usage
	for i := range evs {
		if evs[i].Kind == EventUsage {
			gotUsage = &evs[i].Usage
		}
	}
	if gotUsage == nil || gotUsage.InputTokens != 80 || gotUsage.CachedTokens != 20 || gotUsage.OutputTokens != 20 {
		t.Fatalf("resumed usage = %+v, want input=80 cached=20 output=20", gotUsage)
	}

	// Unknown resume id falls back cleanly to thread/start.
	s2, err := ag.NewSession(context.Background(), SessionOpts{WorkDir: t.TempDir(), ResumeID: "gone"})
	if err != nil {
		t.Fatal(err)
	}
	if got := s2.(Identified).SessionID(); got != "thr-new-1" {
		t.Errorf("fallback SessionID = %q, want thr-new-1", got)
	}
}

func TestCodexInterruptEndsIdle(t *testing.T) {
	ag, logPath, _, _ := newFakeCodex(t)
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
	if ints := codexReceived(t, logPath, "turn/interrupt"); len(ints) != 1 {
		t.Errorf("turn/interrupt sent %d times, want 1", len(ints))
	}
	// Session accepts the next turn.
	if err := s.Send(context.Background(), "hi"); err != nil {
		t.Fatal(err)
	}
	if last := collectTurn(t, s); last[len(last)-1].Kind != EventIdle {
		t.Fatalf("turn after interrupt ended %+v", last[len(last)-1])
	}
}

func TestCodexSoftSteerMidTurn(t *testing.T) {
	ag, logPath, _, _ := newFakeCodex(t)
	s, err := ag.NewSession(context.Background(), SessionOpts{WorkDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	st, ok := s.(Steerer)
	if !ok || !st.CanSoftSteer() {
		t.Fatal("codex session must advertise CanSoftSteer() == true")
	}
	if err := st.Steer(context.Background(), "while idle"); !errors.Is(err, ErrSteerUnsupported) {
		t.Fatalf("Steer while idle = %v, want ErrSteerUnsupported", err)
	}

	if err := s.Send(context.Background(), "slow"); err != nil {
		t.Fatal(err)
	}
	if err := st.Steer(context.Background(), "redirect mid-turn"); err != nil {
		t.Fatalf("Steer mid-turn: %v", err)
	}
	evs := collectTurn(t, s)
	if last := evs[len(evs)-1]; last.Kind != EventIdle {
		t.Fatalf("steered turn ended %+v", last)
	}
	if ints := codexReceived(t, logPath, "turn/interrupt"); len(ints) != 0 {
		t.Fatalf("soft steer sent %d turn/interrupts, want 0", len(ints))
	}
	steers := codexReceived(t, logPath, "turn/steer")
	if len(steers) != 1 {
		t.Fatalf("turn/steer sent %d times, want 1", len(steers))
	}
	params, _ := steers[0]["params"].(map[string]any)
	if params["expectedTurnId"] != "turn-1" {
		t.Fatalf("expectedTurnId = %v, want turn-1", params["expectedTurnId"])
	}
}

func TestCodexSendTurnImages(t *testing.T) {
	ag, logPath, _, _ := newFakeCodex(t)
	s, err := ag.NewSession(context.Background(), SessionOpts{WorkDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	imgPath := filepath.Join(t.TempDir(), "shot.png")
	if err := s.(ImageSender).SendTurn(context.Background(), Turn{
		Text:   "inspect this",
		Images: []Image{{Path: imgPath, MediaType: "image/png"}},
	}); err != nil {
		t.Fatal(err)
	}
	evs := collectTurn(t, s)
	if evs[len(evs)-1].Kind != EventIdle {
		t.Fatalf("turn ended %+v", evs[len(evs)-1])
	}
	starts := codexReceived(t, logPath, "turn/start")
	if len(starts) != 1 {
		t.Fatalf("turn/start count = %d", len(starts))
	}
	inp := starts[0]["params"].(map[string]any)["input"].([]any)
	if len(inp) != 2 {
		t.Fatalf("input = %v", inp)
	}
	img := inp[1].(map[string]any)
	if img["type"] != "localImage" || img["path"] != imgPath {
		t.Errorf("image input = %v", img)
	}
}

func TestCodexCompact(t *testing.T) {
	ag, logPath, _, _ := newFakeCodex(t)
	s, err := ag.NewSession(context.Background(), SessionOpts{WorkDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.(Compactor).Compact(context.Background()); err != nil {
		t.Fatal(err)
	}
	evs := collectTurn(t, s)
	want := []EventKind{EventToolCall, EventToolResult, EventIdle}
	if got := agyKinds(evs); !slices.Equal(got, want) {
		t.Fatalf("compact kinds = %v, want %v", got, want)
	}
	if evs[0].Tool != "compact" {
		t.Errorf("compact tool = %q", evs[0].Tool)
	}
	if calls := codexReceived(t, logPath, "thread/compact/start"); len(calls) != 1 {
		t.Errorf("thread/compact/start sent %d times", len(calls))
	}
}

func TestCodexAutoApprovesServerRequests(t *testing.T) {
	ag, _, _, _ := newFakeCodex(t)
	s, err := ag.NewSession(context.Background(), SessionOpts{WorkDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Send(context.Background(), "ask"); err != nil {
		t.Fatal(err)
	}
	evs := collectTurn(t, s)
	if len(evs) < 2 || evs[len(evs)-2].Text != "approved:accept" || evs[len(evs)-1].Kind != EventIdle {
		t.Fatalf("approval turn events = %+v", evs)
	}
}

func TestCodexFailedTurnIsRunFailure(t *testing.T) {
	ag, _, _, _ := newFakeCodex(t)
	s, err := ag.NewSession(context.Background(), SessionOpts{WorkDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Send(context.Background(), "fail"); err != nil {
		t.Fatal(err)
	}
	evs := collectTurn(t, s)
	var rf *RunFailure
	if last := evs[len(evs)-1]; last.Kind != EventError || !errors.As(last.Err, &rf) {
		t.Fatalf("failed turn ended %+v", last)
	}
	if !rf.FirstTurn || rf.Backend != "codex" || !strings.Contains(rf.Diagnostic, "rate limit exceeded") {
		t.Errorf("RunFailure = %+v", rf)
	}
}

func TestCodexCrashIsRunFailure(t *testing.T) {
	ag, _, _, _ := newFakeCodex(t)
	s, err := ag.NewSession(context.Background(), SessionOpts{WorkDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Send(context.Background(), "die"); err != nil {
		t.Fatal(err)
	}
	evs := collectTurn(t, s)
	var rf *RunFailure
	if last := evs[len(evs)-1]; last.Kind != EventError || !errors.As(last.Err, &rf) {
		t.Fatalf("crash ended %+v", last)
	}
	if !rf.FirstTurn || rf.Backend != "codex" || !strings.Contains(rf.Diagnostic, "auth expired") {
		t.Errorf("RunFailure = %+v", rf)
	}
}

func TestCodexRefusesReadOnly(t *testing.T) {
	ag, _, _, _ := newFakeCodex(t)
	if _, err := ag.NewSession(context.Background(), SessionOpts{WorkDir: t.TempDir(), ReadOnly: true}); err == nil {
		t.Fatal("a read-only session started")
	}
}

func TestCodexModelCatalog(t *testing.T) {
	_, _, _, bin := newFakeCodex(t)
	ids, err := CodexModelCatalog(context.Background(), bin)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"gpt-5.3-codex", "gpt-5.4"}
	if !slices.Equal(ids, want) {
		t.Errorf("CodexModelCatalog = %v, want %v", ids, want)
	}
}
