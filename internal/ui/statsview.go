package ui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/sessionrun"
	"github.com/morphis/gummi/internal/ui/theme"
)

// The stats tab: where a session's credits and hours went.
//
// The workspace already answers the session's other questions. The inbox says
// what needs you; the thread says what happened; the week view says what
// a run produced. None of them said how a session ran — which pass burned
// the money, how long it sat waiting on you, what it did with its hands.
// The nearest thing was the thread's folded receipt, one line per
// finished session, which is the right idea at the wrong scale: per
// session, never totalled and never compared.
//
// It is a tab and not a section of the thread for the same reason the
// artifact and the diff are tabs (sessiontabs.go): reading is what you do
// before answering, and a reading surface offered among the answers is a
// row the reader has to rule out every visit.
//
// Where a backend cannot report something, the surface says so in the
// sentence where the number would have been, rather than rendering an
// empty list as a quiet zero.

// statsView is the mounted run tab.
type statsView struct {
	f      domain.Session
	report sessionrun.Run
	scroll int
}

type statsLoadedMsg struct {
	f      domain.Session
	report sessionrun.Run
	err    error
}

// openStats reads the session's record and mounts its run tab. Every read
// degrades to its zero value rather than failing the surface: a reader
// asking how a session ran must still get the part of the answer that is
// readable.
func (m *Shell) openStats(f domain.Session) tea.Cmd {
	store := m.store
	return func() tea.Msg {
		if store == nil {
			return statsLoadedMsg{f: f, err: fmt.Errorf("no store to read the run from")}
		}
		ctx := context.Background()
		// The session is re-read rather than taken from the workspace row: the
		// row is a snapshot from the last workspace refresh, while everything
		// below is read now, and a one-shot that spent two credits in
		// between would leave the totals disagreeing with the breakdown
		// they are supposed to be the sum of. A ledger whose columns do
		// not add up is worse than no ledger.
		if fresh, err := store.GetSession(ctx, f.ID); err == nil {
			f = fresh
		}
		in, err := sessionrun.Gather(ctx, store, f)
		if err != nil {
			return statsLoadedMsg{f: f, err: err}
		}
		return statsLoadedMsg{f: f, report: sessionrun.Report(in)}
	}
}

func (m *Shell) statsLoaded(msg statsLoadedMsg) tea.Cmd { //nolint:unparam // a message handler: every handler returns the follow-up command
	if msg.err != nil {
		m.notice = noticeMsg{text: sanitize(msg.err.Error()), isErr: true}
		return nil
	}
	scroll := 0
	if m.stats != nil && m.stats.f.ID == msg.f.ID {
		scroll = m.stats.scroll
	}
	m.stats = &statsView{f: msg.f, report: msg.report, scroll: scroll}
	return nil
}

func (m *Shell) handleStatsKey(key string) tea.Cmd {
	rv := m.stats
	switch key {
	case "esc", "q":
		m.stats = nil
	case "j", "down":
		rv.scroll++
	case "k", "up":
		if rv.scroll > 0 {
			rv.scroll--
		}
	case "pgdown", "space":
		rv.scroll += 10
	case "pgup":
		rv.scroll = max(0, rv.scroll-10)
	case "r":
		return m.openStats(rv.f)
	}
	return nil
}

// statsViewRender draws the run, scrolled.
func (m *Shell) statsViewRender(w, h int) string {
	lines := statsLines(m.styles, m.stats.report, w)
	rv := m.stats
	if rv.scroll > len(lines)-1 {
		rv.scroll = max(0, len(lines)-1)
	}
	end := min(len(lines), rv.scroll+h)
	return strings.Join(lines[rv.scroll:end], "\n")
}

// statsBarWidth is how wide the magnitude bars are drawn, in columns. Wide
// enough for a share to read at a glance, narrow enough that the figure
// beside it still fits on a modest terminal.
const statsBarWidth = 24

// statsHeading is a section rule: a blank row and the section's name, the
// same shape every other pane in the workspace uses for its headers.
func statsHeading(s *theme.Styles, title string) []string {
	return []string{"", " " + s.PaneTitleActive.Render(strings.ToUpper(title))}
}

