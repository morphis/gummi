package config

import (
	"fmt"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// AgentDefault is the backend and model a session starts on when nobody
// picked one: config.yaml's `agent:` block.
type AgentDefault struct {
	Backend string `yaml:"backend"`
	Model   string `yaml:"model"`
}

// backends is every adapter name a session may run on. It mirrors the
// switch in cmd/gummi/main.go's buildAgents: anything else is a typo, so
// loading fails fast rather than falling through to the default backend.
var backends = []string{"claude", "copilot", "headless", "opencode"}

// Backends lists the adapter names a session may run on, sorted.
func Backends() []string { return slices.Clone(backends) }

// CheckAgent refuses an agent block naming an unknown backend. A nil block
// and an empty backend both pass: they mean the engine's default.
func CheckAgent(a *AgentDefault) error {
	if a == nil {
		return nil
	}
	if b := strings.TrimSpace(a.Backend); b != "" && !slices.Contains(backends, b) {
		return fmt.Errorf("unknown backend %q (known: %s)", b, strings.Join(backends, ", "))
	}
	return nil
}

// SetAgent writes the agent block into the workspace config at path,
// leaving every other key, and its comments, where they were. A missing
// file is created.
func SetAgent(path, backend, model string) error {
	a := AgentDefault{Backend: strings.TrimSpace(backend), Model: strings.TrimSpace(model)}
	if err := CheckAgent(&a); err != nil {
		return err
	}
	var written struct {
		Backend string `yaml:"backend,omitempty"`
		Model   string `yaml:"model,omitempty"`
	}
	written.Backend, written.Model = a.Backend, a.Model
	var node yaml.Node
	if err := node.Encode(written); err != nil {
		return err
	}
	return setKey(path, "agent", &node, false)
}
