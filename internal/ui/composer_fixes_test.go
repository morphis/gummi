package ui

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/ui/theme"
	"github.com/morphis/gummi/internal/webapi"
	"github.com/morphis/gummi/internal/webclient"
)

func composerTestShell() *Shell {
	return NewShell(theme.GummiDark(), "v0-test")
}

func TestDraftSlashCompletionsAndBuiltins(t *testing.T) {
	items := draftSlashCompletions("")
	seen := map[string]bool{}
	for _, it := range items {
		seen[strings.TrimSpace(it.Text)] = true
	}
	for _, want := range []string{"/swarm", "/teamwork", "/mouse"} {
		if !seen[want] {
			t.Errorf("draftSlashCompletions missing %s (got %v)", want, seen)
		}
	}

	for _, prompt := range []string{"/swarm build it", "/teamwork ship it", "/compact"} {
		m := composerTestShell()
		m.OpenNewSession()
		m.threadInput.SetValue(prompt)
		m.draftText = prompt
		_, handled := m.runDraftSlashBuiltin(prompt)
		if !handled {
			t.Fatalf("runDraftSlashBuiltin(%q) returned handled=false", prompt)
		}
		if m.Overlay.HasDialogs() {
			t.Fatalf("runDraftSlashBuiltin(%q) opened palette/dialog instead of submitting draft", prompt)
		}
	}
}

func TestIsProjectCommandLocalUnopenedAndRemote(t *testing.T) {
	dir := t.TempDir()
	cmdDir := filepath.Join(dir, ".claude", "commands")
	if err := os.MkdirAll(cmdDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cmdDir, "deploy.md"), []byte("Deploy it"), 0o644); err != nil {
		t.Fatal(err)
	}

	m, _ := newWorkspace(t)
	m.ws.Root = dir
	m.AttachEngine(engine.New(engine.Config{Store: m.store, Workspace: m.ws}))
	// Ensure cache is refreshed for this temp dir.
	projectCommandsCacheMu.Lock()
	delete(projectCommandsCache, dir)
	projectCommandsCacheMu.Unlock()

	r := sessionRow{F: domain.Session{ID: "FF-1", Kind: domain.KindFreeform}}
	if !m.isProjectCommand(r, "/deploy staging") {
		t.Error("expected unopened local project command /deploy to be recognized")
	}

	// Remote mode recognizes loaded completion commands even across resetCompletions()
	// when pressing Enter end-to-end.
	mr, host := attachedToFakeHost(t)
	mr.ws.Root = ""
	mr.sessionOpen = true
	rr := mr.rows[mr.sel]
	mr.threadInput.Focus()
	mr.threadInput.SetValue("/remote-cmd arg")
	mr.comp.session = rr.F.ID
	mr.comp.query = "/remote-cmd arg"
	mr.applyCompletionMsg(composerCompleteMsg{
		seq:     mr.comp.seq,
		session: rr.F.ID,
		query:   "/remote-cmd arg",
		items:   []webapi.Completion{{Text: "/remote-cmd ", Detail: "remote command", Group: "project"}},
	})
	if !mr.isProjectCommand(rr, "/remote-cmd arg") {
		t.Error("expected remote loaded completion /remote-cmd to be recognized")
	}
	cmd := mr.handleThreadInputKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	if mr.Overlay.HasDialogs() {
		t.Fatal("pressing Enter on remote project command opened palette instead of sending turn")
	}
	if cmd == nil {
		t.Fatal("expected send cmd for remote project command on Enter")
	}
	cmd()
	host.mu.Lock()
	defer host.mu.Unlock()
	if len(host.sends) != 1 || host.sends[0].Text != "/remote-cmd arg" {
		t.Fatalf("expected /remote-cmd arg to be sent, got %+v", host.sends)
	}
}

