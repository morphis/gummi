package threadfold

import "testing"

func TestSkillCall(t *testing.T) {
	cases := []struct {
		name   string
		tool   string
		detail string
		want   string
	}{
		{"claude pack skill", "Skill", "gummi-skills:workspace-layout", "workspace-layout"},
		{"opencode pack skill", "skill", "gummi-go-verify", "go-verify"},
		{"repo skill", "Skill", "personal:wait-what", "personal:wait-what"},
		{"bare skill", "skill", "code-review", "code-review"},
		{"skill with trailing args", "Skill", "gummi-skills:make-test --fast", "make-test"},
		{"mcp skill_read", "mcp__gummi__skill_read", "gummi-workspace-layout", "workspace-layout"},
		{"dotted skill_read", "default_api.skill_read", "workspace-layout", "workspace-layout"},
		{"agy pack SKILL.md read", "read_file", "/tmp/gummi-agy-skills-760447649/.agents/skills/gummi-workspace-layout/SKILL.md", "workspace-layout"},
		{"claude plugin SKILL.md read", "Read", "/tmp/gummi-claude-skills-123/gummi-skills/skills/go-verify/SKILL.md", "go-verify"},
		{"repo SKILL.md read", "Read", "/project/plugins/personal/skills/wait-what/SKILL.md", "wait-what"},
		{"builtin underscored skill", "read_file", "/home/workshop/.gemini/antigravity-cli/builtin/skills/antigravity_guide/SKILL.md", "antigravity_guide"},
		{"windows path SKILL.md read", "read_file", `C:\repo\.agents\skills\my-skill\SKILL.md`, "my-skill"},
		{"ordinary file read", "Read", "internal/ui/thread.go", ""},
		{"bare SKILL.md without parent dir", "Read", "SKILL.md", ""},
		{"bash mentioning SKILL.md", "Bash", "cat /tmp/foo/SKILL.md", ""},
		{"empty detail", "Skill", "", ""},
		{"empty tool", "", "gummi-skills:foo", ""},
	}
	for _, c := range cases {
		if got := SkillCall(c.tool, c.detail); got != c.want {
			t.Errorf("%s: SkillCall(%q, %q) = %q, want %q", c.name, c.tool, c.detail, got, c.want)
		}
	}
}

func TestSkillCallFromLabel(t *testing.T) {
	if got := SkillCallFromLabel("", "", "Skill  gummi-skills:make-test"); got != "make-test" {
		t.Errorf("SkillCallFromLabel = %q, want make-test", got)
	}
	if got := SkillCallFromLabel("read_file", "", "read_file  /tmp/gummi-agy-skills-1/.agents/skills/gummi-foo/SKILL.md"); got != "foo" {
		t.Errorf("SkillCallFromLabel = %q, want foo", got)
	}
	if got := SkillCallFromLabel("Bash", "go test ./...", "Bash  go test ./..."); got != "" {
		t.Errorf("SkillCallFromLabel(Bash) = %q, want empty", got)
	}
}

func TestFormatSkills(t *testing.T) {
	cases := []struct {
		in   []string
		want string
	}{
		{nil, ""},
		{[]string{"a"}, "a"},
		{[]string{"a", "b"}, "a, b"},
		{[]string{"a", "b", "c"}, "a, b +1"},
		{[]string{"a", "b", "c", "d"}, "a, b +2"},
	}
	for _, c := range cases {
		if got := FormatSkills(c.in); got != c.want {
			t.Errorf("FormatSkills(%v) = %q, want %q", c.in, got, c.want)
		}
	}
}
