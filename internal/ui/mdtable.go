package ui

import (
	"strings"

	"github.com/morphis/gummi/internal/ui/theme"
)

// GFM pipe-table support for agent messages: detection (mdTableAt) and
// rendering (renderMDTable). renderProseWithCode calls mdTableAt on every
// non-code line; everything else lives here.

type mdAlign int

const (
	alignLeft mdAlign = iota
	alignCenter
	alignRight
)

type mdTable struct {
	header []string
	align  []mdAlign
	rows   [][]string
}

// mdMinCol is the narrowest column worth drawing; below it the table falls
// back to the stacked "key: value" layout.
const mdMinCol = 4

// splitTableRow splits a row on unescaped pipes outside inline code. `\|` is
// unescaped to `|`. One leading and one trailing pipe are optional.
func splitTableRow(line string) []string {
	line = strings.TrimSpace(line)
	var cells []string
	var cur strings.Builder
	inCode := false
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case c == '\\' && i+1 < len(line) && line[i+1] == '|':
			cur.WriteByte('|')
			i++
		case c == '`':
			inCode = !inCode
			cur.WriteByte(c)
		case c == '|' && !inCode:
			cells = append(cells, cur.String())
			cur.Reset()
		default:
			cur.WriteByte(c)
		}
	}
	cells = append(cells, cur.String())
	if len(cells) > 0 && strings.TrimSpace(cells[0]) == "" && strings.HasPrefix(line, "|") {
		cells = cells[1:]
	}
	if n := len(cells); n > 0 && strings.TrimSpace(cells[n-1]) == "" && strings.HasSuffix(line, "|") && !strings.HasSuffix(line, `\|`) {
		cells = cells[:n-1]
	}
	for i := range cells {
		cells[i] = strings.TrimSpace(cells[i])
	}
	return cells
}

func parseTableSeparator(line string) ([]mdAlign, bool) {
	if !strings.Contains(line, "-") || !strings.Contains(line, "|") {
		return nil, false
	}
	cells := splitTableRow(line)
	if len(cells) == 0 {
		return nil, false
	}
	al := make([]mdAlign, len(cells))
	for i, c := range cells {
		l, r := strings.HasPrefix(c, ":"), strings.HasSuffix(c, ":")
		core := strings.Trim(c, ":")
		if core == "" || strings.Trim(core, "-") != "" {
			return nil, false
		}
		switch {
		case l && r:
			al[i] = alignCenter
		case r:
			al[i] = alignRight
		}
	}
	return al, true
}

// mdTableAt reports a GFM table starting at lines[i] and the index after its
// last row.
func mdTableAt(lines []string, i int) (mdTable, int, bool) {
	if i+1 >= len(lines) || !strings.Contains(lines[i], "|") {
		return mdTable{}, i, false
	}
	al, ok := parseTableSeparator(lines[i+1])
	if !ok {
		return mdTable{}, i, false
	}
	head := splitTableRow(lines[i])
	if len(head) != len(al) {
		return mdTable{}, i, false
	}
	t := mdTable{header: head, align: al}
	j := i + 2
	for ; j < len(lines); j++ {
		l := strings.TrimSpace(lines[j])
		if l == "" || !strings.Contains(l, "|") || strings.HasPrefix(l, "```") {
			break
		}
		row := splitTableRow(l)
		for len(row) < len(al) {
			row = append(row, "")
		}
		t.rows = append(t.rows, row[:len(al)])
	}
	return t, j, true
}

func spansWidth(spans []inlineSpan) int {
	n := 0
	for _, sp := range spans {
		n += fastStringWidth(sp.text)
	}
	return n
}

// cellWidth is the natural (unwrapped) width of a cell.
func cellWidth(c string) int { return spansWidth(parseInlineSpans(c)) }

// longestWord is the width of the longest unbreakable run, used as a soft
// floor so columns do not shrink below a readable word when avoidable.
func longestWord(c string) int {
	m := 0
	for _, w := range strings.Fields(c) {
		m = max(m, fastStringWidth(strings.ReplaceAll(w, "`", "")))
	}
	return m
}

// tableColumnWidths returns content widths fitting budget, or nil when the
// columns cannot be at least mdMinCol wide.
func tableColumnWidths(t mdTable, budget int) []int {
	n := len(t.header)
	if budget < n*mdMinCol {
		return nil
	}
	nat := make([]int, n)
	for c := 0; c < n; c++ {
		nat[c] = max(cellWidth(t.header[c]), 1)
		for _, r := range t.rows {
			nat[c] = max(nat[c], cellWidth(r[c]))
		}
	}
	sum := 0
	for _, v := range nat {
		sum += v
	}
	if sum <= budget {
		return nat
	}
	// Floors: the longest word of each column so words stay whole, unless
	// that alone cannot fit, then the bare minimum.
	floor := make([]int, n)
	fsum := 0
	for c := range floor {
		lw := longestWord(t.header[c])
		for _, r := range t.rows {
			lw = max(lw, longestWord(r[c]))
		}
		floor[c] = min(max(lw, mdMinCol), nat[c])
		fsum += floor[c]
	}
	if fsum > budget {
		for c := range floor {
			floor[c] = min(mdMinCol, nat[c])
		}
	}
	w := make([]int, n)
	for c := range w {
		w[c] = min(max(nat[c]*budget/sum, floor[c]), nat[c])
	}
	total := func() int {
		s := 0
		for _, v := range w {
			s += v
		}
		return s
	}
	for total() > budget {
		wi := -1
		for c := range w {
			if w[c] > floor[c] && (wi < 0 || w[c] > w[wi]) {
				wi = c
			}
		}
		if wi < 0 {
			break
		}
		w[wi]--
	}
	// Hand leftover space to columns still narrower than their natural width.
	for total() < budget {
		grown := false
		for c := range w {
			if w[c] < nat[c] && total() < budget {
				w[c]++
				grown = true
			}
		}
		if !grown {
			break
		}
	}
	return w
}

