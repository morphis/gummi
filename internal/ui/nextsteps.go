package ui

import (
	"context"
	"encoding/json"
	"time"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/state"
	"github.com/morphis/gummi/internal/worktree"
)

// The status bar answers "what keys exist"; this file answers "what
// should I do with this feature right now, and why". nextActions is a
// pure function over nextInput so the whole state → guidance mapping
// lives (and is table-tested) in one place; assembling nextInput does
// no IO, so the dashboard renders the block every frame.

// nextAction is one option in a workflow decision. The key is only its
// current accelerator; id is the stable semantic identity carried into
// decision answers, so two options that happen to share a key do not
// become the same choice.
// name is how a sentence built from in names another card.
func (in nextInput) name(id domain.FeatureID) string {
	if in.names == nil {
		return id.Ref()
	}
	return in.names(id)
}

type nextAction struct {
	id     string // stable option id, matching cardAction.id
	key    string // the key to press, as shown in the status bar
	label  string // what pressing it does
	why    string // why gummi recommends it for the current state
	detail string // option detail rendered beside the label
	danger bool   // the option crosses a destructive boundary
	// web is detail as the web face shows it, for a row whose detail
	// names terminal keys ("x resolves one"): the same sentence with the
	// act named instead. Empty means detail reads the same on both faces
	// (webDetail). Set through keyed, never by hand.
	web string
}

// webDetail is the option detail in the words the web face shows.
func (a nextAction) webDetail() string {
	if a.web != "" {
		return a.web
	}
	return a.detail
}

func nextStep(id, key, label, detail string) nextAction {
	return nextAction{id: id, key: key, label: label, why: detail, detail: detail}
}

// nextInput is the in-memory state the suggestions derive from. All
// fields come from what the Update loop already tracks.
type nextInput struct {
	stage domain.Stage
	kind  domain.Kind
	// mainCheckout is a freeform card minted into the main checkout: no
	// branch, no worktree, its turns loose in the checkout the person
	// works in (DESIGN §19). It is what the answer set reads instead of
	// hasWorktree — which is false for such a card by definition.
	mainCheckout bool
	// home is an agent (domain.Feature.Home): a main-checkout card whose
	// checkout is its own home, with no diff a person reads and nothing
	// a spec could continue.
	home bool
	// hasWorktree is whether the card's worktree exists on disk right
	// now — the same question cardactions' own attach row asks, and the
	// only thing that makes attaching a raw agent CLI possible.
	hasWorktree bool

	attn attnKind // "" when the feature has no attention item
	// freeformBusy is the card's session mid-turn.
	freeformBusy bool
	// cardOpen is whether the reader is on the card page itself rather
	// than the board, for the actions that would only re-open the surface
	// already under the cursor.
	cardOpen bool

	// agentWired is whether this board can run an agent at all (a nil
	// engine cannot). It gates the freeform card's model row: a session
	// switch to another agent or model needs a backend to start, and
	// without one the row would only ever refuse what it offered.
	agentWired bool
	// base is the branch this card forks from, resolved once at attach
	// (Shell.baseBranch). Empty only in a test scaffold, where landBase
	// falls back to the default name rather than emitting a sentence with
	// a hole in it.
	base string
	// branch is the card's own git branch, carried for the one row whose
	// whole point is what happens to it: closing keeps this, by name, so
	// a reader about to go push something is not left to derive it. Empty
	// only in a test scaffold, where keptBranch() says "the branch".
	branch string

	// --- what a finished card says about itself -------------------------
	//
	// A done card used to say nothing at all: both the answer set and the
	// narration returned early for it, so the surface that holds every
	// one of these facts showed none of them at the moment a reader came
	// looking for exactly this.

	// ending is how the card left gummi, resolved through the card's own
	// predicate so the block, the board badge and `status` cannot
	// disagree.
	ending domain.Ending
	// endedAt is when the card reached done, read from the transition
	// record rather than from any one ending's stamp — a landing has no
	// stamp of its own, and the transition is the fact all three share.
	endedAt time.Time
	// commit is the squash commit a landing created (LandedSHA). It has
	// been recorded since the first merge and shown nowhere.
	commit string
	// spend is what the card cost.
	spend float64

	// names says another card's name in a sentence (Shell.cardName). Nil
	// in a test scaffold, where name falls back to the card's number.
	names func(domain.FeatureID) string

	// attnText is the attention item's own sentence — for a failure, the
	// cause, which the decision's question names rather than leaving it
	// in the thread alone.
	attnText string
}

