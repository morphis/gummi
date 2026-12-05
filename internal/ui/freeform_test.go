package ui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/sessionrun"
	"github.com/morphis/gummi/internal/state"
	"github.com/morphis/gummi/internal/ui/theme"
	"github.com/morphis/gummi/internal/webapi"
)

// freeformRow builds a freeform session's row, at the one stage such a session
// ever holds.
func freeformRow(num int, title string, _ bool) sessionRow {
	id, _ := domain.NewID(domain.KindFreeform, num)
	slug, _ := domain.Slugify(title)
	f := domain.Session{
		ID: id, Num: num, Kind: domain.KindFreeform, Title: title, Slug: slug,
		Stage:     domain.StageOpen,
		Budget:    domain.Budget{Envelope: 400},
		CreatedAt: fixedTime, UpdatedAt: fixedTime,
	}
	return sessionRow{F: f}
}

// freeformShell is a detached workspace whose selected session is a freeform one.
func freeformShell(t *testing.T, w, h int, _ bool) *Shell {
	t.Helper()
	m := NewShell(theme.GummiDark(), "v0.1.0-test")
	m.now = func() time.Time { return fixedTime }
	m.rows = []sessionRow{
		row(42, "dark mode", domain.StageImplement, "thrifty", true),
		freeformRow(12, "drop the leaked pty fd", false),
	}
	m.sel = 1
	model, _ := m.Update(tea.WindowSizeMsg{Width: w, Height: h})
	return model.(*Shell)
}

// TestAFreeformCardsStripSaysSession: the five stages faint with none of
// them lit would say the session is somewhere in the workflow, which is the
// one thing that is not true of it. The masthead says it is a session.
func TestAFreeformSessionsStripSaysSession(t *testing.T) {
	m := freeformShell(t, 120, 34, true)
	out := ansi.Strip(m.threadView(120, 34))
	if !strings.Contains(out, " session ") {
		t.Errorf("the masthead never says the session is a session:\n%s", out)
	}
	for _, stage := range []string{"plan", "implement", "verify"} {
		if strings.Contains(out, stage) {
			t.Errorf("the freeform session's page mentions the workflow stage %q:\n%s", stage, out)
		}
	}
}

// TestAFreeformCardSaysHowToStartIt: with no session, the thread must still say what to do — a blank page under a
// session that claims to be in progress teaches nothing.
func TestAFreeformSessionSaysHowToStartIt(t *testing.T) {
	m := freeformShell(t, 120, 34, false)
	out := ansi.Strip(m.threadView(120, 34))
	if !strings.Contains(out, "type below to start") {
		t.Errorf("an unstarted freeform session does not say how to start it:\n%s", out)
	}
}

// TestTheComposerOnAFreeformCardNamesWhatItCanDo: the placeholder must not
// advertise approve/send-back/gate, which is what this surface is built
// around and exactly what such a session does not have.
func TestTheComposerOnAFreeformSessionNamesWhatItCanDo(t *testing.T) {
	got := composerPlaceholder(domain.KindFreeform)
	if got == placeholderText {
		t.Fatal("a freeform session gets the workflow composer's placeholder")
	}
	if !strings.Contains(got, "actions") {
		t.Errorf("the freeform placeholder never mentions its actions: %q", got)
	}
}

// TestCreatingAFreeformCardMintsItOutsideTheGraph drives the real creation
// dialog and checks what lands in the store: a session at the stage that has
// no edges, on its own branch, with no draft artifact anywhere.
func TestCreatingAFreeformSessionMintsItOutsideTheGraph(t *testing.T) {
	m, root := newWorkspace(t)
	m.SetCopilotHint(false)
	m = pump(t, m, m.Init())
	m = press(t, m, tea.KeyPressMsg{Code: 'n', Text: "n"})
	m = typeString(t, m, "Drop the leaked pty fd")
	m = press(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})

	fs, err := m.store.ListSessions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(fs) != 1 {
		t.Fatalf("minted %d sessions, want 1", len(fs))
	}
	f := fs[0]
	if f.Kind != domain.KindFreeform {
		t.Errorf("kind = %q, want freeform", f.Kind)
	}
	if f.Stage != domain.StageOpen {
		t.Errorf("stage = %q, want %q — a freeform session starts outside the graph", f.Stage, domain.StageOpen)
	}
	// No artifact was seeded: its thread is the record.
	if entries, _ := os.ReadDir(filepath.Join(root, ".gummi", "state", "drafts")); len(entries) != 0 {
		t.Errorf("a freeform session left %d draft(s) behind", len(entries))
	}
}

