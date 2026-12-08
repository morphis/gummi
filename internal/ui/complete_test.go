package ui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/ui/theme"
	"github.com/morphis/gummi/internal/webapi"
)

func TestSessionSlashAutocompleteTabAndNav(t *testing.T) {
	m, eng := agentWorkspace(t, &agent.Fake{Caps: agent.Capabilities{Compact: true}})
	r := freeformRow(7, "tidy the parser", true)
	if err := m.store.CreateSession(context.Background(), &r.F); err != nil {
		t.Fatal(err)
	}
	ff, err := eng.OpenFreeform(context.Background(), r.F)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(ff.WorkDir(), ".claude", "commands", "review.md")
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("---\ndescription: review the diff\n---\nReview $ARGUMENTS."), 0o600); err != nil {
		t.Fatal(err)
	}

	m.rows = []sessionRow{r}
	m.sel = 0
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 36})
	m.openSession()

	// Typing "/" opens inline completions visible in the rendered thread.
	m = typeString(t, m, "/")
	if !m.completionsVisible() {
		t.Fatal("typing '/' did not open inline completions")
	}
	view := m.View().Content
	if !strings.Contains(view, "/rename") || !strings.Contains(view, "/compact") {
		t.Errorf("slash popup missing expected visible commands:\n%s", view)
	}
	foundReview := false
	for _, it := range m.comp.items {
		if it.Text == "/review " {
			foundReview = true
			break
		}
	}
	if !foundReview {
		t.Errorf("slash completions missing project command /review: %+v", m.comp.items)
	}

	// Navigating down and pressing Enter accepts the highlighted command.
	wantSecond := m.comp.items[1].Text
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	if m.comp.cursor != 1 || !m.comp.touched {
		t.Fatalf("down arrow did not advance cursor: cursor=%d touched=%v", m.comp.cursor, m.comp.touched)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := m.threadInput.Value(); got != wantSecond {
		t.Fatalf("after down+enter composer = %q, want %q", got, wantSecond)
	}
	if m.completionsVisible() {
		t.Error("completions remained visible after accepting")
	}

	// Typing a partial prefix "/rev" and pressing Tab accepts "/review ".
	m.threadInput.Reset()
	m.resetCompletions()
	m = typeString(t, m, "/rev")
	if !m.completionsVisible() || len(m.comp.items) != 1 || m.comp.items[0].Text != "/review " {
		t.Fatalf("completions for /rev = %+v, want [/review ]", m.comp.items)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	if got := m.threadInput.Value(); got != "/review " {
		t.Fatalf("after Tab composer = %q, want %q", got, "/review ")
	}
}

func TestSessionSlashAutocompleteEscDismissesWithoutLeaving(t *testing.T) {
	m, _ := agentWorkspace(t, &agent.Fake{})
	r := freeformRow(7, "tidy the parser", true)
	m.rows = []sessionRow{r}
	m.sel = 0
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 36})
	m.openSession()

	m = typeString(t, m, "/re")
	if !m.completionsVisible() {
		t.Fatal("expected completions for /re")
	}
	// Esc dismisses the popup while keeping the session open and composer focused.
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.completionsVisible() {
		t.Error("esc did not dismiss completion popup")
	}
	if !m.sessionOpen || !m.threadInput.Focused() {
		t.Errorf("esc left session/composer: sessionOpen=%v focused=%v", m.sessionOpen, m.threadInput.Focused())
	}
	if m.threadInput.Value() != "/re" {
		t.Errorf("esc altered composer text: %q", m.threadInput.Value())
	}
}

func TestDraftSlashAutocompleteAndBuiltinRun(t *testing.T) {
	m, _ := agentWorkspace(t, &agent.Fake{})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 36})
	m.OpenNewSession()

	m = typeString(t, m, "/sp")
	if !m.completionsVisible() || len(m.comp.items) != 1 || m.comp.items[0].Text != "/spend " {
		t.Fatalf("draft completions for /sp = %+v, want [/spend ]", m.comp.items)
	}
	view := m.View().Content
	if !strings.Contains(view, "/spend") {
		t.Errorf("draft view missing completion popup:\n%s", view)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	if got := m.threadInput.Value(); got != "/spend " {
		t.Fatalf("after Tab in draft composer = %q, want %q", got, "/spend ")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if !m.Overlay.Contains("spend") {
		t.Error("submitting /spend in draft did not open spend overlay")
	}
}

func TestMentionAcceptPreservesLeadingPrompt(t *testing.T) {
	m, _ := agentWorkspace(t, &agent.Fake{})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 36})
	m.OpenNewSession()
	m.threadInput.SetValue("check @rea")
	m.threadInput.CursorEnd()
	m.comp.query = "check @rea"
	m.comp.items = []webapi.Completion{{Text: "@README.md ", Detail: "file", Group: "file"}}

	m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	if got := m.threadInput.Value(); got != "check @README.md " {
		t.Fatalf("after @ Tab composer = %q, want %q", got, "check @README.md ")
	}
}

func TestSessionSlashAutocompleteAttachedRemoteNoEngine(t *testing.T) {
	m := NewShell(theme.GummiDark(), "v0-test")
	r := freeformRow(7, "attached session", true)
	m.remote = &remoteState{
		ctx:         context.Background(),
		rows:        map[domain.SessionID]webapi.Row{},
		sessions:    map[domain.SessionID]webapi.Session{},
		snaps:       map[domain.SessionID]engine.Snapshot{r.F.ID: {Objective: &domain.Objective{Text: "ship it", State: domain.ObjectiveActive}}},
		threads:     map[domain.SessionID][]webapi.Item{},
		sessApplied: map[domain.SessionID]uint64{},
	}
	m.rows = []sessionRow{r}
	m.sel = 0
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 36})
	m.openSession()

	// Typing "/" in attached mode (m.engine == nil, m.store == nil) must not panic.
	m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	if !m.completionsVisible() {
		t.Fatal("typing '/' in attached remote mode did not open inline completions")
	}
	var gotObjDefault string
	for _, a := range m.webActions(r) {
		if a.ID == "objective" {
			gotObjDefault = a.Default
			break
		}
	}
	if gotObjDefault != "ship it" {
		t.Fatalf("objective default in attached remote mode = %q, want %q", gotObjDefault, "ship it")
	}
}
