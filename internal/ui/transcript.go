package ui

// The thread's conversation rendering: scannable user bubbles with left accent
// bar on BgSunk, clean "◆ Agent" turns with inline code & fenced code blocks,
// compact activity summary bars (no file/diff counts), and expandable live
// step lists.

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/threadfold"
	"github.com/morphis/gummi/internal/ui/theme"
)

// transcriptLines renders a session's whole conversation as body lines.
func transcriptLines(s *theme.Styles, snap engine.Snapshot, w int, showOutput bool) []string {
	return transcriptLinesOpt(s, snap, w, showOutput, time.Time{}, true)
}

func transcriptLinesOpt(s *theme.Styles, snap engine.Snapshot, w int, showOutput bool, now time.Time, includeQueued bool) []string {
	return transcriptLinesOptKey(s, snap, w, showOutput, now, includeQueued, "alt+o")
}

func transcriptLinesOptKey(s *theme.Styles, snap engine.Snapshot, w int, showOutput bool, now time.Time, includeQueued bool, toggleKey string) []string {
	msgTime := func(at time.Time) time.Time {
		if !now.IsZero() && at.After(now) {
			return now
		}
		return at
	}
	shortModel := ""
	if rm := runModel(snap); rm != "" {
		_, _, shortModel = formatModelDisplay("", rm)
	}
	var lines []string
	for i := 0; i < len(snap.Transcript); i++ {
		msg := snap.Transcript[i]
		// Group consecutive tool calls & thoughts into one clean activity block.
		if isActivityMsg(msg) {
			j := i
			for j < len(snap.Transcript) && isActivityMsg(snap.Transcript[j]) {
				j++
			}
			run := snap.Transcript[i:j]
			lines = append(lines, renderActivityBlock(s, run, w, showOutput, toggleKey)...)
			i = j - 1
			continue
		}
		lines = append(lines, renderTranscriptMessage(s, msg, shortModel, msgTime(msg.At), w)...)
	}
	lines = append(lines, watchLines(s, snap.Watches, w)...)
	lines = append(lines, objectiveLines(s, snap.Objective, w)...)
	if includeQueued {
		lines = append(lines, queuedLines(s, snap.Queued, w)...)
	}
	return lines
}

func renderActivityBlock(s *theme.Styles, run []engine.Message, w int, showOutput bool, toggleKey string) []string {
	if !showOutput {
		if line := activityBoxLineWithKey(s, run, w, toggleKey); line != "" {
			return []string{line, ""}
		}
		return nil
	}
	out := expandedActivityBoxWithKey(s, run, w, toggleKey)
	return append(out, "")
}

func renderTranscriptMessage(s *theme.Styles, msg engine.Message, shortModel string, at time.Time, w int) []string {
	var lines []string
	switch msg.Author {
	case engine.AuthorUser:
		author := "you"
		content := msg.Content
		switch threadfold.TurnBy(msg.By) {
		case "gummi":
			author = "gummi · objective"
		case "workflow":
			author = "workflow"
		case "crew":
			author = "crew · report"
		case "review":
			author = "you · diff comments"
		}
		if _, ok := threadfold.RelayFrom(msg.By); ok {
			author, content = "gummi · its session", threadfold.RelayLine(content)
		}
		lines = append(lines, renderUserMessage(s, author, content, at, w)...)
		for _, img := range msg.Images {
			lines = append(lines, "  "+s.Faint.Render("[image: "+sanitize(img.Name)+"]"))
		}
		lines = append(lines, "")
	case engine.AuthorSystem:
		lines = append(lines, renderAgentMessage(s, "gummi", "", msg.Content, at, w)...)
		lines = append(lines, "")
	default:
		lines = append(lines, renderAgentMessage(s, "Agent", shortModel, msg.Content, at, w)...)
		for _, img := range msg.Images {
			lines = append(lines, "  "+s.Faint.Render("[image: "+sanitize(img.Name)+"]"))
		}
		lines = append(lines, "")
	}
	return lines
}

// renderUserMessage renders a user turn with a crisp left accent bar on BgSunk
// and right-aligned timestamp, making human prompts immediately scannable.
func renderUserMessage(s *theme.Styles, author, content string, at time.Time, w int) []string {
	bar := s.AccentBold.Render("▎") + " "
	innerW := max(w-2, 8)
	var out []string
	// Always show the author header line so you/crew/workflow attribution never disappears.
	lbl := s.UserLabel.Render(author)
	if author != "you" && !strings.HasPrefix(author, "you ") {
		lbl = s.Muted.Render(author)
	}
	ts := ""
	if !at.IsZero() && w >= 36 {
		ts = s.Faint.Render(at.Format("15:04")) + " "
	}
	gap := max(innerW-ansi.StringWidth(lbl)-ansi.StringWidth(ts), 1)
	out = append(out, s.FillSunk(bar+lbl+strings.Repeat(" ", gap)+ts, w))
	wrapped := wrapText(sanitize(content), max(innerW-1, 8))
	for _, l := range strings.Split(wrapped, "\n") {
		out = append(out, s.FillSunk(bar+s.Base.Render(l), w))
	}
	return out
}

