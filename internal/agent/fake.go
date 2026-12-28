package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
)

// Fake is an in-process Agent for tests: no subprocess, no network.
// It scripts each session's response from a Responder so orchestrator
// and UI logic can be exercised deterministically.
type Fake struct {
	// Responder produces the event stream for a turn. If nil, Reply is
	// used to build a single message + idle.
	Responder func(opts SessionOpts, msg string) []Event
	// Reply is the assistant text echoed when Responder is nil.
	Reply string
	// Caps is what Capabilities reports.
	Caps Capabilities
	// OnInterrupt, if set, is called each time a session is interrupted
	// (lets a test observe orchestrator-side budget enforcement).
	OnInterrupt func()
	// OnSteer, if set, advertises soft mid-turn steering on fake sessions
	// and is called when Steer is invoked while a turn is in flight.
	OnSteer func(opts SessionOpts, msg string) error
	// OnNewSession, if set, is called with the opts of each session as it
	// opens — the seam for asserting what the engine asked the backend
	// for (a resumed conversation id, a read-only session) when the
	// assertion is about the session's SHAPE rather than about a turn.
	OnNewSession func(opts SessionOpts)
	// OnResolve, if set, is the rest of a turn whose client-tool call was
	// just answered: what a real backend streams once the call it blocked
	// on returns. Without it a resolved call ends nothing, so a turn that
	// asked has to end itself.
	OnResolve func(callID, result string) []Event
	// Rate is the fake's reported CreditRate (0 = engine default). Tests
	// exercising the token-priced fallback set it to price the fake's
	// synthetic token usage into credits.
	Rate float64
	// DieAfter makes a session's event stream close (as if the backend
	// process died) after this many turns have been sent across all
	// sessions, without emitting Idle/Error — the driver's silent-death
	// regression trigger. 0 disables it.
	DieAfter int
	// SendErr, when set, is returned by every Send instead of running a
	// turn. Set it to ErrBusy to model what every real adapter does and
	// this Fake otherwise does not: refuse a second turn while the first
	// is still streaming. Tests that lean on the Fake's permissiveness
	// are pinning a state production cannot reach.
	SendErr error
	// RefuseImages, when set, makes SendTurn refuse a turn's images with
	// ErrImagesUnsupported even though Caps.Images is true — modeling a
	// live per-model refusal (copilot's vision check) that a structural
	// capability gate (checkImageCapable) cannot see ahead of the send.
	RefuseImages bool
	// Models, when non-empty, is what the fake answers when asked for its
	// backend's own model catalog (ModelCataloger), so picker tests can
	// stage "the models this agent provides" without a live CLI. Empty
	// models a backend that cannot enumerate — the picker then offers
	// only what the workspace's profiles run and what is typed.
	Models []string
	// ModelEfforts, when non-nil, is what the fake reports as each model's
	// supported reasoning effort levels (ModelEffortCataloger).
	ModelEfforts map[string][]string
	// OnSetEffort, if set, is called when a fakeSession's SetEffort is
	// invoked; returning ErrEffortNeedsRestart models a backend that needs
	// a respawn to apply the change.
	OnSetEffort func(effort string) error
	// SlashCommands, when non-empty, is what every session answers as the
	// commands its backend runs itself (Commander), as Claude Code lists
	// them on its init line. Test aid.
	SlashCommands []string

	mu       sync.Mutex
	sessions []*fakeSession
	closed   bool
	turns    int
}

// NewFake returns a Fake that echoes a fixed reply and advertises full
// capabilities.
func NewFake(reply string) *Fake {
	return &Fake{
		Reply: reply,
		Caps:  Capabilities{Resume: true, UsageEvents: true, Interrupt: true, Effort: true},
	}
}

// Name implements Agent.
func (f *Fake) Name() string { return "fake" }

// Capabilities implements Agent.
func (f *Fake) Capabilities() Capabilities { return f.Caps }

// CreditRate implements Agent. Tests inject the rate they need via the
// engine's Config.StageBudget / TurnReserve knobs; fake sessions carry no
// realized rate of their own.
func (f *Fake) CreditRate(string) float64 { return f.Rate }

