package web

import (
	"context"
	"net/http"
	"os"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/morphis/gummi/internal/agentcli"
	"github.com/morphis/gummi/internal/config"
	"github.com/morphis/gummi/internal/ui"
	"github.com/morphis/gummi/internal/webapi"
)

// TestWebFirstRunWizard: the page reads the pending setup, an answer the
// setup did not offer is refused with the seed untouched, and the answer
// it did offer writes the default agent the terminal would.
func TestWebFirstRunWizard(t *testing.T) {
	b := newWorkspaceHarness(t)
	path := b.root + "/.gummi/config.yaml"
	seed := config.Template
	if err := os.WriteFile(path, []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := b.bridge.Do(context.Background(), func(m *ui.Shell) tea.Cmd {
		m.SetFirstRun(true)
		m.SetFirstRunProbe(ui.FirstRunProbe{
			Detect: func() []agentcli.AgentCLI {
				return []agentcli.AgentCLI{
					{Name: "copilot", Bin: "copilot"},
					{Name: "claude", Bin: "claude", Installed: true},
					{Name: "opencode", Bin: "opencode", Installed: true},
				}
			},
			SignedOut: func(n string) bool { return n == "opencode" },
			Models: func(_ context.Context, backend string) []string {
				return []string{"haiku", "opus", "sonnet"}
			},
		})
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	var got webapi.FirstRun
	b.must(http.StatusOK, http.MethodGet, "/api/firstrun", nil, &got)
	if !got.Pending || got.Agent != "claude" || got.AskAgent || len(got.Agents) != 3 {
		t.Fatalf("pending wizard reads %+v", got)
	}
	if a := got.Agents[1]; a.Status != "usable" || a.Model != "sonnet" || len(a.Models) != 3 {
		t.Errorf("claude = %+v", a)
	}
	if a := got.Agents[0]; a.Status != "not installed" || a.Hint == "" || a.Models == nil {
		t.Errorf("copilot = %+v", a)
	}

	var refused map[string]any
	for _, req := range []webapi.FirstRunRequest{
		{Agent: "claude", Model: "gpt-5"},
		{Agent: "opencode", Model: "opus"},
		{Agent: "copilot", Model: "opus"},
	} {
		if code := b.call(http.MethodPost, "/api/firstrun", req, &refused); code != http.StatusBadRequest {
			t.Errorf("%+v = %d %v, want 400", req, code, refused)
		}
	}
	if after, _ := os.ReadFile(path); string(after) != seed {
		t.Errorf("a refused answer changed the file:\n%s", after)
	}

	var done webapi.FirstRunDone
	b.must(http.StatusOK, http.MethodPost, "/api/firstrun", webapi.FirstRunRequest{Agent: "claude", Model: "opus"}, &done)
	if done.Notice == "" {
		t.Error("no notice")
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Agent == nil || cfg.Agent.Backend != "claude" || cfg.Agent.Model != "opus" {
		t.Fatalf("config.yaml's agent = %+v, want claude opus", cfg.Agent)
	}

	b.must(http.StatusOK, http.MethodGet, "/api/firstrun", nil, &got)
	if got.Pending {
		t.Errorf("still pending: %+v", got)
	}
	if code := b.call(http.MethodPost, "/api/firstrun", webapi.FirstRunRequest{Skip: true}, &refused); code != http.StatusConflict {
		t.Errorf("a second answer = %d, want 409", code)
	}
}
