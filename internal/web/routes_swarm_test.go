package web

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/webapi"
)

func TestCleanArtifactNameRejectsTraversal(t *testing.T) {
	allowed := []string{
		"BRIEF.md",
		"PLAN.md",
		"PROGRESS.md",
		"KNOWLEDGE.md",
		"PITFALLS.md",
		"handoffs/gen-1.md",
		"handoffs/gen-42.md",
	}
	for _, name := range allowed {
		if got, ok := cleanArtifactName(name); !ok || got != name {
			t.Errorf("cleanArtifactName(%q) = (%q, %v), want (%q, true)", name, got, ok, name)
		}
	}

	rejected := []string{
		"",
		"../secret.md",
		"handoffs/../../secret.md",
		"handoffs/../BRIEF.md",
		"/etc/passwd",
		"handoffs\\gen-1.md",
		"handoffs/other.md",
		"handoffs/sub/gen-1.md",
		"secret.txt",
		"./BRIEF.md",
		"BRIEF.md\x00.png",
	}
	for _, name := range rejected {
		if _, ok := cleanArtifactName(name); ok {
			t.Errorf("cleanArtifactName(%q) accepted, want rejected", name)
		}
	}
}

func TestSwarmAndTeamworkRoutes(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	h := newSessionDocsWorkspace(t, agent.NewFake("ok"))
	ctx := context.Background()
	now := time.Date(2026, 12, 28, 6, 30, 0, 0, time.UTC)

	sentinel := domain.Session{
		ID: "FF-601", Num: 601, Kind: domain.KindFreeform, Stage: domain.StageOpen,
		Title: "web-tw", Slug: "web-tw", CreatedAt: now, UpdatedAt: now,
	}
	orch := domain.Session{
		ID: "FF-602", Num: 602, Kind: domain.KindFreeform, Stage: domain.StageOpen,
		Title: "orchestrator · web-tw", Slug: "orchestrator-web-tw",
		Child: domain.ChildLink{Of: sentinel.ID}, CreatedAt: now, UpdatedAt: now,
	}
	worker := domain.Session{
		ID: "FF-603", Num: 603, Kind: domain.KindFreeform, Stage: domain.StageOpen,
		Title: "@worker", Slug: "worker",
		Child: domain.ChildLink{Of: orch.ID}, CreatedAt: now, UpdatedAt: now,
	}
	for _, s := range []domain.Session{sentinel, orch, worker} {
		if err := h.store.CreateSession(ctx, &s); err != nil {
			t.Fatal(err)
		}
	}
	swID := domain.SwarmID(orch.ID)
	if err := h.store.CreateSwarm(ctx, domain.Swarm{ID: swID, Name: "web-tw", Coordinator: orch.ID, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := h.store.AddMember(ctx, domain.SwarmMember{Swarm: swID, Name: "worker", Session: worker.ID, AddedAt: now}); err != nil {
		t.Fatal(err)
	}
	artDir := filepath.Join(h.root, ".gummi", "teamwork", "web-tw")
	if err := os.MkdirAll(filepath.Join(artDir, "handoffs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(artDir, "BRIEF.md"), []byte("# Brief\nhello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(artDir, "handoffs", "gen-1.md"), []byte("# Gen 1"), 0o644); err != nil {
		t.Fatal(err)
	}
	tw := domain.Teamwork{
		ID: domain.TeamworkID(sentinel.ID), Sentinel: sentinel.ID,
		Swarm: swID, Orchestrator: orch.ID, Project: "web-tw",
		Dir: h.root, Phase: domain.PhaseExecuting,
		Integrity: domain.IntegrityDevelopment, GateMode: domain.GateModeHuman, Generation: 1,
		CreatedAt: now,
	}
	if err := h.store.CreateTeamwork(ctx, tw); err != nil {
		t.Fatal(err)
	}
	if err := h.store.UpdateTeamwork(ctx, tw); err != nil {
		t.Fatal(err)
	}
	if _, err := h.store.AddMilestone(ctx, domain.Milestone{
		Teamwork: tw.ID, N: 1, Title: "M1", State: domain.MilestoneGated, Gate: "tests", UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}

	// Artifacts list.
	var list webapi.TeamworkArtifactList
	if st := h.get("/api/sessions/FF-601/teamwork/artifacts", &list); st != http.StatusOK {
		t.Fatalf("GET artifacts status=%d", st)
	}
	if len(list.Files) != 2 || list.Files[0] != "BRIEF.md" || list.Files[1] != "handoffs/gen-1.md" {
		t.Fatalf("artifacts list = %+v, want [BRIEF.md handoffs/gen-1.md]", list.Files)
	}

	// Read allowed artifact.
	var art webapi.TeamworkArtifactContent
	if st := h.get("/api/sessions/FF-601/teamwork/artifacts/BRIEF.md", &art); st != http.StatusOK {
		t.Fatalf("GET BRIEF.md status=%d", st)
	}
	if art.Name != "BRIEF.md" || art.Content != "# Brief\nhello" {
		t.Fatalf("artifact = %+v", art)
	}

	// Reject path traversal.
	for _, bad := range []string{"..%2Fsecret.md", "handoffs/..%2FBRIEF.md", "secret.txt"} {
		req, err := http.NewRequest(http.MethodGet, h.http.URL+"/api/sessions/FF-601/teamwork/artifacts/"+bad, bytes.NewReader(nil))
		if err != nil {
			t.Fatal(err)
		}
		resp, err := h.c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("GET artifact %q status=%d, want 400", bad, resp.StatusCode)
		}
	}

	// Milestone hold & approve.
	var okResp map[string]bool
	if st := doJSON(t, h.c, http.MethodPost, h.http.URL, "/api/sessions/FF-601/teamwork/milestones/1/hold", webapi.MilestoneHoldRequest{Note: "add tests"}, &okResp); st != http.StatusOK {
		t.Fatalf("POST hold status=%d", st)
	}
	// Re-gate before testing approve.
	if err := h.store.UpdateMilestone(ctx, tw.ID, 1, domain.MilestoneGated, "ready"); err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	stApprove := doJSON(t, h.c, http.MethodPost, h.http.URL, "/api/sessions/FF-601/teamwork/milestones/1/approve", map[string]any{}, &raw)
	if stApprove != http.StatusOK {
		t.Fatalf("POST approve status=%d body=%+v", stApprove, raw)
	}

	// Stop & retire member.
	if st := doJSON(t, h.c, http.MethodPost, h.http.URL, "/api/sessions/FF-601/swarm/members/worker/stop", map[string]any{}, &okResp); st != http.StatusOK {
		t.Fatalf("POST stop status=%d", st)
	}
	if st := doJSON(t, h.c, http.MethodPost, h.http.URL, "/api/sessions/FF-601/swarm/members/worker/retire", map[string]any{}, &okResp); st != http.StatusOK {
		t.Fatalf("POST retire status=%d", st)
	}
}
