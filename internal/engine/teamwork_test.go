package engine

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/domain"
)

func TestOrchestratorSwarmToolsAndSentinelHint(t *testing.T) {
	tools := orchestratorSwarmTools()
	hasBoardPost := false
	for _, tool := range tools {
		if tool.Name == swarmStartToolName {
			t.Fatalf("orchestratorSwarmTools must omit %s", swarmStartToolName)
		}
		if tool.Name == boardPostToolName {
			hasBoardPost = true
			if !strings.Contains(tool.Description, "@sentinel") {
				t.Fatalf("orchestrator board_post description should mention @sentinel, got: %s", tool.Description)
			}
		}
	}
	if !hasBoardPost {
		t.Fatal("orchestratorSwarmTools missing board_post")
	}

	if !strings.Contains(teamworkSentinelHint, teamworkBriefDraftToolName) {
		t.Fatalf("teamworkSentinelHint should mention %s", teamworkBriefDraftToolName)
	}
	if !strings.Contains(teamworkSentinelHint, "do not call board_post before teamwork_begin") {
		t.Fatalf("teamworkSentinelHint should warn against board_post before teamwork_begin")
	}
	if !strings.Contains(teamworkSentinelHint, teamworkAuditStartToolName) {
		t.Fatalf("teamworkSentinelHint should mention %s", teamworkAuditStartToolName)
	}
}

