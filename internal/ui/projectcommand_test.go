package ui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/morphis/gummi/internal/agent"
)

// TestAProjectCommandOnAFreeformCardIsATurn: "/review" names one of the
// repository's own command files, so on a freeform session it is a turn for
// the session to expand — not a word for the "/" menu to filter by — and
// the menu offers it too. A word that names nothing still opens the menu.
func TestAProjectCommandOnAFreeformSessionIsATurn(t *testing.T) {
	m, eng := agentWorkspace(t, &agent.Fake{})
	r := freeformRow(7, "tidy the parser", true)
	if err := m.store.CreateSession(context.Background(), &r.F); err != nil {
		t.Fatal(err)
	}
	ff, err := eng.OpenFreeform(context.Background(), r.F)
	if err != nil {
		t.Fatal(err)
	}
	dir := ff.WorkDir()
	if dir == "" {
		t.Fatal("the freeform session reports no working directory")
	}
	p := filepath.Join(dir, ".claude", "commands", "review.md")
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("---\ndescription: review the diff\n---\nReview $ARGUMENTS."), 0o600); err != nil {
		t.Fatal(err)
	}

	if got := m.classifyThreadLine(r, "/review the parser", func() *threadDecision { return nil }).route; got != lineFreeformTurn {
		t.Errorf("/review routes to %v, want a freeform turn", got)
	}
	if got := m.classifyThreadLine(r, "/nosuch", func() *threadDecision { return nil }).route; got == lineFreeformTurn {
		t.Error("a word naming no command was sent as a turn")
	}
	m.rows = append(m.rows, r)
	m.sel = len(m.rows) - 1
	if got := m.webComposer(r, "/review the parser").Says; !strings.Contains(got, "/review (.claude/commands/review.md)") {
		t.Errorf("the web composer says %q for a project command", got)
	}
	if got := m.webComposer(r, "/rev").Says; !strings.Contains(got, "/review") {
		t.Errorf("the web composer says %q for a partly typed project command", got)
	}
	if got := m.webComposer(r, "/rev").Completions; len(got) != 1 || got[0].Text != "/review " || got[0].Detail != "review the diff" {
		t.Errorf("the web composer offers %+v for /rev, want /review with its description", got)
	}
	if got := m.webComposer(r, "/review ").Completions; len(got) != 0 {
		t.Errorf("a completed command still offers completions: %+v", got)
	}
	if got := m.webComposer(r, "/review the parser").Completions; len(got) != 0 {
		t.Errorf("a line already past its command word still offers completions: %+v", got)
	}
}

// TestCompactIsOfferedWhenTheBackendCompacts: "/compact" is the one
// command a freeform session offers that no file defines, and the
// composer completes it when the session's backend can compact — the same
// condition the turn itself is routed by.
func TestCompactIsOfferedWhenTheBackendCompacts(t *testing.T) {
	ag := &agent.Fake{Caps: agent.Capabilities{Compact: true}}
	m, eng := agentWorkspace(t, ag)
	r := freeformRow(7, "tidy the parser", true)
	if err := m.store.CreateSession(context.Background(), &r.F); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.OpenFreeform(context.Background(), r.F); err != nil {
		t.Fatal(err)
	}
	m.rows = append(m.rows, r)
	m.sel = len(m.rows) - 1
	got := m.webComposer(r, "/comp").Completions
	if len(got) != 1 || got[0].Text != "/compact " || got[0].Detail == "" {
		t.Errorf("/comp offers %+v, want /compact with its description", got)
	}
}

// TestGrillMeIsOfferedInSessionAndDraft: /grill-me is a first-class session
// and draft command, completing in both composers and routing as a freeform
// turn in an existing session or submitting a new session from the draft.
func TestGrillMeIsOfferedInSessionAndDraft(t *testing.T) {
	m, eng := agentWorkspace(t, &agent.Fake{})
	r := freeformRow(7, "tidy the parser", true)
	if err := m.store.CreateSession(context.Background(), &r.F); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.OpenFreeform(context.Background(), r.F); err != nil {
		t.Fatal(err)
	}
	m.rows = append(m.rows, r)
	m.sel = len(m.rows) - 1

	if got := m.classifyThreadLine(r, "/grill-me auth redesign", func() *threadDecision { return nil }).route; got != lineFreeformTurn {
		t.Errorf("/grill-me routes to %v, want a freeform turn", got)
	}
	comp := m.webComposer(r, "/grill")
	if len(comp.Completions) != 1 || comp.Completions[0].Text != "/grill-me " || comp.Completions[0].Group != "session" {
		t.Errorf("/grill session completions = %+v, want /grill-me in session group", comp.Completions)
	}
	draft := draftSlashCompletions("grill")
	if len(draft) != 1 || draft[0].Text != "/grill-me " || draft[0].Group != "session" {
		t.Errorf("/grill draft completions = %+v, want /grill-me in session group", draft)
	}
	if _, handled := m.runDraftSlashBuiltin("/grill-me auth redesign"); !handled {
		t.Error("runDraftSlashBuiltin did not handle /grill-me")
	}
}
