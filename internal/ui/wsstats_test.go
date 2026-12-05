package ui

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/fleetrun"
	"github.com/morphis/gummi/internal/sessionrun"
	"github.com/morphis/gummi/internal/state"
	"github.com/morphis/gummi/internal/ui/theme"
)

// wsTestBase is the moment the test reports are measured against; every
// event below is placed against it by name.
var wsTestBase = time.Date(2026, 9, 15, 10, 0, 0, 0, time.UTC)

func wsTestWindow() fleetrun.Window {
	return fleetrun.Window{From: wsTestBase, To: wsTestBase.Add(24 * time.Hour)}
}

func wsTestSession(num int, title string) fleetrun.Session {
	id, _ := domain.NewID(domain.KindFeature, num)
	return fleetrun.Session{
		Session: domain.Session{ID: id, Num: num, Title: title, Slug: "x", Stage: domain.StageImplement},
	}
}

func wsTestEvent(c fleetrun.Session, stage domain.Stage, kind, payload string, at time.Time) state.SessionEvent {
	return state.SessionEvent{Session: c.Session.ID, Stage: stage, Kind: kind, Payload: payload, At: at}
}

func wsEnter(role string) string {
	b, _ := json.Marshal(struct {
		Role  string `json:"role"`
		Model string `json:"model"`
	}{Role: role, Model: "fake-model"})
	return string(b)
}

func wsExit(credits float64) string {
	b, _ := json.Marshal(struct {
		Credits float64 `json:"credits"`
	}{Credits: credits})
	return string(b)
}

func wsDecision(id string) string {
	b, _ := json.Marshal(state.DecisionPayload{ID: id, Kind: state.DecisionKindGate, Question: "land it?"})
	return string(b)
}

// wsTestReport builds the fold two lanes wide: one session that ran and
// settled, one that is still running and parked on an unanswered
// decision. It is the shape the page's sections all have something to
// say about.
func wsTestReport() *fleetrun.Report {
	w := wsTestWindow()
	ran := wsTestSession(1, "dark mode")
	ran.Events = append(ran.Events,
		wsTestEvent(ran, domain.StageImplement, state.EventStageEnter, wsEnter("implementer"), wsTestBase),
		wsTestEvent(ran, domain.StageImplement, state.EventStageExit, wsExit(42), wsTestBase.Add(2*time.Hour)),
	)
	ran.LandedAt = wsTestBase.Add(3 * time.Hour)
	ran.Run = sessionrun.Report(sessionrun.Input{Session: ran.Session, Events: ran.Events})

	parked := wsTestSession(2, "csv export")
	parked.Events = append(parked.Events,
		wsTestEvent(parked, domain.StageImplement, state.EventStageEnter, wsEnter("implementer"), wsTestBase.Add(30*time.Minute)),
		wsTestEvent(parked, domain.StageImplement, state.EventDecisionOpen, wsDecision("d1"), wsTestBase.Add(2*time.Hour)),
	)
	parked.Run = sessionrun.Report(sessionrun.Input{Session: parked.Session, Events: parked.Events})

	rep := fleetrun.Fold(fleetrun.Input{
		Now:      w.To,
		Window:   w,
		Sessions: []fleetrun.Session{ran, parked},
		Rows: []fleetrun.AllTimeRow{
			{Session: ran.Session, Landed: true},
			{Session: parked.Session},
		},
	})
	return &rep
}

// TestTheStatsTabDrawsTheTimeline walks the rendered page and asserts
// its sections: a lane per session, the running lane's block, the parked
// lane's clause, and the three ledgers the fold produced. The page is
// the tab's contract; these are the lines that must survive any
// restyling.
func TestTheStatsTabDrawsTheTimeline(t *testing.T) {
	m := NewShell(theme.GummiDark(), "v0.1.0-test")
	m.wsstats = &wsStatsView{preset: wsDefaultPreset, follow: true, rep: wsTestReport()}
	out := stripANSI(m.wsStatsRender(120, 40))

	for _, want := range []string{
		"THE TIMELINE", "WHERE IT WENT", "THE CLOCK", "TOP SESSIONS",
		"#1", "#2", "$0.42", "parked on you since 12:00",
		"█", "✔", "all-time", "2 sessions",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("rendered page lacks %q:\n%s", want, out)
		}
	}
	// The parked lane's session is open on the record, but the session is
	// waiting on you — the workspace says it needs you, not that it runs, and
	// the headline counts the way the workspace's header does.
	if strings.Contains(out, "⬤ 1 running") {
		t.Errorf("headline counts a lane parked on you as running:\n%s", out)
	}
	// The legend only lists what survived the raster: the parked lane's
	// wait sits under its open session's block, so no ▒ is visible and
	// the legend must not promise one.
	if strings.Contains(out, "▒ on you") {
		t.Errorf("legend promises a wait the blocks overpaint:\n%s", out)
	}
	if !strings.Contains(out, "✔ landed") {
		t.Errorf("legend lost the landing mark it drew:\n%s", out)
	}
}

