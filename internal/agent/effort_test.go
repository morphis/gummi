package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

func TestNormalizeEffort(t *testing.T) {
	cases := []struct {
		raw       string
		extra     []string
		want      string
		wantReset bool
		wantErr   bool
	}{
		{"", nil, "", true, false},
		{"default", nil, "", true, false},
		{"  AUTO ", nil, "", true, false},
		{"clear", nil, "", true, false},
		{"reset", nil, "", true, false},
		{"low", nil, "low", false, false},
		{"HIGH", nil, "high", false, false},
		{"xhigh", nil, "xhigh", false, false},
		{"max", nil, "max", false, false},
		{"minimal", nil, "minimal", false, false},
		{"none", nil, "none", false, false},
		{"turbo", []string{"turbo"}, "turbo", false, false},
		{"turbo", nil, "", false, true},
	}
	for _, tc := range cases {
		got, reset, err := NormalizeEffort(tc.raw, tc.extra...)
		if (err != nil) != tc.wantErr {
			t.Errorf("NormalizeEffort(%q) err=%v, wantErr=%v", tc.raw, err, tc.wantErr)
			continue
		}
		if got != tc.want || reset != tc.wantReset {
			t.Errorf("NormalizeEffort(%q) = (%q, %v), want (%q, %v)", tc.raw, got, reset, tc.want, tc.wantReset)
		}
	}
}

func TestCheckEffort(t *testing.T) {
	if err := CheckEffort("", nil, true); err != nil {
		t.Errorf("empty effort should always pass: %v", err)
	}
	if err := CheckEffort("high", nil, false); err != nil {
		t.Errorf("unknown model should pass: %v", err)
	}
	if err := CheckEffort("high", []string{"low", "high"}, true); err != nil {
		t.Errorf("supported effort should pass: %v", err)
	}
	if err := CheckEffort("max", []string{"low", "high"}, true); err == nil {
		t.Error("unsupported effort should fail")
	}
	if err := CheckEffort("low", []string{}, true); err == nil {
		t.Error("model with empty supported effort list should reject effort")
	}
}

func TestParseClaudeModelListWithEfforts(t *testing.T) {
	frame := `{
		"type": "control_response",
		"response": {
			"subtype": "success",
			"request_id": "` + claudeListModelsID + `",
			"response": {
				"models": [
					{"value": "default", "resolvedModel": "claude-opus-5-5", "supportsEffort": true, "supportedEffortLevels": ["low", "medium", "high", "max"]},
					{"value": "opus", "resolvedModel": "claude-opus-5-5", "supportsEffort": true, "supportedEffortLevels": ["low", "medium", "high", "xhigh", "max"]},
					{"value": "haiku", "resolvedModel": "claude-haiku-5-5", "supportsEffort": false}
				]
			}
		}
	}`
	ids, efforts, done, err := parseClaudeModelListWithEfforts([]byte(frame))
	if err != nil || !done {
		t.Fatalf("parse failed: done=%v err=%v", done, err)
	}
	wantIDs := []string{"opus", "claude-opus-5-5", "haiku", "claude-haiku-5-5"}
	if !slices.Equal(ids, wantIDs) {
		t.Fatalf("ids = %v, want %v", ids, wantIDs)
	}
	if !slices.Equal(efforts["opus"], []string{"low", "medium", "high", "xhigh", "max"}) {
		t.Errorf("opus efforts = %v", efforts["opus"])
	}
	if !slices.Equal(efforts["claude-opus-5-5"], []string{"low", "medium", "high", "xhigh", "max"}) {
		t.Errorf("claude-opus-5-5 efforts = %v", efforts["claude-opus-5-5"])
	}
	if lvls, ok := efforts["haiku"]; !ok || len(lvls) != 0 {
		t.Errorf("haiku efforts = (%v, %v), want explicit empty", lvls, ok)
	}
}

func TestParseAgyModelsWithEfforts(t *testing.T) {
	raw := strings.Join([]string{
		"gemini-4-neon-high\tGemini 4 Neon (High)",
		"gemini-4-neon-xhigh\tGemini 4 Neon (XHigh)",
		"gemini-4-neon-low\tGemini 4 Neon (Low)",
		"claude-opus-5-5-medium\tClaude Opus 5.5 (Medium)",
		"claude-opus-5-5-high\tClaude Opus 5.5 (High)",
		"gemini-pro-orchestrator\tOrchestrator",
	}, "\n")
	ids, efforts := parseAgyModelsWithEfforts(raw)
	if len(ids) != 6 {
		t.Fatalf("ids len = %d, want 6", len(ids))
	}
	if !slices.Equal(efforts["gemini-4-neon-high"], []string{"low", "high", "xhigh"}) {
		t.Errorf("gemini-4-neon-high efforts = %v, want [low high xhigh]", efforts["gemini-4-neon-high"])
	}
	if !slices.Equal(efforts["claude-opus-5-5-high"], []string{"medium", "high"}) {
		t.Errorf("claude-opus-5-5-high efforts = %v, want [medium high]", efforts["claude-opus-5-5-high"])
	}
	if lvls, ok := efforts["gemini-pro-orchestrator"]; !ok || len(lvls) != 0 {
		t.Errorf("orchestrator efforts = (%v, %v), want explicit empty", lvls, ok)
	}
}

