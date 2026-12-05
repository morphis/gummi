package threadfold

import (
	"testing"

	"github.com/morphis/gummi/internal/state"
)

// A person the web face names is named on the lines that say what they
// did, exactly as the terminal's bare "user" is "you".
func TestANamedPersonIsNamed(t *testing.T) {
	simon := state.PersonActor("Simon")
	if got := AskAnswerer(state.AskPayload{Actor: simon, By: simon}); got != "Simon" {
		t.Errorf("AskAnswerer = %q, want Simon", got)
	}
	if got := PauseLine(state.PausePayload{By: simon}); got != "Simon parked it" {
		t.Errorf("PauseLine = %q, want Simon parked it", got)
	}
	if got := PauseLine(state.PausePayload{By: state.ActorUser}); got != "you parked it" {
		t.Errorf("PauseLine(user) = %q, want you parked it", got)
	}
}

// A park's line carries the sentence the person was shown, verbatim; only
// an old row with none falls back to one derived from its reason.
func TestParkLine(t *testing.T) {
	for _, c := range []struct {
		p    state.ParkPayload
		want string
	}{
		{state.ParkPayload{Reason: state.ParkReasonNeedsYou, Detail: "verify failed twice in a row"}, "parked — verify failed twice in a row"},
		{state.ParkPayload{Reason: state.ParkReasonQuit}, "parked — the workspace quit"},
		{state.ParkPayload{Reason: state.ParkReasonGaveUp}, "parked — it gave up"},
		{state.ParkPayload{Reason: "something-new-later"}, "parked — it needs you"},
	} {
		if got := ParkLine(c.p); got != c.want {
			t.Errorf("ParkLine(%+v) = %q, want %q", c.p, got, c.want)
		}
	}
}