// renderAgentMessage renders an Agent turn ("◆ Agent  Sonnet 5.5 · 18:14") with
// styled inline code and fenced code blocks.
func renderAgentMessage(s *theme.Styles, author, model, content string, at time.Time, w int) []string {
	var head string
	if author == "Agent" {
		head = s.AgentLabel.Render("◆ Agent")
	} else {
		head = s.Muted.Render("· " + author)
	}
	var meta []string
	if model != "" {
		meta = append(meta, model)
	}
	if !at.IsZero() {
		meta = append(meta, at.Format("15:04"))
	}
	if len(meta) > 0 {
		head += "  " + s.Faint.Render(strings.Join(meta, " · "))
	}
	out := []string{head}
	out = append(out, renderProseWithCode(s, sanitize(content), w)...)
	return out
}

// renderProseWithCode formats assistant markdown prose cleanly in a single fast
// pass: fenced code blocks get a BgSunk surface + thin left bar + lightweight
// keyword/string tinting; inline `code`, **bold**, headings, and list indents
// are parsed before wrapping so styled spans never corrupt across line breaks
// and overlong unbroken tokens wrap instead of overflowing.
func renderProseWithCode(s *theme.Styles, text string, w int) []string {
	rawLines := strings.Split(text, "\n")
	var out []string
	inCode := false
	codeW := max(w-4, 8)
	proseW := max(w-2, 8)

	for li := 0; li < len(rawLines); li++ {
		line := rawLines[li]
		trimmed := strings.TrimSpace(line)
		if !inCode {
			if tbl, next, ok := mdTableAt(rawLines, li); ok {
				out = append(out, renderMDTable(s, tbl, w)...)
				li = next - 1
				continue
			}
		}
		if strings.HasPrefix(trimmed, "```") {
			inCode = !inCode
			continue
		}
		if inCode {
			expanded := strings.ReplaceAll(line, "\t", "    ")
			codeLine := "  " + s.Border.Render("│") + " " + tintCodeLine(s, ansi.Truncate(expanded, max(codeW-2, 8), "…"))
			out = append(out, s.FillSunk(codeLine, w))
			continue
		}
		if trimmed == "" {
			if len(out) > 0 && out[len(out)-1] != "" {
				out = append(out, "")
			}
			continue
		}
		// A paragraph's source lines are one line of prose (CommonMark
		// soft breaks, as the web page reads them): a model that hard-wraps
		// its text at 70-odd columns must not come out ragged at another
		// width. A line ending in two spaces or a backslash is a hard break.
		for li+1 < len(rawLines) && !isHardBreak(line) && !startsBlock(line) && continuesParagraph(rawLines, li+1) {
			if q, ok := quoteBody(strings.TrimSpace(line)); ok && q == "" {
				break
			}
			li++
			next := strings.TrimSpace(rawLines[li])
			if q, ok := quoteBody(next); ok && isQuote(line) {
				next = q
			}
			line = strings.TrimRight(line, " ") + " " + next
		}
		line = strings.TrimSuffix(strings.TrimRight(line, " "), "\\")
		out = append(out, renderProseLine(s, line, proseW)...)
	}
	return out
}

// isHardBreak reports whether a prose line ends in a markdown hard line
// break: two or more trailing spaces, or a backslash.
func isHardBreak(line string) bool {
	return strings.HasSuffix(line, "  ") || strings.HasSuffix(line, "\\")
}

// isQuote reports whether a line is a blockquote line ("> text").
func isQuote(line string) bool {
	_, ok := quoteBody(strings.TrimSpace(line))
	return ok
}

// quoteBody is a trimmed blockquote line's text after its ">" marker.
func quoteBody(trimmed string) (string, bool) {
	if !strings.HasPrefix(trimmed, ">") {
		return "", false
	}
	return strings.TrimSpace(trimmed[1:]), true
}

// startsBlock reports whether a line is a block of its own that nothing
// joins onto: a heading or a horizontal rule.
func startsBlock(line string) bool {
	if _, ok := stripMarkdownHeading(line); ok {
		return true
	}
	return isRule(strings.TrimSpace(line))
}

// isRule reports whether a trimmed line is a markdown thematic break.
func isRule(t string) bool {
	if len(t) < 3 {
		return false
	}
	c := t[0]
	if c != '-' && c != '*' && c != '_' {
		return false
	}
	n := 0
	for i := 0; i < len(t); i++ {
		switch t[i] {
		case c:
			n++
		case ' ':
		default:
			return false
		}
	}
	return n >= 3
}

// continuesParagraph reports whether lines[i] continues the paragraph on
// the line before it rather than starting a block of its own: not blank,
// not a fence, table, heading, rule or list item, and not a blockquote
// after a line that is not one.
func continuesParagraph(lines []string, i int) bool {
	line := lines[i]
	t := strings.TrimSpace(line)
	if t == "" || strings.HasPrefix(t, "```") || startsBlock(line) {
		return false
	}
	if _, _, ok := mdTableAt(lines, i); ok {
		return false
	}
	if _, marker, _ := splitListPrefix(line, len(line)); marker != "" {
		return false
	}
	if isQuote(line) {
		if !isQuote(lines[i-1]) {
			return false
		}
		q, _ := quoteBody(t)
		if q == "" {
			return false
		}
		if _, marker, _ := splitListPrefix(q, len(q)); marker != "" {
			return false
		}
	}
	return true
}

type inlineKind int

const (
	spanPlain inlineKind = iota
	spanBold
	spanCode
	spanItalic
	spanStrike
)

