package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/coder/websocket"

	"github.com/morphis/gummi/internal/term"
	"github.com/morphis/gummi/internal/ui"
	"github.com/morphis/gummi/internal/webapi"
)

// A shell in a session's worktree, for the page's Terminal tab. It exists
// only on a server started with --terminal (Options.Terminal): everything
// else here is what a person at the TUI can do, and this is whatever the
// person running the server can do.
//
// The page talks to it over a WebSocket. Binary frames are the terminal's
// bytes, both ways. A text frame from the page is a termMsg; one from the
// server is a termExit, sent once, before it closes the socket.
//
// A browser tells a page nothing about a handshake that was refused, so
// the same GET without the upgrade answers what the upgrade would have
// been refused with, and starts nothing.
//
// The shell is the session's, not the socket's: it keeps running when the
// page goes away, and the next socket is replayed the tail of its output
// (internal/term). It ends when the person exits it, when its worktree
// goes, after an hour with no page attached, and with the server.

const (
	// termWriteTimeout bounds one write to a page that has stopped reading.
	termWriteTimeout = 10 * time.Second
	// termMaxFrame bounds one frame from the page: a paste.
	termMaxFrame = 1 << 20
)

// termRecheck is how often an open socket is pinged and its device checked
// to be paired still. A variable so a test can shorten it.
var termRecheck = 30 * time.Second

// termMsg is the page telling the shell its window's size, or to end: a
// shell that no longer answers its keys has no other way out.
type termMsg struct {
	Cols int  `json:"cols,omitempty"`
	Rows int  `json:"rows,omitempty"`
	End  bool `json:"end,omitempty"`
}

// termExit is the server saying the shell has ended, and how.
type termExit struct {
	Exit int `json:"exit"`
}

func (s *Server) termRoutes() {
	if s.terms == nil {
		return
	}
	s.api("GET /api/sessions/{id}/term", s.handleTerm)
}

// termDir is where session id's shell opens (ui.WebDocs.TermDir), made now
// when create is set; ok is false once it has answered.
func (s *Server) termDir(w http.ResponseWriter, r *http.Request, id string, create bool) (string, bool) {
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
	dir, err := d.TermDir(r.Context(), create)
	if err != nil {
		s.fail(w, err)
		return "", false
	}
	return dir, true
}

// handleTerm is GET /api/sessions/{id}/term, upgraded to a WebSocket: the
// session's shell, started if it has none.
func (s *Server) handleTerm(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	upgrade := strings.EqualFold(r.Header.Get("Upgrade"), "websocket")
	// a session that has taken no turn yet has no tree: the shell makes
	// it, as the turn would, but the check without the upgrade makes nothing
	dir, ok := s.termDir(w, r, id, upgrade && isSameOrigin(r))
	if !ok {
		return
	}
	if !upgrade {
		if err := s.terms.Check(id); err != nil {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, struct{}{})
		return
	}
	// An upgrade is a GET, which Handler's same-origin check lets through
	// as a read. This one is the most a request here can ask for, so it is
	// held to what a write is: the cookie alone opens nothing.
	if !isSameOrigin(r) {
		writeError(w, http.StatusForbidden, "cross-origin terminal refused")
		return
	}
	q := r.URL.Query()
	cols, _ := strconv.Atoi(q.Get("cols"))
	rows, _ := strconv.Atoi(q.Get("rows"))
	if cols <= 0 || rows <= 0 {
		cols, rows = 80, 24
	}
	sess, created, err := s.terms.Open(id, dir, cols, rows)
	switch {
	case errors.Is(err, term.ErrTooMany):
		writeError(w, http.StatusConflict, err.Error())
		return
	case err != nil:
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		// Accept has answered; a shell started for a socket that never
		// opened has nobody to use it
		if created {
			s.terms.End(id)
		}
		return
	}
	defer func() { _ = conn.CloseNow() }()
	conn.SetReadLimit(termMaxFrame)
	if created {
		who, _ := WhoFrom(r.Context())
		s.opt.Log("web: %s on %s opened a terminal in %s (%s)", who.Person, who.Device, id, dir)
		s.hub.publish(webapi.Change{
			Kind: webapi.ChangeToast, ID: id, Except: who.DeviceID,
			Text: who.Person + " on " + who.Device + " opened a terminal in " + id,
		})
	}

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	replay, sub := sess.Attach()
	defer func() { sub.Detach(s.now()) }()

	// what the page types, and its window's size
	go func() {
		defer cancel()
		for {
			typ, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			if typ == websocket.MessageBinary {
				if sess.Write(data) != nil {
					return
				}
				continue
			}
			var m termMsg
			if json.Unmarshal(data, &m) != nil {
				continue
			}
			if m.End {
				who, _ := WhoFrom(r.Context())
				s.opt.Log("web: %s on %s ended the terminal in %s", who.Person, who.Device, id)
				go sess.Close()
				continue
			}
			if m.Cols > 0 && m.Rows > 0 {
				sess.Resize(m.Cols, m.Rows)
			}
		}
	}()

	write := func(typ websocket.MessageType, p []byte) bool {
		wctx, done := context.WithTimeout(ctx, termWriteTimeout)
		defer done()
		return conn.Write(wctx, typ, p) == nil
	}
	if len(replay) > 0 && !write(websocket.MessageBinary, replay) {
		return
	}
	tick := time.NewTicker(termRecheck)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case chunk, ok := <-sub.C:
			if ok {
				if !write(websocket.MessageBinary, chunk) {
					return
				}
				continue
			}
			select {
			case <-sess.Done():
				msg, _ := json.Marshal(termExit{Exit: sess.ExitCode()})
				write(websocket.MessageText, msg)
				_ = conn.Close(websocket.StatusNormalClosure, "the shell exited")
			default:
				// the page fell too far behind to keep: it comes back
				// and is replayed the scrollback
				_ = conn.Close(websocket.StatusTryAgainLater, "the page fell behind")
			}
			return
		case <-tick.C:
			// a device unpaired since the socket opened keeps no shell
			if who, ok := s.who(r); !ok || who.Pending {
				_ = conn.Close(websocket.StatusPolicyViolation, "this browser is not paired with the workspace")
				return
			}
			pctx, done := context.WithTimeout(ctx, termWriteTimeout)
			err := conn.Ping(pctx)
			done()
			if err != nil {
				return
			}
		}
	}
}
