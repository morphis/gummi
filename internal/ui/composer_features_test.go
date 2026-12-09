package ui

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/attachment"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/state"
	"github.com/morphis/gummi/internal/ui/theme"
)

func waitTurnSettled(t *testing.T, ff *engine.FreeformSession, wantSubstring string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for ff.Busy() || !strings.Contains(lastContent(ff.Snapshot().Transcript), wantSubstring) {
		if time.Now().After(deadline) {
			t.Fatalf("turn never settled (want %q, last=%q)", wantSubstring, lastContent(ff.Snapshot().Transcript))
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func openFreeformInShell(t *testing.T, m *Shell, r sessionRow) {
	t.Helper()
	m.rows = []sessionRow{r}
	m.sel = 0
	m.sessionOpen = true
	m.railFocused = false
	m.width, m.height = 120, 40
	m.focusThreadInput()
}

func makeTestPNG(t *testing.T, dir, name string) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 255, G: 0, B: 0, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestComposerPromptHistoryNavigationAndRestart(t *testing.T) {
	ag := &agent.Fake{Responder: func(_ agent.SessionOpts, msg string) []agent.Event {
		return []agent.Event{{Kind: agent.EventMessage, Text: "ack:" + msg}, {Kind: agent.EventIdle}}
	}}
	m, eng := agentWorkspaceWith(t, ag, func(c *engine.Config) { c.Persist = true })
	r := freeformRow(11, "history session", true)
	ctx := context.Background()
	if err := m.store.CreateSession(ctx, &r.F); err != nil {
		t.Fatal(err)
	}
	ff, err := eng.OpenFreeform(ctx, r.F)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"first prompt", "second prompt", "third prompt"} {
		if err := ff.Send(ctx, line); err != nil {
			t.Fatal(err)
		}
		waitTurnSettled(t, ff, "ack:"+line)
	}
	openFreeformInShell(t, m, r)

	// ↑ recalls newest first, ↓ steps forward back to empty.
	m.handleThreadInputKey(tea.KeyPressMsg{Code: tea.KeyUp})
	if got := m.threadInput.Value(); got != "third prompt" {
		t.Fatalf("after 1st up: got %q, want %q", got, "third prompt")
	}
	m.handleThreadInputKey(tea.KeyPressMsg{Code: tea.KeyUp})
	if got := m.threadInput.Value(); got != "second prompt" {
		t.Fatalf("after 2nd up: got %q, want %q", got, "second prompt")
	}
	m.handleThreadInputKey(tea.KeyPressMsg{Code: tea.KeyUp})
	if got := m.threadInput.Value(); got != "first prompt" {
		t.Fatalf("after 3rd up: got %q, want %q", got, "first prompt")
	}
	// Clamped at oldest.
	m.handleThreadInputKey(tea.KeyPressMsg{Code: tea.KeyUp})
	if got := m.threadInput.Value(); got != "first prompt" {
		t.Fatalf("after 4th up: got %q, want %q", got, "first prompt")
	}
	m.handleThreadInputKey(tea.KeyPressMsg{Code: tea.KeyDown})
	if got := m.threadInput.Value(); got != "second prompt" {
		t.Fatalf("after 1st down: got %q, want %q", got, "second prompt")
	}
	m.handleThreadInputKey(tea.KeyPressMsg{Code: tea.KeyDown})
	if got := m.threadInput.Value(); got != "third prompt" {
		t.Fatalf("after 2nd down: got %q, want %q", got, "third prompt")
	}
	m.handleThreadInputKey(tea.KeyPressMsg{Code: tea.KeyDown})
	if got := m.threadInput.Value(); got != "" {
		t.Fatalf("after 3rd down: got %q, want empty", got)
	}

	// Edit a recalled line and send it -> sends the edited text.
	m.handleThreadInputKey(tea.KeyPressMsg{Code: tea.KeyUp})
	m.threadInput.SetValue(m.threadInput.Value() + " edited")
	cmd := m.handleThreadInputKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = pump(t, m, cmd)
	waitTurnSettled(t, ff, "ack:third prompt edited")

	// Restart: restore conversation into a fresh Engine + Shell and verify
	// history survives restarts without any extra store table.
	eng2 := engine.New(engine.Config{Agents: singleAgent(ag), Store: m.store, Workspace: m.ws, Model: "fake-model", Persist: true})
	if err := eng2.Restore(ctx); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	m2 := NewShell(theme.GummiDark(), "test")
	m2.Attach(m.store, m.ws)
	m2.AttachEngine(eng2)
	openFreeformInShell(t, m2, r)

	m2.handleThreadInputKey(tea.KeyPressMsg{Code: tea.KeyUp})
	if got := m2.threadInput.Value(); got != "third prompt edited" {
		t.Fatalf("after restart 1st up: got %q, want %q", got, "third prompt edited")
	}
	m2.handleThreadInputKey(tea.KeyPressMsg{Code: tea.KeyUp})
	if got := m2.threadInput.Value(); got != "third prompt" {
		t.Fatalf("after restart 2nd up: got %q, want %q", got, "third prompt")
	}
}

func TestComposerHistoryUpStillDrivesOpenDecision(t *testing.T) {
	m, eng := sessionWorkspace(t, askingFake())
	waitAsk(t, eng)
	r, ok := m.selected()
	if !ok {
		t.Fatal("expected selected session")
	}
	// Render once so visibleDecision sees the decision card.
	_ = m.threadView(120, 40)
	if m.visibleDecision(r) == nil {
		t.Fatal("expected visible open decision")
	}

	// ↓ moves decision cursor from 0 -> 1, composer stays empty.
	m.handleThreadInputKey(tea.KeyPressMsg{Code: tea.KeyDown})
	if m.decisionCursor != 1 {
		t.Fatalf("decisionCursor = %d, want 1", m.decisionCursor)
	}
	if got := m.threadInput.Value(); got != "" {
		t.Fatalf("composer = %q, want empty while navigating decision", got)
	}

	// ↑ moves decision cursor from 1 -> 0, does NOT recall history (even though
	// the session already has its opening user prompt in the transcript).
	m.handleThreadInputKey(tea.KeyPressMsg{Code: tea.KeyUp})
	if m.decisionCursor != 0 {
		t.Fatalf("decisionCursor = %d, want 0", m.decisionCursor)
	}
	if got := m.threadInput.Value(); got != "" {
		t.Fatalf("composer = %q, want empty (decision must win over history)", got)
	}

	// Cleanly answer the pending ask.
	_ = eng.Answer(context.Background(), r.F.ID, "per-device")
}

func TestComposerCtrlRReverseSearch(t *testing.T) {
	ag := &agent.Fake{Responder: func(_ agent.SessionOpts, msg string) []agent.Event {
		return []agent.Event{{Kind: agent.EventMessage, Text: "ok:" + msg}, {Kind: agent.EventIdle}}
	}}
	m, eng := agentWorkspaceWith(t, ag, func(c *engine.Config) { c.Persist = true })
	r := freeformRow(13, "search session", true)
	ctx := context.Background()
	if err := m.store.CreateSession(ctx, &r.F); err != nil {
		t.Fatal(err)
	}
	ff, err := eng.OpenFreeform(ctx, r.F)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"fix auth timeout", "add metrics panel", "fix cache invalidation"} {
		if err := ff.Send(ctx, line); err != nil {
			t.Fatal(err)
		}
		waitTurnSettled(t, ff, "ok:"+line)
	}
	openFreeformInShell(t, m, r)
	m.threadInput.SetValue("in-progress draft")

	// Open ctrl+r reverse search.
	m.handleThreadInputKey(tea.KeyPressMsg{Code: 'r', Mod: tea.ModCtrl})
	if !m.histSearch.active {
		t.Fatal("expected histSearch to be active after ctrl+r")
	}
	// Type "fix" -> newest match is "fix cache invalidation".
	for _, ch := range "fix" {
		m.handleThreadInputKey(tea.KeyPressMsg{Code: ch, Text: string(ch)})
	}
	view := ansi.Strip(m.threadView(120, 40))
	if !strings.Contains(view, "reverse-search") || !strings.Contains(view, "fix cache invalidation") {
		t.Fatalf("expected reverse-search strip with match in view, got:\n%s", view)
	}

	// Press ctrl+r again to cycle to older match ("fix auth timeout").
	m.handleThreadInputKey(tea.KeyPressMsg{Code: 'r', Mod: tea.ModCtrl})
	// Press enter to select into composer without sending.
	m.handleThreadInputKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.histSearch.active {
		t.Fatal("expected histSearch to close after enter")
	}
	if got := m.threadInput.Value(); got != "fix auth timeout" {
		t.Fatalf("composer = %q, want %q", got, "fix auth timeout")
	}

	// Open ctrl+r again and cancel with esc -> restores previous draft.
	m.threadInput.SetValue("keep me")
	m.handleThreadInputKey(tea.KeyPressMsg{Code: 'r', Mod: tea.ModCtrl})
	m.handleThreadInputKey(tea.KeyPressMsg{Code: 'a', Text: "a"})
	m.handleThreadInputKey(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.histSearch.active {
		t.Fatal("expected histSearch to close after esc")
	}
	if got := m.threadInput.Value(); got != "keep me" {
		t.Fatalf("composer = %q after esc, want %q", got, "keep me")
	}
}

func TestComposerExternalEditorRoundTrip(t *testing.T) {
	origExec := execProcess
	execProcess = func(c *exec.Cmd, fn tea.ExecCallback) tea.Cmd {
		return func() tea.Msg {
			return fn(c.Run())
		}
	}
	t.Cleanup(func() { execProcess = origExec })

	// Create a fake $EDITOR script that verifies initial content and writes edited text.
	scriptDir := t.TempDir()
	seenFile := filepath.Join(scriptDir, "seen.txt")
	scriptPath := filepath.Join(scriptDir, "fake-editor.sh")
	script := "#!/bin/sh\ncp \"$1\" \"" + seenFile + "\"\nprintf 'line one\\nline two\\n' > \"$1\"\n"
	if err := os.WriteFile(scriptPath, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VISUAL", "")
	t.Setenv("EDITOR", scriptPath)

	ag := &agent.Fake{}
	m, _ := agentWorkspace(t, ag)
	r := freeformRow(14, "editor session", true)
	openFreeformInShell(t, m, r)
	m.threadInput.SetValue("initial draft")

	// Trigger with ctrl+g.
	cmd := m.handleThreadInputKey(tea.KeyPressMsg{Code: 'g', Mod: tea.ModCtrl})
	if cmd == nil {
		t.Fatal("expected tea.Cmd from ctrl+g")
	}
	m = pump(t, m, cmd)

	seen, err := os.ReadFile(seenFile)
	if err != nil {
		t.Fatalf("fake editor did not run: %v", err)
	}
	if string(seen) != "initial draft" {
		t.Fatalf("editor saw %q, want %q", string(seen), "initial draft")
	}
	if got := m.threadInput.Value(); got != "line one\nline two" {
		t.Fatalf("composer = %q, want %q", got, "line one\nline two")
	}
	// Must NOT have sent the message.
	if len(m.turnSending) != 0 {
		t.Fatalf("editor exit should not send turn, turnSending=%v", m.turnSending)
	}

	// Also verify Zellij F9 fallback works.
	script2 := "#!/bin/sh\nprintf 'edited via f9\\n' > \"$1\"\n"
	if err := os.WriteFile(scriptPath, []byte(script2), 0o700); err != nil {
		t.Fatal(err)
	}
	cmd = m.handleThreadInputKey(tea.KeyPressMsg{Code: tea.KeyF9})
	m = pump(t, m, cmd)
	if got := m.threadInput.Value(); got != "edited via f9" {
		t.Fatalf("composer after f9 = %q, want %q", got, "edited via f9")
	}

	// Non-zero exit leaves composer untouched.
	failScript := "#!/bin/sh\nexit 1\n"
	if err := os.WriteFile(scriptPath, []byte(failScript), 0o700); err != nil {
		t.Fatal(err)
	}
	cmd = m.handleThreadInputKey(tea.KeyPressMsg{Code: 'g', Mod: tea.ModCtrl})
	m = pump(t, m, cmd)
	if got := m.threadInput.Value(); got != "edited via f9" {
		t.Fatalf("composer after failed editor = %q, want preserved", got)
	}
}

func TestComposerImageAttachPasteMentionRemoveAndSend(t *testing.T) {
	var sentImages []agent.Image
	ag := &agent.Fake{
		Caps: agent.Capabilities{Images: true},
		Responder: func(opts agent.SessionOpts, msg string) []agent.Event {
			return []agent.Event{{Kind: agent.EventMessage, Text: "saw " + msg}, {Kind: agent.EventIdle}}
		},
	}
	t.Cleanup(agent.RegisterCapabilities("fake", ag.Caps))
	// Wrap via engine to inspect persisted transcript AttachmentRefs.
	m, eng := agentWorkspaceWith(t, ag, func(c *engine.Config) { c.Persist = true })
	r := freeformRow(15, "image attach session", true)
	ctx := context.Background()
	if err := m.store.CreateSession(ctx, &r.F); err != nil {
		t.Fatal(err)
	}
	ff, err := eng.OpenFreeform(ctx, r.F)
	if err != nil {
		t.Fatal(err)
	}
	openFreeformInShell(t, m, r)
	_ = sentImages

	png1 := makeTestPNG(t, m.ws.Root, "shot.png")
	png2 := makeTestPNG(t, m.ws.Root, "diagram.png")

	// 1. Bracketed paste of an existing .png path becomes an attachment chip.
	cmd := m.handleThreadPaste(tea.PasteMsg{Content: png1})
	m = pump(t, m, cmd)
	if got := m.threadInput.Value(); got != "" {
		t.Fatalf("composer text after image paste = %q, want empty", got)
	}
	if len(m.threadAttachments[r.F.ID]) != 1 || m.threadAttachments[r.F.ID][0].Name != "shot.png" {
		t.Fatalf("attachments = %+v, want [shot.png]", m.threadAttachments[r.F.ID])
	}
	view := ansi.Strip(m.threadView(120, 40))
	if !strings.Contains(view, "[image: shot.png]") {
		t.Fatalf("expected [image: shot.png] chip in view, got:\n%s", view)
	}

	// 2. Backspace on empty composer removes the chip.
	m.handleThreadInputKey(tea.KeyPressMsg{Code: tea.KeyBackspace})
	if len(m.threadAttachments[r.F.ID]) != 0 {
		t.Fatalf("expected backspace on empty composer to remove chip, got %+v", m.threadAttachments[r.F.ID])
	}

	// 3. @path + space attaches relative workspace image as a chip.
	m.threadInput.SetValue("@diagram.png")
	cmd = m.handleThreadInputKey(tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
	m = pump(t, m, cmd)
	if got := m.threadInput.Value(); got != "" {
		t.Fatalf("composer text after @diagram.png space = %q, want empty", got)
	}
	if len(m.threadAttachments[r.F.ID]) != 1 || m.threadAttachments[r.F.ID][0].Name != "diagram.png" {
		t.Fatalf("attachments after @path = %+v, want [diagram.png]", m.threadAttachments[r.F.ID])
	}

	// 4. alt+x removes the chip even when composer has text.
	m.threadInput.SetValue("keep typing")
	m.handleThreadInputKey(tea.KeyPressMsg{Code: 'x', Mod: tea.ModAlt})
	if len(m.threadAttachments[r.F.ID]) != 0 {
		t.Fatalf("expected alt+x to remove chip, got %+v", m.threadAttachments[r.F.ID])
	}
	if got := m.threadInput.Value(); got != "keep typing" {
		t.Fatalf("alt+x altered composer text: %q", got)
	}

	// 5. Paste png1 and send with text -> reaches FreeformSession.SendTurn with AttachmentRef.
	m.threadInput.SetValue("check this bug")
	cmd = m.handleThreadPaste(tea.PasteMsg{Content: png1})
	m = pump(t, m, cmd)
	// Verify stored in internal/attachment.Store under .gummi/attachments.
	attID := m.threadAttachments[r.F.ID][0].ID
	if _, err := eng.Attachments().Path(attID); err != nil {
		t.Fatalf("attachment %s not in engine attachment store: %v", attID, err)
	}
	cmd = m.handleThreadInputKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = pump(t, m, cmd)
	waitTurnSettled(t, ff, "saw check this bug")

	if len(m.threadAttachments[r.F.ID]) != 0 {
		t.Fatalf("expected pending attachments cleared after send, got %+v", m.threadAttachments[r.F.ID])
	}
	var gotRefs []engine.AttachmentRef
	for _, msg := range ff.Snapshot().Transcript {
		if msg.Author == engine.AuthorUser && msg.Content == "check this bug" {
			gotRefs = msg.Images
		}
	}
	if len(gotRefs) != 1 || gotRefs[0].ID != attID || gotRefs[0].Name != "shot.png" {
		t.Fatalf("transcript user images = %+v, want [{ID:%s Name:shot.png}]", gotRefs, attID)
	}

	// 6. Respect existing size limit (attachment.MaxSize).
	bigPath := filepath.Join(m.ws.Root, "huge.png")
	if err := os.WriteFile(bigPath, bytes.Repeat([]byte{0x89}, attachment.MaxSize+1), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd = m.handleThreadPaste(tea.PasteMsg{Content: bigPath})
	m = pump(t, m, cmd)
	if len(m.threadAttachments[r.F.ID]) != 0 {
		t.Fatalf("oversized image should be rejected, got %+v", m.threadAttachments[r.F.ID])
	}
	if !m.notice.isErr || !strings.Contains(m.notice.text, "too large") {
		t.Fatalf("expected size-limit error notice, got %+v", m.notice)
	}

	// 7. Inline @path on direct Enter submit (without pressing space first).
	m.threadInput.SetValue("inspect @diagram.png please")
	cmd = m.handleThreadInputKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	pump(t, m, cmd)
	waitTurnSettled(t, ff, "saw inspect please")
	var gotInline []engine.AttachmentRef
	for _, msg := range ff.Snapshot().Transcript {
		if msg.Author == engine.AuthorUser && msg.Content == "inspect please" {
			gotInline = msg.Images
		}
	}
	if len(gotInline) != 1 || gotInline[0].Name != "diagram.png" {
		t.Fatalf("inline @path images = %+v, want [diagram.png]", gotInline)
	}
	_ = png2
}

func TestComposerBindingsAndZellijHints(t *testing.T) {
	m := NewShell(theme.GummiDark(), "test")
	r := freeformRow(16, "bindings session", true)
	openFreeformInShell(t, m, r)

	hasKey := func(bs []binding, key string) bool {
		for _, b := range bs {
			if b.key == key {
				return true
			}
		}
		return false
	}

	bs := m.threadInputBindings()
	for _, k := range []string{"↑↓", "ctrl+r", "ctrl+g", "alt+x"} {
		if !hasKey(bs, k) {
			t.Errorf("threadInputBindings missing %q: %+v", k, bs)
		}
	}

	m.SetZellij(true)
	bsZ := m.threadInputBindings()
	if !hasKey(bsZ, "f9") {
		t.Errorf("Zellij threadInputBindings missing f9: %+v", bsZ)
	}
	// Ensure non-human actor messages are ignored by history.
	if state.IsPersonActor(state.ActorObjective) {
		t.Fatal("sanity check: ActorObjective should not be a person actor")
	}
}
