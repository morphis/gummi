package threadfold

// The thread's own sentences: what a logged event says, in the words
// every face shows it in. Each helper returns plain text — the TUI adds
// its marks and styles around it, the web face its markup — so the two
// cannot drift apart on what an ask or a park reads as.

import (
	"regexp"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/state"
)

// Sanitize strips terminal escape sequences and control characters from
// untrusted text (model output, provider error strings) before it is
// shown. Neither lipgloss nor ultraviolet neutralizes embedded escapes,
// so raw model bytes could otherwise smuggle OSC 52 (clipboard write),
// title-spoofing, or cursor/screen sequences to the terminal — and a
// browser has no use for them either. Only newline and tab survive;
// gummi's own styling is applied after this, so nothing legitimate is
// lost.
// StatusWatching marks a tool call that is a backend's own persistent
// background watch (WatchTool) while it is still outstanding: neither
// TUI nor web ever sees an EventToolResult for one (no backend reports
// it), so without this it would read exactly like any other call nobody
// ever heard back from — the neutral "outcome unknown" dot — instead of
// what it is, still active and the reason a session that looks idle may
// still interject on its own.
const StatusWatching = "watching"

// WatchTool is agent.WatchTool, re-exported for the faces that read it
// from the fold.
func WatchTool(tool string) bool { return agent.WatchTool(tool) }

func Sanitize(s string) string {
	s = ansi.Strip(s) // remove recognized escape sequences (CSI/OSC/…)
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if r < 0x20 || (r >= 0x7f && r < 0xa0) {
			return -1 // drop remaining C0/C1 control runes
		}
		return r
	}, s)
}

// AuthorLabel names a logged turn's author the way the live pane labels
// the same turn: the user by name, gummi's own kickoffs as gummi, and the
// agent by whichever role was speaking.
func AuthorLabel(author, role string) string {
	switch author {
	case string(engine.AuthorUser):
		return "you"
	case string(engine.AuthorSystem):
		return "gummi"
	case string(engine.AuthorThinking):
		return "thinking"
	default:
		if role != "" {
			return role
		}
		if author == "" {
			return "agent"
		}
		return author
	}
}

// AskAnswerer is who an answered ask names as its answerer on the
// thread: "autopilot" for an answer the session took itself, "you"
// otherwise. Either field naming the autopilot says so: By where the row
// has it, the older Actor where it does not.
func AskAnswerer(p state.AskPayload) string {
	if p.Actor == state.ActorAutopilot || p.By == state.ActorAutopilot {
		return "autopilot"
	}
	if name := state.PersonName(AskedBy(p)); name != "" {
		return name
	}
	return "you"
}

// AskLine is an answered ask's receipt: who answered, the question, and
// the answer — "you answered “Persist where?” — per-device".
func AskLine(p state.AskPayload) string {
	line := AskAnswerer(p) + " answered"
	if p.Question != "" {
		line += " “" + Sanitize(p.Question) + "”"
	}
	if p.Answer != "" {
		line += " — " + Sanitize(p.Answer)
	}
	return line
}

// ParkLine is a park's receipt: "parked — " and the sentence the person
// was shown when the session stopped.
//
// Detail is kept verbatim (ParkPayload's own doc comment,
// state/sessionevents.go) precisely so history explains itself without the
// reader reconstructing it from the reason code, so it wins whenever a
// row has one. Only an old row, written before ParkPayload carried
// Detail at all, falls back to a sentence derived from Reason — the same
// three-way split QuitStopped already treats ParkReasonQuit as
// load-bearing and everything else as "a human should look at this,"
// here spelled out as prose instead of a boolean.
func ParkLine(p state.ParkPayload) string {
	sentence := p.Detail
	if sentence == "" {
		switch p.Reason {
		case state.ParkReasonQuit:
			sentence = "the workspace quit"
		case state.ParkReasonGaveUp:
			sentence = "it gave up"
		default: // ParkReasonNeedsYou, and any reason not yet named
			sentence = "it needs you"
		}
	}
	return "parked — " + Sanitize(sentence)
}

// PauseLine is the receipt for a run a person stopped by hand: "you
// parked it", "Simon parked it" — who pressed "stop here" or park, from
// whichever face or device.
func PauseLine(p state.PausePayload) string {
	return Sanitize(PersonWord(p.By)) + " parked it"
}

// PersonWord is ActorWord for a record a person made: a missing actor is
// the terminal's own "you", as on every row written before names were.
func PersonWord(actor string) string {
	if w := ActorWord(actor); w != "" {
		return w
	}
	return "you"
}

// ActorWord is how any recorded actor is named to a reader: a person by
// their name, the terminal's bare "user" as "you", and a loop ("goal",
// "autopilot", "lead") by its own word. No actor is no word.
func ActorWord(actor string) string {
	if name := state.PersonName(actor); name != "" {
		return name
	}
	if actor == state.ActorUser {
		return "you"
	}
	return actor
}

// TurnBy names who sent a user turn in a thread: a person by name, "" for
// the terminal's own (drawn as "you"), and "gummi" for a turn gummi sent
// for a session's objective (DESIGN §19.11) — never drawn as the person's.
func TurnBy(by string) string {
	switch by {
	case state.ActorObjective:
		return "gummi"
	case state.ActorCrew:
		return "crew"
	case state.ActorWorkflow:
		return "workflow"
	case state.ActorReview:
		return "review"
	}
	if _, ok := RelayFrom(by); ok {
		return by
	}
	return state.PersonName(by)
}

// relayActorPrefix is the actor of the turn that wakes an agent with what
// happened to a session it started (DESIGN §29): the prefix and that
// session's id.
const relayActorPrefix = "session:"

// RelayFrom is the session such a turn is about; false for any other actor.
func RelayFrom(by string) (string, bool) {
	id, ok := strings.CutPrefix(by, relayActorPrefix)
	return id, ok && id != ""
}

// relayRE takes apart the engine's wake: "Session <id> (<name>) <what>".
var relayRE = regexp.MustCompile(`^Session \S+ \((“[^”]*”|[^()]*)\) (.*)`)

// RelayLine is such a turn as a thread says it, in one line. The turn's
// text is written to the agent, options and instructions included; a
// reader needs only which session and what happened. Text of another shape
// is cut to its first line.
func RelayLine(text string) string {
	first, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	m := relayRE.FindStringSubmatch(first)
	if m == nil {
		return first
	}
	what := strings.TrimSuffix(m[2], "; its last reply:")
	if q, ok := strings.CutPrefix(what, "is asking: "); ok {
		what = "asks: " + q
	}
	return strings.Trim(m[1], "“”") + " " + what
}
