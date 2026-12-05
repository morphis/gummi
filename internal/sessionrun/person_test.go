package sessionrun

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/state"
)

// An answer a named person gave through the web face is counted as the
// person's, the same as the terminal's "user".
func TestANamedPersonAnswersAsAPerson(t *testing.T) {
	at := time.Date(2026, 9, 1, 9, 0, 0, 0, time.UTC)
	simon := state.PersonActor("Simon")
	ask, _ := json.Marshal(state.AskPayload{Question: "q", Answer: "a", Actor: simon, By: simon})
	run := Report(Input{
		Session: domain.Session{ID: "FD-001", Stage: domain.StageImplement},
		Events: []state.SessionEvent{
			{Seq: 1, Kind: state.EventAsk, At: at, Stage: domain.StagePlan, Payload: string(ask)},
		},
	})
	if run.Judgment.Asks.ByYou != 1 || run.Judgment.Asks.ByMachine != 0 {
		t.Errorf("asks = %+v, want one by you", run.Judgment.Asks)
	}
}
