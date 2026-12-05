package web

import (
	"net/http"

	tea "charm.land/bubbletea/v2"

	"github.com/morphis/gummi/internal/ui"
	"github.com/morphis/gummi/internal/webapi"
)

func (s *Server) workspaceRoutes() {
	s.api("GET /api/workspace", s.handleWorkspace)
}

// handleBoard is GET /api/workspace: the model's rail, and who is looking at
// it.
func (s *Server) handleWorkspace(w http.ResponseWriter, r *http.Request) {
	// taken before the read, so whatever moves during it is still told
	since := s.hub.head()
	var b webapi.Workspace
	if !s.do(w, r, func(m *ui.Shell) tea.Cmd { b = m.WebWorkspace(); return nil }) {
		return
	}
	if b.Repo == "" || b.Repo == "." {
		b.Repo = s.opt.Repo
	}
	b.Viewers = s.hub.viewers()
	b.EventID = since
	writeJSON(w, http.StatusOK, b)
}
