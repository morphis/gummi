package engine

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/morphis/gummi/internal/agent"
)

// recordingSession opens a freeform session on a fake that cannot compact,
// recording every line it was sent and the hints each backend was spawned
// with.
func recordingSession(t *testing.T) (ff *FreeformSession, sent func() []string, hints func() []string) {
	t.Helper()
	var mu sync.Mutex
	var msgs, hs []string
	ag := &agent.Fake{Responder: func(opts agent.SessionOpts, msg string) []agent.Event {
		mu.Lock()
		msgs = append(msgs, msg)
		hs = append(hs, strings.Join(opts.SystemHints, "\n"))
		mu.Unlock()
		return []agent.Event{{Kind: agent.EventMessage, Text: "did " + msg}, {Kind: agent.EventIdle}}
	}}
	ws, store := newRepo(t)
	e := New(Config{Agents: singleAgent(ag), Store: store, Workspace: ws, Model: "m"})
	t.Cleanup(func() { e.Close() })
	f := freeformSession(1, "tidy the parser")
	createSession(t, store, f)
	ff, err := e.OpenFreeform(context.Background(), f)
	if err != nil {
		t.Fatal(err)
	}
	snap := func(p *[]string) func() []string {
		return func() []string { mu.Lock(); defer mu.Unlock(); return append([]string(nil), *p...) }
	}
	return ff, snap(&msgs), snap(&hs)
}

func say(t *testing.T, ff *FreeformSession, line string) {
	t.Helper()
	if err := ff.Send(context.Background(), line); err != nil {
		t.Fatalf("send %q: %v", line, err)
	}
	waitFreeformIdle(t, ff)
}

func transcriptOf(ff *FreeformSession) string {
	var got []string
	for _, m := range ff.Snapshot().Transcript {
		got = append(got, string(m.Author)+":"+m.Content)
	}
	return strings.Join(got, "|")
}

// TestEverySessionOffersItsOwnCommands: the session's own commands are
// offered whatever the backend can do.
func TestEverySessionOffersItsOwnCommands(t *testing.T) {
	ff, _, _ := recordingSession(t)
	for _, name := range []string{"grill-me", "compact", "handoff", "clear", "retry", "context", "cost", "help"} {
		if _, _, ok := FindProjectCommand(ff.Commands(), "/"+name); !ok {
			t.Errorf("/%s is not offered", name)
		}
	}
}

// TestCompactWithoutBackendCompactionSummarizes: a backend with no
// compaction of its own is asked for a summary, and the conversation is
// then replaced by it — the next backend is replayed the summary, not the
// turns it stands for.
func TestCompactWithoutBackendCompactionSummarizes(t *testing.T) {
	ff, sent, hints := recordingSession(t)
	say(t, ff, "split the lexer")
	say(t, ff, "/compact keep the lexer notes")
	msgs := sent()
	if last := msgs[len(msgs)-1]; !strings.HasPrefix(last, "Summarize this conversation") || !strings.Contains(last, "keep the lexer notes") {
		t.Fatalf("the agent was sent %q, want the summary prompt with the focus", last)
	}
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(transcriptOf(ff), "Compacted the conversation") {
		if time.Now().After(deadline) {
			t.Fatalf("transcript never compacted: %s", transcriptOf(ff))
		}
		time.Sleep(10 * time.Millisecond)
	}
	if tr := transcriptOf(ff); strings.Contains(tr, "user:split the lexer") {
		t.Fatalf("the compacted transcript still holds the turns: %s", tr)
	}
	say(t, ff, "carry on")
	h := hints()
	last := h[len(h)-1]
	if !strings.Contains(last, "gummi: Compacted the conversation") || !strings.Contains(last, "did Summarize") ||
		strings.Contains(last, "them: split the lexer") {
		t.Errorf("the respawned backend's replay:\n%s", last)
	}
}

