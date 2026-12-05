package state

import (
	"errors"
	"fmt"
	"path/filepath"

	"github.com/morphis/gummi/internal/domain"
)

// ErrLocked is returned by AcquireLock when another process already holds
// the lock — for a per-session lock, another drive of the same session: a
// concurrent run/resume/merge/clean, or an open workspace driving it (the
// workspace takes each session's lock too, via SessionLocks).
//
// The wording stays symmetric on purpose: either side can be the one
// refused, so it names the situation rather than assuming the reader is
// the headless caller.
var ErrLocked = errors.New("another gummi process is already driving this session — wait for it to finish, or stop it")

// LockFile is the workspace's exclusive-instance lock path, taken by the
// TUI for its whole lifetime so a second interactive workspace refuses to open
// while one is already up. It is deliberately NOT taken by headless
// run/resume/verify/merge/clean — those hold a per-session lock instead
// (SessionLockFile), so independent sessions drive concurrently.
// It lives under the gitignored state/ dir, so it is never committed and
// never leaves the machine.
func (w Workspace) LockFile() string { return filepath.Join(w.StateDir(), "instance.lock") }

// SessionLockFile is the per-session exclusive lock path for one work item. Two
// disjoint sessions take disjoint locks and drive concurrently; two drives of
// the same session at once are refused with ErrLocked — two resumes, a resume
// and a merge, or a headless drive racing an open workspace, which holds this
// same lock for every session it drives (state.SessionLocks). It lives under the gitignored
// state/ dir, so it
// is never committed and never leaves the machine.
func (w Workspace) SessionLockFile(id domain.SessionID) string {
	return filepath.Join(w.StateDir(), "locks", fmt.Sprintf("%s.lock", id))
}
