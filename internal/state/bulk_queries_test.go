package state

import (
	"context"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/morphis/gummi/internal/domain"
)

func TestAllClosedAtAndAllStageBreakdownsMatchPerSessionQueries(t *testing.T) {
	ws, err := Init(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	st, err := OpenStore(ws.DBFile())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	ctx := context.Background()
	base := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

	ids := []domain.SessionID{"FF-001", "FF-002", "FF-003"}
	for i, id := range ids {
		f := domain.Session{
			ID:        id,
			Num:       i + 1,
			Kind:      domain.KindFreeform,
			Title:     "Session " + string(id),
			Slug:      fmt.Sprintf("session-%d", i+1),
			Stage:     domain.StageOpen,
			CreatedAt: base,
			UpdatedAt: base,
		}
		if err := st.CreateSession(ctx, &f); err != nil {
			t.Fatal(err)
		}
		if err := st.RecordStageSpend(ctx, id, SpendSample{
			Stage:        domain.StageOpen,
			Model:        "claude-sonnet-4",
			Credits:      float64((i + 1) * 10),
			InputTokens:  1000,
			OutputTokens: 200,
		}); err != nil {
			t.Fatal(err)
		}
		if i > 0 {
			if _, err := st.CloseSession(ctx, id, "user"); err != nil {
				t.Fatal(err)
			}
		}
	}

	allClosed, err := st.AllClosedAt(ctx)
	if err != nil {
		t.Fatal(err)
	}
	allBreakdowns, err := st.AllStageBreakdowns(ctx)
	if err != nil {
		t.Fatal(err)
	}

	for _, id := range ids {
		wantClosed, err := st.ClosedAt(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if !allClosed[id].Equal(wantClosed) {
			t.Errorf("AllClosedAt[%s] = %v, want %v", id, allClosed[id], wantClosed)
		}
		wantBD, err := st.StageBreakdown(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(allBreakdowns[id], wantBD) {
			t.Errorf("AllStageBreakdowns[%s] = %+v, want %+v", id, allBreakdowns[id], wantBD)
		}
	}
}
