package webapi

import (
	"testing"

	"github.com/charmbracelet/x/exp/golden"
)

// TestFirstRunShapes pins the field names the first-run setup reads.
func TestFirstRunShapes(t *testing.T) {
	golden.RequireEqual(t, marshal(t, struct {
		Read    FirstRun        `json:"read"`
		Idle    FirstRun        `json:"idle"`
		Request FirstRunRequest `json:"request"`
		Skip    FirstRunRequest `json:"skip"`
		Done    FirstRunDone    `json:"done"`
	}{
		Read: FirstRun{
			Pending: true,
			Agents: []FirstRunAgent{
				{Name: "copilot", Status: "not installed", Hint: "install the copilot CLI — \"copilot\" is not on PATH", Models: []string{}},
				{Name: "claude", Status: "usable", Models: []string{"haiku", "sonnet"}, Model: "sonnet"},
			},
			Agent:    "claude",
			AskAgent: false,
		},
		Idle:    FirstRun{Agents: []FirstRunAgent{}},
		Request: FirstRunRequest{Agent: "claude", Model: "sonnet"},
		Skip:    FirstRunRequest{Skip: true},
		Done:    FirstRunDone{Notice: "new sessions run on claude · sonnet"},
	}))
}
