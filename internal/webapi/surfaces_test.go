package webapi

import (
	"testing"

	"github.com/charmbracelet/x/exp/golden"
)

// TestSessionModelsShape: what a session's model picker is offered, and
// the pair a session reports it runs on (DESIGN §19.8).
func TestSessionModelsShape(t *testing.T) {
	golden.RequireEqual(t, marshal(t, struct {
		Sessions SessionModels `json:"sessions"`
		Session  Session       `json:"session"`
		Switch   ActionRequest `json:"switch"`
	}{
		Sessions: SessionModels{
			Default: SessionModel{Backend: "claude", Model: "claude-sonnet-5-5"},
			Agents: []SessionAgent{
				{Name: "claude", Installed: true, Models: []string{"claude-opus-5-5", "claude-sonnet-5-5"}, Hint: "versions with dashes", Images: true},
				{Name: "opencode", Installed: false, Models: []string{}, NeedsModel: true, Hint: "provider/model"},
			},
			Recent: []SessionModel{{Backend: "opencode", Model: "openai/gpt-5"}},
		},
		Session: Session{
			Row:     Row{ID: "FF-003", Kind: "freeform", Type: "Session", Title: "Tidy the help text", Stage: "open", Status: StatusRunning, Spend: 12, Envelope: 150},
			Actions: []Action{{ID: "model", Label: "model", Needs: ActionNeedsModel, Default: "opencode openai/gpt-5"}},
			Model:   &SessionModel{Backend: "opencode", Model: "openai/gpt-5"},
		},
		Switch: ActionRequest{Backend: "claude", Model: "claude-sonnet-5-5"},
	}))
}
