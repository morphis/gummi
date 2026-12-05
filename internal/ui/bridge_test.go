package ui

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/state"
	"github.com/morphis/gummi/internal/ui/theme"
	"github.com/morphis/gummi/internal/webapi"
)

// changeLog collects what a Shell reports through its change hook.
type changeLog struct {
	mu  sync.Mutex
	all []webapi.Change
	ch  chan struct{}
}

func newChangeLog() *changeLog { return &changeLog{ch: make(chan struct{}, 1)} }

func (l *changeLog) add(c webapi.Change) {
	l.mu.Lock()
	l.all = append(l.all, c)
	l.mu.Unlock()
	select {
	case l.ch <- struct{}{}:
	default:
	}
}

// waitFor blocks until a change matching want has been reported.
func (l *changeLog) waitFor(t *testing.T, what string, want func(webapi.Change) bool) {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		l.mu.Lock()
		for _, c := range l.all {
			if want(c) {
				l.mu.Unlock()
				return
			}
		}
		l.mu.Unlock()
		select {
		case <-l.ch:
		case <-deadline:
			t.Fatalf("no %s change reported; saw %+v", what, l.all)
		}
	}
}

// headlessBoard builds an attached Shell with a fake-agent engine and one
// session at plan, and runs it under a Bridge. out receives anything the
// program writes to its output.
func headlessWorkspace(t *testing.T, ag agent.Agent) (*Bridge, *changeLog, *engine.Engine, domain.Session, *bytes.Buffer) {
	t.Helper()
	return headlessWorkspaceFor(t, ag, domain.Session{ID: "FD-001", Num: 1, Title: "Dark mode", Slug: "dark-mode", Stage: domain.StagePlan})
}

// headlessBoardFor is headlessBoard with the one session given.
func headlessWorkspaceFor(t *testing.T, ag agent.Agent, f domain.Session) (*Bridge, *changeLog, *engine.Engine, domain.Session, *bytes.Buffer) {
	t.Helper()
	b, log, eng, out := headlessWorkspaceWith(t, ag, []domain.Session{f}, nil)
	return b, log, eng, f, out
}

// headlessBoardWith is headlessBoard with the sessions given, and the
// engine's config tuned by tune (nil leaves it).
func headlessWorkspaceWith(t *testing.T, ag agent.Agent, feats []domain.Session, tune func(*engine.Config)) (*Bridge, *changeLog, *engine.Engine, *bytes.Buffer) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ws, err := state.Init(root)
	if err != nil {
		t.Fatal(err)
	}
	store, err := state.OpenStore(ws.DBFile())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	cfg := engine.Config{Agents: singleAgent(ag), Store: store, Workspace: ws, Model: "fake-model", Persist: true}
	if tune != nil {
		tune(&cfg)
	}
	eng := engine.New(cfg)
	t.Cleanup(func() { eng.Close() })

	for i := range feats {
		if err := store.CreateSession(context.Background(), &feats[i]); err != nil {
			t.Fatal(err)
		}
	}

	m := NewShell(theme.GummiDark(), "v0-test")
	m.Attach(store, ws)
	m.AttachEngine(eng)
	m.SetCopilotHint(false)
	m.SetMotion(false)
	log := newChangeLog()
	m.SetChangeHook(log.add)

	var out bytes.Buffer
	b := NewHeadless(m, tea.WithOutput(&out))
	go func() { _ = b.Run() }()
	t.Cleanup(b.Stop)
	return b, log, eng, &out
}

