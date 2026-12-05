package ui

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/cardrun"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/state"
	"github.com/morphis/gummi/internal/ui/theme"
	"github.com/morphis/gummi/internal/webapi"
)

// freeformRow builds a freeform card's row, at the one stage such a card
// ever holds.
func freeformRow(num int, title string, wt bool) featureRow {
	id, _ := domain.NewID(domain.KindFreeform, num)
	slug, _ := domain.Slugify(title)
	f := domain.Feature{
		ID: id, Num: num, Kind: domain.KindFreeform, Title: title, Slug: slug,
		Stage: domain.StageOpen, BranchScheme: domain.BranchSchemeKind,
		Budget:    domain.Budget{Envelope: 400},
		CreatedAt: fixedTime, UpdatedAt: fixedTime,
	}
	return featureRow{F: f, HasWorktree: wt}
}

// freeformShell is a detached board whose selected card is a freeform one.
func freeformShell(t *testing.T, w, h int, wt bool) *Shell {
	t.Helper()
	m := NewShell(theme.GummiDark(), "v0.1.0-test")
	m.now = func() time.Time { return fixedTime }
	m.rows = []featureRow{
		row(42, "dark mode", domain.StageImplement, "thrifty", true),
		freeformRow(12, "drop the leaked pty fd", wt),
	}
	m.sel = 1
	model, _ := m.Update(tea.WindowSizeMsg{Width: w, Height: h})
	return model.(*Shell)
}

// TestAFreeformCardsStripNamesItsBranch: the five stages faint with none
// of them lit would say the card is somewhere in the workflow, which is
// the one thing that is not true of it. Its branch is what a reader of
// that row actually wants.
func TestAFreeformCardsStripNamesItsBranch(t *testing.T) {
	m := freeformShell(t, 120, 34, true)
	out := ansi.Strip(m.threadView(120, 34))
	if !strings.Contains(out, "session  · ff/drop-the-leaked-pty-fd") {
		t.Errorf("the masthead never says the card is a session:\n%s", out)
	}
	if !strings.Contains(out, "ff/drop-the-leaked-pty-fd") {
		t.Errorf("the masthead never names the card's branch:\n%s", out)
	}
	for _, stage := range []string{"plan", "implement", "verify"} {
		if strings.Contains(out, stage) {
			t.Errorf("the freeform card's page mentions the workflow stage %q:\n%s", stage, out)
		}
	}
}

// TestAFreeformCardSaysHowToStartIt: with no session and nothing on its
// branch, the thread must still say what to do — a blank page under a
// card that claims to be in progress teaches nothing.
func TestAFreeformCardSaysHowToStartIt(t *testing.T) {
	m := freeformShell(t, 120, 34, false)
	out := ansi.Strip(m.threadView(120, 34))
	if !strings.Contains(out, "type below to start") {
		t.Errorf("an unstarted freeform card does not say how to start it:\n%s", out)
	}
}

// TestAStartedFreeformCardPointsAtItsDiff is the other half: a card whose
// work is on its branch but whose conversation is not on record — its row
// dropped, or a gummi that predates the row — must say so and point at the
// branch. Saying nothing there is what would read as "my card is gone".
func TestAStartedFreeformCardPointsAtItsDiff(t *testing.T) {
	m := freeformShell(t, 120, 34, true)
	out := ansi.Strip(m.threadView(120, 34))
	if !strings.Contains(out, "alt+d") {
		t.Errorf("a worked-on freeform card does not point at its diff:\n%s", out)
	}
	if !strings.Contains(out, "no conversation on record here") {
		t.Errorf("nothing explains why the conversation is not here:\n%s", out)
	}
}

// TestTheComposerOnAFreeformCardNamesWhatItCanDo: the placeholder must not
// advertise approve/send-back/gate, which is what this surface is built
// around and exactly what such a card does not have.
func TestTheComposerOnAFreeformCardNamesWhatItCanDo(t *testing.T) {
	got := composerPlaceholder(domain.KindFreeform)
	if got == placeholderText {
		t.Fatal("a freeform card gets the workflow composer's placeholder")
	}
	for _, want := range []string{"branch", "alt+d", "actions"} {
		if !strings.Contains(got, want) {
			t.Errorf("the freeform placeholder never mentions %q: %q", want, got)
		}
	}
}