func TestClaudeAdapterPassesEffortFlag(t *testing.T) {
	dir := t.TempDir()
	argsLog := filepath.Join(dir, "args.txt")
	bin := filepath.Join(dir, "fake-claude")
	script := `#!/bin/sh
if [ "$1" = "--help" ]; then
  echo "  --effort <level>  Effort level (low, medium, high, xhigh, max)"
  exit 0
fi
printf '%s\n' "$@" > ` + argsLog + `
while IFS= read -r line; do
  echo '{"type":"system","subtype":"init","session_id":"c-1"}'
  echo '{"type":"result","subtype":"success","result":"done"}'
  exit 0
done
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	cc, err := NewClaudeCode(bin)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cc.Close() }()

	sess, err := cc.NewSession(context.Background(), SessionOpts{
		WorkDir: dir,
		Model:   "claude-opus-5-5",
		Effort:  "high",
	})
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	defer func() { _ = sess.Close() }()

	if err := sess.Send(context.Background(), "hello"); err != nil {
		t.Fatalf("Send: %v", err)
	}
	for ev := range sess.Events() {
		if ev.Kind == EventIdle || ev.Kind == EventError {
			break
		}
	}
	raw, err := os.ReadFile(argsLog)
	if err != nil {
		t.Fatalf("reading args log: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	idx := slices.Index(lines, "--effort")
	if idx < 0 || idx+1 >= len(lines) || lines[idx+1] != "high" {
		t.Fatalf("expected --effort high in claude args, got %v", lines)
	}
}

func TestCodexAdapterEffortAndCatalog(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "turns.jsonl")
	bin := filepath.Join(dir, "fake-codex")
	script := `#!/usr/bin/env python3
import sys, json

log_path = ` + jsonQuote(logPath) + `
for line in sys.stdin:
    line = line.strip()
    if not line:
        continue
    msg = json.loads(line)
    m = msg.get("method", "")
    mid = msg.get("id")
    params = msg.get("params") or {}
    if m == "initialize":
        print(json.dumps({"id": mid, "result": {}}), flush=True)
    elif m == "model/list":
        print(json.dumps({"id": mid, "result": {"data": [
            {"id": "gpt-5", "model": "gpt-5", "hidden": False, "supportedReasoningEfforts": [
                {"reasoningEffort": "low"}, {"reasoningEffort": "medium"}, {"reasoningEffort": "high"}
            ]}
        ]}}), flush=True)
    elif m == "thread/start":
        print(json.dumps({"id": mid, "result": {"thread": {"id": "th-1"}, "model": params.get("model", "gpt-5")}}), flush=True)
    elif m == "turn/start":
        with open(log_path, "a") as f:
            f.write(json.dumps(params) + "\n")
        print(json.dumps({"id": mid, "result": {"turn": {"id": "tu-1", "status": "inProgress"}}}), flush=True)
        print(json.dumps({"method": "turn/completed", "params": {"threadId": "th-1", "turn": {"id": "tu-1", "status": "completed"}}}), flush=True)
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	ids, efforts, err := CodexModelEffortCatalog(context.Background(), bin)
	if err != nil {
		t.Fatalf("CodexModelEffortCatalog: %v", err)
	}
	if !slices.Equal(ids, []string{"gpt-5"}) || !slices.Equal(efforts["gpt-5"], []string{"low", "medium", "high"}) {
		t.Fatalf("catalog = (%v, %v)", ids, efforts)
	}

	cx, err := NewCodex(bin, "")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cx.Close() }()

	sess, err := cx.NewSession(context.Background(), SessionOpts{WorkDir: dir, Model: "gpt-5", Effort: "high"})
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	defer func() { _ = sess.Close() }()

	if err := sess.Send(context.Background(), "turn 1"); err != nil {
		t.Fatalf("Send 1: %v", err)
	}
	for ev := range sess.Events() {
		if ev.Kind == EventIdle {
			break
		}
	}
	es := sess.(EffortSetter)
	if err := es.SetEffort(context.Background(), "low"); err != nil {
		t.Fatalf("SetEffort(low): %v", err)
	}
	if err := sess.Send(context.Background(), "turn 2"); err != nil {
		t.Fatalf("Send 2: %v", err)
	}
	for ev := range sess.Events() {
		if ev.Kind == EventIdle {
			break
		}
	}
	if err := es.SetEffort(context.Background(), ""); !errors.Is(err, ErrEffortNeedsRestart) {
		t.Fatalf("SetEffort('') after turn = %v, want ErrEffortNeedsRestart", err)
	}

	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 turn/start records, got %d", len(lines))
	}
	var p1, p2 map[string]any
	_ = json.Unmarshal([]byte(lines[0]), &p1)
	_ = json.Unmarshal([]byte(lines[1]), &p2)
	if p1["effort"] != "high" || p2["effort"] != "low" {
		t.Fatalf("turn efforts = (%v, %v), want (high, low)", p1["effort"], p2["effort"])
	}
}

