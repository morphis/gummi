package web

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/morphis/gummi/internal/webapi"
)

func TestChannelsHTTPRoundTrip(t *testing.T) {
	b := newWorkspaceHarness(t)

	// Initially empty channels list.
	var list []webapi.ChannelSummary
	if code := b.call(http.MethodGet, "/api/channels", nil, &list); code != http.StatusOK {
		t.Fatalf("GET /api/channels: %d", code)
	}
	if len(list) != 0 {
		t.Fatalf("expected 0 channels, got %d", len(list))
	}

	// Create a channel with just Name + optional Brief.
	var created webapi.ChannelDetail
	if code := b.call(http.MethodPost, "/api/channels", webapi.CreateChannelRequest{
		Name:  "#perf",
		Brief: "Measure before optimizing.",
	}, &created); code != http.StatusCreated {
		t.Fatalf("POST /api/channels: %d", code)
	}
	if created.ID != "perf" || created.Instructions != "Measure before optimizing." || !created.AutoSpawn {
		t.Fatalf("unexpected created channel: %+v", created)
	}

	// Workspace projection includes the new channel.
	var ws webapi.Workspace
	if code := b.call(http.MethodGet, "/api/workspace", nil, &ws); code != http.StatusOK || len(ws.Channels) != 1 || ws.Channels[0].ID != "perf" {
		t.Fatalf("GET /api/workspace channels: status=%d channels=%+v", code, ws.Channels)
	}

	// Post a plain chat message (no @mention -> no thread).
	var post1 webapi.PostChannelMessageResponse
	if code := b.call(http.MethodPost, "/api/channels/perf/messages", webapi.PostChannelMessageRequest{
		Body: "Starting the performance sprint.",
	}, &post1); code != http.StatusCreated {
		t.Fatalf("POST plain message: %d", code)
	}
	if post1.Thread != nil || post1.Message.IsThreadRoot {
		t.Fatalf("expected plain message without thread, got %+v", post1)
	}

	// Post an @agent message -> starts a thread session.
	var post2 webapi.PostChannelMessageResponse
	if code := b.call(http.MethodPost, "/api/channels/perf/messages", webapi.PostChannelMessageRequest{
		Body: "@agent build a 120 Hz benchmark rig",
	}, &post2); code != http.StatusCreated {
		t.Fatalf("POST @agent message: %d", code)
	}
	if post2.Thread == nil || post2.Thread.SessionID == "" || !post2.Message.IsThreadRoot {
		t.Fatalf("expected thread session, got %+v", post2)
	}

	// Update channel settings + memory via PATCH.
	topic := "Web & desktop latency"
	auto := false
	ambient := true
	rollup := true
	mem := "- Always use PORT=0"
	var updated webapi.ChannelDetail
	if code := b.call(http.MethodPatch, "/api/channels/perf", webapi.UpdateChannelRequest{
		Topic:       &topic,
		AutoSpawn:   &auto,
		AmbientMode: &ambient,
		RollupPosts: &rollup,
		Memory:      &mem,
	}, &updated); code != http.StatusOK {
		t.Fatalf("PATCH /api/channels/perf: %d", code)
	}
	if updated.Topic != topic || updated.AutoSpawn || !updated.AmbientMode || !updated.RollupPosts || updated.Memory != mem {
		t.Fatalf("unexpected updated channel: %+v", updated)
	}
	if len(updated.Messages) != 2 || len(updated.Threads) != 1 {
		t.Fatalf("expected 2 messages and 1 thread, got msgs=%d threads=%d", len(updated.Messages), len(updated.Threads))
	}

	// Retroactively start a thread on the first plain message.
	var retro webapi.PostChannelMessageResponse
	if code := b.call(http.MethodPost, fmt.Sprintf("/api/channels/perf/messages/%d/thread", post1.Message.ID), webapi.StartChannelThreadRequest{
		Prompt: "Outline the sprint plan",
	}, &retro); code != http.StatusCreated {
		t.Fatalf("POST retroactive thread: %d", code)
	}
	if retro.Thread == nil || !retro.Message.IsThreadRoot {
		t.Fatalf("expected retroactive thread, got %+v", retro)
	}

	// Catch-up endpoint returns structured digest.
	var catchup webapi.ChannelCatchup
	if code := b.call(http.MethodGet, "/api/channels/perf/catchup", nil, &catchup); code != http.StatusOK {
		t.Fatalf("GET /api/channels/perf/catchup: %d", code)
	}
	if catchup.ChannelID != "perf" {
		t.Fatalf("unexpected catchup: %+v", catchup)
	}

	// Create a channel watcher routine.
	var watcher webapi.Schedule
	if code := b.call(http.MethodPost, "/api/channels/perf/watcher", webapi.CreateChannelWatcherRequest{
		Cron: "*/30 * * * *",
	}, &watcher); code != http.StatusCreated {
		t.Fatalf("POST /api/channels/perf/watcher: %d", code)
	}
	if watcher.ID == "" || !watcher.Enabled {
		t.Fatalf("unexpected watcher: %+v", watcher)
	}

	// Archive channel.
	if code := b.call(http.MethodDelete, "/api/channels/perf", nil, nil); code != http.StatusNoContent {
		t.Fatalf("DELETE /api/channels/perf: %d", code)
	}
}
