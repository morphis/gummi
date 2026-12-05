// Package driver is gummi's unattended session loop, behind `gummi run`:
// one session (a freeform card) minted from a prompt and kept moving until
// it is done, with no person at the keyboard — for evals and CI.
//
// A question that would wait on a person is answered on their behalf, and
// the answer is put on the stream: the session's ask_user takes its
// recommended option (the one RecommendedOption picks, the board's own
// rule), or is told to decide for itself when it offered none.
//
// Money is the one thing never decided here: the envelope running dry
// stops the drive as exhausted and leaves the card for a person to top up
// on the board. The drive is done when the session is idle with nothing
// queued and no watch open.
package driver

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/morphis/gummi/internal/cardmint"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/state"
)

// The formats of a drive's stream on its writer.
const (
	FormatJSONL = "jsonl"
	FormatText  = "text"
)

// Options configures one drive. Envelope is required.
type Options struct {
	// Envelope is the session's credit budget.
	Envelope int
	// Backend and Model are the agent and model the session runs on;
	// empty is the workspace default.
	Backend string
	Model   string
	// Repo and Base place the session: a configured `repos:` name ("" for
	// the workspace default) and the branch its work forks from ("" for
	// what the repository has checked out).
	Repo string
	Base string
	// Ref is an external correlation id, persisted on the card and echoed
	// on the created line: an eval's case id, a CI job's.
	Ref string
	// Timeout is the inactivity budget: a drive that hears nothing from
	// the session for this long stops as a timeout. 0
	// disables it.
	Timeout time.Duration
	// Verbose adds the session's tool-call activity lines to the stream.
	Verbose bool
	// Format is how the drive's events read on the writer given to New:
	// FormatJSONL (the default) or FormatText, for a person at a terminal.
	Format string
	// JSONL, if set, receives every event as NDJSON, activity lines
	// included, whatever Format is.
	JSONL io.Writer
	// Errs, if set, receives the text form's errors in place of the
	// stream.
	Errs io.Writer
}

// Status is how a drive ended; each maps to the process's exit code.
type Status string

const (
	StatusDone      Status = "done"
	StatusError     Status = "error"
	StatusExhausted Status = "exhausted"
	StatusTimeout   Status = "timeout"
)

// ExitCode is the process exit for s: 0 only when the session is done.
func (s Status) ExitCode() int {
	switch s {
	case StatusDone:
		return 0
	case StatusExhausted:
		return 3
	case StatusTimeout:
		return 4
	}
	return 1
}

// Outcome is a drive's end: its status and the session it drove.
type Outcome struct {
	Status Status
	ID     domain.FeatureID
}

// unattendedAnswer is the answer to a question that offered no options.
const unattendedAnswer = "No one is attending this session: it runs under `gummi run`, " +
	"with no person to answer. Decide for yourself and carry on."

// unattendedNote follows an option the drive chose for the person: the
// choice is gummi's, and nobody is there to do what an option asks of
// them — paste output, run a command, check a machine.
const unattendedNote = "\n\n(Chosen by `gummi run` on the person's behalf: no one is attending this " +
	"session, so nobody can provide information, run commands or check anything for you. Go on from " +
	"what you can read and run yourself.)"

// Driver runs one session unattended. It is the sole consumer of
// engine.Events() for its process, so it drains the stream continuously
// while it waits: the engine's pumps block on a reader that has stopped.
type Driver struct {
	eng   *engine.Engine
	store *state.Store
	ws    state.Workspace
	out   *emitter
	opts  Options

	// what the stream has already carried: the session's replies and its
	// activity feed (verbose)
	replies     int
	activity    int
	activityGen time.Time
	// answered holds the questions this drive has answered, so one that
	// lingers while the engine settles it is not answered twice
	answered map[string]bool
}

// New builds a driver writing its event stream to out, as NDJSON unless
// opts.Format says text. The caller owns
// the engine and agent lifetime.
func New(eng *engine.Engine, store *state.Store, ws state.Workspace, out io.Writer, opts Options) *Driver {
	return &Driver{
		eng: eng, store: store, ws: ws, out: newEmitter(sinks{Out: out, Format: opts.Format, JSONL: opts.JSONL, Errs: opts.Errs}, opts.Verbose), opts: opts,
		answered: map[string]bool{},
	}
}

