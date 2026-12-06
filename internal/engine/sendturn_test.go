package engine

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/morphis/gummi/internal/agent"
)

// turner is the test-visible slice of *agent.Fake's session: the Turns it
// recorded, without naming the unexported fakeSession type.
type turner interface {
	Turns() []agent.Turn
}

func putTestImage(t *testing.T, e *Engine) AttachmentRef {
	t.Helper()
	png := []byte{
		0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d,
		0x49, 0x48, 0x44, 0x52, 0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
		0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4, 0x89, 0x00, 0x00, 0x00,
		0x0a, 0x49, 0x44, 0x41, 0x54, 0x78, 0x9c, 0x63, 0x00, 0x01, 0x00, 0x00,
		0x05, 0x00, 0x01, 0x0d, 0x0a, 0x2d, 0xb4, 0x00, 0x00, 0x00, 0x00, 0x49,
		0x45, 0x4e, 0x44, 0xae, 0x42, 0x60, 0x82,
	}
	ref, err := e.Attachments().Put(bytes.NewReader(png), "shot.png")
	if err != nil {
		t.Fatal(err)
	}
	return AttachmentRef{ID: ref.ID, Name: ref.Name, MediaType: ref.MediaType, Size: ref.Size}
}

func TestSendTurnDeliversImages(t *testing.T) {
	ctx := context.Background()
	f := freeformSession(1, "Dark mode")
	ag := agent.NewFake("ack")
	ag.Caps.Images = true
	unregister := agent.RegisterCapabilities("fake", ag.Caps)
	defer unregister()
	e := newEngine(t, ag)
	s := attach(t, e, f)
	waitFor(t, e, EventStarted)
	waitTurn(t, e) // the kickoff turn (agent speaks first) completes

	ref := putTestImage(t, e)
	if err := e.Freeform(f.ID).SendTurn(ctx, "look at this", []AttachmentRef{ref}); err != nil {
		t.Fatal(err)
	}

	tn, ok := s.agent().(turner)
	if !ok {
		t.Fatal("fake session does not expose Turns()")
	}
	turns := tn.Turns()
	last := turns[len(turns)-1]
	if len(last.Images) != 1 {
		t.Fatalf("Turns() = %+v, want the last turn to carry one image", turns)
	}
	if last.Images[0].MediaType != "image/png" {
		t.Errorf("image media type = %q, want image/png", last.Images[0].MediaType)
	}

	// The fake replies on its own goroutine, so its answer may already
	// follow the user's message: find that message rather than take the
	// last one.
	var sent []AttachmentRef
	for _, m := range s.Snapshot().Transcript {
		if len(m.Images) > 0 {
			sent = m.Images
		}
	}
	if len(sent) != 1 || sent[0].ID != ref.ID {
		t.Fatalf("transcript's user message Images = %+v, want %+v", sent, ref)
	}
}

func TestSendTurnRefusesWithoutImageCapability(t *testing.T) {
	ctx := context.Background()
	f := freeformSession(1, "Dark mode")
	ag := agent.NewFake("ack") // Caps.Images left false
	unregister := agent.RegisterCapabilities("fake", ag.Caps)
	defer unregister()
	e := newEngine(t, ag)
	s := attach(t, e, f)
	waitFor(t, e, EventStarted)
	waitTurn(t, e) // the kickoff turn (agent speaks first) completes

	ref := putTestImage(t, e)
	before := len(s.Snapshot().Transcript)
	err := e.Freeform(f.ID).SendTurn(ctx, "look at this", []AttachmentRef{ref})
	if !errors.Is(err, agent.ErrImagesUnsupported) {
		t.Fatalf("err = %v, want ErrImagesUnsupported", err)
	}
	if after := len(s.Snapshot().Transcript); after != before {
		t.Fatalf("refused turn changed the transcript: %d -> %d entries", before, after)
	}
}

func TestSendTurnImagesSurviveRestore(t *testing.T) {
	ctx := context.Background()
	ws, store := newRepo(t)
	f := freeformSession(1, "Dark mode")
	createSession(t, store, f)
	ag := agent.NewFake("ack")
	ag.Caps.Images = true
	unregister := agent.RegisterCapabilities("fake", ag.Caps)
	defer unregister()
	e := persistEngine(t, ag, ws, store)
	attach(t, e, f)
	waitFor(t, e, EventStarted)
	waitTurn(t, e) // the kickoff turn (agent speaks first) completes

	ref := putTestImage(t, e)
	if err := e.Freeform(f.ID).SendTurn(ctx, "look at this", []AttachmentRef{ref}); err != nil {
		t.Fatal(err)
	}
	waitTurn(t, e)

	snaps, err := store.LoadConversations(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(snaps) != 1 {
		t.Fatalf("LoadConversations returned %d snapshots, want 1", len(snaps))
	}
	var found bool
	for _, m := range snaps[0].Transcript {
		if m.Author == "user" && len(m.Images) == 1 && m.Images[0].ID == ref.ID {
			found = true
		}
	}
	if !found {
		t.Fatalf("restored transcript missing the image ref: %+v", snaps[0].Transcript)
	}
}
