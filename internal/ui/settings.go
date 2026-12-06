package ui

import (
	"fmt"

	"github.com/morphis/gummi/internal/config"
	"github.com/morphis/gummi/internal/engine"
)

// setName stores the instance name in the workspace config and shows it
// at once.
func (m *Shell) setName(name string) error {
	name, err := config.ValidateName(name)
	if err != nil {
		return err
	}
	if err := config.SetName(m.ws.ConfigFile(), name); err != nil {
		return err
	}
	m.name = name
	return nil
}

// agentDefault is the workspace's default agent and model: the live
// engine's, else the config's.
func (m *Shell) agentDefault() (backend, model string) {
	if m.engine != nil {
		return m.engine.DefaultChoice()
	}
	if c, _, err := m.layeredConfig(); err == nil && c.Agent != nil {
		return c.Agent.Backend, c.Agent.Model
	}
	return "", ""
}

func (m *Shell) layeredConfig() (config.Config, map[string]string, error) {
	userPath, err := config.UserConfigPath()
	if err != nil {
		userPath = ""
	}
	return config.LoadLayered(userPath, m.ws.ConfigFile())
}

// setAgent stores the workspace's default agent and model in its config
// and makes them the live engine's: new sessions start on them.
func (m *Shell) setAgent(backend, model string) error {
	if backend == "" && model != "" {
		return fmt.Errorf("name the agent the model %q is for", model)
	}
	if backend != "" {
		if err := engine.CheckSessionModel(backend, model); err != nil {
			return err
		}
	}
	if err := config.SetAgent(m.ws.ConfigFile(), backend, model); err != nil {
		return err
	}
	if m.engine != nil {
		m.engine.SetDefaultChoice(backend, model)
	}
	return nil
}

// loadName reads the instance name the workspace config holds.
func (m *Shell) loadName() {
	if c, err := config.Load(m.ws.ConfigFile()); err == nil {
		m.name = c.Name
	}
}
