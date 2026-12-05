package ui

import (
	"fmt"

	tea "charm.land/bubbletea/v2"
)

// The shell's side of the new-session door (sessionform.go): building the
// dialog from workspace state, and what happens once a session exists.

// openSessionForm builds the door. It does not push it.
func (m *Shell) openSessionForm() *sessionForm {
	return newSessionForm(m.envelopePrefill(), m.createSession)
}

// sessionCreated is what the shell does once a session exists.
func (m *Shell) sessionCreated(msg sessionCreatedMsg) tea.Cmd {
	m.notice = noticeMsg{text: fmt.Sprintf("%s created", msg.f.Name())}
	if msg.open {
		m.openOnLoad = msg.f.ID
	}
	cmds := []tea.Cmd{m.loadRows}
	// A freeform session starts on create, whichever button was pressed:
	// there are no gates for autopilot to cross, no backlog for it to wait
	// in, and its description is the first turn (startFreeform). Its page
	// opens too — work is about to happen and the thread is where it is
	// visible.
	if msg.f.IsFreeform() {
		m.openOnLoad = msg.f.ID
		return tea.Batch(append(cmds, m.startFreeform(msg.f, msg.opening))...)
	}
	return tea.Batch(cmds...)
}
