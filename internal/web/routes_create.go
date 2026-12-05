package web

import (
	"net/http"

	"github.com/morphis/gummi/internal/webapi"
)

func (s *Server) createRoutes() {
	s.api("POST /api/sessions", s.handleCreateSession)
	s.api("GET /api/form", s.handleForm)
}

// handleForm is GET /api/form: the new-session form's choices, the
// session model picker's included — with each installed agent's own model
// catalog merged in (Bridge.Form, off the loop).
func (s *Server) handleForm(w http.ResponseWriter, r *http.Request) {
	f, err := s.opt.Workspace.Form(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, f)
}

// handleCreateCard is POST /api/sessions: the form, submitted. It answers
// the new session.
func (s *Server) handleCreateSession(w http.ResponseWriter, r *http.Request) {
	var body webapi.CreateSessionRequest
	if err := readJSON(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, bodyError(err, "expected the new-session form as JSON"))
		return
	}
	c, err := s.opt.Workspace.CreateSession(r.Context(), body, person(r))
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, c)
}