func TestRemoteSessionSlashModelOpensModelPicker(t *testing.T) {
	mr, host := attachedToFakeHost(t)
	mr.sessionOpen = true
	rr := mr.rows[mr.sel]
	mr.threadInput.Focus()
	mr.threadInput.SetValue("/model")
	mr.comp.session = rr.F.ID
	mr.comp.query = "/model"
	// Server completion includes session UI commands (Group: "session").
	// These must NOT be cached as project commands.
	mr.applyCompletionMsg(composerCompleteMsg{
		seq:     mr.comp.seq,
		session: rr.F.ID,
		query:   "/model",
		items: []webapi.Completion{
			{Text: "/model", Detail: "switch the agent and model", Group: "session"},
			{Text: "/budget", Detail: "raise or set budget", Group: "session"},
		},
	})
	if mr.isProjectCommand(rr, "/model") {
		t.Fatal("session UI verb /model must not be classified as a project command")
	}
	if mr.isProjectCommand(rr, "/budget") {
		t.Fatal("session UI verb /budget must not be classified as a project command")
	}
	mr.handleThreadInputKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	if _, ok := mr.Overlay.Top().(*modelPickerDialog); !ok {
		t.Fatalf("expected *modelPickerDialog on Enter for /model, got %T", mr.Overlay.Top())
	}
	host.mu.Lock()
	defer host.mu.Unlock()
	if len(host.sends) != 0 {
		t.Fatalf("/model must not send a chat turn, got sends=%+v", host.sends)
	}
}

func TestExtractInlineImagePathsPreservesNewlinesAndIndent(t *testing.T) {
	dir := t.TempDir()
	shot := writePNG(t, dir, "shot.png")
	input := "line one @" + shot + "\n  indented line\n\t\ttabbed\nlast line"
	cleaned, paths := extractInlineImagePaths(input, dir)
	if len(paths) != 1 || paths[0] != shot {
		t.Fatalf("paths = %v, want [%s]", paths, shot)
	}
	want := "line one\n  indented line\n\t\ttabbed\nlast line"
	if cleaned != want {
		t.Fatalf("cleaned = %q, want %q", cleaned, want)
	}
}

