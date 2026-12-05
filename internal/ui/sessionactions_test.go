package ui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/exp/golden"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/ui/theme"
)

// idsOf flattens an action list to its id sequence for compact table
// expectations, mirroring nextsteps_test.go's keysOf.
func idsOf(acts []sessionAction) string {
	ids := make([]string, len(acts))
	for i, a := range acts {
		ids[i] = a.id
	}
	return strings.Join(ids, " ")
}

// cardRow builds a minimal featureRow for a given kind/stage — the bits
// sessionActionsFor actually reads.
func mkSessionRow(kind domain.Kind, stage domain.Stage, _, _ bool) sessionRow {
	return sessionRow{F: domain.Session{Kind: kind, Stage: stage}}
}

func TestSessionActionsForOrdering(t *testing.T) {
	// A session with work on its branch: the answer set ranks close, which
	// the action list promotes ahead of its folded tail.
	in := nextInput{stage: domain.StageOpen, kind: domain.KindFreeform}
	r := freeformRow(12, "drop the leaked pty fd", true)

	acts := sessionActionsFor(in, r)
	if got, want := idsOf(foldedOnly(acts, false)), "close"; got != want {
		t.Fatalf("promoted tier:\n got  %q\n want %q", got, want)
	}
	// the fold holds the rest, and none of the promoted rows twice
	for _, a := range foldedOnly(acts, true) {
		if a.id == "close" {
			t.Errorf("%q is both promoted and folded", a.id)
		}
	}
}

// foldedOnly filters an action list to one tier, so a test can assert
// what the session shows without expanding separately from what it holds.
func foldedOnly(acts []sessionAction, folded bool) []sessionAction {
	var out []sessionAction
	for _, a := range acts {
		if a.folded == folded {
			out = append(out, a)
		}
	}
	return out
}

func TestSessionActionsForFoldsTheTail(t *testing.T) {
	// The whole point of the fold: a mid-flow session offers a dozen-odd
	// actions, and only the handful nextActions ranks earn a row before
	// you ask for the rest.
	in := nextInput{stage: domain.StageOpen, kind: domain.KindFreeform}
	r := freeformRow(12, "drop the leaked pty fd", true)

	acts := sessionActionsFor(in, r)
	promoted := foldedOnly(acts, false)
	if got, want := idsOf(promoted), "close"; got != want {
		t.Fatalf("promoted tier:\n got  %q\n want %q", got, want)
	}
	if n := len(foldedOnly(acts, true)); n < foldMin {
		t.Fatalf("expected a folded tail worth folding, got %d", n)
	}

	// and it is a fold, not a filter: every action is still in the list,
	// still carrying its accelerator, one enter away.
	l := newSessionActionList(acts)
	if got, want := l.Len(), len(promoted)+1; got != want {
		t.Fatalf("collapsed list = %d rows, want %d (the promoted tier plus the fold row)", got, want)
	}
	l.expanded = true
	if got, want := l.Len(), len(acts)+1; got != want {
		t.Fatalf("expanded list = %d rows, want %d (every action plus the fold row)", got, want)
	}
}

func TestSessionActionsForShortTailStaysUnfolded(t *testing.T) {
	// A todo session offers little enough that a fold row would cost a line
	// to save two: below foldMin the tail is shown inline instead.
	in := nextInput{stage: domain.StageTodo, kind: domain.KindFeature}
	r := mkSessionRow(domain.KindFeature, domain.StageTodo, false, false)

	acts := sessionActionsFor(in, r)
	if n := len(foldedOnly(acts, true)); n != 0 && n < foldMin {
		t.Fatalf("tail of %d folded, but foldMin is %d", n, foldMin)
	}
	l := newSessionActionList(acts)
	if len(foldedOnly(acts, true)) == 0 && l.Len() != len(acts) {
		t.Fatalf("unfolded list grew a fold row: %d rows for %d actions", l.Len(), len(acts))
	}
}

func TestSessionActionsForEmpty(t *testing.T) {
	l := newSessionActionList(nil)
	if l.Len() != 0 {
		t.Fatalf("Len() = %d, want 0", l.Len())
	}
	if _, ok := l.Selected(); ok {
		t.Error("Selected() on an empty list should return false")
	}
	l.Move(1) // must not panic
	l.Move(-1)
	if got := l.View(theme.New(theme.GummiDark()), 40, 0, true); got != "" {
		t.Errorf("View() on an empty list = %q, want \"\"", got)
	}
}

