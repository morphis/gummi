package state

// The store's observer: the seam workspace hooks ride. Every caller reaches
// a crossing, a park, a decision or a creation through this store, so
// reporting those here — once, post-commit, with the same payloads the
// log holds — is what lets the TUI, the headless driver and the CLI
// verbs fire hooks without each growing its own call sites (the same
// single-seam argument as the gate event itself).
//
// Two kinds below are observer-only synthetics: they exist so the
// reporter can say "this happened" without inventing log rows for it.
// They are never written to card_events.

// EventCreated is the observer-only kind reporting a session's creation.
// It is never written to card_events — the features row is the record —
// but a hook hearing "a session was minted" should not have to poll for it.
const EventCreated = "created"

// EventVerified is the observer-only kind reporting that a session's verify
// gate passed and its branch became ready to land — SetVerifiedAt's
// stamp, the moment gummi's job is done (DESIGN §7: gummi ends at a
// verified branch). It fires there, not at the later verify→done
// crossing, because that crossing needs a merge or a hand-off that may
// never come: a headless `run` stops at the verified branch, and the one
// event its caller is waiting for must not wait on a landing. The
// crossing still reports itself as the gate event it is.
const EventVerified = "verified"

// Observer receives committed events worth surfacing to hooks, in the
// shape of the log row that carries them (payloads are the log's own
// kind-specific JSON; EventCreated/EventVerified carry none). It is
// called synchronously on the committing goroutine and MUST be
// non-blocking and infallible — the hooks.Dispatcher's Observe is the
// reference implementation (queue-or-drop). The observer sees only
// events that were actually committed: a deduped no-op insert reports
// nothing, the same honesty the log itself keeps.
type Observer func(ev SessionEvent)

// hookableKind is the set of event kinds the observer is called for.
// Everything session-shaped (messages, tool calls, stage_enter runs,
// ask answers) is deliberately absent: hooks are for state changes, not
// narration, and the log still records those for its own readers.
func hookableKind(kind string) bool {
	switch kind {
	case EventGate, EventPark, EventDecisionOpen, EventCreated, EventVerified:
		return true
	}
	return false
}

// SetObserver installs the observer. Call it once, after OpenStore and
// before the store is handed to any concurrent writer (the engine, the
// TUI), so the assignment never races an event being raised. A nil
// observer (the default) makes the reporting a no-op.
func (s *Store) SetObserver(o Observer) { s.observer = o }

// observe reports one committed event to the installed observer. The
// hookable filter lives here so the reporter — not each call site — owns
// the "what is worth hearing" question.
func (s *Store) observe(ev SessionEvent) {
	if s.observer == nil || !hookableKind(ev.Kind) {
		return
	}
	s.observer(ev)
}