// ModelCatalog implements ModelCataloger, answering Models verbatim.
// A fake with nothing staged answers with no error and no ids, which
// callers read as "cannot say" (engine.SessionModelCatalog).
func (f *Fake) ModelCatalog(context.Context) ([]string, error) {
	return f.Models, nil
}

// CatalogModelEfforts returns ModelEfforts for tests without shadowing
// ModelCatalog on structs that embed *Fake.
func (f *Fake) CatalogModelEfforts() map[string][]string {
	return f.ModelEfforts
}

// NewSession implements Agent.
func (f *Fake) NewSession(_ context.Context, opts SessionOpts) (Session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return nil, errors.New("fake agent is closed")
	}
	s := &fakeSession{
		agent:  f,
		opts:   opts,
		effort: opts.Effort,
		// small buffer so Interrupt takes effect within a few events
		// rather than after a large pre-buffered burst
		raw:    make(chan Event, 4),
		events: make(chan Event),
		stop:   make(chan struct{}),
	}
	go s.forward()
	f.sessions = append(f.sessions, s)
	if f.OnNewSession != nil {
		f.OnNewSession(opts)
	}
	return s, nil
}

// Close implements Agent.
func (f *Fake) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	for _, s := range f.sessions {
		s.closeOnce()
	}
	return nil
}

type fakeSession struct {
	agent *Fake
	opts  SessionOpts

	// raw carries events from streaming goroutines to the forwarder;
	// events is the consumer-facing stream, owned solely by the
	// forwarder so it closes exactly once with no send-on-closed race
	// and no wait for goroutines that a test may have blocked.
	raw    chan Event
	events chan Event
	stop   chan struct{}

	mu        sync.Mutex
	closed    bool
	sends     int
	lastMsg   string
	turns     []Turn
	interrupt bool
	resolved  map[string]string // client-tool callID → result (Resolve)
	compacts  int
	effort    string
	efforts   []string
}

// SetEffort implements EffortSetter on the fake session.
func (s *fakeSession) SetEffort(_ context.Context, effort string) error {
	if s.agent.OnSetEffort != nil {
		if err := s.agent.OnSetEffort(effort); err != nil {
			return err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errors.New("session closed")
	}
	s.effort = effort
	s.efforts = append(s.efforts, effort)
	return nil
}

// Effort returns the current effort set on this fake session (test aid).
func (s *fakeSession) Effort() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.effort
}

// Resolve implements ToolResolver: records the result so a test can
// assert what the orchestrator answered a client-tool call with.
func (s *fakeSession) Resolve(_ context.Context, callID, result string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errors.New("session closed")
	}
	if s.resolved == nil {
		s.resolved = map[string]string{}
	}
	s.resolved[callID] = result
	if f := s.agent.OnResolve; f != nil {
		go s.Push(f(callID, result)...)
	}
	return nil
}

// Resolved returns the result a client-tool call was answered with
// (test aid).
func (s *fakeSession) Resolved(callID string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.resolved[callID]
	return r, ok
}

func (s *fakeSession) Events() <-chan Event { return s.events }

func (s *fakeSession) forward() {
	defer close(s.events)
	for {
		select {
		case <-s.stop:
			return
		case e := <-s.raw:
			select {
			case s.events <- e:
			case <-s.stop:
				return
			}
		}
	}
}

// Push delivers events outside any turn, the way a backend that starts a
// turn by itself does (EventTurnStarted). Test aid.
func (s *fakeSession) Push(events ...Event) {
	for _, e := range events {
		select {
		case s.raw <- e:
		case <-s.stop:
			return
		}
	}
}

// Compact implements Compactor: it counts the call and ends like a turn.
// The engine only routes to it when Caps.Compact is set. Test aid.
func (s *fakeSession) Compact(context.Context) error {
	s.mu.Lock()
	s.compacts++
	s.mu.Unlock()
	go s.Push(Event{Kind: EventMessage, Text: "compacted"}, Event{Kind: EventIdle})
	return nil
}

