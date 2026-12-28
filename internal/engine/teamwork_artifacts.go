package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/atomicfile"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/gummidir"
)

const (
	teamworkNoteAppendToolName = "teamwork_note_append"
	handoffNudgeContextPct     = 65
)

var (
	teamworkNoteMu    sync.Map // map[string]*sync.Mutex keyed by teamwork ID
	handoffNudgedGens sync.Map // map[domain.SessionID]int keyed by orchestrator session ID
)

func teamworkNoteMutex(teamworkID string) *sync.Mutex {
	mu, _ := teamworkNoteMu.LoadOrStore(teamworkID, &sync.Mutex{})
	return mu.(*sync.Mutex)
}

func teamworkNoteAppendTool() agent.ToolDef {
	return mkTool(teamworkNoteAppendToolName,
		"Append a short, attributed note to the teamwork's shared KNOWLEDGE.md or PITFALLS.md under .gummi/teamwork/<project>/. "+
			"Safe to call concurrently from parallel workers; entries are stamped with the current date and your role.",
		map[string]any{
			"file":  str("Which shared note file to append to: knowledge or pitfalls."),
			"entry": str("One concise fact, convention, dead end, or trap to record for future agents."),
		}, "file", "entry")
}

// teamworkArtifactsRoot returns .gummi/teamwork/<project> for a project slug.
func (e *Engine) teamworkArtifactsRoot(project string) string {
	if e.cfg.Workspace.Root == "" || project == "" {
		return ""
	}
	return gummidir.Path(e.cfg.Workspace.Root, "teamwork", project)
}

// TeamworkArtifactsDir returns the .gummi/teamwork/<project> directory for the
// teamwork that sessionID belongs to (as Sentinel, Orchestrator, Success
// Auditor, or a roster member).
func (e *Engine) TeamworkArtifactsDir(ctx context.Context, sessionID domain.SessionID) (string, bool, error) {
	if e.cfg.Store == nil || sessionID == "" {
		return "", false, nil
	}
	tw, _, ok, err := e.teamworkOfAnySession(ctx, sessionID)
	if err != nil {
		return "", false, err
	}
	if !ok || tw.Project == "" {
		return "", false, nil
	}
	dir := e.teamworkArtifactsRoot(tw.Project)
	if dir == "" {
		return "", false, nil
	}
	return dir, true, nil
}

// teamworkOfAnySession resolves a session's teamwork and board role whether it
// is Sentinel, Project Orchestrator, Success Auditor, or a roster member.
func (e *Engine) teamworkOfAnySession(ctx context.Context, id domain.SessionID) (domain.Teamwork, string, bool, error) {
	if tw, role, ok, err := e.teamworkOfSession(ctx, id); err != nil {
		return domain.Teamwork{}, "", false, err
	} else if ok {
		return tw, role, true, nil
	}
	if m, ok, err := e.cfg.Store.MemberOfSession(ctx, id); err != nil {
		return domain.Teamwork{}, "", false, err
	} else if ok {
		if tw, ok, err := e.cfg.Store.TeamworkBySwarm(ctx, m.Swarm); err != nil {
			return domain.Teamwork{}, "", false, err
		} else if ok {
			return tw, "@" + m.Name, true, nil
		}
	}
	return domain.Teamwork{}, "", false, nil
}

func (e *Engine) seedTeamworkNotes(tw domain.Teamwork) error {
	root := e.teamworkArtifactsRoot(tw.Project)
	if root == "" {
		return nil
	}
	if err := os.MkdirAll(root, 0o750); err != nil {
		return fmt.Errorf("making %s: %w", root, err)
	}
	seeds := []struct {
		name string
		body string
	}{
		{
			name: "KNOWLEDGE.md",
			body: fmt.Sprintf("# %s — Shared Knowledge\n\nArchitectural facts, invariants, and conventions discovered by the team.\n\n", tw.Project),
		},
		{
			name: "PITFALLS.md",
			body: fmt.Sprintf("# %s — Pitfalls & Dead Ends\n\nFailed approaches, environment traps, and things future agents should avoid.\n\n", tw.Project),
		},
	}
	for _, s := range seeds {
		p := filepath.Join(root, s.name)
		if _, err := os.Stat(p); err == nil {
			continue // never overwrite existing agent-maintained notes
		} else if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("checking %s: %w", p, err)
		}
		if err := atomicfile.Write(p, []byte(s.body), 0o640); err != nil {
			return fmt.Errorf("seeding %s: %w", p, err)
		}
	}
	return nil
}

