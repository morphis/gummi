// Package firstrun is the rules of the first-run setup wizard: which of
// the known agents a person can use, which of its models is preselected,
// the default agent the wizard writes into config.yaml and what it says
// when it closes. It is pure — no I/O, no engine, no terminal — and both faces
// (the TUI's overlay and the web page's view) read it, so neither decides
// anything the other does not.
package firstrun

import (
	"fmt"
	"slices"

	"github.com/morphis/gummi/internal/agentcli"
)

// Status is whether an agent can be used on this machine.
type Status string

const (
	Usable       Status = "usable"
	NotInstalled Status = "not installed"
	SignedOut    Status = "signed out"
)

// Agent is one known agent CLI as the wizard offers it.
type Agent struct {
	Name   string
	Status Status
	// Hint is one line saying what to do about an unusable agent; empty
	// for a usable one.
	Hint string
	// Models is what the Models screen offers; nil unless usable.
	Models []string
	// Model is the preselected model.
	Model string
}

// Agents classifies detected (agentcli.Detect's result) with signedOut
// (agentcli.SignedOut in production), in detected's order.
func Agents(detected []agentcli.AgentCLI, signedOut func(name string) bool) []Agent {
	out := make([]Agent, 0, len(detected))
	for _, d := range detected {
		a := Agent{Name: d.Name, Status: Usable}
		switch {
		case !d.Installed:
			a.Status = NotInstalled
			a.Hint = fmt.Sprintf("install the %s CLI — %q is not on PATH", d.Name, d.Bin)
		case signedOut != nil && signedOut(d.Name):
			a.Status = SignedOut
			a.Hint = fmt.Sprintf("sign in to %s — run %q once and log in", d.Name, d.Bin)
		}
		out = append(out, a)
	}
	return out
}

// Preselected is the agent the setup starts on, "" when none is usable:
// prefer, when it is usable (the agent the seed would have taken — the
// config's or GUMMI_AGENT's), else the first usable one.
func Preselected(agents []Agent, prefer string) string {
	for _, a := range agents {
		if a.Name == prefer && a.Status == Usable {
			return a.Name
		}
	}
	for _, a := range agents {
		if a.Status == Usable {
			return a.Name
		}
	}
	return ""
}

// AskAgent says whether the Agent screen is shown: not when exactly one
// agent is usable (it is taken), and shown — hints and a single Continue —
// when none is.
func AskAgent(agents []Agent) bool {
	n := 0
	for _, a := range agents {
		if a.Status == Usable {
			n++
		}
	}
	return n != 1
}

// suggested is the model each backend's list is preselected on when it
// offers it: the CLI's own everyday alias where it has one, so the
// default does not go stale as model ids move.
var suggested = map[string][]string{
	"claude":      {"sonnet"},
	"copilot":     {"claude-sonnet-5", "gpt-5-mini"},
	"opencode":    {"anthropic/claude-sonnet-4-5"},
	"antigravity": {"gemini-4-neon-high"},
	"codex":       {"gpt-5.3-codex", "gpt-5.4"},
}

// Preselect is the list a backend's Models screen offers and its
// preselection: the suggested id when the list has it, else the first in
// the list. With an empty list the suggested ids are offered.
func Preselect(backend string, models []string) (list []string, model string) {
	list = slices.Clone(models)
	if len(list) == 0 {
		list = slices.Clone(suggested[backend])
	}
	if len(list) == 0 {
		return nil, ""
	}
	for _, id := range suggested[backend] {
		if slices.Contains(list, id) {
			return list, id
		}
	}
	return list, list[0]
}

// Wizard is everything both faces show.
type Wizard struct {
	Agents   []Agent
	Agent    string // the preselected agent
	AskAgent bool
}

// Build assembles the wizard: the agents, then for each usable one its
// models and preselections from models[name], which the caller fetched
// off any UI loop.
func Build(detected []agentcli.AgentCLI, signedOut func(string) bool, models map[string][]string, prefer string) Wizard {
	agents := Agents(detected, signedOut)
	for i := range agents {
		a := &agents[i]
		if a.Status == Usable {
			a.Models, a.Model = Preselect(a.Name, models[a.Name])
		}
	}
	return Wizard{Agents: agents, Agent: Preselected(agents, prefer), AskAgent: AskAgent(agents)}
}

// Answer is what a face posts back.
type Answer struct {
	Skip           bool
	Backend, Model string
}

// Check refuses an answer the wizard did not offer: an agent that is not
// usable, or a model not among that agent's. A Skip always passes.
func (w Wizard) Check(a Answer) error {
	if a.Skip {
		return nil
	}
	i := slices.IndexFunc(w.Agents, func(x Agent) bool { return x.Name == a.Backend })
	if i < 0 || w.Agents[i].Status != Usable {
		return fmt.Errorf("agent %q is not one the setup offers", a.Backend)
	}
	ag := w.Agents[i]
	if !slices.Contains(ag.Models, a.Model) {
		return fmt.Errorf("model %q is not one %s offers", a.Model, ag.Name)
	}
	return nil
}

// Saved is the notice after the wizard wrote the default agent.
func Saved(a Answer) string {
	return fmt.Sprintf("sessions start on %s, %s — pick another when you start one", a.Backend, a.Model)
}

// Skipped is the notice after the wizard closed with nothing written.
func Skipped() string {
	return "kept the agent's own default — pick an agent and model when you start a session"
}