// Run mints the session the prompt starts, sends the prompt as its first
// turn and drives it to an Outcome. A failure is on the stream as an error
// line and returned beside a StatusError outcome.
func (d *Driver) Run(ctx context.Context, prompt string) (Outcome, error) {
	if strings.TrimSpace(prompt) == "" {
		return d.fail(ctx, "", errors.New("run needs a prompt"))
	}
	if d.opts.Envelope <= 0 {
		return d.fail(ctx, "", errors.New("run needs an envelope"))
	}
	if d.opts.Backend != "" || d.opts.Model != "" {
		if err := engine.CheckSessionModel(d.opts.Backend, d.opts.Model); err != nil {
			return d.fail(ctx, "", err)
		}
	}
	f, err := cardmint.Mint(ctx, d.store, d.ws, cardmint.Input{
		Description: prompt, Envelope: d.opts.Envelope,
		SessionBackend: d.opts.Backend, SessionModel: d.opts.Model,
		Repo: d.opts.Repo, RequireRepo: d.eng.RequireRepo, Base: d.opts.Base,
		ExternalRef: d.opts.Ref,
		// the same prompt run again, an eval's next pass, takes the next
		// free title rather than failing on the last one's
		Unattended: true,
	})
	if err != nil {
		return d.fail(ctx, "", err)
	}
	d.out.Emit(createdEvent{
		Event: "created", ID: string(f.ID), Ref: d.opts.Ref, Title: f.Title,
		Branch: f.BranchName(), Envelope: f.Budget.Envelope,
	})
	ff, err := d.eng.OpenFreeform(ctx, f)
	if err != nil {
		return d.fail(ctx, f.ID, err)
	}
	if err := ff.KickoffWith(ctx, prompt); err != nil {
		return d.fail(ctx, f.ID, err)
	}
	return d.loop(ctx, f.ID)
}

// loop drives the session until it stops: it streams what happened,
// answers what is asked and checks for an end after every event.
func (d *Driver) loop(ctx context.Context, id domain.FeatureID) (Outcome, error) {
	var quiet <-chan time.Time
	var timer *time.Timer
	if d.opts.Timeout > 0 {
		timer = time.NewTimer(d.opts.Timeout)
		defer timer.Stop()
		quiet = timer.C
	}
	for {
		if out, stop, err := d.check(ctx, id); stop {
			return out, err
		}
		select {
		case <-ctx.Done():
			return d.fail(ctx, id, ctx.Err())
		case <-quiet:
			return d.timeout(ctx, id), nil
		case _, ok := <-d.eng.Events():
			if !ok {
				return d.fail(ctx, id, errors.New("engine event stream closed"))
			}
			if timer != nil {
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				timer.Reset(d.opts.Timeout)
			}
		}
	}
}

// check streams what is new, answers any open question, and decides
// whether the drive stops here.
func (d *Driver) check(ctx context.Context, id domain.FeatureID) (Outcome, bool, error) {
	f, err := d.store.GetFeature(ctx, id)
	if err != nil {
		out, err := d.fail(ctx, id, err)
		return out, true, err
	}
	ff := d.eng.Freeform(id)
	var snap engine.Snapshot
	if ff != nil {
		snap = ff.Snapshot()
	}
	d.stream(id, snap)
	switch {
	case f.Stage == domain.StageDone:
		return d.done(ctx, id), true, nil
	case snap.PendingAsk != nil:
		if err := d.answerAsk(ctx, id, snap.PendingAsk); err != nil {
			out, err := d.fail(ctx, id, err)
			return out, true, err
		}
		return Outcome{}, false, nil
	case snap.Exhausted:
		return d.exhausted(ctx, id), true, nil
	case snap.Err != nil && !snap.Busy:
		out, err := d.fail(ctx, id, snap.Err)
		return out, true, err
	case snap.Busy || len(snap.Queued) > 0 || (ff != nil && ff.Watching()):
		return Outcome{}, false, nil
	}
	return d.done(ctx, id), true, nil
}

