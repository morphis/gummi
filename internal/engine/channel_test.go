package engine

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/domain"
)

func TestChannelCreatePostMentionAndTools(t *testing.T) {
	ctx := context.Background()
	fa := agent.NewFake("")
	fa.Caps = agent.Capabilities{ClientTools: true, UsageEvents: true, Interrupt: true}
	ws, st := newRepo(t)
	e := New(Config{Agents: singleAgent(fa), Store: st, Workspace: ws, Model: "m"})
	t.Cleanup(func() { e.Close() })

	ch, err := e.CreateChannel(ctx, "#Perf", "Measure before optimizing.")
	if err != nil {
		t.Fatalf("CreateChannel: %v", err)
	}
	if ch.ID != "perf" || ch.Pool != domain.DefaultChannelPool || !ch.AutoSpawn {
		t.Fatalf("unexpected channel: %+v", ch)
	}

	// Plain chat message without @mention does not mint a session.
	m1, s1, err := e.PostChannelMessage(ctx, ch.ID, "Hey team, ready for the sprint?", ChannelPostOpts{AuthorName: "Simon"})
	if err != nil {
		t.Fatalf("PostChannelMessage plain: %v", err)
	}
	if s1 != nil || m1.SessionID != "" || m1.IsThreadRoot {
		t.Fatalf("expected plain message without session, got msg=%+v sess=%+v", m1, s1)
	}

	// @agent mention mints a thread session bound to the channel.
	m2, s2, err := e.PostChannelMessage(ctx, ch.ID, "@agent build a 120 Hz rig", ChannelPostOpts{AuthorName: "Simon"})
	if err != nil {
		t.Fatalf("PostChannelMessage @agent: %v", err)
	}
	if s2 == nil || s2.ChannelID != ch.ID || s2.RootMessageID != m2.ID || !m2.IsThreadRoot {
		t.Fatalf("expected thread session, got msg=%+v sess=%+v", m2, s2)
	}

	// Channel memory read/write through Engine helpers.
	if err := e.WriteChannelMemory(ch.ID, "- Use node --predictable", false); err != nil {
		t.Fatalf("WriteChannelMemory: %v", err)
	}
	if got, ok := e.ReadChannelMemory(ch.ID); !ok || !strings.Contains(got, "node --predictable") {
		t.Fatalf("ReadChannelMemory: ok=%v got=%q", ok, got)
	}

	// Channel system hint includes brief + channel memory.
	hint := e.channelSystemHint(ctx, *s2)
	if !strings.Contains(hint, "Measure before optimizing.") || !strings.Contains(hint, "node --predictable") {
		t.Fatalf("channelSystemHint missing brief or memory: %q", hint)
	}

	// Tool: channel_post posts attributed update to channel.
	postRes := e.toolChannelPost(*s2, json.RawMessage(`{"text":"First benchmark landed: 48% fewer instructions."}`))
	if !strings.Contains(postRes, "posted to #perf") {
		t.Fatalf("toolChannelPost: %q", postRes)
	}

	// Tool: channel_read returns messages and threads.
	readRes := e.toolChannelRead(ch.ID, json.RawMessage(`{"limit":10}`))
	if !strings.Contains(readRes, "First benchmark landed") || !strings.Contains(readRes, string(s2.ID)) {
		t.Fatalf("toolChannelRead: %q", readRes)
	}

	// Tool: channel_open_thread opens a sibling thread when auto_spawn is on.
	sibRes := e.toolChannelOpenThread(*s2, json.RawMessage(`{"message":"Investigate UTF-16 em-dash slowdown"}`))
	if !strings.Contains(sibRes, "opened thread") {
		t.Fatalf("toolChannelOpenThread: %q", sibRes)
	}

	sessions, err := st.ListChannelSessions(ctx, ch.ID)
	if err != nil || len(sessions) != 2 {
		t.Fatalf("expected 2 channel sessions, got %d err=%v", len(sessions), err)
	}

	// Disabling auto_spawn blocks channel_open_thread.
	ch.AutoSpawn = false
	if err := st.UpdateChannel(ctx, &ch); err != nil {
		t.Fatalf("UpdateChannel: %v", err)
	}
	refused := e.toolChannelOpenThread(*s2, json.RawMessage(`{"message":"Another sibling"}`))
	if !strings.Contains(refused, "refused") {
		t.Fatalf("expected refusal when auto_spawn=false, got %q", refused)
	}

	// Model inheritance: channel default overrides workspace default when session has none.
	ch.DefaultBackend = "claude"
	ch.DefaultModel = "opus-test"
	if err := st.UpdateChannel(ctx, &ch); err != nil {
		t.Fatalf("UpdateChannel default model: %v", err)
	}
	plainChanSess := domain.Session{ID: "FF-999", Kind: domain.KindFreeform, ChannelID: ch.ID}
	rc, bk := e.sessionRole(plainChanSess)
	if bk != "claude" || rc.Model != "opus-test" {
		t.Fatalf("expected channel default claude/opus-test, got %s/%s", bk, rc.Model)
	}
}
