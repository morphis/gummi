package state

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/morphis/gummi/internal/domain"
)

func TestChannelCRUDAndMessages(t *testing.T) {
	ctx := context.Background()
	st, err := OpenStore(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer st.Close()

	id, err := domain.ParseChannelID("#Perf")
	if err != nil {
		t.Fatalf("ParseChannelID: %v", err)
	}
	if id != "perf" {
		t.Fatalf("got %q, want perf", id)
	}

	ch := &domain.Channel{
		ID:              id,
		Topic:           "Make it fast",
		Instructions:    "Measure before optimizing.",
		Pool:            domain.DefaultChannelPool,
		DefaultEnvelope: domain.DefaultChannelThreadEnv,
		AutoSpawn:       true,
		MaxConcurrent:   domain.DefaultChannelMaxConcurrent,
		DefaultBackend:  "claude",
		DefaultModel:    "opus",
	}
	if err := st.CreateChannel(ctx, ch); err != nil {
		t.Fatalf("CreateChannel: %v", err)
	}

	got, err := st.GetChannel(ctx, id)
	if err != nil {
		t.Fatalf("GetChannel: %v", err)
	}
	if got.Topic != "Make it fast" || got.DefaultBackend != "claude" || !got.AutoSpawn {
		t.Fatalf("unexpected channel: %+v", got)
	}

	list, err := st.ListChannels(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("ListChannels: len=%d err=%v", len(list), err)
	}

	// Post a message and attach a thread session to it.
	msg := &domain.ChannelMessage{
		ChannelID:  id,
		AuthorType: domain.ChannelAuthorHuman,
		AuthorName: "Simon",
		Body:       "@agent build 120 Hz rig",
	}
	if err := st.CreateChannelMessage(ctx, msg); err != nil {
		t.Fatalf("CreateChannelMessage: %v", err)
	}
	if msg.ID == 0 {
		t.Fatal("expected non-zero message ID")
	}

	now := time.Now().UTC()
	sess := &domain.Session{
		ID:            "FF-001",
		Num:           1,
		Kind:          domain.KindFreeform,
		Title:         "120 Hz rig",
		Slug:          "120-hz-rig",
		Stage:         domain.StageOpen,
		Budget:        domain.Budget{Envelope: 800},
		ChannelID:     id,
		RootMessageID: msg.ID,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := st.CreateSession(ctx, sess); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if err := st.AttachMessageThread(ctx, msg.ID, sess.ID); err != nil {
		t.Fatalf("AttachMessageThread: %v", err)
	}

	msgs, err := st.ListChannelMessages(ctx, id, 50)
	if err != nil || len(msgs) != 1 {
		t.Fatalf("ListChannelMessages: len=%d err=%v", len(msgs), err)
	}
	if msgs[0].SessionID != "FF-001" || !msgs[0].IsThreadRoot {
		t.Fatalf("unexpected message: %+v", msgs[0])
	}

	csess, err := st.ListChannelSessions(ctx, id)
	if err != nil || len(csess) != 1 || csess[0].ChannelID != id || csess[0].RootMessageID != msg.ID {
		t.Fatalf("ListChannelSessions: %+v err=%v", csess, err)
	}

	spent, reserved, err := st.ChannelPoolCommitted(ctx, id)
	if err != nil || spent != 0 || reserved != 800 {
		t.Fatalf("ChannelPoolCommitted: spent=%v reserved=%d err=%v", spent, reserved, err)
	}

	// Update and archive.
	got.Topic = "Faster still"
	got.AutoSpawn = false
	got.AmbientMode = true
	got.RollupPosts = true
	if err := st.UpdateChannel(ctx, &got); err != nil {
		t.Fatalf("UpdateChannel: %v", err)
	}
	got2, err := st.GetChannel(ctx, id)
	if err != nil || got2.Topic != "Faster still" || got2.AutoSpawn || !got2.AmbientMode || !got2.RollupPosts {
		t.Fatalf("after update: %+v err=%v", got2, err)
	}

	// ListChannelMessagesBefore returns only messages strictly before beforeID.
	msg2 := &domain.ChannelMessage{ChannelID: id, AuthorType: domain.ChannelAuthorHuman, AuthorName: "Simon", Body: "follow-up"}
	if err := st.CreateChannelMessage(ctx, msg2); err != nil {
		t.Fatalf("CreateChannelMessage 2: %v", err)
	}
	before, err := st.ListChannelMessagesBefore(ctx, id, msg2.ID, 10)
	if err != nil || len(before) != 1 || before[0].ID != msg.ID {
		t.Fatalf("ListChannelMessagesBefore: got=%+v err=%v", before, err)
	}

	if err := st.ArchiveChannel(ctx, id); err != nil {
		t.Fatalf("ArchiveChannel: %v", err)
	}
	list2, err := st.ListChannels(ctx)
	if err != nil || len(list2) != 0 {
		t.Fatalf("after archive: len=%d err=%v", len(list2), err)
	}
}
