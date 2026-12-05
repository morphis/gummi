package ui

import (
	"context"
	"errors"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/morphis/gummi/internal/domain"
)

// The workspace's surfaces beyond a single session — goals, stacks, spec ingest,
// bug import — for the web face (DESIGN §20.1). Each
// is a pair: a projection read inside the Shell's loop, and an intent that
// runs the same function the TUI's key or dialog runs, with the dialog's
// answer passed in rather than asked for.
//
// Most of those functions return a command that does the work off the
// loop and reports it as a notice. A web request wants that notice as its
// answer, so Await runs the command on the request's goroutine instead of
// the program's and then hands the message it produced back to the loop —
// exactly the message the program would have delivered, so the workspace
// reloads and toasts as it does after a keypress.

// WebErrorCode classes a refusal the way the HTTP answer will.
type WebErrorCode int

// The refusal classes.
const (
	// WebBadRequest: the request itself is incomplete or malformed.
	WebBadRequest WebErrorCode = iota + 1
	// WebNotFound: it names something the workspace does not have.
	WebNotFound
	// WebConflict: the workspace cannot do it in the state it is in.
	WebConflict
	// WebUnavailable: the workspace has no engine (no agent configured) or
	// nothing to do it with.
	WebUnavailable
)

// WebError is an intent the workspace refused before running anything.
type WebError struct {
	Code WebErrorCode
	Text string
	// Reason is a machine word for a refusal the page answers specially:
	// "busy" (a line handed back), "confirm" (ask, then send Confirm),
	// and on a session's answer, send and actions also "answered", "moved",
	// "needs" and "newcard" (webapi's Conflict* words).
	Reason string
	// By and Receipt name who answered first and what they said, on an
	// "answered"; Needs is the input a "needs" (or "confirm") asks for.
	By, Receipt, Needs string
	// Confirm is a "confirm"'s token: the yes to the question in Text,
	// and to nothing else (webConfirmToken).
	Confirm string
	// Option names the choice a "confirm" carries beside its yes
	// (webapi.Error.Option).
	Option string
	// Draft is the landing message a landing stopped to have read, on a
	// "needs" message; nil when the stop is not a landing's.
	Draft *string
}

func (e *WebError) Error() string { return e.Text }

func webErr(code WebErrorCode, format string, args ...any) error {
	return &WebError{Code: code, Text: fmt.Sprintf(format, args...)}
}

// WebOutcome is what an intent's command reported: the sentence the
// TUI's status band would have shown, and whether it reports a failure.
type WebOutcome struct {
	Text string
	Err  bool
	// ID names what the intent made or touched, when it made something.
	ID string
}

// Await runs fn inside the Shell's loop, then runs the command it returned
// on the caller's goroutine and hands the resulting message back to the
// loop. An error from fn is a refusal: nothing ran.
func (b *Bridge) Await(ctx context.Context, fn func(m *Shell) (tea.Cmd, error)) (WebOutcome, error) {
	var (
		cmd  tea.Cmd
		ferr error
	)
	if err := b.Do(ctx, func(m *Shell) tea.Cmd { cmd, ferr = fn(m); return nil }); err != nil {
		return WebOutcome{}, err
	}
	if ferr != nil {
		return WebOutcome{}, ferr
	}
	return b.finish(cmd), nil
}

// finish runs cmd here and delivers its message to the loop.
func (b *Bridge) finish(cmd tea.Cmd) WebOutcome {
	if cmd == nil {
		return WebOutcome{}
	}
	msg := cmd()
	out := outcomeOf(msg)
	b.deliver(msg)
	return out
}

// deliver hands msg to the loop as if a command had returned it.
func (b *Bridge) deliver(msg tea.Msg) {
	if msg == nil {
		return
	}
	select {
	case <-b.stopped:
	default:
		b.prog.Send(msg)
	}
}

// outcomeOf reads what a command's message says happened.
func outcomeOf(msg tea.Msg) WebOutcome {
	switch msg := msg.(type) {
	case noticeMsg:
		return WebOutcome{Text: msg.webText(), Err: msg.isErr}
	}
	return WebOutcome{}
}

// webLoad runs prep inside the loop, where it may read the model and pick
// up the handles it needs, and the IO it returns outside it.
func webLoad[T any](ctx context.Context, b *Bridge, prep func(m *Shell) (func(context.Context) (T, error), error)) (T, error) {
	var (
		zero T
		io   func(context.Context) (T, error)
		perr error
	)
	if err := b.Do(ctx, func(m *Shell) tea.Cmd { io, perr = prep(m); return nil }); err != nil {
		return zero, err
	}
	if perr != nil {
		return zero, perr
	}
	return io(ctx)
}

// webID reads a session id the way the CLI does: case does not matter.
func webID(id string) domain.SessionID {
	return domain.SessionID(strings.ToUpper(strings.TrimSpace(id)))
}

// IsWebError reports whether err is a workspace refusal, and which.
func IsWebError(err error) (*WebError, bool) {
	var we *WebError
	if errors.As(err, &we) {
		return we, true
	}
	return nil, false
}

// Reload asks the workspace to read its rows again, as r does: for a host
// whose store moved behind the workspace's back.
func (b *Bridge) Reload(ctx context.Context) error {
	return b.Do(ctx, func(m *Shell) tea.Cmd { return m.loadRows })
}