// TestCreatingAFreeformCardMintsItOutsideTheGraph drives the real creation
// dialog and checks what lands in the store: a card at the stage that has
// no edges, on its own branch, with no draft artifact anywhere.
func TestCreatingAFreeformCardMintsItOutsideTheGraph(t *testing.T) {
	m, root := newWorkspace(t)
	m.SetCopilotHint(false)
	m = pump(t, m, m.Init())
	m = press(t, m, tea.KeyPressMsg{Code: 'n', Text: "n"})
	m = typeString(t, m, "Drop the leaked pty fd")
	m = press(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})

	fs, err := m.store.ListFeatures(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(fs) != 1 {
		t.Fatalf("minted %d cards, want 1", len(fs))
	}
	f := fs[0]
	if f.Kind != domain.KindFreeform {
		t.Errorf("kind = %q, want freeform", f.Kind)
	}
	if f.Stage != domain.StageOpen {
		t.Errorf("stage = %q, want %q — a freeform card starts outside the graph", f.Stage, domain.StageOpen)
	}
	if got := f.BranchName(); got != "ff/drop-leaked-pty-fd" {
		t.Errorf("branch = %q", got)
	}
	// No artifact was seeded: its thread is the record.
	if entries, _ := os.ReadDir(filepath.Join(root, ".gummi", "state", "drafts")); len(entries) != 0 {
		t.Errorf("a freeform card left %d draft(s) behind", len(entries))
	}
}

