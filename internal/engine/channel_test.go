package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/sessionmint"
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

	// Channel system hint includes brief + channel memory + thread_progress guidance.
	hint := e.channelSystemHint(ctx, *s2)
	if !strings.Contains(hint, "Measure before optimizing.") || !strings.Contains(hint, "node --predictable") || !strings.Contains(hint, "thread_progress") {
		t.Fatalf("channelSystemHint missing brief, memory, or thread_progress: %q", hint)
	}

	// Tool: thread_progress validates and summarizes checklist progress.
	progRes := e.toolChannelThreadProgress(json.RawMessage(`{"steps":[{"text":"Reproduce","status":"done"},{"text":"Patch","status":"in_progress"},{"text":"Test","status":"pending"}]}`))
	if progRes != "updated thread checklist (1/3 done)" {
		t.Fatalf("toolChannelThreadProgress: %q", progRes)
	}
	if bad := e.toolChannelThreadProgress(json.RawMessage(`{"steps":[]}`)); !strings.Contains(bad, "at least one") {
		t.Fatalf("expected empty steps error, got %q", bad)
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

func TestChannelAmbientContextRetroactiveStartAndAmbientMode(t *testing.T) {
	ctx := context.Background()
	fa := agent.NewFake("")
	fa.Caps = agent.Capabilities{ClientTools: true, UsageEvents: true, Interrupt: true}
	ws, st := newRepo(t)
	e := New(Config{Agents: singleAgent(fa), Store: st, Workspace: ws, Model: "m"})
	t.Cleanup(func() { e.Close() })

	ch, err := e.CreateChannel(ctx, "#triage", "Investigate incoming bugs.")
	if err != nil {
		t.Fatalf("CreateChannel: %v", err)
	}

	// Post two plain messages.
	m1, s1, err := e.PostChannelMessage(ctx, ch.ID, "Deploy v1.42 went out at 10:00", ChannelPostOpts{AuthorName: "Simon"})
	if err != nil || s1 != nil {
		t.Fatalf("m1: err=%v sess=%+v", err, s1)
	}
	m2, s2, err := e.PostChannelMessage(ctx, ch.ID, "Seeing 500s on /api/login", ChannelPostOpts{AuthorName: "Simon"})
	if err != nil || s2 != nil {
		t.Fatalf("m2: err=%v sess=%+v", err, s2)
	}

	// Retroactively start a thread on m2.
	m2Updated, sess, err := e.StartThreadOnMessage(ctx, ch.ID, m2.ID, ChannelPostOpts{Prompt: "Trace the root cause"})
	if err != nil || sess == nil || !m2Updated.IsThreadRoot || m2Updated.SessionID != sess.ID {
		t.Fatalf("StartThreadOnMessage: msg=%+v sess=%+v err=%v", m2Updated, sess, err)
	}

	// Ambient context in channelSystemHint should include m1 (before m2), not m2 itself.
	hint := e.channelSystemHint(ctx, *sess)
	if !strings.Contains(hint, "Deploy v1.42 went out at 10:00") {
		t.Fatalf("expected prior message in channelSystemHint, got: %q", hint)
	}
	if strings.Contains(hint, "Seeing 500s on /api/login") {
		t.Fatalf("did not expect root message itself in prior context: %q", hint)
	}

	// Starting a second thread on the same message is refused.
	if _, _, err := e.StartThreadOnMessage(ctx, ch.ID, m2.ID, ChannelPostOpts{}); err == nil {
		t.Fatal("expected error starting thread on message that already has one")
	}

	// Enable AmbientMode: plain human messages now auto-start a thread without @agent.
	ch.AmbientMode = true
	if err := st.UpdateChannel(ctx, &ch); err != nil {
		t.Fatalf("UpdateChannel: %v", err)
	}
	m3, s3, err := e.PostChannelMessage(ctx, ch.ID, "Also check Redis latency", ChannelPostOpts{AuthorName: "Simon"})
	if err != nil || s3 == nil || !m3.IsThreadRoot {
		t.Fatalf("AmbientMode plain message should start thread: msg=%+v sess=%+v err=%v", m3, s3, err)
	}
	_ = m1
}

func TestChannelRoutineFiringWatcherAndRollups(t *testing.T) {
	ctx := context.Background()
	fa := agent.NewFake("")
	fa.Caps = agent.Capabilities{ClientTools: true, UsageEvents: true, Interrupt: true}
	ws, st := newRepo(t)
	e := New(Config{Agents: singleAgent(fa), Store: st, Workspace: ws, Model: "m"})
	t.Cleanup(func() { e.Close() })

	ch, err := e.CreateChannel(ctx, "#ops", "Keep CI green.")
	if err != nil {
		t.Fatalf("CreateChannel: %v", err)
	}
	ch.RollupPosts = true
	if err := st.UpdateChannel(ctx, &ch); err != nil {
		t.Fatalf("UpdateChannel: %v", err)
	}

	// Create a watcher routine and fire it via RunSchedule.
	sc, err := e.CreateChannelWatcherRoutine(ctx, ch.ID, "*/30 * * * *")
	if err != nil {
		t.Fatalf("CreateChannelWatcherRoutine: %v", err)
	}
	if sc.ChannelID != ch.ID || !sc.Enabled {
		t.Fatalf("unexpected watcher routine: %+v", sc)
	}

	fire, err := e.RunSchedule(ctx, sc.ID, time.Now().UTC())
	if err != nil {
		t.Fatalf("RunSchedule: %v", err)
	}
	if fire.ChannelID != ch.ID || fire.Outcome.Status != domain.ScheduleOK || fire.Outcome.Session == "" {
		t.Fatalf("unexpected fire: %+v", fire)
	}

	// Channel stream should contain a routine-authored thread root message.
	msgs, err := st.ListChannelMessages(ctx, ch.ID, 10)
	if err != nil || len(msgs) != 1 {
		t.Fatalf("expected 1 routine message, got len=%d err=%v", len(msgs), err)
	}
	if msgs[0].AuthorType != domain.ChannelAuthorRoutine || !msgs[0].IsThreadRoot || msgs[0].SessionID != fire.Outcome.Session {
		t.Fatalf("unexpected routine message: %+v", msgs[0])
	}

	// Rollup on ask_user posts a concise notice attributed to the thread.
	sess, err := st.GetSession(ctx, fire.Outcome.Session)
	if err != nil {
		t.Fatalf("GetSession: %v", err)
	}
	e.channelThreadAsked(sess, &Ask{Question: "Should I roll back v1.42?"})
	msgs, err = st.ListChannelMessages(ctx, ch.ID, 10)
	if err != nil || len(msgs) != 2 {
		t.Fatalf("expected rollup ask message, got len=%d err=%v", len(msgs), err)
	}
	if !strings.Contains(msgs[1].Body, "Needs your call: Should I roll back v1.42?") || msgs[1].SessionID != sess.ID || msgs[1].IsThreadRoot {
		t.Fatalf("unexpected rollup message: %+v", msgs[1])
	}
}

func TestChannelObjectiveStarter(t *testing.T) {
	ctx := context.Background()
	fa := agent.NewFake("")
	fa.Caps = agent.Capabilities{ClientTools: true, UsageEvents: true, Interrupt: true}
	ws, st := newRepo(t)
	e := New(Config{Agents: singleAgent(fa), Store: st, Workspace: ws, Model: "m", Persist: true})
	t.Cleanup(func() { e.Close() })

	ch, err := e.CreateChannel(ctx, "goals", "Ship clean releases.")
	if err != nil {
		t.Fatalf("CreateChannel: %v", err)
	}

	// Bare /objective without text is rejected without posting a message.
	if _, _, err := e.PostChannelMessage(ctx, ch.ID, "/objective", ChannelPostOpts{AuthorName: "Simon"}); err == nil {
		t.Fatalf("expected error for bare /objective")
	}
	if msgs, err := st.ListChannelMessages(ctx, ch.ID, 10); err != nil || len(msgs) != 0 {
		t.Fatalf("expected 0 messages after invalid /objective, got len=%d err=%v", len(msgs), err)
	}

	// Top-level /objective starts a thread and persists the active objective.
	m1, s1, err := e.PostChannelMessage(ctx, ch.ID, "/objective --check 'go test ./...' fix the flaky test", ChannelPostOpts{AuthorName: "Simon"})
	if err != nil {
		t.Fatalf("PostChannelMessage /objective: %v", err)
	}
	if s1 == nil || !m1.IsThreadRoot || s1.Title != "fix the flaky test" {
		t.Fatalf("unexpected objective thread: msg=%+v sess=%+v", m1, s1)
	}
	o1, err := st.Objective(ctx, s1.ID)
	if err != nil || o1 == nil {
		t.Fatalf("expected persisted objective, got o=%+v err=%v", o1, err)
	}
	if o1.Text != "fix the flaky test" || o1.Check != "go test ./..." || o1.State != domain.ObjectiveActive {
		t.Fatalf("unexpected objective: %+v", o1)
	}

	// @claude /objective also starts a thread with backend override and objective.
	_, s2, err := e.PostChannelMessage(ctx, ch.ID, "@claude /objective cut memory usage by 30%", ChannelPostOpts{AuthorName: "Simon"})
	if err != nil {
		t.Fatalf("PostChannelMessage @claude /objective: %v", err)
	}
	if s2 == nil || s2.SessionBackend != "claude" || s2.Title != "cut memory usage by 30%" {
		t.Fatalf("unexpected @claude objective thread: %+v", s2)
	}
	o2, err := st.Objective(ctx, s2.ID)
	if err != nil || o2 == nil || o2.Text != "cut memory usage by 30%" || o2.Check != "" {
		t.Fatalf("unexpected @claude objective: o=%+v err=%v", o2, err)
	}
}

func TestChannelPostMessageResolvesAttachments(t *testing.T) {
	ctx := context.Background()
	fa := agent.NewFake("got image")
	fa.Caps = agent.Capabilities{Images: true, ClientTools: true, UsageEvents: true, Interrupt: true}
	ws, st := newRepo(t)
	e := New(Config{Agents: singleAgent(fa), Store: st, Workspace: ws, Model: "m"})
	t.Cleanup(func() { e.Close() })

	ch, err := e.CreateChannel(ctx, "design", "Design review.")
	if err != nil {
		t.Fatalf("CreateChannel: %v", err)
	}

	// Minimal valid 1x1 PNG.
	png := []byte{
		0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,
		0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
		0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
		0x08, 0x02, 0x00, 0x00, 0x00, 0x90, 0x77, 0x53,
		0xde, 0x00, 0x00, 0x00, 0x0c, 0x49, 0x44, 0x41,
		0x54, 0x08, 0xd7, 0x63, 0xf8, 0xcf, 0xc0, 0x00,
		0x00, 0x03, 0x01, 0x01, 0x00, 0x18, 0xdd, 0x8d,
		0xb0, 0x00, 0x00, 0x00, 0x00, 0x49, 0x45, 0x4e,
		0x44, 0xae, 0x42, 0x60, 0x82,
	}
	ref, err := e.Attachments().Put(bytes.NewReader(png), "mock.png")
	if err != nil {
		t.Fatalf("Attachments.Put: %v", err)
	}

	m, sess, err := e.PostChannelMessage(ctx, ch.ID, "@agent inspect this", ChannelPostOpts{
		AuthorName:  "Simon",
		Attachments: []string{ref.ID},
	})
	if err != nil {
		t.Fatalf("PostChannelMessage: %v", err)
	}
	if sess == nil || len(m.Attachments) != 1 || m.Attachments[0] != ref.ID {
		t.Fatalf("unexpected msg/sess: msg=%+v sess=%+v", m, sess)
	}

	// Wait for the async kickoff turn to record the resolved attachment ref.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		ff := e.Freeform(sess.ID)
		if ff != nil {
			for _, turn := range ff.Snapshot().Transcript {
				if turn.Author == AuthorUser && len(turn.Images) == 1 {
					got := turn.Images[0]
					if got.ID != ref.ID || got.Name != "mock.png" || got.MediaType != "image/png" {
						t.Fatalf("resolved attachment = %+v, want id=%s name=mock.png mediaType=image/png", got, ref.ID)
					}
					return
				}
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for thread turn with resolved attachment ref")
}

func TestSessionTakesImagesLazyStartBackend(t *testing.T) {
	ctx := context.Background()
	def := agent.NewFake("ok")
	ws, st := newRepo(t)
	e := New(Config{
		Agents:    map[string]agent.Agent{"antigravity": def, "": def},
		Store:     st,
		Workspace: ws,
		Backend:   "antigravity",
		Model:     "m",
		StartAgent: func(name string) (agent.Agent, error) {
			t.Fatalf("SessionTakesImages must not spawn backend %q", name)
			return nil, nil
		},
	})
	t.Cleanup(func() { e.Close() })

	// Create a channel thread pinned to "claude" (not started yet on this engine).
	ch, err := e.CreateChannel(ctx, "gummi2", "Channel.")
	if err != nil {
		t.Fatalf("CreateChannel: %v", err)
	}
	f, err := sessionmint.Mint(ctx, st, ws, sessionmint.Input{
		Description:    "Claude thread",
		SessionBackend: "claude",
		ChannelID:      ch.ID,
	})
	if err != nil {
		t.Fatalf("Mint: %v", err)
	}
	if !e.SessionTakesImages(ctx, f.ID) {
		t.Fatalf("SessionTakesImages = false for lazily-startable capable backend claude, want true")
	}
}
