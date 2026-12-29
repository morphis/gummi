package ui

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/ui/theme"
)

type diffLineKind int

const (
	diffCtx diffLineKind = iota
	diffAdd
	diffDel
	diffHunk
)

type diffLine struct {
	kind diffLineKind
	text string
}

type diffFile struct {
	path  string
	lines []diffLine
}

const (
	diffContextRadius = 2
	diffMaxLines      = 12
	diffMaxDPCells    = 250_000
)

// buildToolDiff interprets a tool call's bounded JSON input as one or more
// compact unified diffs. It returns nil for non-edit tools (including
// TodoWrite, Bash, Read) and for empty or malformed inputs.
func buildToolDiff(tool, detail string, input json.RawMessage) []diffFile {
	if len(input) == 0 || !agent.KeepsToolInput(tool) {
		return nil
	}
	norm := agent.NormalizeToolName(tool)
	var args map[string]any
	if err := json.Unmarshal(input, &args); err != nil || len(args) == 0 {
		return nil
	}

	switch norm {
	case "edit", "edit_file", "replace_string_in_file", "replace_file_content",
		"str_replace", "str_replace_editor", "str_replace_based_edit_tool":
		return buildSingleEditDiff(args, detail)
	case "multiedit", "multi_edit", "multi_replace_file_content":
		return buildMultiEditDiff(args, detail)
	case "write", "write_file", "write_to_file", "create", "create_file":
		return buildWriteDiff(args, detail)
	case "notebookedit", "notebook_edit":
		return buildNotebookEditDiff(args, detail)
	case "patch", "apply_patch", "file change", "filechange":
		return buildPatchDiff(args, detail)
	default:
		return nil
	}
}

func buildSingleEditDiff(args map[string]any, fallbackPath string) []diffFile {
	oldStr, hasOld := firstStringOK(args, "old_string", "oldString", "old_str", "target", "Target", "old_text")
	newStr, hasNew := firstStringOK(args, "new_string", "newString", "new_str", "replacement", "Replacement", "new_text")
	if !hasOld && !hasNew {
		return nil
	}
	lines := unifiedDiffLines(oldStr, newStr, diffContextRadius)
	if len(lines) == 0 {
		return nil
	}
	path := firstString(args, "file_path", "filePath", "path", "file")
	if path == "" {
		path = fallbackPath
	}
	return []diffFile{{path: path, lines: lines}}
}

func buildMultiEditDiff(args map[string]any, fallbackPath string) []diffFile {
	var rawEdits []any
	for _, k := range []string{"edits", "replacement_chunks", "ReplacementChunks"} {
		if v, ok := args[k].([]any); ok && len(v) > 0 {
			rawEdits = v
			break
		}
	}
	if len(rawEdits) == 0 {
		return nil
	}
	var combined []diffLine
	for _, item := range rawEdits {
		em, ok := item.(map[string]any)
		if !ok {
			continue
		}
		oldStr, hasOld := firstStringOK(em, "old_string", "oldString", "old_str", "target", "Target", "TargetContent")
		newStr, hasNew := firstStringOK(em, "new_string", "newString", "new_str", "replacement", "Replacement", "ReplacementContent")
		if !hasOld && !hasNew {
			continue
		}
		hunk := unifiedDiffLines(oldStr, newStr, diffContextRadius)
		if len(hunk) == 0 {
			continue
		}
		if len(combined) > 0 {
			combined = append(combined, diffLine{kind: diffHunk, text: "@@ … @@"})
		}
		combined = append(combined, hunk...)
	}
	if len(combined) == 0 {
		return nil
	}
	path := firstString(args, "file_path", "filePath", "path", "file")
	if path == "" {
		path = fallbackPath
	}
	return []diffFile{{path: path, lines: combined}}
}

func buildWriteDiff(args map[string]any, fallbackPath string) []diffFile {
	content, ok := firstStringOK(args, "content", "file_text", "text", "Content", "CodeContent")
	if !ok {
		return nil
	}
	rawLines := splitDiffLines(content)
	if len(rawLines) == 0 {
		return nil
	}
	lines := make([]diffLine, 0, len(rawLines))
	for _, l := range rawLines {
		lines = append(lines, diffLine{kind: diffAdd, text: l})
	}
	path := firstString(args, "file_path", "filePath", "path", "file")
	if path == "" {
		path = fallbackPath
	}
	return []diffFile{{path: path, lines: lines}}
}

