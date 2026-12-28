package engine

import (
	"reflect"
	"testing"
)

func TestNormalizeOwns(t *testing.T) {
	got := normalizeOwns([]string{
		" ./internal/engine/swarm.go ",
		"internal/ui/",
		"internal\\web\\**",
		"internal/ui/**",
		"",
		".",
		"/internal/engine/swarm.go",
	})
	want := []string{
		"internal/engine/swarm.go",
		"internal/ui/**",
		"internal/web/**",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("normalizeOwns = %v, want %v", got, want)
	}
}

func TestMatchesOwns(t *testing.T) {
	cases := []struct {
		path     string
		patterns []string
		want     bool
	}{
		{"internal/engine/swarm.go", []string{"internal/engine/swarm.go"}, true},
		{"./internal/engine/swarm.go", []string{"internal/engine/swarm.go"}, true},
		{"internal/engine/owns.go", []string{"internal/engine/swarm.go"}, false},
		{"internal/ui/swarmview.go", []string{"internal/ui/"}, true},
		{"internal/ui/sub/view.go", []string{"internal/ui/"}, true},
		{"internal/ui/sub/view.go", []string{"internal/ui/**"}, true},
		{"internal/ui/sub/view.go", []string{"internal/ui/*.go"}, false},
		{"internal/ui/view.go", []string{"internal/ui/*.go"}, true},
		{"internal/ui/view.js", []string{"internal/ui/*.go"}, false},
		{"swarm_test.go", []string{"**/*_test.go"}, true},
		{"internal/engine/swarm_test.go", []string{"**/*_test.go"}, true},
		{"internal/engine/swarm.go", []string{"**/*_test.go"}, false},
		{"internal/swarm.go", []string{"internal/**/swarm.go"}, true},
		{"internal/engine/swarm.go", []string{"internal/**/swarm.go"}, true},
		{"internal/a/b/c.go", []string{"internal/a/?/c.go"}, true},
		{"internal/a/bc/c.go", []string{"internal/a/?/c.go"}, false},
		{"", []string{"**"}, false},
		{"internal/ui/view.go", nil, false},
	}
	for _, tc := range cases {
		if got := matchesOwns(tc.path, tc.patterns); got != tc.want {
			t.Errorf("matchesOwns(%q, %v) = %v, want %v", tc.path, tc.patterns, got, tc.want)
		}
	}
}

func TestOwnsOverlap(t *testing.T) {
	cases := []struct {
		name string
		a, b []string
		want bool
	}{
		{"exact same", []string{"internal/engine/swarm.go"}, []string{"internal/engine/swarm.go"}, true},
		{"exact diff", []string{"internal/engine/swarm.go"}, []string{"internal/engine/owns.go"}, false},
		{"dir prefix vs file", []string{"internal/ui/"}, []string{"internal/ui/swarmview.go"}, true},
		{"dir glob vs file", []string{"internal/ui/**"}, []string{"internal/ui/sub/a.go"}, true},
		{"disjoint dirs", []string{"internal/ui/**"}, []string{"internal/web/**"}, false},
		{"glob vs file match", []string{"internal/engine/*.go"}, []string{"internal/engine/swarm.go"}, true},
		{"glob vs file miss", []string{"internal/engine/*.go"}, []string{"internal/engine/README.md"}, false},
		{"two globs overlap", []string{"internal/engine/*_test.go"}, []string{"internal/engine/swarm*.go"}, true},
		{"two globs disjoint", []string{"internal/engine/*.go"}, []string{"internal/engine/*.md"}, false},
		{"root glob vs nested glob", []string{"*.go"}, []string{"internal/*.go"}, false},
		{"doublestar vs nested", []string{"**/*.go"}, []string{"internal/engine/swarm.go"}, true},
		{"doublestar vs md", []string{"**/*.go"}, []string{"docs/DESIGN.md"}, false},
		{"zero-segment doublestar", []string{"a/**/b"}, []string{"a/b"}, true},
		{"question mark overlap", []string{"a/?.go"}, []string{"a/b.go"}, true},
		{"question mark miss", []string{"a/?.go"}, []string{"a/bc.go"}, false},
		{"empty slice", nil, []string{"internal/ui/**"}, false},
		{"prefix name non-overlap", []string{"internal/ui/"}, []string{"internal/ui-extra/a.go"}, false},
		{"sibling star disjoint", []string{"*a"}, []string{"*b"}, false},
		{"sibling star overlap", []string{"a*"}, []string{"a*b"}, true},
	}
	for _, tc := range cases {
		pa, pb, got := ownsOverlap(tc.a, tc.b)
		if got != tc.want {
			t.Errorf("%s: ownsOverlap(%v, %v) = (%q, %q, %v), want %v", tc.name, tc.a, tc.b, pa, pb, got, tc.want)
		}
		if got && (pa == "" || pb == "") {
			t.Errorf("%s: expected non-empty overlapping patterns, got (%q, %q)", tc.name, pa, pb)
		}
	}
}
