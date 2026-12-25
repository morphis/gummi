package domain

import (
	"strings"
	"testing"
)

func TestValidMemberName(t *testing.T) {
	ok := []string{"parser", "api-tests", "fix-1", "a", "docs2"}
	for _, n := range ok {
		if !ValidMemberName(n) {
			t.Errorf("@%s should be a member name", n)
		}
	}
	bad := []string{"", "Coordinator", "ALL", "all", "coordinator", "has space", "has_underscore", "WayTooLongNameForAMemberOfASwarmThatIsPastThirtyTwo", "@parser", "UpperCase"}
	for _, n := range bad {
		if ValidMemberName(n) {
			t.Errorf("@%s should not be a member name", n)
		}
	}
}

func TestMentionsIn(t *testing.T) {
	names := []string{"schedule-tests", "fix-1", "fix-2", "fix-3", "verifier"}
	cases := []struct {
		text string
		want []string
	}{
		{"@verifier please look", []string{"verifier"}},
		{"plain words, no one named", nil},
		{"@all stand down", names},
		{"@fix go again", []string{"fix-1", "fix-2", "fix-3"}},
		{"for @schedule-tests and @verifier:", []string{"schedule-tests", "verifier"}},
		{"@nobody is nobody", nil},
		{"email me at a@b.example not a mention", nil},
		{"@VERIFIER is case-blind", []string{"verifier"}},
	}
	for _, c := range cases {
		got := MentionsIn(c.text, names)
		if strings.Join(got, ",") != strings.Join(c.want, ",") {
			t.Errorf("MentionsIn(%q) = %v, want %v", c.text, got, c.want)
		}
	}
}
