package ui

import (
	"testing"

	"github.com/morphis/gummi/internal/domain"
)

// TestBG076NoTranscriptRowOnTheCardPage is BG-076's regression test. The
// action inventory carried a "transcript" row promising "the session
// transcript (tool calls and their outputs)" — a separate view that no
// longer exists. Its key runs openThread, which on the session page opens
// the page the reader is already on: a row that describes something gone
// and does nothing.
//
// The row is gone outright now rather than only on the session page. The
// thread IS the transcript, so the row could never be anything but a
// second name for it, and reading surfaces are the session page's tabs
// rather than rows in the option list (sessiontabs.go). The way in from the
// workspace is unaffected: t still opens the session's thread, which is a
// navigation key on the workspace's own table, not a session action.
func TestBG076NoTranscriptRowOnTheSessionPage(t *testing.T) {
	in := nextInput{stage: domain.StageImplement, kind: domain.KindFeature}
	row := sessionRow{F: domain.Session{ID: "FD-001", Kind: domain.KindFeature, Stage: domain.StageImplement}}

	for _, sessionOpen := range []bool{false, true} {
		in.sessionOpen = sessionOpen
		for _, a := range sessionActionsFor(in, row) {
			if a.id == "transcript" {
				t.Errorf("cardOpen=%v: the inventory still offers %q — the thread is the transcript", sessionOpen, a.label)
			}
		}
	}

	// the workspace's way into the thread is a navigation key and stays
	m := populatedShell(120, 34)
	var found bool
	for _, b := range m.workspaceBindings() {
		if b.key == "t" {
			found = true
		}
	}
	if !found {
		t.Error("the workspace lost its way into a session's thread")
	}
}