// renderSpan styles one inline span; bold renders every span bold (a
// table's header row).
func renderSpan(s *theme.Styles, sp inlineSpan, bold bool) string {
	switch {
	case sp.kind == spanCode:
		return s.CodeInline.Render(sp.text)
	case sp.kind == spanBold || bold:
		return s.Base.Bold(true).Render(sp.text)
	case sp.kind == spanItalic:
		return s.Subtle.Italic(true).Render(sp.text)
	case sp.kind == spanStrike:
		return s.Subtle.Strikethrough(true).Render(sp.text)
	}
	return s.Subtle.Render(sp.text)
}

type inlineSpan struct {
	kind inlineKind
	text string
}

// renderProseLine parses markdown headings, list indentation, **bold**, and
// inline `code` on a raw line and wraps the resulting styled spans to proseW.
func renderProseLine(s *theme.Styles, line string, proseW int) []string {
	// Markdown headings (# .. ####).
	if hText, ok := stripMarkdownHeading(line); ok {
		var out []string
		for _, wl := range strings.Split(wrapText(hText, proseW), "\n") {
			out = append(out, "  "+s.Title.Render(wl))
		}
		return out
	}

	if isRule(strings.TrimSpace(line)) {
		return []string{"  " + s.Border.Render(strings.Repeat("─", max(proseW-2, 3)))}
	}

	// Preserve leading indentation and bullet/numbered list hanging indent;
	// a blockquote carries its bar on every row it wraps to.
	indent, marker, body := splitListPrefix(line, max(proseW/3, 0))
	firstPrefix := indent + marker
	contPrefix := strings.Repeat(" ", ansi.StringWidth(firstPrefix))
	if q, ok := quoteBody(strings.TrimSpace(line)); ok && marker == "" {
		firstPrefix, contPrefix, body = indent+"┃ ", indent+"┃ ", q
	}
	firstW := max(proseW-ansi.StringWidth(firstPrefix), 8)
	contW := max(proseW-ansi.StringWidth(contPrefix), 8)

	spans := parseInlineSpans(body)
	wrapped := wrapInlineSpans(spans, firstW, contW)
	out := make([]string, 0, len(wrapped))
	for i, row := range wrapped {
		pre := firstPrefix
		if i > 0 {
			pre = contPrefix
		}
		var b strings.Builder
		b.WriteString("  ")
		if pre != "" {
			b.WriteString(s.Subtle.Render(pre))
		}
		for _, sp := range row {
			b.WriteString(renderSpan(s, sp, false))
		}
		out = append(out, b.String())
	}
	return out
}

func stripMarkdownHeading(line string) (string, bool) {
	if !strings.HasPrefix(line, "#") {
		return "", false
	}
	i := 0
	for i < len(line) && i < 6 && line[i] == '#' {
		i++
	}
	if i == 0 || i >= len(line) || line[i] != ' ' {
		return "", false
	}
	rest := strings.TrimSpace(line[i+1:])
	if rest == "" {
		return "", false
	}
	return rest, true
}

func splitListPrefix(line string, maxIndent int) (indent, marker, body string) {
	trimmedLeft := strings.TrimLeft(line, " \t")
	rawIndent := len(line) - len(trimmedLeft)
	if rawIndent > maxIndent {
		rawIndent = maxIndent
	}
	indent = strings.Repeat(" ", rawIndent)
	// Unordered list markers: "- ", "* ", "• ".
	for _, m := range []string{"- ", "* ", "• "} {
		if strings.HasPrefix(trimmedLeft, m) {
			return indent, m, trimmedLeft[len(m):]
		}
	}
	// Ordered list markers: "1. ", "12) ".
	j := 0
	for j < len(trimmedLeft) && j < 4 && trimmedLeft[j] >= '0' && trimmedLeft[j] <= '9' {
		j++
	}
	if j > 0 && j+1 < len(trimmedLeft) && (trimmedLeft[j] == '.' || trimmedLeft[j] == ')') && trimmedLeft[j+1] == ' ' {
		return indent, trimmedLeft[:j+2], trimmedLeft[j+2:]
	}
	return indent, "", trimmedLeft
}

// parseInlineSpans tokenizes inline `code` and **bold** spans across a whole
// line before wrapping so line breaks never invert backtick or bold parity.
func parseInlineSpans(line string) []inlineSpan {
	var spans []inlineSpan
	appendSpan := func(k inlineKind, txt string) {
		if txt == "" {
			return
		}
		if len(spans) > 0 && spans[len(spans)-1].kind == k {
			spans[len(spans)-1].text += txt
			return
		}
		spans = append(spans, inlineSpan{kind: k, text: txt})
	}
	i := 0
	n := len(line)
	for i < n {
		if line[i] == '`' {
			end := strings.IndexByte(line[i+1:], '`')
			if end > 0 {
				appendSpan(spanCode, line[i+1:i+1+end])
				i = i + 1 + end + 1
				continue
			}
		}
		if i+1 < n && (line[i] == '*' || line[i] == '_' || line[i] == '~') && line[i+1] == line[i] {
			delim := line[i : i+2]
			kind := spanBold
			if delim == "~~" {
				kind = spanStrike
			}
			end := strings.Index(line[i+2:], delim)
			inner := line[i+2 : i+2+max(end, 0)]
			// Don't cross backticks inside a span; keep inner code intact.
			if end > 0 && !strings.ContainsRune(inner, '`') && (delim != "__" || wordEdge(line, i, i+2+end+2)) {
				appendSpan(kind, inner)
				i = i + 2 + end + 2
				continue
			}
		}
		if line[i] == '*' || line[i] == '_' {
			if end, ok := emphasisEnd(line, i); ok {
				appendSpan(spanItalic, line[i+1:end])
				i = end + 1
				continue
			}
		}
		if line[i] == '[' {
			if text, url, end, ok := markdownLink(line, i); ok {
				for _, sp := range parseInlineSpans(text) {
					appendSpan(sp.kind, sp.text)
				}
				// The terminal cannot follow a link: a web address the
				// text does not already show is kept beside it; a file
				// path (codex names files this way) is dropped for its text.
				if (strings.HasPrefix(url, "http://") || strings.HasPrefix(url, "https://")) && text != url {
					appendSpan(spanPlain, " ("+url+")")
				} else if ln := linkLine(url); ln != "" && !strings.HasSuffix(text, ln) {
					appendSpan(spanPlain, ln)
				}
				i = end
				continue
			}
		}
		// Consume plain text until next special marker.
		j := i + 1
		for j < n && !strings.ContainsRune("`*_~[", rune(line[j])) {
			j++
		}
		appendSpan(spanPlain, line[i:j])
		i = j
	}
	return spans
}