func TestSessionActionListMoveClamps(t *testing.T) {
	l := newSessionActionList([]sessionAction{
		{id: "a", key: "1", label: "one"},
		{id: "b", key: "2", label: "two"},
		{id: "c", key: "3", label: "three"},
	})
	l.Move(-5)
	if l.cursor != 0 {
		t.Fatalf("Move(-5) from start: cursor = %d, want 0", l.cursor)
	}
	l.Move(5)
	if l.cursor != 2 {
		t.Fatalf("Move(5): cursor = %d, want 2", l.cursor)
	}
	l.Move(5) // already at the end — must not overshoot
	if l.cursor != 2 {
		t.Fatalf("Move(5) past the end: cursor = %d, want 2", l.cursor)
	}
	l.Move(-1)
	if l.cursor != 1 {
		t.Fatalf("Move(-1): cursor = %d, want 1", l.cursor)
	}
}

func TestSessionActionListSelected(t *testing.T) {
	l := newSessionActionList([]sessionAction{
		{id: "a", key: "1", label: "one"},
		{id: "b", key: "2", label: "two"},
	})
	l.Move(1)
	got, ok := l.Selected()
	if !ok || got.id != "b" {
		t.Fatalf("Selected() = %+v, %v; want id=b, true", got, ok)
	}
}

func TestSessionActionListViewContainsKeyAndLabel(t *testing.T) {
	s := theme.New(theme.GummiDark())
	l := newSessionActionList([]sessionAction{
		{id: "run", key: "enter", label: "run", why: "start the stage"},
		{id: "attach", key: "a", label: "attach", why: "raw-attach the agent CLI"},
	})
	l.Move(1) // cursor -> attach
	out := ansi.Strip(l.View(s, 40, 0, true))
	lines := strings.Split(out, "\n")
	if len(lines) < 3 {
		t.Fatalf("expected at least 3 lines (2 rows + explainer), got %d: %q", len(lines), out)
	}
	if !strings.Contains(lines[0], "run") || !strings.Contains(lines[0], "enter") {
		t.Errorf("row 0 = %q, want it to contain label %q and key %q", lines[0], "run", "enter")
	}
	if !strings.Contains(lines[1], "attach") || !strings.Contains(lines[1], "a") {
		t.Errorf("row 1 = %q, want it to contain label %q and key %q", lines[1], "attach", "a")
	}
	// the marker belongs on the cursor's row (1), not the first row.
	if strings.Contains(lines[0], "▸") {
		t.Errorf("row 0 = %q, should not carry the cursor marker", lines[0])
	}
	if !strings.Contains(lines[1], "▸") {
		t.Errorf("row 1 = %q, should carry the cursor marker", lines[1])
	}
	// the trailing explainer describes the focused (cursor) row.
	if !strings.Contains(lines[2], "raw-attach the agent CLI") {
		t.Errorf("explainer line = %q, want it to describe the focused row", lines[2])
	}
}

func TestSessionActionListViewAccountsForEveryRow(t *testing.T) {
	tests := []struct {
		name string
		in   nextInput
		row  sessionRow
	}{
		{
			name: "mid-turn",
			in:   nextInput{stage: domain.StageOpen, kind: domain.KindFreeform, freeformBusy: true},
			row:  freeformRow(42, "json export", true),
		},
		{
			name: "retired",
			in:   nextInput{stage: domain.StagePlan, kind: domain.KindFeature},
			row:  mkSessionRow(domain.KindFeature, domain.StagePlan, false, true),
		},
	}
	for _, tt := range tests {
		for _, width := range []int{40, 100} {
			t.Run(fmt.Sprintf("%s/%d", tt.name, width), func(t *testing.T) {
				l := newSessionActionList(sessionActionsFor(tt.in, tt.row))
				newSessionActionsDialog("FD-042", l, func(int, bool) {}, func(sessionAction) tea.Cmd { return nil })
				assertRenderedActionCount(t, l, width, 8)
			})
		}
	}
}

func assertRenderedActionCount(t *testing.T, l *sessionActionList, width, maxRows int) {
	t.Helper()
	plain := ansi.Strip(l.View(theme.New(theme.GummiDark()), width, maxRows, true))
	shown, hidden := 0, 0
	for _, line := range strings.Split(plain, "\n") {
		switch {
		case strings.HasPrefix(line, sepPrefix), strings.HasPrefix(line, "  ↳"):
			continue
		case strings.HasPrefix(line, "  …"):
			if _, err := fmt.Sscanf(line, "  …%d more", &hidden); err != nil {
				t.Fatalf("parse hidden count from %q: %v", line, err)
			}
		default:
			shown++
		}
	}
	if got, want := shown+hidden, l.Len(); got != want {
		t.Fatalf("rendered %d rows + stated %d hidden = %d, want Len() %d\n%s", shown, hidden, got, want, plain)
	}
}

