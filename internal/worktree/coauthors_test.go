package worktree

import (
	"testing"
)

// useCoAuthors names co-authors for one test and none after it.
func useCoAuthors(t *testing.T, list ...string) {
	t.Helper()
	_ = UseCoAuthors(list)
	t.Cleanup(func() { _ = UseCoAuthors(nil) })
}

const (
	ada   = "Ada Lovelace <ada@example.com>"
	grace = "Grace Hopper <grace@example.com>"
)

func TestWithCoAuthors(t *testing.T) {
	if got := WithCoAuthors("feat: x"); got != "feat: x" {
		t.Fatalf("with none configured = %q", got)
	}
	useCoAuthors(t, ada, grace)
	both := "Co-authored-by: " + ada + "\nCo-authored-by: " + grace
	for _, tc := range []struct{ name, in, want string }{
		{"a subject alone", "feat: x", "feat: x\n\n" + both},
		{"a body", "feat: x\n\n- why\n", "feat: x\n\n- why\n\n" + both},
		{"an existing trailer block", "feat: x\n\n- why\n\nSigned-off-by: A <a@b.c>", "feat: x\n\n- why\n\nSigned-off-by: A <a@b.c>\n" + both},
		{"one already there", "feat: x\n\nco-authored-by: " + ada, "feat: x\n\nco-authored-by: " + ada + "\nCo-authored-by: " + grace},
		{"both already there", "feat: x\n\n" + both + "\n", "feat: x\n\n" + both + "\n"},
		{"a blank message", "  \n", "  \n"},
	} {
		if got := WithCoAuthors(tc.in); got != tc.want {
			t.Errorf("%s: WithCoAuthors(%q) = %q, want %q", tc.name, tc.in, got, tc.want)
		}
	}
}
