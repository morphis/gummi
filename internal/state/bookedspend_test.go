package state

import (
	"context"
	"testing"
)

func TestAddSpendBookedZeroAndLegacyConversion(t *testing.T) {
	ctx := context.Background()
	t.Run("fresh authoritative zero stays booked zero", func(t *testing.T) {
		s := openStore(t)
		f := feat(1, "zero")
		if err := s.CreateSession(ctx, f); err != nil {
			t.Fatal(err)
		}
		if err := s.AddSpend(ctx, f.ID, 0, 0, 4000, 2000); err != nil {
			t.Fatal(err)
		}
		got, err := s.GetSession(ctx, f.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !got.Spend.BookedCreditEquivalent || got.Spend.Credits != 0 || got.Spend.EstimatedCredits != 0 {
			t.Fatalf("spend = %+v, want a booked zero with no estimate", got.Spend)
		}
		if got := got.Spend.CreditEquivalentAt(0); got != 0 {
			t.Fatalf("credit equivalent = %v, want 0", got)
		}
	})

	t.Run("legacy raw row keeps its old fallback once", func(t *testing.T) {
		s := openStore(t)
		f := feat(2, "legacy")
		if err := s.CreateSession(ctx, f); err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.ExecContext(ctx, `
			UPDATE sessions SET spend_credits = 0, spend_est = 0,
				spend_in = 4000, spend_out = 2000, spend_credit_equivalent = 0
			WHERE id = ?`, string(f.ID)); err != nil {
			t.Fatal(err)
		}
		// The old raw row represented 6000 tokens at the default rate. A new
		// authoritative zero sample must not erase or reprice that old figure.
		if err := s.AddSpend(ctx, f.ID, 0, 0, 100, 100); err != nil {
			t.Fatal(err)
		}
		got, err := s.GetSession(ctx, f.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !got.Spend.BookedCreditEquivalent || got.Spend.Credits != 3 || got.Spend.EstimatedCredits != 3 {
			t.Fatalf("spend = %+v, want the legacy 3-credit fallback booked once", got.Spend)
		}
		if got.Spend.InputTokens != 4100 || got.Spend.OutputTokens != 2100 {
			t.Fatalf("tokens = %+v, want 4100 input and 2100 output", got.Spend)
		}
	})
}
