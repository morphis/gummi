// Package decisions holds the pure rules for a session's open decisions:
// which of several a session shows (Rank), which attention lane it belongs
// in (Attention), how an ask_user question is offered as options
// (AskOptions), and what answering it with a picked option says
// (AnswerText).
//
// They are the same rules whichever face asks. The TUI's inbox and its
// pinned decision control read them, and the web face reads them to offer
// the same decision with the same options — a session cannot be waiting on
// one thing in the terminal and another in the browser.
package decisions

import (
	"strings"

	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/state"
)

// Rank picks the single decision a session shows when Store.OpenDecisions
// reports more than one at once. Rather than invent a close event for the
// loser, it ranks: the decision that would stop the session *first* wins,
// in the same order the session thread's own pinned control already uses
// to pick its one decision (the TUI's openDecision) — ask > budget — so
// the inbox and the thread can never disagree about what a session is
// waiting on. A run that failed ranks beside a budget stop: both resolve
// only by running again. idle is never a real contender — it means nobody
// is waiting on anyone — and is dropped rather than ranked, as are the
// stops a retired workflow session left recorded (gate, verify,
// conflict): nothing answers those any more.
func Rank(decs []state.OpenDecision) (state.OpenDecision, bool) {
	rank := map[string]int{
		state.DecisionKindAsk:     0,
		state.DecisionKindBudget:  1,
		state.DecisionKindFailure: 1,
	}
	best := -1
	var winner state.OpenDecision
	for _, d := range decs {
		r, ok := rank[d.Kind]
		if !ok {
			continue // DecisionKindIdle, or an unknown kind: never the winner
		}
		if best == -1 || r < best {
			best, winner = r, d
		}
	}
	return winner, best != -1
}

// Lane is the needs-attention queue's own vocabulary for why a session is
// waiting: a failure, a question, a budget stop.
type Lane string

const (
	// LaneFailure: a session errored, or the environment stopped it.
	LaneFailure Lane = "failure"
	// LaneQuestion: the agent asked something and is waiting.
	LaneQuestion Lane = "question"
	// LaneBudget: a stage hit its budget and awaits a top-up/park decision.
	LaneBudget Lane = "budget"
)

// Attention maps a decision's closed-vocabulary Kind (state's
// DecisionKind*) onto the attention queue's Lane (DESIGN §10.18 being the
// queue's primary source): an ask is a question, a budget stays a budget,
// a run that failed is a failure. idle, a retired workflow session's old
// stop, and anything unrecognized report false: nobody is waiting on any
// of them.
func Attention(kind string) (lane Lane, ok bool) {
	switch kind {
	case state.DecisionKindAsk:
		return LaneQuestion, true
	case state.DecisionKindBudget:
		return LaneBudget, true
	case state.DecisionKindFailure:
		return LaneFailure, true
	default:
		return "", false
	}
}

// Option is one answer a decision offers: what the choice is, and the
// detail that says what it does.
//
// There is no key field. There used to be — the workspace accelerator (g, s,
// A, b, d, v…) — but that accelerator only fires from the backlog list,
// where a decision's options never show: on the session page the same letter
// reaches the composer and types. An option that names a key which does
// something else entirely one keystroke later is worse than one that
// names no key at all.
type Option struct {
	Label  string
	Detail string
	// Danger marks an option that cannot be taken back.
	Danger bool
	// Chat marks the synthetic "Chat about this" row AskOptions appends:
	// the answer is the person's own words rather than the row itself, so
	// it is never ticked in a multi-pick and never contributes a label to
	// AnswerText.
	Chat bool
}

// ChatLabel and ChatDetail are what the synthetic chat row says.
const (
	ChatLabel  = "Chat about this"
	ChatDetail = "reply with your own words instead of picking an option"
)

// AskOptions shapes a live ask_user question as options. Every ask gains
// a synthetic "Chat about this" row after the real options, so the
// free-form channel is visible before the person ever types anything.
//
// EVERY ask, not only one that declared allow_free_form: the answer path
// has never honoured that flag — a prose line at any open question is
// delivered as its answer, because the ask is blocking the agent's turn
// from inside a client tool and a second turn is refused. So withholding
// the row withheld nothing but the knowledge that talking was allowed,
// from exactly the questions whose options were too narrow to say what
// the reader meant. The flag is gone from Ask for the same reason.
//
// The row's index is always len(ask.Options): appended last and never
// reordered, so every caller that bounds a cursor or a pick against the
// real options agrees on it without a shared constant.
func AskOptions(ask *engine.Ask) []Option {
	options := make([]Option, 0, len(ask.Options)+1)
	for _, option := range ask.Options {
		options = append(options, Option{Label: option.Label, Detail: option.Detail})
	}
	detail := ChatDetail
	if ask.Restored && len(ask.Options) == 0 {
		// a question re-armed after the process that asked it ended: the
		// agent's options ended with it (decision rows never store them),
		// and a bare chat row would read as all it ever offered
		detail = ChatDetailRestored
	}
	return append(options, Option{Label: ChatLabel, Detail: detail, Chat: true})
}

// ChatDetailRestored is the chat row's detail on a question restored
// without its options (engine.Ask.Restored).
const ChatDetailRestored = "the options the agent offered did not survive the restart of the run that asked — answer in your own words"

// AnswerText is the answer an ask receives when the option at cursor is
// taken — or, for a multi-pick ask with anything picked, the picked
// options' labels joined by ", ". The synthetic chat row (and any index
// past the real options) is never an answer by itself: it yields "", and
// its words are the answer instead.
func AnswerText(ask *engine.Ask, cursor int, picked map[int]bool) string {
	if ask.MultiPick {
		var labels []string
		for i, option := range ask.Options {
			if picked[i] {
				labels = append(labels, option.Label)
			}
		}
		if len(labels) > 0 {
			return strings.Join(labels, ", ")
		}
	}
	if cursor >= 0 && cursor < len(ask.Options) {
		return ask.Options[cursor].Label
	}
	return ""
}