// headSHA is main's current commit in the managed checkout.
func headSHA(t *testing.T, root string) string {
	t.Helper()
	out, err := exec.CommandContext(context.Background(), "git", "-C", root, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

// TestHandOffIsOfferedOnAFreeformCard: hand-off is stage-gated everywhere
// else because it is an ending and an unfinished card has nothing to end.
// On a freeform card only the person can say when the work is finished, so
// the stage refusal must not fire.
func TestHandOffIsOfferedOnAFreeformCard(t *testing.T) {
	m := freeformShell(t, 120, 34, true)
	m.handleKey(tea.KeyPressMsg{Code: 'h', Text: "h"})
	if strings.Contains(m.notice.text, "hand-off ends a verified card") {
		t.Errorf("hand-off was refused on a freeform card: %q", m.notice.text)
	}
}

// TestTheStatsTabReportsAFreeformCardsBill: a freeform card has no passes
// — nothing mirrors a stage enter for it — but it has a real bill, and the
// pty drive caught this surface saying "nothing has run on this card yet"
// in front of a card that had spent nine thousand credits.
func TestTheStatsTabReportsAFreeformCardsBill(t *testing.T) {
	f := freeformRow(12, "drop the leaked pty fd", true).F
	f.Spend = domain.Spend{Credits: 9036}
	run := cardrun.Report(cardrun.Input{
		Feature: f,
		Spend: []state.StageSpend{
			{Stage: domain.StageOpen, Role: "implementer", Model: "stand-in", Credits: 9036},
		},
	})
	out := ansi.Strip(strings.Join(statsLines(theme.New(theme.GummiDark()), run, 90), "\n"))
	if strings.Contains(out, "nothing has run on this card yet") {
		t.Errorf("the stats tab denies a spent card ran:\n%s", out)
	}
	for _, want := range []string{"WHERE IT WENT", "$90.36", "THE ENVELOPE"} {
		if !strings.Contains(out, want) {
			t.Errorf("the stats tab never reports %q:\n%s", want, out)
		}
	}

	// A card that genuinely has not run still says so.
	bare := cardrun.Report(cardrun.Input{Feature: freeformRow(13, "not started", false).F})
	if !strings.Contains(ansi.Strip(strings.Join(statsLines(theme.New(theme.GummiDark()), bare, 90), "\n")),
		"nothing has run on this card yet") {
		t.Error("an unstarted card no longer says nothing has run")
	}
}

// TestWhileAFreeformTurnRunsTheAnswerIsToStopIt: a turn in flight owns the
// screen, and stopping it is the only answer worth offering — nothing else
// on this board stops an interactive session, and the deps picker (which p
// otherwise opens) must not be what p means while one is running.
func TestWhileAFreeformTurnRunsTheAnswerIsToStopIt(t *testing.T) {
	busy := nextInput{stage: domain.StageOpen, kind: domain.KindFreeform, hasWorktree: true, freeformBusy: true}
	var ids []string
	for _, a := range nextActions(busy) {
		ids = append(ids, a.id)
	}
	if len(ids) != 1 || ids[0] != "pause" {
		t.Errorf("answers while a turn runs = %v, want just the stop", ids)
	}

	r := freeformRow(12, "drop the leaked pty fd", true)
	offered := map[string]bool{}
	for _, a := range cardActionsFor(busy, r) {
		offered[a.id] = true
	}
	if !offered["pause"] {
		t.Error("the inventory offers no way to stop a turn in flight")
	}

	// Between turns it is the review loop again: nothing to stop.
	idle := busy
	idle.freeformBusy = false
	offered = map[string]bool{}
	for _, a := range cardActionsFor(idle, r) {
		offered[a.id] = true
	}
	if offered["pause"] {
		t.Error("between turns there is no turn to stop")
	}
}

// TestAQuestionOnAFreeformCardTakesTheLine: a freeform card's agent that
// asks ask_user is blocked inside that call, so a second turn is refused.
// Prose typed while the question is open is its answer, armed or not; with
// no question open the same prose is still a turn, and a project command
// stays a turn whether or not a question is open.
func TestAQuestionOnAFreeformCardTakesTheLine(t *testing.T) {
	m, eng := agentWorkspace(t, &agent.Fake{})
	r := freeformRow(7, "tidy the parser", true)
	if err := m.store.CreateFeature(context.Background(), &r.F); err != nil {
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
		return &threadDecision{card: r.F.ID, kind: decisionAsk, question: ask.Question, ask: ask}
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
	m.runCardAction(cardAction{id: "rename", label: "rename…"})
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
// card's artifact with os.RemoveAll over filepath.Join(root,
// ArtifactPath()), and a freeform card's artifact path is empty — so it
// deleted the repository. A pty drive caught it; nothing in the unit tests
// could have, because none of them deleted a card with no document.
func TestDeletingAFreeformCardLeavesTheWorkspaceStanding(t *testing.T) {
	m, root := newWorkspace(t)
	m.SetCopilotHint(false)
	m = pump(t, m, m.Init())
	m = press(t, m, tea.KeyPressMsg{Code: 'n', Text: "n"})
	m = typeString(t, m, "Drop the leaked pty fd")
	m = press(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})

	ctx := context.Background()
	fs, err := m.store.ListFeatures(ctx)
	if err != nil || len(fs) != 1 {
		t.Fatalf("features = %v, err = %v", fs, err)
	}
	f := fs[0]
	if _, err := m.wt.Create(ctx, &f); err != nil {
		t.Fatal(err)
	}
	m = pump(t, m, m.deleteFeature(f.ID))

	// The card is gone…
	if left, err := m.store.ListFeatures(ctx); err != nil || len(left) != 0 {
		t.Errorf("features after the delete = %v (err %v), want none", left, err)
	}
	// …and everything that is not the card is still there.
	for _, keep := range []string{"README.md", ".git", ".gummi"} {
		if _, err := os.Stat(filepath.Join(root, keep)); err != nil {
			t.Fatalf("deleting a freeform card removed %s from the workspace: %v", keep, err)
		}
	}
	if _, err := os.Stat(filepath.Join(root, ".gummi", "worktrees", string(f.ID))); !os.IsNotExist(err) {
		t.Errorf("the card's own worktree survived the delete (stat err = %v)", err)
	}
}