// TestBG053ExplainerFollowsHighlightedRowNotFooter pins the ↳ explainer to
// the row it describes rather than the block's last line: with the cursor
// several rows above a danger action, the old "always append last" footer
// rendered the highlighted row's own description underneath "delete…",
// across the destructive-actions rule.
func TestBG053ExplainerFollowsHighlightedRowNotFooter(t *testing.T) {
	s := theme.New(theme.GummiDark())
	l := newSessionActionList([]sessionAction{
		{id: "chat", key: "enter", label: "chat", why: "talk through the draft with the agent"},
		{id: "park", key: "p", label: "park", why: "park it"},
		{id: "transcript", key: "t", label: "transcript", why: "view transcript"},
		{id: "envelope", key: "u", label: "envelope", why: "adjust envelope"},
		{id: "duplicate", key: "", label: "duplicate", why: "duplicate it"},
		{id: "delete", key: "D", label: "delete…", why: "delete it", danger: true},
	})
	// cursor stays on "chat" (index 0), several rows above the danger rule.
	out := ansi.Strip(l.View(s, 40, 0, true))
	lines := strings.Split(out, "\n")

	cursorLineIdx := -1
	for i, ln := range lines {
		if strings.Contains(ln, "chat") {
			cursorLineIdx = i
			break
		}
	}
	explainerIdx := -1
	for i, ln := range lines {
		if strings.Contains(ln, "↳") {
			explainerIdx = i
			break
		}
	}
	if explainerIdx != cursorLineIdx+1 {
		t.Fatalf("BG-053: explainer for %q rendered at line %d (last line %d, under the danger row), want directly under its own row at line %d\n%s",
			"chat", explainerIdx, len(lines)-1, cursorLineIdx+1, out)
	}
}

func TestSessionActionsDialogWideGolden(t *testing.T) {
	in := nextInput{stage: domain.StageOpen, kind: domain.KindFreeform, freeformBusy: true}
	l := newSessionActionList(sessionActionsFor(in, freeformRow(42, "json export", true)))
	d := newSessionActionsDialog("FD-042", l, func(int, bool) {}, func(sessionAction) tea.Cmd { return nil })
	golden.RequireEqual(t, []byte(d.View(theme.New(theme.GummiDark()), 100, 16)))
}

func TestSessionActionsDialogNarrowGolden(t *testing.T) {
	in := nextInput{stage: domain.StagePlan, kind: domain.KindFeature}
	l := newSessionActionList(sessionActionsFor(in, mkSessionRow(domain.KindFeature, domain.StagePlan, false, true)))
	d := newSessionActionsDialog("FD-042", l, func(int, bool) {}, func(sessionAction) tea.Cmd { return nil })
	golden.RequireEqual(t, []byte(d.View(theme.New(theme.GummiDark()), 40, 16)))
}

// TestCardActionListViewUnfocusedKeepsMarker: the trailing explainer
// describes the cursor row whether or not the list holds focus, so
// hiding the marker while unfocused left that explanation pointing at
// nothing. The marker stays and goes faint instead.
func TestSessionActionListViewUnfocusedKeepsMarker(t *testing.T) {
	s := theme.New(theme.GummiDark())
	l := newSessionActionList([]sessionAction{
		{id: "run", key: "enter", label: "run", why: "start the stage"},
		{id: "attach", key: "a", label: "attach", why: "raw-attach the agent CLI"},
	})
	out := ansi.Strip(l.View(s, 40, 0, false))
	lines := strings.Split(out, "\n")
	if !strings.HasPrefix(lines[0], "\u25b8 ") {
		t.Errorf("cursor row = %q, want it to keep the marker while unfocused", lines[0])
	}
	if !strings.Contains(lines[1], "start the stage") {
		t.Errorf("explainer = %q, want it directly under the marked row", lines[1])
	}
	if strings.HasPrefix(lines[2], "\u25b8 ") {
		t.Errorf("non-cursor row = %q, want no marker", lines[2])
	}
}

func TestSessionActionsForSessionState(t *testing.T) {
	r := freeformRow(12, "drop the leaked pty fd", true)
	for _, busy := range []bool{false, true} {
		in := nextInput{stage: domain.StageOpen, kind: domain.KindFreeform, freeformBusy: busy}
		var gotPause bool
		for _, a := range sessionActionsFor(in, r) {
			if a.id == "pause" {
				gotPause = true
			}
		}
		if gotPause != busy {
			t.Errorf("busy=%v: pause present = %v", busy, gotPause)
		}
	}
}

func TestSessionActionsForDangerLast(t *testing.T) {
	// delete is danger:true: it sorts after every non-danger action of
	// its tier.
	in := nextInput{stage: domain.StageOpen, kind: domain.KindFreeform}
	acts := sessionActionsFor(in, freeformRow(12, "drop the leaked pty fd", true))
	if len(acts) == 0 || acts[len(acts)-1].id != "delete" {
		t.Fatalf("expected delete last, got %q", idsOf(acts))
	}
	for _, tier := range [][]sessionAction{foldedOnly(acts, false), foldedOnly(acts, true)} {
		danger := false
		for _, a := range tier {
			if a.danger {
				danger = true
				continue
			}
			if danger {
				t.Fatalf("non-danger action %q sorted after a danger action in its tier", a.id)
			}
		}
	}
}
