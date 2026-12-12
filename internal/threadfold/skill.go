package threadfold

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/skillpack"
)

const skillPackNamespace = "gummi-skills"

// skillFilePathRE matches a file path ending in <skill-name>/SKILL.md,
// covering workspace skill-pack copies (skillpacks/, gummi-skills/,
// gummi-agy-skills-*/) as well as repo, builtin, and personal skills.
var skillFilePathRE = regexp.MustCompile(`(?:^|/)([A-Za-z0-9][A-Za-z0-9._-]{0,63})/SKILL\.md$`)

// SkillCall returns the display name of the skill a tool call used, or ""
// when the call is not a skill invocation or SKILL.md read. It recognizes
// dedicated skill tools (Skill, skill, skill_read — including MCP-prefixed
// forms) and file-read calls targeting a <name>/SKILL.md file. Workspace
// skill-pack delivery prefixes (gummi-skills:, gummi-) are stripped so the
// displayed name matches the skill's own name across all backends.
func SkillCall(tool, detail string) string {
	norm := agent.NormalizeToolName(tool)
	detail = strings.TrimSpace(detail)
	if norm == "" || detail == "" {
		return ""
	}
	switch norm {
	case "skill", "skill_read":
		fields := strings.Fields(detail)
		if len(fields) == 0 {
			return ""
		}
		return cleanSkillName(fields[0])
	case "read", "read_file", "view", "view_file", "cat", "open", "read_text_file":
		p := strings.ReplaceAll(detail, "\\", "/")
		if m := skillFilePathRE.FindStringSubmatch(p); m != nil {
			return cleanSkillName(m[1])
		}
	}
	return ""
}

// SkillCallFromLabel resolves the skill name for a tool call, falling back
// to splitting label on the double-space separator when tool or detail is
// absent (older transcript rows).
func SkillCallFromLabel(tool, detail, label string) string {
	if s := SkillCall(tool, detail); s != "" {
		return s
	}
	if label == "" {
		return ""
	}
	t, d, ok := strings.Cut(label, "  ")
	if !ok {
		return ""
	}
	if tool == "" {
		tool = strings.TrimSpace(t)
	}
	if detail == "" {
		detail = strings.TrimSpace(d)
	}
	return SkillCall(tool, detail)
}

// FormatSkills formats a deduplicated list of skill names for a compact
// activity summary: up to two names in full, then "+N" for the rest.
func FormatSkills(skills []string) string {
	switch len(skills) {
	case 0:
		return ""
	case 1:
		return skills[0]
	case 2:
		return skills[0] + ", " + skills[1]
	default:
		return fmt.Sprintf("%s, %s +%d", skills[0], skills[1], len(skills)-2)
	}
}

func cleanSkillName(raw string) string {
	s := strings.TrimSpace(raw)
	if n, ok := strings.CutPrefix(s, skillPackNamespace+":"); ok && n != "" {
		return n
	}
	if n, ok := strings.CutPrefix(s, skillpack.Prefix); ok && n != "" {
		return n
	}
	return s
}
