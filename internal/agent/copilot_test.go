package agent

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	copilotrpc "github.com/microsoft/copilot-sdk/go/v2/rpc"
)

// findCopilot locates the CLI so the test can drive it; it skips the
// test when the binary is absent (CI without Copilot installed).
func findCopilot(t *testing.T) string {
	t.Helper()
	if p := os.Getenv("COPILOT_CLI_PATH"); p != "" {
		return p
	}
	p, err := exec.LookPath("copilot")
	if err != nil {
		// the installer drops it under ~/.local/bin, which may be off PATH
		if home, herr := os.UserHomeDir(); herr == nil {
			cand := home + "/.local/bin/copilot"
			if _, serr := os.Stat(cand); serr == nil {
				return cand
			}
		}
		t.Skip("copilot CLI not found; skipping real round-trip")
	}
	return p
}

// TestCopilotCapabilities asserts the capabilities the adapter reports
// (a smoke test against the real CLI; skipped when unavailable) so a
// downstream integration relying on Interrupt / UsageEvents / Resume
// keeps working. ClientTools is separately verified via unit tests.
func TestCopilotCapabilities(t *testing.T) {
	cli := findCopilot(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ag, err := NewCopilot(ctx, CopilotOptions{CLIPath: cli, LogLevel: "error"})
	if err != nil {
		t.Skipf("cannot start copilot CLI (no session/network?): %v", err)
	}
	defer ag.Close()
	caps := ag.Capabilities()
	if !caps.Interrupt || !caps.UsageEvents || !caps.Resume || !caps.ClientTools {
		t.Errorf("unexpected capabilities: %+v", caps)
	}
	if r := ag.CreditRate("any"); r != 0 {
		t.Errorf("copilot CreditRate = %v, want 0 (self-metered)", r)
	}
}

// TestCopilotOnEventMapsStreamingEvents drives onEvent with synthetic
// SDK events (no CLI needed) and checks the mid-turn events a live view
// depends on — tool starts, reasoning deltas, text deltas — reach the
// session stream instead of being dropped.
func TestCopilotOnEventMapsStreamingEvents(t *testing.T) {
	s := &copilotSession{raw: make(chan Event, 8), stop: make(chan struct{})}
	s.onEvent(copilot.SessionEvent{Data: &copilot.ToolExecutionStartData{
		ToolName:  "read",
		Arguments: map[string]any{"path": "internal/ui/chat.go"},
	}})
	s.onEvent(copilot.SessionEvent{Data: &copilot.AssistantReasoningDeltaData{DeltaContent: "hmm, "}})
	s.onEvent(copilot.SessionEvent{Data: &copilot.AssistantMessageDeltaData{DeltaContent: "hello"}})

	want := []Event{
		{Kind: EventToolCall, Tool: "read", Detail: "internal/ui/chat.go"},
		{Kind: EventReasoningDelta, Text: "hmm, "},
		{Kind: EventTextDelta, Text: "hello"},
	}
	for i, w := range want {
		select {
		case got := <-s.raw:
			if got.Kind != w.Kind || got.Text != w.Text || got.Tool != w.Tool || got.Detail != w.Detail {
				t.Errorf("event %d = %+v, want %+v", i, got, w)
			}
		default:
			t.Fatalf("event %d (%+v) was dropped", i, w)
		}
	}
}

// TestCopilotOnEventMapsToolResults verifies tool completions reach the
// stream as EventToolResult — the failure message leading the output and
// the call id carried through, so the engine can attach the outcome to
// the tool line it already displayed.
func TestCopilotOnEventMapsToolResults(t *testing.T) {
	s := &copilotSession{raw: make(chan Event, 8), stop: make(chan struct{})}
	detailed := "full build log"
	s.onEvent(copilot.SessionEvent{Data: &copilot.ToolExecutionCompleteData{
		ToolCallID: "call-ok", Success: true,
		Result: &copilot.ToolExecutionCompleteResult{Content: "concise", DetailedContent: &detailed},
	}})
	s.onEvent(copilot.SessionEvent{Data: &copilot.ToolExecutionCompleteData{
		ToolCallID: "call-fail", Success: false,
		Error:  &copilot.ToolExecutionCompleteError{Message: "device already exists"},
		Result: &copilot.ToolExecutionCompleteResult{Content: "lxc launch output"},
	}})

	ok := <-s.raw
	if ok.Kind != EventToolResult || ok.CallID != "call-ok" ||
		ok.Result == nil || !ok.Result.OK || ok.Result.Output != "full build log" {
		t.Errorf("success event = %+v (result %+v), want detailed content preferred", ok, ok.Result)
	}
	fail := <-s.raw
	if fail.Kind != EventToolResult || fail.CallID != "call-fail" ||
		fail.Result == nil || fail.Result.OK {
		t.Fatalf("failure event = %+v (result %+v)", fail, fail.Result)
	}
	if fail.Result.Output != "device already exists\nlxc launch output" {
		t.Errorf("failure output = %q, want the error message leading the output", fail.Result.Output)
	}
}

// TestBoundTailKeepsFailureTail verifies output bounding keeps the end
// of the text (where errors land) and marks the cut.
func TestBoundTailKeepsFailureTail(t *testing.T) {
	long := strings.Repeat("x", toolOutputCapFail) + "the error"
	got := boundTail(long, false)
	if len(got) > toolOutputCapFail+len("…(truncated)\n") {
		t.Errorf("failure output len = %d, want ≤ cap", len(got))
	}
	if !strings.HasPrefix(got, "…(truncated)\n") || !strings.HasSuffix(got, "the error") {
		t.Errorf("bounded output lost the tail: %q…%q", got[:20], got[len(got)-20:])
	}
	if s := boundTail("short", true); s != "short" {
		t.Errorf("short output changed: %q", s)
	}
	if ok := boundTail(strings.Repeat("y", toolOutputCapOK+1), true); len(ok) > toolOutputCapOK+len("…(truncated)\n") {
		t.Errorf("success output len = %d, want the tighter cap", len(ok))
	}
}

// TestCopilotUsageFallback verifies per-call metering when the CLI never
// sends the authoritative usage event (streamed BYOK calls): the
// completed message's token count is flushed as usage at idle — and NOT
// when the authoritative event did cover the call.
func TestCopilotUsageFallback(t *testing.T) {
	newSess := func() *copilotSession {
		return &copilotSession{
			raw:          make(chan Event, 16),
			stop:         make(chan struct{}),
			pendingUsage: map[string]Usage{},
			meteredCalls: map[string]struct{}{},
		}
	}
	toks := int64(42)
	call := "chatcmpl-1"
	model := "m"

	// no authoritative usage → the message's count is metered at idle.
	s := newSess()
	s.onEvent(copilot.SessionEvent{Data: &copilot.AssistantMessageData{
		Content: "hi", APICallID: &call, OutputTokens: &toks, Model: &model,
	}})
	s.onEvent(copilot.SessionEvent{Data: &copilot.SessionIdleData{}})
	var usages []Usage
	var last EventKind
	for _, e := range collectUntilIdle(t, s) {
		if e.Kind == EventUsage {
			usages = append(usages, e.Usage)
		}
		last = e.Kind
	}
	if len(usages) != 1 || usages[0].OutputTokens != 42 || usages[0].Model != "m" {
		t.Errorf("fallback usage = %+v, want one with 42 output tokens", usages)
	}
	if last != EventIdle {
		t.Errorf("last event = %v, want idle after the usage flush", last)
	}

	// authoritative usage present → exactly one usage event, no fallback.
	s = newSess()
	s.onEvent(copilot.SessionEvent{Data: &copilot.AssistantMessageData{
		Content: "hi", APICallID: &call, OutputTokens: &toks, Model: &model,
	}})
	s.onEvent(copilot.SessionEvent{Data: &copilot.AssistantUsageData{
		APICallID: &call, OutputTokens: &toks, Model: model,
	}})
	s.onEvent(copilot.SessionEvent{Data: &copilot.SessionIdleData{}})
	usages = nil
	for _, e := range collectUntilIdle(t, s) {
		if e.Kind == EventUsage {
			usages = append(usages, e.Usage)
		}
	}
	if len(usages) != 1 {
		t.Errorf("got %d usage events, want exactly 1 (no double-count): %+v", len(usages), usages)
	}
}

// collectUntilIdle reads raw events through the trailing EventIdle. The
// idle settle runs on its own goroutine, so the events land shortly
// after onEvent(SessionIdleData) returns rather than synchronously.
func collectUntilIdle(t *testing.T, s *copilotSession) []Event {
	t.Helper()
	var out []Event
	deadline := time.After(5 * time.Second)
	for {
		select {
		case e := <-s.raw:
			out = append(out, e)
			if e.Kind == EventIdle {
				return out
			}
		case <-deadline:
			t.Fatalf("no idle event; got %+v", out)
		}
	}
}

// TestCopilotSettleFromMetrics verifies the primary metering path: at
// idle the session pulls the CLI's cumulative per-model usage metrics
// and emits only the delta since the last settle — provider-metered
// credits from nano-AIU, input split into fresh vs cache-read tokens —
// superseding the per-message fallback stash for the same turn.
func TestCopilotSettleFromMetrics(t *testing.T) {
	nano1, nano2 := 500_000_000.0, 800_000_000.0 // 0.5 then 0.8 credits
	metrics := func(nano float64, in, cached, out int64) *copilotrpc.UsageGetMetricsResult {
		return &copilotrpc.UsageGetMetricsResult{
			ModelMetrics: map[string]copilotrpc.UsageMetricsModelMetric{
				"m": {
					TotalNanoAiu: &nano,
					TokenDetails: map[string]copilotrpc.UsageMetricsModelMetricTokenDetail{
						"input":      {TokenCount: in},
						"cache_read": {TokenCount: cached},
						"output":     {TokenCount: out},
					},
				},
			},
		}
	}
	cum := metrics(nano1, 100, 4000, 50)
	s := &copilotSession{
		raw:          make(chan Event, 16),
		stop:         make(chan struct{}),
		pendingUsage: map[string]Usage{},
		meteredCalls: map[string]struct{}{},
		settled:      map[string]Usage{},
		getMetrics: func(context.Context) (*copilotrpc.UsageGetMetricsResult, error) {
			return cum, nil
		},
	}

	// turn 1: a stashed message fallback must be superseded by the metrics.
	toks, call, model := int64(50), "chatcmpl-1", "m"
	s.onEvent(copilot.SessionEvent{Data: &copilot.AssistantMessageData{
		Content: "hi", APICallID: &call, OutputTokens: &toks, Model: &model,
	}})
	s.onEvent(copilot.SessionEvent{Data: &copilot.SessionIdleData{}})
	var usages []Usage
	for _, e := range collectUntilIdle(t, s) {
		if e.Kind == EventUsage {
			usages = append(usages, e.Usage)
		}
	}
	want := Usage{Model: "m", Credits: 0.5, InputTokens: 100, CachedTokens: 4000, OutputTokens: 50}
	if len(usages) != 1 || usages[0] != want {
		t.Fatalf("turn 1 usage = %+v, want [%+v]", usages, want)
	}

	// turn 2: only the delta beyond turn 1's cumulative figure is emitted.
	cum = metrics(nano2, 150, 9000, 80)
	s.onEvent(copilot.SessionEvent{Data: &copilot.SessionIdleData{}})
	usages = nil
	for _, e := range collectUntilIdle(t, s) {
		if e.Kind == EventUsage {
			usages = append(usages, e.Usage)
		}
	}
	want = Usage{Model: "m", Credits: 0.3, InputTokens: 50, CachedTokens: 5000, OutputTokens: 30}
	if len(usages) != 1 || !usageClose(usages[0], want) {
		t.Fatalf("turn 2 usage = %+v, want [%+v]", usages, want)
	}
}

// usageClose compares usage samples with float tolerance on credits.
func usageClose(a, b Usage) bool {
	d := a.Credits - b.Credits
	if d < 0 {
		d = -d
	}
	return d < 1e-9 && a.Model == b.Model && a.InputTokens == b.InputTokens &&
		a.CachedTokens == b.CachedTokens && a.OutputTokens == b.OutputTokens &&
		a.Metered == b.Metered
}

// TestCopilotSettleConsistentWithUsageEvents replays the failure that
// corrupted spend on cache-heavy sessions: the per-call usage event
// reports a cache-inclusive input count while the metrics RPC reports
// the split. Both feed the settled ledger, so they must share one token
// convention — mixed conventions sent the idle settle's cumulative-
// minus-settled delta negative by roughly the cache size, and downstream
// pricing turned that into large negative credits.
func TestCopilotSettleConsistentWithUsageEvents(t *testing.T) {
	nano := 11_435_250_000.0 // 11.43525 credits
	cum := &copilotrpc.UsageGetMetricsResult{
		ModelMetrics: map[string]copilotrpc.UsageMetricsModelMetric{
			"m": {
				TotalNanoAiu: &nano,
				TokenDetails: map[string]copilotrpc.UsageMetricsModelMetricTokenDetail{
					"input":       {TokenCount: 240},
					"cache_read":  {TokenCount: 58475},
					"cache_write": {TokenCount: 12608},
					"output":      {TokenCount: 3254},
				},
			},
		},
	}
	s := &copilotSession{
		metered:      true,
		raw:          make(chan Event, 16),
		stop:         make(chan struct{}),
		pendingUsage: map[string]Usage{},
		meteredCalls: map[string]struct{}{},
		settled:      map[string]Usage{},
		getMetrics: func(context.Context) (*copilotrpc.UsageGetMetricsResult, error) {
			return cum, nil
		},
	}

	// one per-call event covers the whole turn: cache-inclusive input
	// (240 fresh + 58475 cache reads + 12608 cache writes), credits equal
	// to the cumulative figure.
	call := "chatcmpl-1"
	in, cached, out := int64(71323), int64(58475), int64(3254)
	s.onEvent(copilot.SessionEvent{Data: &copilot.AssistantUsageData{
		Model: "m", APICallID: &call,
		InputTokens: &in, CacheReadTokens: &cached, OutputTokens: &out,
		CopilotUsage: &copilot.AssistantUsageCopilotUsage{TotalNanoAiu: nano},
	}})
	s.onEvent(copilot.SessionEvent{Data: &copilot.SessionIdleData{}})

	var usages []Usage
	for _, e := range collectUntilIdle(t, s) {
		if e.Kind == EventUsage {
			usages = append(usages, e.Usage)
		}
	}
	// The event's split input (71323 − 58475 = 12848) equals the metrics'
	// fresh + cache-write (240 + 12608), so the ledger matches the
	// cumulative figures exactly and the settle has nothing left to emit
	// — one usage event, provider-metered, and no negative correction.
	want := Usage{
		Model: "m", Credits: 11.43525, InputTokens: 12848,
		CachedTokens: 58475, OutputTokens: 3254, Metered: true,
	}
	if len(usages) != 1 || !usageClose(usages[0], want) {
		t.Fatalf("usages = %+v, want exactly [%+v]", usages, want)
	}
}

// TestCopilotMeteredStamp: hosted (credits-metered) sessions mark every
// usage sample Metered so the engine records the credits as-is; BYOK
// sessions must not — their token-only samples still need the engine's
// token-priced fallback.
func TestCopilotMeteredStamp(t *testing.T) {
	nano := 2e9
	for _, metered := range []bool{true, false} {
		s := &copilotSession{
			metered:      metered,
			raw:          make(chan Event, 16),
			stop:         make(chan struct{}),
			pendingUsage: map[string]Usage{},
			meteredCalls: map[string]struct{}{},
			settled:      map[string]Usage{},
			getMetrics: func(context.Context) (*copilotrpc.UsageGetMetricsResult, error) {
				return &copilotrpc.UsageGetMetricsResult{
					ModelMetrics: map[string]copilotrpc.UsageMetricsModelMetric{
						"m": {TotalNanoAiu: &nano},
					},
				}, nil
			},
		}
		s.onEvent(copilot.SessionEvent{Data: &copilot.AssistantUsageData{Model: "m"}})
		s.onEvent(copilot.SessionEvent{Data: &copilot.SessionIdleData{}})
		for _, e := range collectUntilIdle(t, s) {
			if e.Kind == EventUsage && e.Usage.Metered != metered {
				t.Errorf("metered=%v session emitted usage with Metered=%v: %+v",
					metered, e.Usage.Metered, e.Usage)
			}
		}
	}
}

// TestCopilotUsageCostPrecedence checks the cost source precedence and the
// token folding in the AssistantUsageData mapping: the authoritative CAPI
// figure (nano-AIU → credits) wins over the Experimental Cost; Cost is used
// when CopilotUsage is absent; reasoning tokens fold into output; and cache
// read tokens are captured.
func TestCopilotUsageCostPrecedence(t *testing.T) {
	sess := func() *copilotSession {
		return &copilotSession{
			raw:          make(chan Event, 8),
			stop:         make(chan struct{}),
			pendingUsage: map[string]Usage{},
			meteredCalls: map[string]struct{}{},
		}
	}
	usageFrom := func(d *copilot.AssistantUsageData) Usage {
		s := sess()
		s.onEvent(copilot.SessionEvent{Data: d})
		select {
		case e := <-s.raw:
			if e.Kind != EventUsage {
				t.Fatalf("event kind = %v, want usage", e.Kind)
			}
			return e.Usage
		default:
			t.Fatal("no usage event emitted")
			return Usage{}
		}
	}
	f64 := func(v float64) *float64 { return &v }
	i64 := func(v int64) *int64 { return &v }

	// CopilotUsage.TotalNanoAiu wins over the Experimental Cost.
	u := usageFrom(&copilot.AssistantUsageData{
		Model:        "gpt-5-codex",
		Cost:         f64(9),
		CopilotUsage: &copilot.AssistantUsageCopilotUsage{TotalNanoAiu: 42e9},
	})
	if u.Credits != 42 {
		t.Errorf("credits = %v, want 42 (nano-AIU/1e9 over Cost)", u.Credits)
	}

	// no CopilotUsage → fall back to Cost.
	u = usageFrom(&copilot.AssistantUsageData{Model: "m", Cost: f64(7)})
	if u.Credits != 7 {
		t.Errorf("credits = %v, want 7 (Cost fallback)", u.Credits)
	}

	// a zero TotalNanoAiu is not authoritative — fall through to Cost.
	u = usageFrom(&copilot.AssistantUsageData{
		Model:        "m",
		Cost:         f64(3),
		CopilotUsage: &copilot.AssistantUsageCopilotUsage{TotalNanoAiu: 0},
	})
	if u.Credits != 3 {
		t.Errorf("credits = %v, want 3 (zero nano-AIU falls through to Cost)", u.Credits)
	}

	// neither cost source → 0 credits (token-priced downstream).
	u = usageFrom(&copilot.AssistantUsageData{Model: "m", InputTokens: i64(100)})
	if u.Credits != 0 {
		t.Errorf("credits = %v, want 0 (no cost source)", u.Credits)
	}

	// reasoning folds into output; cache reads split out of the input
	// count (the event's inputTokens aggregates them) so the per-call
	// path shares cumulativeUsage's convention.
	u = usageFrom(&copilot.AssistantUsageData{
		Model:           "m",
		InputTokens:     i64(1000),
		OutputTokens:    i64(200),
		ReasoningTokens: i64(50),
		CacheReadTokens: i64(300),
	})
	if u.InputTokens != 700 {
		t.Errorf("input = %d, want 700 (1000 minus 300 cache reads)", u.InputTokens)
	}
	if u.OutputTokens != 250 {
		t.Errorf("output = %d, want 250 (200 output + 50 reasoning)", u.OutputTokens)
	}
	if u.CachedTokens != 300 {
		t.Errorf("cached = %d, want 300 (cache read)", u.CachedTokens)
	}

	// a CLI reporting fresh-only input must not go negative on the split.
	u = usageFrom(&copilot.AssistantUsageData{
		Model:           "m",
		InputTokens:     i64(100),
		CacheReadTokens: i64(300),
	})
	if u.InputTokens != 0 {
		t.Errorf("input = %d, want 0 (clamped, not negative)", u.InputTokens)
	}
}

// A ReadOnly research session must never run on a backend that cannot
// structurally strip its write tools: copilot advertises
// ReadOnlyEnforce:false, so NewSession refuses instead of silently running
// read-write over the main checkout.
func TestCopilotRejectsReadOnly(t *testing.T) {
	c := &Copilot{}
	if _, err := c.NewSession(context.Background(), SessionOpts{WorkDir: t.TempDir(), ReadOnly: true}); err == nil ||
		!strings.Contains(err.Error(), "read-only") {
		t.Errorf("ReadOnly session error = %v, want a clear read-only rejection", err)
	}
}

// TestCopilotToolOverridesBuiltIn asserts that tools registered with the
// Copilot SDK have OverridesBuiltInTool = true. This prevents Copilot CLI's
// built-in tools (notably ask_user) from colliding with or shadowing gummi's
// client tools, which would cause ask_user invocations to stall indefinitely.
func TestCopilotToolOverridesBuiltIn(t *testing.T) {
	td := ToolDef{
		Name:        "ask_user",
		Description: "Ask question",
		Parameters:  map[string]any{"type": "object"},
	}
	tool := copilotTool(td, nil)
	if !tool.OverridesBuiltInTool {
		t.Error("copilotTool must set OverridesBuiltInTool = true so built-in tools like ask_user are overridden")
	}
	if !tool.SkipPermission {
		t.Error("copilotTool must set SkipPermission = true")
	}
	if tool.Name != td.Name || tool.Description != td.Description {
		t.Errorf("copilotTool metadata mismatch: got name=%q desc=%q", tool.Name, tool.Description)
	}
}

// Resuming replaces session creation rather than adding to it, so every
// field the create path sets has to be carried across. The ones that
// matter fail quietly: a resumed session without Tools cannot reach
// ask_user or the spec, and without SystemMessage it has no stage
// contract at all.
func TestCopilotResumeConfigCarriesTheCreateConfig(t *testing.T) {
	streaming := true
	credits := 42.0
	cfg := &copilot.CreateSessionOptions{
		Model:            "gpt-x",
		WorkingDirectory: "/w/FD-001",
		Events:           copilot.SessionEventOptions{Streaming: &streaming},
		SystemMessage:    &copilot.SystemMessageConfig{Content: "stage contract"},
		Tools:            copilot.SessionToolOptions{Definitions: []copilot.Tool{{Name: "ask_user"}}},
		Permissions:      copilot.SessionPermissionOptions{OnRequest: copilot.PermissionHandler.ApproveAll},
		Execution:        copilot.SessionExecutionOptions{Limits: &copilotrpc.SessionLimitsConfig{MaxAiCredits: &credits}},
		Skills:           copilot.SessionSkillOptions{Directories: []string{"/pack/a-skill"}},
	}
	rc := resumeConfigFrom(cfg)
	if rc.Model != cfg.Model || rc.WorkingDirectory != cfg.WorkingDirectory {
		t.Errorf("model/cwd not carried: %+v", rc)
	}
	if rc.Events.Streaming == nil || !*rc.Events.Streaming {
		t.Error("streaming not carried: a resumed session would look frozen")
	}
	if rc.SystemMessage == nil || rc.SystemMessage.Content != "stage contract" {
		t.Error("system message not carried: the resumed session has no stage contract")
	}
	if len(rc.Tools.Definitions) != 1 || rc.Tools.Definitions[0].Name != "ask_user" {
		t.Error("client tools not carried: the resumed session cannot reach gummi's tools")
	}
	if rc.Permissions.OnRequest == nil {
		t.Error("permission handler not carried: the resumed session would stall on approvals")
	}
	if rc.Execution.Limits == nil {
		t.Error("session limits not carried: the credit backstop is gone")
	}
	if len(rc.Skills.Directories) != 1 {
		t.Error("skill directories not carried: a resumed session loses the skill pack")
	}
}

// visionModelClient builds a *Copilot whose ListModels answers from a
// fixed table, without a live CLI (the SDK's OnListModels handler is
// consulted before any connection is needed).
func visionModelClient(models map[string]bool) *Copilot {
	client := copilot.NewClient(&copilot.ClientOptions{
		Mode: copilot.ModeCodingAgent,
		Models: copilot.ClientModelOptions{
			OnListModels: func(context.Context) ([]copilot.Model, error) {
				infos := make([]copilot.Model, 0, len(models))
				for id, vision := range models {
					v := vision
					infos = append(infos, copilot.Model{
						ID: id,
						Capabilities: copilot.ModelCapabilities{
							Supports: &copilot.ModelCapabilitiesSupports{Vision: &v},
						},
					})
				}
				return infos, nil
			},
		},
	})
	return &Copilot{client: client}
}

// TestResolveCopilotCLIPath verifies binary path resolution for the v2 SDK:
// explicit CLIPath wins, then COPILOT_CLI_PATH from the effective env, then
// "copilot" on PATH (v2 otherwise requires an embedded runtime bundle).
func TestResolveCopilotCLIPath(t *testing.T) {
	t.Setenv("COPILOT_CLI_PATH", "/env/copilot")
	if got := resolveCopilotCLIPath(CopilotOptions{CLIPath: "/opt/copilot"}); got != "/opt/copilot" {
		t.Errorf("explicit CLIPath = %q, want /opt/copilot", got)
	}
	if got := resolveCopilotCLIPath(CopilotOptions{}); got != "/env/copilot" {
		t.Errorf("inherited COPILOT_CLI_PATH = %q, want /env/copilot", got)
	}
	if got := resolveCopilotCLIPath(CopilotOptions{Env: []string{"COPILOT_CLI_PATH=/custom/copilot"}}); got != "/custom/copilot" {
		t.Errorf("custom env COPILOT_CLI_PATH = %q, want /custom/copilot", got)
	}
	if got := resolveCopilotCLIPath(CopilotOptions{Env: []string{"PATH=/usr/bin"}}); got != "copilot" {
		t.Errorf("custom env without COPILOT_CLI_PATH = %q, want copilot", got)
	}
	t.Setenv("COPILOT_CLI_PATH", "")
	if got := resolveCopilotCLIPath(CopilotOptions{}); got != "copilot" {
		t.Errorf("empty fallback = %q, want copilot", got)
	}
}

// TestCopilotSupportsImagesNilCapabilities verifies that a model with omitted
// capabilities.supports or vision fields is treated as non-vision without panicking.
func TestCopilotSupportsImagesNilCapabilities(t *testing.T) {
	client := copilot.NewClient(&copilot.ClientOptions{
		Mode: copilot.ModeCodingAgent,
		Models: copilot.ClientModelOptions{
			OnListModels: func(context.Context) ([]copilot.Model, error) {
				return []copilot.Model{
					{ID: "no-supports"},
					{ID: "nil-vision", Capabilities: copilot.ModelCapabilities{Supports: &copilot.ModelCapabilitiesSupports{}}},
				}, nil
			},
		},
	})
	c := &Copilot{client: client}
	for _, id := range []string{"no-supports", "nil-vision"} {
		ok, err := c.SupportsImages(context.Background(), id)
		if err != nil || ok {
			t.Errorf("SupportsImages(%q) = (%v, %v), want (false, nil)", id, ok, err)
		}
	}
}

// TestCopilotStartsOverStdioProtocolV4 exercises NewCopilot end-to-end with
// no explicit CLIPath (matching cmd/gummi): it must resolve "copilot" from
// PATH, spawn it over stdio rather than requiring an embedded runtime, and
// complete a protocol v4 connect handshake.
func TestCopilotStartsOverStdioProtocolV4(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skipf("python3 not available: %v", err)
	}
	dir := t.TempDir()
	fakeCLI := filepath.Join(dir, "copilot")
	script := `#!/usr/bin/env python3
import json, sys

def read_msg():
    headers = {}
    while True:
        line = sys.stdin.buffer.readline()
        if not line:
            return None
        if line in (b"\r\n", b"\n"):
            break
        k, _, v = line.decode("ascii").partition(":")
        headers[k.strip().lower()] = v.strip()
    n = int(headers.get("content-length", "0"))
    if n <= 0:
        return None
    return json.loads(sys.stdin.buffer.read(n).decode("utf-8"))

def write_msg(obj):
    data = json.dumps(obj).encode("utf-8")
    sys.stdout.buffer.write(f"Content-Length: {len(data)}\r\n\r\n".encode("ascii") + data)
    sys.stdout.buffer.flush()

while True:
    msg = read_msg()
    if msg is None:
        break
    method = msg.get("method")
    if method == "connect":
        write_msg({"jsonrpc": "2.0", "id": msg["id"], "result": {"ok": True, "protocolVersion": 4, "version": "fake"}})
    elif method == "models.list":
        write_msg({"jsonrpc": "2.0", "id": msg["id"], "result": {"models": [{"id": "gpt-5", "name": "GPT-5", "capabilities": {"supports": {"vision": True}}}]}})
    elif "id" in msg:
        write_msg({"jsonrpc": "2.0", "id": msg["id"], "result": {}})
`
	if err := os.WriteFile(fakeCLI, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("COPILOT_CLI_PATH", "")
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ag, err := NewCopilot(ctx, CopilotOptions{LogLevel: "error"})
	if err != nil {
		t.Fatalf("NewCopilot failed: %v", err)
	}
	defer ag.Close()

	ids, err := ag.ModelCatalog(ctx)
	if err != nil {
		t.Fatalf("ModelCatalog failed: %v", err)
	}
	if !slices.Equal(ids, []string{"gpt-5"}) {
		t.Errorf("ModelCatalog = %v, want [gpt-5]", ids)
	}
	vision, err := ag.SupportsImages(ctx, "gpt-5")
	if err != nil || !vision {
		t.Errorf("SupportsImages(gpt-5) = (%v, %v), want (true, nil)", vision, err)
	}
}

// TestCopilotSendTurnAttachments asserts that a turn's images become one
// SDK file attachment per image, named by path, alongside the prompt.
func TestCopilotSendTurnAttachments(t *testing.T) {
	var got copilot.MessageOptions
	s := &copilotSession{
		agent: visionModelClient(map[string]bool{"vision-model": true}),
		model: "vision-model",
		send: func(_ context.Context, opts copilot.MessageOptions) (string, error) {
			got = opts
			return "msg-1", nil
		},
	}
	err := s.SendTurn(context.Background(), Turn{
		Text:   "look at this",
		Images: []Image{{Path: "/tmp/shot.png", MediaType: "image/png"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Prompt != "look at this" {
		t.Errorf("prompt = %q", got.Prompt)
	}
	if len(got.Attachments) != 1 {
		t.Fatalf("attachments = %+v, want one", got.Attachments)
	}
	file, ok := got.Attachments[0].(*copilot.AttachmentFile)
	if !ok || file.Path != "/tmp/shot.png" {
		t.Errorf("attachment = %+v, want an AttachmentFile at /tmp/shot.png", got.Attachments[0])
	}
}

// TestCopilotSendTurnRefusesTextOnlyModel asserts that a model the CLI's
// model list reports without vision support refuses a turn's images
// before anything is sent.
func TestCopilotSendTurnRefusesTextOnlyModel(t *testing.T) {
	sent := false
	s := &copilotSession{
		agent: visionModelClient(map[string]bool{"text-model": false}),
		model: "text-model",
		send: func(context.Context, copilot.MessageOptions) (string, error) {
			sent = true
			return "", nil
		},
	}
	err := s.SendTurn(context.Background(), Turn{
		Text:   "look at this",
		Images: []Image{{Path: "/tmp/shot.png", MediaType: "image/png"}},
	})
	if !errors.Is(err, ErrImagesUnsupported) {
		t.Fatalf("err = %v, want ErrImagesUnsupported", err)
	}
	if sent {
		t.Error("SendTurn sent the turn despite the model's refusal")
	}
}

// TestCopilotSendTurnRefusesWhenModelLookupFails asserts that a failure in
// SupportsImages itself (the CLI's model list erroring, or the session's
// own model missing from it) is classified as ErrImagesUnsupported too —
// per SupportsImages' own doc comment, a model this session cannot even
// name cannot take a turn — so every caller that special-cases that error
// (kickoff's fallback, a live steer's undo) catches this case as well,
// rather than it surfacing as an ordinary failure.
func TestCopilotSendTurnRefusesWhenModelLookupFails(t *testing.T) {
	sent := false
	s := &copilotSession{
		agent: visionModelClient(map[string]bool{"some-other-model": true}),
		model: "unlisted-model",
		send: func(context.Context, copilot.MessageOptions) (string, error) {
			sent = true
			return "", nil
		},
	}
	err := s.SendTurn(context.Background(), Turn{
		Text:   "look at this",
		Images: []Image{{Path: "/tmp/shot.png", MediaType: "image/png"}},
	})
	if !errors.Is(err, ErrImagesUnsupported) {
		t.Fatalf("err = %v, want ErrImagesUnsupported", err)
	}
	if sent {
		t.Error("SendTurn sent the turn despite the failed model lookup")
	}
}
