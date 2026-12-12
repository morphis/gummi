package ui

import (
	"fmt"
	"os"
	"strings"

	"github.com/morphis/gummi/internal/config"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/webapi"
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

// loadTranscribe reads the layered transcribe configuration into memory.
func (m *Shell) loadTranscribe() {
	if c, _, err := m.layeredConfig(); err == nil {
		m.transcribe = c.Transcribe
	}
}

// transcribeSettings projects m.transcribe for GET /api/settings without
// exposing the raw API key.
func (m *Shell) transcribeSettings() *webapi.TranscribeSettings {
	envKey := strings.TrimSpace(os.Getenv(config.TranscribeAPIKeyEnv)) != ""
	if m.transcribe == nil {
		return &webapi.TranscribeSettings{
			Enabled:   false,
			EnvAPIKey: envKey,
			Mode:      config.TranscribeModeClean,
		}
	}
	t := m.transcribe.Normalized()
	return &webapi.TranscribeSettings{
		Enabled:   t.Enabled(),
		URL:       t.URL,
		HasAPIKey: t.APIKey != "",
		EnvAPIKey: envKey,
		Model:     t.Model,
		Language:  t.Language,
		Mode:      t.EffectiveMode(),
	}
}

// setTranscribe validates and persists the workspace's transcribe settings.
func (m *Shell) setTranscribe(req webapi.TranscribeRequest) error {
	next := config.Transcribe{
		URL:      strings.TrimSpace(req.URL),
		APIKey:   strings.TrimSpace(req.APIKey),
		Model:    strings.TrimSpace(req.Model),
		Language: strings.TrimSpace(req.Language),
		Mode:     strings.TrimSpace(req.Mode),
	}
	if next.APIKey == "" && !req.ClearKey && m.transcribe != nil {
		next.APIKey = m.transcribe.APIKey
	}
	var toSave *config.Transcribe
	if next.URL != "" {
		n := next.Normalized()
		toSave = &n
	}
	if err := config.SetTranscribe(m.ws.ConfigFile(), toSave); err != nil {
		return err
	}
	m.loadTranscribe()
	return nil
}
