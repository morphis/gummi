package ui

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/ui/theme"
)

// TestDuplicateFromActionListOpensConfirm: duplicating asks before
// minting the copy, like every other session-level action with side
// effects. It has no accelerator any more — y is "yes" in the very
// confirm this action raises — so the action list is the way in.
func TestDuplicateFromActionListOpensConfirm(t *testing.T) {
	ws, store := uiRepo(t)
	m := populatedShell(80, 24)
	m.Attach(store, ws) // workspace keys are gated on an attached store
	m.runSessionAction(sessionAction{id: "duplicate"})
	if !m.Overlay.Contains("confirm-duplicate") {
		t.Fatal("the duplicate action did not open its confirm dialog")
	}
}

// TestDuplicateNoLongerOnY guards the collision that motivated moving
// it: y raised the duplicate confirm and was also "yes" inside it, so
// one letter meant two things a single keystroke apart.
func TestDuplicateNoLongerOnY(t *testing.T) {
	ws, store := uiRepo(t)
	m := populatedShell(80, 24)
	m.Attach(store, ws)
	m.handleKey(tea.KeyPressMsg{Code: 'y', Text: "y"})
	if m.Overlay.HasDialogs() {
		t.Fatal("y still opens a dialog on the workspace")
	}
}

// TestDuplicateRefusesARetiredCard: a retired workflow session is never
// run again, so there is nothing to copy it into.
func TestDuplicateRefusesARetiredSession(t *testing.T) {
	ws, store := uiRepo(t)
	m := NewShell(theme.GummiDark(), "v0-test")
	m.Attach(store, ws)
	f := mkSession(t, store, 1, "crash on empty diff", domain.StageImplement)
	nm, ok := m.duplicateSession(f.ID)().(noticeMsg)
	if !ok || !nm.isErr || !strings.Contains(nm.text, "retired workflow session") {
		t.Fatalf("duplicate of a retired session = %#v, want a refusal", nm)
	}
	if _, err := store.GetSession(context.Background(), "FD-002"); err == nil {
		t.Error("a copy was minted anyway")
	}
}

// TestDuplicateCarriesNoneOfWhatHappened: everything deliberately not
// carried stays unset on the copy — the external ref, the spend and the
// session backend/model.
func TestDuplicateCarriesNoneOfWhatHappened(t *testing.T) {
	ws, store := uiRepo(t)
	ctx := context.Background()
	m := NewShell(theme.GummiDark(), "v0-test")
	m.now = func() time.Time { return time.Date(2026, 7, 17, 0, 0, 0, 0, time.UTC) }
	m.Attach(store, ws)

	// the source carries one of everything, so each negative assertion
	// below has a value it could have wrongly inherited.
	now := m.now()
	src := domain.Session{
		ID: "FF-001", Num: 1, Kind: domain.KindFreeform,
		Title: "Crash on empty diff", OneLiner: "An empty diff panics the renderer.",
		Slug: "crash-on-empty-diff", Stage: domain.StageOpen,
		Budget:      domain.Budget{Envelope: 500},
		Severity:    domain.SeverityHigh,
		ExternalRef: "https://github.com/o/r/issues/7",
		CreatedAt:   now, UpdatedAt: now,
	}
	if err := store.CreateSession(ctx, &src); err != nil {
		t.Fatal(err)
	}
	if err := store.AddSpend(ctx, src.ID, 12.5, 0, 1000, 2000); err != nil {
		t.Fatal(err)
	}

	if msg := m.duplicateSession(src.ID)(); msg != nil {
		if nm, ok := msg.(noticeMsg); ok && nm.isErr {
			t.Fatalf("duplicate failed: %s", nm.text)
		}
	}

	dup, err := store.GetSession(ctx, "FF-002")
	if err != nil {
		t.Fatal(err)
	}
	if dup.ExternalRef != "" {
		t.Errorf("copy inherited external ref %q — dedupe lookups must stay unambiguous", dup.ExternalRef)
	}
	if !dup.Spend.Zero() {
		t.Errorf("copy inherited spend: %+v", dup.Spend)
	}
	if dup.SessionBackend != "" || dup.SessionModel != "" {
		t.Errorf("copy inherited session backend/model %q/%q", dup.SessionBackend, dup.SessionModel)
	}
}

// TestDuplicateFeatureFreshCopy: duplicating a session mints a new one
// that inherits how the work is run (title, one-liner, profile, envelope)
// but none of what happened (spend, external ref) — and leaves the
// original untouched.
func TestDuplicateSessionFreshCopy(t *testing.T) {
	ws, store := uiRepo(t)
	ctx := context.Background()
	m := NewShell(theme.GummiDark(), "v0-test")
	m.now = func() time.Time { return time.Date(2026, 7, 17, 0, 0, 0, 0, time.UTC) }
	m.Attach(store, ws)

	// the original: an external ref, real spend, a stage past todo — none
	// of it may leak into the copy
	now := m.now()
	src := domain.Session{
		ID: "FF-001", Num: 1, Kind: domain.KindFreeform, Title: "Add a healthz endpoint",
		OneLiner: "So the load balancer can check liveness.",
		Slug:     "add-a-healthz-endpoint", Stage: domain.StageOpen,
		Budget:      domain.Budget{Envelope: 500},
		ExternalRef: "https://github.com/o/r/issues/42",
		CreatedAt:   now, UpdatedAt: now,
	}
	if err := store.CreateSession(ctx, &src); err != nil {
		t.Fatal(err)
	}
	if err := store.AddSpend(ctx, src.ID, 12.5, 0, 1000, 2000); err != nil {
		t.Fatal(err)
	}

	if msg := m.duplicateSession(src.ID)(); msg != nil {
		if nm, ok := msg.(noticeMsg); ok && nm.isErr {
			t.Fatalf("duplicate failed: %s", nm.text)
		}
	}

	dup, err := store.GetSession(ctx, "FF-002")
	if err != nil {
		t.Fatal(err)
	}
	if dup.Title != src.Title || dup.OneLiner != src.OneLiner || dup.Slug != src.Slug {
		t.Errorf("copy identity = %q/%q/%q, want the original's", dup.Title, dup.OneLiner, dup.Slug)
	}
	if dup.Kind != domain.KindFreeform || dup.Stage != domain.StageOpen {
		t.Errorf("copy = %q at %q, want a session", dup.Kind, dup.Stage)
	}
	if dup.Budget.Envelope != 500 {
		t.Errorf("copy budget = %+v, want the envelope with nothing spent", dup.Budget)
	}
	if !dup.Spend.Zero() {
		t.Errorf("copy inherited spend: %+v", dup.Spend)
	}
	if dup.ExternalRef != "" {
		t.Errorf("copy inherited external ref %q — dedupe lookups must stay unambiguous", dup.ExternalRef)
	}

	orig, err := store.GetSession(ctx, src.ID)
	if err != nil {
		t.Fatal(err)
	}
	if orig.Stage != domain.StageOpen || orig.Spend.Zero() || orig.ExternalRef == "" {
		t.Errorf("original changed by duplicate: stage=%q spend=%+v ref=%q", orig.Stage, orig.Spend, orig.ExternalRef)
	}
}
