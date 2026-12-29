package ui

import (
	"encoding/json"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/state"
	"github.com/morphis/gummi/internal/threadfold"
	"github.com/morphis/gummi/internal/ui/theme"
	"github.com/morphis/gummi/internal/webapi"
)

func TestFencedCodeBlockExpandsTabs(t *testing.T) {
	s := theme.New(theme.GummiDark())
	lines := renderProseWithCode(s, "```go\n\tfmt.Println(\"hi\")\n```", 40)
	if len(lines) != 1 {
		t.Fatalf("got %d lines, want 1: %q", len(lines), lines)
	}
	if strings.Contains(lines[0], "\t") {
		t.Errorf("code block kept raw tab: %q", lines[0])
	}
	if got := ansi.StringWidth(lines[0]); got > 40 {
		t.Errorf("code block overflowed width 40: %d cells (%q)", got, ansi.Strip(lines[0]))
	}
}

func TestThreadScrollClampsWhenBodyShrinks(t *testing.T) {
	m := findWorkspace(t)
	m.threadScroll = 999
	_ = m.threadView(100, 30)
	if m.threadScroll > m.threadScrollMax {
		t.Errorf("threadScroll=%d exceeds threadScrollMax=%d", m.threadScroll, m.threadScrollMax)
	}
}

