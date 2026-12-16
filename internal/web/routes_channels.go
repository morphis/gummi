package web

import (
	"net/http"
	"strconv"

	"github.com/morphis/gummi/internal/webapi"
)

func (s *Server) channelRoutes() {
	s.api("GET /api/channels", s.handleChannels)
	s.api("POST /api/channels", s.handleCreateChannel)
	s.api("GET /api/channels/{id}", s.handleChannel)
	s.api("PATCH /api/channels/{id}", s.handleUpdateChannel)
	s.api("DELETE /api/channels/{id}", s.handleArchiveChannel)
	s.api("POST /api/channels/{id}/messages", s.handlePostChannelMessage)
	s.api("POST /api/channels/{id}/messages/{msgId}/thread", s.handleStartChannelThread)
	s.api("GET /api/channels/{id}/catchup", s.handleChannelCatchup)
	s.api("POST /api/channels/{id}/watcher", s.handleCreateChannelWatcher)
}

func (s *Server) handleChannels(w http.ResponseWriter, r *http.Request) {
	list, err := s.opt.Workspace.Channels(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleCreateChannel(w http.ResponseWriter, r *http.Request) {
	var req webapi.CreateChannelRequest
	if err := readJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, bodyError(err, "bad request body: "+err.Error()))
		return
	}
	ch, err := s.opt.Workspace.CreateChannel(r.Context(), req)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.hub.publish(webapi.Change{Kind: webapi.ChangeWorkspace})
	s.hub.publish(webapi.Change{Kind: webapi.ChangeChannel, ID: ch.ID})
	writeJSON(w, http.StatusCreated, ch)
}

func (s *Server) handleChannel(w http.ResponseWriter, r *http.Request) {
	ch, err := s.opt.Workspace.Channel(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ch)
}

func (s *Server) handleUpdateChannel(w http.ResponseWriter, r *http.Request) {
	var req webapi.UpdateChannelRequest
	if err := readJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, bodyError(err, "bad request body: "+err.Error()))
		return
	}
	ch, err := s.opt.Workspace.UpdateChannel(r.Context(), r.PathValue("id"), req)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.hub.publish(webapi.Change{Kind: webapi.ChangeWorkspace})
	s.hub.publish(webapi.Change{Kind: webapi.ChangeChannel, ID: ch.ID})
	writeJSON(w, http.StatusOK, ch)
}

func (s *Server) handleArchiveChannel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.opt.Workspace.ArchiveChannel(r.Context(), id); err != nil {
		s.fail(w, err)
		return
	}
	s.hub.publish(webapi.Change{Kind: webapi.ChangeWorkspace})
	s.hub.publish(webapi.Change{Kind: webapi.ChangeChannel, ID: id, Gone: true})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handlePostChannelMessage(w http.ResponseWriter, r *http.Request) {
	var req webapi.PostChannelMessageRequest
	if err := readJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, bodyError(err, "bad request body: "+err.Error()))
		return
	}
	id := r.PathValue("id")
	author := person(r)
	resp, err := s.opt.Workspace.PostChannelMessage(r.Context(), id, author, req)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.hub.publish(webapi.Change{Kind: webapi.ChangeChannel, ID: id})
	if resp.Thread != nil {
		s.hub.publish(webapi.Change{Kind: webapi.ChangeWorkspace})
	}
	writeJSON(w, http.StatusCreated, resp)
}

func (s *Server) handleStartChannelThread(w http.ResponseWriter, r *http.Request) {
	msgID, err := strconv.ParseInt(r.PathValue("msgId"), 10, 64)
	if err != nil || msgID <= 0 {
		writeError(w, http.StatusBadRequest, "invalid message id")
		return
	}
	var req webapi.StartChannelThreadRequest
	if r.ContentLength > 0 {
		if err := readJSON(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, bodyError(err, "bad request body: "+err.Error()))
			return
		}
	}
	id := r.PathValue("id")
	resp, err := s.opt.Workspace.StartChannelThread(r.Context(), id, msgID, req)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.hub.publish(webapi.Change{Kind: webapi.ChangeChannel, ID: id})
	if resp.Thread != nil {
		s.hub.publish(webapi.Change{Kind: webapi.ChangeWorkspace})
	}
	writeJSON(w, http.StatusCreated, resp)
}

func (s *Server) handleChannelCatchup(w http.ResponseWriter, r *http.Request) {
	digest, err := s.opt.Workspace.ChannelCatchup(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, digest)
}

func (s *Server) handleCreateChannelWatcher(w http.ResponseWriter, r *http.Request) {
	var req webapi.CreateChannelWatcherRequest
	if r.ContentLength > 0 {
		if err := readJSON(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, bodyError(err, "bad request body: "+err.Error()))
			return
		}
	}
	id := r.PathValue("id")
	sc, err := s.opt.Workspace.CreateChannelWatcher(r.Context(), id, req)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.hub.publish(webapi.Change{Kind: webapi.ChangeChannel, ID: id})
	s.hub.publish(webapi.Change{Kind: webapi.ChangeWorkspace})
	writeJSON(w, http.StatusCreated, sc)
}