// projectTeamworkArtifacts atomically renders PLAN.md and PROGRESS.md from
// SQLite into .gummi/teamwork/<project>/.
func (e *Engine) projectTeamworkArtifacts(ctx context.Context, tw domain.Teamwork) error {
	root := e.teamworkArtifactsRoot(tw.Project)
	if root == "" || e.cfg.Store == nil {
		return nil
	}
	if err := os.MkdirAll(root, 0o750); err != nil {
		return fmt.Errorf("making %s: %w", root, err)
	}
	milestones, err := e.cfg.Store.Milestones(ctx, tw.ID)
	if err != nil {
		return err
	}
	var roster []domain.SwarmMember
	if tw.Swarm != "" {
		if r, rerr := e.cfg.Store.MembersOf(ctx, tw.Swarm); rerr == nil {
			roster = r
		}
	}
	if err := atomicfile.Write(filepath.Join(root, "PLAN.md"), []byte(renderPlanMD(tw, milestones)), 0o640); err != nil {
		return fmt.Errorf("writing PLAN.md: %w", err)
	}
	if err := atomicfile.Write(filepath.Join(root, "PROGRESS.md"), []byte(renderProgressMD(tw, milestones, roster, e.now())), 0o640); err != nil {
		return fmt.Errorf("writing PROGRESS.md: %w", err)
	}
	return nil
}

func renderPlanMD(tw domain.Teamwork, milestones []domain.Milestone) string {
	var b strings.Builder
	gateMode := tw.GateMode
	if gateMode == "" {
		gateMode = domain.GateModeAutonomous
	}
	fmt.Fprintf(&b, "# %s — Plan\n\n", tw.Project)
	fmt.Fprintf(&b, "- **Project:** %s\n", tw.Project)
	fmt.Fprintf(&b, "- **Directory:** %s\n", tw.Dir)
	fmt.Fprintf(&b, "- **Integrity:** %s\n", tw.Integrity)
	fmt.Fprintf(&b, "- **Gate Mode:** %s\n", gateMode)
	b.WriteString("\n## Milestones\n\n")
	if len(milestones) == 0 {
		b.WriteString("_No milestones set yet._\n")
		return b.String()
	}
	b.WriteString("| N | Title | Track | Depends On | Gate |\n")
	b.WriteString("| --- | --- | --- | --- | --- |\n")
	for _, m := range milestones {
		track := m.Track
		if track == "" {
			track = "—"
		}
		deps := formatDependsOn(m.DependsOn)
		gate := m.Gate
		if gate == "" {
			gate = "—"
		}
		fmt.Fprintf(&b, "| %d | %s | %s | %s | %s |\n", m.N, escapeMDCell(m.Title), escapeMDCell(track), deps, escapeMDCell(gate))
	}
	return b.String()
}

