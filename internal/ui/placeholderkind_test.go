package ui

import (
	"strings"
	"testing"
)

// placeholderVerbs pulls the example verbs out of a placeholder's
// "(a, b, c…)" list, so the assertion is against what the line actually
// says rather than a copy of it kept in the test.
func placeholderVerbs(t *testing.T, s string) []string {
	t.Helper()
	// under the sigil rule the placeholder advertises the sigil itself, so
	// the examples are "/verb" tokens rather than a parenthesised list.
	var out []string
	for _, f := range strings.Fields(s) {
		if !strings.HasPrefix(f, "/") {
			continue
		}
		v := strings.TrimSuffix(strings.TrimSuffix(f, "…"), ",")
		v = strings.TrimSuffix(strings.TrimSpace(v), "…")
		if v = strings.TrimPrefix(v, "/"); v != "" {
			out = append(out, v)
		}
	}
	if len(out) == 0 {
		t.Fatalf("placeholder names no example verbs: %q", s)
	}
	return out
}