func buildNotebookEditDiff(args map[string]any, fallbackPath string) []diffFile {
	newSrc, ok := firstStringOK(args, "new_source", "newSource", "content")
	if !ok {
		return nil
	}
	rawLines := splitDiffLines(newSrc)
	if len(rawLines) == 0 {
		return nil
	}
	lines := make([]diffLine, 0, len(rawLines))
	for _, l := range rawLines {
		lines = append(lines, diffLine{kind: diffAdd, text: l})
	}
	path := firstString(args, "notebook_path", "notebookPath", "file_path", "path")
	if path == "" {
		path = fallbackPath
	}
	return []diffFile{{path: path, lines: lines}}
}

func buildPatchDiff(args map[string]any, fallbackPath string) []diffFile {
	// Codex fileChange shape: {"changes": [{"path": "...", "kind": {"type": "..."}, "diff": "..."}]}
	if changes, ok := args["changes"].([]any); ok && len(changes) > 0 {
		var files []diffFile
		for _, ch := range changes {
			cm, ok := ch.(map[string]any)
			if !ok {
				continue
			}
			path := firstString(cm, "path", "file_path", "filePath")
			diffText := firstString(cm, "diff", "patch")
			if diffText == "" {
				continue
			}
			parsed := parseUnifiedPatch(diffText, path)
			files = append(files, parsed...)
		}
		if len(files) > 0 {
			return files
		}
	}

	patchText := firstString(args, "patchText", "patch", "diff", "input")
	if patchText == "" {
		return nil
	}
	return parseUnifiedPatch(patchText, fallbackPath)
}

// parseUnifiedPatch parses either standard unified diffs or Codex's
// "*** Begin Patch" / "*** Update File:" format into diffFile entries.
func parseUnifiedPatch(text, fallbackPath string) []diffFile {
	rawLines := splitDiffLines(text)
	var files []diffFile
	var cur *diffFile
	var pendingDelPath string
	ensureFile := func(path string) {
		if cur != nil && len(cur.lines) > 0 {
			files = append(files, *cur)
		}
		cur = &diffFile{path: path}
	}
	for _, line := range rawLines {
		switch {
		case strings.HasPrefix(line, "*** Update File: "):
			pendingDelPath = ""
			ensureFile(strings.TrimSpace(strings.TrimPrefix(line, "*** Update File: ")))
		case strings.HasPrefix(line, "*** Add File: "):
			pendingDelPath = ""
			ensureFile(strings.TrimSpace(strings.TrimPrefix(line, "*** Add File: ")))
		case strings.HasPrefix(line, "*** Delete File: "):
			pendingDelPath = ""
			ensureFile(strings.TrimSpace(strings.TrimPrefix(line, "*** Delete File: ")))
		case strings.HasPrefix(line, "*** Begin Patch"), strings.HasPrefix(line, "*** End Patch"),
			strings.HasPrefix(line, "*** End of File"), strings.HasPrefix(line, "diff --git "),
			strings.HasPrefix(line, "index "):
			continue
		case strings.HasPrefix(line, "--- "):
			p := strings.TrimSpace(strings.TrimPrefix(line, "--- "))
			p = strings.TrimPrefix(p, "a/")
			if p != "" && p != "/dev/null" {
				pendingDelPath = p
			} else {
				pendingDelPath = ""
			}
			continue
		case strings.HasPrefix(line, "+++ "):
			p := strings.TrimSpace(strings.TrimPrefix(line, "+++ "))
			p = strings.TrimPrefix(p, "b/")
			if p != "" && p != "/dev/null" {
				if cur == nil || len(cur.lines) > 0 {
					ensureFile(p)
				} else if cur.path == "" {
					cur.path = p
				}
			} else if pendingDelPath != "" {
				if cur == nil || len(cur.lines) > 0 {
					ensureFile(pendingDelPath)
				} else if cur.path == "" {
					cur.path = pendingDelPath
				}
			}
			pendingDelPath = ""
		case strings.HasPrefix(line, "@@"):
			if cur == nil {
				cur = &diffFile{path: fallbackPath}
			}
			cur.lines = append(cur.lines, diffLine{kind: diffHunk, text: line})
		case strings.HasPrefix(line, "+"):
			if cur == nil {
				cur = &diffFile{path: fallbackPath}
			}
			cur.lines = append(cur.lines, diffLine{kind: diffAdd, text: line[1:]})
		case strings.HasPrefix(line, "-"):
			if cur == nil {
				cur = &diffFile{path: fallbackPath}
			}
			cur.lines = append(cur.lines, diffLine{kind: diffDel, text: line[1:]})
		case strings.HasPrefix(line, " "):
			if cur == nil {
				cur = &diffFile{path: fallbackPath}
			}
			cur.lines = append(cur.lines, diffLine{kind: diffCtx, text: line[1:]})
		}
	}
	if cur != nil && len(cur.lines) > 0 {
		files = append(files, *cur)
	}
	return files
}

