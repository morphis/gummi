package engine

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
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

func TestTeamworkP1IntegrityRulesAndHints(t *testing.T) {
	dev := integrityRules(domain.IntegrityDevelopment)
	if !strings.Contains(dev, "t.Skip") || !strings.Contains(dev, "mocked") {
		t.Fatalf("development integrity rules missing expected checks: %s", dev)
	}
	demo := integrityRules(domain.IntegrityDemo)
	if !strings.Contains(demo, "hidden evaluation") || !strings.Contains(demo, "End-to-end runnable demo") {
		t.Fatalf("demo integrity rules missing expected checks: %s", demo)
	}
	bench := integrityRules(domain.IntegrityBenchmark)
	if !strings.Contains(bench, "baseline/reproducibility") || !strings.Contains(bench, "hidden evaluation") {
		t.Fatalf("benchmark integrity rules missing expected checks: %s", bench)
	}

	if !strings.Contains(teamworkSentinelHint, "gate mode") || !strings.Contains(teamworkSentinelHint, "(1)") || !strings.Contains(teamworkSentinelHint, "(4)") {
		t.Fatalf("teamworkSentinelHint missing gate_mode or 4 scoping questions: %s", teamworkSentinelHint)
	}
	if !strings.Contains(teamworkOrchestratorHint, "read_only: true") || !strings.Contains(teamworkOrchestratorHint, "owns") {
		t.Fatalf("teamworkOrchestratorHint missing read_only / owns guidance: %s", teamworkOrchestratorHint)
	}
	if !strings.Contains(teamworkOrchestratorHint, "small vertical end-to-end testable slices") ||
		!strings.Contains(teamworkOrchestratorHint, "behavioral contract checklist") ||
		!strings.Contains(teamworkOrchestratorHint, "full mechanical preflight") ||
		!strings.Contains(teamworkOrchestratorHint, "soft-steer it to checkpoint") {
		t.Fatalf("teamworkOrchestratorHint missing vertical-slice / behavioral-checklist / preflight / checkpoint guidance: %s", teamworkOrchestratorHint)
	}
}

