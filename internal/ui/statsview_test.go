package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/sessionrun"
	"github.com/morphis/gummi/internal/ui/theme"
)

// statsRender renders the surface and strips styling, so the assertions
// below are about what the reader is told rather than about colour.
func statsRender(r sessionrun.Run) string {
	lines := statsLines(theme.New(theme.GummiDark()), r, 100)
	return ansi.Strip(strings.Join(lines, "\n"))
}

// bounced is a session with three passes behind it, two of them on one
// model and one on another.
func bounced() sessionrun.Run {
	pass := func(model string, mins int, credits float64) sessionrun.Pass {
		start := time.Date(2026, 9, 6, 12, 0, 0, 0, time.UTC)
		return sessionrun.Pass{
			Model: model, Turns: 20,
			Started: start, Ended: start.Add(time.Duration(mins) * time.Minute), Closed: true,
			Credits: credits,
		}
	}
	return sessionrun.Run{
		ID: "BG-004", Title: "the rerun edge is unreachable",
		Passes: []sessionrun.Pass{
			pass("opus", 44, 12.24),
			pass("sonnet", 28, 3.41),
			pass("opus", 32, 12.51),
		},
		Money: sessionrun.Money{
			Credits: 28.16,
			ByModel: []sessionrun.Bucket{{Name: "opus", Credits: 24.75}, {Name: "sonnet", Credits: 3.41}},
		},
		Clock:    sessionrun.Clock{Agent: 104 * time.Minute, Elapsed: 300 * time.Minute, Waiting: 196 * time.Minute},
		Envelope: sessionrun.Envelope{Granted: 1350, Spent: 28.16},
	}
}

// Where the money went is by model, each share against the total, and
// nothing on the page speaks of the retired workflow's gates or redos.
func TestRunViewSaysWhereTheMoneyWent(t *testing.T) {
	out := statsRender(bounced())
	for _, want := range []string{"3 passes", "WHERE IT WENT", "opus", "sonnet", "$0.28"} {
		if !strings.Contains(out, want) {
			t.Errorf("the run tab is missing %q:\n%s", want, out)
		}
	}
	for _, gone := range []string{"gates", "REDO", "redone", "to verified"} {
		if strings.Contains(out, gone) {
			t.Errorf("the run tab still says %q:\n%s", gone, out)
		}
	}
}

// Where a backend cannot report something, the surface says so in the
// sentence the number would have taken. Three of gummi's six backends
// report no tool outcomes; rendering that as "0 calls" would be a claim
// about the session that only holds about the backend.
func TestRunViewSaysWhenTheBackendRecordedNoTools(t *testing.T) {
	out := statsRender(bounced())
	if !strings.Contains(out, "none recorded — this backend reports no tool calls") {
		t.Errorf("an absent tool record was not named as absent:\n%s", out)
	}
	if strings.Contains(out, "0 calls") {
		t.Errorf("an absent tool record rendered as a zero:\n%s", out)
	}

	r := bounced()
	r.Hands.Tools = []sessionrun.ToolUse{{Name: "Bash", Calls: 3, Fails: 1, Total: 2 * time.Second}}
	r.Hands.ToolCalls, r.Hands.ToolFails = 3, 1
	out = statsRender(r)
	if !strings.Contains(out, "3 calls, 1 failed") {
		t.Errorf("a present tool record was not counted:\n%s", out)
	}
	if strings.Contains(out, "none recorded") {
		t.Errorf("a session with tool calls was told it had no record:\n%s", out)
	}
}

// An unsettled credit figure reads as unsettled without a footnote: a
// number a provider may still correct has to look like one.
func TestRunViewMarksEstimatedSpend(t *testing.T) {
	r := bounced()
	r.Money.Estimated = 4.5
	if out := statsRender(r); !strings.Contains(out, "~$0.04 estimated") {
		t.Errorf("estimated spend was not marked:\n%s", out)
	}
	if out := statsRender(bounced()); strings.Contains(out, "estimated") {
		t.Errorf("a fully metered session was told part of it was an estimate:\n%s", out)
	}
}

// A session nothing has run on says so rather than rendering a page of
// zeroes with bars of nothing.
func TestRunViewEmptySession(t *testing.T) {
	out := statsRender(sessionrun.Run{ID: "FD-009", Title: "not started"})
	if !strings.Contains(out, "nothing has run on this session yet") {
		t.Fatalf("an unrun session was not named as unrun:\n%s", out)
	}
	for _, unwanted := range []string{"WHERE IT WENT", "THE CLOCK", "THE ENVELOPE"} {
		if strings.Contains(out, unwanted) {
			t.Errorf("an unrun session was given the %q block:\n%s", unwanted, out)
		}
	}
}

// A span under a second says so rather than rounding to "0s": a zero
// beside a nonzero share reads as a broken number.
func TestRunViewSubSecondDurations(t *testing.T) {
	if got := shortDur(300 * time.Millisecond); got != "<1s" {
		t.Errorf("shortDur(300ms) = %q, want %q", got, "<1s")
	}
	if got := shortDur(0); got != "—" {
		t.Errorf("shortDur(0) = %q, want an em dash for nothing measured", got)
	}
	if got := shortDur(90 * time.Minute); got != "1h30m" {
		t.Errorf("shortDur(90m) = %q, want %q", got, "1h30m")
	}
}

// The tab exists for a session with a record and not for one without, and the
// bar and the chord agree about which is which.
func TestRunTabOfferedOnlyWithARecord(t *testing.T) {
	todo := sessionRow{F: domain.Session{ID: "FD-001", Stage: domain.StageTodo}}
	if statsHasRecord(todo) {
		t.Error("a session still in todo with no spend was offered a run tab")
	}
	spent := todo
	spent.F.Spend.Credits = 2
	if !statsHasRecord(spent) {
		t.Error("a todo session that has already spent credits was denied its run tab")
	}
	running := sessionRow{F: domain.Session{ID: "FD-001", Stage: domain.StageImplement}}
	if !statsHasRecord(running) {
		t.Error("a running session was denied its run tab")
	}
}