func renderSpanRow(s *theme.Styles, row []inlineSpan, bold bool) string {
	var b strings.Builder
	for _, sp := range row {
		b.WriteString(renderSpan(s, sp, bold))
	}
	return b.String()
}

func alignPad(s *theme.Styles, styled string, textW, cw int, a mdAlign) string {
	gap := max(cw-textW, 0)
	l, r := 0, gap
	switch a {
	case alignRight:
		l, r = gap, 0
	case alignCenter:
		l = gap / 2
		r = gap - l
	}
	return s.Subtle.Render(strings.Repeat(" ", l)) + styled + s.Subtle.Render(strings.Repeat(" ", r))
}

// renderMDTable draws t within w columns (including the 2-column indent).
func renderMDTable(s *theme.Styles, t mdTable, w int) []string {
	n := len(t.header)
	avail := max(w-2, 8)
	// Frame: n+1 borders and 2 pad columns per cell.
	widths := tableColumnWidths(t, avail-(n+1)-2*n)
	if widths == nil {
		return renderStackedTable(s, t, avail)
	}
	bdr := func(txt string) string { return s.Separator.Render(txt) }
	rule := func(l, m, r string) string {
		var b strings.Builder
		b.WriteString("  " + bdr(l))
		for c, cw := range widths {
			b.WriteString(bdr(strings.Repeat("─", cw+2)))
			if c < n-1 {
				b.WriteString(bdr(m))
			}
		}
		b.WriteString(bdr(r))
		return b.String()
	}
	renderRow := func(cells []string, bold bool) []string {
		wrapped := make([][][]inlineSpan, n)
		h := 1
		for c := range cells {
			wrapped[c] = wrapInlineSpans(parseInlineSpans(cells[c]), widths[c], widths[c])
			h = max(h, len(wrapped[c]))
		}
		out := make([]string, h)
		for ln := 0; ln < h; ln++ {
			var b strings.Builder
			b.WriteString("  " + bdr("│"))
			for c := 0; c < n; c++ {
				var rowSpans []inlineSpan
				if ln < len(wrapped[c]) {
					rowSpans = wrapped[c][ln]
				}
				b.WriteString(s.Subtle.Render(" "))
				b.WriteString(alignPad(s, renderSpanRow(s, rowSpans, bold), spansWidth(rowSpans), widths[c], t.align[c]))
				b.WriteString(s.Subtle.Render(" "))
				b.WriteString(bdr("│"))
			}
			out[ln] = b.String()
		}
		return out
	}
	out := []string{rule("┌", "┬", "┐")}
	out = append(out, renderRow(t.header, true)...)
	out = append(out, rule("├", "┼", "┤"))
	for _, r := range t.rows {
		out = append(out, renderRow(r, false)...)
	}
	out = append(out, rule("└", "┴", "┘"))
	return out
}

// renderStackedTable is the narrow-terminal fallback: one block of
// "header: value" lines per row, rows separated by a thin rule.
func renderStackedTable(s *theme.Styles, t mdTable, avail int) []string {
	var out []string
	sep := "  " + s.Separator.Render(strings.Repeat("─", max(avail, 1)))
	for ri, r := range t.rows {
		if ri > 0 {
			out = append(out, sep)
		}
		for c, cell := range r {
			hdrSpans := parseInlineSpans(t.header[c])
			for i := range hdrSpans {
				if hdrSpans[i].kind == spanPlain {
					hdrSpans[i].kind = spanBold
				}
			}
			hdrSpans = append(hdrSpans, inlineSpan{kind: spanBold, text: ": "})
			spans := append(hdrSpans, parseInlineSpans(cell)...)
			for i, row := range wrapInlineSpans(spans, max(avail-0, 8), max(avail-2, 8)) {
				pre := "  "
				if i > 0 {
					pre = "    "
				}
				out = append(out, pre+renderSpanRow(s, row, false))
			}
		}
	}
	if len(t.rows) == 0 {
		spans := parseInlineSpans(strings.Join(t.header, " | "))
		for i, row := range wrapInlineSpans(spans, max(avail, 8), max(avail-2, 8)) {
			pre := "  "
			if i > 0 {
				pre = "    "
			}
			out = append(out, pre+renderSpanRow(s, row, true))
		}
	}
	return out
}