func TestTeamworkScopingDraftBeginAuditAndFinish(t *testing.T) {
	ag := agent.NewFake("ack")
	ag.Caps = agent.Capabilities{ClientTools: true, Interrupt: true, UsageEvents: true}
	e := newEngine(t, ag)
	ctx := context.Background()

	sentinel := freeformSession(1, "Build widget")
	createSession(t, e.cfg.Store, sentinel)
	if err := e.cfg.Store.CreateTeamwork(ctx, domain.Teamwork{
		ID:        domain.TeamworkID(sentinel.ID),
		Sentinel:  sentinel.ID,
		CreatedAt: e.now(),
	}); err != nil {
		t.Fatal(err)
	}

	// P0.3: Draft brief during Scoping
	draftRes, err := e.teamworkBriefDraftText(ctx, sentinel, json.RawMessage(`{"project":"widget-app","integrity":"demo","brief":"Build a widget with tests."}`))
	if err != nil {
		t.Fatalf("teamworkBriefDraftText: %v", err)
	}
	draftPath := e.teamworkBriefDraftPath(sentinel.ID)
	if !strings.Contains(draftRes, draftPath) {
		t.Fatalf("draft response %q missing path %q", draftRes, draftPath)
	}
	draftData, err := os.ReadFile(draftPath)
	if err != nil {
		t.Fatalf("reading draft brief: %v", err)
	}
	if !strings.Contains(string(draftData), "Build a widget with tests.") {
		t.Fatalf("unexpected draft content: %s", draftData)
	}

	// Update the draft
	if _, err := e.teamworkBriefDraftText(ctx, sentinel, json.RawMessage(`{"brief":"Updated brief v2."}`)); err != nil {
		t.Fatalf("teamworkBriefDraftText update: %v", err)
	}
	draftData, err = os.ReadFile(draftPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(draftData), "Updated brief v2.") {
		t.Fatalf("draft was not updated: %s", draftData)
	}

	// P0.2: Begin teamwork sets Swarm.Name = slug and avoids duplicating teamworkOrchestratorHint
	beginRes, err := e.teamworkBeginText(ctx, sentinel, json.RawMessage(`{"project":"widget-app","brief":"Ship widget v1.","integrity":"development"}`))
	if err != nil {
		t.Fatalf("teamworkBeginText: %v", err)
	}
	if !strings.Contains(beginRes, "the teamwork is begun") {
		t.Fatalf("unexpected begin result: %s", beginRes)
	}

	// Draft should now be refused after Scoping
	if _, err := e.teamworkBriefDraftText(ctx, sentinel, json.RawMessage(`{"brief":"Too late"}`)); err == nil {
		t.Fatal("expected teamwork_brief_draft to fail after teamwork_begin")
	}

	tw, ok, err := e.cfg.Store.TeamworkOf(ctx, sentinel.ID)
	if err != nil || !ok {
		t.Fatalf("TeamworkOf: ok=%v err=%v", ok, err)
	}
	sw, err := e.cfg.Store.SwarmByID(ctx, tw.Swarm)
	if err != nil {
		t.Fatalf("SwarmByID: %v", err)
	}
	if sw.Name != "widget-app" {
		t.Fatalf("Swarm.Name = %q, want %q", sw.Name, "widget-app")
	}
	orchSess, err := e.cfg.Store.GetSession(ctx, tw.Orchestrator)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(orchSess.OneLiner, "Match active worker concurrency") || strings.Contains(orchSess.OneLiner, "between milestones, call teamwork_handoff") {
		t.Fatalf("kickoff prompt duplicated teamworkOrchestratorHint: %q", orchSess.OneLiner)
	}

	// P0.5: teamwork_read does not truncate notes at 200 runes
	longNote := strings.Repeat("v", 350) + "-END-MARKER"
	if _, err := e.teamworkPlanSetText(ctx, sentinel, json.RawMessage(`{"milestones":[{"title":"M1","gate":"tests pass"}]}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.teamworkMilestoneText(ctx, sentinel, json.RawMessage(`{"n":1,"state":"active","notes":"`+longNote+`"}`)); err != nil {
		t.Fatal(err)
	}
	readOut, err := e.teamworkReadText(ctx, sentinel)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(readOut, "-END-MARKER") {
		t.Fatalf("teamwork_read truncated milestone note: %s", readOut)
	}

	// P0.4: Spawn Success Auditor via teamwork_audit_start
	auditRes, err := e.teamworkAuditStartText(ctx, sentinel, json.RawMessage(`{"brief":"Check all acceptance criteria."}`))
	if err != nil {
		t.Fatalf("teamworkAuditStartText: %v", err)
	}
	tw, ok, err = e.cfg.Store.TeamworkOf(ctx, sentinel.ID)
	if err != nil || !ok || tw.SuccessAuditor == "" {
		t.Fatalf("expected tw.SuccessAuditor set after teamwork_audit_start: tw=%+v err=%v", tw, err)
	}
	if !strings.Contains(auditRes, string(tw.SuccessAuditor)) {
		t.Fatalf("audit result %q missing auditor id %s", auditRes, tw.SuccessAuditor)
	}

	// teamworkOfSession and teamworkDirOf resolve Success Auditor
	_, role, ok, err := e.teamworkOfSession(ctx, tw.SuccessAuditor)
	if err != nil || !ok || role != domain.SuccessAuditorName {
		t.Fatalf("teamworkOfSession(auditor) = (%q, %v, %v), want (%q, true, nil)", role, ok, err, domain.SuccessAuditorName)
	}
	dir, ok := e.teamworkDirOf(ctx, tw.SuccessAuditor)
	if !ok || dir != tw.Dir {
		t.Fatalf("teamworkDirOf(auditor) = (%q, %v), want (%q, true)", dir, ok, tw.Dir)
	}

	// teamworkToolsOf equips Success Auditor with board_post, board_read, teamwork_read
	auditorSess, err := e.cfg.Store.GetSession(ctx, tw.SuccessAuditor)
	if err != nil {
		t.Fatal(err)
	}
	audTools, audHint, ok := e.teamworkToolsOf(ctx, auditorSess)
	if !ok || !strings.Contains(audHint, "Success Auditor") {
		t.Fatalf("teamworkToolsOf(auditor) ok=%v hint=%q", ok, audHint)
	}
	toolNames := map[string]bool{}
	for _, td := range audTools {
		toolNames[td.Name] = true
	}
	if !toolNames[teamworkReadToolName] || !toolNames[boardPostToolName] || !toolNames[boardReadToolName] {
		t.Fatalf("Success Auditor missing required tools: %+v", toolNames)
	}

	// P0.7: saveInterruptedTeams includes mid-turn Sentinel, Success Auditor, and Orchestrator
	sentFF := &FreeformSession{id: sentinel.ID, sess: &Conversation{}}
	sentFF.sess.setBusy(true)
	audFF := &FreeformSession{id: tw.SuccessAuditor, sess: &Conversation{}}
	audFF.sess.setBusy(true)
	orchFF := &FreeformSession{id: tw.Orchestrator, sess: &Conversation{}}
	orchFF.sess.setBusy(true)
	e.saveInterruptedTeams([]*FreeformSession{sentFF, audFF, orchFF})

	raw, err := os.ReadFile(filepath.Join(e.cfg.Workspace.Root, ".gummi", "interrupted-teams.json"))
	if err != nil {
		t.Fatalf("reading interrupted-teams.json: %v", err)
	}
	var saved []interruptedTeam
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	byCoord := map[domain.SessionID]map[string]bool{}
	for _, item := range saved {
		byCoord[item.Coordinator] = map[string]bool{}
		for _, m := range item.Members {
			byCoord[item.Coordinator][m] = true
		}
	}
	if !byCoord[sentinel.ID][domain.SentinelName] || !byCoord[sentinel.ID][domain.SuccessAuditorName] {
		t.Fatalf("sentinel interrupted record missing sentinel or success-auditor: %+v", saved)
	}
	if !byCoord[tw.Orchestrator][domain.OrchestratorName] {
		t.Fatalf("orchestrator interrupted record missing orchestrator role name: %+v", saved)
	}

	// teamwork_finish reports the Success Auditor session and stage
	finRes, err := e.teamworkFinishText(ctx, sentinel, json.RawMessage(`{"summary":"All done."}`))
	if err != nil {
		t.Fatalf("teamworkFinishText: %v", err)
	}
	if !strings.Contains(finRes, string(tw.SuccessAuditor)) {
		t.Fatalf("teamwork_finish should mention success auditor %s, got: %s", tw.SuccessAuditor, finRes)
	}
}
