package ui

import (
	"strings"
	"testing"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/state"
	"github.com/morphis/gummi/internal/ui/theme"
)

// TestTranscriptLabelsAgentTurns checks that assistant turns render under the
// unified "◆ Agent" label instead of retired workflow role names.
func TestTranscriptLabelsAgentTurns(t *testing.T) {
	s := theme.New(theme.GummiDark())
	snap := engine.Snapshot{
		Role: agent.RoleImplementer,
		Transcript: []engine.Message{
			{Author: engine.AuthorAssistant, Content: "first reply"},
			{Author: engine.AuthorAssistant, Content: "second reply"},
		},
	}
	lines := stripANSI(strings.Join(transcriptLines(s, snap, 80, false), "\n"))
	if strings.Count(lines, "◆ Agent") != 2 {
		t.Errorf("expected 2 Agent labels:\n%s", lines)
	}
	if strings.Contains(lines, "implementer") {
		t.Errorf("stale workflow role name appeared in transcript:\n%s", lines)
	}
}

func labelPrecedes(rendered, label, body string) bool {
	lines := strings.Split(rendered, "\n")
	for i, l := range lines {
		if !strings.Contains(strings.TrimSpace(l), label) {
			continue
		}
		for _, next := range lines[i+1:] {
			if strings.TrimSpace(next) == "" {
				break
			}
			if strings.Contains(next, body) {
				return true
			}
		}
	}
	return false
}

func TestTranscriptShowsThinkingCollapsed(t *testing.T) {
	s := theme.New(theme.GummiDark())
	snap := engine.Snapshot{
		Role: agent.RoleImplementer,
		Transcript: []engine.Message{
			{Author: engine.AuthorThinking, Content: "alpha\nbeta\ngamma\ndelta\nepsilon"},
			{Author: engine.AuthorAssistant, Content: "done"},
		},
	}
	collapsed := stripANSI(strings.Join(transcriptLines(s, snap, 80, false), "\n"))
	if !strings.Contains(collapsed, "1 thought") || strings.Contains(collapsed, "alpha") || strings.Contains(collapsed, "epsilon") {
		t.Errorf("collapsed thinking:\n%s", collapsed)
	}
	if !labelPrecedes(collapsed, "◆ Agent", "done") {
		t.Errorf("the reply lost its Agent label:\n%s", collapsed)
	}
	expanded := stripANSI(strings.Join(transcriptLines(s, snap, 80, true), "\n"))
	if !strings.Contains(expanded, "alpha") || strings.Contains(expanded, "more lines") {
		t.Errorf("expanded thinking:\n%s", expanded)
	}
}

func TestTranscriptShowsQueuedLines(t *testing.T) {
	s := theme.New(theme.GummiDark())
	snap := engine.Snapshot{Role: agent.RoleImplementer, Queued: []string{"also fix\nthe docs"}}
	got := stripANSI(strings.Join(transcriptLines(s, snap, 80, false), "\n"))
	if !strings.Contains(got, "Queued:") || !strings.Contains(got, "alt+u undo") || !strings.Contains(got, "also fix the docs") {
		t.Errorf("queued lines:\n%s", got)
	}
}

func TestTranscriptShowsRunningWatches(t *testing.T) {
	s := theme.New(theme.GummiDark())
	snap := engine.Snapshot{Role: agent.RoleImplementer, Watches: []string{"w1 · tail -f build.log | grep FAIL"}}
	got := stripANSI(strings.Join(transcriptLines(s, snap, 80, false), "\n"))
	if !strings.Contains(got, "watching") || !strings.Contains(got, "w1 · tail -f build.log | grep FAIL") {
		t.Errorf("watches:\n%s", got)
	}
}

func TestTranscriptLabelsARunsReportAsTheWorkflows(t *testing.T) {
	s := theme.New(theme.GummiDark())
	snap := engine.Snapshot{
		Role: agent.RoleImplementer,
		Transcript: []engine.Message{
			{Author: engine.AuthorUser, Content: "make the column"},
			{Author: engine.AuthorUser, Content: "The crew has reported.", By: state.ActorCrew},
			{Author: engine.AuthorUser, Content: "Workflow run 1 has reported.", By: state.ActorWorkflow},
		},
	}
	lines := stripANSI(strings.Join(transcriptLines(s, snap, 80, false), "\n"))
	if !labelPrecedes(lines, "you", "make the column") {
		t.Errorf("the person's turn is not labelled you:\n%s", lines)
	}
	if !labelPrecedes(lines, "crew · report", "The crew has reported.") {
		t.Errorf("the crew's report is not labelled as the crew's:\n%s", lines)
	}
	if !labelPrecedes(lines, "workflow", "Workflow run 1 has reported.") {
		t.Errorf("the run's report is not labelled as the workflow's:\n%s", lines)
	}
}
