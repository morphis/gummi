package ui

import (
	"errors"
	"slices"
	"testing"

	tea "charm.land/bubbletea/v2"
)

// settingsHarness is a settings dialog whose writes are recorded rather
// than stored.
type settingsHarness struct {
	d      *settingsDialog
	name   string
	refuse error
	agents []string
}

func newSettingsHarness(name, agent string) *settingsHarness {
	h := &settingsHarness{}
	h.d = newSettingsDialog(name,
		func(n string) error { h.name = n; return nil },
		agent,
		func(b, model string) error {
			if h.refuse != nil {
				return h.refuse
			}
			h.agents = append(h.agents, b+" "+model)
			return nil
		})
	return h
}

func (h *settingsHarness) typeText(s string) {
	for _, r := range s {
		h.d.HandleKey(key(r))
	}
}

func TestSettingsDialogSavesNameAndLeavesUntouchedAgentAlone(t *testing.T) {
	h := newSettingsHarness("", "claude sonnet")
	h.typeText("east")
	if closed, _ := h.d.HandleKey(tea.KeyPressMsg{Code: tea.KeyEnter}); !closed {
		t.Fatalf("enter in the name field did not save; problem %q", h.d.problem)
	}
	if h.name != "east" || h.agents != nil {
		t.Fatalf("saved name %q agents %q, want east and no agent write", h.name, h.agents)
	}
}

func TestSettingsDialogSavesAgentTypedInTheField(t *testing.T) {
	h := newSettingsHarness("laptop", "")
	h.d.HandleKey(tea.KeyPressMsg{Code: tea.KeyTab})
	h.typeText("claude sonnet")
	if closed, _ := h.d.HandleKey(tea.KeyPressMsg{Code: tea.KeyEnter}); !closed {
		t.Fatalf("enter in the agent field did not save; problem %q", h.d.problem)
	}
	want := []string{"claude sonnet"}
	if h.name != "laptop" || !slices.Equal(h.agents, want) {
		t.Fatalf("saved name %q agents %q, want laptop %q", h.name, h.agents, want)
	}
}

func TestSettingsDialogShowsARefusedAgent(t *testing.T) {
	h := newSettingsHarness("", "")
	h.refuse = errors.New("unknown backend")
	h.d.HandleKey(tea.KeyPressMsg{Code: tea.KeyTab})
	h.typeText("bogus")
	if closed, _ := h.d.HandleKey(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl}); closed {
		t.Fatal("a refused agent closed the dialog")
	}
	if h.d.problem != "agent: unknown backend" || h.d.focus != settingsFieldAgent {
		t.Fatalf("problem %q focus %d, want the refusal on the agent field", h.d.problem, h.d.focus)
	}
}
