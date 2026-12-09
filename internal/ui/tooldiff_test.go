package ui

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/ui/theme"
)

func TestBuildToolDiffEdit(t *testing.T) {
	input := json.RawMessage(`{
		"file_path": "internal/ui/transcript.go",
		"old_string": "line1\nline2\nline3\noldLine\nline5\nline6\nline7",
		"new_string": "line1\nline2\nline3\nnewLine\nline5\nline6\nline7"
	}`)
	files := buildToolDiff("Edit", "internal/ui/transcript.go", input)
	if len(files) != 1 {
		t.Fatalf("files = %d, want 1", len(files))
	}
	if files[0].path != "internal/ui/transcript.go" {
		t.Errorf("path = %q", files[0].path)
	}
	var dels, adds, ctxs int
	for _, l := range files[0].lines {
		switch l.kind {
		case diffDel:
			dels++
			if l.text != "oldLine" {
				t.Errorf("del = %q, want oldLine", l.text)
			}
		case diffAdd:
			adds++
			if l.text != "newLine" {
				t.Errorf("add = %q, want newLine", l.text)
			}
		case diffCtx:
			ctxs++
		}
	}
	if dels != 1 || adds != 1 {
		t.Errorf("dels=%d adds=%d, want 1/1", dels, adds)
	}
	// Context radius is 2 before and 2 after (line2, line3 and line5, line6).
	if ctxs != 4 {
		t.Errorf("ctxs=%d, want 4", ctxs)
	}
}

func TestBuildToolDiffMultiEdit(t *testing.T) {
	input := json.RawMessage(`{
		"file_path": "a.go",
		"edits": [
			{"old_string": "a", "new_string": "A"},
			{"old_string": "b", "new_string": "B"}
		]
	}`)
	files := buildToolDiff("MultiEdit", "", input)
	if len(files) != 1 {
		t.Fatalf("files = %d, want 1", len(files))
	}
	var hunks int
	for _, l := range files[0].lines {
		if l.kind == diffHunk {
			hunks++
		}
	}
	if hunks != 1 {
		t.Errorf("hunks = %d, want 1 separator between edits", hunks)
	}
}

func TestBuildToolDiffWrite(t *testing.T) {
	input := json.RawMessage(`{"file_path": "new.go", "content": "package main\n\nfunc main() {}\n"}`)
	files := buildToolDiff("Write", "", input)
	if len(files) != 1 || files[0].path != "new.go" || len(files[0].lines) != 3 {
		t.Fatalf("write diff = %+v", files)
	}
	for i, l := range files[0].lines {
		if l.kind != diffAdd {
			t.Errorf("line %d kind = %v, want diffAdd", i, l.kind)
		}
	}
}

func TestBuildToolDiffPatches(t *testing.T) {
	// Codex fileChange shape.
	fcInput := json.RawMessage(`{
		"changes": [
			{"path": "foo.go", "kind": {"type": "update"}, "diff": "@@ -1,2 +1,2 @@\n ctx\n-old\n+new\n"}
		]
	}`)
	files := buildToolDiff("file change", "", fcInput)
	if len(files) != 1 || files[0].path != "foo.go" || len(files[0].lines) != 4 {
		t.Fatalf("codex fileChange diff = %+v", files)
	}

	// Codex / OpenCode apply_patch format.
	patchInput := json.RawMessage(`{
		"patchText": "*** Begin Patch\n*** Update File: bar.go\n@@\n keep\n-bad\n+good\n*** End Patch\n"
	}`)
	files = buildToolDiff("apply_patch", "", patchInput)
	if len(files) != 1 || files[0].path != "bar.go" || len(files[0].lines) != 4 {
		t.Fatalf("apply_patch diff = %+v", files)
	}
}

func TestBuildToolDiffSkipsNonEditTools(t *testing.T) {
	todo := json.RawMessage(`{"todos":[{"id":"1","content":"test","status":"pending"}]}`)
	if got := buildToolDiff("TodoWrite", "", todo); got != nil {
		t.Errorf("TodoWrite produced diff: %+v", got)
	}
	bash := json.RawMessage(`{"command":"go test ./..."}`)
	if got := buildToolDiff("Bash", "go test ./...", bash); got != nil {
		t.Errorf("Bash produced diff: %+v", got)
	}
	same := json.RawMessage(`{"file_path":"a.go","old_string":"x","new_string":"x"}`)
	if got := buildToolDiff("Edit", "a.go", same); got != nil {
		t.Errorf("identical Edit produced diff: %+v", got)
	}
}

func TestToolDiffLinesCapAndNarrowWidth(t *testing.T) {
	// 20-line Write should cap at diffMaxLines (12) + footer.
	var sb strings.Builder
	for i := 0; i < 20; i++ {
		sb.WriteString("var veryLongIdentifierNameForTestingWidthTruncation = \"value\"\n")
	}
	input, _ := json.Marshal(map[string]any{
		"file_path": "internal/very/deeply/nested/package/path/file.go",
		"content":   sb.String(),
	})

	for _, name := range []string{"dark", "light"} {
		th, _ := theme.ByName(name)
		s := theme.New(th)
		for _, w := range []int{60, 40, 80} {
			msg := engine.Message{
				Author:     engine.AuthorTool,
				Tool:       "Write",
				Detail:     "internal/very/deeply/nested/package/path/file.go",
				Content:    "Write  internal/very/deeply/nested/package/path/file.go",
				ToolStatus: engine.ToolOK,
				ToolInput:  input,
				At:         time.Unix(100, 0),
			}
			// Test both expanded settled and expanded live step list.
			for _, live := range []bool{false, true} {
				lines := expandedActivityBoxWithKey(s, []engine.Message{msg}, live, w, "alt+o")
				joined := stripANSI(strings.Join(lines, "\n"))
				if !strings.Contains(joined, "… 8 more lines · alt+o") {
					t.Errorf("theme=%s w=%d live=%v missing cap footer:\n%s", name, w, live, joined)
				}
				if !strings.Contains(joined, "+ var veryLong") {
					t.Errorf("theme=%s w=%d live=%v missing addition line:\n%s", name, w, live, joined)
				}
				for idx, l := range lines {
					if lw := ansi.StringWidth(l); lw > w {
						t.Errorf("theme=%s w=%d live=%v line %d overflowed: width=%d > %d: %q",
							name, w, live, idx, lw, w, stripANSI(l))
					}
				}
			}
		}
	}
}