// statsLines renders the whole surface, top to bottom.
func statsLines(s *theme.Styles, r sessionrun.Run, w int) []string {
	var out []string
	add := func(line string) { out = append(out, line) }
	clip := func(text string) string { return ansi.Truncate(text, max(w-1, 10), "…") }

	add(" " + s.SessionTitle.Render(clip(r.ID.Ref()+"  "+r.Title)))
	if n := len(r.Passes); n == 1 {
		add(" " + s.Muted.Render("1 pass"))
	} else if n > 1 {
		add(" " + s.Muted.Render(fmt.Sprintf("%d passes", n)))
	}
	if len(r.Passes) == 0 {
		// A session with no passes usually has not run. A freeform session is the
		// exception: nothing mirrors a stage enter for it because it enters
		// none, and it can still have a real bill — the pty drive found this
		// surface saying "nothing has run on this session yet" in front of a
		// session that had spent nine thousand credits, which is the one answer
		// it must not give.
		//
		// What is known without passes is the money (the rollup rows are
		// filed per model regardless) and the envelope. The clock and the
		// hands are derived from passes, so they are left out rather than
		// printed as zeroes.
		if r.Money.Credits == 0 && r.Money.Estimated == 0 {
			add("")
			add(" " + s.Subtle.Render("nothing has run on this session yet"))
			return out
		}
		out = append(out, statsMoneyLines(s, r, clip)...)
		out = append(out, statsEnvelopeLines(s, r)...)
		return out
	}

	out = append(out, statsMoneyLines(s, r, clip)...)
	out = append(out, statsClockLines(s, r)...)
	out = append(out, statsHandsLines(s, r, clip)...)
	out = append(out, statsEnvelopeLines(s, r)...)
	return out
}

func statsMoneyLines(s *theme.Styles, r sessionrun.Run, clip func(string) string) []string {
	out := statsHeading(s, "where it went")
	add := func(line string) { out = append(out, line) }
	for _, b := range r.Money.ByModel {
		add(clip(fmt.Sprintf("  %-11s %s %9s  %3.0f%%",
			clipPlain(b.Name, 11), s.Info.Render(statsBar(b.Credits, r.Money.Credits)),
			usd(b.Credits), share(b.Credits, r.Money.Credits)*100)))
	}
	add(clip(fmt.Sprintf("  %-11s %s %9s",
		"", strings.Repeat(" ", statsBarWidth), usd(r.Money.Credits))))
	// An unsettled figure is marked where it stands rather than in a
	// footnote: a number a provider may still correct has to read as one.
	if r.Money.Estimated > 0 {
		add("  " + s.Warning.Render("~"+usd(r.Money.Estimated)+" estimated") +
			" " + s.Faint.Render("— not yet settled by the provider"))
	}
	// Spend no pass holds, named here rather than left for a reader to
	// find by adding the passes up and coming out short. A run with no
	// passes spent all of it so, and the sentence would say nothing.
	if r.Money.Elsewhere > 0 && len(r.Passes) > 0 {
		add("  " + s.Muted.Render(usd(r.Money.Elsewhere)+" on turns that are not passes"))
	}
	return out
}

func statsClockLines(s *theme.Styles, r sessionrun.Run) []string {
	if r.Clock.Elapsed <= 0 {
		return nil
	}
	out := append(statsHeading(s, "the clock"),
		fmt.Sprintf("  %-15s %10s", "agent working", shortDur(r.Clock.Agent)),
		fmt.Sprintf("  %-15s %10s  %s", "waiting on you", shortDur(r.Clock.OnYou),
			s.Muted.Render(fmt.Sprintf("(%.0f%%)", r.Clock.OnYouShare()*100))),
	)
	// Only a session with unexplained time has to account for it; the rest
	// say nothing rather than a zero.
	if r.Clock.Idle > 0 {
		out = append(out, fmt.Sprintf("  %-15s %10s  %s", "nothing running", shortDur(r.Clock.Idle),
			s.Muted.Render(fmt.Sprintf("(%.0f%%)", r.Clock.IdleShare()*100))))
	}
	out = append(out, fmt.Sprintf("  %-15s %10s", "elapsed", shortDur(r.Clock.Elapsed)))
	return out
}

