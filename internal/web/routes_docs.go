package web

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/morphis/gummi/internal/ui"
	"github.com/morphis/gummi/internal/webapi"
)

// A session's documents — its thread and live block, memory and stats — and
// the fleet's run. The model hands over what the
// reads need (ui.WebDocs, captured through the bridge) and the reads run
// here, on the request's goroutine, since they touch the disk
// and the workspace's loop must not wait on any of those.

func (s *Server) docsRoutes() {
	s.api("GET /api/sessions/{id}/thread", s.handleThread)
	s.api("GET /api/sessions/{id}/live", s.handleLive)
	s.api("GET /api/sessions/{id}/live/earlier", s.handleLiveEarlier)
	s.api("GET /api/sessions/{id}/memory", s.handleMemory)
	s.api("GET /api/memory", s.handleGlobalMemory)
	s.api("GET /api/sessions/{id}/stats", s.handleStats)
	s.api("GET /api/fleet", s.handleFleet)
}

// docs captures the session's documents from the model, answering the
// request itself when it cannot.
func (s *Server) docs(w http.ResponseWriter, r *http.Request) (*ui.WebDocs, bool) {
	return s.capture(w, r, (*ui.Shell).WebDocs)
}

func (s *Server) capture(w http.ResponseWriter, r *http.Request, from func(*ui.Shell, string) (*ui.WebDocs, error)) (*ui.WebDocs, bool) {
	id := r.PathValue("id")
	var (
		d   *ui.WebDocs
		err error
	)
	if !s.do(w, r, func(m *ui.Shell) tea.Cmd { d, err = from(m, id); return nil }) {
		return nil, false
	}
	if err != nil {
		writeDocsError(w, err, id)
		return nil, false
	}
	return d, true
}

// writeDocsError maps a document reader's refusal onto a status.
func writeDocsError(w http.ResponseWriter, err error, id string) {
	var inv *ui.InvalidError
	switch {
	case errors.Is(err, ui.ErrNoSession):
		writeError(w, http.StatusNotFound, "not found on "+id)
	case errors.Is(err, ui.ErrMoved):
		writeError(w, http.StatusConflict, "moved")
	case errors.Is(err, ui.ErrDetached):
		writeError(w, http.StatusServiceUnavailable, err.Error())
	case errors.As(err, &inv):
		writeError(w, http.StatusBadRequest, inv.Msg)
	case errors.Is(err, context.Canceled):
		// the browser went away
	default:
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}

// handleThread is GET /api/sessions/{id}/thread?after=<seq>.
func (s *Server) handleThread(w http.ResponseWriter, r *http.Request) {
	var after int64
	if v := r.URL.Query().Get("after"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			writeError(w, http.StatusBadRequest, "after must be a sequence number")
			return
		}
		after = n
	}
	d, ok := s.capture(w, r, (*ui.Shell).WebThreadDocs)
	if !ok {
		return
	}
	t, err := d.Thread(r.Context(), after)
	if err != nil {
		writeDocsError(w, err, r.PathValue("id"))
		return
	}
	writeJSON(w, http.StatusOK, t)
}

// handleLive is GET /api/sessions/{id}/live: a projection, and the one read
// a session's runs need to stand among its turns where each was proposed
// (WebDocs.PlaceLiveRuns), made off the workspace's update loop.
func (s *Server) handleLive(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	live, ok, err := s.readLive(r.Context(), id)
	if err != nil {
		s.doFailed(w, err)
		return
	}
	if !ok {
		writeError(w, http.StatusNotFound, "no session "+id+" on this workspace")
		return
	}
	writeJSON(w, http.StatusOK, live)
}

// readLive is session id's live block: what handleLive answers, and what a
// live change carries to a stream focused on the session (hub.fill). ok is
// false for a session not on the workspace.
func (s *Server) readLive(ctx context.Context, id string) (live webapi.Live, ok bool, err error) {
	err = s.opt.Workspace.Do(ctx, func(m *ui.Shell) tea.Cmd {
		live, ok = m.WebLive(id)
		return nil
	})
	return live, ok, err
}

// handleLiveEarlier is GET /api/sessions/{id}/live/earlier?conv=&before=:
// the turns a live conversation's block left out, a projection like
// handleLive.
func (s *Server) handleLiveEarlier(w http.ResponseWriter, r *http.Request) {
	id, conv := r.PathValue("id"), r.URL.Query().Get("conv")
	before, err := strconv.Atoi(r.URL.Query().Get("before"))
	if err != nil || before < 0 {
		writeError(w, http.StatusBadRequest, "before must be a turn number")
		return
	}
	var (
		earlier webapi.Earlier
		ok      bool
	)
	if !s.do(w, r, func(m *ui.Shell) tea.Cmd { earlier, ok = m.WebLiveEarlier(id, conv, before); return nil }) {
		return
	}
	if !ok {
		writeError(w, http.StatusNotFound, "no "+conv+" conversation on "+id)
		return
	}
	writeJSON(w, http.StatusOK, earlier)
}

// handleMemory is GET /api/sessions/{id}/memory: a freeform session's project
// memory — the workspace's global memory and the session's own session
// memory — read the way the spec tab reads a workflow session's document.
func (s *Server) handleMemory(w http.ResponseWriter, r *http.Request) {
	d, ok := s.docs(w, r)
	if !ok {
		return
	}
	mem, err := d.Memory()
	if err != nil {
		writeDocsError(w, err, r.PathValue("id"))
		return
	}
	writeJSON(w, http.StatusOK, mem)
}

// handleGlobalMemory is GET /api/memory: the workspace's global memory
// alone, for the page's workspace view of it.
func (s *Server) handleGlobalMemory(w http.ResponseWriter, r *http.Request) {
	mem, err := s.opt.Workspace.GlobalMemory(r.Context())
	if err != nil {
		writeDocsError(w, err, "")
		return
	}
	writeJSON(w, http.StatusOK, mem)
}

func (s *Server) handleStats(w http.ResponseWriter, r *http.Request) {
	d, ok := s.docs(w, r)
	if !ok {
		return
	}
	st, err := d.Stats(r.Context())
	if err != nil {
		writeDocsError(w, err, r.PathValue("id"))
		return
	}
	writeJSON(w, http.StatusOK, st)
}

// handleFleet is GET /api/fleet?from=&to=: RFC 3339 times. from=all is
// the workspace's whole history; no from is the stats tab's default
// window ending at to; no to is now.
func (s *Server) handleFleet(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var to, from time.Time
	if v := q.Get("to"); v != "" {
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			writeError(w, http.StatusBadRequest, "to must be an RFC 3339 time")
			return
		}
		to = t
	}
	if to.IsZero() {
		to = s.now()
	}
	switch v := q.Get("from"); v {
	case "all":
	case "":
		from = to.Add(-ui.FleetDefaultWindow())
	default:
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			writeError(w, http.StatusBadRequest, "from must be an RFC 3339 time or all")
			return
		}
		from = t
	}
	var (
		fl  *ui.WebFleet
		err error
	)
	if !s.do(w, r, func(m *ui.Shell) tea.Cmd { fl, err = m.WebFleet(); return nil }) {
		return
	}
	if err != nil {
		writeDocsError(w, err, "the workspace")
		return
	}
	rep, err := fl.Report(r.Context(), from, to)
	if err != nil {
		writeDocsError(w, err, "the workspace")
		return
	}
	writeJSON(w, http.StatusOK, rep)
}
