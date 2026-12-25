package engine

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/domain"
)

// orchestraFake answers every session's turns, recording each by the session it
// was sent to. A session whose prompt says [ask] asks one question on its
// first turn and ends the turn once it is answered.
type orchestraFake struct {
	*agent.Fake
	mu    sync.Mutex
	turns map[string][]string
	asked map[string]bool
}

func newOrchestraFake() *orchestraFake {
	o := &orchestraFake{Fake: agent.NewFake(""), turns: map[string][]string{}, asked: map[string]bool{}}
	o.Caps = agent.Capabilities{ClientTools: true, Interrupt: true, UsageEvents: true}
	o.Responder = func(opts agent.SessionOpts, msg string) []agent.Event {
		o.mu.Lock()
		o.turns[opts.GummiSessionID] = append(o.turns[opts.GummiSessionID], msg)
		ask := strings.Contains(msg, "[ask]") && !o.asked[opts.GummiSessionID]
		if ask {
			o.asked[opts.GummiSessionID] = true
		}
		o.mu.Unlock()
		if ask {
			args, _ := json.Marshal(Ask{Question: "Which flag?", Options: []AskOption{{Label: "fast"}, {Label: "safe"}}})
			return []agent.Event{{Kind: agent.EventClientToolCall, ToolCall: &agent.ToolCall{ID: "call-1", Name: "ask_user", Args: args}}}
		}
		return []agent.Event{{Kind: agent.EventMessage, Text: "done"}, {Kind: agent.EventIdle}}
	}
	o.OnResolve = func(_, result string) []agent.Event {
		return []agent.Event{{Kind: agent.EventMessage, Text: "went with " + result}, {Kind: agent.EventIdle}}
	}
	return o
}

func (o *orchestraFake) turnsOf(id domain.SessionID) []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]string(nil), o.turns[string(id)]...)
}