// waitBoard polls the workspace through the bridge until ok accepts it.
func waitWorkspace(t *testing.T, b *Bridge, ok func(webapi.Workspace) bool) webapi.Workspace {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var workspace webapi.Workspace
		if err := b.Do(context.Background(), func(m *Shell) tea.Cmd { workspace = m.WebWorkspace(); return nil }); err != nil {
			t.Fatal(err)
		}
		if ok(workspace) {
			return workspace
		}
		if time.Now().After(deadline) {
			t.Fatalf("workspace never settled: %+v", workspace)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A Shell under the bridge runs its Init — the row load and the engine
// listener — and reports what an engine event changed, all without
// writing a byte of output.
func TestHeadlessShellReactsToEngineEvents(t *testing.T) {
	sess := domain.Session{
		ID: "FF-001", Num: 1, Kind: domain.KindFreeform, Title: "Dark mode", Slug: "dark-mode",
		Stage: domain.StageOpen,
	}
	b, log, eng, f, out := headlessWorkspaceFor(t, agent.NewFake("on it"), sess)

	// Init's row load landed: a workspace change was reported, and the row is
	// readable through the bridge.
	log.waitFor(t, "workspace", func(c webapi.Change) bool { return c.Kind == webapi.ChangeWorkspace })
	workspace := waitWorkspace(t, b, func(bd webapi.Workspace) bool { return len(bd.Rows) == 1 })
	if workspace.Rows[0].ID != "FF-001" || workspace.Rows[0].Status != webapi.StatusIdle {
		t.Fatalf("workspace rows = %+v, want FF-001 idle", workspace.Rows)
	}

	// The engine listener is live: a turn on the session reaches the hook.
	ctx := context.Background()
	ff, err := eng.OpenFreeform(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	if err := ff.Send(ctx, "hello"); err != nil {
		t.Fatal(err)
	}
	log.waitFor(t, "session", func(c webapi.Change) bool { return c.Kind == webapi.ChangeSession && c.ID == "FF-001" })
	log.waitFor(t, "live", func(c webapi.Change) bool { return c.Kind == webapi.ChangeLive && c.ID == "FF-001" })

	var session webapi.Session
	var ok bool
	if err := b.Do(ctx, func(m *Shell) tea.Cmd { session, ok = m.WebSession("FF-001"); return nil }); err != nil {
		t.Fatal(err)
	}
	if !ok || session.Title != "Dark mode" {
		t.Errorf("session = %+v (ok %v), want the head of FF-001", session, ok)
	}
	b.Stop()
	if out.Len() != 0 {
		t.Errorf("a headless workspace wrote %d bytes of output: %q", out.Len(), out.String())
	}
}

// Do runs inside Update, one call at a time, and returns only after its
// function ran.
func TestBridgeDoSerializesWithUpdate(t *testing.T) {
	b, _, _, _, _ := headlessWorkspace(t, agent.NewFake("ok"))
	ctx := context.Background()

	counter := 0 // deliberately unsynchronized: only the loop may touch it
	var wg sync.WaitGroup
	for range 200 {
		wg.Go(func() {
			if err := b.Do(ctx, func(*Shell) tea.Cmd { counter++; return nil }); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	var seen int
	if err := b.Do(ctx, func(*Shell) tea.Cmd { seen = counter; return nil }); err != nil {
		t.Fatal(err)
	}
	if seen != 200 {
		t.Errorf("counter = %d after 200 Do calls, want 200", seen)
	}

	// A command returned from Do is dispatched like Update's own: its
	// message comes back through Update.
	if err := b.Do(ctx, func(*Shell) tea.Cmd {
		return func() tea.Msg { return noticeMsg{text: "from a web intent"} }
	}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		var notice string
		_ = b.Do(ctx, func(m *Shell) tea.Cmd { notice = m.notice.text; return nil })
		if notice == "from a web intent" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the returned command's message never reached Update (notice %q)", notice)
		}
		time.Sleep(10 * time.Millisecond)
	}

	// A panic in fn is an error for the caller, not a dead workspace.
	if err := b.Do(ctx, func(*Shell) tea.Cmd { panic("boom") }); err == nil {
		t.Error("a panicking Do reported no error")
	}
	if err := b.Do(ctx, func(*Shell) tea.Cmd { return nil }); err != nil {
		t.Errorf("the workspace did not survive a panicking Do: %v", err)
	}

	// A caller that has given up before the loop took the call gets its
	// context's error, and then the call never runs.
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	ran := false
	err := b.Do(cancelled, func(*Shell) tea.Cmd { ran = true; return nil })
	var after bool
	_ = b.Do(ctx, func(*Shell) tea.Cmd { after = ran; return nil })
	switch {
	case errors.Is(err, context.Canceled) && after:
		t.Error("a Do that reported cancellation ran anyway")
	case err == nil && !after:
		t.Error("a Do that reported success never ran")
	case err != nil && !errors.Is(err, context.Canceled):
		t.Errorf("Do on a cancelled context = %v", err)
	}

	b.Stop()
	if err := b.Do(ctx, func(*Shell) tea.Cmd { return nil }); !errors.Is(err, ErrBridgeStopped) {
		t.Errorf("Do after Stop = %v, want ErrBridgeStopped", err)
	}
}

// A needs-you item reaches the hook when it is raised and cleared, from
// whichever goroutine raised it, and the workspace row groups under needs.
func TestInboxChangesReachTheHookAndTheRow(t *testing.T) {
	m := NewShell(theme.GummiDark(), "v0-test")
	m.rows = []sessionRow{
		{F: domain.Session{ID: "FF-001", Kind: domain.KindFreeform, Title: "a", Stage: domain.StageOpen}},
		{F: domain.Session{ID: "FD-002", Title: "b", Stage: domain.StageVerify}},
		{F: domain.Session{ID: "FF-003", Kind: domain.KindFreeform, Title: "c", Stage: domain.StageDone}},
	}
	log := newChangeLog()
	m.SetChangeHook(log.add)

	m.inbox.add("FF-001", attnQuestion, "Persist where?")
	log.waitFor(t, "session", func(c webapi.Change) bool { return c.Kind == webapi.ChangeSession && c.ID == "FF-001" })

	b := m.WebWorkspace()
	if b.Counts.Needs != 1 || b.Rows[0].Status != webapi.StatusNeeds ||
		b.Rows[0].Needs == nil || b.Rows[0].Needs.Question != "Persist where?" || b.Rows[0].Needs.Color != "info" {
		t.Errorf("row = %+v needs %+v, want an open question", b.Rows[0], b.Rows[0].Needs)
	}
	if b.Rows[1].Status != webapi.StatusRetired || b.Rows[2].Status != webapi.StatusDone {
		t.Errorf("statuses = %s, %s; want retired, done", b.Rows[1].Status, b.Rows[2].Status)
	}

	n := len(log.all)
	m.inbox.remove("FF-001")
	if len(log.all) == n {
		t.Error("clearing a needs-you item reported nothing")
	}
	if got := m.WebWorkspace().Rows[0].Status; got != webapi.StatusIdle {
		t.Errorf("status after clearing = %s, want idle", got)
	}
}

// Messages that change nothing a page shows report nothing: a hook fired
// on every tick would have each open page refetching the workspace.
func TestQuietMessagesReportNoChange(t *testing.T) {
	m := NewShell(theme.GummiDark(), "v0-test")
	log := newChangeLog()
	m.SetChangeHook(log.add)
	for _, msg := range []tea.Msg{spinnerTickMsg{}, tea.WindowSizeMsg{Width: 80, Height: 24}, storeMsg{}} {
		m.Update(msg)
	}
	m.Update(noticeMsg{text: "hello", id: "FD-9"})
	if len(log.all) != 1 || log.all[0].Kind != webapi.ChangeToast || log.all[0].Text != "hello" || log.all[0].ID != "FD-9" {
		t.Errorf("changes = %+v, want exactly the toast", log.all)
	}
}