// answerAsk answers the session's ask_user with its recommended option,
// or, when it offered none, with the word that no one is there.
func (d *Driver) answerAsk(ctx context.Context, id domain.FeatureID, ask *engine.Ask) error {
	key := "ask:" + ask.DecisionID + ":" + ask.CallID
	if d.answered[key] {
		return nil
	}
	answer := engine.RecommendedOption(ask)
	sent := answer + unattendedNote
	if answer == "" {
		answer, sent = unattendedAnswer, unattendedAnswer
	}
	ev := answeredEvent{Event: "answered", ID: string(id), Kind: "ask", Q: ask.Question, Answer: answer}
	if err := d.eng.AnswerCall(ctx, id, ask.CallID, sent, state.ActorAutopilot); errors.Is(err, engine.ErrQuestionMoved) {
		// asked again under the drive since it read the question: the
		// next check reads the one open now and answers that
		return nil
	} else if err != nil {
		return fmt.Errorf("answering %q: %w", firstLine(ask.Question), err)
	}
	d.answered[key] = true
	d.out.Emit(ev)
	return nil
}

// stream emits the session's finished replies, and under verbose its new
// activity lines.
func (d *Driver) stream(id domain.FeatureID, snap engine.Snapshot) {
	if d.replies > len(snap.Transcript) {
		// the conversation was restarted under it (/compact, /handoff)
		d.replies = len(snap.Transcript)
	}
	for ; d.replies < len(snap.Transcript); d.replies++ {
		m := snap.Transcript[d.replies]
		if m.Streaming {
			break
		}
		if m.Author == engine.AuthorAssistant && strings.TrimSpace(m.Content) != "" {
			d.out.Emit(replyEvent{Event: "reply", ID: string(id), Text: m.Content})
		}
	}
	if !d.out.Verbose() {
		return
	}
	if snap.StartedAt != d.activityGen || d.activity > len(snap.Activity) {
		// a respawned backend starts a feed of its own
		d.activityGen, d.activity = snap.StartedAt, 0
	}
	for ; d.activity < len(snap.Activity); d.activity++ {
		d.out.Activity(string(id), "session", snap.Activity[d.activity])
	}
}

// --- ends ----------------------------------------------------------------

func (d *Driver) done(ctx context.Context, id domain.FeatureID) Outcome {
	f, _ := d.store.GetFeature(ctx, id)
	d.out.Emit(doneEvent{
		Event: "done", ID: string(id), Status: string(StatusDone), Branch: f.BranchName(), Spent: d.eng.SessionPoolSpent(ctx, f),
	})
	return Outcome{Status: StatusDone, ID: id}
}

// exhausted is the envelope spent: the session's turn stopped on it, and
// no one here may top it up.
func (d *Driver) exhausted(ctx context.Context, id domain.FeatureID) Outcome {
	f, _ := d.store.GetFeature(ctx, id)
	d.out.Emit(exhaustedEvent{Event: "exhausted", ID: string(id), Spent: d.eng.SessionPoolSpent(ctx, f), Envelope: f.Budget.Envelope})
	return Outcome{Status: StatusExhausted, ID: id}
}

func (d *Driver) timeout(ctx context.Context, id domain.FeatureID) Outcome {
	d.out.Emit(timeoutEvent{
		Event: "timeout", ID: string(id), After: d.opts.Timeout.String(), Spent: d.spent(ctx, id),
		Hint: "nothing happened on the session for the whole --timeout window: " +
			"the backend stalled or lost auth, or the work needs a larger --timeout",
	})
	return Outcome{Status: StatusTimeout, ID: id}
}

// fail emits the error line and returns the StatusError outcome beside the
// error.
func (d *Driver) fail(ctx context.Context, id domain.FeatureID, err error) (Outcome, error) {
	ev := errorEvent{Event: "error", ID: string(id), Error: err.Error()}
	if id != "" {
		ev.Spent = d.spent(ctx, id)
	}
	d.out.Emit(ev)
	return Outcome{Status: StatusError, ID: id}, err
}

// spent is the session's spend so far, for an end line: an eval charges a run that timed out or failed for what it
// spent as surely as one that finished.
func (d *Driver) spent(ctx context.Context, id domain.FeatureID) float64 {
	f, err := d.store.GetFeature(context.WithoutCancel(ctx), id)
	if err != nil {
		return 0
	}
	return d.eng.SessionPoolSpent(context.WithoutCancel(ctx), f)
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return s
}