func TestAntigravityAdapterEffortAndSetEffort(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "config.jsonl")
	bin := filepath.Join(dir, "fake-agy")
	script := `#!/usr/bin/env python3
import sys, json

log_path = ` + jsonQuote(logPath) + `
for line in sys.stdin:
    line = line.strip()
    if not line:
        continue
    msg = json.loads(line)
    m = msg.get("method", "")
    mid = msg.get("id")
    params = msg.get("params") or {}
    if m == "initialize":
        print(json.dumps({"jsonrpc": "2.0", "id": mid, "result": {"protocolVersion": 1}}), flush=True)
    elif m == "session/new":
        print(json.dumps({"jsonrpc": "2.0", "id": mid, "result": {
            "sessionId": "agy-1",
            "models": {"currentModelId": "gemini-4-neon-high", "availableModels": [{"modelId": "gemini-4-neon-high"}]},
            "configOptions": [{"id": "thought_level", "currentValue": "high"}]
        }}), flush=True)
    elif m == "session/set_config_option":
        with open(log_path, "a") as f:
            f.write(json.dumps(params) + "\n")
        print(json.dumps({"jsonrpc": "2.0", "id": mid, "result": {"configOptions": []}}), flush=True)
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	agy, err := NewAntigravity(bin)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = agy.Close() }()

	sess, err := agy.NewSession(context.Background(), SessionOpts{
		WorkDir: dir,
		Model:   "gemini-4-neon-high",
		Effort:  "low",
	})
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	defer func() { _ = sess.Close() }()

	es := sess.(EffortSetter)
	if err := es.SetEffort(context.Background(), "xhigh"); err != nil {
		t.Fatalf("SetEffort(xhigh): %v", err)
	}
	if err := es.SetEffort(context.Background(), ""); err != nil {
		t.Fatalf("SetEffort(''): %v", err)
	}

	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 set_config_option calls, got %d: %s", len(lines), raw)
	}
	wantVals := []string{"low", "xhigh", "high"}
	for i, want := range wantVals {
		var p map[string]any
		_ = json.Unmarshal([]byte(lines[i]), &p)
		if p["configId"] != "thought_level" || p["value"] != want {
			t.Errorf("call %d = %v, want thought_level=%s", i, p, want)
		}
	}
}

func TestOpencodeV2EffortAndCatalog(t *testing.T) {
	var mu sync.Mutex
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/model":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"gpt-5","providerID":"openai","variants":[{"id":"low"},{"id":"high"}]}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/session":
			var b map[string]any
			_ = json.NewDecoder(r.Body).Decode(&b)
			mu.Lock()
			bodies = append(bodies, b)
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":{"id":"oc-1"}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/session/oc-1/model":
			var b map[string]any
			_ = json.NewDecoder(r.Body).Decode(&b)
			mu.Lock()
			bodies = append(bodies, b)
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	oc := opencodeServer{base: srv.URL, v2: true}
	ids, efforts, err := oc.providersWithEfforts(context.Background())
	if err != nil {
		t.Fatalf("providersWithEfforts: %v", err)
	}
	if !slices.Equal(ids, []string{"openai/gpt-5"}) || !slices.Equal(efforts["openai/gpt-5"], []string{"low", "high"}) {
		t.Fatalf("got (%v, %v)", ids, efforts)
	}

	s := &opencodeSession{
		srv:    oc,
		model:  "openai/gpt-5",
		effort: "high",
	}
	sid, err := s.sessionForTurn(context.Background())
	if err != nil || sid != "oc-1" {
		t.Fatalf("sessionForTurn = (%q, %v)", sid, err)
	}
	if err := s.SetEffort(context.Background(), "low"); err != nil {
		t.Fatalf("SetEffort(low): %v", err)
	}
	if err := s.SetEffort(context.Background(), ""); err != nil {
		t.Fatalf("SetEffort(''): %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 3 {
		t.Fatalf("expected 3 model payloads, got %d", len(bodies))
	}
	m0 := bodies[0]["model"].(map[string]any)
	m1 := bodies[1]["model"].(map[string]any)
	m2 := bodies[2]["model"].(map[string]any)
	if m0["variant"] != "high" || m1["variant"] != "low" {
		t.Errorf("variants = (%v, %v), want (high, low)", m0["variant"], m1["variant"])
	}
	if _, has := m2["variant"]; has {
		t.Errorf("reset payload should omit variant, got %v", m2)
	}
}

func jsonQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
