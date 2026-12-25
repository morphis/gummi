package config

import (
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"
)

// Swarm configures the default agent and model for swarm and teamwork roles:
// Orchestrator (a /swarm coordinator or a /teamwork Project Orchestrator) and
// Executor (members added to a swarm or teamwork). Either may be nil or empty
// to fall back to the workspace/session default.
type Swarm struct {
	Orchestrator *AgentDefault `yaml:"orchestrator,omitempty"`
	Executor     *AgentDefault `yaml:"executor,omitempty"`
}

// Empty reports whether neither Orchestrator nor Executor names a backend or model.
func (s *Swarm) Empty() bool {
	if s == nil {
		return true
	}
	return agentEmpty(s.Orchestrator) && agentEmpty(s.Executor)
}

func agentEmpty(a *AgentDefault) bool {
	return a == nil || (strings.TrimSpace(a.Backend) == "" && strings.TrimSpace(a.Model) == "")
}

// CheckSwarm refuses a swarm block whose orchestrator or executor names an
// unknown backend, or names a model without a backend.
func CheckSwarm(s *Swarm) error {
	if s == nil {
		return nil
	}
	if err := checkSwarmRole("orchestrator", s.Orchestrator); err != nil {
		return err
	}
	return checkSwarmRole("executor", s.Executor)
}

func checkSwarmRole(role string, a *AgentDefault) error {
	if a == nil {
		return nil
	}
	if strings.TrimSpace(a.Backend) == "" && strings.TrimSpace(a.Model) != "" {
		return fmt.Errorf("%s: name the agent the model %q is for", role, strings.TrimSpace(a.Model))
	}
	if err := CheckAgent(a); err != nil {
		return fmt.Errorf("%s: %w", role, err)
	}
	return nil
}

// SetSwarm writes the swarm block into the workspace config at path, leaving
// every other key and its comments where they were. A nil or empty s removes
// the block. A missing file is created.
func SetSwarm(path string, s *Swarm) error {
	if s.Empty() {
		return setKey(path, "swarm", nil, false)
	}
	if err := CheckSwarm(s); err != nil {
		return err
	}
	type pair struct {
		Backend string `yaml:"backend,omitempty"`
		Model   string `yaml:"model,omitempty"`
	}
	var written struct {
		Orchestrator *pair `yaml:"orchestrator,omitempty"`
		Executor     *pair `yaml:"executor,omitempty"`
	}
	if !agentEmpty(s.Orchestrator) {
		written.Orchestrator = &pair{
			Backend: strings.TrimSpace(s.Orchestrator.Backend),
			Model:   strings.TrimSpace(s.Orchestrator.Model),
		}
	}
	if !agentEmpty(s.Executor) {
		written.Executor = &pair{
			Backend: strings.TrimSpace(s.Executor.Backend),
			Model:   strings.TrimSpace(s.Executor.Model),
		}
	}
	var node yaml.Node
	if err := node.Encode(written); err != nil {
		return err
	}
	return setKey(path, "swarm", &node, false)
}

// mergeSwarm merges user and workspace swarm settings per role: a role set in
// the workspace overrides the user's, while an unset role inherits the user's.
func mergeSwarm(user, ws *Swarm, userPath, workspacePath string) (*Swarm, string) {
	var orch, exec *AgentDefault
	var fromUser, fromWS bool

	if ws != nil && !agentEmpty(ws.Orchestrator) {
		orch = ws.Orchestrator
		fromWS = true
	} else if user != nil && !agentEmpty(user.Orchestrator) {
		orch = user.Orchestrator
		fromUser = true
	}

	if ws != nil && !agentEmpty(ws.Executor) {
		exec = ws.Executor
		fromWS = true
	} else if user != nil && !agentEmpty(user.Executor) {
		exec = user.Executor
		fromUser = true
	}

	if orch == nil && exec == nil {
		return nil, "default"
	}
	var src string
	switch {
	case fromUser && fromWS:
		src = userPath + "," + workspacePath
	case fromWS:
		src = workspacePath
	default:
		src = userPath
	}
	return &Swarm{Orchestrator: orch, Executor: exec}, src
}
