package engine

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/mcp"
)

// waitConsultIdle polls a consult session until its current backend is no
// longer busy — waitBoardIdle's counterpart.
func waitConsultIdle(t *testing.T, c *ConsultSession) {
	t.Helper()
	deadline := time.After(testWaitTimeout)
	for {
		if !c.Snapshot().Busy {
			return
		}
		select {
		case <-deadline:
			t.Fatal("consult session never went idle")
		case <-time.After(5 * time.Millisecond):
		}
	}
}

// TestOpenConsultIdempotent: a second OpenConsult call for the same session
// returns the identical *ConsultSession rather than spawning a second
// backend — the "one per session ever asked" contract.
func TestOpenConsultIdempotent(t *testing.T) {
	r := recordingAgent()
	e := newEngine(t, r)
	f := freeformSession(1, "dark mode")

	c1, err := e.OpenConsult(context.Background(), f)
	if err != nil {
		t.Fatal(err)
	}
	c2, err := e.OpenConsult(context.Background(), f)
	if err != nil {
		t.Fatal(err)
	}
	if c1 != c2 {
		t.Fatalf("OpenConsult returned distinct sessions on the second call")
	}
	if r.count() != 1 {
		t.Errorf("backend spawned %d times, want 1", r.count())
	}
	if got := e.Consult(f.ID); got != c1 {
		t.Errorf("Consult(id) = %p, want the same session %p", got, c1)
	}
}

