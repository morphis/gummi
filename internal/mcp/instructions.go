package mcp

import "fmt"

// FeatureInstructions is the initialize "instructions" content for a
// per-feature stage session (`gummi __mcp --feature <id>`): the scripted
// turn a stage adapter (claude/opencode) runs while implementing,
// reviewing, or verifying one session.
func SessionInstructions(sessionID string) string {
	return fmt.Sprintf(
		"This connection is session %s's own stage session. The engine already holds that session's lock for the "+
			"life of this session, so never start another gummi for this same session. "+
			"The tool set on this connection depends on the current stage — call tools/list to see what "+
			"is live right now.",
		sessionID)
}