func renderProgressMD(tw domain.Teamwork, milestones []domain.Milestone, roster []domain.SwarmMember, now interface{ Format(string) string }) string {
	var b strings.Builder
	gen := tw.Generation
	if gen <= 0 {
		gen = 1
	}
	done := 0
	for _, m := range milestones {
		if m.State == domain.MilestoneDone {
			done++
		}
	}
	fmt.Fprintf(&b, "# %s — Progress\n\n", tw.Project)
	fmt.Fprintf(&b, "- **Phase:** %s\n", tw.Phase)
	fmt.Fprintf(&b, "- **Gate Mode:** %s\n", effectiveGateMode(tw.GateMode))
	fmt.Fprintf(&b, "- **Orchestrator Generation:** %d\n", gen)
	fmt.Fprintf(&b, "- **Milestones:** %d / %d done\n", done, len(milestones))
	fmt.Fprintf(&b, "- **Updated:** %s\n", now.Format("2006-01-02T15:04:05Z"))

	b.WriteString("\n## Milestone Status\n\n")
	if len(milestones) == 0 {
		b.WriteString("_No milestones set yet._\n")
	} else {
		for _, m := range milestones {
			fmt.Fprintf(&b, "### %d. [%s] %s\n", m.N, m.State, m.Title)
			if m.Track != "" {
				fmt.Fprintf(&b, "- **Track:** %s\n", m.Track)
			}
			if len(m.DependsOn) > 0 {
				fmt.Fprintf(&b, "- **Depends On:** %s\n", formatDependsOn(m.DependsOn))
			}
			if len(m.Assignees) > 0 {
				fmt.Fprintf(&b, "- **Assignees:** %s\n", strings.Join(m.Assignees, ", "))
			}
			if len(m.Evidence) > 0 {
				fmt.Fprintf(&b, "- **Evidence:** %s\n", strings.Join(m.Evidence, ", "))
			}
			if m.Notes != "" {
				fmt.Fprintf(&b, "- **Notes:** %s\n", m.Notes)
			}
			b.WriteByte('\n')
		}
	}

	b.WriteString("## Active Roster\n\n")
	active := 0
	for _, m := range roster {
		if !m.OnRoster() {
			continue
		}
		active++
		var attrs []string
		if m.ReadOnly {
			attrs = append(attrs, "read-only")
		}
		if len(m.Owns) > 0 {
			attrs = append(attrs, "owns: "+strings.Join(m.Owns, ", "))
		}
		if len(attrs) > 0 {
			fmt.Fprintf(&b, "- `@%s` (%s) — %s\n", m.Name, m.Session, strings.Join(attrs, "; "))
		} else {
			fmt.Fprintf(&b, "- `@%s` (%s)\n", m.Name, m.Session)
		}
	}
	if active == 0 {
		b.WriteString("_No active roster members._\n")
	}
	return b.String()
}

func formatDependsOn(deps []int) string {
	if len(deps) == 0 {
		return "—"
	}
	parts := make([]string, len(deps))
	for i, d := range deps {
		parts[i] = fmt.Sprintf("#%d", d)
	}
	return strings.Join(parts, ", ")
}

func escapeMDCell(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "\n", " "), "|", "\\|")
}

func effectiveGateMode(mode string) string {
	if mode == "" {
		return domain.GateModeAutonomous
	}
	return mode
}

