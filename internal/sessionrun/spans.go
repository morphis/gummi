package sessionrun

import (
	"encoding/json"
	"sort"
	"time"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/state"
)

// Span is one interval on a session's record. A zero To means the interval
// is still open — the thing it spans has not ended yet, and every
// consumer clamps it to whatever its own right edge is.
type Span struct {
	From, To time.Time
}

// DecisionSpans derives the session's waiting-on-you intervals from its
// log, raw: each span runs from the decision_open event to the gate or
// ask that answered it, and a span with a zero To is a decision nobody
// has answered yet.
//
// This is the one derivation behind every waiting figure a surface
// shows. Clock.OnYou is these spans clamped to the session's own life
// (openDecisionTime); the workspace timeline draws them clamped to its
// window instead. One record, one correlation rule, two clamps — which
// is what keeps a timeline from ever showing a wait the session's own
// clock would deny, short of the right edge its window ends at.
//
// The correlation rule is exactly the one state.OpenDecisions applies,
// restated over the event slice because this package takes no store: a
// decision opens with an EventDecisionOpen carrying an id and closes
// when a later gate or ask event carries the same id. An answer
// recorded at or before its own question is a clock skew, not a
// negative wait, and the span is dropped rather than inverted.
//
// OpenDecisions' other half holds here too: a decision whose stage the
// session has left is dead, not waiting — nothing can answer it any more
// (DESIGN §6.3's reopen path re-arms a question only into its own
// stage). An unanswered decision therefore ends at the first later
// record of the session anywhere else: an event filed under another stage,
// or the gate crossing that carried it out. Only a decision whose stage
// the session still sits at is open to the right edge.
//
// The spans are unioned rather than left as written because two
// decisions can stand open together — an ask raised while a gate waits
// — and a session cannot wait on two people for twice the time.
func DecisionSpans(evs []state.SessionEvent) []Span {
	return decisionSpans(evs, false)
}

// AskSpans is DecisionSpans narrowed to agent questions: the stretches a
// session stood inside its ask tool, blocked on the reader. They are the
// one kind of open decision that takes time from the agent rather than
// only from the residual — a session asking a question is open on the
// record and doing nothing until it is answered — so every clock that
// counts agent time subtracts them (WorkingTime) before it charges the
// agent, and the time falls to the person instead. A gate standing open
// while a session runs is not like that: the session is really working,
// and that time stays the agent's.
//
// A question blocks the pass that asked it and no other. One left
// unanswered — the session was stopped mid-question, or the session was
// moved on by hand — ends with that pass: at its stage_exit, or at the
// next stage_enter where the log never wrote one (a session runs one stage
// session at a time, the rule sessionrun's pass list closes an unexited
// pass by). Read the other way, a question nobody answered went on
// subtracting from every later pass on the session, and a morning's
// implementation read as time on you. A question the record shows
// answered still runs to its answer, wherever that lands: a session
// restored with its question re-armed is blocked on it until then.
func AskSpans(evs []state.SessionEvent) []Span {
	return decisionSpans(evs, true)
}

// WorkingTime is how much of the session interval [from,to) an agent
// was actually working: the interval less whatever of it fell inside an
// ask span, an unanswered ask running to the interval's end.
func WorkingTime(from, to time.Time, asks []Span) time.Duration {
	if !to.After(from) {
		return 0
	}
	// unioned, so two questions standing together are not subtracted
	// twice — AskSpans already unions its own, a caller's may not be
	d := to.Sub(from) - unionDuration(clampSpans(asks, from, to))
	if d < 0 {
		return 0
	}
	return d
}

// WorkingSpans is WorkingTime at drawing grain: the interval [from,to)
// less every ask span, as the stretches that remain. The workspace fold
// reads concurrency and its busiest stretch off these rather than off
// the session blocks, so a lane blocked on a question neither counts as
// running at once with another nor makes an hour busy.
func WorkingSpans(from, to time.Time, asks []Span) []Span {
	if !to.After(from) {
		return nil
	}
	var out []Span
	cur := from
	for _, sp := range unionSpans(clampSpans(asks, from, to)) {
		if sp.From.After(cur) {
			out = append(out, Span{From: cur, To: sp.From})
		}
		if sp.To.After(cur) {
			cur = sp.To
		}
	}
	if to.After(cur) {
		out = append(out, Span{From: cur, To: to})
	}
	return out
}

