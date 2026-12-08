package ui

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/state"
	"github.com/morphis/gummi/internal/ui/theme"
	"github.com/morphis/gummi/internal/webapi"
)

func buildPerfShell(nSessions, nTurns int, withDecision, expanded bool) *Shell {
	m := NewShell(theme.GummiDark(), "v0-bench")
	now := time.Date(2026, 12, 8, 18, 0, 0, 0, time.UTC)
	m.now = func() time.Time { return now }
	m.width, m.height = 160, 48
	m.layout = m.computeLayout()
	m.sessionOpen = true
	m.draftActive = false
	m.threadOutputs = expanded
	m.remote = &remoteState{
		rows:        map[domain.SessionID]webapi.Row{},
		sessions:    map[domain.SessionID]webapi.Session{},
		snaps:       map[domain.SessionID]engine.Snapshot{},
		threads:     map[domain.SessionID][]webapi.Item{},
		sessApplied: map[domain.SessionID]uint64{},
	}

	var transcript []engine.Message
	codeSnippet := "```go\nfunc processBatch(ctx context.Context, items []string) error {\n\tfor i, item := range items {\n\t\tif item == \"\" {\n\t\t\treturn fmt.Errorf(\"empty item at %d\", i)\n\t\t}\n\t}\n\treturn nil\n}\n```"
	prose := "Here is an analysis of the **rendering pipeline** in `internal/ui/thread.go` and `internal/ui/transcript.go`:\n\n" +
		"- Every frame re-renders the entire `snap.Transcript` from message 0 to `len-1`, even though only ~30 rows are visible.\n" +
		"- Inline spans like `ansi.StringWidth` and `s.FillPanel` run across all offscreen lines before `composeThread` slices the window.\n" +
		"- Look at `https://example.com/very/long/url/that/requires/hard/wrapping/inside/breakLongWord/character/by/character`.\n\n" +
		codeSnippet

	for i := 0; i < nTurns; i++ {
		ts := now.Add(-time.Duration(nTurns-i) * time.Minute)
		transcript = append(transcript,
			engine.Message{
				Author:  engine.AuthorUser,
				Content: fmt.Sprintf("Turn %d: investigate the TUI performance regression in workspace rendering and scrolling", i+1),
				At:      ts,
			},
			engine.Message{
				Author:     engine.AuthorTool,
				Tool:       "Bash",
				Detail:     "go test ./internal/ui/...",
				Content:    "Bash  go test ./internal/ui/...",
				ToolStatus: engine.ToolOK,
				ToolOutput: strings.Repeat("PASS ok github.com/morphis/gummi/internal/ui 1.234s\n", 12),
				At:         ts.Add(2 * time.Second),
				DoneAt:     ts.Add(5 * time.Second),
			},
			engine.Message{
				Author:     engine.AuthorTool,
				Tool:       "Read",
				Detail:     "internal/ui/shell.go",
				Content:    "Read  internal/ui/shell.go",
				ToolStatus: engine.ToolOK,
				ToolOutput: strings.Repeat("func (m *Shell) View() tea.View { ... }\n", 8),
				At:         ts.Add(6 * time.Second),
				DoneAt:     ts.Add(7 * time.Second),
			},
			engine.Message{
				Author:  engine.AuthorAssistant,
				Content: prose,
				At:      ts.Add(15 * time.Second),
			},
		)
	}

	var rows []sessionRow
	for i := 1; i <= nSessions; i++ {
		id := domain.SessionID(fmt.Sprintf("FF-%03d", i))
		stage := domain.StageOpen
		status := webapi.StatusIdle
		closedAt := time.Time{}
		if i > 15 {
			stage = domain.StageDone
			status = webapi.StatusDone
			closedAt = now.Add(-time.Duration(i) * 3 * time.Hour)
		} else if i <= 2 {
			status = webapi.StatusRunning
		}
		f := domain.Session{
			ID:        id,
			Num:       i,
			Kind:      domain.KindFreeform,
			Title:     fmt.Sprintf("Session %d: improve TUI performance and correctness", i),
			Stage:     stage,
			Budget:    domain.Budget{Envelope: 2000},
			Spend:     domain.Spend{Credits: float64(i * 15)},
			CreatedAt: now.Add(-time.Duration(i) * time.Hour),
			UpdatedAt: now.Add(-time.Duration(i) * time.Minute),
		}
		rows = append(rows, sessionRow{
			F:         f,
			ClosedAt:  closedAt,
			LastReply: "Investigated the rendering bottleneck and found several caching opportunities.",
			LastAt:    f.UpdatedAt,
		})
		m.remote.rows[id] = webapi.Row{
			ID:       string(id),
			Kind:     string(domain.KindFreeform),
			Title:    f.Title,
			Status:   status,
			Envelope: 2000,
			Spend:    float64(i * 15),
			ActiveAt: f.UpdatedAt,
			Line:     "Investigated the rendering bottleneck.",
		}
		snap := engine.Snapshot{
			Session:     f,
			Interactive: true,
			Busy:        i <= 2 && (i != 1 || !withDecision),
			Transcript:  transcript,
		}
		if i == 1 && withDecision {
			snap.PendingAsk = &engine.Ask{
				CallID:   "call-1",
				Question: "Which optimization should we prioritize first for the TUI frame loop?",
				Options: []engine.AskOption{
					{Label: "Cache rendered thread blocks (Recommended)", Detail: "Avoid re-wrapping and re-styling every message on every frame"},
					{Label: "Eliminate visibleDecision double render", Detail: "Stop re-running threadRender inside statusView and key handlers"},
					{Label: "Coalesce engine streaming events", Detail: "Batch bursts of EventUpdated deltas to frame rate"},
				},
			}
			m.inbox.add(id, attnQuestion, "asks: "+snap.PendingAsk.Question)
		}
		m.remote.snaps[id] = snap
	}
	m.rows = rows
	m.sel = 0
	m.focusThreadInput()
	return m
}

