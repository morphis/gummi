package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/state"
	"github.com/morphis/gummi/internal/threadfold"
)

func TestActivityAndToolRowsShowSkills(t *testing.T) {
	s := m0Styles()
	now := time.Date(2026, 12, 12, 20, 0, 0, 0, time.UTC)
	run := []engine.Message{
		{
			Author:     engine.AuthorTool,
			Tool:       "read_file",
			Detail:     "/tmp/gummi-agy-skills-760447649/.agents/skills/gummi-workspace-layout/SKILL.md",
			Content:    "read_file  /tmp/gummi-agy-skills-760447649/.agents/skills/gummi-workspace-layout/SKILL.md",
			ToolStatus: engine.ToolOK,
			At:         now,
		},
		{
			Author:     engine.AuthorTool,
			Tool:       "Skill",
			Detail:     "gummi-skills:go-verify",
			Content:    "Skill  gummi-skills:go-verify",
			ToolStatus: engine.ToolOK,
			At:         now.Add(2 * time.Second),
		},
		{
			Author:     engine.AuthorTool,
			Tool:       "Bash",
			Detail:     "go test ./...",
			Content:    "Bash  go test ./...",
			ToolStatus: engine.ToolOK,
			At:         now.Add(4 * time.Second),
		},
	}

	collapsed := ansi.Strip(activityBoxLine(s, run, 100))
	if !strings.Contains(collapsed, "✦ workspace-layout, go-verify") {
		t.Errorf("collapsed activity box missing skills summary: %q", collapsed)
	}

	expanded := ansi.Strip(strings.Join(expandedActivityBoxWithKey(s, run, 100, "alt+o"), "\n"))
	if !strings.Contains(expanded, "✦ workspace-layout, go-verify") {
		t.Errorf("expanded activity header missing skills summary: %q", expanded)
	}
	if !strings.Contains(expanded, "✦ skill  workspace-layout") {
		t.Errorf("expanded activity missing formatted skill row for SKILL.md read:\n%s", expanded)
	}
	if !strings.Contains(expanded, "✦ skill  go-verify") {
		t.Errorf("expanded activity missing formatted skill row for Skill call:\n%s", expanded)
	}
	if strings.Contains(expanded, "gummi-agy-skills-") {
		t.Errorf("expanded activity leaked raw temp skill path:\n%s", expanded)
	}

	// webToolCall carries Skill on the wire for both SKILL.md reads and Skill calls.
	if tc := webToolCall(run[0], false); tc.Skill != "workspace-layout" {
		t.Errorf("webToolCall(read_file SKILL.md).Skill = %q, want workspace-layout", tc.Skill)
	}
	if tc := webToolCall(run[1], false); tc.Skill != "go-verify" {
		t.Errorf("webToolCall(Skill).Skill = %q, want go-verify", tc.Skill)
	}
	if tc := webToolCall(run[2], false); tc.Skill != "" {
		t.Errorf("webToolCall(Bash).Skill = %q, want empty", tc.Skill)
	}

	// History tool rows also render skills cleanly.
	hist := ansi.Strip(strings.Join(historyItemLines(s, threadfold.Item{
		T: threadfold.ItemTools,
		Tools: []threadfold.ToolCall{{
			Tool:   "Skill",
			Detail: "gummi-skills:go-verify",
			Label:  "Skill  gummi-skills:go-verify",
			Status: state.StatusOK,
			Skill:  "go-verify",
		}},
	}, 80, false), "\n"))
	if !strings.Contains(hist, "✦ skill  go-verify") {
		t.Errorf("historyItemLines missing formatted skill row: %q", hist)
	}
}
