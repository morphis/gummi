package engine

import (
	"context"
	"sync"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/config"
	"github.com/morphis/gummi/internal/firstrun"
)

// agentChoice is the backend and model a session, or one of gummi's own
// one-shot reads of it, runs on. An empty backend is the engine's default
// agent; an empty model is the one gummi pins for that agent
// (concreteModel), never the agent's own unseen default.
type agentChoice struct {
	Backend string
	Model   string
	Effort  string
}

// defaultMu guards the default choice, which the first-run setup and the
// settings may change while sessions read it.
var defaultMu sync.RWMutex

// defaultChoice is what a session runs on when nobody picked anything:
// the workspace's `agent:` block (Config.Backend and Config.Model).
func (e *Engine) defaultChoice() agentChoice {
	defaultMu.RLock()
	defer defaultMu.RUnlock()
	return agentChoice{Backend: e.cfg.Backend, Model: e.cfg.Model, Effort: e.cfg.Effort}
}

// DefaultChoice is the agent and model a new session runs on when nobody
// picked anything, both named: the default agent by its name, and a
// workspace that names no model by the one gummi pins for that agent
// (concreteModel). Either is empty only when there is no agent at all, or
// gummi knows no model for it.
func (e *Engine) DefaultChoice() (backend, model string) {
	c := e.defaultChoice()
	backend = e.backendName(c.Backend)
	return backend, e.concreteModel(backend, c.Model)
}

// backendName is backend, with the empty name (the default agent) said
// as that agent's own name.
func (e *Engine) backendName(backend string) string {
	if backend == "" {
		if a := e.agentFor(""); a != nil {
			return a.Name()
		}
	}
	return backend
}

// concreteModel is the model a session on backend runs on, never "the
// agent's own default": gummi cannot see which model an agent picks when
// it is handed none, so it never hands it none. model, when named; else
// the workspace's default model, when backend is the default agent; else
// the one the first-run setup would preselect for backend, out of the
// agent's catalog when the engine holds it (firstrun.Preselect). It never
// asks the agent: callers that may wait ask SessionModelCatalog first.
func (e *Engine) concreteModel(backend, model string) string {
	if m := e.namedModel(backend, model); m != "" {
		return m
	}
	var ids []string
	e.catalogMu.Lock()
	if c, ok := e.modelCatalog[backend]; ok && c.ok {
		ids = c.ids
	}
	e.catalogMu.Unlock()
	_, m := firstrun.Preselect(backend, ids)
	return m
}

// PinnedModel is the model a session on backend runs on when it names
// none (concreteModel), for a picker to offer under that agent.
func (e *Engine) PinnedModel(backend string) string {
	return e.concreteModel(e.backendName(backend), "")
}

// pinModel is concreteModel for a session about to start: it waits for
// the agent's catalog (cached, and bounded by ctx), so the model pinned is
// one the agent offers rather than a guess at one.
//
// It asks only when nothing else names a model: a session on the default
// agent of a workspace that names one starts at once.
func (e *Engine) pinModel(ctx context.Context, backend, model string) string {
	if m := e.namedModel(backend, model); m != "" {
		return m
	}
	_, _ = e.SessionModelCatalog(ctx, backend)
	return e.concreteModel(backend, "")
}

// namedModel is the model a person named for a session on backend: model
// itself, else the workspace's default model when backend is the default
// agent. Empty when they named none.
func (e *Engine) namedModel(backend, model string) string {
	if model != "" {
		return model
	}
	d := e.defaultChoice()
	if d.Model != "" && e.backendName(d.Backend) == backend {
		return d.Model
	}
	return ""
}

// SetDefaultChoice changes what a new session runs on when nobody picked
// anything, from the next session on: what the person wrote as the
// workspace's agent block (config.SetAgent) while the workspace runs.
func (e *Engine) SetDefaultChoice(backend, model string) {
	defaultMu.Lock()
	defer defaultMu.Unlock()
	e.cfg.Backend, e.cfg.Model = backend, model
}

// SwarmOrchestrator returns the configured default backend and model for a
// swarm coordinator or teamwork Project Orchestrator (config.yaml's
// swarm.orchestrator). Both are empty when unset.
func (e *Engine) SwarmOrchestrator() (backend, model string) {
	defaultMu.RLock()
	defer defaultMu.RUnlock()
	if e.cfg.Swarm == nil || e.cfg.Swarm.Orchestrator == nil {
		return "", ""
	}
	return e.cfg.Swarm.Orchestrator.Backend, e.cfg.Swarm.Orchestrator.Model
}

// SwarmExecutor returns the configured default backend and model for swarm
// and teamwork members (config.yaml's swarm.executor). Both are empty when
// unset.
func (e *Engine) SwarmExecutor() (backend, model string) {
	defaultMu.RLock()
	defer defaultMu.RUnlock()
	if e.cfg.Swarm == nil || e.cfg.Swarm.Executor == nil {
		return "", ""
	}
	return e.cfg.Swarm.Executor.Backend, e.cfg.Swarm.Executor.Model
}

// SetSwarmDefaults updates the default models for swarm and teamwork roles
// from the next swarm or member on.
func (e *Engine) SetSwarmDefaults(s *config.Swarm) {
	defaultMu.Lock()
	defer defaultMu.Unlock()
	if s.Empty() {
		e.cfg.Swarm = nil
		return
	}
	cp := &config.Swarm{}
	if s.Orchestrator != nil {
		o := *s.Orchestrator
		cp.Orchestrator = &o
	}
	if s.Executor != nil {
		x := *s.Executor
		cp.Executor = &x
	}
	e.cfg.Swarm = cp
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