func TestVisibleDecisionDoesNotDuplicateHitsOrDriftScroll(t *testing.T) {
	m := buildPerfShell(10, 10, true, false)
	_ = m.View()

	m.scrollThreadBy(12)
	wantScroll := m.threadScroll
	if wantScroll == 0 {
		t.Fatal("expected thread to scroll up")
	}

	_ = m.View()
	_ = m.View()
	if m.threadScroll != wantScroll {
		t.Fatalf("threadScroll drifted from %d to %d across repeated View() calls", wantScroll, m.threadScroll)
	}

	composerHits := 0
	for _, hr := range m.hits.regions {
		if hr.kind == hitComposer {
			composerHits++
		}
	}
	if composerHits != 1 {
		t.Fatalf("hitComposer registered %d times in one frame, want 1 (duplicate from visibleDecision)", composerHits)
	}
}

func TestFramedDecisionCardHighlightsChatFooter(t *testing.T) {
	m := buildPerfShell(2, 1, true, false)
	r := m.rows[0]
	d := m.openDecision(r)
	if d == nil || d.ask == nil {
		t.Fatal("expected open ask decision")
	}
	m.syncDecision(d)
	// Move cursor onto the synthetic "Chat about this" option (index len(ask.Options)).
	m.decisionCursor = len(d.ask.Options)
	lines, rowMap := m.openDecisionBlockWithMap(m.styles, r, 80, 20, false)
	if len(lines) == 0 {
		t.Fatal("expected rendered decision card")
	}
	foundHighlight := false
	for i, l := range lines {
		plain := ansi.Strip(l)
		if strings.Contains(plain, "Or type your own answer below") && strings.Contains(plain, "▸") {
			foundHighlight = true
			if i >= len(rowMap) || rowMap[i] != len(d.ask.Options) {
				t.Fatalf("footer rowMap[%d] = %d, want %d", i, rowMap[i], len(d.ask.Options))
			}
		}
	}
	if !foundHighlight {
		t.Fatalf("expected footer row to show ▸ highlight when cursor is on synthetic chat index:\n%s", ansi.Strip(strings.Join(lines, "\n")))
	}
}

func TestEmptyWorkspaceComposerClickFocuses(t *testing.T) {
	m := NewShell(theme.GummiDark(), "v0-test")
	m.width, m.height = 120, 34
	m.layout = m.computeLayout()
	m.OpenNewSession()
	m.threadInput.Blur()
	if m.threadInput.Focused() {
		t.Fatal("expected composer blurred before click")
	}
	_ = m.View()

	var compRect hitRegion
	found := false
	for _, hr := range m.hits.regions {
		if hr.kind == hitComposer {
			compRect = hr
			found = true
			break
		}
	}
	if !found {
		t.Fatal("expected hitComposer region on empty draft canvas")
	}
	click := tea.MouseClickMsg{
		X:      compRect.rect.Min.X + 2,
		Y:      compRect.rect.Min.Y + 1,
		Button: tea.MouseLeft,
	}
	_, _ = m.Update(click)
	if !m.threadInput.Focused() {
		t.Fatal("clicking composer on empty workspace should focus threadInput")
	}
}