// closed reports whether the card has ended: at done by any route. It is the one predicate the three surfaces that used to test
// this inline now share (the answer set, the narration, the decision), so
// none of them can decide a finished card is finished and another decide
// it is not.
func (in nextInput) closed() bool {
	return in.stage == domain.StageDone
}

// keptBranch names the branch a hand-off keeps, falling back to the
// generic noun rather than emitting a sentence with a hole in it — the
// same contract landBase() has for the trunk's name.
func (in nextInput) keptBranch() string {
	if in.branch == "" {
		return "the branch"
	}
	return in.branch
}

// landBase names the branch a landing row merges onto. nextInput carries
// it, so the row is built from the card's own repository rather than from
// a literal that happens to be right most of the time.
func (in nextInput) landBase() string {
	if in.base == "" {
		return worktree.DefaultBaseBranchName
	}
	return in.base
}

// doneAt is when the card reached done, from the transitions table — the
// LAST such edge, because a card can be closed, adopted back and closed
// again, and the ending on screen is the current one.
//
// It is read from history rather than from an ending's own stamp because
// only two of the three endings have one: a hand-off stamps HandedOffAt
// and a drop stamps GoalDroppedAt, while a landing stamps only the
// commit. The transition is the fact all three share. Zero when the
// history does not reach done — a landed card still sitting at verify,
// or a scaffold with no history at all — and every caller prints the
// date only when it is non-zero.
func doneAt(hist []state.TransitionRecord) time.Time {
	var at time.Time
	for _, t := range hist {
		if t.To == domain.StageDone {
			at = t.At
		}
	}
	return at
}

// nextInputFor assembles a feature's nextInput from board and session
// state already held in memory.
func (m *Shell) nextInputFor(r featureRow) nextInput {
	in := nextInput{
		stage:        r.F.Stage,
		kind:         r.F.Kind,
		mainCheckout: r.F.MainCheckout,
		home:         r.F.Home,
		hasWorktree:  r.HasWorktree,
		base:         m.baseBranch(r.F),
		branch:       r.F.BranchName(),
		ending:       r.F.Ending(false),
		commit:       r.F.LandedSHA,
		spend:        r.F.Spend.Credits,
		endedAt:      doneAt(r.History),
		names:        m.cardName,
	}
	if it, ok := m.inbox.get(r.F.ID); ok {
		in.attn, in.attnText = it.Kind, it.Text
	}
	// a session's model switch needs an agent to start, and a board with
	// no engine has none to start (cardactions.go's model row).
	in.agentWired = m.engine != nil
	in.cardOpen = m.cardOpen
	if r.F.IsFreeform() && m.engine != nil {
		if ff := m.engine.Freeform(r.F.ID); ff != nil {
			in.freeformBusy = ff.Snapshot().Busy
		}
	}
	return in
}

// nextActions is the ACTION INVENTORY's ranking feed: the answer set,
// which cardActionsFor promotes above the fold. The decision picker
// renders stageActions itself (decision.go's openDecision).
func nextActions(in nextInput) []nextAction {
	return stageActions(in)
}

// stageActions is the card's ANSWER SET: the answers to "what now", and
// nothing else — close it, stop a turn, answer a question, top up a
// budget. Reading surfaces are tabs on the card page, and card
// housekeeping (the envelope, attach) lives in the action inventory and
// the "/" menu.
//
// It stays a pure function of nextInput — table-tested, free, no agent
// anywhere near it.
func stageActions(in nextInput) []nextAction {
	return stageAnswers(in)
}

