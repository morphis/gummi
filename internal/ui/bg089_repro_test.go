package ui

import (
	"testing"

	"github.com/morphis/gummi/internal/domain"
)

// hasAttach reports whether any of the offered actions is the raw-attach
// row.
func hasAttach(acts []nextAction) bool {
	for _, a := range acts {
		if a.id == "attach" {
			return true
		}
	}
	return false
}

// TestBG089AttachIsNeverRecommended: the two arms that fire under a paused
// or failed run — the "choose what happens next" picker the session page
// shows, and the only two ways forward it offers there — recommended
// attaching the agent CLI on every session. Attach is plumbing, not an answer
// to "what now": it lives in the session's action inventory alone.
func TestBG089AttachIsNeverRecommended(t *testing.T) {
	states := []struct {
		name string
		in   nextInput
	}{
		{"idle", nextInput{}},
		{"failed", nextInput{attn: attnFailure}},
	}
	for _, k := range []domain.Kind{domain.KindFreeform, domain.KindFeature, domain.KindBug, domain.KindResearch} {
		for _, st := range []domain.Stage{domain.StageOpen, domain.StageTodo, domain.StagePlan, domain.StageImplement, domain.StageVerify, domain.StageDone} {
			for _, tc := range states {
				in := tc.in
				in.kind, in.stage = k, st
				if acts := nextActions(in); hasAttach(acts) {
					t.Errorf("%s %s at %s: attach recommended", k, tc.name, st)
				}
			}
		}
	}
}

// TestBG089AttachSurvivesWhereItWorks is the other half: the row must
// still be OFFERED on an open session, in the session's action inventory on
// its own key, and withheld where it cannot work — a closed session, or a
// retired workflow session nothing runs again.
func TestBG089AttachSurvivesWhereItWorks(t *testing.T) {
	hasAttachAction := func(acts []sessionAction) bool {
		for _, a := range acts {
			if a.id == "attach" {
				return true
			}
		}
		return false
	}
	open := domain.Session{ID: "FF-001", Kind: domain.KindFreeform, Stage: domain.StageOpen}
	if !hasAttachAction(sessionActionsFor(nextInput{kind: open.Kind, stage: open.Stage}, sessionRow{F: open})) {
		t.Error("attach dropped on an open session")
	}
	closed := domain.Session{ID: "FF-002", Kind: domain.KindFreeform, Stage: domain.StageDone}
	if hasAttachAction(sessionActionsFor(nextInput{kind: closed.Kind, stage: closed.Stage}, sessionRow{F: closed})) {
		t.Error("attach offered on a closed session")
	}
	retired := domain.Session{ID: "BG-001", Kind: domain.KindBug, Stage: domain.StageImplement}
	if hasAttachAction(sessionActionsFor(nextInput{attn: attnFailure, kind: retired.Kind, stage: retired.Stage}, sessionRow{F: retired})) {
		t.Error("attach offered on a retired workflow session")
	}
}

// TestBG089ResearchBoardKeysDropAttach: the status bar and the ? help
// overlay render from one binding slice, and the research filter that
// drops the session verbs from it left "a" behind — so a research session's
// help listed attach on a session nothing runs.
func TestBG089ResearchWorkspaceKeysDropAttach(t *testing.T) {
	id, _ := domain.NewID(domain.KindResearch, 5)
	r := sessionRow{F: domain.Session{ID: id, Kind: domain.KindResearch, Stage: domain.StageVerify}}

	m := &Shell{rows: []sessionRow{r}}
	for _, b := range m.workspaceBindings() {
		if b.key == "a" {
			t.Errorf("research session's key table still offers %q: %s", b.key, b.help)
		}
	}
}