// wordEdge reports whether the run line[start:end] has no word character
// directly outside it, so snake_case_names never read as emphasis.
func wordEdge(line string, start, end int) bool {
	isWord := func(b byte) bool { return b == '_' || isIdentCont(b) }
	return (start == 0 || !isWord(line[start-1])) && (end >= len(line) || !isWord(line[end]))
}

// emphasisEnd finds the closing delimiter of a single-* or single-_
// emphasis opened at line[i]: the text inside is non-empty, does not start
// or end with a space, and holds no backtick; _ must sit at word edges.
func emphasisEnd(line string, i int) (int, bool) {
	d := line[i]
	if i+1 >= len(line) || line[i+1] == ' ' || line[i+1] == d {
		return 0, false
	}
	if d == '_' && i > 0 && isIdentCont(line[i-1]) {
		return 0, false
	}
	for j := i + 1; j < len(line); j++ {
		switch line[j] {
		case '`':
			return 0, false
		case d:
			if line[j-1] == ' ' || (j+1 < len(line) && line[j+1] == d) {
				continue
			}
			if d == '_' && j+1 < len(line) && isIdentCont(line[j+1]) {
				continue
			}
			return j, true
		}
	}
	return 0, false
}

// linkLine is the ":N" line suffix of a file link's destination
// (path:12, path:12:3 or path#L12), or "" when it names none.
func linkLine(url string) string {
	if i := strings.LastIndex(url, "#L"); i >= 0 {
		url = url[:i] + ":" + url[i+2:]
	}
	i := strings.IndexByte(url, ':')
	for i >= 0 && i+1 < len(url) && (url[i+1] < '0' || url[i+1] > '9') {
		j := strings.IndexByte(url[i+1:], ':')
		if j < 0 {
			return ""
		}
		i += 1 + j
	}
	if i < 0 || i+1 >= len(url) {
		return ""
	}
	end := i + 1
	for end < len(url) && url[end] >= '0' && url[end] <= '9' {
		end++
	}
	return url[i:end]
}

// markdownLink parses an inline link [text](url) at line[i]; end is the
// index just past it. The destination may hold one level of parentheses.
func markdownLink(line string, i int) (text, url string, end int, ok bool) {
	close := strings.Index(line[i:], "](")
	if close <= 1 {
		return "", "", 0, false
	}
	text = line[i+1 : i+close]
	if strings.ContainsAny(text, "[]") {
		return "", "", 0, false
	}
	depth := 0
	for j := i + close + 2; j < len(line); j++ {
		switch line[j] {
		case ' ':
			return "", "", 0, false
		case '(':
			depth++
		case ')':
			if depth == 0 {
				url = line[i+close+2 : j]
				if url == "" {
					return "", "", 0, false
				}
				return text, url, j + 1, true
			}
			depth--
		}
	}
	return "", "", 0, false
}

// wrapInlineSpans wraps styled inline spans into display rows of width at most
// firstW (first line) and contW (continuation lines), keeping short inline code
// spans intact on one line when possible and hard-breaking overlong tokens.
func wrapInlineSpans(spans []inlineSpan, firstW, contW int) [][]inlineSpan {
	type atom struct {
		kind  inlineKind
		text  string
		space bool
	}
	var atoms []atom
	for _, sp := range spans {
		if sp.kind == spanCode {
			// Keep an entire inline code span atomic if it fits on a line;
			// otherwise split on whitespace so multi-word long code wraps cleanly.
			if fastStringWidth(sp.text) <= contW {
				atoms = append(atoms, atom{kind: spanCode, text: sp.text})
				continue
			}
		}
		// Split into alternating space / non-space runs so spacing is preserved.
		i := 0
		for i < len(sp.text) {
			isSp := sp.text[i] == ' ' || sp.text[i] == '\t'
			j := i + 1
			for j < len(sp.text) && (sp.text[j] == ' ' || sp.text[j] == '\t') == isSp {
				j++
			}
			txt := sp.text[i:j]
			if isSp {
				txt = " "
			}
			atoms = append(atoms, atom{kind: sp.kind, text: txt, space: isSp})
			i = j
		}
	}

	var rows [][]inlineSpan
	var cur []inlineSpan
	curW := 0
	limit := func() int {
		if len(rows) == 0 {
			return firstW
		}
		return contW
	}
	pushSpan := func(k inlineKind, txt string) {
		if txt == "" {
			return
		}
		if len(cur) > 0 && cur[len(cur)-1].kind == k {
			cur[len(cur)-1].text += txt
		} else {
			cur = append(cur, inlineSpan{kind: k, text: txt})
		}
		curW += fastStringWidth(txt)
	}
	flush := func() {
		// Trim trailing space on wrapped lines.
		for len(cur) > 0 {
			last := &cur[len(cur)-1]
			if last.kind != spanCode {
				trimmed := strings.TrimRight(last.text, " ")
				if trimmed == "" {
					cur = cur[:len(cur)-1]
					continue
				}
				last.text = trimmed
			}
			break
		}
		rows = append(rows, cur)
		cur = nil
		curW = 0
	}

	for _, a := range atoms {
		if a.space {
			if curW == 0 {
				continue
			}
			if curW+1 <= limit() {
				pushSpan(a.kind, " ")
			} else {
				flush()
			}
			continue
		}
		aw := fastStringWidth(a.text)
		lim := limit()
		if curW > 0 && curW+aw > lim {
			flush()
			lim = limit()
		}
		if aw <= lim {
			pushSpan(a.kind, a.text)
			continue
		}
		// Hard-break an overlong unbroken token (e.g. URL, file path, hash).
		chunks := breakLongWord(a.text, lim)
		for idx, ch := range chunks {
			if idx > 0 {
				flush()
			}
			pushSpan(a.kind, ch)
		}
	}
	if len(cur) > 0 || len(rows) == 0 {
		flush()
	}
	return rows
}

