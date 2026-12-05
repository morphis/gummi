package ui

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/state"
	"github.com/morphis/gummi/internal/webapi"
)

// waitSessionIdle polls a session's live session until its kickoff turn has
// settled, so a decision it pins has landed before a test reads it.
func waitSessionIdle(t *testing.T, eng *engine.Engine, id domain.SessionID) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if s := eng.Freeform(id); s != nil && !s.Snapshot().Busy && len(s.Snapshot().Transcript) > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%s's session never settled", id)
}

// sessionBoard is headlessBoard over one session, FF-001.
func attachWorkspace(t *testing.T, ag agent.Agent) (*Bridge, *changeLog, *engine.Engine, domain.Session, *bytes.Buffer) {
	t.Helper()
	return headlessWorkspaceFor(t, ag, domain.Session{
		ID: "FF-001", Num: 1, Kind: domain.KindFreeform, Title: "Dark mode", Slug: "dark-mode",
		Stage: domain.StageOpen,
	})
}

// startSession opens f's session and sends its opening turn.
func startSession(t *testing.T, eng *engine.Engine, f domain.Session) {
	t.Helper()
	ctx := context.Background()
	ff, err := eng.OpenFreeform(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	if err := ff.Kickoff(ctx); err != nil {
		t.Fatal(err)
	}
}

// testPNG is the smallest valid PNG: a 1x1 image, used wherever a test
// needs bytes that sniff as image/png without caring what they show.
var testPNG = []byte{
	0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d,
	0x49, 0x48, 0x44, 0x52, 0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
	0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4, 0x89, 0x00, 0x00, 0x00,
	0x0a, 0x49, 0x44, 0x41, 0x54, 0x78, 0x9c, 0x63, 0x00, 0x01, 0x00, 0x00,
	0x05, 0x00, 0x01, 0x0d, 0x0a, 0x2d, 0xb4, 0x00, 0x00, 0x00, 0x00, 0x49,
	0x45, 0x4e, 0x44, 0xae, 0x42, 0x60, 0x82,
}

// cardAgainst reads id's current pinned decision's Against.Token, if it
// has one — the design gate a fresh interactive attach pins as soon as
// its kickoff turn idles, here, which every send against that session must
// carry or be refused "moved".
func sessionAgainst(t *testing.T, ctx context.Context, b *Bridge, id domain.SessionID) string {
	t.Helper()
	c, err := b.Session(ctx, string(id))
	if err != nil {
		t.Fatal(err)
	}
	if c.Decision == nil {
		return ""
	}
	return c.Decision.Against.Token
}

// TestWebSendAttachmentsSteer asserts that a line typed to a session carrying an attachment id goes through, on a backend
// whose capability says it can take images.
func TestWebSendAttachmentsSteer(t *testing.T) {
	ag := agent.NewFake("ack")
	ag.Caps.Images = true
	unregister := agent.RegisterCapabilities("fake", ag.Caps)
	defer unregister()
	b, log, eng, f, _ := attachWorkspace(t, ag)
	log.waitFor(t, "workspace", func(c webapi.Change) bool { return c.Kind == webapi.ChangeWorkspace })

	ctx := context.Background()
	startSession(t, eng, f)
	waitSessionIdle(t, eng, f.ID)

	ref, err := b.PutAttachment(bytes.NewReader(testPNG), "shot.png")
	if err != nil {
		t.Fatal(err)
	}
	res, err := b.Send(ctx, string(f.ID), webapi.SendRequest{
		Text: "look at this", Attachments: []string{ref.ID}, Against: sessionAgainst(t, ctx, b, f.ID),
	}, "Simon")
	if err != nil {
		t.Fatal(err)
	}
	if res.Route != webapi.RouteFreeform {
		t.Fatalf("route = %s, want freeform", res.Route)
	}
	waitSessionIdle(t, eng, f.ID)

	transcript := eng.Freeform(f.ID).Snapshot().Transcript
	var found *engine.Message
	for i := range transcript {
		if transcript[i].Content == "look at this" {
			found = &transcript[i]
		}
	}
	if found == nil {
		t.Fatalf("transcript has no message with the sent text: %+v", transcript)
	}
	if len(found.Images) != 1 || found.Images[0].Name != "shot.png" {
		t.Fatalf("transcript image = %+v, want name %q (what was uploaded, not its content hash)", found.Images, "shot.png")
	}
}

// TestWebSendAttachmentsRefusedOnVerb asserts that a route other than
// steer, consult or a freeform turn refuses a line carrying images with a
// 4xx, rather than silently dropping them or routing text-only — this
// caught the RouteMenu early-return skipping the check entirely.
func TestWebSendAttachmentsRefusedOnVerb(t *testing.T) {
	ag := agent.NewFake("ack")
	ag.Caps.Images = true
	unregister := agent.RegisterCapabilities("fake", ag.Caps)
	defer unregister()
	b, log, eng, f, _ := attachWorkspace(t, ag)
	log.waitFor(t, "workspace", func(c webapi.Change) bool { return c.Kind == webapi.ChangeWorkspace })

	ctx := context.Background()
	startSession(t, eng, f)
	waitSessionIdle(t, eng, f.ID)

	ref, err := b.PutAttachment(bytes.NewReader(testPNG), "shot.png")
	if err != nil {
		t.Fatal(err)
	}
	// "/pause" is a verb, not a turn to a running agent: the composer
	// classifies it as RouteVerb (or RouteMenu), never one of the three
	// routes images are allowed on.
	_, err = b.Send(ctx, string(f.ID), webapi.SendRequest{
		Text: "/pause", Attachments: []string{ref.ID}, Against: sessionAgainst(t, ctx, b, f.ID),
	}, "Simon")
	var werr *WebError
	if !errors.As(err, &werr) || werr.Code != WebBadRequest {
		t.Fatalf("err = %v, want a WebBadRequest refusal", err)
	}
}

// TestWebSendAttachmentsUnknownID asserts that an unresolvable attachment
// id is refused with a 4xx and never reaches the engine.
func TestWebSendAttachmentsUnknownID(t *testing.T) {
	b, log, eng, f, _ := attachWorkspace(t, agent.NewFake("ack"))
	log.waitFor(t, "workspace", func(c webapi.Change) bool { return c.Kind == webapi.ChangeWorkspace })

	ctx := context.Background()
	startSession(t, eng, f)
	waitSessionIdle(t, eng, f.ID)
	_, err := b.Send(ctx, string(f.ID), webapi.SendRequest{
		Text: "hello", Attachments: []string{"not-a-real-id"}, Against: sessionAgainst(t, ctx, b, f.ID),
	}, "Simon")
	var werr *WebError
	if !errors.As(err, &werr) || werr.Code != WebBadRequest {
		t.Fatalf("err = %v, want a WebBadRequest refusal", err)
	}
}

// composerOf is b.Composer once the workspace has the session's row: the first
// workspace change can come before the rows are loaded.
func composerOf(t *testing.T, b *Bridge, id domain.SessionID) webapi.Composer {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		comp, err := b.Composer(context.Background(), string(id), "hello")
		var werr *WebError
		if err == nil {
			return comp
		}
		if !errors.As(err, &werr) || werr.Code != WebNotFound || time.Now().After(deadline) {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestComposerImagesFollowsBackend asserts that Composer.Images tracks
// the session's live session capability: true on a capable backend, false
// on one without it.
func TestComposerImagesFollowsBackend(t *testing.T) {
	ag := agent.NewFake("ack")
	ag.Caps.Images = true
	unregister := agent.RegisterCapabilities("fake", ag.Caps)
	defer unregister()
	b, log, eng, f, _ := attachWorkspace(t, ag)
	log.waitFor(t, "workspace", func(c webapi.Change) bool { return c.Kind == webapi.ChangeWorkspace })

	startSession(t, eng, f)
	comp := composerOf(t, b, f.ID)
	if !comp.Images {
		t.Errorf("composer.Images = false on a capable backend")
	}
	unregister()

	ag2 := agent.NewFake("ack") // Caps.Images left false
	unregister2 := agent.RegisterCapabilities("fake", ag2.Caps)
	defer unregister2()
	b2, log2, eng2, f2, _ := attachWorkspace(t, ag2)
	log2.waitFor(t, "workspace", func(c webapi.Change) bool { return c.Kind == webapi.ChangeWorkspace })
	startSession(t, eng2, f2)
	comp2 := composerOf(t, b2, f2.ID)
	if comp2.Images {
		t.Errorf("composer.Images = true on a backend without the capability")
	}
}

// TestCreateCardUnknownAttachmentMintsNothing asserts that an unresolvable
// attachment id refuses the create before any session is minted.
func TestCreateSessionUnknownAttachmentMintsNothing(t *testing.T) {
	b, _, _, _, _ := attachWorkspace(t, agent.NewFake("ack"))
	ctx := context.Background()
	var store *state.Store
	if err := b.Do(ctx, func(m *Shell) tea.Cmd { store = m.store; return nil }); err != nil {
		t.Fatal(err)
	}
	before, err := store.ListSessions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, err = b.CreateSession(ctx, webapi.CreateSessionRequest{
		Kind: "feature", Title: "Fix the broken layout", Attachments: []string{"not-a-real-id"},
	}, "Simon")
	var werr *WebError
	if !errors.As(err, &werr) || werr.Code != WebBadRequest {
		t.Fatalf("err = %v, want a WebBadRequest refusal", err)
	}
	after, err := store.ListSessions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) {
		t.Errorf("minted %d session(s) despite the unknown attachment", len(after)-len(before))
	}
}

// TestCreateCardAttachmentsRideTheSessionFirstTurn asserts that a session
// (a freeform session) started with a first message that carries attachment
// ids delivers those images to the session's first turn itself, the way a
// capable backend takes them — not only as links in the text.
func TestCreateSessionAttachmentsRideTheSessionFirstTurn(t *testing.T) {
	ag := agent.NewFake("ack")
	ag.Caps.Images = true
	unregister := agent.RegisterCapabilities("fake", ag.Caps)
	defer unregister()
	b, _, eng, _, _ := attachWorkspace(t, ag)
	ctx := context.Background()

	ref, err := b.PutAttachment(bytes.NewReader(testPNG), "shot.png")
	if err != nil {
		t.Fatal(err)
	}
	c, err := b.CreateSession(ctx, webapi.CreateSessionRequest{
		Kind:        "freeform",
		Description: "Fix the header: the screenshot shows it wrapping.\n\nSee the attached image.",
		Attachments: []string{ref.ID},
	}, "Simon")
	if err != nil {
		t.Fatal(err)
	}
	id := domain.SessionID(c.ID)

	deadline := time.Now().Add(10 * time.Second)
	var snap engine.Snapshot
	for time.Now().Before(deadline) {
		if ff := eng.Freeform(id); ff != nil {
			snap = ff.Snapshot()
			if !snap.Busy && len(snap.Transcript) > 0 {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
		if time.Now().After(deadline) {
			t.Fatalf("%s's first turn never settled: %+v", id, snap)
		}
	}
	var found *engine.Message
	for i := range snap.Transcript {
		if snap.Transcript[i].Author == "user" {
			found = &snap.Transcript[i]
			break
		}
	}
	if found == nil {
		t.Fatalf("transcript has no user turn: %+v", snap.Transcript)
	}
	if len(found.Images) != 1 || found.Images[0].Name != "shot.png" {
		t.Fatalf("first turn images = %+v, want shot.png", found.Images)
	}
	if strings.Contains(found.Content, "Attached image:") {
		t.Errorf("a capable backend got the image by path line: %q", found.Content)
	}
}
