package ui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/morphis/gummi/internal/ui/theme"
)

func proseRows(text string, w int) []string {
	s := theme.New(theme.GummiDark())
	var rows []string
	for _, l := range renderProseWithCode(s, text, w) {
		rows = append(rows, strings.TrimRight(ansi.Strip(l), " "))
	}
	return rows
}

// A model that hard-wraps its prose (codex often does) must rewrap to the
// thread's width, not keep its own line ends as ragged short rows.
func TestProseJoinsSoftLineBreaks(t *testing.T) {
	got := proseRows("one two three\nfour five six\nseven", 80)
	if len(got) != 1 || got[0] != "  one two three four five six seven" {
		t.Errorf("rows = %q", got)
	}
	// Hard breaks, blocks and blank lines still end a line.
	got = proseRows("a  \nb\\\nc\n# Head\nd\n- e\n  f\n- g\n---\nh\n\ni", 80)
	want := []string{"  a", "  b", "  c", "  Head", "  d", "  - e f", "  - g", "", "  h", "", "  i"}
	if len(got) != len(want) {
		t.Fatalf("rows = %q, want %q", got, want)
	}
	for i := range want {
		if i == 7 {
			if !strings.Contains(got[i], "───") {
				t.Errorf("row %d = %q, want a rule", i, got[i])
			}
			continue
		}
		if got[i] != want[i] {
			t.Errorf("row %d = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestProseQuoteKeepsBarWhenWrapped(t *testing.T) {
	got := proseRows("> one two three four\n> five six", 16)
	for _, r := range got {
		if !strings.HasPrefix(r, "  │ ") {
			t.Errorf("row %q lost the quote bar (rows %q)", r, got)
		}
	}
	if strings.Contains(strings.Join(got, " "), ">") {
		t.Errorf("quote marker leaked: %q", got)
	}
}

func TestProseInlineMarkup(t *testing.T) {
	cases := map[string]string{
		"see [codex.go](/a/b/codex.go:319) now":    "see codex.go:319 now",
		"see [codex.go:12](/a/codex.go:12) now":    "see codex.go:12 now",
		"see [x.go](/a/x.go#L7) now":               "see x.go:7 now",
		"see [file](/a/notes.md) now":              "see file now",
		"read [the docs](https://x.io/d) now":      "read the docs (https://x.io/d) now",
		"go to [https://x.io](https://x.io) now":   "go to https://x.io now",
		"*it* and _em_ and ~~gone~~ and __b__":     "it and em and gone and b",
		"snake_case_name and 2 * 3 * 4 stay as is": "snake_case_name and 2 * 3 * 4 stay as is",
		"a [bracket] and (paren) stay":             "a [bracket] and (paren) stay",
	}
	for in, want := range cases {
		got := proseRows(in, 200)
		if len(got) != 1 || got[0] != "  "+want {
			t.Errorf("%q → %q, want %q", in, got, want)
		}
	}
}
