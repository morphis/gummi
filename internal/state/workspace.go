package state

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/gummidir"
)

// Workspace locates gummi's on-disk layout: the one directory every session
// works in (DESIGN §30), with gummi's own .gummi beside the work.
type Workspace struct {
	// Root is the workspace: the directory gummi was started in, where
	// .gummi lives and every session works.
	Root string
}

// GummiDir is the repo-committed gummi directory.
//
// It is $GUMMI_DIR when that is set, else Root/.gummi.
func (w Workspace) GummiDir() string { return gummidir.Resolve(w.Root) }

// StateDir holds machinery (SQLite DB, drafts). Never committed; mode 0700.
func (w Workspace) StateDir() string { return filepath.Join(w.GummiDir(), "state") }

// WebDir holds `gummi web`'s machinery: the paired-device tokens and the
// running server's address file. It sits under StateDir rather than beside
// the specs because everything in it is a secret or a per-machine
// artifact — a repository that commits its .gummi must not carry the keys
// to somebody's workspace.
func (w Workspace) WebDir() string { return filepath.Join(w.StateDir(), "web") }

// HooksDir holds the git hooks gummi names to git in its own environment
// (coauthor.UseCoAuthorHooks), never a repository's.
func (w Workspace) HooksDir() string { return filepath.Join(w.StateDir(), "hooks") }

// AttachmentsDir holds uploaded images, content-addressed by sha256
// (internal/attachment). Workspace content, never committed — the same
// `.gummi/attachments/<id>.<ext>` path a spec-anchored link names, always
// relative to Root.
func (w Workspace) AttachmentsDir() string { return filepath.Join(w.GummiDir(), "attachments") }

// SeqFile is the FD-NNN monotonic counter.
func (w Workspace) SeqFile() string { return filepath.Join(w.GummiDir(), "seq") }

// ScratchFilesDir is where a session's conversations put throwaway files — the
// prototype program a plan session writes to check an assumption, the
// probe a critique compiles to confirm a value.
//
// It exists because the instruction alone did not hold. The boundary hint
// has always said to keep scratch out of the work and to use "a temporary
// directory of your own (mktemp -d)" — and sessions wrote /tmp/t.go
// instead, which is fine until two sessions on one machine pick the same
// name and read each other's program. Naming a real per-session directory in
// the hint replaces advice with an address. Under .gummi/state, never
// committed.
func (w Workspace) ScratchFilesDir(id domain.SessionID) string {
	return filepath.Join(w.StateDir(), "scratch", string(id))
}

// MemoryDir holds freeform sessions' project memory: the global memory file
// every freeform session here reads, and one subdirectory per session
// holding that session's own session memory. Workspace content, never
// committed.
func (w Workspace) MemoryDir() string { return filepath.Join(w.GummiDir(), "memory") }

// GlobalMemoryFile is the global memory file: the tier every freeform
// session in this workspace is handed at spawn.
func (w Workspace) GlobalMemoryFile() string {
	return filepath.Join(w.MemoryDir(), "global.md")
}

// SessionMemoryDir is one freeform session's own memory directory (its
// memory and dead-ends). Keyed by session, so a session's memory is its own
// and no session ever has another's.
func (w Workspace) SessionMemoryDir(id domain.SessionID) string {
	return filepath.Join(w.MemoryDir(), string(id))
}

// SessionMemoryFile is the session's own working-notes file inside its
// session memory directory. It was named plan.md until the memory tier
// carried one name end to end; LegacyPlanRename moves an old file aside
// on first touch.
func (w Workspace) SessionMemoryFile(id domain.SessionID) string {
	return filepath.Join(w.SessionMemoryDir(id), "memory.md")
}

// LegacyPlanRename migrates a session's memory from its former file
// name, plan.md, to the current one: it is what a reader or writer that
// finds memory.md absent and plan.md present calls before touching the
// file, so existing sessions keep their working notes under the renamed
// name without a migration pass.
//
// The rename is no-replace by construction, not by check: os.Link lands
// a second name on the old file's inode — atomic, and it fails with
// EEXIST when memory.md already exists — and only then is plan.md
// removed. A checked os.Rename would be check-then-act and would replace
// the target on collision: a web GET could find memory.md absent, watch
// a session's write land it, and clobber the fresh write. No lock is
// what makes this safe to call from anywhere: the link replaces nothing,
// so a concurrent write always wins, and EEXIST (already migrated, or a
// fresh write won the race) and ENOENT (nothing to migrate) are both
// benign — not renamed, nil error. A crash between link and remove
// leaves both files; the next touch reads EEXIST as already-migrated and
// the stray plan.md is ignored.
func (w Workspace) LegacyPlanRename(id domain.SessionID) (bool, error) {
	old := filepath.Join(w.SessionMemoryDir(id), "plan.md")
	next := w.SessionMemoryFile(id)
	err := os.Link(old, next)
	switch {
	case err == nil:
		// the link landed on the absent target: drop the old name, best
		// effort — a failed remove is the stray-plan.md case above
		_ = os.Remove(old)
		return true, nil
	case errors.Is(err, fs.ErrExist), errors.Is(err, fs.ErrNotExist):
		return false, nil
	default:
		return false, fmt.Errorf("migrating %s to %s: %w", old, next, err)
	}
}