// SlashCommands implements Commander: the Fake's SlashCommands. Test aid.
func (s *fakeSession) SlashCommands() []string { return s.agent.SlashCommands }

// CompactCount reports how many times Compact was called (test aid).
func (s *fakeSession) CompactCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.compacts
}

func (s *fakeSession) Send(ctx context.Context, msg string) error {
	return s.send(ctx, Turn{Text: msg})
}

// SendTurn implements ImageSender: it refuses with ErrImagesUnsupported
// when the turn carries images and the fake's advertised capabilities say
// it can't take them, matching every real adapter's refusal rule.
func (s *fakeSession) SendTurn(ctx context.Context, turn Turn) error {
	if len(turn.Images) > 0 && (!s.agent.Caps.Images || s.agent.RefuseImages) {
		return fmt.Errorf("fake: %w", ErrImagesUnsupported)
	}
	return s.send(ctx, turn)
}

func (s *fakeSession) send(_ context.Context, turn Turn) error {
	msg := turn.Text
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errors.New("session closed")
	}
	if err := s.agent.SendErr; err != nil {
		s.mu.Unlock()
		return err
	}
	s.sends++
	s.lastMsg = msg
	s.turns = append(s.turns, turn)
	s.interrupt = false
	s.mu.Unlock()

	// Stream asynchronously: a real session delivers events while the
	// caller consumes them, so Send must not block — and the Responder
	// (which a test may block to hold a slot) runs inside the goroutine,
	// not in Send, so it never stalls the caller.
	go func() {
		s.agent.mu.Lock()
		s.agent.turns++
		die := s.agent.DieAfter > 0 && s.agent.turns >= s.agent.DieAfter
		s.agent.mu.Unlock()
		if die {
			s.closeOnce() // event stream ends: the backend "died" mid-turn
			return
		}
		var stream []Event
		if s.agent.Responder != nil {
			stream = s.agent.Responder(s.opts, msg)
		} else {
			reply := s.agent.Reply
			if reply == "" {
				reply = fmt.Sprintf("ack: %s", strings.TrimSpace(msg))
			}
			stream = []Event{
				{Kind: EventMessage, Text: reply},
				{Kind: EventUsage, Usage: Usage{Credits: 1, OutputTokens: int64(len(reply)), Model: s.opts.Model}},
				{Kind: EventIdle},
			}
		}
		for _, e := range stream {
			s.mu.Lock()
			interrupted := s.interrupt
			s.mu.Unlock()
			if interrupted {
				e = Event{Kind: EventIdle}
			}
			select {
			case s.raw <- e:
			case <-s.stop:
				return
			}
			if interrupted {
				return
			}
		}
	}()
	return nil
}

func (s *fakeSession) CanSoftSteer() bool {
	return s.agent.OnSteer != nil
}

func (s *fakeSession) Steer(_ context.Context, msg string) error {
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return errors.New("session closed")
	}
	if s.agent.OnSteer == nil {
		return ErrSteerUnsupported
	}
	return s.agent.OnSteer(s.opts, msg)
}

func (s *fakeSession) Interrupt(_ context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errors.New("session closed")
	}
	s.interrupt = true
	if s.agent.OnInterrupt != nil {
		s.agent.OnInterrupt()
	}
	return nil
}

func (s *fakeSession) Close() error {
	s.closeOnce()
	return nil
}

func (s *fakeSession) closeOnce() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	s.mu.Unlock()
	close(s.stop) // forwarder closes events; blocked goroutines exit via stop
}

// SendCount reports how many turns the session has received (test aid).
func (s *fakeSession) SendCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sends
}

// SessionSendCounts reports every live session's turn count (test aid).
func (f *Fake) SessionSendCounts() []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]int, 0, len(f.sessions))
	for _, s := range f.sessions {
		s.mu.Lock()
		out = append(out, s.sends)
		s.mu.Unlock()
	}
	return out
}

// Turns returns every Turn this session received via Send or SendTurn, in
// order (test aid for asserting what images reached the session).
func (s *fakeSession) Turns() []Turn {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Turn(nil), s.turns...)
}