func TestStartFindBlursComposerClearsCompletionsAndPreservesViewTop(t *testing.T) {
	m := findWorkspace(t)
	m.threadInput.Focus()
	m.comp.items = []webapi.Completion{{Text: "/help"}}
	m.find.query = "needle"
	m.find.viewTop = 7

	m.startFind()
	if m.threadInput.Focused() {
		t.Error("expected threadInput blurred in find mode")
	}
	if len(m.comp.items) != 0 {
		t.Errorf("expected completions cleared, got %d", len(m.comp.items))
	}
	if m.find.viewTop != 7 {
		t.Errorf("viewTop=%d, want 7", m.find.viewTop)
	}
	if !m.find.pick {
		t.Error("expected pick=true when reopening with non-empty query")
	}

	m = press(t, m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.find.mode != findOff {
		t.Fatal("expected find mode closed on esc")
	}
	if !m.threadInput.Focused() {
		t.Error("expected threadInput refocused when exiting find mode")
	}
}

func TestFindUnicodeCaseFoldAndSanitizeAndTruncate(t *testing.T) {
	m := findWorkspace(t)
	m.startFind()
	// Sanitize pasted text containing control/newline chars.
	m.handleFindKey(tea.KeyPressMsg{Text: "ab\nc\td"})
	if strings.ContainsAny(m.find.query, "\n\t\r") {
		t.Errorf("query not sanitized: %q", m.find.query)
	}

	// Long query in findLine keeps counter visible and fits width.
	s := theme.New(theme.GummiDark())
	m.find.query = strings.Repeat("abcdefghij", 10)
	m.find.matches = []findMatch{{row: 0, from: 0, to: 1}}
	line := ansi.Strip(m.findLine(s, 50))
	if !strings.Contains(line, "1/1") {
		t.Errorf("match counter truncated out: %q", line)
	}
	if ansi.StringWidth(line) > 50 {
		t.Errorf("findLine width=%d > 50: %q", ansi.StringWidth(line), line)
	}

	// Length-changing Unicode case fold: "İ" lowercases to "i\u0307".
	m.find = threadFind{mode: findEdit, session: m.selectedID(), query: "hello"}
	body := []bodyRow{{text: "  İstanbul HELLO world"}}
	m.applyFind(s, m.selectedID(), body)
	if len(m.find.matches) != 1 {
		t.Fatalf("matches=%d, want 1", len(m.find.matches))
	}
	mt := m.find.matches[0]
	plain := ansi.Strip(body[0].text)
	got := ansi.Cut(plain, mt.from, mt.to)
	if got != "HELLO" {
		t.Errorf("matched %q (from=%d to=%d), want %q", got, mt.from, mt.to, "HELLO")
	}
}

func TestCopyItemsDistinguishesQuotesAndMarkdownSrcKeyAndSendingStrip(t *testing.T) {
	s := theme.New(theme.GummiDark())
	agentMD := "## Heading\n\n> A quoted note\n\n```go\nreturn 42\n```"
	rendered := renderAgentMessage(s, "Agent", "", agentMD, fixedTime, 80)
	plain := make([]string, len(rendered))
	for i, l := range rendered {
		plain[i] = ansi.Strip(l)
	}
	srcs := []copySrc{{user: false, text: agentMD}}
	items := copyItems(plain, srcs)
	if len(items) != 2 {
		t.Fatalf("items=%d, want 2 (message + 1 code block): %+v", len(items), items)
	}
	if items[0].text != agentMD {
		t.Errorf("agent src mismatch:\ngot:  %q\nwant: %q", items[0].text, agentMD)
	}
	if !items[1].code || items[1].text != "return 42" {
		t.Errorf("code block mismatch: %+v", items[1])
	}

	// Markdown-prefixed srcKey matches rendered text.
	for _, tc := range []struct{ src, want string }{
		{"## Heading text", "heading text"},
		{"**Bold** start", "bold start"},
		{"`code` start", "code start"},
		{"> Quoted start", "quoted start"},
		{"| ColA | ColB |", "cola colb"},
	} {
		if got := srcKey(tc.src); got != tc.want {
			t.Errorf("srcKey(%q) = %q, want %q", tc.src, got, tc.want)
		}
	}

	// askingLines inserts a blank row and copyItems never merges Sending… into user message.
	m := freeformShell(t, 80, 30, true)
	ask := m.askingLines(s, "hello world", 80)
	askPlain := make([]string, len(ask))
	for i, l := range ask {
		askPlain[i] = ansi.Strip(l)
	}
	askItems := copyItems(askPlain, []copySrc{{user: true, text: "hello world"}})
	if len(askItems) != 1 || strings.Contains(askItems[0].text, "Sending") {
		t.Errorf("askingLines merged into user copy item: %+v", askItems)
	}
}

func TestSelectionTextDoesNotInjectSpaceIntoHardBrokenURL(t *testing.T) {
	plain := []string{
		"  https://example.com/very/long",
		"  /path/to/resource",
	}
	got := selectionText(plain, 0, 0, 1, 99, 31)
	if got != "https://example.com/very/long/path/to/resource" {
		t.Errorf("got %q, want unbroken URL", got)
	}
}

func TestDoubleErrorPrefixRemoved(t *testing.T) {
	m := freeformShell(t, 80, 30, true)
	s := theme.New(theme.GummiDark())
	r := m.rows[m.sel]
	snap := engine.Snapshot{Err: errString("boom")}
	lines := m.conversationLines(s, r, snap, 80, "")
	joined := ansi.Strip(strings.Join(lines, "\n"))
	if strings.Contains(joined, "✗ ✗") {
		t.Errorf("double error prefix found:\n%s", joined)
	}
	if !strings.Contains(joined, "✗ boom") {
		t.Errorf("error marker missing:\n%s", joined)
	}
}

type errString string

func (e errString) Error() string { return string(e) }

func TestWrapTextPreservesIndentationAndSpacing(t *testing.T) {
	got := wrapText("  foo   bar\n    baz  qux", 40)
	want := "  foo   bar\n    baz  qux"
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestParseUnifiedPatchDeletedFilePath(t *testing.T) {
	patch := `diff --git a/keep.go b/keep.go
--- a/keep.go
+++ b/keep.go
@@ -1 +1 @@
-old
+new
diff --git a/gone.go b/gone.go
deleted file mode 100644
--- a/gone.go
+++ /dev/null
@@ -1 +0,0 @@
-bye
`
	files := parseUnifiedPatch(patch, "")
	if len(files) != 2 {
		t.Fatalf("got %d files, want 2: %+v", len(files), files)
	}
	if files[0].path != "keep.go" {
		t.Errorf("file[0].path = %q, want keep.go", files[0].path)
	}
	if files[1].path != "gone.go" {
		t.Errorf("file[1].path = %q, want gone.go", files[1].path)
	}
}

func TestToolDiffExpandedFooterOmitsToggleHint(t *testing.T) {
	s := theme.New(theme.GummiDark())
	var b strings.Builder
	for i := 0; i < diffMaxLines+5; i++ {
		b.WriteString("line\n")
	}
	in, _ := json.Marshal(map[string]any{"file_path": "a.txt", "content": b.String()})
	lines := toolDiffLines(s, "Write", "a.txt", "", in, "", 80)
	joined := ansi.Strip(strings.Join(lines, "\n"))
	if !strings.Contains(joined, "… 5 more lines") {
		t.Errorf("missing more lines footer:\n%s", joined)
	}
	if strings.Contains(joined, "alt+o") {
		t.Errorf("expanded diff footer should not mention alt+o:\n%s", joined)
	}
}

func TestTodoPanelLinesEnforcesMaxLinesTwo(t *testing.T) {
	s := theme.New(theme.GummiDark())
	lines := todoPanelLines(s, sevenTodos(), false, "alt+t", 60, 2)
	if len(lines) > 2 {
		t.Errorf("got %d lines with maxLines=2: %q", len(lines), lines)
	}
}

func TestCacheInvalidationIncludesDetailAndMidHistoryEdits(t *testing.T) {
	s := theme.New(theme.GummiDark())
	id := domain.SessionID("FF-1")
	ev1 := []state.SessionEvent{
		{Seq: 1, Status: state.StatusOK, Payload: `{"content":"a"}`},
		{Seq: 2, Status: state.StatusOK, Payload: `{"content":"b"}`},
	}
	ev2 := []state.SessionEvent{
		{Seq: 1, Status: state.StatusFail, Payload: `{"content":"a"}`},
		{Seq: 2, Status: state.StatusOK, Payload: `{"content":"b"}`},
	}
	if makeHistoryKey(id, s, 80, false, ev1) == makeHistoryKey(id, s, 80, false, ev2) {
		t.Error("makeHistoryKey did not change on mid-history status flip")
	}

	r1 := []engine.Message{{Author: engine.AuthorTool, Tool: "Read", Detail: "a.go", Content: "Read  a.go"}}
	r2 := []engine.Message{{Author: engine.AuthorTool, Tool: "Read", Detail: "b.go", Content: "Read  a.go"}}
	if activityBlockSig(r1, false) == activityBlockSig(r2, false) {
		t.Error("activityBlockSig did not change on Detail change")
	}

	// storedTodos invalidates when mid-history event payload changes at same length.
	m := freeformShell(t, 80, 30, true)
	pl1, _ := json.Marshal(state.ToolPayload{Label: "TodoWrite  x", Tool: "TodoWrite", Input: json.RawMessage(`{"todos":[{"content":"one","status":"pending"}]}`)})
	pl2, _ := json.Marshal(state.ToolPayload{Label: "TodoWrite  x", Tool: "TodoWrite", Input: json.RawMessage(`{"todos":[{"content":"two","status":"pending"}]}`)})
	t1 := m.storedTodos(id, []state.SessionEvent{{Seq: 0, Kind: state.EventStageEnter, At: fixedTime}, {Seq: 1, Kind: state.EventTool, Status: state.StatusOK, At: fixedTime, Payload: string(pl1)}})
	t2 := m.storedTodos(id, []state.SessionEvent{{Seq: 0, Kind: state.EventStageEnter, At: fixedTime}, {Seq: 1, Kind: state.EventTool, Status: state.StatusOK, At: fixedTime, Payload: string(pl2)}})
	if len(t1) != 1 || len(t2) != 1 || t1[0].Text == t2[0].Text {
		t.Errorf("storedTodos cache did not invalidate: t1=%+v t2=%+v", t1, t2)
	}
}

func TestBlockquoteSeparatorsAndListsAndLinkSpans(t *testing.T) {
	got := proseRows("> first\n>\n> - item", 80)
	if len(got) < 3 {
		t.Fatalf("blockquote merged separator or list: %q", got)
	}
	if !strings.Contains(got[2], "- item") {
		t.Errorf("expected list item on its own row, got %q", got)
	}

	spans := parseInlineSpans("[`foo`](bar)")
	if len(spans) != 1 || spans[0].kind != spanCode || spans[0].text != "foo" {
		t.Errorf("link label inline span not parsed: %+v", spans)
	}
}

func TestStackedTableParsesHeaderInlineAndWrapsHeaderOnly(t *testing.T) {
	s := theme.New(theme.GummiDark())
	tbl := mdTable{
		header: []string{"`Col` One", "Very Long Header Two"},
		align:  []mdAlign{alignLeft, alignLeft},
	}
	lines := renderStackedTable(s, tbl, 18)
	if len(lines) < 2 {
		t.Errorf("header-only stacked table was not wrapped: %q", lines)
	}
	for _, l := range lines {
		if ansi.StringWidth(l) > 22 {
			t.Errorf("stacked header line too wide: %d (%q)", ansi.StringWidth(l), ansi.Strip(l))
		}
	}
	tbl2 := mdTable{
		header: []string{"`Key`"},
		align:  []mdAlign{alignLeft},
		rows:   [][]string{{"val"}},
	}
	rows := renderStackedTable(s, tbl2, 20)
	if len(rows) != 1 || strings.Contains(ansi.Strip(rows[0]), "`") {
		t.Errorf("stacked header inline markdown not parsed: %q", ansi.Strip(strings.Join(rows, "\n")))
	}
}

func TestTodoPanelDoesNotDropFindLineWhenTight(t *testing.T) {
	m := freeformShell(t, 80, 18, true)
	id := m.rows[m.sel].F.ID
	pl, _ := json.Marshal(state.ToolPayload{Tool: "TodoWrite", Input: json.RawMessage(`{"todos":[{"content":"a","status":"pending"},{"content":"b","status":"pending"},{"content":"c","status":"pending"},{"content":"d","status":"pending"},{"content":"e","status":"pending"},{"content":"f","status":"pending"}]}`)})
	m.sessionEvents = map[domain.SessionID][]state.SessionEvent{id: {
		{Session: id, Kind: state.EventStageEnter, At: fixedTime},
		{Session: id, Kind: state.EventTool, Status: state.StatusOK, At: fixedTime, Payload: string(pl)},
	}}
	m.startFind()
	m.find.query = "abc"
	view := ansi.Strip(m.threadView(80, 18))
	if !strings.Contains(view, "search abc") {
		t.Errorf("findLine dropped when todo panel active:\n%s", view)
	}
}

func TestActivityClickHitIgnoresProseMentioningAltO(t *testing.T) {
	m := findWorkspace(t)
	id := m.rows[m.sel].F.ID
	if ff := m.engine.Freeform(id); ff == nil {
		t.Skip("no freeform session")
	}
	_ = m.threadView(100, 30)
	for _, hr := range m.hits.regions {
		if hr.kind == hitThreadActivity {
			t.Errorf("unexpected hitThreadActivity on plain prose thread: %+v", hr)
		}
	}
}

func TestComposerCTAHitExcludesSlashCommands(t *testing.T) {
	m := findWorkspace(t)
	view := ansi.Strip(m.threadView(100, 30))
	lines := strings.Split(view, "\n")
	slashX, slashY := -1, -1
	sendX, sendY := -1, -1
	for y, l := range lines {
		if i := strings.Index(l, "/ commands"); i >= 0 {
			slashX = ansi.StringWidth(l[:i]) + 2
			slashY = y
		}
		if i := strings.Index(l, "↵ send"); i >= 0 {
			sendX = ansi.StringWidth(l[:i]) + 2
			sendY = y
		}
	}
	if slashX < 0 || sendX < 0 {
		t.Fatalf("composer bar markers not found:\n%s", view)
	}
	for _, hr := range m.hits.regions {
		if hr.kind == hitComposerCTA {
			if !rectContains(hr.rect, sendX, sendY) {
				t.Errorf("CTA rect %+v does not contain '↵ send' at (%d,%d)", hr.rect, sendX, sendY)
			}
			if rectContains(hr.rect, slashX, slashY) {
				t.Errorf("CTA rect %+v erroneously covers '/ commands' at (%d,%d)", hr.rect, slashX, slashY)
			}
		}
	}
}

func TestSanitizeImgNameAndOneLiner(t *testing.T) {
	s := theme.New(theme.GummiDark())
	msg := engine.Message{
		Author:  engine.AuthorUser,
		Content: "hi",
		Images:  []engine.AttachmentRef{{Name: "a\x1b[31mb\nc.png"}},
	}
	out := ansi.Strip(strings.Join(renderTranscriptMessage(s, msg, "", fixedTime, 80), "\n"))
	if strings.Contains(out, "\x1b") {
		t.Errorf("unsanitized escape in image name: %q", out)
	}
	if got := ansi.Strip(threadEmptyLine(s, domain.Session{OneLiner: "one\x1b[2Jtwo"})); strings.Contains(got, "\x1b") {
		t.Errorf("unsanitized escape in OneLiner: %q", got)
	}
}

// Keep reference to threadfold imported for readability if needed.
var _ = threadfold.TodoPending