func TestTeamworkP1GateModeLedgerAndControls(t *testing.T) {
	ag := agent.NewFake("ack")
	ag.Caps = agent.Capabilities{ClientTools: true, Interrupt: true, UsageEvents: true}
	e := newEngine(t, ag)
	ctx := context.Background()

	// Autonomous mode (default)
	sentAuto := freeformSession(10, "Auto teamwork")
	createSession(t, e.cfg.Store, sentAuto)
	if err := e.cfg.Store.CreateTeamwork(ctx, domain.Teamwork{
		ID: domain.TeamworkID(sentAuto.ID), Sentinel: sentAuto.ID, CreatedAt: e.now(),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.teamworkBeginText(ctx, sentAuto, json.RawMessage(`{"project":"auto-proj","brief":"Build autonomously."}`)); err != nil {
		t.Fatalf("teamworkBeginText auto: %v", err)
	}
	twAuto, ok, err := e.cfg.Store.TeamworkOf(ctx, sentAuto.ID)
	if err != nil || !ok {
		t.Fatalf("TeamworkOf auto: ok=%v err=%v", ok, err)
	}
	if twAuto.GateMode != domain.GateModeAutonomous || twAuto.Generation != 1 {
		t.Fatalf("twAuto gate_mode=%q gen=%d, want autonomous/1", twAuto.GateMode, twAuto.Generation)
	}
	orchAuto, err := e.cfg.Store.GetSession(ctx, twAuto.Orchestrator)
	if err != nil {
		t.Fatal(err)
	}

	// Orchestrator carries milestone_add, milestone_update, and note_append.
	orchTools, orchHint, ok := e.teamworkToolsOf(ctx, orchAuto)
	if !ok {
		t.Fatal("expected teamworkToolsOf true for orchestrator")
	}
	has := map[string]bool{}
	for _, td := range orchTools {
		has[td.Name] = true
	}
	for _, want := range []string{teamworkMilestoneAddToolName, teamworkMilestoneToolName, teamworkNoteAppendToolName, teamworkReadToolName, teamworkHandoffToolName} {
		if !has[want] {
			t.Fatalf("orchestrator missing tool %s: %+v", want, has)
		}
	}
	if !strings.Contains(orchHint, "Integrity rules (development)") || !strings.Contains(orchHint, "Autonomous mode:") {
		t.Fatalf("orchestrator hint missing integrity/autonomous rules: %s", orchHint)
	}

	// Plan set + milestone_add preserve existing rows.
	if _, err := e.teamworkPlanSetText(ctx, sentAuto, json.RawMessage(`{"milestones":[{"title":"Core","gate":"tests","track":"backend"}]}`)); err != nil {
		t.Fatal(err)
	}
	addOut, err := e.teamworkMilestoneAddText(ctx, orchAuto, json.RawMessage(`{"title":"UI","gate":"e2e","track":"frontend","depends_on":[1],"assignees":["@ui-worker"]}`))
	if err != nil {
		t.Fatalf("teamworkMilestoneAddText: %v", err)
	}
	if !strings.Contains(addOut, "added milestone 2") {
		t.Fatalf("unexpected add output: %s", addOut)
	}

	// Advisory dependency warning when activating #2 while #1 is pending.
	actOut, err := e.teamworkMilestoneText(ctx, orchAuto, json.RawMessage(`{"n":2,"state":"active"}`))
	if err != nil {
		t.Fatalf("teamworkMilestoneText active: %v", err)
	}
	if !strings.Contains(actOut, "warning: unmet dependencies") || !strings.Contains(actOut, "#1") {
		t.Fatalf("expected unmet dependency warning, got: %s", actOut)
	}

	// Autonomous done requires evidence or notes.
	if _, err := e.teamworkMilestoneText(ctx, orchAuto, json.RawMessage(`{"n":1,"state":"done"}`)); err == nil {
		t.Fatal("expected autonomous done without evidence/notes to fail")
	}
	if _, err := e.teamworkMilestoneText(ctx, orchAuto, json.RawMessage(`{"n":1,"state":"done","evidence":["board:#42"]}`)); err != nil {
		t.Fatalf("autonomous done with evidence failed: %v", err)
	}

	readOut, err := e.teamworkReadText(ctx, orchAuto)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"gate_mode autonomous", "gen 1", "track: frontend", "depends_on: #1", "assignees: @ui-worker", "evidence: board:#42"} {
		if !strings.Contains(readOut, want) {
			t.Fatalf("teamwork_read missing %q:\n%s", want, readOut)
		}
	}

	// Artifacts exist and reflect updates.
	artDir, ok, err := e.TeamworkArtifactsDir(ctx, orchAuto.ID)
	if err != nil || !ok {
		t.Fatalf("TeamworkArtifactsDir: dir=%q ok=%v err=%v", artDir, ok, err)
	}
	planBytes, err := os.ReadFile(filepath.Join(artDir, "PLAN.md"))
	if err != nil {
		t.Fatalf("reading PLAN.md: %v", err)
	}
	if !strings.Contains(string(planBytes), "Core") || !strings.Contains(string(planBytes), "frontend") {
		t.Fatalf("PLAN.md missing expected rows:\n%s", planBytes)
	}
	progBytes, err := os.ReadFile(filepath.Join(artDir, "PROGRESS.md"))
	if err != nil {
		t.Fatalf("reading PROGRESS.md: %v", err)
	}
	if !strings.Contains(string(progBytes), "1 / 2 done") || !strings.Contains(string(progBytes), "board:#42") {
		t.Fatalf("PROGRESS.md missing live status:\n%s", progBytes)
	}

	// Human gate mode: Orchestrator cannot mark done directly.
	sentHuman := freeformSession(11, "Human teamwork")
	createSession(t, e.cfg.Store, sentHuman)
	if err := e.cfg.Store.CreateTeamwork(ctx, domain.Teamwork{
		ID: domain.TeamworkID(sentHuman.ID), Sentinel: sentHuman.ID, CreatedAt: e.now(),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.teamworkBeginText(ctx, sentHuman, json.RawMessage(`{"project":"human-proj","brief":"Build with human gates.","gate_mode":"human","integrity":"demo"}`)); err != nil {
		t.Fatalf("teamworkBeginText human: %v", err)
	}
	twHuman, _, err := e.cfg.Store.TeamworkOf(ctx, sentHuman.ID)
	if err != nil {
		t.Fatal(err)
	}
	if twHuman.GateMode != domain.GateModeHuman {
		t.Fatalf("twHuman.GateMode = %q, want human", twHuman.GateMode)
	}
	orchHuman, err := e.cfg.Store.GetSession(ctx, twHuman.Orchestrator)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.teamworkPlanSetText(ctx, sentHuman, json.RawMessage(`{"milestones":[{"title":"M1","gate":"human review"}]}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.teamworkMilestoneText(ctx, orchHuman, json.RawMessage(`{"n":1,"state":"done","evidence":["board:#1"]}`)); err == nil {
		t.Fatal("expected human gate_mode to refuse Orchestrator marking done directly")
	}
	if _, err := e.teamworkMilestoneText(ctx, orchHuman, json.RawMessage(`{"n":1,"state":"gated","evidence":["board:#1"]}`)); err != nil {
		t.Fatalf("human gate_mode should allow gated: %v", err)
	}

	// HoldMilestone returns milestone to active with note and posts to board.
	if err := e.HoldMilestone(ctx, sentHuman.ID, 1, "add edge test"); err != nil {
		t.Fatalf("HoldMilestone: %v", err)
	}
	ms, err := e.cfg.Store.Milestones(ctx, twHuman.ID)
	if err != nil || len(ms) != 1 || ms[0].State != domain.MilestoneActive || ms[0].Notes != "add edge test" {
		t.Fatalf("after HoldMilestone: %+v err=%v", ms, err)
	}

	// ApproveMilestone marks done and posts to board.
	if err := e.ApproveMilestone(ctx, sentHuman.ID, 1); err != nil {
		t.Fatalf("ApproveMilestone: %v", err)
	}
	ms, err = e.cfg.Store.Milestones(ctx, twHuman.ID)
	if err != nil || len(ms) != 1 || ms[0].State != domain.MilestoneDone {
		t.Fatalf("after ApproveMilestone: %+v err=%v", ms, err)
	}
	posts, err := e.cfg.Store.PostsSince(ctx, twHuman.Swarm, 0)
	if err != nil {
		t.Fatal(err)
	}
	var sawHold, sawApprove bool
	for _, p := range posts {
		if strings.Contains(p.Text, "Milestone #1 held: add edge test") {
			sawHold = true
		}
		if strings.Contains(p.Text, "Milestone #1 approved by user") {
			sawApprove = true
		}
	}
	if !sawHold || !sawApprove {
		t.Fatalf("expected hold & approve board posts, got: %+v", posts)
	}
}

func TestTeamworkP1HandoffArchiveAndNudge(t *testing.T) {
	ag := agent.NewFake("ack")
	ag.Caps = agent.Capabilities{ClientTools: true, Interrupt: true, UsageEvents: true}
	e := newEngine(t, ag)
	ctx := context.Background()

	sentinel := freeformSession(12, "Handoff teamwork")
	createSession(t, e.cfg.Store, sentinel)
	if err := e.cfg.Store.CreateTeamwork(ctx, domain.Teamwork{
		ID: domain.TeamworkID(sentinel.ID), Sentinel: sentinel.ID, CreatedAt: e.now(),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.teamworkBeginText(ctx, sentinel, json.RawMessage(`{"project":"handoff-proj","brief":"Long project."}`)); err != nil {
		t.Fatal(err)
	}
	tw, _, err := e.cfg.Store.TeamworkOf(ctx, sentinel.ID)
	if err != nil {
		t.Fatal(err)
	}

	// Nudge threshold check: silent below 65%, fires once at >= 65%.
	if got := e.maybeNudgeOrchestratorHandoff(ctx, tw.Orchestrator, 60); got != "" {
		t.Fatalf("expected no nudge at 60%%, got %q", got)
	}
	if got := e.maybeNudgeOrchestratorHandoff(ctx, tw.Orchestrator, 68); !strings.Contains(got, "teamwork_handoff") {
		t.Fatalf("expected nudge at 68%%, got %q", got)
	}
	if got := e.maybeNudgeOrchestratorHandoff(ctx, tw.Orchestrator, 75); got != "" {
		t.Fatalf("expected nudge not to repeat in same generation, got %q", got)
	}

	ff := e.Freeform(tw.Orchestrator)
	if ff == nil {
		t.Fatal("orchestrator FreeformSession not live")
	}
	sess := ff.Conversation()
	sess.appendUserAs("prior turn message", "")
	if sent := ff.finishHandoff(ctx, sess, "Moving to M2"); !sent {
		t.Fatal("finishHandoff returned sent=false")
	}

	updated, _, err := e.cfg.Store.TeamworkOf(ctx, sentinel.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Generation != 2 || updated.Orchestrator != tw.Orchestrator {
		t.Fatalf("after handoff: gen=%d orch=%s, want gen=2 orch=%s", updated.Generation, updated.Orchestrator, tw.Orchestrator)
	}
	archivePath := filepath.Join(e.teamworkArtifactsRoot("handoff-proj"), "handoffs", "gen-1.md")
	data, err := os.ReadFile(archivePath)
	if err != nil {
		t.Fatalf("reading archived gen-1.md: %v", err)
	}
	if !strings.Contains(string(data), "Moving to M2") || !strings.Contains(string(data), "prior turn message") {
		t.Fatalf("gen-1.md missing summary or transcript:\n%s", data)
	}
	posts, err := e.cfg.Store.PostsSince(ctx, tw.Swarm, 0)
	if err != nil {
		t.Fatal(err)
	}
	var sawArchive bool
	for _, p := range posts {
		if strings.Contains(p.Text, "handoffs/gen-1.md") && strings.Contains(p.Text, "generation 2") {
			sawArchive = true
		}
	}
	if !sawArchive {
		t.Fatalf("expected board post naming gen-1 archive, got: %+v", posts)
	}

	// After generation increment, nudge can fire again for gen 2.
	if got := e.maybeNudgeOrchestratorHandoff(ctx, tw.Orchestrator, 70); !strings.Contains(got, "generation 2") {
		t.Fatalf("expected nudge for generation 2, got %q", got)
	}
}

func TestTeamworkP1NotesSeedNoOverwriteAndConcurrentAppend(t *testing.T) {
	ag := agent.NewFake("ack")
	ag.Caps = agent.Capabilities{ClientTools: true, Interrupt: true, UsageEvents: true}
	e := newEngine(t, ag)
	ctx := context.Background()

	sentinel := freeformSession(13, "Notes teamwork")
	createSession(t, e.cfg.Store, sentinel)
	if err := e.cfg.Store.CreateTeamwork(ctx, domain.Teamwork{
		ID: domain.TeamworkID(sentinel.ID), Sentinel: sentinel.ID, CreatedAt: e.now(),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.teamworkBeginText(ctx, sentinel, json.RawMessage(`{"project":"notes-proj","brief":"Share knowledge."}`)); err != nil {
		t.Fatal(err)
	}
	tw, _, err := e.cfg.Store.TeamworkOf(ctx, sentinel.ID)
	if err != nil {
		t.Fatal(err)
	}
	root := e.teamworkArtifactsRoot("notes-proj")
	kPath := filepath.Join(root, "KNOWLEDGE.md")
	if err := os.WriteFile(kPath, []byte("# custom\nexisting fact\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := e.seedTeamworkNotes(tw); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(kPath)
	if err != nil || !strings.Contains(string(got), "existing fact") {
		t.Fatalf("seedTeamworkNotes overwrote existing KNOWLEDGE.md: %q err=%v", got, err)
	}

	const n = 10
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := range n {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			args, _ := json.Marshal(map[string]string{
				"file":  "knowledge",
				"entry": strings.Repeat("x", 1) + string(rune('A'+idx)),
			})
			_, aerr := e.teamworkNoteAppendText(ctx, sentinel, args)
			if aerr != nil {
				errs <- aerr
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for aerr := range errs {
		t.Fatalf("concurrent teamwork_note_append error: %v", aerr)
	}
	final, err := os.ReadFile(kPath)
	if err != nil {
		t.Fatal(err)
	}
	for i := range n {
		needle := "@" + domain.SentinelName + "] x" + string(rune('A'+i))
		if !strings.Contains(string(final), needle) && !strings.Contains(string(final), domain.SentinelName+"] x"+string(rune('A'+i))) {
			t.Fatalf("missing appended entry %d (%q) in:\n%s", i, needle, final)
		}
	}
}
