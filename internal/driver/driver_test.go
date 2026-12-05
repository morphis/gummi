package driver

import (
	"context"
	"testing"
	"time"
)

// A run mints a session, sends the prompt as its first turn, and is done
// as soon as the session is idle with no workflow run open — with the
// session's reply on the stream and its runs always allowed, the
// envelope their only cap.
func TestRunIsDoneWhenTheSessionIsIdle(t *testing.T) {
	h := newHarness(t, newSessionFake("reply"))
	out, f := h.run(Options{Envelope: 500, Ref: "eval-7"}, "tidy the README")
	if out.Status != StatusDone || out.ID != f.ID || out.Status.ExitCode() != 0 {
		t.Fatalf("outcome %+v, want done for %s; stream %v", out, f.ID, h.eventKinds())
	}
	if !f.IsFreeform() || f.Budget.Envelope != 500 || f.ExternalRef != "eval-7" {
		t.Fatalf("minted %+v, want a freeform session with the envelope and ref", f)
	}
	if created := h.last("created"); created == nil || created["ref"] != "eval-7" || created["id"] != string(f.ID) {
		t.Fatalf("created event %v", created)
	} else if _, ok := created["branch"]; ok {
		t.Fatalf("created event names a branch: %v", created)
	}
	if r := h.last("reply"); r == nil || r["text"] != "done: tidy the README" {
		t.Fatalf("reply event %v; stream %v", r, h.eventKinds())
	}
	if kinds := h.eventKinds(); kinds[len(kinds)-1] != "done" {
		t.Fatalf("the stream does not end on done: %v", kinds)
	}
}

// The same prompt run twice, an eval's second pass, mints a second session
// rather than failing on the first one's title.
func TestTheSamePromptRunsTwice(t *testing.T) {
	h := newHarness(t, newSessionFake("reply"))
	first, _ := h.run(Options{Envelope: 500}, "tidy the README")
	second, _ := h.run(Options{Envelope: 500}, "tidy the README")
	if first.Status != StatusDone || second.Status != StatusDone || first.ID == second.ID {
		t.Fatalf("outcomes %+v and %+v, want two sessions done; stream %v", first, second, h.eventKinds())
	}
}

// A session's question is answered on the person's behalf with its
// recommended option, the answer is on the stream, and the run goes on to
// done.
func TestASessionsQuestionIsAnsweredAndTheRunCarriesOn(t *testing.T) {
	h := newHarness(t, newSessionFake("ask"))
	out, f := h.run(Options{Envelope: 500}, "export the report")
	if out.Status != StatusDone {
		t.Fatalf("outcome %+v, want done; stream %v", out, h.eventKinds())
	}
	a := h.last("answered")
	if a == nil || a["kind"] != "ask" || a["q"] != "Which format?" || a["answer"] != "json" || a["id"] != string(f.ID) {
		t.Fatalf("answered event %v", a)
	}
	if h.last("question") != nil {
		t.Fatalf("a question reached the stream unanswered: %s", h.buf.String())
	}
}

// Money is never decided for the person: a session that spends its
// envelope stops the drive as exhausted.
func TestASpentEnvelopeStopsTheRun(t *testing.T) {
	h := newHarness(t, newSessionFake("spend"))
	out, _ := h.run(Options{Envelope: 500}, "tidy the README")
	if out.Status != StatusExhausted || out.Status.ExitCode() != 3 {
		t.Fatalf("outcome %+v, want exhausted; stream %v", out, h.eventKinds())
	}
	if ev := h.last("exhausted"); ev == nil || ev["envelope"] != float64(500) {
		t.Fatalf("exhausted event %v", ev)
	}
}

// A run with no prompt or no envelope fails before any session is minted.
func TestARunNeedsAPromptAndAnEnvelope(t *testing.T) {
	h := newHarness(t, newSessionFake("reply"))
	for _, c := range []struct {
		opts   Options
		prompt string
	}{{Options{Envelope: 500}, "  "}, {Options{}, "tidy the README"}} {
		out, err := h.driver(c.opts).Run(context.Background(), c.prompt)
		if err == nil || out.Status != StatusError || out.Status.ExitCode() != 1 {
			t.Fatalf("Run(%+v, %q) = %+v, %v; want an error", c.opts, c.prompt, out, err)
		}
	}
	if all, _ := h.store.ListSessions(context.Background()); len(all) != 0 {
		t.Fatalf("a refused run minted %d sessions", len(all))
	}
	if ev := h.last("error"); ev == nil || ev["error"] == "" {
		t.Fatalf("error event %v", ev)
	}
}

// A session that times out is still charged on the stream: the timeout
// line carries what it spent, as done does.
func TestATimeoutCarriesTheSpend(t *testing.T) {
	h := newHarness(t, newSessionFake("hang"))
	out, _ := h.run(Options{Envelope: 500, Timeout: time.Second}, "look into it")
	if out.Status != StatusTimeout {
		t.Fatalf("outcome %+v, want timeout; stream %v", out, h.eventKinds())
	}
	if ev := h.last("timeout"); ev == nil || ev["spent_credits"] != float64(2) {
		t.Fatalf("timeout event %v, want spent_credits 2", ev)
	}
}
