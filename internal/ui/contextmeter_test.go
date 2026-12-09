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
	"github.com/morphis/gummi/internal/ui/theme"
)

func TestFitHeaderContextMeterThresholds(t *testing.T) {
	s := theme.New(theme.GummiDark())

	cases := []struct {
		name        string
		ctx         agent.Context
		wantPlain   string
		wantStyled  string
		wantCompact bool
	}{
		{
			name:        "normal 42%",
			ctx:         agent.Context{Tokens: 42_000, Limit: 100_000},
			wantPlain:   "ctx 42% ██░░░",
			wantStyled:  s.Subtle.Render("ctx 42%"),
			wantCompact: false,
		},
		{
			name:        "just below warning 69%",
			ctx:         agent.Context{Tokens: 69_999, Limit: 100_000},
			wantPlain:   "ctx 69% ███░░",
			wantStyled:  s.Subtle.Render("ctx 69%"),
			wantCompact: false,
		},
		{
			name:        "warning at 70%",
			ctx:         agent.Context{Tokens: 70_000, Limit: 100_000},
			wantPlain:   "ctx 70% ███░░",
			wantStyled:  s.Warning.Render("ctx 70%"),
			wantCompact: false,
		},
		{
			name:        "warning at 89%",
			ctx:         agent.Context{Tokens: 89_999, Limit: 100_000},
			wantPlain:   "ctx 89% ████░",
			wantStyled:  s.Warning.Render("ctx 89%"),
			wantCompact: false,
		},
		{
			name:        "danger at 90%",
			ctx:         agent.Context{Tokens: 90_000, Limit: 100_000},
			wantPlain:   "ctx 90% ████░ /compact",
			wantStyled:  s.Error.Render("ctx 90%"),
			wantCompact: true,
		},
		{
			name:        "danger at 100%",
			ctx:         agent.Context{Tokens: 100_000, Limit: 100_000},
			wantPlain:   "ctx 100% █████ /compact",
			wantStyled:  s.Error.Render("ctx 100%"),
			wantCompact: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := fitHeaderContextMeter(s, tc.ctx, 80)
			if plain := ansi.Strip(got); plain != tc.wantPlain {
				t.Errorf("plain = %q, want %q", plain, tc.wantPlain)
			}
			if !strings.Contains(got, tc.wantStyled) {
				t.Errorf("styled output %q missing expected style fragment %q", got, tc.wantStyled)
			}
			if hasCompact := strings.Contains(ansi.Strip(got), "/compact"); hasCompact != tc.wantCompact {
				t.Errorf("has /compact = %v, want %v (got %q)", hasCompact, tc.wantCompact, ansi.Strip(got))
			}
		})
	}
}

func TestFitHeaderContextMeterUnknownLimit(t *testing.T) {
	s := theme.New(theme.GummiDark())

	cases := []struct {
		tokens int64
		want   string
	}{
		{38_000, "ctx 38k"},
		{1_500, "ctx 1.5k"},
		{2_000, "ctx 2k"},
		{500, "ctx 500"},
		{1_200_000, "ctx 1.2M"},
		{2_000_000, "ctx 2M"},
	}
	for _, tc := range cases {
		got := fitHeaderContextMeter(s, agent.Context{Tokens: tc.tokens, Limit: 0}, 40)
		if plain := ansi.Strip(got); plain != tc.want {
			t.Errorf("tokens=%d: plain = %q, want %q", tc.tokens, plain, tc.want)
		}
		if !strings.Contains(got, s.Subtle.Render(tc.want)) {
			t.Errorf("tokens=%d: expected Subtle style, got %q", tc.tokens, got)
		}
		if strings.Contains(got, "█") || strings.Contains(got, "░") || strings.Contains(got, "/compact") {
			t.Errorf("tokens=%d: unknown limit should not show bar or /compact: %q", tc.tokens, ansi.Strip(got))
		}
	}
}

