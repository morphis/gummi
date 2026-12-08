package web

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/morphis/gummi/internal/gummidir"
	"github.com/morphis/gummi/internal/ui"
)

// A session's worktree files, served for a person to open what an agent
// wrote — a mockup, a report, a picture — in the browser.
//
// What is served is the agent's, not the page's, so it never runs as the
// workspace: every file is sent under a CSP sandbox, which gives it an origin
// of its own that the device cookie, the same-origin check and the API's
// answers all refuse. That cookie therefore cannot authenticate it, nor
// the stylesheets and scripts it loads by relative path, so the URL
// carries a key instead: an HMAC of the session's id under a secret the
// server draws when it starts. GET /api/sessions/{id} hands it to a paired
// device (webapi.Files), the one way to learn it.

// filesPrefix is where a session's files are served: /files/<id>/<key>/<path>.
const filesPrefix = "/files/"

// filesCSP sandboxes a served file: scripts may run, as a mockup's do,
// but with no origin, so nothing they reach can answer as the workspace.
const filesCSP = "sandbox allow-scripts allow-forms allow-popups allow-modals allow-downloads"

func (s *Server) fileRoutes() {
	s.public("GET "+filesPrefix+"{id}/{key}/{path...}", s.handleFile)
}

// filesKey is session id's key under the server's secret.
func (s *Server) filesKey(id string) string {
	mac := hmac.New(sha256.New, s.filesSecret)
	mac.Write([]byte(id))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil)[:18])
}

// filesURL is where session id's worktree is served from.
func (s *Server) filesURL(id string) string {
	return filesPrefix + id + "/" + s.filesKey(id) + "/"
}

// worktreeDir is session id's worktree on this machine. When the session has
// none it has answered the request and reports false.
func (s *Server) worktreeDir(w http.ResponseWriter, r *http.Request, id string) (string, bool) {
	var (
		d   *ui.WebDocs
		err error
	)
	if !s.do(w, r, func(m *ui.Shell) tea.Cmd { d, err = m.WebDocs(id); return nil }) {
		return "", false
	}
	if err != nil {
		writeDocsError(w, err, id)
		return "", false
	}
	dir, ok := d.FilesDir(r.Context())
	if !ok {
		writeError(w, http.StatusNotFound, id+" has no directory")
		return "", false
	}
	return dir, true
}

// handleFile is GET /files/{id}/{key}/{path...}: one file from the session's
// worktree, read through an os.Root so neither ".." nor a symlink leaves it.
func (s *Server) handleFile(w http.ResponseWriter, r *http.Request) {
	id, rel := r.PathValue("id"), r.PathValue("path")
	if !hmac.Equal([]byte(r.PathValue("key")), []byte(s.filesKey(id))) {
		writeError(w, http.StatusNotFound, "no such file")
		return
	}
	dir, ok := s.worktreeDir(w, r, id)
	if !ok {
		return
	}
	rel = path.Clean("/" + rel)[1:]
	// the served directory is the workspace itself, so gummi's own
	// directory — the state database, the paired devices' tokens, the
	// config — sits inside it and is never a session's file
	if rel == "" || underDir(rel, ".git") || underDir(rel, gummidir.Name) || inGummiDir(dir, rel) {
		writeError(w, http.StatusNotFound, "no such file")
		return
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		writeError(w, http.StatusNotFound, id+" has no directory")
		return
	}
	defer func() { _ = root.Close() }()
	f, err := root.Open(rel) // a path that escapes the root is an error too
	if err != nil {
		writeError(w, http.StatusNotFound, "no such file")
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		writeError(w, http.StatusNotFound, "no such file")
		return
	}
	h := w.Header()
	h.Set("Content-Security-Policy", filesCSP)
	h.Set("Cache-Control", "no-store")
	if r.URL.Query().Get("download") == "1" {
		cd := mime.FormatMediaType("attachment", map[string]string{"filename": st.Name()})
		if cd == "" {
			cd = "attachment"
		}
		h.Set("Content-Disposition", cd)
		h.Set("X-Content-Type-Options", "nosniff")
	} else if isPlainTextFile(st.Name()) {
		// Linux /etc/mime.types maps .md, .yaml, .sh, .ts, .py, .diff and similar
		// source files to types browsers download rather than display. Serve them
		// as UTF-8 plain text when opened inline; web assets (.html, .css, .js,
		// .svg, .json, .xml) keep their real types so mockups still load them.
		h.Set("Content-Type", "text/plain; charset=utf-8")
	}
	http.ServeContent(w, r, st.Name(), st.ModTime(), f)
}

// plainTextExts are text and source extensions that browsers should render
// inline rather than download when opened without ?download=1.
var plainTextExts = map[string]bool{
	".txt": true, ".md": true, ".markdown": true,
	".yaml": true, ".yml": true, ".toml": true,
	".ini": true, ".cfg": true, ".conf": true, ".env": true, ".log": true,
	".diff": true, ".patch": true,
	".sh": true, ".bash": true, ".zsh": true, ".fish": true,
	".go": true, ".py": true, ".rs": true, ".rb": true,
	".ts": true, ".tsx": true, ".jsx": true,
	".c": true, ".h": true, ".cc": true, ".cpp": true, ".hpp": true,
	".java": true, ".kt": true, ".swift": true, ".sql": true, ".scad": true,
	".mk": true, ".cmake": true, ".nix": true, ".tf": true, ".hcl": true,
	".proto": true, ".graphql": true, ".gql": true,
}

func isPlainTextFile(name string) bool {
	return plainTextExts[strings.ToLower(filepath.Ext(name))]
}

// inGummiDir reports whether rel under dir resolves, through any link, to
// gummi's own directory or inside it — a $GUMMI_DIR under the workspace
// by another name, or a link pointing into it. An unresolvable path is
// left to the open, which refuses it.
func inGummiDir(dir, rel string) bool {
	gd, err := filepath.EvalSymlinks(gummidir.Resolve(dir))
	if err != nil {
		return false
	}
	target, err := filepath.EvalSymlinks(filepath.Join(dir, filepath.FromSlash(rel)))
	if err != nil {
		return false
	}
	r, err := filepath.Rel(gd, target)
	return err == nil && r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator))
}

// underDir reports whether the slash path rel is dir or inside it.
func underDir(rel, dir string) bool {
	return rel == dir || strings.HasPrefix(rel, dir+"/")
}
