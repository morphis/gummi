package ui

import (
	"context"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/sessionmint"
)

// The follow-up is what happens after a session is done and the work turns
// out to be wrong.
//
// Done is terminal and should stay terminal: a landed session's follow-up is
// new work with its own spec, not a rewind, and the workflow has no edge
// out of done for good reasons. What was missing was not an edge — it was
// a pen. The session holding the spec, the branch, the plan and the whole
// history offered nothing at all, so the honest path was `esc`, `n`, and
// typing out again the context this session is already keeping.
//
// So: the line you type at a finished session becomes a follow-up session,
// and the new session carries where it came from. One keystroke instead of a
// re-transcription, and the provenance is recorded rather than
// remembered.

// bugFromSessionDesc builds the description the new session is minted from.
// Its FIRST LINE is the title (domain.SplitFreeform's rule, which every
// mint obeys), so the typed line leads and the provenance follows it into
// the draft's body — where a reader of the new session meets it as context
// rather than as a title nobody wrote.
func bugFromSessionDesc(parent domain.Session, line string, landed bool) string {
	var b strings.Builder
	b.WriteString(strings.TrimSpace(line))
	b.WriteString("\n\nFound in " + string(parent.ID) + " — " + parent.Title + ".")
	switch {
	case parent.LandedSHA != "":
		b.WriteString(" That session landed as " + shortSHA(parent.LandedSHA) + ".")
	case landed:
		b.WriteString(" That session's branch is on the base branch.")
	case parent.HandedOff():
		b.WriteString(" That session was handed off.")
	}
	if p := parent.ArtifactPath(); p != "" {
		b.WriteString("\nIts " + artifactNoun(parent.Kind) + " is " + p + ".")
	}
	return b.String()
}

// openBugFromSession raises the confirm for a follow-up bug minted from a
// finished session.
//
// It reads the composer rather than opening the new-session form: the line
// is already typed — that is what someone does when they find the problem
// — and routing through the form would ask again for what is on screen.
// With nothing typed it says what it wants, the same answer "changes" and
// the keyless "run" give one row away, rather than answering enter with
// silence.
func (m *Shell) openBugFromSession(r sessionRow) tea.Cmd {
	return m.bugFromLine(r, strings.TrimSpace(m.threadInput.Value()))
}

// bugFromLine is openBugFromSession with the line named rather than read off
// the composer: a line routed to the follow-up, or the web menu's
// follow-up carrying its words in the request.
func (m *Shell) bugFromLine(r sessionRow, line string) tea.Cmd {
	if line == "" {
		m.notice = noticeMsg{text: "type what is wrong — your line becomes the follow-up session"}
		m.focusThreadInput()
		return nil
	}
	if parseInput(line).Kind != verbNone {
		// a "/verb" line belongs to the parser, not to this row; taking it
		// as prose would mint a session titled with a command.
		m.notice = noticeMsg{text: "that line is a command — type what is wrong instead", isErr: true}
		return nil
	}
	f, landed := r.F, r.F.LandedSHA != ""
	title, _, _ := domain.SplitFreeform(line)
	detail := "\na new session, carrying where it came from.\n\n" +
		"  " + pad("title") + title + "\n" +
		"  " + pad("found in") + f.Name() + " — " + endingWord(f.Ending(landed))
	m.Overlay.Push(&confirmDialog{
		session:      f.ID,
		id:           "confirm-bug-from-session",
		cancelLabel:  "Cancel",
		confirmLabel: "Open it",
		question:     "start a follow-up session from " + f.Name() + "?",
		detail:       detail,
		onConfirm:    func() tea.Cmd { return m.mintBugFromSession(f, line, landed) },
	})
	return nil
}

// mintBugFromSession mints the follow-up through sessionmint.Mint — the same
// recipe every other session is minted by — and clears the composer only
// once the mint has been asked for, so a line that fails to become a session
// is still on screen to try again with.
//
// The new session inherits the parent's envelope: the budget that suited the
// work suits the fix. It inherits
// nothing else — no external ref (which must stay unambiguous for
// re-ingest dedupe, duplicateFeature's own rule) and no gate mode, since
// unattended is not a property to inherit into work nobody has looked at.
func (m *Shell) mintBugFromSession(parent domain.Session, line string, landed bool) tea.Cmd {
	env := parent.Budget.Envelope
	if env <= 0 {
		env = m.envelope
	}
	desc := bugFromSessionDesc(parent, line, landed)
	m.threadInput.Reset()
	m.saveThreadDraft(parent.ID)
	if m.remote != nil {
		return m.remoteCreateSession(formResult{Desc: desc, Envelope: &env}, true)
	}
	return func() tea.Msg {
		f, err := sessionmint.Mint(context.Background(), m.store, m.ws, sessionmint.Input{
			Description: desc,
			Envelope:    env,
			// FoundBy: "the session that filed this one"
			FoundBy: parent.ID,
		})
		if err != nil {
			return noticeMsg{text: sanitize(err.Error()), isErr: true}
		}
		// open: the follow-up is the session the reader is now working on —
		// the sentence they just typed is its whole content, and the session
		// they typed it at has ended. Leaving the cursor on the finished
		// session would answer a mint with a page that cannot act on it.
		return sessionCreatedMsg{f: f, open: true, opening: desc}
	}
}

// artifactNoun is the session's document as every UI surface names it. The
// wording belongs to the kind (domain.Kind.ArtifactNoun), not to the UI,
// so the line pointing at the document and the thing that line opens
// cannot name it differently.
func artifactNoun(k domain.Kind) string { return k.ArtifactNoun() }
