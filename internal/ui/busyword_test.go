package ui

import (
	"testing"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/state"
	"github.com/morphis/gummi/internal/ui/theme"
)

func loopShell() *Shell {
	return NewShell(theme.GummiDark(), "v0-test")
}

// TestCardBusyForeignRow covers cardBusy/cardBusyWord's third OR arm: a
// session driven abroad whose live file's tail scan last saw a busy record
// spins with the fixed "running" word, matching the local sources' shape
// even though a foreign live file's header carries no plan-loop-leg
// detail to say more; a driven-abroad row that is not busy — the
// elsewhere-idle state — shows neither.
func TestSessionBusyForeignRow(t *testing.T) {
	m := loopShell()
	busy := sessionRow{F: domain.Session{ID: "FD-002", Stage: domain.StageImplement}, DrivenAbroad: true, Foreign: state.ForeignDrive{Busy: true}}
	idle := sessionRow{F: domain.Session{ID: "FD-003", Stage: domain.StageImplement}, DrivenAbroad: true, Foreign: state.ForeignDrive{Busy: false}}

	if !m.sessionBusy(busy) {
		t.Error("cardBusy false for a driven-abroad row with Foreign.Busy true")
	}
	if word := m.sessionBusyWord(busy); word != "running" {
		t.Errorf("cardBusyWord = %q, want \"running\" for a foreign-busy row", word)
	}

	if m.sessionBusy(idle) {
		t.Error("cardBusy true for a driven-abroad row that is not busy (elsewhere-idle)")
	}
	if word := m.sessionBusyWord(idle); word != "" {
		t.Errorf("cardBusyWord = %q, want empty for elsewhere-idle", word)
	}
}
