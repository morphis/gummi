package web

import (
	"net/http"
)

// handleSwarm is GET /api/sessions/{id}/swarm: the swarm a session
// coordinates or sits on — its roster and its board, as the Swarm pane
// draws them. A session with no swarm is a 404 the page treats as "none
// yet".
func (s *Server) handleSwarm(w http.ResponseWriter, r *http.Request) {
	sw, err := s.opt.Workspace.Swarm(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, sw)
}