var goKeywords = map[string]bool{
	"func": true, "return": true, "if": true, "else": true, "for": true,
	"range": true, "var": true, "const": true, "type": true, "struct": true,
	"interface": true, "package": true, "import": true, "defer": true,
	"go": true, "select": true, "case": true, "switch": true, "default": true,
	"string": true, "int": true, "bool": true, "error": true, "nil": true,
	"true": true, "false": true, "def": true, "class": true, "let": true,
	"async": true, "await": true, "function": true,
}

// tintCodeLine applies ultra-fast, lightweight syntax tinting for comments,
// double-quoted strings, and common keywords.
func tintCodeLine(s *theme.Styles, line string) string {
	trimmed := strings.TrimSpace(line)
	if strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "#") {
		return s.Faint.Render(line)
	}
	var b strings.Builder
	i := 0
	n := len(line)
	for i < n {
		ch := line[i]
		if ch == '"' {
			j := i + 1
			for j < n {
				if line[j] == '\\' && j+1 < n {
					j += 2
					continue
				}
				if line[j] == '"' {
					j++
					break
				}
				j++
			}
			b.WriteString(s.CodeStr.Render(line[i:j]))
			i = j
			continue
		}
		if isIdentStart(ch) {
			j := i + 1
			for j < n && isIdentCont(line[j]) {
				j++
			}
			tok := line[i:j]
			switch {
			case goKeywords[tok]:
				b.WriteString(s.CodeKw.Render(tok))
			case j < n && line[j] == '(':
				b.WriteString(s.CodeFn.Render(tok))
			default:
				b.WriteString(s.Subtle.Render(tok))
			}
			i = j
			continue
		}
		j := i + 1
		for j < n && line[j] != '"' && !isIdentStart(line[j]) {
			j++
		}
		b.WriteString(s.Subtle.Render(line[i:j]))
		i = j
	}
	return b.String()
}

func isIdentStart(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_'
}

func isIdentCont(b byte) bool {
	return isIdentStart(b) || (b >= '0' && b <= '9')
}

// activityLine renders a collapsed run of tool calls/thoughts as a clean
// 1-line summary bar.
func activityLine(s *theme.Styles, run []engine.Message, w int) string {
	return activityBoxLine(s, run, w)
}

// activityBoxLine renders a collapsed run of tool calls/thoughts as a clean
// 1-line box ("▸ Worked for 12s · 3 tool calls     alt+o expand"), with no
// file/diff counts.
func activityBoxLine(s *theme.Styles, run []engine.Message, w int) string {
	return activityBoxLineWithKey(s, run, w, "alt+o")
}

