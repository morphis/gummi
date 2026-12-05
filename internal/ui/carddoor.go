package ui

import (
	"fmt"

	tea "charm.land/bubbletea/v2"
)

// The shell's side of the new-card door (cardform.go): building the
// dialog from board state, and what happens once a card exists.

// openCardForm builds the door with everything the board knows: its
// repositories and the repo chosen last time. It does not push it.
func (m *Shell) openCardForm() *cardForm {
	d := newCardForm(m.repoNames, m.repoHasDefault(), m.lastRepo, m.envelopePrefill(), m.createCard)
	// Offer the branches the chosen repo actually has, with the one it
	// currently has out marked as the default.
	d.setRepoData(m.baseBranches, m.repoBranches)
	return d
}

// repoRoot resolves a configured name ("" = default) to its checkout.
func (m *Shell) repoRoot(repo string) (string, bool) {
	if m.wt == nil {
		return "", false
	}
	return m.wt.RootForName(repo)
}

// cardCreated is what the shell does once a card exists.
func (m *Shell) cardCreated(msg cardCreatedMsg) tea.Cmd {
	// an agent names no repository: it is not the one the next card wants
	if !msg.f.Home {
		m.lastRepo = msg.f.Repo
	}
	m.notice = noticeMsg{text: fmt.Sprintf("%s created", msg.f.Name())}
	if msg.open {
		m.openOnLoad = msg.f.ID
	}
	cmds := []tea.Cmd{m.loadRows}
	// A freeform card starts on create, whichever button was pressed:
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