// TestHandoffRestartsOnTheHandoff: /handoff asks the agent for a handoff,
// empties the conversation, and sends the handoff to a fresh backend as
// its first turn — which is all that backend is replayed.
func TestHandoffRestartsOnTheHandoff(t *testing.T) {
	ff, sent, hints := recordingSession(t)
	say(t, ff, "split the lexer")
	say(t, ff, "/handoff the error paths")
	deadline := time.Now().Add(5 * time.Second)
	for len(sent()) < 3 || ff.Snapshot().Busy {
		if time.Now().After(deadline) {
			t.Fatalf("the handoff was never sent on: %q", sent())
		}
		time.Sleep(10 * time.Millisecond)
	}
	msgs := sent()
	if ask := msgs[1]; !strings.HasPrefix(ask, "Write a handoff") || !strings.Contains(ask, "focus on: the error paths") {
		t.Fatalf("the agent was asked %q, want the handoff prompt with the focus", ask)
	}
	if first := msgs[2]; !strings.HasPrefix(first, handoffOpening) || !strings.Contains(first, "did Write a handoff") {
		t.Fatalf("the fresh backend's first turn = %q, want the handoff", first)
	}
	tr := transcriptOf(ff)
	if strings.Contains(tr, "split the lexer") || strings.Contains(tr, "user:/handoff") || !strings.Contains(tr, "user:"+handoffOpening) {
		t.Fatalf("transcript after /handoff = %s", tr)
	}
	h := hints()
	if last := h[len(h)-1]; strings.Contains(last, "split the lexer") {
		t.Errorf("the fresh backend was replayed the old conversation:\n%s", last)
	}
}

// TestClearStartsAfresh: /clear is never sent to the agent; the next
// backend is told only that the conversation was cleared.
func TestClearStartsAfresh(t *testing.T) {
	ff, sent, hints := recordingSession(t)
	say(t, ff, "split the lexer")
	if err := ff.Send(context.Background(), "/clear"); err != nil {
		t.Fatal(err)
	}
	if n := len(sent()); n != 1 {
		t.Fatalf("/clear reached the agent: %q", sent())
	}
	if tr := transcriptOf(ff); strings.Contains(tr, "split the lexer") || !strings.Contains(tr, "Cleared the conversation") {
		t.Fatalf("transcript after /clear = %s", tr)
	}
	if err := ff.Send(context.Background(), "/clear"); err == nil {
		t.Error("a second /clear on an empty conversation was not refused")
	}
	say(t, ff, "start over")
	h := hints()
	if last := h[len(h)-1]; !strings.Contains(last, "gummi: Cleared the conversation") || strings.Contains(last, "split the lexer") {
		t.Errorf("the respawned backend's replay:\n%s", last)
	}
}

// TestInstantCommandsSendNothing: /context, /cost and /help are answered
// on the thread and never reach the agent.
func TestInstantCommandsSendNothing(t *testing.T) {
	ff, sent, _ := recordingSession(t)
	say(t, ff, "split the lexer")
	for _, c := range []string{"/context", "/cost", "/help"} {
		if err := ff.Send(context.Background(), c); err != nil {
			t.Fatalf("%s: %v", c, err)
		}
	}
	if n := len(sent()); n != 1 {
		t.Fatalf("an instant command reached the agent: %q", sent())
	}
	tr := transcriptOf(ff)
	for _, want := range []string{"tool:gummi /context", "tool:gummi /cost", "tool:gummi /help"} {
		if !strings.Contains(tr, want) {
			t.Errorf("transcript lacks %q: %s", want, tr)
		}
	}
	if strings.Contains(tr, "user:/cost") {
		t.Errorf("an instant command was recorded as a turn: %s", tr)
	}
}