func TestFitHeaderContextMeterNothingReported(t *testing.T) {
	s := theme.New(theme.GummiDark())
	for _, ctx := range []agent.Context{
		{},
		{Tokens: 0, Limit: 200_000},
		{Tokens: -1, Limit: 200_000},
	} {
		if got := fitHeaderContextMeter(s, ctx, 80); got != "" {
			t.Errorf("ctx=%+v: got %q, want empty string", ctx, got)
		}
	}
}

func TestFitHeaderContextMeterDegradesCleanly(t *testing.T) {
	s := theme.New(theme.GummiDark())
	danger := agent.Context{Tokens: 92_000, Limit: 100_000}

	// Full: "ctx 92% ████░ /compact" (22 cols)
	if got := ansi.Strip(fitHeaderContextMeter(s, danger, 22)); got != "ctx 92% ████░ /compact" {
		t.Errorf("avail=22: got %q", got)
	}
	// Drops bar first: "ctx 92% /compact" (16 cols)
	if got := ansi.Strip(fitHeaderContextMeter(s, danger, 18)); got != "ctx 92% /compact" {
		t.Errorf("avail=18: got %q, want %q", got, "ctx 92% /compact")
	}
	// Drops /compact next: "ctx 92%" (7 cols)
	if got := ansi.Strip(fitHeaderContextMeter(s, danger, 10)); got != "ctx 92%" {
		t.Errorf("avail=10: got %q, want %q", got, "ctx 92%")
	}
	// Drops completely when too narrow.
	if got := fitHeaderContextMeter(s, danger, 6); got != "" {
		t.Errorf("avail=6: got %q, want empty", got)
	}
}