func TestRemoteInlineImageUploadIsAsync(t *testing.T) {
	dir := t.TempDir()
	shot := writePNG(t, dir, "shot.png")

	var mu sync.Mutex
	uploadCalled := false
	uploadDone := make(chan struct{})
	var sends []webapi.SendRequest

	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/attachments", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		uploadCalled = true
		mu.Unlock()
		<-uploadDone
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(webapi.AttachmentRef{ID: "att1", Name: "shot.png", MediaType: "image/png", Size: 12})
	})
	mux.HandleFunc("POST /api/sessions/{id}/send", func(w http.ResponseWriter, r *http.Request) {
		var req webapi.SendRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		sends = append(sends, req)
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(webapi.SendResponse{})
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()
	c, err := webclient.New(webclient.Config{Addr: strings.TrimPrefix(ts.URL, "http://"), HTTPClient: ts.Client(), StreamClient: ts.Client()})
	if err != nil {
		t.Fatal(err)
	}

	m := buildPerfShell(2, 2, false, false)
	m.remote.client = c
	m.remote.ctx = context.Background()
	m.ws.Root = dir
	m.sessionOpen = true
	m.threadInput.Focus()
	m.threadInput.SetValue("check @" + shot)
	m.threadInput.CursorEnd()

	done := make(chan tea.Cmd, 1)
	go func() {
		done <- m.handleThreadInputKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	}()
	select {
	case cmd := <-done:
		if cmd == nil {
			t.Fatal("expected async cmd for remote inline image upload")
		}
		mu.Lock()
		called := uploadCalled
		mu.Unlock()
		if called {
			t.Fatal("upload ran synchronously inside handleThreadInputKey")
		}
		close(uploadDone)
		msg := cmd()
		if tsm, ok := msg.(turnSentMsg); !ok || tsm.err != nil {
			t.Fatalf("unexpected cmd result: %#v", msg)
		}
		mu.Lock()
		defer mu.Unlock()
		if len(sends) != 1 || sends[0].Text != "check" || len(sends[0].Attachments) != 1 || sends[0].Attachments[0] != "att1" {
			t.Fatalf("unexpected sends: %+v", sends)
		}
	case <-time.After(2 * time.Second):
		close(uploadDone)
		t.Fatal("handleThreadInputKey blocked on remote upload")
	}
}

func TestOpenDecisionDoesNotStripImageMentionIntoAnswer(t *testing.T) {
	dir := t.TempDir()
	shot := writePNG(t, dir, "shot.png")
	m, host := attachedToFakeHost(t)
	m.ws.Root = dir
	m.sessionOpen = true
	m.width = 100
	m.height = 40
	r := m.rows[m.sel]
	m.remote.sessions[r.F.ID] = webapi.Session{
		Row: webapi.Row{
			ID:    string(r.F.ID),
			Kind:  string(r.F.Kind),
			Title: r.F.Title,
		},
		Decision: &webapi.Decision{
			Ref:      "ask-1",
			Kind:     webapi.DecisionAsk,
			Question: "Continue?",
			Options:  []webapi.Option{{ID: "yes", Label: "Yes"}},
		},
	}
	m.threadInput.Focus()
	m.threadInput.SetValue("@" + shot)
	m.threadInput.CursorEnd()

	_ = m.handleThreadInputKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	if len(m.threadAttachments[r.F.ID]) != 0 {
		t.Fatalf("expected no images attached on open decision, got %+v", m.threadAttachments[r.F.ID])
	}
	host.mu.Lock()
	defer host.mu.Unlock()
	if len(host.uploads) != 0 {
		t.Fatalf("expected no uploads on open decision, got %v", host.uploads)
	}
}

func TestCursorAwareMentionWordAtAndTryAttach(t *testing.T) {
	word, start, end, ok := mentionWordAt("first @foo second @bar", 8)
	if !ok || word != "foo" || start != 6 || end != 10 {
		t.Fatalf("mentionWordAt = (%q, %d, %d, %v), want (\"foo\", 6, 10, true)", word, start, end, ok)
	}

	dir := t.TempDir()
	shot := writePNG(t, dir, "shot.png")
	m := composerTestShell()
	m.ws.Root = dir
	m.sessionOpen = true
	r := sessionRow{F: domain.Session{ID: "FF-1", Kind: domain.KindFreeform}}
	m.rows = []sessionRow{r}
	m.sel = 0
	m.threadInput.Focus()
	text := "see @" + shot + " tail"
	m.threadInput.SetValue(text)
	// Place cursor right after "@<shot>".
	m.setComposerCursorOffset(text, len("see @"+shot))

	cmd, attached := m.tryAttachTrailingMention(r.F.ID)
	if !attached || cmd == nil {
		t.Fatalf("expected cursor mention to attach, got (%v, %v)", cmd != nil, attached)
	}
	if got := m.threadInput.Value(); got != "see tail" {
		t.Fatalf("composer value = %q, want %q", got, "see tail")
	}
}

func TestStaleCompletionsClearedOnNewlineAndHistory(t *testing.T) {
	m := composerTestShell()
	m.OpenNewSession()
	m.threadInput.SetValue("/sw")
	m.threadInput.CursorEnd()
	_ = m.refreshCompletions(nil)
	if !m.completionsVisible() {
		t.Fatal("expected completions visible for /sw")
	}
	_ = m.handleDraftKey(tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModAlt})
	if m.completionsVisible() {
		t.Fatal("expected completions cleared after alt+enter newline in draft")
	}
}

