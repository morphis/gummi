package threadfold

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/state"
)

// ItemType is what one thread item is, and so how a page draws it.
type ItemType string

const (
	// ItemMessage is a turn the agent or gummi itself wrote.
	ItemMessage ItemType = "message"
	// ItemYou is a turn a person typed.
	ItemYou ItemType = "you"
	// ItemTools is a run of consecutive tool calls, grouped.
	ItemTools ItemType = "tools"
	// ItemNote is one plain line of an old session's history: an ask
	// answered, a park, a pause.
	ItemNote ItemType = "note"
)

// How a person's turn reached the session, where the log can say.
const (
	// ViaSteered is a line a person typed into the session while it ran.
	ViaSteered = "steered"
	// ViaAnswer is a line that answered an ask — the echo of the ask's
	// own answer in the session transcript.
	ViaAnswer = "answer"
	// ViaConsult is a turn of the session's consult conversation: a question
	// a person asked it (ItemYou) or its answer (ItemMessage). It is read
	// only; it never steered the session.
	ViaConsult = "consult"
)

// historyAuthor is who an old session's agent turns are headed with: the
// role that spoke is not drawn any more.
const historyAuthor = "agent"

// Item is one thing a thread draws.
//
// Seq is the seq of the newest event the item folds, so a client pages
// with ?after=<seq> (Since). A tool group can grow after it was first
// delivered, and when it does its Seq moves forward with it, so the next
// page carries it again. Key is the item's stable identity across those
// deliveries: a client upserts by Key rather than appending.
type Item struct {
	Seq int64     `json:"seq"`
	Key string    `json:"key"`
	T   ItemType  `json:"t"`
	At  time.Time `json:"time"`

	// ItemMessage / ItemYou: the author as the thread labels it
	// (AuthorLabel) and the turn's markdown, sanitized. ItemNote carries
	// its sentence in Text too.
	Author string `json:"author,omitempty"`
	Text   string `json:"text,omitempty"`
	Via    string `json:"via,omitempty"`
	// By names the person who typed an ItemYou, when the line carried a
	// name (a web viewer); empty for the terminal's own "you".
	By string `json:"by,omitempty"`
	// Attachments are the images an ItemYou turn carried, in order.
	Attachments []engine.AttachmentRef `json:"attachments,omitempty"`

	Tools []ToolCall `json:"tools,omitempty"`
}

// ToolCall is one call in an ItemTools group.
type ToolCall struct {
	Tool   string `json:"tool"`
	Label  string `json:"label"`
	Detail string `json:"detail,omitempty"`
	// Status is state.StatusOK, state.StatusFail, StatusWatching (a
	// backend's own background watch, still outstanding — WatchTool), or
	// "" while an ordinary call has no reported outcome.
	Status string `json:"status,omitempty"`
	MS     int64  `json:"ms,omitempty"`
	// Output is kept for a failed call only: the tail a person needs to
	// see why. A successful call's output is not the thread's to show.
	Output string `json:"output,omitempty"`
	// Parent is the call id of the subagent spawn that made this call
	// (state.ToolPayload.Parent); empty for the agent's own calls.
	Parent string `json:"parent,omitempty"`
}