func TestThreadHeaderContextMeterLiveAndNarrow(t *testing.T) {
	var turn int
	fake := &agent.Fake{
		Caps: agent.Capabilities{Resume: true, UsageEvents: true},
		Responder: func(_ agent.SessionOpts, _ string) []agent.Event {
			turn++
			if turn == 1 {
				return []agent.Event{
					{Kind: agent.EventContext, Context: agent.Context{Tokens: 42_000, Limit: 100_000}},
					{Kind: agent.EventMessage, Text: "first reply"},
					{Kind: agent.EventIdle},
				}
			}
			return []agent.Event{
				{Kind: agent.EventContext, Context: agent.Context{Tokens: 92_000, Limit: 100_000}},
				{Kind: agent.EventMessage, Text: "second reply"},
				{Kind: agent.EventIdle},
			}
		},
	}

	m, eng := agentWorkspace(t, fake)
	r := freeformRow(7, "context meter check", true)
	if err := m.store.CreateSession(context.Background(), &r.F); err != nil {
		t.Fatal(err)
	}
	ff, err := eng.OpenFreeform(context.Background(), r.F)
	if err != nil {
		t.Fatal(err)
	}
	m.rows = []sessionRow{r}
	m.sel = 0
	m.sessionOpen = true
	model, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 34})
	m = model.(*Shell)

	// Before any backend context event: nothing shown.
	headBefore := strings.Join(threadHeader(m.styles, m, r, 84), "\n")
	if strings.Contains(ansi.Strip(headBefore), "ctx ") {
		t.Fatalf("header showed context meter before any report:\n%s", ansi.Strip(headBefore))
	}

	waitContext := func(wantTokens int64) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if ff.Context().Tokens == wantTokens && !ff.Busy() {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for context tokens=%d (got %+v, busy=%v)", wantTokens, ff.Context(), ff.Busy())
	}

	// Turn 1: 42% context.
	if err := ff.Send(context.Background(), "hello"); err != nil {
		t.Fatal(err)
	}
	waitContext(42_000)

	lines := threadHeader(m.styles, m, r, 84)
	if len(lines) != 2 {
		t.Fatalf("desktop header lines = %d, want 2", len(lines))
	}
	if !strings.Contains(ansi.Strip(lines[1]), "ctx 42% ██░░░") {
		t.Errorf("desktop header missing 42%% meter:\n%s", ansi.Strip(lines[1]))
	}
	if w := ansi.StringWidth(lines[1]); w > 84 {
		t.Errorf("desktop header line 2 overflowed inner=84: width=%d", w)
	}

	// Turn 2: updates live to 92% with /compact hint.
	if err := ff.Send(context.Background(), "more"); err != nil {
		t.Fatal(err)
	}
	waitContext(92_000)

	lines = threadHeader(m.styles, m, r, 84)
	plainLine2 := ansi.Strip(lines[1])
	if !strings.Contains(plainLine2, "ctx 92%") || !strings.Contains(plainLine2, "/compact") {
		t.Errorf("desktop header did not update live to 92%% + /compact:\n%s", plainLine2)
	}
	if !strings.Contains(lines[1], m.styles.Error.Render("ctx 92%")) {
		t.Errorf("92%% meter not rendered in theme Error style")
	}
	// Working strip must not duplicate the context meter now that the header shows it.
	if strip := ansi.Strip(m.liveWorkingLine(m.styles, ff.Snapshot(), 84)); strings.Contains(strip, "ctx ") {
		t.Errorf("liveWorkingLine duplicated context meter: %q", strip)
	}

	// Narrow width: 60 columns (compact mode) must never overflow and must keep session identity.
	model, _ = m.Update(tea.WindowSizeMsg{Width: 60, Height: 24})
	m = model.(*Shell)
	inner60 := m.threadInnerWidth(60)
	narrowLines := threadHeader(m.styles, m, r, inner60)
	for i, l := range narrowLines {
		if w := ansi.StringWidth(l); w > inner60 {
			t.Errorf("60-col header line %d overflowed inner=%d: width=%d (%q)", i, inner60, w, ansi.Strip(l))
		}
	}
	if !strings.Contains(ansi.Strip(narrowLines[0]), "#7") {
		t.Errorf("60-col header dropped session id: %q", ansi.Strip(narrowLines[0]))
	}
	// Full thread view at 60 cols must never exceed 60 columns on any line.
	for i, l := range strings.Split(m.threadView(60, 24), "\n") {
		if w := ansi.StringWidth(l); w > 60 {
			t.Errorf("60-col threadView line %d overflowed 60 cols: width=%d (%q)", i, w, ansi.Strip(l))
		}
	}

	// Ultra-narrow 36 columns: drops context meter before status/id.
	model, _ = m.Update(tea.WindowSizeMsg{Width: 36, Height: 12})
	m = model.(*Shell)
	inner36 := m.threadInnerWidth(36)
	tinyLines := threadHeader(m.styles, m, r, inner36)
	if len(tinyLines) != 1 {
		t.Fatalf("36-col header lines = %d, want 1", len(tinyLines))
	}
	plainTiny := ansi.Strip(tinyLines[0])
	if w := ansi.StringWidth(tinyLines[0]); w > inner36 {
		t.Errorf("36-col header overflowed inner=%d: width=%d (%q)", inner36, w, plainTiny)
	}
	if !strings.Contains(plainTiny, "#7") {
		t.Errorf("36-col header lost session identity: %q", plainTiny)
	}
	if strings.Contains(plainTiny, "ctx ") {
		t.Errorf("36-col header should drop context meter when space is tight: %q", plainTiny)
	}
}

func TestThreadHeaderContextMeterZeroBudgetCompact60(t *testing.T) {
	m := freeformShell(t, 60, 24, true)
	r := m.rows[m.sel]
	r.F.Budget = domain.Budget{} // no budget -> more room on compact header
	m.rows[m.sel] = r
	inner := m.threadInnerWidth(60)
	lines := threadHeader(m.styles, m, r, inner)
	if len(lines) != 1 {
		t.Fatalf("compact header lines = %d, want 1", len(lines))
	}
	if w := ansi.StringWidth(lines[0]); w > inner {
		t.Errorf("compact header overflowed inner=%d: width=%d", inner, w)
	}
}
