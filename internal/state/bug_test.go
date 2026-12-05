package state

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/morphis/gummi/internal/domain"
)

func bug(num int, title, ref string) *domain.Session {
	id, _ := domain.NewID(domain.KindBug, num)
	slug, _ := domain.Slugify(title)
	now := time.Now().UTC()
	return &domain.Session{
		ID: id, Num: num, Kind: domain.KindBug, Title: title, Slug: slug,
		Stage: domain.StageTodo, ExternalRef: ref,
		CreatedAt: now, UpdatedAt: now,
	}
}

func TestStoreRoundTripsBugFields(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()

	b := bug(1, "Crash on empty input", "https://github.com/o/r/issues/9")
	if err := s.CreateSession(ctx, b); err != nil {
		t.Fatalf("create bug: %v", err)
	}
	got, err := s.GetSession(ctx, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind != domain.KindBug {
		t.Errorf("kind = %q, want bug", got.Kind)
	}
	if got.ExternalRef != b.ExternalRef {
		t.Errorf("external_ref = %q, want %q", got.ExternalRef, b.ExternalRef)
	}
}

func TestSessionByExternalRef(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()

	b := bug(1, "Login loops", "https://github.com/o/r/issues/42")
	if err := s.CreateSession(ctx, b); err != nil {
		t.Fatal(err)
	}
	got, err := s.SessionByExternalRef(ctx, "https://github.com/o/r/issues/42")
	if err != nil {
		t.Fatalf("lookup by ref: %v", err)
	}
	if got.ID != b.ID {
		t.Errorf("got %s, want %s", got.ID, b.ID)
	}
	// a miss and an empty ref both report ErrNotFound (never a false match).
	if _, err := s.SessionByExternalRef(ctx, "https://github.com/o/r/issues/999"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown ref err = %v, want ErrNotFound", err)
	}
	if _, err := s.SessionByExternalRef(ctx, ""); !errors.Is(err, ErrNotFound) {
		t.Errorf("empty ref err = %v, want ErrNotFound", err)
	}
}

// A bug used to have its own workflow graph; there is one graph now, so
// what used to distinguish a bug's transitions from a feature's is gone
// along with the test that pinned the difference. The kind still selects
// the session's CONTRACT (its artifact template, its stage hints) — that is
// covered where those live, not here.

// A session is named by its number alone, with or without the "#" a person
// reads it with; its canonical id and an external ref still resolve, and a
// ref that happens to be a number keeps naming its own session when another
// session has that number.
func TestResolveSessionReadsANumberAnIDOrARef(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()

	b := bug(7, "Login loops", "42")
	if err := s.CreateSession(ctx, b); err != nil {
		t.Fatal(err)
	}
	for _, arg := range []string{"7", "#7", " 7 ", "007", string(b.ID), "42"} {
		got, err := s.ResolveSession(ctx, arg)
		if err != nil || got.ID != b.ID {
			t.Errorf("ResolveFeature(%q) = %s, %v; want %s", arg, got.ID, err, b.ID)
		}
	}
	for _, arg := range []string{"8", "#8", "FD-007", "", "#", "seven"} {
		if _, err := s.ResolveSession(ctx, arg); !errors.Is(err, ErrNotFound) {
			t.Errorf("ResolveFeature(%q) err = %v, want ErrNotFound", arg, err)
		}
	}

	other := bug(42, "Other", "")
	if err := s.CreateSession(ctx, other); err != nil {
		t.Fatal(err)
	}
	for arg, want := range map[string]domain.SessionID{"42": b.ID, "#42": other.ID, string(other.ID): other.ID} {
		if got, err := s.ResolveSession(ctx, arg); err != nil || got.ID != want {
			t.Errorf("ResolveFeature(%q) = %s, %v; want %s", arg, got.ID, err, want)
		}
	}
}
