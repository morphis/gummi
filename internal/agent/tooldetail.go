package agent

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
)

// ToolInputCap is the maximum byte size of a tool call's structured JSON
// input carried on Event.Input. Payloads over this cap are dropped rather
// than truncated so Input is always either nil or valid JSON.
const ToolInputCap = 64 * 1024

var mcpToolPrefix = regexp.MustCompile(`\bmcp__[A-Za-z0-9_.-]+?__`)

// NormalizeToolName strips any MCP server prefix (mcp__<srv>__) or dotted
// server qualifier (<srv>.<tool>), trims whitespace, and lowercases the name.
func NormalizeToolName(tool string) string {
	s := strings.TrimSpace(tool)
	if strings.Contains(s, "mcp__") {
		s = mcpToolPrefix.ReplaceAllString(s, "")
	}
	if i := strings.LastIndexByte(s, '.'); i >= 0 && i+1 < len(s) {
		s = s[i+1:]
	}
	return strings.ToLower(strings.TrimSpace(s))
}

// KeepsToolInput reports whether gummi should retain a bounded copy of a tool
// call's structured JSON arguments on Event.Input. Only tools whose structured
// input is interpreted by a face (inline edit/write/patch diffs and todo/plan
// panels) are kept; read-only and shell tools (Bash, Read, Grep, etc.) drop
// Input so transcripts, SQLite, and web payloads stay lean.
func KeepsToolInput(tool string) bool {
	switch NormalizeToolName(tool) {
	case "edit", "edit_file", "replace_string_in_file", "replace_file_content",
		"str_replace", "str_replace_editor", "str_replace_based_edit_tool",
		"multiedit", "multi_edit", "multi_replace_file_content",
		"write", "write_file", "write_to_file", "create", "create_file",
		"notebookedit", "notebook_edit",
		"patch", "apply_patch", "file change", "filechange",
		"todowrite", "todo_write", "update_plan", "update_steps", "thread_progress":
		return true
	default:
		return false
	}
}

// boundToolInput marshals args to compact JSON when tool is in KeepsToolInput,
// returning nil if tool is excluded, args is empty, or the JSON exceeds
// ToolInputCap.
func boundToolInput(tool string, args map[string]any) json.RawMessage {
	if !KeepsToolInput(tool) || len(args) == 0 {
		return nil
	}
	b, err := json.Marshal(args)
	if err != nil || len(b) == 0 || len(b) > ToolInputCap {
		return nil
	}
	return json.RawMessage(b)
}

// boundToolInputRaw validates and bounds an already-encoded JSON payload when
// tool is in KeepsToolInput, returning nil if excluded, empty, null, invalid
// JSON, or over ToolInputCap.
func boundToolInputRaw(tool string, raw json.RawMessage) json.RawMessage {
	if !KeepsToolInput(tool) {
		return nil
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || len(trimmed) > ToolInputCap {
		return nil
	}
	if !json.Valid(trimmed) {
		return nil
	}
	return append(json.RawMessage(nil), trimmed...)
}

// detailKeys is the priority order in which a tool call's arguments are
// probed for the one value worth showing on an activity line: command
// for shell tools, file path for read/edit/write, pattern for searches,
// the name of whatever was delegated to, then the softer
// description-ish fields. The first non-empty string wins, so a grep
// call with both pattern and path shows the pattern.
//
// skill and subagent_type name the two kinds of call that are otherwise
// invisible: invoking a skill and spawning a subagent both put their
// whole meaning in an argument no other tool uses, so without them the
// line reads "Skill" and stops — a record that something was delegated
// to, with no way to learn to what. A subagent survived this by luck,
// carrying a description as well; a skill did not.
var detailKeys = []string{
	"command", "cmd",
	"file_path", "filePath", "path", "file",
	"pattern", "query", "url",
	"skill", "subagent_type", "name",
	"description", "prompt",
}

// detailCap bounds a detail string at the source so activity storage
// stays tidy; the UI truncates again to the pane width.
const detailCap = 160

// toolDetail extracts a tool call's salient argument for the activity
// ticker: the first detailKeys hit, workdir-relative and collapsed to
// one line. Empty when the args carry nothing displayable — the caller
// falls back to the bare tool name.
func toolDetail(workdir string, args map[string]any) string {
	// A subagent's type says what kind of agent was spawned and its
	// description what it was sent to do; the row needs both, since
	// three parallel "general-purpose" spawns are otherwise one line
	// three times.
	if typ, ok := args["subagent_type"].(string); ok {
		if desc, ok := args["description"].(string); ok && strings.TrimSpace(typ) != "" && strings.TrimSpace(desc) != "" {
			return collapseDetail(workdir, typ+": "+desc)
		}
	}
	for _, k := range detailKeys {
		if v, ok := args[k].(string); ok {
			if d := collapseDetail(workdir, v); d != "" {
				return d
			}
		}
	}
	// Monitor's WebSocket form (docs: tools-reference#websocket-source)
	// takes its endpoint nested under "ws" instead of a top-level string
	// key, so the loop above never finds it and a watch opened on a
	// socket would otherwise show as a bare "Monitor" with nothing to
	// say what it's watching.
	if ws, ok := args["ws"].(map[string]any); ok {
		if v, ok := ws["url"].(string); ok {
			if d := collapseDetail(workdir, v); d != "" {
				return d
			}
		}
	}
	// Subagent delegation (e.g. invoke_subagent) nests its target under
	// "subagents" or "Subagents" list.
	for _, listKey := range []string{"subagents", "Subagents"} {
		if raw, ok := args[listKey]; ok {
			if subs, ok := raw.([]any); ok {
				for _, item := range subs {
					if subMap, ok := item.(map[string]any); ok {
						for _, subKey := range []string{
							"role", "Role",
							"description", "Description",
							"type_name", "typeName", "TypeName", "type", "Type",
							"prompt", "Prompt", "initial_prompt", "initialPrompt",
						} {
							if val, ok := subMap[subKey].(string); ok && strings.TrimSpace(val) != "" {
								if d := collapseDetail(workdir, val); d != "" {
									return d
								}
							}
						}
					} else if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
						if d := collapseDetail(workdir, s); d != "" {
							return d
						}
					}
				}
			}
		}
	}
	return ""
}

// collapseDetail normalizes a detail string for one-line display:
// worktree paths become repo-relative, whitespace collapses to single
// spaces (the double space is the name/detail separator downstream),
// and the result is capped at detailCap runes.
func collapseDetail(workdir, s string) string {
	if workdir != "" {
		s = strings.ReplaceAll(s, strings.TrimSuffix(workdir, "/")+"/", "")
	}
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > detailCap {
		s = string(r[:detailCap]) + "…"
	}
	return s
}

// WatchTool reports whether tool is a backend's own persistent
// background watch rather than an ordinary, synchronous call: Claude
// Code's Monitor tool (docs: tools-reference#monitor-tool), which
// returns before the thing it is watching resolves and runs on, outside
// any turn, until it fires or hits its deadline.
//
// Claude Code's Agent tool is the other: a subagent it spawns runs in
// the background by default, the call's result only says it launched,
// and its end arrives later as a task_notification, which may wake the
// agent after its turn has gone idle — exactly what a watch does.
func WatchTool(tool string) bool { return tool == "Monitor" || tool == SubagentTool }

// SubagentTool is Claude Code's name for the tool that spawns a subagent.
const SubagentTool = "Agent"