// waitTurn waits for a turn sent to id that holds want.
func (o *orchestraFake) waitTurn(t *testing.T, id domain.SessionID, want string) {
	t.Helper()
	deadline := time.Now().Add(testWaitTimeout)
	for time.Now().Before(deadline) {
		for _, m := range o.turnsOf(id) {
			if strings.Contains(m, want) {
				return
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("%s was never sent a turn holding %q; it was sent %q", id, want, o.turnsOf(id))
}

// orchestraEngine is an engine with one agent, FF-001 — a session that is
// no child — with an envelope of $20.
func orchestraEngine(t *testing.T) (*Engine, *orchestraFake, domain.Session) {
	t.Helper()
	ag := newOrchestraFake()
	e := newEngine(t, ag)
	f := freeformSession(1, "keep CI green")
	f.Budget.Envelope = 20
	createSession(t, e.cfg.Store, f)
	return e, ag, f
}

func jsonArgs(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func startArgs(t *testing.T, prompt string, envelope int) json.RawMessage {
	return jsonArgs(t, map[string]any{"prompt": prompt, "title": "fix the flake", "envelope": envelope})
}

// startedChild reads the one session the agent started.
func startedChild(t *testing.T, e *Engine, agentID domain.SessionID) domain.Session {
	t.Helper()
	ds, err := e.cfg.Store.Dispatched(context.Background(), agentID)
	if err != nil || len(ds) != 1 {
		t.Fatalf("the agent started %d sessions (%v), want 1", len(ds), err)
	}
	f, err := e.cfg.Store.GetSession(context.Background(), ds[0].Session)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestAnAgentStartsASessionOnlyUnderTheAllowance(t *testing.T) {
	e, ag, agentSession := orchestraEngine(t)
	ctx := context.Background()

	// a session may start sessions from the moment it exists
	if !e.MayStartSessions(ctx, agentSession.ID) {
		t.Fatal("a new session does not have the allowance to start sessions")
	}
	if err := e.SetMayStartSessions(ctx, agentSession.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := e.sessionStartText(ctx, agentSession, startArgs(t, "fix the flaky test", 5)); err == nil ||
		!strings.Contains(err.Error(), "turned off this agent's allowance to start sessions") {
		t.Fatalf("a start with the allowance turned off = %v, want it refused", err)
	}
	if ds, _ := e.cfg.Store.Dispatched(ctx, agentSession.ID); len(ds) != 0 {
		t.Fatalf("a refused start left %d sessions", len(ds))
	}

	if err := e.SetMayStartSessions(ctx, agentSession.ID, true); err != nil {
		t.Fatal(err)
	}
	out, err := e.sessionStartText(ctx, agentSession, startArgs(t, "fix the flaky test", 5))
	if err != nil {
		t.Fatalf("a start under the allowance: %v", err)
	}
	child := startedChild(t, e, agentSession.ID)
	if !strings.Contains(out, string(child.ID)) {
		t.Errorf("the start says %q, want it to name %s", out, child.ID)
	}
	if child.Budget.Envelope != 0 {
		t.Errorf("the child has an envelope of %d, want 0 (inherits parent budget)", child.Budget.Envelope)
	}
	ag.waitTurn(t, child.ID, "fix the flaky test")

	if err := e.SetMayStartSessions(ctx, agentSession.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := e.sessionStartText(ctx, agentSession, startArgs(t, "and another", 1)); err == nil {
		t.Error("a start after the allowance was taken back went through")
	}
}

func TestChildrenShareRootSessionsBudget(t *testing.T) {
	e, ag, agentSession := orchestraEngine(t)
	ctx := context.Background()
	if err := e.SetMayStartSessions(ctx, agentSession.ID, true); err != nil {
		t.Fatal(err)
	}

	// Starting children requires no envelope carving and holds no phantom reservation.
	if _, err := e.sessionStartText(ctx, agentSession, jsonArgs(t, map[string]any{"prompt": "first", "title": "first"})); err != nil {
		t.Fatal(err)
	}
	child := startedChild(t, e, agentSession.ID)
	ag.waitTurn(t, child.ID, "first")
	if child.Budget.Envelope != 0 {
		t.Fatalf("child envelope = %d, want 0 (inherited)", child.Budget.Envelope)
	}
	if got := e.SessionPoolSpent(ctx, agentSession); got != 0 {
		t.Errorf("unspent child held %v of parent pool, want 0", got)
	}

	// A second child can start alongside the first with no reservation error.
	if _, err := e.sessionStartText(ctx, agentSession, jsonArgs(t, map[string]any{"prompt": "second", "title": "second"})); err != nil {
		t.Fatalf("second child start failed: %v", err)
	}

	// Child spend counts directly against the root session's envelope.
	if err := e.cfg.Store.AddSpend(ctx, child.ID, 20, 0, 0, 0); err != nil {
		t.Fatal(err)
	}
	if got := e.SessionPoolSpent(ctx, agentSession); got != 20 {
		t.Errorf("root pool spent = %v, want 20", got)
	}
	if left, bounded := e.sessionPoolLeft(ctx, child); !bounded || left != 0 {
		t.Errorf("child pool left = (%v, %v), want (0, true)", left, bounded)
	}
	if _, err := e.sessionStartText(ctx, agentSession, jsonArgs(t, map[string]any{"prompt": "third"})); err == nil ||
		!strings.Contains(err.Error(), "spent") {
		t.Fatalf("start after shared budget exhausted = %v, want refused", err)
	}

	// Topping up via the child raises the root session's shared envelope.
	if err := e.TopUp(ctx, child.ID); err != nil {
		t.Fatalf("TopUp via child: %v", err)
	}
	updatedRoot, err := e.cfg.Store.GetSession(ctx, agentSession.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updatedRoot.Budget.Envelope <= 20 {
		t.Errorf("root envelope after TopUp = %d, want > 20", updatedRoot.Budget.Envelope)
	}
	if left, bounded := e.sessionPoolLeft(ctx, child); !bounded || left <= 0 {
		t.Errorf("child pool left after root TopUp = (%v, %v), want (>0, true)", left, bounded)
	}
}

func TestAnAgentReachesOnlyTheSessionsItStarted(t *testing.T) {
	e, _, agentSession := orchestraEngine(t)
	ctx := context.Background()
	other := freeformSession(2, "someone else's")
	createSession(t, e.cfg.Store, other)

	for name, fn := range map[string]func(context.Context, domain.Session, json.RawMessage) (string, error){
		"session_status":   e.sessionStatusText,
		"session_send":     e.sessionSendText,
		"session_stop":     e.sessionStopText,
		"session_close":    e.sessionCloseText,
		"session_answer":   e.sessionAnswerText,
		"session_escalate": e.sessionEscalateText,
	} {
		args := jsonArgs(t, map[string]string{"session": string(other.ID), "message": "hi", "answer": "x"})
		if _, err := fn(ctx, agentSession, args); err == nil || !strings.Contains(err.Error(), "not a session you started") {
			t.Errorf("%s on a session the agent did not start = %v, want it refused", name, err)
		}
	}
}

// TestASessionsQuestionGoesToItsAgentFirst: the question wakes the agent,
// the agent's answer reaches the session, and a person's answer after it
// is refused — the first answer wins.
func TestASessionsQuestionGoesToItsAgentFirst(t *testing.T) {
	e, ag, agentSession := orchestraEngine(t)
	ctx := context.Background()
	if err := e.SetMayStartSessions(ctx, agentSession.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := e.sessionStartText(ctx, agentSession, startArgs(t, "pick a flag [ask]", 5)); err != nil {
		t.Fatal(err)
	}
	child := startedChild(t, e, agentSession.ID)
	ag.waitTurn(t, agentSession.ID, "is asking: Which flag?")

	out, err := e.sessionAnswerText(ctx, agentSession, jsonArgs(t, map[string]string{"session": string(child.ID), "answer": "safe"}))
	if err != nil || !strings.Contains(out, "answered") {
		t.Fatalf("the agent's answer = %q, %v", out, err)
	}
	if err := e.Answer(ctx, child.ID, "fast"); err == nil {
		t.Error("a person's answer after the agent's went through; the first answer wins")
	}
	// the session goes on with the agent's answer and, at its turn's end,
	// wakes the agent again with its last reply
	ag.waitTurn(t, agentSession.ID, "went with safe")
}

// TestAnEscalatedQuestionIsThePersons: handing the question on leaves it
// open for the person, whose answer then reaches the session.
func TestAnEscalatedQuestionIsThePersons(t *testing.T) {
	e, ag, agentSession := orchestraEngine(t)
	ctx := context.Background()
	if err := e.SetMayStartSessions(ctx, agentSession.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := e.sessionStartText(ctx, agentSession, startArgs(t, "pick a flag [ask]", 5)); err != nil {
		t.Fatal(err)
	}
	child := startedChild(t, e, agentSession.ID)
	ag.waitTurn(t, agentSession.ID, "is asking")

	if _, err := e.sessionEscalateText(ctx, agentSession, jsonArgs(t, map[string]string{"session": string(child.ID), "why": "a product call"})); err != nil {
		t.Fatal(err)
	}
	if ff := e.Freeform(child.ID); ff == nil || ff.Snapshot().PendingAsk == nil {
		t.Fatal("escalating closed the question; it should wait for the person")
	}
	if err := e.Answer(ctx, child.ID, "fast"); err != nil {
		t.Fatalf("the person's answer to an escalated question: %v", err)
	}
	out, err := e.sessionAnswerText(ctx, agentSession, jsonArgs(t, map[string]string{"session": string(child.ID), "answer": "safe"}))
	if err != nil || !strings.Contains(out, "no question open") {
		t.Errorf("the agent's answer after the person's = %q, %v; want it told the question is gone", out, err)
	}
}

// TestAnAgentIsWokenWhenItsSessionEndsATurnAndCloses: a session that ends
// its turn wakes its agent, and so does closing it, with what it spent.
func TestAnAgentIsWokenWhenItsSessionEndsATurnAndCloses(t *testing.T) {
	e, ag, agentSession := orchestraEngine(t)
	ctx := context.Background()
	if err := e.SetMayStartSessions(ctx, agentSession.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := e.sessionStartText(ctx, agentSession, startArgs(t, "fix it", 5)); err != nil {
		t.Fatal(err)
	}
	child := startedChild(t, e, agentSession.ID)
	ag.waitTurn(t, agentSession.ID, "ended its turn")

	out, err := e.sessionCloseText(ctx, agentSession, jsonArgs(t, map[string]string{"session": string(child.ID)}))
	if err != nil || !strings.Contains(out, "closed "+string(child.ID)) {
		t.Fatalf("closing the session = %q, %v", out, err)
	}
	ag.waitTurn(t, agentSession.ID, "closed, spent")
	if f, err := e.cfg.Store.GetSession(ctx, child.ID); err != nil || f.Stage != domain.StageDone {
		t.Errorf("the closed session is at %v (%v), want done", f.Stage, err)
	}
}