// TestTheStatsTabSaysNothingWhenTheWorkspaceIsQuiet: a workspace that never
// ran anything gets the sentence, not a page of empty sections.
func TestTheStatsTabSaysNothingWhenTheWorkspaceIsQuiet(t *testing.T) {
	m := NewShell(theme.GummiDark(), "v0.1.0-test")
	m.wsstats = &wsStatsView{preset: wsDefaultPreset, follow: true, rep: &fleetrun.Report{}}
	out := stripANSI(m.wsStatsRender(120, 40))
	if !strings.Contains(out, "nothing has run in this workspace yet") {
		t.Errorf("empty workspace read as:\n%s", out)
	}
}

// TestTheStatsTabMeasuresBeforeItsFirstPaint: an unmeasured tab says it
// is measuring rather than inventing a page.
func TestTheStatsTabMeasuresBeforeItsFirstPaint(t *testing.T) {
	m := NewShell(theme.GummiDark(), "v0.1.0-test")
	m.wsstats = &wsStatsView{preset: wsDefaultPreset, follow: true, measuring: true}
	out := stripANSI(m.wsStatsRender(120, 40))
	if !strings.Contains(out, "measuring") {
		t.Errorf("unmeasured tab read as:\n%s", out)
	}
}

// TestStatsTabKeysWalkTheLanes: j/k and pgup/pgdn move the cursor and
// clamp it to the lanes there are; h/l zoom the window; f toggles the
// follow; none of it may panic on an unmeasured tab.
func TestStatsTabKeysWalkTheLanes(t *testing.T) {
	m := NewShell(theme.GummiDark(), "v0.1.0-test")
	m.wsstats = &wsStatsView{preset: wsDefaultPreset, follow: true, rep: wsTestReport()}

	m.wsStatsKey("pgdown")
	if m.wsstats.cursor != 1 {
		t.Fatalf("pgdown moved the cursor to %d, want the last lane", m.wsstats.cursor)
	}
	m.wsStatsKey("pgdown")
	if m.wsstats.cursor != 1 {
		t.Errorf("pgdown past the last lane moved the cursor to %d, want clamped", m.wsstats.cursor)
	}
	m.wsStatsKey("k")
	if m.wsstats.cursor != 0 {
		t.Errorf("k moved the cursor to %d, want 0", m.wsstats.cursor)
	}

	before := m.wsstats.preset
	m.wsStatsKey("h")
	if m.wsstats.preset != before+1 {
		t.Errorf("h left the preset at %d, want %d", m.wsstats.preset, before+1)
	}
	m.wsStatsKey("l")
	if m.wsstats.preset != before {
		t.Errorf("l left the preset at %d, want %d", m.wsstats.preset, before)
	}

	m.wsStatsKey("f")
	if m.wsstats.follow {
		t.Error("f did not unpin the right edge")
	}
	if !m.wsstats.measuring {
		t.Error("f re-pinning measures — toggling it off does not")
	}

	// an unmeasured tab answers without panicking
	m2 := NewShell(theme.GummiDark(), "v0.1.0-test")
	m2.wsstats = &wsStatsView{preset: wsDefaultPreset, follow: true}
	m2.wsStatsKey("j")
	m2.wsStatsKey("enter")
}

