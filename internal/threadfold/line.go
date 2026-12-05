package threadfold

import (
	"path"
	"strings"
)

// lineMax bounds a one-line summary, in runes.
const lineMax = 140

// FirstLine is the first line of a reply that says something, with its
// markdown marks off: a row's second line.
func FirstLine(text string) string {
	for _, l := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), "```") {
			continue
		}
		l = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(l), "#>-* "))
		l = strings.NewReplacer("**", "", "`", "").Replace(l)
		if l != "" {
			return clip(Sanitize(l))
		}
	}
	return ""
}

// Doing words a tool call in flight: "Running go test ./...", "Reading
// CHANGELOG.md".
func Doing(tool, detail string) string {
	detail, _, _ = strings.Cut(strings.TrimSpace(detail), "\n")
	verb := "Using " + tool
	switch strings.ToLower(path.Base(tool)) {
	case "bash", "shell", "run", "execute", "run_command", "exec":
		verb = "Running"
	case "read", "view", "read_file":
		verb = "Reading"
	case "edit", "write", "str_replace", "create", "apply_patch", "write_file", "multiedit":
		verb = "Editing"
	case "grep", "glob", "search", "find":
		verb = "Searching"
	}
	if detail == "" {
		if strings.HasPrefix(verb, "Using ") {
			return clip(verb)
		}
		detail = tool
	}
	return clip(verb + " " + detail)
}

func clip(s string) string {
	if r := []rune(s); len(r) > lineMax {
		return string(r[:lineMax-1]) + "…"
	}
	return s
}