// ConfigFile is the workspace config (permissions, the default agent, …).
func (w Workspace) ConfigFile() string { return filepath.Join(w.GummiDir(), "config.yaml") }

// DBFile is the SQLite state store.
func (w Workspace) DBFile() string { return filepath.Join(w.StateDir(), "gummi.db") }

// LiveFile is where the process driving session id mirrors its live agent
// stream — the transcript deltas, tool calls, and state changes that
// otherwise never leave that process's memory — one JSON object per line
// (internal/livelog). A second gummi (a watching workspace, `gummi watch`)
// tails it to render the run it does not own. Unlike EventsFile it is
// per-session and truncated by each new session: it is the current view,
// not the history, which stays in the store.
func (w Workspace) LiveFile(id domain.SessionID) string {
	return filepath.Join(w.StateDir(), "live", fmt.Sprintf("%s.jsonl", id))
}

// EventsFile mirrors the driver's NDJSON stream, one JSON object per line,
// append-only. It lives beside the pid file so a caller whose wrapper died
// mid-run can tail progress off disk instead of a lost stdout pipe.
func (w Workspace) EventsFile() string { return filepath.Join(w.StateDir(), "events.jsonl") }

// gummiIgnore is .gummi/.gitignore, written by Init: when the workspace
// is itself a git checkout, nothing of gummi's is ever committed in it.
const gummiIgnore = "# written by gummi — machinery, never commit\n*\n"

// Open returns the Workspace rooted at root, requiring that a workspace has
// already created it there.
func Open(ws string) (Workspace, error) {
	w := Workspace{Root: ws}
	fi, err := os.Lstat(w.GummiDir())
	if err != nil {
		return Workspace{}, fmt.Errorf("no gummi directory %s (run `gummi` there first): %w", ws, err)
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return Workspace{}, fmt.Errorf("%s is a symlink; refusing to use a redirected gummi directory", w.GummiDir())
	}
	return w, nil
}

// Init creates the .gummi skeleton in ws, the workspace: any directory,
// a git checkout or not. Init is idempotent: existing files, and in
// particular an existing seq counter, are never clobbered.
func Init(ws string) (Workspace, error) {
	w := Workspace{Root: ws}
	// A cloned repo can ship .gummi (or any of its subdirs) as a committed
	// symlink pointing elsewhere, and a plain MkdirAll would follow it and
	// write outside the workspace. Check each directory for a symlink *before*
	// creating it, in parent-before-child order so every parent is already
	// verified when its child is checked. gummi must only ever write inside
	// the workspace's own .gummi.
	dirs := []struct {
		path string
		perm os.FileMode
	}{
		{w.GummiDir(), 0o750},
		{w.StateDir(), 0o700},
	}
	for _, d := range dirs {
		if err := MkdirChecked(d.path, d.perm); err != nil {
			return Workspace{}, err
		}
	}
	// The dir may predate this run with looser permissions; state can
	// hold transcripts, so enforce 0700 either way.
	if err := os.Chmod(w.StateDir(), 0o700); err != nil { //nolint:gosec // directories need the execute bit; 0700 is owner-only
		return Workspace{}, fmt.Errorf("securing state dir: %w", err)
	}
	ignore := filepath.Join(w.GummiDir(), ".gitignore")
	if err := writeIfAbsent(ignore, gummiIgnore); err != nil {
		return Workspace{}, err
	}
	if err := writeIfAbsent(w.SeqFile(), "0\n"); err != nil {
		return Workspace{}, err
	}
	return w, nil
}

// MkdirChecked creates a gummi directory unless it already exists, but
// first refuses a symlink or non-directory sitting at that path — the
// committed-symlink escape a bare MkdirAll would silently follow. The
// caller creates parents before children, so a verified parent means only
// the leaf component here can be hostile.
func MkdirChecked(path string, perm os.FileMode) error {
	if fi, err := os.Lstat(path); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%s is a symlink; refusing to use a redirected gummi directory", path)
		}
		if !fi.IsDir() {
			return fmt.Errorf("%s exists and is not a directory", path)
		}
		return nil // already a real directory
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("inspecting %s: %w", path, err)
	}
	if err := os.MkdirAll(path, perm); err != nil {
		return fmt.Errorf("creating %s: %w", path, err)
	}
	return nil
}

// writeIfAbsent creates path with content unless it already exists.
// Stat errors other than not-exist are real failures and propagate.
func writeIfAbsent(path, content string) error {
	_, err := os.Stat(path)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, fs.ErrNotExist):
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			return fmt.Errorf("writing %s: %w", path, err)
		}
		return nil
	default:
		return fmt.Errorf("checking %s: %w", path, err)
	}
}