// stageAnswers is stageActions' table.
func stageAnswers(in nextInput) []nextAction {
	// A card that has ended answers for its ending.
	if in.closed() {
		return closedActions(in)
	}
	// A retired workflow card is read-only: nothing runs it again, and
	// deleting it is in the inventory.
	if in.kind != domain.KindFreeform {
		return nil
	}

	// failures, budget stops, and questions come before the session's own
	// answers.
	switch in.attn {
	case attnFailure:
		why := "the session errored — your next line starts a fresh turn"
		if in.attnText != "" {
			why = "the session errored (" + in.attnText + ") — your next line starts a fresh turn"
		}
		// the session has already stopped: this is the answer that leaves
		// it so, and takes the card off the inbox
		return []nextAction{nextStep("settle", "", "stop here", why)}
	case attnBudget:
		// the honest answer to an exhausted envelope, offered where the
		// stop is rather than as a pointer at the inbox tab: raise it and
		// carry on. The inbox reaches the same top-up with u.
		return []nextAction{nextStep("topup", "", "top up and go on",
			"raise the budget — the session carries on with your next line")}
	case attnQuestion:
		return []nextAction{answerIt()}
	}

	// A turn in flight owns the screen. Stopping it is a real answer here:
	// nothing else on this board would stop an interactive session, and a
	// reader who can see a turn going the wrong way should not have to pay
	// it out.
	if in.freeformBusy {
		return []nextAction{nextStep("pause", "p", "stop this turn",
			"stop it mid-turn — whatever it has written stays in the worktree, uncommitted")}
	}
	// An idle session's one answer is its ending: the person says when
	// the work is done (DESIGN §29).
	switch {
	case in.home:
		return []nextAction{nextStep("close", "h", "close",
			"close the agent — its home stays where it is, with everything in it")}
	case in.mainCheckout:
		return []nextAction{nextStep("close", "h", "close",
			"close the session — its work stays loose in the main checkout, yours to commit")}
	case !in.hasWorktree:
		// before anything has run there is nothing to close: the
		// composer's placeholder is what says how to start
		return nil
	}
	return []nextAction{nextStep("close", "h", "close",
		"close the session — its worktree is removed and "+in.keptBranch()+" is kept")}
}

// closedActions is the answer set for a card that has ended.
//
// Deleting stays out of it: that verb is in the inventory under D, where
// the destructive ones live.
func closedActions(in nextInput) []nextAction {
	var out []nextAction
	// The follow-up, on every ending. A landed card that breaks ten
	// minutes later is the most ordinary thing that happens after done,
	// and the answer — a fresh bug card — was reachable only by pressing
	// n and retyping context this card is already holding.
	if in.kind != domain.KindGoal {
		carries := "spec, branch and thread"
		if in.kind == domain.KindFreeform {
			// a session has no spec to carry
			carries = "branch and thread"
		}
		out = append(out, nextStep("newbug", "", "start a follow-up session",
			"a fresh session carrying this card's "+carries))
	}
	return out
}

// answerIt is the row a pending ask_user gets in the workflow answer set.
//
// It is only ever reached from the two arms that have an ask without a
// live Ask object to render (a running session blocked on one, and the
// attnQuestion inbox item). Once the session hands over the Ask itself,
// decision.go renders the question's own options instead and this list
// is not consulted at all — which is the settled answer to "does a
// pending ask keep the full answer set": it replaces it.
func answerIt() nextAction {
	return nextStep("run", "enter", "answer it", "the agent asked a question and is blocked on your reply")
}

// repeatsLastPark reports whether the card's newest park already says
// detail, with no run, crossing or answer since. Each retry of a stage
// that fails the same way used to append another identical "parked — …"
// row, so the thread filled with copies of one stop.
func (m *Shell) repeatsLastPark(id domain.FeatureID, detail string) bool {
	if m.store == nil {
		return false
	}
	evs, err := m.store.Events(context.Background(), id)
	if err != nil {
		return false
	}
	for i := len(evs) - 1; i >= 0; i-- {
		switch evs[i].Kind {
		case state.EventStageEnter, state.EventGate, state.EventAsk:
			return false
		case state.EventPark:
			var p state.ParkPayload
			if json.Unmarshal([]byte(evs[i].Payload), &p) != nil {
				return false
			}
			return p.Detail == detail
		}
	}
	return false
}
