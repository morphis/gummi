package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckTranscribe(t *testing.T) {
	ok := []*Transcribe{
		nil,
		{},
		{URL: "https://skoll.mab.systems", Model: "cohere-transcribe-2-nano", Language: "en", Mode: "clean"},
		{URL: "http://127.0.0.1:8080/", Mode: "verbatim"},
	}
	for _, tc := range ok {
		if err := CheckTranscribe(tc); err != nil {
			t.Errorf("CheckTranscribe(%+v) = %v, want nil", tc, err)
		}
	}

	bad := []*Transcribe{
		{URL: "ftp://example.com"},
		{URL: "skoll.mab.systems"},
		{URL: "https://"},
		{URL: "https://skoll.mab.systems", Mode: "fancy"},
	}
	for _, tc := range bad {
		if err := CheckTranscribe(tc); err == nil {
			t.Errorf("CheckTranscribe(%+v) = nil, want error", tc)
		}
	}
}

func TestSetTranscribePreservesOtherKeysAndRemovesOnEmpty(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	initial := "# workspace comment\nname: workshop\n"
	if err := os.WriteFile(path, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}

	want := &Transcribe{
		URL:      "https://skoll.mab.systems/",
		APIKey:   "pud_test_key",
		Model:    "cohere-transcribe-2-nano",
		Language: "en",
		Mode:     TranscribeModeClean,
	}
	if err := SetTranscribe(path, want); err != nil {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "# workspace comment") || !strings.Contains(string(raw), "name: workshop") {
		t.Fatalf("existing content clobbered:\n%s", raw)
	}

	got, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.Transcribe == nil || got.Transcribe.URL != "https://skoll.mab.systems" || got.Transcribe.APIKey != "pud_test_key" || got.Transcribe.Model != "cohere-transcribe-2-nano" {
		t.Fatalf("loaded transcribe = %+v", got.Transcribe)
	}

	if err := SetTranscribe(path, nil); err != nil {
		t.Fatal(err)
	}
	got, err = Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.Transcribe != nil {
		t.Fatalf("expected transcribe removed, got %+v", got.Transcribe)
	}
}

func TestTranscribeLayeredAndEnvFallback(t *testing.T) {
	dir := t.TempDir()
	userPath := filepath.Join(dir, "user.yaml")
	wsPath := filepath.Join(dir, "ws.yaml")

	if err := os.WriteFile(userPath, []byte("transcribe:\n  url: https://user.example\n  model: nano\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wsPath, []byte("name: local\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	merged, sources, err := LoadLayered(userPath, wsPath)
	if err != nil {
		t.Fatal(err)
	}
	if merged.Transcribe == nil || merged.Transcribe.URL != "https://user.example" || sources["transcribe"] != userPath {
		t.Fatalf("expected user transcribe fallback, got %+v (source=%q)", merged.Transcribe, sources["transcribe"])
	}

	t.Setenv(TranscribeAPIKeyEnv, "env_secret")
	if got := merged.Transcribe.EffectiveAPIKey(); got != "env_secret" {
		t.Fatalf("EffectiveAPIKey = %q, want env_secret", got)
	}

	if err := SetTranscribe(wsPath, &Transcribe{URL: "https://ws.example", APIKey: "ws_secret"}); err != nil {
		t.Fatal(err)
	}
	merged, sources, err = LoadLayered(userPath, wsPath)
	if err != nil {
		t.Fatal(err)
	}
	if merged.Transcribe == nil || merged.Transcribe.URL != "https://ws.example" || sources["transcribe"] != wsPath {
		t.Fatalf("expected workspace override, got %+v (source=%q)", merged.Transcribe, sources["transcribe"])
	}
	if got := merged.Transcribe.EffectiveAPIKey(); got != "ws_secret" {
		t.Fatalf("EffectiveAPIKey = %q, want ws_secret", got)
	}
}