func (e *Engine) teamworkNoteAppendText(ctx context.Context, f domain.Session, args json.RawMessage) (string, error) {
	tw, role, ok, err := e.teamworkOfAnySession(ctx, f.ID)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", errors.New("teamwork_note_append serves sessions belonging to a teamwork; this session is none")
	}
	if tw.Project == "" {
		return "", errors.New("the teamwork has not begun yet (no project directory)")
	}
	var a struct {
		File  string `json:"file"`
		Entry string `json:"entry"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return "", fmt.Errorf("arguments: %w", err)
	}
	entry := strings.TrimSpace(a.Entry)
	if entry == "" {
		return "", errors.New("entry cannot be empty")
	}
	var filename string
	switch strings.ToLower(strings.TrimSpace(a.File)) {
	case "knowledge":
		filename = "KNOWLEDGE.md"
	case "pitfalls":
		filename = "PITFALLS.md"
	default:
		return "", fmt.Errorf("file must be %q or %q, got %q", "knowledge", "pitfalls", a.File)
	}

	mu := teamworkNoteMutex(tw.ID)
	mu.Lock()
	defer mu.Unlock()

	if err := e.seedTeamworkNotes(tw); err != nil {
		return "", err
	}
	path := filepath.Join(e.teamworkArtifactsRoot(tw.Project), filename)
	existing, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("reading %s: %w", path, err)
	}
	line := fmt.Sprintf("- [%s %s] %s\n", e.now().Format("2006-01-02"), role, strings.ReplaceAll(entry, "\n", " "))
	content := string(existing)
	if content != "" && !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	content += line
	if err := atomicfile.Write(path, []byte(content), 0o640); err != nil {
		return "", fmt.Errorf("writing %s: %w", path, err)
	}
	return fmt.Sprintf("appended to %s", path), nil
}

// archiveTeamworkGeneration writes the orchestrator's current-generation
// transcript to .gummi/teamwork/<project>/handoffs/gen-<N>.md before reset.
func (e *Engine) archiveTeamworkGeneration(tw domain.Teamwork, sess *Conversation, handoffSummary string) (string, error) {
	root := e.teamworkArtifactsRoot(tw.Project)
	if root == "" {
		return "", nil
	}
	gen := tw.Generation
	if gen <= 0 {
		gen = 1
	}
	dir := filepath.Join(root, "handoffs")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", fmt.Errorf("making %s: %w", dir, err)
	}
	relPath := filepath.ToSlash(filepath.Join(".gummi", "teamwork", tw.Project, "handoffs", fmt.Sprintf("gen-%d.md", gen)))
	absPath := filepath.Join(dir, fmt.Sprintf("gen-%d.md", gen))

	snap := sess.Snapshot()
	var b strings.Builder
	fmt.Fprintf(&b, "# %s — Orchestrator Generation %d Archive\n\n", tw.Project, gen)
	fmt.Fprintf(&b, "- **Archived At:** %s\n", e.now().Format("2006-01-02T15:04:05Z"))
	fmt.Fprintf(&b, "- **Session:** %s\n", snap.Session.ID)
	fmt.Fprintf(&b, "- **Generation:** %d\n", gen)
	if snap.AgentName != "" || snap.Model != "" {
		fmt.Fprintf(&b, "- **Backend / Model:** %s / %s\n", snap.AgentName, snap.Model)
	}
	fmt.Fprintf(&b, "- **Spent:** %.1f cr\n", snap.SpentCredits)
	b.WriteString("\n## Handoff Summary\n\n")
	b.WriteString(strings.TrimSpace(handoffSummary))
	b.WriteString("\n\n## Transcript\n\n")
	for i, m := range snap.Transcript {
		label := string(m.Author)
		if m.Tool != "" {
			label = fmt.Sprintf("tool:%s", m.Tool)
		}
		fmt.Fprintf(&b, "### Turn %d (%s)\n\n%s\n\n", i+1, label, strings.TrimSpace(m.Content))
		if m.ToolOutput != "" {
			fmt.Fprintf(&b, "```text\n%s\n```\n\n", strings.TrimSpace(m.ToolOutput))
		}
	}
	if err := atomicfile.Write(absPath, []byte(b.String()), 0o640); err != nil {
		return "", fmt.Errorf("writing %s: %w", absPath, err)
	}
	return relPath, nil
}

// maybeNudgeOrchestratorHandoff returns a one-time handoff reminder for a
// teamwork's Project Orchestrator once its context utilization hits >= 65% in
// the current generation. Safe to call from freeformsession.go on turn end.
func (e *Engine) maybeNudgeOrchestratorHandoff(ctx context.Context, id domain.SessionID, contextPct int) string {
	if contextPct < handoffNudgeContextPct || e.cfg.Store == nil {
		return ""
	}
	tw, ok, err := e.cfg.Store.TeamworkByOrchestrator(ctx, id)
	if err != nil || !ok {
		return ""
	}
	gen := tw.Generation
	if gen <= 0 {
		gen = 1
	}
	if prev, loaded := handoffNudgedGens.Load(id); loaded && prev.(int) == gen {
		return ""
	}
	handoffNudgedGens.Store(id, gen)
	return fmt.Sprintf("context is at %d%% for generation %d — consider calling teamwork_handoff at the next clean boundary so your context stays fresh (gen-%d will be archived automatically)", contextPct, gen, gen)
}

func teamworkArtifactsHint(root string) string {
	if root == "" {
		return ""
	}
	return fmt.Sprintf("Shared artifacts live in %s (BRIEF.md, PLAN.md, PROGRESS.md, KNOWLEDGE.md, PITFALLS.md). Read them first to orient, and use teamwork_note_append to record durable facts or pitfalls.", root)
}
