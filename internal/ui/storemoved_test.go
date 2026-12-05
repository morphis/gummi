package ui

import (
	"context"
	"testing"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/state"
)

// Another process writing to the store — a session minted from the CLI, a
// run beside the workspace that stopped on a question — reaches the workspace on
// the next probe, rows and needs-you queue alike, without a restart.
func TestACommitByAnotherProcessReachesTheWorkspace(t *testing.T) {
	m, _ := chatWorkspace(t, agent.NewFake("ok"))
	ctx := context.Background()
	// the first probe only takes the store's version
	m = pump(t, m, m.probeStore())
	if m.storeVersion == 0 {
		t.Fatal("the probe read no data_version")
	}

	other, err := state.OpenStore(m.ws.DBFile())
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	f := domain.Session{ID: "FF-002", Num: 2, Kind: domain.KindFreeform, Title: "Made elsewhere", Slug: "made-elsewhere", Stage: domain.StageOpen}
	if err := other.CreateSession(ctx, &f); err != nil {
		t.Fatal(err)
	}
	if err := other.OpenDecision(ctx, f.ID, domain.StageOpen, state.DecisionPayload{ID: "ask-elsewhere", Kind: state.DecisionKindAsk, Question: "which table?"}, fixedTime); err != nil {
		t.Fatal(err)
	}

	m = pump(t, m, m.probeStore())
	if _, ok := m.rowByID(f.ID); !ok {
		t.Fatal("a session another process made never reached the workspace")
	}
	if _, needs := m.inbox.get(f.ID); !needs {
		t.Error("the question another process raised is not in the needs-you queue")
	}
}
