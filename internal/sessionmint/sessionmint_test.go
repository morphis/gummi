package sessionmint

import (
	"context"
	"testing"

	"github.com/morphis/gummi/internal/state"
)

// newTestWorkspace builds a throwaway workspace + store pair in an empty
// directory: a workspace needs no git repository.
func newTestWorkspace(t *testing.T) (*state.Store, state.Workspace) {
	t.Helper()
	ws, err := state.Init(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store, err := state.OpenStore(ws.DBFile())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	return store, ws
}

// TestMintPropagatesTheRef: an ExternalRef persists untouched.
func TestMintPropagatesTheRef(t *testing.T) {
	store, ws := newTestWorkspace(t)
	f, err := Mint(context.Background(), store, ws, Input{
		Description: "checkpointed session", Envelope: 2400,
		ExternalRef: "gh-123",
	})
	if err != nil {
		t.Fatal(err)
	}
	if f.ExternalRef != "gh-123" {
		t.Errorf("external ref = %q, want gh-123", f.ExternalRef)
	}
}

// TestMintSequenceIncrements: two mints in the same workspace get
// consecutive numbers.
func TestMintSequenceIncrements(t *testing.T) {
	store, ws := newTestWorkspace(t)
	ctx := context.Background()
	f1, err := Mint(ctx, store, ws, Input{Description: "first", Envelope: 2400})
	if err != nil {
		t.Fatal(err)
	}
	f2, err := Mint(ctx, store, ws, Input{Description: "second", Envelope: 2400})
	if err != nil {
		t.Fatal(err)
	}
	if f2.Num != f1.Num+1 {
		t.Errorf("f2.Num = %d, want %d", f2.Num, f1.Num+1)
	}
}

// TestMintTakesTheNameItWasGiven: a Title is the session's title and spells
// its slug, and the opening's own first line is kept as the one-liner;
// with none, the first line is the title as before.
func TestMintTakesTheNameItWasGiven(t *testing.T) {
	store, ws := newTestWorkspace(t)
	f, err := Mint(context.Background(), store, ws, Input{
		Description: "the login page loops for SSO users\n\nit started after the IdP move",
		Title:       "SSO login loop", Envelope: 2400,
	})
	if err != nil {
		t.Fatal(err)
	}
	if f.Title != "SSO login loop" || f.Slug != "sso-login-loop" || f.OneLiner != "the login page loops for SSO users" {
		t.Errorf("title=%q slug=%q oneLiner=%q", f.Title, f.Slug, f.OneLiner)
	}
	g, err := Mint(context.Background(), store, ws, Input{Description: "Dark mode toggle", Envelope: 2400})
	if err != nil {
		t.Fatal(err)
	}
	if g.Title != "Dark mode toggle" {
		t.Errorf("unnamed title = %q", g.Title)
	}
}

// TestMintGrillMeStripsCommandFromTitle: opening a session with "/grill-me"
// titles it after the topic rather than the command word, and a bare
// "/grill-me" still mints cleanly.
func TestMintGrillMeStripsCommandFromTitle(t *testing.T) {
	store, ws := newTestWorkspace(t)
	ctx := context.Background()
	f, err := Mint(ctx, store, ws, Input{Description: "/grill-me redesign the auth layer", Envelope: 5})
	if err != nil {
		t.Fatal(err)
	}
	if f.Title != "redesign the auth layer" {
		t.Errorf("title = %q, want %q", f.Title, "redesign the auth layer")
	}
	bare, err := Mint(ctx, store, ws, Input{Description: "/grill-me", Envelope: 5})
	if err != nil {
		t.Fatal(err)
	}
	if bare.Title != "Grill me" {
		t.Errorf("bare title = %q, want %q", bare.Title, "Grill me")
	}
}
