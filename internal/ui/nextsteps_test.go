package ui

import (
	"reflect"
	"strings"
	"testing"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/ui/theme"
	"github.com/morphis/gummi/internal/worktree"
)

// keysOf flattens a suggestion list to its key sequence for compact
// table expectations.
func keysOf(acts []nextAction) string {
	keys := make([]string, len(acts))
	for i, a := range acts {
		keys[i] = a.key
	}
	return strings.Join(keys, " ")
}

func TestNextActionsCarryTheirWords(t *testing.T) {
	for _, in := range []nextInput{
		{stage: domain.StageOpen, kind: domain.KindFreeform, hasWorktree: true},
		{stage: domain.StageOpen, kind: domain.KindFreeform, hasWorktree: true, freeformBusy: true},
		{stage: domain.StageVerify, kind: domain.KindFeature, hasWorktree: true},
	} {
		for _, a := range nextActions(in) {
			if a.id == "" || a.label == "" || a.why == "" || a.detail == "" {
				t.Errorf("stage %s: suggestion %q missing id/label/why/detail", in.stage, a.key)
			}
		}
	}
}

// nextActionIDs flattens a suggestion list to its id sequence, mirroring
// cardactions_test.go's idsOf for []cardAction.
func nextActionIDs(acts []nextAction) string {
	ids := make([]string, len(acts))
	for i, a := range acts {
		ids[i] = a.id
	}
	return strings.Join(ids, " ")
}

// TestWhyItStoppedNamesTheStop: the narration's sentence for an open card
// stopped on a person, in the order the answer set reads the state.
func TestWhyItStoppedNamesTheStop(t *testing.T) {
	for _, c := range []struct {
		in   nextInput
		want string
	}{
		{nextInput{stage: domain.StageOpen, kind: domain.KindFreeform, attn: attnQuestion}, "asked a question"},
		{nextInput{stage: domain.StageOpen, kind: domain.KindFreeform, attn: attnBudget}, "spent its budget"},
		{nextInput{stage: domain.StageImplement, kind: domain.KindFeature}, "retired workflow card"},
	} {
		if got := whyItStopped(c.in); !strings.Contains(got, c.want) {
			t.Errorf("whyItStopped(%+v) = %q, want it to say %q", c.in, got, c.want)
		}
	}
	if got := whyItStopped(nextInput{stage: domain.StageOpen, kind: domain.KindFreeform}); got != "" {
		t.Errorf("an idle session says %q, want nothing", got)
	}
}

func TestNextActionsByState(t *testing.T) {
	ff := domain.KindFreeform
	feat := domain.KindFeature
	cases := []struct {
		name string
		in   nextInput
		want string // expected key sequence, "" for no suggestions
	}{
		// A closed card answers with its follow-up, a keyless row.
		{"a closed session offers its follow-up", nextInput{stage: domain.StageDone, kind: ff}, ""},
		{"a fresh session has nothing to close yet", nextInput{stage: domain.StageOpen, kind: ff}, ""},
		{"a session with work closes", nextInput{stage: domain.StageOpen, kind: ff, hasWorktree: true}, "h"},
		{"a turn in flight is stopped", nextInput{stage: domain.StageOpen, kind: ff, hasWorktree: true, freeformBusy: true}, "p"},
		{"a question is answered", nextInput{stage: domain.StageOpen, kind: ff, hasWorktree: true, attn: attnQuestion}, "enter"},
		{"a failure is settled", nextInput{stage: domain.StageOpen, kind: ff, hasWorktree: true, attn: attnFailure}, ""},
		{"a budget stop tops up", nextInput{stage: domain.StageOpen, kind: ff, hasWorktree: true, attn: attnBudget}, ""},
		{"an agent closes", nextInput{stage: domain.StageOpen, kind: ff, home: true, mainCheckout: true}, "h"},
		{"a main-checkout session closes", nextInput{stage: domain.StageOpen, kind: ff, mainCheckout: true}, "h"},
		// a retired workflow card is never run again, and has no answers
		{"a retired card has nothing to do", nextInput{stage: domain.StageImplement, kind: feat, hasWorktree: true}, ""},
	}
	for _, c := range cases {
		if got := keysOf(nextActions(c.in)); got != c.want {
			t.Errorf("%s: keys = %q, want %q", c.name, got, c.want)
		}
	}
	if acts := nextActions(nextInput{stage: domain.StageDone, kind: ff}); len(acts) != 1 || acts[0].id != "newbug" {
		t.Errorf("a closed session's answers = %+v, want the follow-up alone", acts)
	}
}

// nextInputFor pulls together inbox, session and row state.
func TestNextInputForAssembly(t *testing.T) {
	m := NewShell(theme.GummiDark(), "v0-test")
	row := featureRow{
		F: domain.Feature{ID: "FF-001", Kind: domain.KindFreeform, Stage: domain.StageOpen},
	}
	m.raiseAttention("FF-001", attnQuestion, "persist where?")

	in := m.nextInputFor(row)
	want := nextInput{
		stage: domain.StageOpen, kind: domain.KindFreeform,
		attn: attnQuestion, attnText: "persist where?",
		// an unattached Shell answers with the default base name
		base: worktree.DefaultBaseBranchName,
		// branch comes from the card's own record: the close row names
		// the branch it keeps.
		branch: row.F.BranchName(),
		ending: row.F.Ending(false),
	}
	// names is the board's lookup, a func: present, and not comparable.
	if in.names == nil {
		t.Error("nextInputFor left the card-name lookup unset")
	}
	in.names = nil
	if !reflect.DeepEqual(in, want) {
		t.Errorf("nextInputFor = %+v, want %+v", in, want)
	}
}