// Items folds a session's event log into the items a page draws, oldest
// first: every consult turn where it was asked, and — from a retired
// session's first stage on — its messages, tool calls, and one note per
// ask answered, park or pause. Every other kind an old log holds (its
// stage boundaries, gate crossings, rebases, publishes, mode changes, the
// decisions it raised) is not drawn: the stage machinery is gone, and an
// answered ask already says what its decision was. A session's own events
// (its asks, its parks) come before any stage, so its log folds to its
// consult turns alone; its conversation is the live one. events may hold
// tool_result rows; they are merged onto their calls first
// (state.FoldToolResults).
func Items(events []state.SessionEvent) []Item {
	events = state.FoldToolResults(events)
	answers := askAnswers(events)

	var out []Item
	group := -1 // index into out of the tool group still growing
	emit := func(it Item) {
		out = append(out, it)
		group = -1
	}
	note := func(ev state.SessionEvent, text string) {
		emit(Item{Seq: ev.Seq, Key: "ev:" + seqKey(ev.Seq), T: ItemNote, At: ev.At, Text: text})
	}

	history := false
	for _, ev := range events {
		switch ev.Kind {
		case state.EventConsult:
			// a consult turn goes where it was asked, whatever the
			// session was doing
			emit(consultItem(ev))
			continue
		case state.EventStageEnter:
			history = true
			continue
		}
		if !history {
			continue
		}
		switch ev.Kind {
		case state.EventTool:
			var p state.ToolPayload
			_ = json.Unmarshal([]byte(ev.Payload), &p)
			call := toolCall(p, ev)
			if group >= 0 {
				out[group].Tools = append(out[group].Tools, call)
				out[group].Seq = max(out[group].Seq, ev.Seq)
				continue
			}
			emit(Item{Seq: ev.Seq, Key: "tools:" + seqKey(ev.Seq), T: ItemTools, At: ev.At, Tools: []ToolCall{call}})
			group = len(out) - 1
		case state.EventMessage:
			var p MessagePayload
			_ = json.Unmarshal([]byte(ev.Payload), &p)
			it := Item{
				Seq: ev.Seq, Key: "ev:" + seqKey(ev.Seq), At: ev.At,
				Author: AuthorLabel(p.Author, historyAuthor), Text: Sanitize(p.Content),
			}
			if p.Author == string(engine.AuthorUser) {
				it.T, it.Via, it.By = ItemYou, ViaSteered, TurnBy(p.By)
				it.Attachments = attachmentRefs(p.Images)
				if answers[p.Content] {
					it.Via = ViaAnswer
				}
			} else {
				it.T = ItemMessage
			}
			emit(it)
		case state.EventAsk:
			var p state.AskPayload
			_ = json.Unmarshal([]byte(ev.Payload), &p)
			note(ev, AskLine(p))
		case state.EventPark:
			var p state.ParkPayload
			_ = json.Unmarshal([]byte(ev.Payload), &p)
			note(ev, ParkLine(p))
		case state.EventPause:
			var p state.PausePayload
			_ = json.Unmarshal([]byte(ev.Payload), &p)
			note(ev, PauseLine(p))
		}
	}
	return out
}

// attachmentRefs converts a message payload's stored attachment refs to
// the fold's own shape.
func attachmentRefs(refs []state.AttachmentRef) []engine.AttachmentRef {
	if len(refs) == 0 {
		return nil
	}
	out := make([]engine.AttachmentRef, len(refs))
	for i, r := range refs {
		out[i] = engine.AttachmentRef{ID: r.ID, Name: r.Name, MediaType: r.MediaType, Size: r.Size}
	}
	return out
}

// consultItem is one consult turn: the person's question, or the consult
// agent's answer.
func consultItem(ev state.SessionEvent) Item {
	var p MessagePayload
	_ = json.Unmarshal([]byte(ev.Payload), &p)
	it := Item{
		Seq: ev.Seq, Key: "ev:" + seqKey(ev.Seq), At: ev.At,
		Text: Sanitize(p.Content), Via: ViaConsult,
	}
	if p.Author == string(engine.AuthorUser) {
		it.T, it.Author, it.By = ItemYou, AuthorLabel(p.Author, ""), state.PersonName(p.By)
		it.Attachments = attachmentRefs(p.Images)
		return it
	}
	it.T, it.Author = ItemMessage, string(agent.RoleConsult)
	return it
}

// askAnswers is the answers people gave to the log's asks. The session
// records such an answer as a turn of the person's own, so a turn whose
// text is one of them is that answer, not a steer.
func askAnswers(events []state.SessionEvent) map[string]bool {
	out := map[string]bool{}
	for _, ev := range events {
		if ev.Kind != state.EventAsk {
			continue
		}
		var p state.AskPayload
		if json.Unmarshal([]byte(ev.Payload), &p) != nil || p.Answer == "" || AskedBy(p) == state.ActorAutopilot {
			continue
		}
		out[p.Answer] = true
	}
	return out
}

// toolCall is one tool row as a ToolCall. A row written before Tool and
// Detail existed carries only its rendered Label ("Bash  make test"), and
// is taken apart at the double space the label was joined with.
func toolCall(p state.ToolPayload, ev state.SessionEvent) ToolCall {
	label := Sanitize(p.Label)
	tool, detail := Sanitize(p.Tool), Sanitize(p.Detail)
	if tool == "" {
		t, d, _ := strings.Cut(label, "  ")
		tool = strings.TrimSpace(t)
		if detail == "" {
			detail = strings.TrimSpace(d)
		}
	}
	c := ToolCall{Tool: tool, Label: label, Detail: detail, Status: ev.Status, MS: p.MS, Parent: p.Parent}
	if ev.Status == state.StatusFail {
		c.Output = Sanitize(ev.Output)
	} else if ev.Status == "" && WatchTool(tool) {
		c.Status = StatusWatching
	}
	return c
}

func seqKey(seq int64) string { return strconv.FormatInt(seq, 10) }
