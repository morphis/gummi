package driver

import (
	"encoding/json"
	"io"
	"sync"
	"time"
)

// emitter writes the drive's event stream. Each event is a struct carrying
// an "event" discriminator and the session's id; the emitter fans it out to
// the sinks the drive was given: the NDJSON stream (one JSON object per
// line), the human-readable text (textsink.go), or both. Writes are
// serialized so no two lines interleave.
type emitter struct {
	mu   sync.Mutex
	json []*json.Encoder
	text *textSink
	// verbose says whether activity lines are produced at all. A JSONL
	// file asks for them even when the terminal's text does not show them.
	verbose bool
}

// sinks says where a drive's events go. Out takes the text or the NDJSON
// by Format; JSONL, if set, takes the NDJSON in full whatever Format is;
// Errs, if set, takes the text form's errors.
type sinks struct {
	Out    io.Writer
	Format string
	JSONL  io.Writer
	Errs   io.Writer
}

func newEmitter(s sinks, verbose bool) *emitter {
	e := &emitter{verbose: verbose}
	if s.Format == FormatText {
		e.text = newTextSink(s.Out, s.Errs, verbose, time.Now)
	} else if s.Out != nil {
		e.json = append(e.json, json.NewEncoder(s.Out))
	}
	if s.JSONL != nil {
		e.json = append(e.json, json.NewEncoder(s.JSONL))
		e.verbose = true
	}
	return e
}

// Emit writes v to every sink. A write that fails is dropped: the stream
// is the report, and a reader that has gone cannot be told.
func (e *emitter) Emit(v any) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, enc := range e.json {
		_ = enc.Encode(v)
	}
	if e.text != nil {
		e.text.write(v)
	}
}

// Verbose says whether activity lines are produced.
func (e *emitter) Verbose() bool { return e.verbose }

// Activity emits one activity line when activity is wanted, and nothing
// otherwise.
func (e *emitter) Activity(id, source, text string) {
	if !e.verbose {
		return
	}
	e.Emit(activityEvent{Event: "activity", ID: id, Source: source, Text: text})
}

// The event payloads; omitempty keeps optional fields off the wire.

type createdEvent struct {
	Event    string `json:"event"`
	ID       string `json:"id"`
	Ref      string `json:"ref,omitempty"`
	Title    string `json:"title,omitempty"`
	Branch   string `json:"branch,omitempty"`
	Envelope int    `json:"envelope"`
}

// replyEvent is one finished reply of the session's agent.
type replyEvent struct {
	Event string `json:"event"`
	ID    string `json:"id"`
	Text  string `json:"text"`
}

// activityEvent is one tool-call line of the session (verbose only), or a
// note from the loop itself.
type activityEvent struct {
	Event  string `json:"event"`
	ID     string `json:"id"`
	Source string `json:"source"`
	Text   string `json:"text"`
}

// answeredEvent is a question the drive answered on the person's behalf.
// Kind is "ask" (the session's ask_user).
type answeredEvent struct {
	Event  string `json:"event"`
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Q      string `json:"q"`
	Answer string `json:"answer"`
}

// doneEvent: the session is idle with nothing queued. Status is done.
type doneEvent struct {
	Event  string  `json:"event"`
	ID     string  `json:"id"`
	Status string  `json:"status"`
	Branch string  `json:"branch,omitempty"`
	Spent  float64 `json:"spent_credits"`
}

// exhaustedEvent: the envelope is spent.
type exhaustedEvent struct {
	Event    string  `json:"event"`
	ID       string  `json:"id"`
	Spent    float64 `json:"spent_credits"`
	Envelope int     `json:"envelope"`
}

type timeoutEvent struct {
	Event string  `json:"event"`
	ID    string  `json:"id"`
	After string  `json:"after"`
	Hint  string  `json:"hint,omitempty"`
	Spent float64 `json:"spent_credits"`
}

// errorEvent: the drive could not go on. Spent is the session's spend so
// far, when there is a session.
type errorEvent struct {
	Event string  `json:"event"`
	ID    string  `json:"id,omitempty"`
	Error string  `json:"error"`
	Spent float64 `json:"spent_credits,omitempty"`
}
