package ui

import (
	"github.com/morphis/gummi/internal/engine"
)

// What a busy session is doing, in a word: the workspace row's word beside its
// spinner, and the thread's busy line with its clock.

// cardBusyWord names the work behind a busy workspace row's spinner, only
// meaningful when cardBusy(r) is true: a turn on its way, a
// session's turn (or its objective's audit), or another gummi
// process driving the session.
func (m *Shell) sessionBusyWord(r sessionRow) string {
	if m.turnSending[r.F.ID] != "" {
		return "asking"
	}
	if m.freeformTurnBusy(r) {
		if m.remote != nil {
			return m.remoteRowBusyWord(r.F.ID)
		}
		if m.engine != nil {
			if ff := m.engine.Freeform(r.F.ID); ff != nil {
				if busy, auditing := ff.BusyOrAuditing(); auditing && !busy {
					return engine.ObjectiveAuditing
				}
			}
		}
		return "working"
	}
	return ""
}