func activityBoxLineWithKey(s *theme.Styles, run []engine.Message, w int, toggleKey string) string {
	var calls, fails, thoughts int
	var inFlight, inFlightSkill string
	var watching bool
	var firstAt, lastAt time.Time
	skills := runSkills(run)
	for _, msg := range run {
		if !msg.At.IsZero() {
			if firstAt.IsZero() || msg.At.Before(firstAt) {
				firstAt = msg.At
			}
			if msg.At.After(lastAt) {
				lastAt = msg.At
			}
		}
		if msg.Author == engine.AuthorThinking {
			thoughts++
		} else {
			calls++
			switch msg.ToolStatus {
			case engine.ToolFail:
				fails++
			case engine.ToolOK:
			default:
				if threadfold.WatchTool(msg.Tool) {
					watching = true
				} else {
					inFlight = msg.Content
					inFlightSkill = threadfold.SkillCallFromLabel(msg.Tool, msg.Detail, sanitize(msg.Content))
				}
			}
		}
	}
	if calls+thoughts == 0 {
		return ""
	}
	var parts []string
	if !firstAt.IsZero() && !lastAt.IsZero() {
		if sec := int(lastAt.Sub(firstAt).Seconds()); sec >= 1 {
			parts = append(parts, s.Subtle.Bold(true).Render("Worked for "+formatDurationCompact(sec)))
		}
	}
	if calls > 0 {
		parts = append(parts, s.Muted.Render(fmt.Sprintf("%d tool call%s", calls, plural(calls))))
	}
	if fails > 0 {
		parts = append(parts, s.Error.Render(fmt.Sprintf("%d failed", fails)))
	}
	if len(skills) > 0 {
		parts = append(parts, s.Info.Render("✦ "+threadfold.FormatSkills(skills)))
	}
	if thoughts > 0 && calls == 0 {
		parts = append(parts, s.Muted.Render(fmt.Sprintf("%d thought%s", thoughts, plural(thoughts))))
	}
	if watching {
		parts = append(parts, s.Info.Render("watching"))
	} else if inFlightSkill != "" {
		parts = append(parts, skillToolLineView(s, inFlightSkill, max(w-32, 12)))
	} else if inFlight != "" {
		parts = append(parts, toolLineView(s, sanitize(inFlight), max(w-32, 12)))
	}

	if toggleKey == "" {
		toggleKey = "alt+o"
	}
	left := " ▸ " + strings.Join(parts, s.Faint.Render(" · "))
	right := s.Faint.Render(toggleKey+" expand") + " "
	boxW := max(w-2, 12)
	innerW := max(boxW-1, 4)
	if ansi.StringWidth(left)+ansi.StringWidth(right)+1 > innerW {
		right = s.Faint.Render(toggleKey) + " "
	}
	if ansi.StringWidth(left)+ansi.StringWidth(right)+1 > innerW {
		right = ""
	}
	avail := max(innerW-ansi.StringWidth(right)-1, 6)
	left = ansi.Truncate(left, avail, "…")
	gap := max(innerW-ansi.StringWidth(left)-ansi.StringWidth(right), 1)
	bar := s.Border.Render("▎")
	return "  " + s.FillSunk(bar+left+strings.Repeat(" ", gap)+right, boxW)
}

// expandedActivityBoxWithKey renders an expanded run of tool calls & thoughts
// inside a clean framed surface ("▾ Live activity · 4 tool calls   alt+o collapse").
func expandedActivityBoxWithKey(s *theme.Styles, run []engine.Message, w int, toggleKey string) []string {
	var calls int
	for _, msg := range run {
		if msg.Author == engine.AuthorTool {
			calls++
		}
	}
	boxW := max(w-2, 16)
	innerW := max(boxW-2, 10)
	bdr := s.Border
	wrapRow := func(str string) string {
		return "  " + bdr.Render("│") + s.FillSunk(str, innerW) + bdr.Render("│")
	}

	skills := runSkills(run)
	title := "Activity"
	hLeft := " ▾ " + s.Subtle.Bold(true).Render(title)
	if calls > 0 {
		hLeft += s.Faint.Render(" · ") + s.Muted.Render(fmt.Sprintf("%d tool call%s", calls, plural(calls)))
	}
	if len(skills) > 0 {
		hLeft += s.Faint.Render(" · ") + s.Info.Render("✦ "+threadfold.FormatSkills(skills))
	}
	if toggleKey == "" {
		toggleKey = "alt+o"
	}
	hRight := s.Faint.Render(toggleKey+" collapse") + " "
	if ansi.StringWidth(hLeft)+ansi.StringWidth(hRight)+1 > innerW {
		hRight = s.Faint.Render(toggleKey) + " "
	}
	if ansi.StringWidth(hLeft)+ansi.StringWidth(hRight)+1 > innerW {
		hRight = ""
	}
	hLeft = ansi.Truncate(hLeft, max(innerW-ansi.StringWidth(hRight)-1, 6), "…")
	hGap := max(innerW-ansi.StringWidth(hLeft)-ansi.StringWidth(hRight), 1)
	out := []string{
		"  " + bdr.Render("╭"+strings.Repeat("─", innerW)+"╮"),
		wrapRow(hLeft + strings.Repeat(" ", hGap) + hRight),
	}

	for _, msg := range run {
		if msg.Author == engine.AuthorThinking {
			for _, l := range thinkingLines(s, msg.Content, max(innerW-2, 8), true) {
				if l != "" {
					out = append(out, wrapRow(" "+l))
				}
			}
			continue
		}
		lineW := max(innerW-5-subagentIndentW(msg.Parent), 8)
		var lineView string
		if sk := threadfold.SkillCallFromLabel(msg.Tool, msg.Detail, sanitize(msg.Content)); sk != "" {
			lineView = skillToolLineView(s, sk, lineW)
		} else {
			lineView = toolLineView(s, todoCallLabel(msg.Tool, sanitize(msg.Content), msg.ToolInput), lineW)
		}
		row := " " + subagentIndent(s, msg.Parent) + toolMarker(s, msg.Tool, msg.ToolStatus) + lineView
		out = append(out, wrapRow(row))
		for _, dl := range toolDiffLines(s, msg.Tool, msg.Detail, msg.Content, msg.ToolInput, msg.Parent, innerW) {
			out = append(out, wrapRow(dl))
		}
		for _, ol := range toolOutputLines(s, msg.ToolStatus, msg.ToolOutput, innerW, true) {
			out = append(out, wrapRow(ol))
		}
	}
	out = append(out, "  "+bdr.Render("╰"+strings.Repeat("─", innerW)+"╯"))
	return out
}