// TestStatsTabEscReturnsToTheBoard and enter goes to a session — the two
// ways the tab hands the reader back to the evidence.
func TestStatsTabEscReturnsToTheWorkspace(t *testing.T) {
	m := NewShell(theme.GummiDark(), "v0.1.0-test")
	m.wsstats = &wsStatsView{preset: wsDefaultPreset, follow: true, rep: wsTestReport()}
	m.wsStatsKey("esc")
	if m.tab != TabWorkspace {
		t.Fatalf("esc left tab = %v, want the workspace", m.tab)
	}
}

// TestStatsTabTickHoldsStillOffTheTab: the tick re-arms nothing for a
// tab that is not on screen, and it does not pile measures onto one
// already in flight.
func TestStatsTabTickHoldsStillOffTheTab(t *testing.T) {
	m := NewShell(theme.GummiDark(), "v0.1.0-test")
	m.wsstats = &wsStatsView{preset: wsDefaultPreset, follow: true, rep: wsTestReport()}
	if _, ok := m.updateWsStats(wsStatsTickMsg{}); !ok {
		t.Fatal("the tick message was not claimed")
	}
	if m.wsstats.measuring {
		t.Error("the tick measured while the tab was not on screen")
	}
}

// TestTheStatsTabReadsTheRecord walks the real path — store to
// buildWsReport to fold — over a throwaway workspace, so the wiring the
// pure tests cannot see (the query, the row snapshot, the per-session
// reads) is exercised once.
func TestTheStatsTabReadsTheRecord(t *testing.T) {
	_, store := uiRepo(t)
	ctx := context.Background()

	f := mkSession(t, store, 1, "wired", domain.StageDone)
	at := wsTestBase
	for _, ev := range []state.SessionEvent{
		{Session: f.ID, Stage: domain.StageImplement, Kind: state.EventStageEnter, At: at, Payload: wsEnter("implementer")},
		{Session: f.ID, Stage: domain.StageImplement, Kind: state.EventStageExit, At: at.Add(time.Hour), Payload: wsExit(9)},
	} {
		if err := store.AppendEvent(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}

	rows := []sessionRow{{F: f}}
	rep, err := buildWsReport(ctx, store, rows, nil, wsTestBase.Add(-time.Minute), wsTestBase.Add(2*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Lanes) != 1 {
		t.Fatalf("lanes = %d, want the one session that ran", len(rep.Lanes))
	}
	if rep.Credits != 9 {
		t.Errorf("credits = %.2f, want the exited pass's 9", rep.Credits)
	}
	if rep.AllTime.Sessions != 1 {
		t.Errorf("all-time sessions = %d, want the row the workspace holds", rep.AllTime.Sessions)
	}

	// The window is what makes the lane: the same session measured against
	// a window its life falls outside of draws nothing.
	empty, err := buildWsReport(ctx, store, rows, nil, wsTestBase.Add(48*time.Hour), wsTestBase.Add(72*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(empty.Lanes) != 0 {
		t.Errorf("a session outside the window drew %d lanes, want none", len(empty.Lanes))
	}
	if empty.AllTime.Sessions != 1 {
		t.Errorf("all-time lost the quiet session: %d sessions", empty.AllTime.Sessions)
	}
}

// TestTheStatsTabCountsASessionsRuns: a workflow step's session is never a
// workspace row, but what it spent came out of its session's envelope. The
// stats fold it into the session — its lane, the window and the all-time
// total — without counting the step as a session of its own; and the
// session's own figure on the workspace says the same.
func TestTheStatsTabCountsASessionsRuns(t *testing.T) {
	_, store := uiRepo(t)
	ctx := context.Background()
	spend := func(f domain.Session, credits float64) domain.Session {
		t.Helper()
		if err := store.AddSpend(ctx, f.ID, credits, 0, 100, 10); err != nil {
			t.Fatal(err)
		}
		if err := store.RecordStageSpend(ctx, f.ID, state.SpendSample{
			Stage: domain.StageImplement, Pass: "gen-" + string(f.ID), Role: "implementer", Model: "m",
			Credits: credits, InputTokens: 100, OutputTokens: 10,
		}); err != nil {
			t.Fatal(err)
		}
		got, err := store.GetSession(ctx, f.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	sess := spend(mkSession(t, store, 1, "session", domain.StageImplement), 10)
	step := spend(mkSession(t, store, 2, "step", domain.StageImplement), 30)
	step.Child = domain.ChildLink{Of: sess.ID, Seq: 1, Node: "one"}
	children := map[domain.SessionID]domain.Session{step.ID: step}
	bd, err := store.StageBreakdown(ctx, sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	rows := []sessionRow{{F: sess, StageSpend: bd}}
	now := time.Now()
	w := fleetrun.Window{From: now.Add(-time.Hour), To: now.Add(time.Hour)}
	rep, err := buildFleetReport(ctx, store, rows, children, w, now, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Lanes) != 1 || rep.Lanes[0].ID != sess.ID || rep.Lanes[0].Credits != 40 {
		t.Errorf("lanes = %+v, want the session's one, at its own 10 and its step's 30", rep.Lanes)
	}
	if rep.Credits != 40 || rep.AllTime.Credits != 40 || rep.AllTime.Sessions != 1 {
		t.Errorf("window %.2f, all-time %.2f over %d sessions; want 40 over the one session",
			rep.Credits, rep.AllTime.Credits, rep.AllTime.Sessions)
	}
	if rows[0].F.Spend.Credits != 10 || len(rows[0].StageSpend) != len(bd) {
		t.Error("the fold wrote into the workspace's own row")
	}

	m := NewShell(theme.GummiDark(), "v0.1.0-test")
	m.children = children
	if sp, live := m.envelopeSpend(sess); sp.Credits != 40 || live != 0 {
		t.Errorf("the session's envelope spend = %.2f (live %.2f), want its own and its step's 40", sp.Credits, live)
	}
}

// TestTheStatsTabCountsSpendThatLogsNoEvent walks the real path for a
// session that spends without logging an event — a freeform session logs none
// (DESIGN §19.3a), and a goal's lead books spend beside no session. The
// session used to have no lane at all, so the window never came to the
// workspace's total; now its lane is its counter, and running is the
// workspace's set (boardBusy), not the record's.
func TestTheStatsTabCountsSpendThatLogsNoEvent(t *testing.T) {
	_, store := uiRepo(t)
	ctx := context.Background()

	f := mkSession(t, store, 1, "no events", domain.StageImplement)
	quiet := mkSession(t, store, 2, "quiet", domain.StageImplement)
	for _, credits := range []float64{36, 12} {
		if err := store.AddSpend(ctx, f.ID, credits, 0, 100, 10); err != nil {
			t.Fatal(err)
		}
		if err := store.RecordStageSpend(ctx, f.ID, state.SpendSample{
			Stage: domain.StageImplement, Pass: "gen-" + strconv.FormatFloat(credits, 'f', 0, 64),
			Role: "implementer", Model: "m", Credits: credits, InputTokens: 100, OutputTokens: 10,
		}); err != nil {
			t.Fatal(err)
		}
	}
	f, err := store.GetSession(ctx, f.ID)
	if err != nil {
		t.Fatal(err)
	}
	bd, err := store.StageBreakdown(ctx, f.ID)
	if err != nil {
		t.Fatal(err)
	}
	rows := []sessionRow{{F: f, StageSpend: bd}, {F: quiet}}
	now := time.Now()
	w := fleetrun.Window{From: now.Add(-time.Hour), To: now.Add(time.Hour)}
	rep, err := buildFleetReport(ctx, store, rows, nil, w, now, map[domain.SessionID]bool{f.ID: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Lanes) != 1 || rep.Lanes[0].ID != f.ID {
		t.Fatalf("lanes = %+v, want the session that spent", rep.Lanes)
	}
	if l := rep.Lanes[0]; l.Credits != 48 || !l.Running {
		t.Errorf("lane = %.2f credits, running %v; want its counter's 48, running by the workspace's word", l.Credits, l.Running)
	}
	if rep.Credits != rep.AllTime.Credits || rep.Running != 1 {
		t.Errorf("window %.2f, all-time %.2f, running %d; want the two totals equal and one running",
			rep.Credits, rep.AllTime.Credits, rep.Running)
	}
}

// TestStatsTabArrivesMeasured: entering the tab mounts it and fires the
// measure; the loaded message lands it. The round trip through the real
// commands, so gotoTab's arrival contract is asserted where it lives.
func TestStatsTabArrivesMeasured(t *testing.T) {
	ws, store := uiRepo(t)
	m := NewShell(theme.GummiDark(), "v0-test")
	m.Attach(store, ws)
	m.now = func() time.Time { return wsTestBase.Add(24 * time.Hour) }
	m.rows = []sessionRow{} // no sessions yet: the measure returns an empty fold

	if cmd := m.ensureWsStats(); cmd == nil {
		t.Fatal("first arrival did not mount the tab and fire a measure")
	}
	if m.wsstats == nil || !m.wsstats.measuring {
		t.Fatal("the tab is not mounted mid-measure")
	}
	if cmd := m.ensureWsStats(); cmd != nil {
		t.Fatal("a second arrival re-measured an in-flight page")
	}

	// The measured report lands: the page stops claiming to be reading.
	msg := wsStatsLoadedMsg{rep: &fleetrun.Report{}}
	if _, ok := m.updateWsStats(msg); !ok {
		t.Fatal("the loaded message was not claimed")
	}
	if m.wsstats.measuring {
		t.Error("the tab is still marked measuring after its report landed")
	}
}

// TestTheStatsTabPrintsCostAndTokens: the ledger has to answer what the
// workspace cost in money and what it spent in tokens, for the window and
// for all time. Credits alone are a unit nobody is billed in, and a
// token figure without its cache share overstates what was paid for.
func TestTheStatsTabPrintsCostAndTokens(t *testing.T) {
	w := wsTestWindow()
	c := wsTestSession(1, "dark mode")
	c.Events = append(c.Events,
		wsTestEvent(c, domain.StageImplement, state.EventStageEnter, wsEnter("implementer"), wsTestBase),
		wsTestEvent(c, domain.StageImplement, state.EventStageExit, wsExit(120), wsTestBase.Add(2*time.Hour)),
	)
	rows := []state.StageSpend{{
		Stage: domain.StageImplement, Pass: "s1", Role: "implementer", Model: "fake-model",
		Credits: 120, InputTokens: 600_000, CachedTokens: 400_000, OutputTokens: 50_000,
		UpdatedAt: wsTestBase,
	}}
	c.Run = sessionrun.Report(sessionrun.Input{Session: c.Session, Events: c.Events, Spend: rows})
	c.Session.Spend = domain.Spend{Credits: 120}
	rep := fleetrun.Fold(fleetrun.Input{
		Now: w.To, Window: w, Sessions: []fleetrun.Session{c},
		Rows: []fleetrun.AllTimeRow{{Session: c.Session, StageSpend: rows}},
	})

	m := NewShell(theme.GummiDark(), "v0.1.0-test")
	m.wsstats = &wsStatsView{preset: wsDefaultPreset, follow: true, rep: &rep}
	out := stripANSI(m.wsStatsRender(120, 40))

	for _, want := range []string{
		"$1.20",              // 120 credits, in the unit the bill uses
		"1.0M in",            // fresh input plus what the cache served
		"(40% cached)",       // the share that changes what the credits mean
		"50.0k out",          //
		"window", "all-time", // one row per column, attributed apart
	} {
		if !strings.Contains(out, want) {
			t.Errorf("ledger lacks %q:\n%s", want, out)
		}
	}
}

// TestTheLedgerSaysNothingAboutACacheItWasNeverTold: a backend that
// reports no cache reads leaves the clause off entirely — "(0% cached)"
// would read as a cache that missed every time.
func TestTheLedgerSaysNothingAboutACacheItWasNeverTold(t *testing.T) {
	if got := wsTokenClause(fleetrun.Tokens{Input: 1000, Output: 200}); got != "1.0k in · 200 out" {
		t.Errorf("token clause = %q, want no cache clause", got)
	}
	if got := wsTokenClause(fleetrun.Tokens{}); got != "" {
		t.Errorf("token clause of nothing = %q, want empty", got)
	}
}

// TestTheStatsTabRulesItsSections: every section on the page is
// preceded by a blank row, the rule statsHeading gives the session's own
// run tab. Without it the three ledgers run together and a reader has
// to find the headings by reading them.
func TestTheStatsTabRulesItsSections(t *testing.T) {
	m := NewShell(theme.GummiDark(), "v0.1.0-test")
	m.wsstats = &wsStatsView{preset: wsDefaultPreset, follow: true, rep: wsTestReport()}
	lines := strings.Split(stripANSI(m.wsStatsRender(120, 40)), "\n")
	for _, title := range []string{"THE TIMELINE", "WHERE IT WENT", "THE CLOCK", "TOP SESSIONS"} {
		at := -1
		for i, l := range lines {
			if strings.Contains(l, title) {
				at = i
				break
			}
		}
		if at < 0 {
			t.Errorf("page lacks the %s section:\n%s", title, strings.Join(lines, "\n"))
			continue
		}
		if at == 0 || strings.TrimSpace(lines[at-1]) != "" {
			t.Errorf("%s has no rule above it — preceded by %q", title, lines[at-1])
		}
	}
}

// TestTheStatsTabKeepsItsLeftMargin: every row the page draws sits
// behind the same margin, the timeline's lanes and axis included. A
// block hanging a column left of the headings above it reads as a
// second page pasted into this one.
func TestTheStatsTabKeepsItsLeftMargin(t *testing.T) {
	m := NewShell(theme.GummiDark(), "v0.1.0-test")
	m.wsstats = &wsStatsView{preset: wsDefaultPreset, follow: true, rep: wsTestReport()}
	for _, l := range strings.Split(stripANSI(m.wsStatsRender(120, 40)), "\n") {
		if strings.TrimSpace(l) == "" {
			continue
		}
		if !strings.HasPrefix(l, " ") {
			t.Errorf("row starts at the pane edge, outside the page's margin: %q", l)
		}
	}
}

// TestTheStatsTabStacksItsLedgersWhenTheColumnsWouldCollide: a bucket
// row is a fixed grid, so a half-pane narrower than the row cannot hold
// it. Below that width the window and all-time ledgers go one under the
// other, each whole, and nothing on the page overruns the pane.
func TestTheStatsTabStacksItsLedgersWhenTheColumnsWouldCollide(t *testing.T) {
	m := NewShell(theme.GummiDark(), "v0.1.0-test")
	m.wsstats = &wsStatsView{preset: wsDefaultPreset, follow: true, rep: wsTestReport()}

	const narrow = 80
	stacked := false
	for _, l := range strings.Split(stripANSI(m.wsStatsRender(narrow, 40)), "\n") {
		if ansi.StringWidth(l) > narrow {
			t.Errorf("row overruns an %d-column pane (%d wide): %q", narrow, ansi.StringWidth(l), l)
		}
		if strings.Contains(l, "window") && strings.Contains(l, "all-time") {
			t.Errorf("the two ledgers share a row on a narrow pane: %q", l)
		}
		if strings.TrimSpace(l) == "all-time · 2 sessions" {
			stacked = true
		}
	}
	if !stacked {
		t.Error("the narrow pane never labelled the stacked all-time ledger")
	}
	// Wide enough for two columns, they are two columns again.
	paired := false
	wide := strings.Split(stripANSI(m.wsStatsRender(140, 40)), "\n")
	for _, l := range wide {
		if strings.Contains(l, "window") && strings.Contains(l, "all-time · 2 sessions") {
			paired = true
		}
	}
	if !paired {
		t.Errorf("a wide pane did not put the two ledgers side by side:\n%s", strings.Join(wide, "\n"))
	}
}

// TestTheStatsTabDropsTheAxisWithTheLanes: a pane too short for the
// timeline gets the sentence and nothing else — a ruler under lanes
// nobody drew measures nothing, and its legend would be an empty row.
func TestTheStatsTabDropsTheAxisWithTheLanes(t *testing.T) {
	m := NewShell(theme.GummiDark(), "v0.1.0-test")
	m.wsstats = &wsStatsView{preset: wsDefaultPreset, follow: true, rep: wsTestReport()}
	out := stripANSI(m.wsStatsRender(120, 16))
	if !strings.Contains(out, "needs a taller pane") {
		t.Fatalf("short pane drew a timeline anyway:\n%s", out)
	}
	if strings.Contains(out, "└") || strings.Contains(out, "❯") {
		t.Errorf("the axis outlived the lanes it measures:\n%s", out)
	}
}
