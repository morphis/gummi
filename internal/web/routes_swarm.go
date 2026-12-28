package web

import (
	"errors"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/morphis/gummi/internal/webapi"
)

func (s *Server) swarmRoutes() {
	s.api("GET /api/sessions/{id}/swarm", s.handleSwarm)
	s.api("POST /api/sessions/{id}/swarm/members/{name}/stop", s.handleSwarmMemberStop)
	s.api("POST /api/sessions/{id}/swarm/members/{name}/retire", s.handleSwarmMemberRetire)
	s.api("POST /api/sessions/{id}/teamwork/milestones/{n}/approve", s.handleTeamworkMilestoneApprove)
	s.api("POST /api/sessions/{id}/teamwork/milestones/{n}/hold", s.handleTeamworkMilestoneHold)
	s.api("GET /api/sessions/{id}/teamwork/artifacts", s.handleTeamworkArtifacts)
	s.api("GET /api/sessions/{id}/teamwork/artifacts/{name...}", s.handleTeamworkArtifact)
}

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

func (s *Server) handleSwarmMemberStop(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	name := strings.TrimSpace(r.PathValue("name"))
	if name == "" {
		writeError(w, http.StatusBadRequest, "missing member name")
		return
	}
	if err := s.opt.Workspace.StopSwarmMember(r.Context(), id, name); err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleSwarmMemberRetire(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	name := strings.TrimSpace(r.PathValue("name"))
	if name == "" {
		writeError(w, http.StatusBadRequest, "missing member name")
		return
	}
	if err := s.opt.Workspace.RetireSwarmMember(r.Context(), id, name); err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleTeamworkMilestoneApprove(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil || n < 1 {
		writeError(w, http.StatusBadRequest, "expected a milestone number >= 1")
		return
	}
	if err := s.opt.Workspace.ApproveMilestone(r.Context(), id, n); err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleTeamworkMilestoneHold(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil || n < 1 {
		writeError(w, http.StatusBadRequest, "expected a milestone number >= 1")
		return
	}
	var body webapi.MilestoneHoldRequest
	if err := readJSON(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "expected {\"note\": ...}")
		return
	}
	if err := s.opt.Workspace.HoldMilestone(r.Context(), id, n, body.Note); err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

var fixedTeamworkArtifacts = []string{
	"BRIEF.md",
	"PLAN.md",
	"PROGRESS.md",
	"KNOWLEDGE.md",
	"PITFALLS.md",
}

func (s *Server) handleTeamworkArtifacts(w http.ResponseWriter, r *http.Request) {
	dir, err := s.opt.Workspace.TeamworkArtifactsDir(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, err)
		return
	}
	var files []string
	for _, name := range fixedTeamworkArtifacts {
		if info, err := os.Stat(filepath.Join(dir, name)); err == nil && !info.IsDir() {
			files = append(files, name)
		}
	}
	handoffsDir := filepath.Join(dir, "handoffs")
	if entries, err := os.ReadDir(handoffsDir); err == nil {
		var handoffs []string
		for _, ent := range entries {
			if ent.IsDir() {
				continue
			}
			n := ent.Name()
			if strings.HasPrefix(n, "gen-") && strings.HasSuffix(n, ".md") {
				handoffs = append(handoffs, "handoffs/"+n)
			}
		}
		sort.Strings(handoffs)
		files = append(files, handoffs...)
	}
	writeJSON(w, http.StatusOK, webapi.TeamworkArtifactList{Files: files})
}

func cleanArtifactName(raw string) (string, bool) {
	if raw == "" || strings.ContainsRune(raw, 0) || strings.Contains(raw, "\\") {
		return "", false
	}
	if strings.HasPrefix(raw, "/") {
		return "", false
	}
	for _, part := range strings.Split(raw, "/") {
		if part == "" || part == "." || part == ".." {
			return "", false
		}
	}
	cleaned := path.Clean(raw)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return "", false
	}
	for _, fixed := range fixedTeamworkArtifacts {
		if cleaned == fixed {
			return cleaned, true
		}
	}
	if strings.HasPrefix(cleaned, "handoffs/gen-") && strings.HasSuffix(cleaned, ".md") && strings.Count(cleaned, "/") == 1 {
		return cleaned, true
	}
	return "", false
}

func (s *Server) handleTeamworkArtifact(w http.ResponseWriter, r *http.Request) {
	rawName := r.PathValue("name")
	name, ok := cleanArtifactName(rawName)
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid artifact name")
		return
	}
	dir, err := s.opt.Workspace.TeamworkArtifactsDir(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, err)
		return
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		s.fail(w, err)
		return
	}
	absDir, err = filepath.EvalSymlinks(absDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeError(w, http.StatusNotFound, "artifact not found")
			return
		}
		s.fail(w, err)
		return
	}
	full := filepath.Join(absDir, filepath.FromSlash(name))
	resolved, err := filepath.EvalSymlinks(full)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeError(w, http.StatusNotFound, "artifact not found")
			return
		}
		s.fail(w, err)
		return
	}
	rel, err := filepath.Rel(absDir, resolved)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		writeError(w, http.StatusBadRequest, "invalid artifact path")
		return
	}
	info, err := os.Stat(resolved)
	if err != nil || info.IsDir() {
		writeError(w, http.StatusNotFound, "artifact not found")
		return
	}
	data, err := os.ReadFile(resolved)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, webapi.TeamworkArtifactContent{
		Name:    name,
		Content: string(data),
	})
}
