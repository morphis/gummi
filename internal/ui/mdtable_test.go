package ui

import (
	"strings"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/exp/golden"

	"github.com/morphis/gummi/internal/ui/theme"
)

const mdTableSample = "Here is a comparison:\n\n" +
	"| Name | Qty | Notes |\n" +
	"|:-----|----:|:-----:|\n" +
	"| **apple** | 3 | uses `a \\| b` in code and a long description that needs to wrap when narrow |\n" +
	"| pear | 12 | escaped \\| pipe |\n" +
	"| `x|y` | 7 | pipe inside code |\n\n" +
	"```\n| not | a table |\n|-----|---------|\n```\n\nDone."

func TestSplitTableRow(t *testing.T) {
	cases := map[string][]string{
		"| a | b |":      {"a", "b"},
		"a | b":          {"a", "b"},
		`| a \| b | c |`: {"a | b", "c"},
		"| `x|y` | z |":  {"`x|y`", "z"},
		"| a | |":        {"a", ""},
	}
	for in, want := range cases {
		got := splitTableRow(in)
		if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
			t.Errorf("splitTableRow(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMDTableDetection(t *testing.T) {
	if _, _, ok := mdTableAt([]string{"a | b", "just text"}, 0); ok {
		t.Error("no separator should not be a table")
	}
	if _, _, ok := mdTableAt([]string{"| a | b |", "|---|"}, 0); ok {
		t.Error("column count mismatch should not be a table")
	}
	tb, next, ok := mdTableAt([]string{"| a | b |", "|:--|--:|", "| 1 | 2 |", "", "x"}, 0)
	if !ok || next != 3 || len(tb.rows) != 1 || tb.align[0] != alignLeft || tb.align[1] != alignRight {
		t.Errorf("bad parse: %+v next=%d ok=%v", tb, next, ok)
	}
}

func TestMDTableFencedNotRendered(t *testing.T) {
	s := theme.New(theme.GummiDark())
	out := ansi.Strip(strings.Join(renderProseWithCode(s, mdTableSample, 80), "\n"))
	if !strings.Contains(out, "│ | not | a table |") && !strings.Contains(out, "| not | a table |") {
		t.Errorf("fenced pipes should stay as code:\n%s", out)
	}
	if strings.Count(out, "┌") != 1 {
		t.Errorf("want exactly one rendered table:\n%s", out)
	}
}

func TestMDTableWidths(t *testing.T) {
	s := theme.New(theme.GummiDark())
	for _, w := range []int{120, 80, 60, 40, 30, 20, 12} {
		for i, l := range renderProseWithCode(s, mdTableSample, w) {
			if gw := ansi.StringWidth(l); gw > w {
				t.Errorf("w=%d line %d overflows (%d): %q", w, i, gw, ansi.Strip(l))
			}
		}
	}
	// Stacked fallback at very narrow width.
	out := ansi.Strip(strings.Join(renderProseWithCode(s, mdTableSample, 16), "\n"))
	if strings.Contains(out, "┌") || !strings.Contains(out, "Name: ") {
		t.Errorf("want stacked layout at w=16:\n%s", out)
	}
}

func TestMDTableAlignmentAndInline(t *testing.T) {
	s := theme.New(theme.GummiDark())
	lines := renderMDTable(s, mdTable{
		header: []string{"L", "R", "C"},
		align:  []mdAlign{alignLeft, alignRight, alignCenter},
		rows:   [][]string{{"a", "b", "c"}, {"aaaa", "bbbb", "cccc"}},
	}, 80)
	plain := ansi.Strip(strings.Join(lines, "\n"))
	if !strings.Contains(plain, "│ a    │    b │  c   │") {
		t.Errorf("alignment wrong:\n%s", plain)
	}
	joined := strings.Join(renderProseWithCode(s, mdTableSample, 80), "\n")
	if !strings.Contains(joined, s.CodeInline.Render("a | b")) || !strings.Contains(joined, s.Base.Bold(true).Render("apple")) {
		t.Error("inline code/bold styling lost in cells")
	}
}

func TestMDTableGolden(t *testing.T) {
	s := theme.New(theme.GummiDark())
	for _, w := range []int{120, 80, 40} {
		w := w
		t.Run(itoa(w), func(t *testing.T) {
			out := ansi.Strip(strings.Join(renderProseWithCode(s, mdTableSample, w), "\n"))
			golden.RequireEqual(t, []byte(out+"\n"))
		})
	}
}

// Tables must never drop to BgBase inside the BgPanel main area.
func TestMDTableNoBgBase(t *testing.T) {
	s := theme.New(theme.GummiDark())
	rb, gb, bb, _ := s.Theme.BgBase.RGBA()
	for _, w := range []int{120, 80, 40, 16} {
		lines := renderProseWithCode(s, mdTableSample, w)
		for i := range lines {
			lines[i] = s.FillPanel(lines[i], w)
		}
		buf := uv.NewScreenBuffer(w, len(lines))
		uv.NewStyledString(strings.Join(lines, "\n")).Draw(&buf, buf.Bounds())
		for y := range lines {
			for x := 0; x < w; x++ {
				c := buf.CellAt(x, y)
				if c == nil || c.Style.Bg == nil {
					continue
				}
				r, g, b, _ := c.Style.Bg.RGBA()
				if r == rb && g == gb && b == bb {
					t.Fatalf("w=%d (%d,%d) uses BgBase", w, x, y)
				}
			}
		}
	}
}
