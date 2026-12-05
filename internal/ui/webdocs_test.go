package ui

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/state"
	"github.com/morphis/gummi/internal/ui/theme"
	"github.com/morphis/gummi/internal/webapi"
)

// docsWorkspace is a board with one feature card at implement, a
// worktree cut for it and one committed file on its branch.
func docsWorkspace(t *testing.T) (*WebDocs, *Shell, string) {
	t.Helper()
	m, root := newWorkspace(t)
	ctx := context.Background()
	f := domain.Feature{
		ID: "FD-001", Num: 1, Title: "Dark mode", Slug: "dark-mode",
		Stage:     domain.StageImplement,
		CreatedAt: fixedTime, UpdatedAt: fixedTime,
	}
	if err := m.store.CreateFeature(ctx, &f); err != nil {
		t.Fatal(err)
	}
	if _, err := m.wt.Create(ctx, &f); err != nil {
		t.Fatal(err)
	}
	commitWork(t, root, "FD-001")
	m = pump(t, m, m.loadRows)
	d, err := m.WebDocs("FD-001")
	if err != nil {
		t.Fatal(err)
	}
	return d, m, root
}

func TestWebDocsRefusesWhatTheBoardLacks(t *testing.T) {
	m, _ := newWorkspace(t)
	if _, err := m.WebDocs("FD-404"); !errors.Is(err, ErrNoCard) {
		t.Fatalf("an unknown card: err = %v, want ErrNoCard", err)
	}
	if _, err := m.WebThreadDocs("FD-404"); !errors.Is(err, ErrNoCard) {
		t.Fatalf("an unknown card's thread: err = %v, want ErrNoCard", err)
	}
	detached := NewShell(theme.GummiDark(), "v0-test")
	if _, err := detached.WebDocs("FD-001"); !errors.Is(err, ErrNoCard) {
		t.Fatalf("a board with no rows: err = %v, want ErrNoCard", err)
	}
}

func TestWebThreadFoldsTheLogAndServesOnlyWhatIsNew(t *testing.T) {
	_, m, _ := docsWorkspace(t)
	ctx := context.Background()
	enter, _ := json.Marshal(map[string]string{"role": "implementer", "model": "m"})
	msg, _ := json.Marshal(map[string]string{"author": string(engine.AuthorAssistant), "content": "did the thing"})
	at := fixedTime
	for _, ev := range []state.CardEvent{
		{Feature: "FD-001", Stage: domain.StageImplement, Kind: state.EventStageEnter, At: at, Payload: string(enter)},
		{Feature: "FD-001", Stage: domain.StageImplement, Kind: state.EventMessage, At: at, Payload: string(msg)},
		{Feature: "FD-001", Stage: domain.StageImplement, Kind: state.EventTool, Status: state.StatusOK, At: at, Payload: `{"label":"edit work.txt"}`},
	} {
		if err := m.store.AppendEvent(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}
	d, err := m.WebThreadDocs("FD-001")
	if err != nil {
		t.Fatal(err)
	}
	th, err := d.Thread(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(th.Items) < 2 || th.LastSeq == 0 {
		t.Fatalf("thread = %+v, want the stage, message and tool folded in", th)
	}
	if th.Items[0].T != webapi.ItemStage || th.Items[0].Role != "implementer" {
		t.Fatalf("first item = %+v, want the implementer's stage opener", th.Items[0])
	}
	var said bool
	for _, it := range th.Items {
		if strings.Contains(it.Text, "did the thing") {
			said = true
		}
	}
	if !said {
		t.Fatalf("the assistant's message is missing from %+v", th.Items)
	}

	again, err := d.Thread(ctx, th.LastSeq)
	if err != nil {
		t.Fatal(err)
	}
	if len(again.Items) != 0 || again.Items == nil {
		t.Fatalf("a read after the newest seq returned %d items (nil=%v), want an empty non-nil list", len(again.Items), again.Items == nil)
	}
	if again.LastSeq != th.LastSeq {
		t.Fatalf("LastSeq moved from %d to %d with nothing new", th.LastSeq, again.LastSeq)
	}
}