func decisionSpans(evs []state.SessionEvent, asksOnly bool) []Span {
	answeredAt := map[string]time.Time{}
	for _, ev := range evs {
		if ev.Kind != state.EventGate && ev.Kind != state.EventAsk {
			continue
		}
		id := correlatingID(ev)
		if id == "" {
			continue
		}
		if at, seen := answeredAt[id]; !seen || ev.At.Before(at) {
			answeredAt[id] = ev.At
		}
	}

	var spans []Span
	for i, ev := range evs {
		if ev.Kind != state.EventDecisionOpen {
			continue
		}
		var p state.DecisionPayload
		if json.Unmarshal([]byte(ev.Payload), &p) != nil || p.ID == "" {
			continue
		}
		ask := p.Kind == state.DecisionKindAsk
		if asksOnly && !ask {
			continue
		}
		var to time.Time
		if at, ok := answeredAt[p.ID]; ok {
			to = at
		} else if end, ok := abandonedAt(evs, i, asksOnly); ok {
			to = end
		}
		if !to.IsZero() && !to.After(ev.At) {
			continue
		}
		spans = append(spans, Span{From: ev.At, To: to})
	}
	return unionSpans(spans)
}

// abandonedAt is when the unanswered decision opened at evs[i] stopped
// being answerable: the first later event the session left its stage by
// (an event filed under another stage, or a gate crossing out of it) —
// and, for a question's hold on its own pass (passEnd), the end of the
// pass it was asked in, whichever comes first. False while nothing on
// the record has ended it.
func abandonedAt(evs []state.SessionEvent, i int, passEnd bool) (time.Time, bool) {
	stage := evs[i].Stage
	for _, ev := range evs[i+1:] {
		if passEnd && (ev.Kind == state.EventStageExit || ev.Kind == state.EventStageEnter) {
			return ev.At, true
		}
		if stage == "" {
			continue
		}
		if ev.Stage != "" && ev.Stage != stage {
			return ev.At, true
		}
		if ev.Kind == state.EventGate {
			var g state.GatePayload
			if json.Unmarshal([]byte(ev.Payload), &g) == nil && g.To != "" && domain.Stage(g.To) != stage {
				return ev.At, true
			}
		}
	}
	return time.Time{}, false
}

// WaitSpans is DecisionSpans at drawing grain: the decision spans
// clamped to [from,to], an unanswered one running to its end. A surface
// that draws the waits uses this; a surface that sums them uses
// WaitTime — the two are the same clamp, which is what keeps a drawn
// wait and a summed one from disagreeing.
func WaitSpans(evs []state.SessionEvent, from, to time.Time) []Span {
	if !to.After(from) {
		return nil
	}
	return clampSpans(DecisionSpans(evs), from, to)
}

// WaitTime is the session's waiting-on-you total over [from,to]: the same
// spans WaitSpans returns, summed as a union. openDecisionTime — the
// per-session clock's charge to a person — is this at the session's own life;
// the workspace window calls it with its own horizon.
func WaitTime(evs []state.SessionEvent, from, to time.Time) time.Duration {
	if !to.After(from) {
		return 0
	}
	return unionDuration(clampSpans(DecisionSpans(evs), from, to))
}

// Buckets turns a name→credits map into the largest-first slice every
// display wants, ties broken by name so the order never wobbles. It is
// the exported form of the fold's own builder, so the workspace report
// — which folds the same shape at fleet scale — cannot grow a second
// ordering that drifts from the one the session's page prints.
func Buckets(m map[string]float64) []Bucket { return buckets(m) }

// spanLater returns the later of two span ends, where a zero end reads
// as unbounded: an open span swallows any closed one it overlaps.
func spanLater(a, b time.Time) time.Time {
	switch {
	case a.IsZero():
		return time.Time{}
	case b.IsZero():
		return time.Time{}
	case a.After(b):
		return a
	default:
		return b
	}
}

// unionSpans merges overlapping and touching spans. An open span (zero
// To) stays open for as long as nothing closed after it.
func unionSpans(spans []Span) []Span {
	if len(spans) == 0 {
		return nil
	}
	sort.Slice(spans, func(i, j int) bool { return spans[i].From.Before(spans[j].From) })
	out := make([]Span, 0, len(spans))
	for _, s := range spans {
		if len(out) == 0 {
			out = append(out, s)
			continue
		}
		cur := &out[len(out)-1]
		// A still-open current span swallows everything; a closed one
		// only merges a successor that starts before it ends.
		if !cur.To.IsZero() && s.From.After(cur.To) {
			out = append(out, s)
			continue
		}
		cur.To = spanLater(cur.To, s.To)
	}
	return out
}

// clampSpans clips spans to [first,last], an open span running to last.
// A span that ends up empty — it began after the window closed, or its
// answer predates the window — is dropped rather than inverted.
func clampSpans(spans []Span, first, last time.Time) []Span {
	var out []Span
	for _, s := range spans {
		from, to := s.From, s.To
		if from.Before(first) {
			from = first
		}
		if to.IsZero() || to.After(last) {
			to = last
		}
		if to.After(from) {
			out = append(out, Span{From: from, To: to})
		}
	}
	return out
}

// unionDuration sums a span slice after merging whatever clipping left
// adjacent.
func unionDuration(spans []Span) time.Duration {
	var total time.Duration
	for _, s := range unionSpans(spans) {
		total += s.To.Sub(s.From)
	}
	return total
}