func objectiveLines(s *theme.Styles, o *domain.Objective, w int) []string {
	if o == nil {
		return nil
	}
	verbs := "/objective pause · stop · clear"
	switch {
	case o.State == domain.ObjectivePaused:
		verbs = "/objective resume · clear"
	case o.State.Settled():
		verbs = "/objective clear · or set a new one"
	}
	head := fmt.Sprintf("objective · %s · %d/%d turns · %s", o.State, o.Turns, domain.ObjectiveTurnCap, verbs)
	fit := func(t string) string {
		return ansi.Truncate(sanitize(strings.Join(strings.Fields(t), " ")), max(w-4, 8), "…")
	}
	lines := []string{s.Faint.Render(ansi.Truncate(head, max(w, 8), "…")), "  " + s.Base.Render(fit(o.Text))}
	if o.Check != "" {
		lines = append(lines, "  "+s.Subtle.Render(fit("check: "+o.Check)))
	}
	if o.Note != "" {
		lines = append(lines, "  "+s.Subtle.Render(fit("note: "+o.Note)))
	}
	return append(lines, "")
}

func queuedLines(s *theme.Styles, queued []string, w int) []string {
	if len(queued) == 0 {
		return nil
	}
	var out []string
	right := s.Faint.Render("alt+u undo") + " "
	for _, q := range queued {
		text := sanitize(strings.Join(strings.Fields(q), " "))
		left := "  " + s.Faint.Render("│") + " " + s.Subtle.Bold(true).Render("Queued: ") + s.Muted.Render(text)
		avail := max(w-ansi.StringWidth(right)-2, 10)
		left = ansi.Truncate(left, avail, "…")
		gap := max(w-ansi.StringWidth(left)-ansi.StringWidth(right), 1)
		out = append(out, s.FillSunk(left+strings.Repeat(" ", gap)+right, w))
	}
	return append(out, "")
}

func watchLines(s *theme.Styles, watches []string, w int) []string {
	if len(watches) == 0 {
		return nil
	}
	lines := []string{"  " + s.Info.Render("◎ watching")}
	for _, x := range watches {
		lines = append(lines, "    "+s.Muted.Render(ansi.Truncate(sanitize(x), max(w-6, 8), "…")))
	}
	return append(lines, "")
}

const thinkingTailLines = 3

func thinkingLines(s *theme.Styles, content string, w int, showOutput bool) []string {
	block := strings.Split(wrapText(sanitize(strings.TrimSpace(content)), max(w-4, 8)), "\n")
	label := "thinking"
	if !showOutput && len(block) > thinkingTailLines {
		label = fmt.Sprintf("thinking · %d more lines (alt+o)", len(block)-thinkingTailLines)
		block = block[len(block)-thinkingTailLines:]
	}
	lines := []string{s.Faint.Render(label)}
	for _, l := range block {
		lines = append(lines, "  "+s.Faint.Render(l))
	}
	return append(lines, "")
}

func isActivityMsg(msg engine.Message) bool {
	return msg.Author == engine.AuthorTool || msg.Author == engine.AuthorThinking
}

const (
	failTailLines     = 8
	expandedOutputCap = 24
)

func toolOutputLines(s *theme.Styles, status engine.ToolStatus, output string, w int, showOutput bool) []string {
	output = strings.TrimRight(output, "\r\n")
	if output == "" {
		return nil
	}
	if !showOutput && status != engine.ToolFail {
		return nil
	}
	body := strings.Split(wrapText(sanitize(output), max(w-8, 8)), "\n")
	style := s.Subtle
	if status == engine.ToolFail {
		style = s.Error
	}
	var prefix, suffix string
	switch {
	case !showOutput && len(body) > failTailLines:
		prefix = "…"
		body = body[len(body)-failTailLines:]
	case showOutput && len(body) > expandedOutputCap:
		more := len(body) - expandedOutputCap
		if status == engine.ToolFail {
			prefix = fmt.Sprintf("… %d earlier line%s", more, plural(more))
			body = body[len(body)-expandedOutputCap:]
		} else {
			suffix = fmt.Sprintf("… %d more line%s", more, plural(more))
			body = body[:expandedOutputCap]
		}
	}
	out := make([]string, 0, len(body)+2)
	if prefix != "" {
		out = append(out, "      "+s.Faint.Render(prefix))
	}
	for _, l := range body {
		out = append(out, "      "+style.Render(l))
	}
	if suffix != "" {
		out = append(out, "      "+s.Faint.Render(suffix))
	}
	return out
}

func subagentIndent(s *theme.Styles, parent string) string {
	if parent == "" {
		return ""
	}
	return s.Faint.Render("↳ ")
}

func subagentIndentW(parent string) int {
	if parent == "" {
		return 0
	}
	return 2
}

func toolMarker(s *theme.Styles, tool string, st engine.ToolStatus) string {
	switch st {
	case engine.ToolOK:
		return s.Success.Render("✓ ")
	case engine.ToolFail:
		return s.Error.Render("✗ ")
	default:
		if threadfold.WatchTool(tool) {
			return s.Info.Render("◎ ")
		}
		return s.Faint.Render("· ")
	}
}

func runSkills(run []engine.Message) []string {
	var out []string
	seen := map[string]bool{}
	for _, msg := range run {
		if msg.Author != engine.AuthorTool {
			continue
		}
		sk := threadfold.SkillCallFromLabel(msg.Tool, msg.Detail, sanitize(msg.Content))
		if sk == "" || seen[sk] {
			continue
		}
		seen[sk] = true
		out = append(out, sk)
	}
	return out
}