func TestStaleSessionEventsDoNotMarkSkippedSessionRead(t *testing.T) {
	m := buildPerfShell(3, 1, false, false)
	m.remote = nil
	m.lastSeen = map[domain.SessionID]int64{}
	m.sel = 1 // viewing FF-002

	// Late reply arrives for FF-001 which the user already moved off.
	staleEvs := []state.SessionEvent{{Seq: 42, Session: "FF-001", Kind: state.EventMessage}}
	_, _ = m.Update(sessionEventsMsg{id: "FF-001", events: staleEvs})

	if _, ok := m.sessionEvents["FF-001"]; ok {
		t.Fatal("stale sessionEventsMsg should not populate cache for non-selected session")
	}
	if got := m.lastSeen["FF-001"]; got != 0 {
		t.Fatalf("stale sessionEventsMsg marked skipped session read at seq %d, want 0", got)
	}
}

func TestNoOpMouseMotionReusesCachedView(t *testing.T) {
	m := buildPerfShell(5, 2, false, false)
	m.spinning = true // already in steady-state animation
	first := m.View()
	_, _ = m.Update(tea.MouseMotionMsg{X: 10, Y: 10})
	if !m.viewReusable {
		t.Fatal("expected MouseMotionMsg without overlay to mark viewReusable")
	}
	second := m.View()
	if m.viewReusable {
		t.Fatal("viewReusable should clear after View consumes it")
	}
	if second.Content != first.Content {
		t.Fatal("expected cached view content to match previous render")
	}
}

func TestThreadCacheReflectsStreamingAndOutputsToggle(t *testing.T) {
	m := buildPerfShell(2, 2, false, false)
	out1 := ansi.Strip(m.threadView(100, 35))
	if !strings.Contains(out1, "2 tool calls") {
		t.Fatalf("expected collapsed activity summary in initial render:\n%s", out1)
	}
	collapsedLen := m.threadBodyLen

	// Simulate streaming token append on the last message.
	id := m.rows[0].F.ID
	snap := m.remote.snaps[id]
	snap.Transcript = append(snap.Transcript, engine.Message{
		Author:    engine.AuthorAssistant,
		Content:   "Streaming delta token ALPHA",
		Streaming: true,
	})
	m.remote.snaps[id] = snap

	out2 := ansi.Strip(m.threadView(100, 35))
	if !strings.Contains(out2, "Streaming delta token ALPHA") {
		t.Fatalf("cache failed to reflect appended streaming message:\n%s", out2)
	}

	snap.Transcript[len(snap.Transcript)-1].Content += " BETA"
	m.remote.snaps[id] = snap
	out3 := ansi.Strip(m.threadView(100, 35))
	if !strings.Contains(out3, "Streaming delta token ALPHA BETA") {
		t.Fatalf("cache failed to reflect in-place streaming append:\n%s", out3)
	}

	m.threadOutputs = true
	_ = m.threadView(100, 35)
	if m.threadBodyLen <= collapsedLen+20 {
		t.Fatalf("expected expanded threadBodyLen (%d) to grow significantly over collapsed (%d)", m.threadBodyLen, collapsedLen)
	}
}

func TestRemoteRetiredSessionRendersThreadHistory(t *testing.T) {
	m := NewShell(theme.GummiDark(), "v0-test")
	m.width, m.height = 120, 34
	m.layout = m.computeLayout()
	m.sessionOpen = true
	m.remote = &remoteState{
		rows:        map[domain.SessionID]webapi.Row{},
		sessions:    map[domain.SessionID]webapi.Session{},
		snaps:       map[domain.SessionID]engine.Snapshot{},
		threads:     map[domain.SessionID][]webapi.Item{},
		sessApplied: map[domain.SessionID]uint64{},
	}
	id := domain.SessionID("FD-007")
	m.rows = []sessionRow{{
		F: domain.Session{ID: id, Num: 7, Kind: domain.KindFeature, Title: "Legacy feature", Stage: domain.StageDone},
	}}
	m.remote.threads[id] = []webapi.Item{
		{Seq: 1, Key: "ev:1", T: webapi.ItemMessage, Author: "agent", Text: "Retired history message rendered in remote TUI."},
	}
	out := ansi.Strip(m.threadView(90, 28))
	if !strings.Contains(out, "Retired history message rendered in remote TUI.") {
		t.Fatalf("expected retired session remote history to render, got:\n%s", out)
	}
}