func statsHandsLines(s *theme.Styles, r sessionrun.Run, clip func(string) string) []string {
	out := statsHeading(s, "its hands")
	add := func(line string) { out = append(out, clip(line)) }

	add(fmt.Sprintf("  %-15s %d", "turns", r.Hands.Turns))
	// The honest shape of a missing record: where a backend cannot report
	// something, say so in the sentence the number would have taken. Three
	// of gummi's six backends report no tool outcomes, and a zero here
	// would be a claim about the session that only holds about the backend.
	if r.Hands.Tools == nil {
		add("  " + fmt.Sprintf("%-15s ", "tools") +
			s.Faint.Render("none recorded — this backend reports no tool calls"))
	} else {
		add(fmt.Sprintf("  %-15s %d call%s, %d failed", "tools",
			r.Hands.ToolCalls, plural(r.Hands.ToolCalls), r.Hands.ToolFails))
		for _, t := range r.Hands.Tools {
			line := fmt.Sprintf("    %-13s %d", t.Name, t.Calls)
			if t.Fails > 0 {
				line += fmt.Sprintf(", %d failed", t.Fails)
			}
			if t.Total > 0 {
				line += " · " + shortDur(t.Total)
			}
			add(s.Subtle.Render(line))
		}
	}
	for _, sk := range r.Hands.Skills {
		what := sk.Detail
		if what == "" {
			what = "(not recorded)"
		}
		add(fmt.Sprintf("  %-15s %s ×%d", "skill", what, sk.Calls))
	}
	for _, sa := range r.Hands.Subagents {
		add(fmt.Sprintf("  %-15s %d spawned", "subagents", sa.Calls))
	}
	for _, c := range r.Hands.Checks {
		line := fmt.Sprintf("  check %-9s %d run%s", c.Name, c.Runs, plural(c.Runs))
		if c.Fails > 0 {
			line += fmt.Sprintf(", %d failed", c.Fails)
		}
		if c.Excused {
			line += " (pre-existing, excused)"
		}
		add(line)
	}
	add(fmt.Sprintf("  %-15s %d — %d you, %d autopilot", "asks",
		r.Judgment.Asks.Total, r.Judgment.Asks.ByYou, r.Judgment.Asks.ByMachine))
	for _, p := range r.Judgment.Parks {
		detail := p.Detail
		if detail == "" {
			detail = p.Reason
		}
		add(s.Subtle.Render(fmt.Sprintf("  %-15s %s", "parked", detail)))
	}
	return out
}

func statsEnvelopeLines(s *theme.Styles, r sessionrun.Run) []string {
	if r.Envelope.Granted <= 0 {
		return nil
	}
	out := statsHeading(s, "the envelope")
	line := fmt.Sprintf("  granted %s · spent %s · %.0f%% used",
		usd(float64(r.Envelope.Granted)), usd(r.Envelope.Spent), r.Envelope.Utilization()*100)
	if r.Envelope.Utilization() < 0.25 {
		out = append(out, s.Muted.Render(line))
		return out
	}
	out = append(out, line)
	return out
}

// statsBar draws a proportional magnitude bar. One hue for every share:
// these are shares of one total, not different kinds of thing, so the
// form that fits is magnitude, and magnitude needs no palette.
func statsBar(v, total float64) string {
	if total <= 0 || v <= 0 {
		return strings.Repeat(" ", statsBarWidth)
	}
	n := int(v/total*float64(statsBarWidth) + 0.5)
	if n < 1 {
		n = 1
	}
	if n > statsBarWidth {
		n = statsBarWidth
	}
	return strings.Repeat("█", n) + strings.Repeat(" ", statsBarWidth-n)
}

func share(v, total float64) float64 {
	if total <= 0 {
		return 0
	}
	return v / total
}

// shortDur renders a span the way a person reads one.
//
// A span under a second reads as "<1s" rather than rounding to "0s": a
// zero beside a nonzero share ("0s, 47%") reads as a broken number, and
// the honest thing to say about a stage that took 300ms is that it was
// too quick to matter, not that it took no time at all.
func shortDur(d time.Duration) string {
	switch {
	case d <= 0:
		return "—"
	case d < time.Second:
		return "<1s"
	case d < time.Minute:
		return fmt.Sprintf("%.0fs", d.Seconds())
	case d < time.Hour:
		return fmt.Sprintf("%.1fm", d.Minutes())
	default:
		return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
	}
}

// statsHasRecord reports whether a session has anything to show on the tab —
// used by the tab bar, so it never offers a surface that would open on
// an empty page.
func statsHasRecord(r sessionRow) bool {
	return r.F.Stage != domain.StageTodo || r.F.Spend.Credits > 0
}
