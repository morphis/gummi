package sessionmint

import (
	"context"
	"strings"
	"testing"

	"github.com/morphis/gummi/internal/domain"
)

// TestMintAFreeformCard: it comes out at domain.StageOpen with an envelope
// and no artifact — every structural thing a session has, and none of the
// graph.
func TestMintAFreeformSession(t *testing.T) {
	store, ws := newTestWorkspace(t)
	f, err := Mint(context.Background(), store, ws, Input{
		Description: "Drop the leaked pty fd\n\nThe copilot adapter keeps one per idle timeout.",
		Envelope:    400,
	})
	if err != nil {
		t.Fatal(err)
	}
	if f.Stage != domain.StageOpen {
		t.Errorf("stage = %q, want %q: a freeform session starts outside the graph", f.Stage, domain.StageOpen)
	}
	if !strings.HasPrefix(string(f.ID), "FF-") {
		t.Errorf("id = %s, want an FF- id", f.ID)
	}
	if f.Slug != "drop-the-leaked-pty-fd" {
		t.Errorf("slug = %q, want drop-the-leaked-pty-fd", f.Slug)
	}
	if f.Budget.Envelope != 400 {
		t.Errorf("envelope = %d, want the one floor a freeform session keeps", f.Budget.Envelope)
	}
	if err := f.Validate(); err != nil {
		t.Errorf("a minted freeform session does not validate: %v", err)
	}
	// No artifact: the description is the opening turn of its
	// session and the thread is the record. The overflow past the title
	// would have seeded a feature's Problem section — here there is
	// nothing to seed it into.
	if f.ArtifactPath() != "" {
		t.Errorf("artifact path = %q, want none", f.ArtifactPath())
	}
}
