package engine

import (
	"path/filepath"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/state"
)

// resumeSessionPath returns the durable transcript path for one (session,
// role) pair, under the workspace's state dir. Empty return means the
// workspace can't host a resume path (never in production; retained for
// future non-file workspaces).
func resumeSessionPath(w state.Workspace, id domain.SessionID, role agent.Role) string {
	dir := w.StateDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "sessions", string(id)+"-"+string(role)+".jsonl")
}
