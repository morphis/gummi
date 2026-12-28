package engine

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/state"
)

// fixedNow is a deterministic clock for spec-capture marker dates.
// askArgs builds an ask_user tool-call argument blob.
func askArgs(t *testing.T, a Ask) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// clientToolFake advertises ClientTools and, on its first turn, emits an
// ask_user client-tool call instead of finishing.
func clientToolFake(args json.RawMessage) *agent.Fake {
	f := agent.NewFake("")
	f.Caps = agent.Capabilities{ClientTools: true, Interrupt: true, UsageEvents: true}
	first := true
	f.Responder = func(_ agent.SessionOpts, msg string) []agent.Event {
		if first {
			first = false
			return []agent.Event{
				{Kind: agent.EventClientToolCall, ToolCall: &agent.ToolCall{ID: "call-1", Name: "ask_user", Args: args}},
			}
		}
		return []agent.Event{{Kind: agent.EventMessage, Text: "done: " + msg}, {Kind: agent.EventIdle}}
	}
	return f
}

func TestAskUserSurfacesAndResolves(t *testing.T) {
	args := askArgs(t, Ask{
		ChangesSection: "Problem",
		Question:       "Persist where?",
		Options:        []AskOption{{Label: "per-device"}, {Label: "synced"}},
	})
	ag := clientToolFake(args)
	e := newEngine(t, ag)
	ctx := context.Background()

	s := attach(t, e, freeformSession(1, "Dark mode"))
	// the kickoff turn triggers the ask
	waitFor(t, e, EventQuestion)

	snap := s.Snapshot()
	if snap.PendingAsk == nil || snap.PendingAsk.Question != "Persist where?" {
		t.Fatalf("pending ask not surfaced: %+v", snap.PendingAsk)
	}
	if snap.Busy {
		t.Error("session should not be busy while waiting on the user")
	}

	// answering resolves the blocked tool call and records the choice.
	// (A real backend resumes the same turn to idle; the Fake models the
	// resolve synchronously, so no idle follows here.)
	if err := e.Answer(ctx, "FF-001", "per-device"); err != nil {
		t.Fatal(err)
	}

	if s.Snapshot().PendingAsk != nil {
		t.Error("pending ask not cleared after answer")
	}
	// the fake session recorded what gummi resolved the call with
	type resolver interface {
		Resolved(string) (string, bool)
	}
	if r, ok := s.agent().(resolver); ok {
		if got, _ := r.Resolved("call-1"); got != "per-device" {
			t.Errorf("resolved with %q, want per-device", got)
		}
	} else {
		t.Fatal("fake session is not a resolver")
	}
	// the answer is in the transcript as a user turn
	found := false
	for _, m := range s.Snapshot().Transcript {
		if m.Author == AuthorUser && m.Content == "per-device" {
			found = true
		}
	}
	if !found {
		t.Errorf("answer not recorded in transcript: %+v", s.Snapshot().Transcript)
	}
}