func TestRailKeepInViewScrollingIsStable(t *testing.T) {
	m := buildPerfShell(30, 1, false, false)
	m.sel = 0
	_ = m.railView(railWidth, 16)
	if m.railScroll != 0 {
		t.Fatalf("initial railScroll = %d, want 0", m.railScroll)
	}
	// Moving to row 1 (still inside visible window) must not jump railScroll.
	m.sel = 1
	_ = m.railView(railWidth, 16)
	if m.railScroll != 0 {
		t.Fatalf("railScroll jumped to %d when selection remained visible, want 0", m.railScroll)
	}
}

func BenchmarkShellView_40Sessions_20Turns(b *testing.B) {
	m := buildPerfShell(40, 20, false, false)
	_ = m.View() // warm cache
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = m.View()
	}
}

func BenchmarkShellView_WithDecision(b *testing.B) {
	m := buildPerfShell(40, 20, true, false)
	_ = m.View()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = m.View()
	}
}

func BenchmarkShellView_ExpandedOutputs(b *testing.B) {
	m := buildPerfShell(40, 20, false, true)
	_ = m.View()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = m.View()
	}
}

func BenchmarkScrollWheelTick(b *testing.B) {
	m := buildPerfShell(40, 20, false, false)
	_ = m.View()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		m.threadScroll = 0
		m.scrollThreadBy(3)
	}
}

func BenchmarkKeyPress_WithDecision(b *testing.B) {
	m := buildPerfShell(40, 20, true, false)
	_ = m.View()
	key := tea.KeyPressMsg{Code: tea.KeyDown}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = m.Update(key)
		_ = m.View()
	}
}

func BenchmarkSQLite_LoadRows_And_TodayWeek(b *testing.B) {
	dir := b.TempDir()
	ws, err := state.Init(dir)
	if err != nil {
		b.Fatal(err)
	}
	st, err := state.OpenStore(ws.DBFile())
	if err != nil {
		b.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	now := time.Now()
	for i := 1; i <= 50; i++ {
		id := domain.SessionID(fmt.Sprintf("FF-%03d", i))
		stage := domain.StageOpen
		if i > 15 {
			stage = domain.StageDone
		}
		f := domain.Session{
			ID:        id,
			Num:       i,
			Kind:      domain.KindFreeform,
			Title:     fmt.Sprintf("Session %d", i),
			Slug:      fmt.Sprintf("session-%d", i),
			Stage:     stage,
			Budget:    domain.Budget{Envelope: 2000},
			Spend:     domain.Spend{Credits: float64(i * 10)},
			CreatedAt: now.Add(-time.Duration(i) * time.Hour),
			UpdatedAt: now.Add(-time.Duration(i) * time.Minute),
		}
		if err := st.CreateSession(ctx, &f); err != nil {
			b.Fatal(err)
		}
		for e := 0; e < 20; e++ {
			_ = st.AppendEvent(ctx, state.SessionEvent{
				Session: id,
				Stage:   stage,
				Kind:    state.EventMessage,
				Payload: `{"author":"assistant","content":"hello world"}`,
				At:      now.Add(-time.Duration(e) * time.Minute),
			})
		}
		_ = st.RecordStageSpend(ctx, id, state.SpendSample{
			Stage:        stage,
			Model:        "claude-sonnet-4",
			Credits:      float64(i * 10),
			InputTokens:  10000,
			OutputTokens: 2000,
		})
	}

	m := NewShell(theme.GummiDark(), "v0-bench")
	m.Attach(st, ws)

	b.Run("loadRows_50sessions", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			msg := m.loadRows().(rowsMsg)
			if msg.err != nil {
				b.Fatal(msg.err)
			}
		}
	})

	msg := m.loadRows().(rowsMsg)
	b.Run("buildTodayAndWeek_50sessions", func(b *testing.B) {
		midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
		for i := 0; i < b.N; i++ {
			if _, _, err := buildTodayAndWeekCredits(ctx, st, msg.rows, msg.children, midnight, now); err != nil {
				b.Fatal(err)
			}
		}
	})
}
