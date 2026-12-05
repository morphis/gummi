package state

import (
	"fmt"
	"sync"

	"github.com/morphis/gummi/internal/domain"
)

// SessionLocks holds a workspace's per-session locks on behalf of one long-lived
// process — the TUI workspace.
//
// Headless run/resume/verify/merge/clean each take SessionLockFile for the
// span of one command and let it go (cmd/gummi), which is all a
// one-shot process needs. The workspace is different: it drives many sessions at
// once, over its whole lifetime, from several places at once (a session,
// a merge, a rebase). It needs the same cross-process exclusion, but
// re-acquiring the same session's flock from within the same process fails
// exactly as a foreign process's would — advisory locks are per open file
// description, not per process. So the workspace holds each session's lock once
// and refcounts it here: concurrent holders inside this process share the
// one flock, while any other gummi is excluded for as long as any of them
// is live.
//
// A nil *SessionLocks is a working no-op that hands back a no-op release, so
// callers that do their own locking (the headless driver, which already
// holds the session's lock around the whole command) and tests need no
// branch at each call site.
type SessionLocks struct {
	ws Workspace

	mu   sync.Mutex
	held map[domain.SessionID]*heldSession
}

// heldSession is one flock plus the number of live holders inside this
// process.
type heldSession struct {
	release func()
	n       int
}

// NewCardLocks returns the registry for ws. The workspace builds exactly one
// and shares it between its engine and its own git verbs, so a merge on a
// session this workspace is already driving joins the lock it holds instead of
// deadlocking against itself.
func NewSessionLocks(ws Workspace) *SessionLocks {
	return &SessionLocks{ws: ws, held: map[domain.SessionID]*heldSession{}}
}

// Acquire takes (or joins) the lock on session id and returns the release
// for this holder. The returned func is idempotent — a caller that
// releases on two paths releases once — and the flock itself is dropped
// only when the last holder in this process lets go.
//
// It returns ErrLocked, wrapped with the session id, when another gummi
// process holds the session: a headless run/resume/merge/clean for it.
func (c *SessionLocks) Acquire(id domain.SessionID) (func(), error) {
	if c == nil {
		return func() {}, nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if h, ok := c.held[id]; ok {
		h.n++
		return c.releaser(id), nil
	}
	release, err := AcquireLock(c.ws.SessionLockFile(id))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", id, err)
	}
	c.held[id] = &heldSession{release: release, n: 1}
	return c.releaser(id), nil
}

// Holds reports whether this process currently holds session id's lock. It
// is the honest answer to "are we driving this", for a caller deciding
// whether a refusal belongs to another process or to this one.
func (c *SessionLocks) Holds(id domain.SessionID) bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.held[id]
	return ok
}

// releaser builds this holder's one-shot release.
func (c *SessionLocks) releaser(id domain.SessionID) func() {
	var once sync.Once
	return func() { once.Do(func() { c.drop(id) }) }
}

// drop retires one holder, unlocking when the last lets go.
func (c *SessionLocks) drop(id domain.SessionID) {
	c.mu.Lock()
	defer c.mu.Unlock()
	h, ok := c.held[id]
	if !ok {
		return
	}
	h.n--
	if h.n > 0 {
		return
	}
	delete(c.held, id)
	h.release()
}