func TestCollapsedActivityOmitsDiffCounts(t *testing.T) {
	s := theme.New(theme.GummiDark())
	t0 := time.Unix(1000, 0)
	run := []engine.Message{
		{
			Author:     engine.AuthorTool,
			Tool:       "Edit",
			Detail:     "a.go",
			Content:    "Edit  a.go",
			ToolStatus: engine.ToolOK,
			ToolInput:  json.RawMessage(`{"file_path":"a.go","old_string":"a","new_string":"b"}`),
			At:         t0,
		},
		{
			Author:     engine.AuthorTool,
			Tool:       "Write",
			Detail:     "b.go",
			Content:    "Write  b.go",
			ToolStatus: engine.ToolOK,
			ToolInput:  json.RawMessage(`{"file_path":"b.go","content":"hello\n"}`),
			At:         t0.Add(12 * time.Second),
		},
	}
	line := stripANSI(activityBoxLineWithKey(s, run, 80, "alt+o"))
	if !strings.Contains(line, "Worked for 12s") || !strings.Contains(line, "2 tool calls") {
		t.Errorf("collapsed summary = %q, want time + tool call count", line)
	}
	if strings.Contains(line, "+1") || strings.Contains(line, "-1") || strings.Contains(line, "file") {
		t.Errorf("collapsed summary must not contain file/diff counts: %q", line)
	}
}

func TestToolOutputReadableAndCapped(t *testing.T) {
	s := theme.New(theme.GummiDark())

	// Expanded normal output is Subtle (not Faint) and capped at expandedOutputCap.
	var sb strings.Builder
	for i := 0; i < 30; i++ {
		sb.WriteString("output line\n")
	}
	got := toolOutputLines(s, engine.ToolOK, sb.String(), 80, true)
	if len(got) != expandedOutputCap+1 {
		t.Fatalf("expanded ok lines = %d, want %d", len(got), expandedOutputCap+1)
	}
	wantLine := "      " + s.Subtle.Render("output line")
	if got[0] != wantLine {
		t.Errorf("expanded ok line style = %q, want Subtle (%q)", got[0], wantLine)
	}
	if !strings.Contains(stripANSI(got[len(got)-1]), "… 6 more lines") {
		t.Errorf("expanded ok footer = %q", stripANSI(got[len(got)-1]))
	}

	// Failed output keeps its red Error style.
	failGot := toolOutputLines(s, engine.ToolFail, "boom", 80, false)
	wantFail := "      " + s.Error.Render("boom")
	if len(failGot) != 1 || failGot[0] != wantFail {
		t.Errorf("fail output = %q, want Error (%q)", failGot, wantFail)
	}
}

func TestToolDiffNamesMatchKeepsToolInput(t *testing.T) {
	editIn := json.RawMessage(`{"file_path":"a.go","old_string":"a","new_string":"b"}`)
	multiIn := json.RawMessage(`{"file_path":"a.go","edits":[{"old_string":"a","new_string":"b"}]}`)
	writeIn := json.RawMessage(`{"file_path":"a.go","content":"hi\n"}`)
	nbIn := json.RawMessage(`{"notebook_path":"nb.ipynb","new_source":"print(1)\n"}`)
	patchIn := json.RawMessage(`{"patchText":"*** Begin Patch\n*** Update File: a.go\n@@\n-a\n+b\n*** End Patch\n"}`)

	cases := []struct {
		tool  string
		input json.RawMessage
	}{
		{"Edit", editIn},
		{"edit_file", editIn},
		{"replace_string_in_file", editIn},
		{"replace_file_content", editIn},
		{"str_replace", editIn},
		{"str_replace_editor", editIn},
		{"str_replace_based_edit_tool", editIn},
		{"MultiEdit", multiIn},
		{"multi_edit", multiIn},
		{"multi_replace_file_content", multiIn},
		{"Write", writeIn},
		{"write_file", writeIn},
		{"write_to_file", writeIn},
		{"create", writeIn},
		{"create_file", writeIn},
		{"NotebookEdit", nbIn},
		{"notebook_edit", nbIn},
		{"patch", patchIn},
		{"apply_patch", patchIn},
		{"file change", patchIn},
		{"fileChange", patchIn},
	}
	for _, tc := range cases {
		if !agent.KeepsToolInput(tc.tool) {
			t.Errorf("agent.KeepsToolInput(%q) = false, want true", tc.tool)
		}
		if got := buildToolDiff(tc.tool, "", tc.input); len(got) == 0 {
			t.Errorf("buildToolDiff(%q) returned empty diff", tc.tool)
		}
	}
}
