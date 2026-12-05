package sandbox

import (
	"fmt"
	"testing"

	"github.com/morphis/gummi/internal/agent"
)

func TestNormalizeEnum(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want Mode
		ok   bool
	}{
		{"", ModeWarn, true}, // built-in default
		{"enforce", ModeEnforce, true},
		{"warn", ModeWarn, true},
		{"off", ModeOff, true},
		{"enfrce", "", false},
		{" ENFORCE ", "", false},
	} {
		got, err := Normalize(tc.in)
		if tc.ok {
			if err != nil {
				t.Fatalf("Normalize(%q) error: %v", tc.in, err)
			}
			if got != tc.want {
				t.Errorf("Normalize(%q) = %q, want %q", tc.in, got, tc.want)
			}
		} else if err == nil {
			t.Errorf("Normalize(%q) = %q, want error", tc.in, got)
		}
	}
}

func TestResolve(t *testing.T) {
	caps := map[string]agent.Capabilities{
		"claude":   {MCPTools: true},
		"headless": {},
	}
	if got := Resolve("", []string{"claude"}, caps); got.Mode != ModeWarn || len(got.Gaps) != 0 {
		t.Errorf("default = %+v", got)
	}
	got := Resolve(ModeEnforce, []string{"zeta", "headless", "claude", "headless"}, caps)
	if got.Mode != ModeEnforce || len(got.Gaps) != 2 || got.Gaps[0].Backend != "headless" || got.Gaps[1].Backend != "zeta" {
		t.Errorf("enforce = %+v", got)
	}
}

// Normalize validates a raw sandbox value. An empty string yields the
// built-in default (warn); any other value must be one of the three modes.
func Normalize(s string) (Mode, error) {
	if s == "" {
		return ModeWarn, nil
	}
	switch Mode(s) {
	case ModeEnforce, ModeWarn, ModeOff:
		return Mode(s), nil
	}
	return "", fmt.Errorf("sandbox must be \"enforce\", \"warn\", or \"off\", got %q", s)
}
