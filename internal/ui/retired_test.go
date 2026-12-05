package ui

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/ui/theme"
	"github.com/morphis/gummi/internal/webapi"
)

// An old database's feature left at verify still loads, sits in the
// retired group on both faces with its type word, shows no stage, and is
// never run.
func TestAnOldRetiredRowLoadsShowsRetiredAndNeverRuns(t *testing.T) {
	ws, store := uiRepo(t)
	eng := engine.New(engine.Config{
		Agents: singleAgent(agent.NewFake("x")), Store: store, Workspace: ws, Model: "fake-model",
	})
	t.Cleanup(func() { eng.Close() })
	m := NewShell(theme.GummiDark(), "v0-test")
	m.now = func() time.Time { return fixedTime }
	m.Attach(store, ws)
	m.AttachEngine(eng)
	model, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m = model.(*Shell)
	f := mkSession(t, store, 7, "an old feature", domain.StageVerify)
	m = pump(t, m, m.loadRows)

	r, ok := m.rowByID(f.ID)
	if !ok || r.F.Stage != domain.StageVerify || r.F.Kind != domain.KindFeature {
		t.Fatalf("the old row did not load as it was left: %+v (ok=%v)", r.F, ok)
	}
	if got := m.groupOf(r, false); got != "RETIRED" {
		t.Errorf("group = %q, want RETIRED", got)
	}
	if line := ansi.Strip(m.sessionLine(r, 1, false, true, 80)); !strings.Contains(line, "Feature") || !strings.Contains(line, "an old feature") {
		t.Errorf("row = %q, want its type word and title", line)
	}
	row := m.webRow(r)
	if row.Status != webapi.StatusRetired || row.Type != "Feature" {
		t.Errorf("web row = %+v, want retired, typed Feature", row)
	}

	m.sel = 0
	m.sessionOpen = true
	page := ansi.Strip(m.threadView(96, 30))
	if !strings.Contains(page, "retired feature") || !strings.Contains(page, "read-only") || strings.Contains(page, "verify") {
		t.Errorf("the page does not read as a plain retired row:\n%s", page)
	}

	if _, err := eng.OpenFreeform(context.Background(), r.F); err == nil {
		t.Error("the engine ran a retired workflow session")
	}
}