// unifiedDiffLines computes a compact line-level unified diff between oldStr
// and newStr with at most ctx unchanged lines around each change hunk.
func unifiedDiffLines(oldStr, newStr string, ctx int) []diffLine {
	if oldStr == newStr {
		return nil
	}
	a := splitDiffLines(oldStr)
	b := splitDiffLines(newStr)

	// Strip common prefix and suffix to keep LCS small for typical edits.
	prefix := 0
	for prefix < len(a) && prefix < len(b) && a[prefix] == b[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(a)-prefix && suffix < len(b)-prefix && a[len(a)-1-suffix] == b[len(b)-1-suffix] {
		suffix++
	}

	midA := a[prefix : len(a)-suffix]
	midB := b[prefix : len(b)-suffix]

	// Build raw edit script over the full sequence (prefix ctx + middle + suffix ctx).
	var ops []diffLine
	preStart := max(prefix-ctx, 0)
	for i := preStart; i < prefix; i++ {
		ops = append(ops, diffLine{kind: diffCtx, text: a[i]})
	}

	ops = append(ops, diffMiddle(midA, midB)...)

	sufEnd := min(suffix, ctx)
	for i := 0; i < sufEnd; i++ {
		ops = append(ops, diffLine{kind: diffCtx, text: a[len(a)-suffix+i]})
	}

	return compactContext(ops, ctx)
}

func diffMiddle(a, b []string) []diffLine {
	m, n := len(a), len(b)
	if m == 0 && n == 0 {
		return nil
	}
	if m == 0 {
		out := make([]diffLine, n)
		for i, l := range b {
			out[i] = diffLine{kind: diffAdd, text: l}
		}
		return out
	}
	if n == 0 {
		out := make([]diffLine, m)
		for i, l := range a {
			out[i] = diffLine{kind: diffDel, text: l}
		}
		return out
	}
	// Guard against large DP matrices on huge edits.
	if m*n > diffMaxDPCells {
		out := make([]diffLine, 0, m+n)
		for _, l := range a {
			out = append(out, diffLine{kind: diffDel, text: l})
		}
		for _, l := range b {
			out = append(out, diffLine{kind: diffAdd, text: l})
		}
		return out
	}

	// Standard LCS DP table (bottom-up from the end so forward backtrack is clean).
	dp := make([]int, (m+1)*(n+1))
	stride := n + 1
	for i := m - 1; i >= 0; i-- {
		for j := n - 1; j >= 0; j-- {
			if a[i] == b[j] {
				dp[i*stride+j] = dp[(i+1)*stride+(j+1)] + 1
			} else {
				down := dp[(i+1)*stride+j]
				right := dp[i*stride+(j+1)]
				if down >= right {
					dp[i*stride+j] = down
				} else {
					dp[i*stride+j] = right
				}
			}
		}
	}

	out := make([]diffLine, 0, m+n)
	i, j := 0, 0
	for i < m && j < n {
		if a[i] == b[j] {
			out = append(out, diffLine{kind: diffCtx, text: a[i]})
			i++
			j++
		} else if dp[(i+1)*stride+j] >= dp[i*stride+(j+1)] {
			out = append(out, diffLine{kind: diffDel, text: a[i]})
			i++
		} else {
			out = append(out, diffLine{kind: diffAdd, text: b[j]})
			j++
		}
	}
	for ; i < m; i++ {
		out = append(out, diffLine{kind: diffDel, text: a[i]})
	}
	for ; j < n; j++ {
		out = append(out, diffLine{kind: diffAdd, text: b[j]})
	}
	return out
}

// compactContext keeps at most ctx context lines before and after each changed
// line, replacing larger unchanged gaps with a compact hunk separator.
func compactContext(ops []diffLine, ctx int) []diffLine {
	keep := make([]bool, len(ops))
	hasChange := false
	for i, op := range ops {
		if op.kind != diffCtx {
			hasChange = true
			lo := max(i-ctx, 0)
			hi := min(i+ctx, len(ops)-1)
			for k := lo; k <= hi; k++ {
				keep[k] = true
			}
		}
	}
	if !hasChange {
		return nil
	}
	out := make([]diffLine, 0, len(ops))
	skipped := false
	for i, op := range ops {
		if keep[i] {
			if skipped && len(out) > 0 {
				out = append(out, diffLine{kind: diffHunk, text: "@@ … @@"})
			}
			skipped = false
			out = append(out, op)
		} else {
			skipped = true
		}
	}
	return out
}

// toolDiffLines renders a tool call's inline unified diff (if it is an
// edit/write/patch call with structured input), indented and bounded to w
// columns and diffMaxLines lines.
func toolDiffLines(s *theme.Styles, tool, detail, content string, input json.RawMessage, parent string, w int) []string {
	if len(input) == 0 {
		return nil
	}
	if tool == "" && content != "" {
		if name, d, ok := strings.Cut(content, "  "); ok {
			tool = strings.TrimSpace(name)
			if detail == "" {
				detail = strings.TrimSpace(d)
			}
		}
	}
	files := buildToolDiff(tool, detail, input)
	if len(files) == 0 {
		return nil
	}

	indent := "      " + subagentIndent(s, parent)
	indentW := 6 + subagentIndentW(parent)
	avail := max(w-indentW-1, 8)

	// Flatten files into header + body lines while capping total body lines.
	totalBody := 0
	for _, f := range files {
		totalBody += len(f.lines)
	}
	if totalBody == 0 {
		return nil
	}

	var out []string
	shown := 0
	for _, f := range files {
		if shown >= diffMaxLines {
			break
		}
		if f.path != "" {
			hdr := ansi.Truncate(cleanDiffText(f.path), avail, "…")
			out = append(out, indent+s.DiffHeader.Render(hdr))
		}
		for _, dl := range f.lines {
			if shown >= diffMaxLines {
				break
			}
			shown++
			text := cleanDiffText(dl.text)
			switch dl.kind {
			case diffAdd:
				out = append(out, indent+s.DiffAdd.Render(ansi.Truncate("+ "+text, avail, "…")))
			case diffDel:
				out = append(out, indent+s.DiffDel.Render(ansi.Truncate("- "+text, avail, "…")))
			case diffHunk:
				out = append(out, indent+s.DiffHunk.Render(ansi.Truncate(text, avail, "…")))
			default:
				out = append(out, indent+s.DiffCtx.Render(ansi.Truncate("  "+text, avail, "…")))
			}
		}
	}
	if more := totalBody - shown; more > 0 {
		footer := fmt.Sprintf("… %d more line%s", more, plural(more))
		out = append(out, indent+s.Faint.Render(ansi.Truncate(footer, avail, "…")))
	}
	return out
}

func cleanDiffText(s string) string {
	s = strings.ReplaceAll(s, "\t", "  ")
	return sanitize(s)
}

func splitDiffLines(s string) []string {
	if s == "" {
		return nil
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.TrimSuffix(s, "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

func firstString(m map[string]any, keys ...string) string {
	v, _ := firstStringOK(m, keys...)
	return v
}

func firstStringOK(m map[string]any, keys ...string) (string, bool) {
	for _, k := range keys {
		if v, ok := m[k].(string); ok {
			return v, true
		}
	}
	return "", false
}