func TestParallelAsksBounceExtras(t *testing.T) {
	// the model fires two ask_user calls in one turn (parallel tool
	// calls). The first becomes the pending question; the second must be
	// bounced with an immediate result — displacing the first would
	// orphan its blocked tool handler and hang the turn forever.
	q1 := askArgs(t, Ask{ChangesSection: "Problem", Question: "Persist where?", Options: []AskOption{{Label: "per-device"}, {Label: "synced"}}})
	q2 := askArgs(t, Ask{ChangesSection: "Problem", Question: "Which theme default?", Options: []AskOption{{Label: "system"}, {Label: "dark"}}})
	ag := agent.NewFake("")
	ag.Caps = agent.Capabilities{ClientTools: true, Interrupt: true}
	first := true
	ag.Responder = func(_ agent.SessionOpts, _ string) []agent.Event {
		if first {
			first = false
			return []agent.Event{
				{Kind: agent.EventClientToolCall, ToolCall: &agent.ToolCall{ID: "call-1", Name: "ask_user", Args: q1}},
				{Kind: agent.EventClientToolCall, ToolCall: &agent.ToolCall{ID: "call-2", Name: "ask_user", Args: q2}},
			}
		}
		return []agent.Event{{Kind: agent.EventIdle}}
	}
	e := newEngine(t, ag)
	ctx := context.Background()

	s := attach(t, e, freeformSession(1, "Dark mode"))
	waitFor(t, e, EventQuestion)

	// the first ask is the open question; the second was not allowed to
	// displace it
	snap := s.Snapshot()
	if snap.PendingAsk == nil || snap.PendingAsk.Question != "Persist where?" {
		t.Fatalf("pending ask = %+v, want the first question", snap.PendingAsk)
	}

	type resolver interface {
		Resolved(string) (string, bool)
	}
	r, ok := s.agent().(resolver)
	if !ok {
		t.Fatal("fake session is not a resolver")
	}
	// the second call was bounced with an immediate result so its handler
	// never hangs (poll: the pump may still be delivering call-2)
	deadline := time.Now().Add(2 * time.Second)
	for {
		if got, done := r.Resolved("call-2"); done {
			if !strings.Contains(got, "one question at a time") {
				t.Errorf("second ask bounced with %q, want a one-question-at-a-time nudge", got)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("second ask never bounced")
		}
		time.Sleep(5 * time.Millisecond)
	}

	// answering resolves the first call — the one the picker showed
	if err := e.Answer(ctx, "FF-001", "per-device"); err != nil {
		t.Fatal(err)
	}
	if got, done := r.Resolved("call-1"); !done || got != "per-device" {
		t.Errorf("first ask resolved with %q done=%v, want per-device", got, done)
	}
	if s.Snapshot().PendingAsk != nil {
		t.Error("pending ask not cleared after answer")
	}
}

func TestConventionAskPath(t *testing.T) {
	// a backend WITHOUT client tools emits a gummi-ask fenced block
	block := "Here's my question.\n```gummi-ask\n" +
		`{"changes_section":"Problem","question":"Persist where?","options":[{"label":"per-device"},{"label":"synced"}]}` +
		"\n```"
	ag := agent.NewFake(block)
	ag.Caps = agent.Capabilities{} // no ClientTools
	e := newEngine(t, ag)
	ctx := context.Background()

	s := attach(t, e, freeformSession(1, "Dark mode"))
	waitFor(t, e, EventQuestion)

	snap := s.Snapshot()
	if snap.PendingAsk == nil || snap.PendingAsk.Question != "Persist where?" {
		t.Fatalf("convention ask not parsed: %+v", snap.PendingAsk)
	}
	// the block is stripped from the visible message
	last, _ := s.lastAssistant()
	if strings.Contains(last, "gummi-ask") {
		t.Errorf("ask block not stripped from transcript: %q", last)
	}
	// answering a convention ask delivers it as the next turn
	if err := e.Answer(ctx, "FF-001", "synced"); err != nil {
		t.Fatal(err)
	}
}

func TestConventionAskOnChildRoutesToParent(t *testing.T) {
	block := "Need input.\n```gummi-ask\n" +
		`{"question":"Which port?","options":[{"label":"8080"},{"label":"9090"}]}` +
		"\n```"
	ag := agent.NewFake("")
	ag.Caps = agent.Capabilities{} // no ClientTools
	ag.Responder = func(opts agent.SessionOpts, msg string) []agent.Event {
		if strings.Contains(msg, "start child") {
			return []agent.Event{{Kind: agent.EventMessage, Text: block}, {Kind: agent.EventIdle}}
		}
		return []agent.Event{{Kind: agent.EventMessage, Text: "ack"}, {Kind: agent.EventIdle}}
	}
	e := newEngine(t, ag)
	ctx := context.Background()

	parent := freeformSession(1, "Parent")
	child := freeformSession(2, "Child")
	child.Child = domain.ChildLink{Of: parent.ID}
	seedSession(t, e, parent)
	seedSession(t, e, child)
	if err := e.cfg.Store.RecordDispatch(ctx, state.Dispatch{
		Session: child.ID, Agent: parent.ID, CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}

	ffParent, err := e.OpenFreeform(ctx, parent)
	if err != nil {
		t.Fatal(err)
	}
	ffChild, err := e.OpenFreeform(ctx, child)
	if err != nil {
		t.Fatal(err)
	}
	if err := ffChild.SendTurn(ctx, "start child", nil); err != nil {
		t.Fatal(err)
	}

	deadline := time.After(testWaitTimeout)
	for ffChild.Snapshot().PendingAsk == nil {
		select {
		case ev := <-e.Events():
			if ev.Session == child.ID && ev.Kind == EventQuestion {
				t.Fatalf("child convention ask must not emit EventQuestion directly")
			}
		case <-deadline:
			t.Fatal("child convention ask never became pending")
		}
	}

	// No human-facing decision_open row should be written for the child.
	open, err := e.cfg.Store.OpenDecisions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(open[child.ID]) != 0 {
		t.Fatalf("OpenDecisions[%s] = %+v, want none while parent is open", child.ID, open[child.ID])
	}

	// Parent should be woken with the child's question.
	parentDeadline := time.After(testWaitTimeout)
	for {
		woke := false
		for _, m := range ffParent.Snapshot().Transcript {
			if strings.Contains(m.Content, "Which port?") {
				woke = true
				break
			}
		}
		if woke {
			break
		}
		select {
		case ev := <-e.Events():
			if ev.Session == child.ID && ev.Kind == EventQuestion {
				t.Fatalf("child convention ask must not emit EventQuestion directly")
			}
		case <-parentDeadline:
			t.Fatalf("parent was not woken with child's convention ask; transcript = %+v", ffParent.Snapshot().Transcript)
		}
	}
}

// toolCallFake advertises client tools and, on its first turn, emits a
// single client-tool call with the given name/args, then idles.
func toolCallFake(name string, args json.RawMessage) *agent.Fake {
	f := agent.NewFake("")
	f.Caps = agent.Capabilities{ClientTools: true, Interrupt: true}
	first := true
	f.Responder = func(_ agent.SessionOpts, _ string) []agent.Event {
		if first {
			first = false
			return []agent.Event{
				{Kind: agent.EventClientToolCall, ToolCall: &agent.ToolCall{ID: "c1", Name: name, Args: args}},
				{Kind: agent.EventIdle},
			}
		}
		return []agent.Event{{Kind: agent.EventIdle}}
	}
	return f
}

func TestUnknownClientToolAutoResolves(t *testing.T) {
	ag := agent.NewFake("")
	ag.Caps = agent.Capabilities{ClientTools: true, Interrupt: true}
	ag.Responder = func(_ agent.SessionOpts, _ string) []agent.Event {
		return []agent.Event{
			{Kind: agent.EventClientToolCall, ToolCall: &agent.ToolCall{ID: "c1", Name: "mystery", Args: json.RawMessage(`{}`)}},
			{Kind: agent.EventIdle},
		}
	}
	e := newEngine(t, ag)
	s := attach(t, e, freeformSession(1, "x"))
	waitTurn(t, e)
	// an unknown tool never becomes a pending question
	if s.Snapshot().PendingAsk != nil {
		t.Error("unknown tool surfaced as a question")
	}
	type resolver interface {
		Resolved(string) (string, bool)
	}
	if r, ok := s.agent().(resolver); ok {
		if got, done := r.Resolved("c1"); !done || !strings.Contains(got, "unknown tool") {
			t.Errorf("unknown tool not auto-resolved: %q done=%v", got, done)
		}
	}
}

type toolResolver interface {
	Resolved(string) (string, bool)
}

// TestAnswerAbandonedResolverMustNotReturnNilSilently locks the Answer
// contract for an MCP-bridged ask whose resolver waiter is gone: the
// answer must either reach the agent (a turn is issued) or come back as a
// non-nil error with the pending question restored — never a nil success
// with the answer consumed into a buffer nobody reads. It exercises the
// real production void — a waiter that was marked live and then gave up
// (its backend went away) while its resolver is still registered with an
// empty buffer — through the same liveness machinery DispatchClientTool
// uses, plus the defensive buffer-full arm.
func TestAnswerAbandonedResolverMustNotReturnNilSilently(t *testing.T) {
	ctx := context.Background()
	f := freeformSession(1, "Dark mode")

	run := func(t *testing.T, abandon func(s *Conversation)) {
		e := newEngine(t, agent.NewFake("ack"))
		s := attach(t, e, f)
		// The kickoff turn has to end first: one that ends with the
		// question already open cuts it loose from its call, and the
		// answer then goes out as a turn.
		waitFor(t, e, EventStarted)
		waitTurn(t, e)
		s.setPendingAsk(&Ask{
			CallID:   "mcp-1",
			Question: "Persist where?",
			Options:  []AskOption{{Label: "per-device"}, {Label: "synced"}},
		})
		s.registerResolver("mcp-1")
		abandon(s)
		if err := e.Answer(ctx, f.ID, "per-device"); err == nil {
			t.Fatal("Answer returned nil with no live waiter; want a non-nil error")
		}
		if s.Snapshot().PendingAsk == nil {
			t.Error("pending ask not restored after a failed delivery")
		}
	}

	t.Run("buffered-into-the-void", func(t *testing.T) {
		// the exact reported shape: the waiter was marked live by the MCP
		// dispatch (registerResolver + markResolverWaiting, the path
		// DispatchClientTool uses), then its select gave up — ctx.Done,
		// backend gone — which clears the liveness flag while leaving the
		// resolver registered with an empty buffer. Answer must not drop
		// the answer into that unread buffer and claim success.
		run(t, func(s *Conversation) {
			s.markResolverWaiting("mcp-1")
			s.clearResolverWaiting("mcp-1")
		})
	})

	t.Run("default-arm-silent-drop", func(t *testing.T) {
		// a live waiter whose buffer is already full forces the drop arm
		run(t, func(s *Conversation) {
			s.markResolverWaiting("mcp-1")
			s.mu.Lock()
			waiter := s.resolvers["mcp-1"]
			s.mu.Unlock()
			waiter <- "stale" // fill the capacity-1 buffer
		})
	})
}

// TestParseAskRejectsUnlabelledOption is 0b's root fix. The option label
// is the answer text the picker delivers, so an unlabelled option is an
// answer that cannot be given: it rendered as a blank row, enter resolved
// it to "", and the session parked forever on an unanswerable question. The
// call is refused at the boundary instead, where the agent still gets an
// error it can correct.
func TestParseAskRejectsUnlabelledOption(t *testing.T) {
	for _, body := range []string{
		`{"changes_section":"Problem","question":"which?","options":[{"label":"","detail":"no label"}]}`,
		`{"changes_section":"Problem","question":"which?","options":[{"label":"ok"},{"label":"   "}]}`,
		`{"changes_section":"Problem","question":"which?","options":[{"detail":"only a detail"}]}`,
	} {
		if _, err := parseAsk("c1", json.RawMessage(body)); err == nil {
			t.Errorf("parseAsk(%s) = nil error, want a rejection", body)
		}
	}
	// the well-formed case still parses
	if _, err := parseAsk("c1", json.RawMessage(`{"changes_section":"Problem","question":"which?","options":[{"label":"yes"}]}`)); err != nil {
		t.Errorf("a well-formed ask was rejected: %v", err)
	}
}

// TestParseAskAcceptsBareStringOptions: an option sent as a bare string
// is its own label. The demo agent asked this way and the engine bounced
// the call with a tool error, so the agent carried on and no picker was
// ever drawn — a question the person never saw is worse than one with
// a thin option, which is why the boundary tolerates the shape.
func TestParseAskAcceptsBareStringOptions(t *testing.T) {
	body := `{"changes_section":"Problem","question":"leave -c D alone?","options":["Leave it (recommended)",{"label":"Guard it","detail":"same guard"}]}`
	a, err := parseAsk("c1", json.RawMessage(body))
	if err != nil {
		t.Fatalf("parseAsk rejected bare string options: %v", err)
	}
	want := []AskOption{{Label: "Leave it (recommended)"}, {Label: "Guard it", Detail: "same guard"}}
	if len(a.Options) != len(want) {
		t.Fatalf("options = %+v, want %+v", a.Options, want)
	}
	for i := range want {
		if a.Options[i] != want[i] {
			t.Errorf("option %d = %+v, want %+v", i, a.Options[i], want[i])
		}
	}
	if got := RecommendedOption(a); got != "Leave it (recommended)" {
		t.Errorf("RecommendedOption = %q", got)
	}
	// a blank string is still an unlabelled option
	if _, err := parseAsk("c1", json.RawMessage(`{"changes_section":"Problem","question":"q","options":["  "]}`)); err == nil {
		t.Errorf("a blank string option was accepted")
	}
}

// TestGateAskOptionsAreGummisNotTheModels: a gate's options are replaced
// with gummi's own, whatever the model sent. What "yes" means at a gate
// has to be reliable, and a model-authored option list is not — so the
// model writes the sentence and the anchor, and gummi writes the choices.
func TestGateAskOptionsAreGummisNotTheModels(t *testing.T) {
	body := `{"changes_section":"Problem","question":"ship it?","gate":true,"spec_anchor":"the plan",
		"options":[{"label":"ok"},{"label":"lgtm"},{"label":"YOLO"}],
		"multi_select":true}`
	a, err := parseAsk("c1", json.RawMessage(body))
	if err != nil {
		t.Fatalf("parseAsk: %v", err)
	}
	if len(a.Options) != 2 || a.Options[0].Label != GateAdvanceLabel {
		t.Fatalf("gate options = %+v, want gummi's own with %q first", a.Options, GateAdvanceLabel)
	}
	// the model's own words survive where they are the model's to write
	if a.Question != "ship it?" || a.SpecAnchor != "the plan" {
		t.Errorf("gate lost the model's question or anchor: %+v", a)
	}
	// and the shape gummi depends on is forced
	if a.MultiPick {
		t.Error("a gate must not be multi-select — it is one crossing")
	}

	// an ordinary ask is untouched
	plain, err := parseAsk("c2", json.RawMessage(`{"changes_section":"Problem","question":"which?","options":[{"label":"a"},{"label":"b"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if plain.Gate || len(plain.Options) != 2 || plain.Options[0].Label != "a" {
		t.Errorf("a non-gate ask was rewritten: %+v", plain)
	}
}

// resolveNow prefers a registered resolver over the backend's ToolResolver,
// and DispatchClientTool's ask_user blocks until Answer delivers.
func TestDispatchClientToolAskUserAndPrecedence(t *testing.T) {
	e := newEngine(t, toolCallFake("", nil))
	f := freeformSession(1, "Dark mode")
	seedSession(t, e, f)
	s := attach(t, e, f)
	_, isResolver := s.agent().(toolResolver)
	if !isResolver {
		t.Fatal("callFake session should be a resolver for the precedence test")
	}
	// the kickoff turn ends first, or its idle reads as a turn that ended
	// with the ask below still open (see TestDispatchClientToolContextCancel)
	waitTurn(t, e)
	type dcall struct {
		out string
		err error
	}
	done := make(chan dcall, 1)
	go func() {
		out, derr := e.DispatchClientTool(context.Background(), s, "ask_user",
			json.RawMessage(`{"changes_section":"Problem","question":"theme?","options":[{"label":"dark"}]}`))
		done <- dcall{out, derr}
	}()
	deadline := time.After(testWaitTimeout)
	for s.Snapshot().PendingAsk == nil {
		select {
		case <-deadline:
			t.Fatal("ask never became pending")
		case <-time.After(5 * time.Millisecond):
		}
	}
	if err := e.Answer(context.Background(), f.ID, "dark"); err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-done:
		if r.err != nil || r.out != "dark" {
			t.Fatalf("ask_user dispatch = %q, %v; want dark, nil", r.out, r.err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("ask_user dispatch never resolved")
	}
}

// A canceled dispatch returns ctx.Err and drains its resolver entry, so a
// late answer after the caller gave up is a no-op, not an orphaned waiter.
func TestDispatchClientToolContextCancel(t *testing.T) {
	e := newEngine(t, agent.NewFake("ack"))
	f := freeformSession(1, "Dark mode")
	seedSession(t, e, f)
	s := attach(t, e, f)
	// the kickoff turn ends first: an ask raised while it is still running
	// would be one its idle leaves open, and the outlived path releases
	// the dispatch with a reply instead of letting the cancel reach it
	waitTurn(t, e)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, derr := e.DispatchClientTool(ctx, s, "ask_user",
			json.RawMessage(`{"changes_section":"Problem","question":"q","options":[{"label":"a"}]}`))
		done <- derr
	}()
	deadline := time.After(testWaitTimeout)
	for s.Snapshot().PendingAsk == nil {
		select {
		case <-deadline:
			t.Fatal("ask never became pending")
		case <-time.After(5 * time.Millisecond):
		}
	}
	cancel()
	select {
	case err := <-done:
		if err != context.Canceled {
			t.Fatalf("dispatch err = %v, want context.Canceled", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("canceled dispatch never returned")
	}
	if got := s.resolverCount(); got != 0 {
		t.Errorf("canceled dispatch left %d resolver entries", got)
	}
}

// TestDispatchClientToolSwarmMemberStop verifies swarm_member_stop routes
// through handleSwarmTool instead of returning "unknown tool".
func TestDispatchClientToolSwarmMemberStop(t *testing.T) {
	e := newEngine(t, agent.NewFake("ack"))
	f := freeformSession(1, "Swarm coord")
	seedSession(t, e, f)
	s := attach(t, e, f)
	waitTurn(t, e)
	res, err := e.DispatchClientTool(context.Background(), s, swarmMemberStopToolName, json.RawMessage(`{"name":"worker"}`))
	if err != nil {
		t.Fatalf("dispatch err = %v", err)
	}
	if strings.Contains(res, "unknown tool") {
		t.Fatalf("swarm_member_stop was rejected as unknown tool: %q", res)
	}
}

// TestDispatchClientToolTeamworkP1Tools verifies teamwork_milestone_add and
// teamwork_note_append route through handleTeamworkTool instead of returning
// "unknown tool".
func TestDispatchClientToolTeamworkP1Tools(t *testing.T) {
	e := newEngine(t, agent.NewFake("ack"))
	f := freeformSession(1, "Sentinel")
	seedSession(t, e, f)
	s := attach(t, e, f)
	waitTurn(t, e)
	for _, tc := range []struct {
		name string
		args string
	}{
		{teamworkMilestoneAddToolName, `{"title":"M1"}`},
		{teamworkNoteAppendToolName, `{"file":"knowledge","entry":"fact"}`},
	} {
		res, err := e.DispatchClientTool(context.Background(), s, tc.name, json.RawMessage(tc.args))
		if err != nil {
			t.Fatalf("%s dispatch err = %v", tc.name, err)
		}
		if strings.Contains(res, "unknown tool") {
			t.Fatalf("%s was rejected as unknown tool: %q", tc.name, res)
		}
	}
}

// seedSession stores f, once, for a test whose engine has not seen it yet.
func seedSession(t *testing.T, e *Engine, f domain.Session) {
	t.Helper()
	if _, err := e.cfg.Store.GetSession(context.Background(), f.ID); err != nil {
		createSession(t, e.cfg.Store, f)
	}
}