// TestHandOffIsOfferedOnAFreeformCard: hand-off is stage-gated everywhere
// else because it is an ending and an unfinished session has nothing to end.
// On a freeform session only the person can say when the work is finished, so
// the stage refusal must not fire.
func TestHandOffIsOfferedOnAFreeformSession(t *testing.T) {
	m := freeformShell(t, 120, 34, true)
	m.handleKey(tea.KeyPressMsg{Code: 'h', Text: "h"})
	if strings.Contains(m.notice.text, "hand-off ends a verified session") {
		t.Errorf("hand-off was refused on a freeform session: %q", m.notice.text)
	}
}

// TestTheStatsTabReportsAFreeformCardsBill: a freeform session has no passes
// — nothing mirrors a stage enter for it — but it has a real bill, and the
// pty drive caught this surface saying "nothing has run on this session yet"
// in front of a session that had spent nine thousand credits.
func TestTheStatsTabReportsAFreeformSessionsBill(t *testing.T) {
	f := freeformRow(12, "drop the leaked pty fd", true).F
	f.Spend = domain.Spend{Credits: 9036}
	run := sessionrun.Report(sessionrun.Input{
		Session: f,
		Spend: []state.StageSpend{
			{Stage: domain.StageOpen, Role: "implementer", Model: "stand-in", Credits: 9036},
		},
	})
	out := ansi.Strip(strings.Join(statsLines(theme.New(theme.GummiDark()), run, 90), "\n"))
	if strings.Contains(out, "nothing has run on this session yet") {
		t.Errorf("the stats tab denies a spent session ran:\n%s", out)
	}
	for _, want := range []string{"WHERE IT WENT", "$90.36", "THE ENVELOPE"} {
		if !strings.Contains(out, want) {
			t.Errorf("the stats tab never reports %q:\n%s", want, out)
		}
	}

	// A session that genuinely has not run still says so.
	bare := sessionrun.Report(sessionrun.Input{Session: freeformRow(13, "not started", false).F})
	if !strings.Contains(ansi.Strip(strings.Join(statsLines(theme.New(theme.GummiDark()), bare, 90), "\n")),
		"nothing has run on this session yet") {
		t.Error("an unstarted session no longer says nothing has run")
	}
}

// TestWhileAFreeformTurnRunsTheAnswerIsToStopIt: a turn in flight owns the
// screen, and stopping it is the only answer worth offering — nothing else
// on this workspace stops an interactive session, and the deps picker (which p
// otherwise opens) must not be what p means while one is running.
func TestWhileAFreeformTurnRunsTheAnswerIsToStopIt(t *testing.T) {
	busy := nextInput{stage: domain.StageOpen, kind: domain.KindFreeform, freeformBusy: true}
	var ids []string
	for _, a := range nextActions(busy) {
		ids = append(ids, a.id)
	}
	if len(ids) != 1 || ids[0] != "pause" {
		t.Errorf("answers while a turn runs = %v, want just the stop", ids)
	}

	r := freeformRow(12, "drop the leaked pty fd", true)
	offered := map[string]bool{}
	for _, a := range sessionActionsFor(busy, r) {
		offered[a.id] = true
	}
	if !offered["pause"] {
		t.Error("the inventory offers no way to stop a turn in flight")
	}

	// Between turns it is the review loop again: nothing to stop.
	idle := busy
	idle.freeformBusy = false
	offered = map[string]bool{}
	for _, a := range sessionActionsFor(idle, r) {
		offered[a.id] = true
	}
	if offered["pause"] {
		t.Error("between turns there is no turn to stop")
	}
}

