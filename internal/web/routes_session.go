package web

import (
	"net/http"
	"strconv"

	"github.com/morphis/gummi/internal/webapi"
)

func (s *Server) sessionRoutes() {
	s.api("GET /api/sessions/{id}", s.handleSession)
	s.api("GET /api/sessions/{id}/swarm", s.handleSwarm)
	s.api("POST /api/sessions/{id}/composer", s.handleComposer)
	s.api("POST /api/sessions/{id}/answer", s.handleAnswer)
	s.api("POST /api/sessions/{id}/send", s.handleSend)
	s.api("POST /api/sessions/{id}/queue/{n}/take", s.handleUnqueue)
	s.api("POST /api/sessions/{id}/rewind", s.handleRewind)
	s.api("POST /api/sessions/{id}/actions/{action}", s.handleAction)
}

// person is who a write is recorded as.
func person(r *http.Request) string {
	who, _ := WhoFrom(r.Context())
	return who.Person
}

// handleCard is GET /api/sessions/{id}: the session page's head, its pinned
// decision, its menu and what its composer would do.
func (s *Server) handleSession(w http.ResponseWriter, r *http.Request) {
	c, err := s.opt.Workspace.Session(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, err)
		return
	}
	if c.Files != nil {
		c.Files.URL = s.filesURL(c.ID)
	}
	c.Terminal = c.Terminal && s.terms != nil
	writeJSON(w, http.StatusOK, c)
}

// handleComposer is POST /api/sessions/{id}/composer: what sending text
// would do, asked as a person types (the page debounces it). It changes
// nothing.
func (s *Server) handleComposer(w http.ResponseWriter, r *http.Request) {
	var body webapi.SendRequest
	if err := readJSON(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "expected {\"text\": …}")
		return
	}
	c, err := s.opt.Workspace.Composer(r.Context(), r.PathValue("id"), body.Text)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, c)
}

// handleAnswer is POST /api/sessions/{id}/answer.
func (s *Server) handleAnswer(w http.ResponseWriter, r *http.Request) {
	var body webapi.AnswerRequest
	if err := readJSON(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "expected {\"ref\", \"option\", \"against\"}")
		return
	}
	c, err := s.opt.Workspace.Answer(r.Context(), r.PathValue("id"), body, person(r))
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, c)
}

// handleUnqueue is POST /api/sessions/{id}/queue/{n}/take.
func (s *Server) handleUnqueue(w http.ResponseWriter, r *http.Request) {
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "expected a queue index")
		return
	}
	res, err := s.opt.Workspace.Unqueue(r.Context(), r.PathValue("id"), n)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// handleRewind is POST /api/sessions/{id}/rewind.
func (s *Server) handleRewind(w http.ResponseWriter, r *http.Request) {
	var body webapi.RewindRequest
	if err := readJSON(w, r, &body); err != nil || body.Back < 1 {
		writeError(w, http.StatusBadRequest, "expected {\"back\": n}, n ≥ 1")
		return
	}
	res, err := s.opt.Workspace.Rewind(r.Context(), r.PathValue("id"), body.Back)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// handleSend is POST /api/sessions/{id}/send: one composer line.
func (s *Server) handleSend(w http.ResponseWriter, r *http.Request) {
	var body webapi.SendRequest
	if err := readJSON(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "expected {\"text\": …}")
		return
	}
	res, err := s.opt.Workspace.Send(r.Context(), r.PathValue("id"), body, person(r))
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// handleAction is POST /api/sessions/{id}/actions/{action}: one menu entry.
// It answers the session as it now stands — or {ok: true} for an action that
// removed it.
func (s *Server) handleAction(w http.ResponseWriter, r *http.Request) {
	var body webapi.ActionRequest
	if r.ContentLength != 0 {
		if err := readJSON(w, r, &body); err != nil {
			writeError(w, http.StatusBadRequest, bodyError(err, "expected the action's input as JSON"))
			return
		}
	}
	c, err := s.opt.Workspace.Action(r.Context(), r.PathValue("id"), r.PathValue("action"), body, person(r))
	if err != nil {
		s.fail(w, err)
		return
	}
	if c == nil {
		writeJSON(w, http.StatusOK, webapi.OK{OK: true})
		return
	}
	writeJSON(w, http.StatusOK, c)
}
