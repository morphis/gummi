package engine

import (
	"sync"

	"github.com/morphis/gummi/internal/agent"
)

// agentChoice is the backend and model a session, or one of gummi's own
// one-shot reads of it, runs on. An empty backend is the engine's default
// agent; an empty model is that agent's own default.
type agentChoice struct {
	Backend string
	Model   string
}

// defaultMu guards the default choice, which the first-run setup and the
// settings may change while sessions read it.
var defaultMu sync.RWMutex

// defaultChoice is what a session runs on when nobody picked anything:
// the workspace's `agent:` block (Config.Backend and Config.Model).
func (e *Engine) defaultChoice() agentChoice {
	defaultMu.RLock()
	defer defaultMu.RUnlock()
	return agentChoice{Backend: e.cfg.Backend, Model: e.cfg.Model}
}

// DefaultChoice is the agent and model a new session runs on when nobody
// picked anything; either may be empty (the default agent, its own
// default model).
func (e *Engine) DefaultChoice() (backend, model string) {
	c := e.defaultChoice()
	return c.Backend, c.Model
}

// SetDefaultChoice changes what a new session runs on when nobody picked
// anything, from the next session on: what the person wrote as the
// workspace's agent block (config.SetAgent) while the workspace runs.
func (e *Engine) SetDefaultChoice(backend, model string) {
	defaultMu.Lock()
	defer defaultMu.Unlock()
	e.cfg.Backend, e.cfg.Model = backend, model
}

// agentFor returns the Agent for the given backend name: one the workspace
// launched, or one started since for a session. An empty name, or a
// backend never started, resolves to the engine's default agent (the entry
// stored under the "" key in cfg.Agents). Returns nil when the engine has
// no agents at all.
func (e *Engine) agentFor(backend string) agent.Agent {
	if backend != "" {
		if a := e.knownAgent(backend); a != nil {
			return a
		}
	}
	return e.cfg.Agents[""]
}

// defaultAgent returns the engine's default backend, or nil when none is
// configured.
func (e *Engine) defaultAgent() agent.Agent { return e.agentFor("") }