func TestPasteDuringHistorySearchRoutesToQuery(t *testing.T) {
	m := composerTestShell()
	m.sessionOpen = true
	m.rows = []sessionRow{{F: domain.Session{ID: "FF-1", Kind: domain.KindFreeform}}}
	m.sel = 0
	m.threadInput.Focus()
	m.threadInput.SetValue("existing draft")
	m.histSearch = historySearch{
		active:  true,
		session: "FF-1",
		entries: []string{"deploy prod", "fix bug"},
		saved:   "existing draft",
	}

	_ = m.handleThreadPaste(tea.PasteMsg{Content: "deploy\nprod"})
	if m.histSearch.query != "deploy prod" {
		t.Fatalf("histSearch.query = %q, want %q", m.histSearch.query, "deploy prod")
	}
	if m.threadInput.Value() != "existing draft" {
		t.Fatalf("threadInput mutated during histSearch: %q", m.threadInput.Value())
	}
}

func TestEmptyWorkspaceDraftEscKeepsFocus(t *testing.T) {
	m := composerTestShell()
	m.rows = nil
	m.OpenNewSession()
	if !m.threadInput.Focused() {
		t.Fatal("expected threadInput focused after OpenNewSession")
	}
	_ = m.handleDraftKey(tea.KeyPressMsg{Code: tea.KeyEscape})
	if !m.threadInput.Focused() {
		t.Fatal("esc in empty workspace blurred threadInput")
	}
}

func TestResolveComposerEditorQuotedArgs(t *testing.T) {
	argv, err := splitCommandArgs(`"/path with spaces/my editor" --wait 'arg two'`)
	if err != nil {
		t.Fatalf("splitCommandArgs error: %v", err)
	}
	if len(argv) != 3 || argv[0] != "/path with spaces/my editor" || argv[1] != "--wait" || argv[2] != "arg two" {
		t.Fatalf("argv = %#v", argv)
	}
	if _, err := splitCommandArgs(`"unterminated`); err == nil {
		t.Fatal("expected error for unterminated quote")
	}
}

func TestTitleWordRuneSafe(t *testing.T) {
	if got := titleWord("école"); got != "École" {
		t.Fatalf("titleWord(école) = %q, want École", got)
	}
	if got := titleWord(""); got != "" {
		t.Fatalf("titleWord(\"\") = %q, want \"\"", got)
	}
}

func TestDialogDescSizeNarrowClamp(t *testing.T) {
	w, h := dialogDescSize(30, 10, 8)
	if w > 30-dialogFrameChromeW || w < 1 {
		t.Fatalf("width %d does not fit narrow terminal w=30", w)
	}
	if h > 10-dialogFrameChromeH-8-dialogStatusBarMargin && h != 1 {
		t.Fatalf("height %d does not fit short terminal h=10", h)
	}
}

func TestSessionFormStylesAndSubscription(t *testing.T) {
	f := newSessionForm(10, nil)
	s := theme.New(theme.GummiDark())
	out := f.View(s, 80, 24)
	if out == "" {
		t.Fatal("empty sessionForm view")
	}
	_, cmd := f.HandleKey(tea.KeyPressMsg{Code: 'a', Text: "a"})
	if cmd != nil && !isSubscription(cmd) {
		t.Fatal("expected HandleKey cmd to be wrapped in subscription")
	}
}

func TestSessionActionsDialogClickRunsAction(t *testing.T) {
	var ran string
	list := &sessionActionList{
		actions: []sessionAction{
			{id: "first", label: "First action", key: "1"},
			{id: "second", label: "Second action", key: "2"},
		},
	}
	d := newSessionActionsDialog("FF-1", list, func(int, bool) {}, func(a sessionAction) tea.Cmd {
		ran = a.id
		return nil
	})
	s := theme.New(theme.GummiDark())
	_ = d.View(s, 80, 24)
	// Click row index 0 (first action) at localY == rowOffset.
	done, _ := d.HandleMouse(tea.MouseClickMsg{Button: tea.MouseLeft}, 10, d.rowOffset)
	if !done || ran != "first" {
		t.Fatalf("click first row = (done=%v, ran=%q), want (true, \"first\")", done, ran)
	}
}
