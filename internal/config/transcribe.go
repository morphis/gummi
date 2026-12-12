package config

import (
	"fmt"
	"net/url"
	"os"
	"strings"

	"gopkg.in/yaml.v3"
)

// Transcribe configures a speech-to-text endpoint (such as Puder) for
// voice dictation in the web composer.
type Transcribe struct {
	// URL is the base HTTP(S) URL of an OpenAI-compatible Realtime
	// transcription server (e.g. "https://skoll.mab.systems").
	URL string `yaml:"url,omitempty"`
	// APIKey is the bearer token sent to the transcription server. When
	// empty, EffectiveAPIKey falls back to the PUDER_API_KEY env var.
	APIKey string `yaml:"api_key,omitempty"`
	// Model is the transcription model id (e.g. "cohere-transcribe-2-nano").
	// Optional: when empty, the server picks its default transcription model.
	Model string `yaml:"model,omitempty"`
	// Language is an ISO-639-1 language code (e.g. "en"), or empty for
	// auto-detection.
	Language string `yaml:"language,omitempty"`
	// Mode is Puder's transcript_mode: "clean" (default, empty) or "verbatim".
	Mode string `yaml:"mode,omitempty"`
}

// TranscribeMode values accepted in transcribe.mode.
const (
	TranscribeModeClean    = "clean"
	TranscribeModeVerbatim = "verbatim"
)

// TranscribeAPIKeyEnv is the environment variable consulted when
// transcribe.api_key is not set in config.yaml.
const TranscribeAPIKeyEnv = "PUDER_API_KEY" //nolint:gosec // env var name, not a credential

// Enabled reports whether voice transcription has a configured endpoint URL.
func (t *Transcribe) Enabled() bool {
	return t != nil && strings.TrimSpace(t.URL) != ""
}

// EffectiveAPIKey returns the configured API key, falling back to
// PUDER_API_KEY in the environment.
func (t *Transcribe) EffectiveAPIKey() string {
	if t != nil && strings.TrimSpace(t.APIKey) != "" {
		return strings.TrimSpace(t.APIKey)
	}
	return strings.TrimSpace(os.Getenv(TranscribeAPIKeyEnv))
}

// EffectiveMode returns "clean" or "verbatim" (defaulting to "clean").
func (t *Transcribe) EffectiveMode() string {
	if t != nil && strings.TrimSpace(t.Mode) == TranscribeModeVerbatim {
		return TranscribeModeVerbatim
	}
	return TranscribeModeClean
}

// Normalized returns a trimmed copy of t.
func (t Transcribe) Normalized() Transcribe {
	return Transcribe{
		URL:      strings.TrimRight(strings.TrimSpace(t.URL), "/"),
		APIKey:   strings.TrimSpace(t.APIKey),
		Model:    strings.TrimSpace(t.Model),
		Language: strings.TrimSpace(t.Language),
		Mode:     strings.TrimSpace(t.Mode),
	}
}

// CheckTranscribe validates a transcribe config block.
func CheckTranscribe(t *Transcribe) error {
	if t == nil {
		return nil
	}
	n := t.Normalized()
	if n.URL != "" {
		u, err := url.Parse(n.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("url must be an http:// or https:// URL with a host, got %q", n.URL)
		}
	}
	switch n.Mode {
	case "", TranscribeModeClean, TranscribeModeVerbatim:
	default:
		return fmt.Errorf("mode must be %q or %q, got %q", TranscribeModeClean, TranscribeModeVerbatim, n.Mode)
	}
	return nil
}

// SetTranscribe writes the transcribe block into the workspace config at path,
// leaving every other key and its comments untouched. When t is nil or its URL
// is empty, the transcribe key is removed.
func SetTranscribe(path string, t *Transcribe) error {
	if err := CheckTranscribe(t); err != nil {
		return err
	}
	if t == nil || strings.TrimSpace(t.URL) == "" {
		return setKey(path, "transcribe", nil, false)
	}
	n := t.Normalized()
	var node yaml.Node
	if err := node.Encode(n); err != nil {
		return err
	}
	return setKey(path, "transcribe", &node, false)
}