// TestConsultToolScopedToBoundCard: a card_status client-tool call from
// the consult session's own model — which the zero-parameter schema
// never lets name a different session — answers only for the session this
// session is bound to.
func TestConsultToolScopedToBoundSession(t *testing.T) {
	first := true
	ag := &agent.Fake{Responder: func(_ agent.SessionOpts, msg string) []agent.Event {
		if first {
			first = false
			return []agent.Event{
				{Kind: agent.EventClientToolCall, ToolCall: &agent.ToolCall{
					ID: "call-1", Name: boundInfoToolName, Args: json.RawMessage(`{}`),
				}},
			}
		}
		return []agent.Event{{Kind: agent.EventMessage, Text: "done"}, {Kind: agent.EventIdle}}
	}}
	ag.Caps = agent.Capabilities{ClientTools: true, UsageEvents: true, Interrupt: true}
	ws, store := newRepo(t)
	e := New(Config{Agents: singleAgent(ag), Store: store, Workspace: ws, Model: "m"})
	t.Cleanup(func() { e.Close() })
	ctx := context.Background()

	f := freeformSession(7, "consult me")
	createSession(t, store, f)

	c, err := e.OpenConsult(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Send(ctx, "how's it going?"); err != nil {
		t.Fatal(err)
	}

	type resolver interface {
		Resolved(string) (string, bool)
	}
	rs, ok := c.sess.agent().(resolver)
	if !ok {
		t.Fatal("fake session does not implement Resolved")
	}
	deadline := time.After(testWaitTimeout)
	var result string
	for {
		if got, done := rs.Resolved("call-1"); done {
			result = got
			break
		}
		select {
		case <-deadline:
			t.Fatal("card_status call never resolved")
		case <-time.After(5 * time.Millisecond):
		}
	}
	var item sessionStatusItem
	if err := json.Unmarshal([]byte(result), &item); err != nil {
		t.Fatalf("card_status result not the expected JSON: %v (%q)", err, result)
	}
	if item.ID != string(f.ID) {
		t.Errorf("card_status answered for %q, want the bound session %q", item.ID, f.ID)
	}
}

// TestConsultMCPToolsWiring: an MCPTools backend (claude/opencode
// shape — MCPTools true, ClientTools false) gets a session-scoped inbound MCP
// endpoint (MCPSockPath set, dialing --feature <id> mode) and no
// opts.Tools — the consult session's own capability branch.
func TestConsultMCPToolsWiring(t *testing.T) {
	r := &recorder{Fake: agent.NewFake("ok")}
	r.Caps = agent.Capabilities{MCPTools: true, UsageEvents: true, Interrupt: true}
	e := newEngine(t, r)
	f := freeformSession(3, "mcp consult")

	c, err := e.OpenConsult(context.Background(), f)
	if err != nil {
		t.Fatal(err)
	}
	opts := r.opts()
	if len(opts.Tools) != 0 {
		t.Errorf("an MCPTools backend must not get opts.Tools: %+v", opts.Tools)
	}
	if opts.MCPSockPath == "" {
		t.Fatalf("an MCPTools backend must get a session-scoped MCP endpoint: %+v", opts)
	}
	if opts.GummiSessionID != string(f.ID) {
		t.Errorf("FeatureID = %q, want %q", opts.GummiSessionID, f.ID)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
}

// TestConsultMCPEndpointServesCardStatus: a real dial against the
// per-open consult MCP endpoint (the same socket an MCPTools backend's
// `gummi __mcp --feature <id>` child would dial) lists exactly the
// read-only card_status tool and answers card_status for the bound session even though
// the zero-parameter schema gives the caller no id to pass.
func TestConsultMCPEndpointServesSessionStatus(t *testing.T) {
	e := newEngine(t, &fakeNoTools{agent.NewFake("")})
	ctx := context.Background()
	f := freeformSession(9, "endpoint check")
	createSession(t, e.cfg.Store, f)

	path, teardown, err := e.startConsultMCPEndpoint(ctx, f.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer teardown()

	c := dialSock(t, path)
	if r := c.hello(string(f.ID)); r["error"] != nil {
		t.Fatalf("hello error: %v", r["error"])
	}
	id := c.nextID()
	c.send(mcp.Request{JSONRPC: mcp.JSONRPC, ID: jsonRaw(id), Method: "list_tools"})
	resp := c.read(id)
	tools := resp["result"].(map[string]any)["tools"].([]any)
	want := []string{"session_info"}
	if len(tools) != len(want) {
		t.Fatalf("tools length = %d, want %d", len(tools), len(want))
	}
	for i, w := range want {
		if tools[i].(map[string]any)["name"] != w {
			t.Fatalf("tool[%d] = %v, want %s", i, tools[i].(map[string]any)["name"], w)
		}
	}

	callID := c.nextID()
	c.send(mcp.Request{
		JSONRPC: mcp.JSONRPC, ID: jsonRaw(callID), Method: "call_tool",
		Params: jsonRaw(`{"name":"session_info","args":{}}`),
	})
	callResp := c.read(callID)
	if callResp["error"] != nil {
		t.Fatalf("card_status call error: %v", callResp["error"])
	}
	result := callResp["result"].(map[string]any)["result"].(string)
	var item sessionStatusItem
	if err := json.Unmarshal([]byte(result), &item); err != nil {
		t.Fatalf("card_status result not JSON: %v (%s)", err, result)
	}
	if item.ID != string(f.ID) {
		t.Errorf("card_status answered for %q, want the bound session %q (schema carries no id argument)", item.ID, f.ID)
	}

	// a wrong-feature hello on a fresh connection is refused, the same
	// FeatureMismatch mcpEndpoint's own per-stage socket gives.
	other := dialSock(t, path)
	r := other.hello("FD-999")
	er, ok := r["error"].(map[string]any)
	if !ok {
		t.Fatalf("hello with wrong feature should error, got %v", r)
	}
	if int(er["code"].(float64)) != mcp.SessionMismatch {
		t.Fatalf("error code = %v, want %d", er["code"], mcp.SessionMismatch)
	}
}

// TestConsultSpendPersistedCapExempt: a large usage event lands in the
// feature's persisted spend (recordUsage, shared with the stage pump),
// but never trips exhaustion — a ConsultSession has no budget
// (SessionOpts.MaxCredits is always 0), so overBudget/exhaust are never
// even reachable from handleConsult.
func TestConsultSpendPersistedCapExempt(t *testing.T) {
	ag := &agent.Fake{Responder: func(_ agent.SessionOpts, msg string) []agent.Event {
		return []agent.Event{
			{Kind: agent.EventMessage, Text: "big answer"},
			{Kind: agent.EventUsage, Usage: agent.Usage{Credits: 10_000, OutputTokens: 500}},
			{Kind: agent.EventIdle},
		}
	}}
	ws, store := newRepo(t)
	e := New(Config{Agents: singleAgent(ag), Store: store, Workspace: ws, Model: "m", Persist: true})
	t.Cleanup(func() { e.Close() })
	ctx := context.Background()

	f := freeformSession(3, "envelope test")
	f.Budget.Envelope = 5 // a tiny envelope the same spend would blow through as a stage
	createSession(t, store, f)

	c, err := e.OpenConsult(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Send(ctx, "spend a lot, please"); err != nil {
		t.Fatal(err)
	}
	waitConsultIdle(t, c)

	got, err := store.GetSession(ctx, f.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Spend.Credits != 10_000 {
		t.Errorf("persisted spend = %v, want 10000 (recordUsage must fire for a consult turn)", got.Spend.Credits)
	}
	if c.Snapshot().Err != nil {
		t.Errorf("consult session errored: %v", c.Snapshot().Err)
	}
	// nothing about this ever raised a budget gate: no session exists in
	// e.live for this session (a consult session is never installed there),
	// so there is nothing for the envelope gate to have fired against.
	if liveConversation(e, f.ID) != nil {
		t.Errorf("a consult turn installed a session into e.live: %+v", liveConversation(e, f.ID).Snapshot())
	}
}

// TestConsultIdleTimeoutRespawnsWithCarryOver: once a consult session's
// backend idles out, it reports Live()==false and the next Send
// transparently respawns one whose opening context still carries every
// prior turn.
func TestConsultIdleTimeoutRespawnsWithCarryOver(t *testing.T) {
	ag := agent.NewFake("first reply")
	e := newEngine(t, ag)
	e.consultIdleTimeout = 10 * time.Millisecond
	f := freeformSession(4, "idle out")
	ctx := context.Background()

	c, err := e.OpenConsult(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Send(ctx, "first question"); err != nil {
		t.Fatal(err)
	}
	waitConsultIdle(t, c)
	firstSess := c.sess

	deadline := time.After(testWaitTimeout)
	for firstSess.Live() {
		select {
		case <-deadline:
			t.Fatal("consult backend never idled out")
		case <-time.After(5 * time.Millisecond):
		}
	}

	ag.Reply = "second reply"
	if err := c.Send(ctx, "second question"); err != nil {
		t.Fatal(err)
	}
	waitConsultIdle(t, c)

	if c.sess == firstSess {
		t.Fatal("Send did not respawn a fresh backend after the idle timeout")
	}
	snap := c.Snapshot()
	var sawFirst, sawSecond bool
	for _, m := range snap.Transcript {
		if m.Content == "first question" {
			sawFirst = true
		}
		if m.Content == "second question" {
			sawSecond = true
		}
	}
	if !sawFirst || !sawSecond {
		t.Fatalf("respawned session lost prior turns: %+v", snap.Transcript)
	}
}

// TestEngineCloseStopsConsultSessions: Close tears down every open
// consult session alongside e.live/e.workspace, and e.wg.Wait() (inside
// Close) returns — no goroutine leak.
func TestEngineCloseStopsConsultSessions(t *testing.T) {
	ag := agent.NewFake("hi")
	ws, store := newRepo(t)
	e := New(Config{Agents: singleAgent(ag), Store: store, Workspace: ws, Model: "m"})
	f := freeformSession(5, "closing time")

	c, err := e.OpenConsult(context.Background(), f)
	if err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	go func() { defer close(done); _ = e.Close() }()
	select {
	case <-done:
	case <-time.After(testWaitTimeout):
		t.Fatal("Close did not return — a consult session's goroutine leaked")
	}

	if c.Snapshot().Busy {
		t.Error("consult session still busy after Close")
	}
	if e.Consult(f.ID) != nil {
		t.Error("Consult(id) still resolves a session after Close")
	}
}

// TestSessionLiveNilAndZeroValueReportFalse covers the nil-receiver
// case (sessionFor returning nil) and a freshly zero-valued Session
// (never attached — the "restored after a restart" shape, minus the
// store round-trip session_test.go's restore tests already cover).
func TestSessionLiveNilAndZeroValueReportFalse(t *testing.T) {
	var nilSess *Conversation
	if nilSess.Live() {
		t.Error("a nil *Session reports Live() == true")
	}
	restored := &Conversation{state: StateInteractive} // no agentSess: exactly Attach's "restored, no agent" shape
	if restored.Live() {
		t.Error("a restored session with no agent handle reports Live() == true")
	}
}

// TestSessionTakesImagesChecksTheConsultPath: an idle workflow session's
// prose line goes to its consult session — the one already open if there
// is one, otherwise the one a first consult send would open — so the
// composer's attach control answers for that session's capability, not
// only for a live stage session's. A consult session that has never been
// opened is answered structurally (nothing is spawned to ask): the
// backend its open would resolve. A goal takes no turns at all — its
// notes ride the lead's next turn — so it is false whatever the backend
// can do.
func TestSessionTakesImagesChecksTheConsultPath(t *testing.T) {
	ctx := context.Background()
	for _, images := range []bool{true, false} {
		ag := agent.NewFake("ack")
		ag.Caps.Images = images
		unregister := agent.RegisterCapabilities("fake", ag.Caps)
		ws, store := newRepo(t)
		e := New(Config{Agents: singleAgent(ag), Store: store, Workspace: ws, Model: "m"})
		t.Cleanup(func() { e.Close() })

		f := freeformSession(7, "why does the sync flake")
		createSession(t, store, f)

		// idle, nothing opened yet: the consult a first send would spawn,
		// answered structurally
		if got := e.SessionTakesImages(ctx, f.ID); got != images {
			t.Errorf("SessionTakesImages = %v on an idle session with no consult yet, want %v", got, images)
		}

		// opened: its own session answers
		c, err := e.OpenConsult(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		if got := e.SessionTakesImages(ctx, f.ID); got != images {
			t.Errorf("SessionTakesImages = %v with the consult session open, want %v", got, images)
		}
		_ = c
		unregister()
	}

	// a goal: no turn for it to take
	gid, _ := domain.NewID(domain.KindGoal, 1)
	g := domain.Session{ID: gid, Num: 1, Kind: domain.KindGoal, Title: "an objective", Slug: "an-objective", Stage: domain.StagePlan, CreatedAt: time.Now(), UpdatedAt: time.Now()}
	ws, store := newRepo(t)
	ag := agent.NewFake("ack")
	ag.Caps.Images = true
	unregister := agent.RegisterCapabilities("fake", ag.Caps)
	defer unregister()
	e := New(Config{Agents: singleAgent(ag), Store: store, Workspace: ws, Model: "m"})
	t.Cleanup(func() { e.Close() })
	createSession(t, store, g)
	if e.SessionTakesImages(ctx, g.ID) {
		t.Errorf("SessionTakesImages = true on a goal session, want false: a goal's notes ride its lead's next turn")
	}
}

// TestConsultReadOnlyWhereTheBackendCanEnforceIt: a consult runs in the
// shared workspace, so on a backend that can
// strip its write tools (ReadOnlyEnforce) it is spawned ReadOnly — and
// still gets its session tools over MCP. On a backend that cannot, it still
// opens, read-write, and carries the notice the faces show beside it
// instead of a read-only claim it cannot keep.
func TestConsultReadOnlyWhereTheBackendCanEnforceIt(t *testing.T) {
	for _, tc := range []struct {
		name     string
		caps     agent.Capabilities
		readOnly bool
		notice   string
	}{
		{"enforcing", agent.Capabilities{MCPTools: true, ReadOnlyEnforce: true}, true, ""},
		{"not enforcing", agent.Capabilities{MCPTools: true}, false, ConsultNotice("fake")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []agent.SessionOpts
			ag := &agent.Fake{Caps: tc.caps, OnNewSession: func(o agent.SessionOpts) { got = append(got, o) }}
			e := newEngine(t, ag)
			f := freeformSession(1, "dark mode")

			c, err := e.OpenConsult(context.Background(), f)
			if err != nil {
				t.Fatalf("OpenConsult: %v", err)
			}
			if len(got) != 1 {
				t.Fatalf("backend spawned %d sessions, want 1", len(got))
			}
			if got[0].ReadOnly != tc.readOnly {
				t.Errorf("ReadOnly = %v, want %v", got[0].ReadOnly, tc.readOnly)
			}
			if got[0].MCPSockPath == "" || got[0].GummiSessionID != string(f.ID) {
				t.Errorf("consult lost its session tools: MCPSockPath=%q FeatureID=%q", got[0].MCPSockPath, got[0].GummiSessionID)
			}
			if c.Notice() != tc.notice {
				t.Errorf("Notice() = %q, want %q", c.Notice(), tc.notice)
			}
		})
	}
}
