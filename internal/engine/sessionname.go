package engine

// A session's name: its title. A session is minted with the title its
// first sentence gives (sessionmint), and triage may give it a better one
// before its agent hears the first turn (triage.go).

import (
	"context"
	"fmt"
	"strings"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/domain"
)

// RenameSession titles a session anew and returns the title it set. The
// words the session was opened with stay its one-liner.
func (e *Engine) RenameSession(ctx context.Context, id domain.SessionID, title string) (string, error) {
	f, err := e.session(ctx, id)
	if err != nil {
		return "", err
	}
	if !f.IsFreeform() || f.IsChild() {
		return "", fmt.Errorf("%s is not a session, and only a session is renamed", f.Name())
	}
	title = domain.DeriveTitle(title)
	slug, err := domain.Slugify(title)
	if err != nil {
		return "", err
	}
	if title == f.Title {
		return title, nil
	}
	if f.OneLiner == "" {
		f.OneLiner = f.Title
	}
	f.Title, f.Slug = title, slug
	if err := e.cfg.Store.UpdateSession(ctx, &f); err != nil {
		return "", err
	}
	e.send(Event{Session: id, Stage: f.Stage, Kind: EventUpdated})
	return f.Title, nil
}

// RenameCommand runs /rename's arguments on a session's conversation: what a
// face's menu sends without going through the composer.
func (e *Engine) RenameCommand(ctx context.Context, id domain.SessionID, args string) error {
	ff, err := e.objectiveSession(ctx, id)
	if err != nil {
		return err
	}
	return ff.runRenameCommand(ctx, args)
}

// runRenameCommand answers /rename: alone, the session's name; with a
// title, the session renamed to it, once its turn has ended.
func (ff *FreeformSession) runRenameCommand(ctx context.Context, args string) error {
	e := ff.engine
	sess, err := ff.ensureConversation(ctx)
	if err != nil {
		return err
	}
	f, err := e.session(ctx, ff.id)
	if err != nil {
		return err
	}
	out := nameReport(f.Title)
	if args = strings.TrimSpace(args); args != "" {
		if sess.Busy() {
			return fmt.Errorf("%s is mid-turn; rename it once this turn ends: %w", f.Name(), agent.ErrBusy)
		}
		n, err := e.RenameSession(ctx, ff.id, args)
		if err != nil {
			return err
		}
		out = nameReport(n)
	}
	sess.appendToolDone("gummi /"+renameCommand.Name, true, out)
	e.persist(sess)
	e.send(Event{Session: ff.id, Kind: EventUpdated})
	return nil
}

// nameReport is the thread's line for a session's name.
func nameReport(title string) string { return fmt.Sprintf("Titled %q.", title) }
