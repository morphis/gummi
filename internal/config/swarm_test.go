package config

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestSetSwarmRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")

	want := &Swarm{
		Orchestrator: &AgentDefault{Backend: "claude", Model: "claude-opus-4-6"},
		Executor:     &AgentDefault{Backend: "codex", Model: "gpt-5.4"},
	}
	if err := SetSwarm(path, want); err != nil {
		t.Fatalf("SetSwarm: %v", err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.Swarm == nil || got.Swarm.Orchestrator == nil || got.Swarm.Executor == nil {
		t.Fatalf("Swarm = %+v, want both roles", got.Swarm)
	}
	if got.Swarm.Orchestrator.Backend != "claude" || got.Swarm.Orchestrator.Model != "claude-opus-4-6" {
		t.Errorf("Orchestrator = %+v", got.Swarm.Orchestrator)
	}
	if got.Swarm.Executor.Backend != "codex" || got.Swarm.Executor.Model != "gpt-5.4" {
		t.Errorf("Executor = %+v", got.Swarm.Executor)
	}

	// Clearing removes the block cleanly.
	if err := SetSwarm(path, nil); err != nil {
		t.Fatalf("SetSwarm(nil): %v", err)
	}
	got, err = Load(path)
	if err != nil {
		t.Fatalf("Load after clear: %v", err)
	}
	if got.Swarm != nil {
		t.Errorf("Swarm after clear = %+v, want nil", got.Swarm)
	}
}

func TestCheckSwarmValidation(t *testing.T) {
	cases := []struct {
		name string
		s    *Swarm
		want string
	}{
		{
			name: "unknown orchestrator backend",
			s:    &Swarm{Orchestrator: &AgentDefault{Backend: "bogus"}},
			want: "orchestrator: unknown backend",
		},
		{
			name: "executor model without backend",
			s:    &Swarm{Executor: &AgentDefault{Model: "gpt-5.4"}},
			want: "executor: name the agent",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := CheckSwarm(tc.s)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("CheckSwarm = %v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestLoadLayeredSwarmPerRoleMerge(t *testing.T) {
	dir := t.TempDir()
	userPath := filepath.Join(dir, "user.yaml")
	wsPath := filepath.Join(dir, "ws.yaml")

	if err := SetSwarm(userPath, &Swarm{
		Orchestrator: &AgentDefault{Backend: "claude", Model: "opus"},
		Executor:     &AgentDefault{Backend: "codex", Model: "gpt-5.4"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := SetSwarm(wsPath, &Swarm{
		Executor: &AgentDefault{Backend: "antigravity", Model: "gemini-helium"},
	}); err != nil {
		t.Fatal(err)
	}

	merged, sources, err := LoadLayered(userPath, wsPath)
	if err != nil {
		t.Fatalf("LoadLayered: %v", err)
	}
	if merged.Swarm == nil || merged.Swarm.Orchestrator == nil || merged.Swarm.Executor == nil {
		t.Fatalf("merged.Swarm = %+v", merged.Swarm)
	}
	if merged.Swarm.Orchestrator.Backend != "claude" || merged.Swarm.Orchestrator.Model != "opus" {
		t.Errorf("Orchestrator = %+v, want user's claude/opus", merged.Swarm.Orchestrator)
	}
	if merged.Swarm.Executor.Backend != "antigravity" || merged.Swarm.Executor.Model != "gemini-helium" {
		t.Errorf("Executor = %+v, want workspace's antigravity/gemini-helium", merged.Swarm.Executor)
	}
	if sources["swarm"] != userPath+","+wsPath {
		t.Errorf("sources[swarm] = %q, want %q", sources["swarm"], userPath+","+wsPath)
	}
}
