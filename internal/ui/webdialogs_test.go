package ui

import (
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/morphis/gummi/internal/domain"
)

// A budget longer than the terminal's input takes is refused, not cut to
// fit: 123456789 saved as 12345678 would be a different answer from the
// one the person gave.
func TestAWebBudgetTooLongIsRefusedNotTruncated(t *testing.T) {
	got := -1
	d := newEnvelopeDialog(domain.Feature{ID: "FD-001"}, func(to int) tea.Cmd { got = to; return nil })
	n := 123456789
	res := d.webAnswer(nil, &webInput{number: &n})
	if got != -1 || res.refused == "" {
		t.Errorf("asked for %d: set %d, refused %q — want it refused and nothing set", n, got, res.refused)
	}
}

func repeatStr(s string, n int) string {
	out := ""
	for range n {
		out += s
	}
	return out
}

func trimSpace(s string) string {
	for len(s) > 0 && (s[len(s)-1] == ' ' || s[len(s)-1] == '\n') {
		s = s[:len(s)-1]
	}
	return s
}