// TestRetrySendsTheLastMessageAgain: /retry drops the last exchange and
// sends the same line once more.
func TestRetrySendsTheLastMessageAgain(t *testing.T) {
	ff, sent, _ := recordingSession(t)
	say(t, ff, "split the lexer")
	say(t, ff, "/retry")
	if got := sent(); len(got) != 2 || got[1] != "split the lexer" {
		t.Fatalf("sent %q, want the last line twice", got)
	}
	if tr := transcriptOf(ff); strings.Count(tr, "user:split the lexer") != 1 || strings.Contains(tr, "/retry") {
		t.Errorf("transcript after /retry = %s", tr)
	}
}

// TestGrillMeExpandsPromptAndKeepsTranscript: /grill-me expands to gummi's
// interview prompt on the wire (bare, inline args, or multiline) while
// keeping the typed line in the transcript; a project file of the same name
// wins over it, and gummi's builtin wins over a backend's own /grill-me.
func TestGrillMeExpandsPromptAndKeepsTranscript(t *testing.T) {
	ff, sent, _ := recordingSession(t)
	say(t, ff, "/grill-me")
	say(t, ff, "/grill-me redesign the auth layer")
	say(t, ff, "/grill-me\nmove sessions to sqlite")
	msgs := sent()
	if len(msgs) != 3 {
		t.Fatalf("sent %d turns, want 3", len(msgs))
	}
	if msgs[0] != grillMePrompt {
		t.Errorf("bare /grill-me sent %q, want %q", msgs[0], grillMePrompt)
	}
	if !strings.HasPrefix(msgs[1], grillMePrompt) || !strings.Contains(msgs[1], "redesign the auth layer") {
		t.Errorf("/grill-me with args sent %q", msgs[1])
	}
	if !strings.HasPrefix(msgs[2], grillMePrompt) || !strings.Contains(msgs[2], "move sessions to sqlite") {
		t.Errorf("multiline /grill-me sent %q", msgs[2])
	}
	tr := transcriptOf(ff)
	if !strings.Contains(tr, "user:/grill-me|") || !strings.Contains(tr, "user:/grill-me redesign the auth layer") {
		t.Errorf("transcript did not keep typed /grill-me lines: %s", tr)
	}

	// A project command file of the same name overrides the built-in.
	writeCommandFile(t, ff.workDir, ".claude/commands/grill-me.md", "Custom grill: $ARGUMENTS")
	say(t, ff, "/grill-me custom topic")
	if got := sent(); got[len(got)-1] != "Custom grill: custom topic" {
		t.Errorf("project override sent %q, want custom prompt", got[len(got)-1])
	}
}

// TestGrillMeBuiltinWinsOverBackendCommand: when a backend (like antigravity)
// advertises its own /grill-me, gummi's first-class built-in takes precedence
// so the interview uses gummi's ask_user flow consistently.
func TestGrillMeBuiltinWinsOverBackendCommand(t *testing.T) {
	var heard []string
	ag := &agent.Fake{SlashCommands: []string{"grill-me"}, Responder: func(_ agent.SessionOpts, msg string) []agent.Event {
		heard = append(heard, msg)
		return []agent.Event{{Kind: agent.EventMessage, Text: "ok"}, {Kind: agent.EventIdle}}
	}}
	ws, store := newRepo(t)
	e := New(Config{Agents: singleAgent(ag), Store: store, Workspace: ws, Model: "m"})
	t.Cleanup(func() { e.Close() })
	f := freeformSession(1, "plan auth")
	createSession(t, store, f)
	ff, err := e.OpenFreeform(context.Background(), f)
	if err != nil {
		t.Fatal(err)
	}
	say(t, ff, "/grill-me auth flow")
	c, _, ok := FindProjectCommand(ff.Commands(), "/grill-me")
	if !ok || !c.builtin || c.Backend != "" {
		t.Fatalf("/grill-me = %+v (ok=%v), want gummi's builtin", c, ok)
	}
	if len(heard) != 1 || !strings.HasPrefix(heard[0], grillMePrompt) || !strings.Contains(heard[0], "auth flow") {
		t.Errorf("agent heard %q, want expanded grillMePrompt", heard)
	}
}
