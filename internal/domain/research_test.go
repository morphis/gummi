package domain

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/exp/golden"
)

func TestNewResearchID(t *testing.T) {
	cases := []struct {
		n    int
		want SessionID
		err  bool
	}{
		{7, "RS-007", false},
		{1000, "RS-1000", false},
		{0, "", true},
	}
	for _, c := range cases {
		got, err := NewID(KindResearch, c.n)
		if (err != nil) != c.err {
			t.Errorf("NewID(research, %d) error = %v, want err=%v", c.n, err, c.err)
			continue
		}
		if got != c.want {
			t.Errorf("NewID(research, %d) = %q, want %q", c.n, got, c.want)
		}
	}
}

func researchSession() Session {
	now := time.Now()
	return Session{
		ID: "RS-007", Num: 7, Kind: KindResearch, Title: "Widget perf",
		OneLiner: "study", Slug: "my-topic", Stage: StagePlan,
		CreatedAt: now, UpdatedAt: now,
	}
}

func TestResearchArtifactPath(t *testing.T) {
	f := researchSession()
	if got := f.ArtifactPath(); got != ".gummi/research/RS-007-my-topic.md" {
		t.Errorf("research ArtifactPath = %q", got)
	}
}

func TestResearchValidate(t *testing.T) {
	f := researchSession()
	if err := f.Validate(); err != nil {
		t.Fatalf("valid research session rejected: %v", err)
	}
	mutations := map[string]func(*Session){
		"unknown kind":    func(f *Session) { f.Kind = "shipping" },
		"id/num mismatch": func(f *Session) { f.Num = 99 },
		"empty title":     func(f *Session) { f.Title = "  " },
		"bad slug":        func(f *Session) { f.Slug = "../evil" },
		"invalid stage":   func(f *Session) { f.Stage = "shipping" },
		"neg envelope":    func(f *Session) { f.Budget.Envelope = -1 },
	}
	for name, mut := range mutations {
		g := researchSession()
		mut(&g)
		if err := g.Validate(); err == nil {
			t.Errorf("%s: Validate() = nil, want error", name)
		}
	}
}

// TestResearchIDDistinct locks the shared monotonic counter: RS ids draw
// the same number space as FD/BG, so RS-NNN never collides with FD-NNN or
// BG-NNN for the same n.
func TestResearchIDDistinct(t *testing.T) {
	for _, n := range []int{1, 7, 42} {
		r, err1 := NewID(KindResearch, n)
		f, err2 := NewID(KindFeature, n)
		b, err3 := NewID(KindBug, n)
		if err1 != nil || err2 != nil || err3 != nil {
			t.Fatalf("NewID(%d) errored: %v %v %v", n, err1, err2, err3)
		}
		ids := []SessionID{r, f, b}
		for i := 0; i < len(ids); i++ {
			for j := i + 1; j < len(ids); j++ {
				if ids[i] == ids[j] {
					t.Errorf("ids %q and %q collide for n=%d", ids[i], ids[j], n)
				}
			}
		}
	}
}

// renderResearchSurface renders a research session's domain surface so the
// new kind, prefix, artifact home, stage set, and superstate are reviewable
// as a golden.
func renderResearchSurface(f Session) string {
	var b strings.Builder
	fmt.Fprintf(&b, "kind: %s\n", f.Kind)
	fmt.Fprintf(&b, "id: %s\n", f.ID)
	fmt.Fprintf(&b, "prefix: %s\n", f.ID.Kind().prefix())
	fmt.Fprintf(&b, "artifact: %s\n", f.ArtifactPath())
	fmt.Fprintf(&b, "stages: %s %s\n", StagePlan, StagePlan)
	fmt.Fprintf(&b, "superstate: %s\n", f.Stage.SuperState())
	return b.String()
}

func TestResearchKindSurface(t *testing.T) {
	f := researchSession()
	golden.RequireEqual(t, []byte(renderResearchSurface(f)))
}

// TestModeOnlyOnResearch: Validate refuses a mode stored on a kind that
// has no second contract, so no reader has to know to ignore one.
func TestModeOnlyOnResearch(t *testing.T) {
	diag := &Session{
		ID: "RS-004", Num: 4, Kind: KindResearch, Mode: ModeDiagnosis,
		Title: "why", Slug: "why", Stage: StageTodo,
	}
	if err := diag.Validate(); err != nil {
		t.Fatalf("a diagnosis session should validate: %v", err)
	}
	if !diag.IsDiagnosis() {
		t.Error("IsDiagnosis should be true for a research session in diagnosis mode")
	}
	bug := &Session{
		ID: "BG-004", Num: 4, Kind: KindBug, Mode: ModeDiagnosis,
		Title: "broken", Slug: "broken", Stage: StageTodo,
	}
	if err := bug.Validate(); err == nil {
		t.Error("a mode on a bug session should be refused")
	}
	bogus := &Session{
		ID: "RS-005", Num: 5, Kind: KindResearch, Mode: "survey",
		Title: "why", Slug: "why", Stage: StageTodo,
	}
	if err := bogus.Validate(); err == nil {
		t.Error("an unknown research mode should be refused")
	}
}
