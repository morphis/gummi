package web

import (
	"net/http"
	"testing"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/webapi"
)

func TestSwarmSettingsRoute(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	h := newSessionDocsWorkspace(t, agent.NewFake("ok"))

	var settings webapi.Settings
	if st := h.get("/api/settings", &settings); st != http.StatusOK {
		t.Fatalf("GET /api/settings = %d", st)
	}
	if settings.Swarm == nil {
		t.Fatalf("GET /api/settings: swarm is nil")
	}
	if settings.Swarm.Orchestrator.Backend != "" || settings.Swarm.Executor.Backend != "" {
		t.Fatalf("initial swarm settings = %+v, want empty", settings.Swarm)
	}

	// Save orchestrator and executor models.
	want := webapi.SwarmModels{
		Orchestrator: webapi.SessionModel{Backend: "claude", Model: "claude-opus-4-6"},
		Executor:     webapi.SessionModel{Backend: "codex", Model: "gpt-5.4"},
	}
	if st := doJSON(t, h.c, http.MethodPut, h.http.URL, "/api/settings/swarm", want, &settings); st != http.StatusOK {
		t.Fatalf("PUT /api/settings/swarm = %d", st)
	}
	if settings.Swarm == nil || settings.Swarm.Orchestrator != want.Orchestrator || settings.Swarm.Executor != want.Executor {
		t.Fatalf("after PUT: swarm = %+v, want %+v", settings.Swarm, want)
	}

	// GET /api/settings reflects the saved models.
	settings = webapi.Settings{}
	if st := h.get("/api/settings", &settings); st != http.StatusOK {
		t.Fatalf("GET /api/settings after PUT = %d", st)
	}
	if settings.Swarm == nil || settings.Swarm.Orchestrator != want.Orchestrator || settings.Swarm.Executor != want.Executor {
		t.Fatalf("GET after PUT: swarm = %+v, want %+v", settings.Swarm, want)
	}

	// Model without backend is refused with 400.
	var errResp map[string]any
	if st := doJSON(t, h.c, http.MethodPut, h.http.URL, "/api/settings/swarm", webapi.SwarmModels{
		Executor: webapi.SessionModel{Model: "gpt-5.4"},
	}, &errResp); st != http.StatusBadRequest {
		t.Fatalf("model without backend = %d, want 400 (%+v)", st, errResp)
	}

	// Clearing both roles resets them to empty.
	if st := doJSON(t, h.c, http.MethodPut, h.http.URL, "/api/settings/swarm", webapi.SwarmModels{}, &settings); st != http.StatusOK {
		t.Fatalf("PUT clear = %d", st)
	}
	if settings.Swarm == nil || settings.Swarm.Orchestrator.Backend != "" || settings.Swarm.Executor.Backend != "" {
		t.Fatalf("after clear: swarm = %+v, want empty", settings.Swarm)
	}
}