// TestAQuestionOnAFreeformCardTakesTheLine: a freeform session's agent that
// asks ask_user is blocked inside that call, so a second turn is refused.
// Prose typed while the question is open is its answer, armed or not; with
// no question open the same prose is still a turn, and a project command
// stays a turn whether or not a question is open.
func TestAQuestionOnAFreeformSessionTakesTheLine(t *testing.T) {
	m, eng := agentWorkspace(t, &agent.Fake{})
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
	m.rows = append(m.rows, r)
	m.sel = len(m.rows) - 1

	ask := &engine.Ask{Question: "Which way?", Options: []engine.AskOption{{Label: "Left"}, {Label: "Right"}}}
	asking := func() *threadDecision {
		return &threadDecision{session: r.F.ID, kind: decisionAsk, question: ask.Question, ask: ask}
	}
	none := func() *threadDecision { return nil }
	route := func(text string, decide func() *threadDecision) lineRoute {
		return m.classifyThreadLine(r, text, decide).route
	}

	if got := route("Go up the middle", asking); got != lineAskAnswer {
		t.Errorf("prose at an open question routes %v, want the answer", got)
	}
	if got := route("Go up the middle", none); got != lineFreeformTurn {
		t.Errorf("prose with no question open routes %v, want a turn", got)
	}
	if got := route("/review the parser", asking); got != lineFreeformTurn {
		t.Errorf("a project command at an open question routes %v, want a turn", got)
	}
	m.threadFreeForm = true
	if got := route("Go up the middle", asking); got != lineAskAnswer {
		t.Errorf("armed prose at an open question routes %v, want the answer", got)
	}
	if got := route("/review the parser", asking); got != lineFreeformTurn {
		t.Errorf("an armed project command at an open question routes %v, want a turn", got)
	}
	m.threadFreeForm = false

	c := m.classifyThreadLine(r, "Go up the middle", asking)
	if got, says := m.webLineRoute(r, "Go up the middle", c); got != webapi.RouteAnswer || says != "answers the question above, in your words" {
		t.Errorf("the web composer says %v %q, want an answer in the person's words", got, says)
	}
}

// TestRenameHandsTheComposerTheSessionsTitle: the action list's rename
// is the session's own /rename, written on the composer with the title
// there to edit.
func TestRenameHandsTheComposerTheSessionsTitle(t *testing.T) {
	m := freeformShell(t, 120, 34, true)
	m.runSessionAction(sessionAction{id: "rename", label: "rename…"})
	if got := m.threadInput.Value(); got != "/rename drop the leaked pty fd" {
		t.Fatalf("the composer reads %q", got)
	}
}

// TestAnInboxRowOfASessionNamesNoStage: a session holds "open" all its
// life, so its inbox row says "question", never "open question".
func TestAnInboxRowOfASessionNamesNoStage(t *testing.T) {
	m := freeformShell(t, 120, 34, true)
	id := m.rows[m.sel].F.ID
	if got := inboxRowLabel(m.inboxStage(id), attnQuestion); got != "question" {
		t.Errorf("a session's inbox row reads %q, want %q", got, "question")
	}
	if got := inboxRowText(m.inboxStage(id), "open the PR?"); got != "open the PR?" {
		t.Errorf("a session's question lost its first word: %q", got)
	}
}

// TestDeletingAFreeformCardLeavesTheWorkspaceStanding is the regression
// test for the worst bug this feature had: the delete path removed the
// session's artifact with os.RemoveAll over filepath.Join(root,
// ArtifactPath()), and a freeform session's artifact path is empty — so it
// deleted the repository. A pty drive caught it; nothing in the unit tests
// could have, because none of them deleted a session with no document.
func TestDeletingAFreeformSessionLeavesTheWorkspaceStanding(t *testing.T) {
	m, root := newWorkspace(t)
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m.SetCopilotHint(false)
	m = pump(t, m, m.Init())
	m = press(t, m, tea.KeyPressMsg{Code: 'n', Text: "n"})
	m = typeString(t, m, "Drop the leaked pty fd")
	m = press(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})

	ctx := context.Background()
	fs, err := m.store.ListSessions(ctx)
	if err != nil || len(fs) != 1 {
		t.Fatalf("features = %v, err = %v", fs, err)
	}
	f := fs[0]
	m = pump(t, m, m.deleteSession(f.ID))

	// The session is gone…
	if left, err := m.store.ListSessions(ctx); err != nil || len(left) != 0 {
		t.Errorf("features after the delete = %v (err %v), want none", left, err)
	}
	// …and everything that is not the session is still there.
	for _, keep := range []string{"README.md", ".gummi"} {
		if _, err := os.Stat(filepath.Join(root, keep)); err != nil {
			t.Fatalf("deleting a freeform session removed %s from the workspace: %v", keep, err)
		}
	}
}