func skillToolLineView(s *theme.Styles, skill string, width int) string {
	return ansi.Truncate(s.Info.Render("✦ skill")+"  "+s.Muted.Render(skill), width, "…")
}

func toolLineView(s *theme.Styles, content string, width int) string {
	content = plainToolNames(content)
	name, detail, ok := strings.Cut(content, "  ")
	if !ok || name == "" || strings.Contains(name, " ") {
		return s.Faint.Render(ansi.Truncate(content, width, "…"))
	}
	return ansi.Truncate(s.Muted.Render(name)+"  "+s.Faint.Render(detail), width, "…")
}

var mcpToolPrefix = regexp.MustCompile(`\bmcp__[A-Za-z0-9_.-]+?__`)

func plainToolNames(line string) string {
	if !strings.Contains(line, "mcp__") {
		return line
	}
	return mcpToolPrefix.ReplaceAllString(line, "")
}

// errLines caps a wrapped error so it can't crowd out the transcript.
const errLines = 6

// wrapError wraps an error's full text to width instead of truncating it
// to one line.
func wrapError(msg string, w int) string {
	lines := strings.Split(wrapText("✗ "+sanitize(msg), w), "\n")
	if len(lines) > errLines {
		lines = append(lines[:errLines], "…")
	}
	return strings.Join(lines, "\n")
}

// fastStringWidth returns the terminal cell width of s using an O(n) zero-alloc
// fast path for printable ASCII (which has no escape sequences, tabs, wide
// runes, or grapheme clusters) and falls back to ansi.StringWidth otherwise.
func fastStringWidth(s string) int {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] >= 0x7f {
			return ansi.StringWidth(s)
		}
	}
	return len(s)
}

// wrapText wraps text to width on word boundaries (ANSI-safe), preserving
// leading indentation and internal spacing, and hard-breaking any single
// unbroken token wider than width so callers never overflow.
func wrapText(text string, width int) string {
	if width < 1 {
		width = 1
	}
	var out []string
	var line strings.Builder
	for _, para := range strings.Split(text, "\n") {
		if para == "" {
			out = append(out, "")
			continue
		}
		para = strings.ReplaceAll(para, "\t", "    ")
		line.Reset()
		lineW := 0
		trimmedLeft := strings.TrimLeft(para, " ")
		lead := para[:len(para)-len(trimmedLeft)]
		if trimmedLeft == "" {
			out = append(out, strings.TrimRight(lead, " "))
			continue
		}
		if leadW := fastStringWidth(lead); leadW < width {
			line.WriteString(lead)
			lineW = leadW
		}
		i := 0
		pendingSpace := ""
		for i < len(trimmedLeft) {
			if trimmedLeft[i] == ' ' {
				j := i + 1
				for j < len(trimmedLeft) && trimmedLeft[j] == ' ' {
					j++
				}
				pendingSpace = trimmedLeft[i:j]
				i = j
				continue
			}
			j := i + 1
			for j < len(trimmedLeft) && trimmedLeft[j] != ' ' {
				j++
			}
			word := trimmedLeft[i:j]
			i = j
			ww := fastStringWidth(word)
			sw := len(pendingSpace)
			if ww > width {
				if lineW > 0 && strings.TrimSpace(line.String()) != "" {
					out = append(out, strings.TrimRight(line.String(), " "))
					line.Reset()
				}
				pendingSpace = ""
				chunks := breakLongWord(word, width)
				out = append(out, chunks[:len(chunks)-1]...)
				last := chunks[len(chunks)-1]
				line.WriteString(last)
				lineW = fastStringWidth(last)
				continue
			}
			if lineW == 0 {
				line.WriteString(word)
				lineW = ww
			} else if strings.TrimSpace(line.String()) == "" && lineW+ww <= width {
				line.WriteString(word)
				lineW += ww
			} else if lineW+sw+ww <= width {
				line.WriteString(pendingSpace)
				line.WriteString(word)
				lineW += sw + ww
			} else {
				out = append(out, strings.TrimRight(line.String(), " "))
				line.Reset()
				line.WriteString(word)
				lineW = ww
			}
			pendingSpace = ""
		}
		out = append(out, line.String())
	}
	return strings.Join(out, "\n")
}

func breakLongWord(word string, width int) []string {
	if width < 1 {
		width = 1
	}
	// Fast path for printable ASCII: slice directly without per-rune allocation
	// or UAX#29 grapheme scanning.
	ascii := true
	for i := 0; i < len(word); i++ {
		if word[i] < 0x20 || word[i] >= 0x7f {
			ascii = false
			break
		}
	}
	if ascii {
		if len(word) <= width {
			return []string{word}
		}
		out := make([]string, 0, (len(word)+width-1)/width)
		for len(word) > width {
			out = append(out, word[:width])
			word = word[width:]
		}
		if len(word) > 0 {
			out = append(out, word)
		}
		return out
	}
	if ansi.StringWidth(word) <= width {
		return []string{word}
	}
	var out []string
	var cur strings.Builder
	curW := 0
	rest := word
	for len(rest) > 0 {
		cluster, rw := ansi.FirstGraphemeCluster(rest, ansi.GraphemeWidth)
		if cluster == "" {
			break
		}
		if curW > 0 && curW+rw > width {
			out = append(out, cur.String())
			cur.Reset()
			curW = 0
		}
		cur.WriteString(cluster)
		curW += rw
		rest = rest[len(cluster):]
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}
