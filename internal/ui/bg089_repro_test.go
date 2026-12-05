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
// or failed run — the "choose what happens next" picker the card page
// shows, and the only two ways forward it offers there — recommended
// attaching the agent CLI on every card. Attach is plumbing, not an answer
// to "what now": it lives in the card's action inventory alone.
func TestBG089AttachIsNeverRecommended(t *testing.T) {
	states := []struct {
		name string
		in   nextInput
	}{
		{"idle", nextInput{}},
		{"failed", nextInput{attn: attnFailure}},
	}
	for _, k := range []domain.Kind{domain.KindFreeform, domain.KindFeature, domain.KindBug, domain.KindResearch} {
		for _, st := range append([]domain.Stage{domain.StageOpen}, domain.Stages...) {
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
// still be OFFERED on an open session, in the card's action inventory on
// its own key, and withheld where it cannot work — a closed session, or a
// retired workflow card nothing runs again.
func TestBG089AttachSurvivesWhereItWorks(t *testing.T) {
	hasAttachAction := func(acts []cardAction) bool {
		for _, a := range acts {
			if a.id == "attach" {
				return true
			}
		}
		return false
	}
	open := domain.Feature{ID: "FF-001", Kind: domain.KindFreeform, Stage: domain.StageOpen}
	if !hasAttachAction(cardActionsFor(nextInput{kind: open.Kind, stage: open.Stage}, featureRow{F: open})) {
		t.Error("attach dropped on an open session")
	}
	closed := domain.Feature{ID: "FF-002", Kind: domain.KindFreeform, Stage: domain.StageDone}
	if hasAttachAction(cardActionsFor(nextInput{kind: closed.Kind, stage: closed.Stage}, featureRow{F: closed})) {
		t.Error("attach offered on a closed session")
	}
	retired := domain.Feature{ID: "BG-001", Kind: domain.KindBug, Stage: domain.StageImplement}
	if hasAttachAction(cardActionsFor(nextInput{attn: attnFailure, kind: retired.Kind, stage: retired.Stage}, featureRow{F: retired})) {
		t.Error("attach offered on a retired workflow card")
	}
}

// TestBG089ResearchBoardKeysDropAttach: the status bar and the ? help
// overlay render from one binding slice, and the research filter that
// drops the card verbs from it left "a" behind — so a research card's
// help listed attach on a card nothing runs.
func TestBG089ResearchBoardKeysDropAttach(t *testing.T) {
	id, _ := domain.NewID(domain.KindResearch, 5)
	r := featureRow{F: domain.Feature{ID: id, Kind: domain.KindResearch, Stage: domain.StageVerify}}

	m := &Shell{rows: []featureRow{r}}
	for _, b := range m.backlogBindings() {
		if b.key == "a" {
			t.Errorf("research card's key table still offers %q: %s", b.key, b.help)
		}
	}
}
