package threadfold

import "testing"

func TestRelayLine(t *testing.T) {
	for in, want := range map[string]string{
		"Session FF-002 (“Pick the wording”) is asking: Where?\n- A\nAnswer it with session_answer.": "Pick the wording asks: Where?",
		"Session FF-003 (“Collect”) ended its turn and is waiting for input; its last reply:\nDone.": "Collect ended its turn and is waiting for input",
		"something else\nentirely": "something else",
	} {
		if got := RelayLine(in); got != want {
			t.Errorf("RelayLine(%q) = %q, want %q", in, got, want)
		}
	}
	if got := TurnBy("session:FF-002"); got != "session:FF-002" {
		t.Errorf("TurnBy = %q", got)
	}
}
