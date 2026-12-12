package webapi

import (
	"encoding/json"
	"time"
)

// Thread is GET /api/sessions/{id}/thread?after=<seq>: the session's folded
// conversation, oldest first. With after set, only items whose Seq is newer
// come back. An item can grow after it was delivered — a tool group gains
// calls — and its Seq moves forward when it does, so the page upserts by
// Key and never appends blindly.
//
// Only the history of a retired workflow session left in an old database
// folds to items: a session's own conversation is its Live block.
type Thread struct {
	Items []Item `json:"items"`
	// Live is the session's running session, when one is.
	Live *Live `json:"live,omitempty"`
	// LastSeq is the newest item's Seq: the page's next after=.
	LastSeq int64 `json:"lastSeq"`
}

// ItemType is what one thread item draws as.
type ItemType string

// The thread's item types.
const (
	// ItemMessage is the agent's message.
	ItemMessage ItemType = "message"
	// ItemYou is a person's line: a steer or a note.
	ItemYou ItemType = "you"
	// ItemTools is a run of tool calls folded into one block.
	ItemTools ItemType = "tools"
	// ItemActivity is everything the agent did between two messages — its
	// tool calls and thoughts, in order — folded into one row; Items holds
	// the run.
	ItemActivity ItemType = "activity"
	// ItemNote is one plain line of an old row's history: an ask
	// answered, a park, a pause.
	ItemNote ItemType = "note"
)

// Item is one entry in a session's thread.
type Item struct {
	// Key identifies the item for its whole life; Seq is the event log's
	// sequence number of its newest event, and moves when the item grows.
	Key  string    `json:"key"`
	Seq  int64     `json:"seq"`
	T    ItemType  `json:"t"`
	Time time.Time `json:"time"`
	// Author labels a message or you item the way the TUI's thread does:
	// "you", "gummi" or "agent".
	Author string `json:"author,omitempty"`
	// Text is markdown. The page renders it with its own small, safe
	// renderer; the server never sends HTML.
	Text string `json:"text,omitempty"`
	// By names the person behind a you item.
	By string `json:"by,omitempty"`
	// Attachments are the images a you item's turn carried, in order; the
	// page renders them as thumbnails linking to GET /api/attachments/{id}.
	Attachments []AttachmentRef `json:"attachments,omitempty"`
	// Via says how a person's line reached the agent: "steered" or "answer".
	Via   string     `json:"via,omitempty"`
	Tools []ToolCall `json:"tools,omitempty"`
	// Items is an activity item's run, oldest first: tools items and
	// thinking messages.
	Items []Item `json:"items,omitempty"`
}

// ToolCall is one tool call in a tools item.
type ToolCall struct {
	Tool   string `json:"tool"`
	Label  string `json:"label"`
	Detail string `json:"detail,omitempty"`
	// Status is "ok" or "fail" once the call reported an outcome;
	// "running" for the call a live session has in flight; "watching" for
	// a backend's own persistent background watch (Claude Code's Monitor
	// tool) still outstanding, which never reports one while it runs and
	// may outlive the turn that started it; "" for a logged call that
	// never reported one.
	Status string `json:"status"`
	Ms     int64  `json:"ms,omitempty"`
	// Output is the tail of what the call returned: on a settled thread
	// item, a failed call's only (the part that says why); on a live
	// turn, any settled call's, so the page can show it when the call is
	// opened.
	Output string `json:"output,omitempty"`
	// Parent is the call id of the subagent spawn that made this call;
	// empty for the agent's own calls. The page draws a subagent's calls
	// apart from the agent's.
	Parent string `json:"parent,omitempty"`
	// Skill names the skill this call invoked or read (Skill, skill_read,
	// or a SKILL.md file read); empty for ordinary tool calls.
	Skill string `json:"skill,omitempty"`
	// Input is a bounded copy of the tool call's structured JSON arguments.
	Input json.RawMessage `json:"input,omitempty"`
	// Diff is an edit / write / patch call's change as compact unified
	// diffs, one per file, built from Input; empty for any other call.
	Diff []DiffFile `json:"diff,omitempty"`
}

// DiffFile is one file's change in a tool call's Diff.
type DiffFile struct {
	Path  string     `json:"path"`
	Lines []DiffLine `json:"lines"`
}

// DiffLine is one line of a DiffFile. Kind is "add", "del", "ctx" or
// "hunk" (a gap between changed regions).
type DiffLine struct {
	Kind string `json:"kind"`
	Text string `json:"text"`
}

// TodoList is the agent's latest todo / plan list, shown as a panel above
// the composer. It is set only while there is something to show: the list
// is not all done, or the session is busy.
type TodoList struct {
	Items []TodoItem `json:"items"`
	Done  int        `json:"done"`
	Total int        `json:"total"`
}

// TodoItem is one entry of a TodoList. Status is "pending", "active" or
// "done"; Active is the present-tense phrasing some backends send.
type TodoItem struct {
	Text   string `json:"text"`
	Active string `json:"active,omitempty"`
	Status string `json:"status"`
}

// Live is GET /api/sessions/{id}/live: what is happening on the session right
// now that its log does not hold yet — the TUI thread's live block.
// Freeform is the session's conversation, which is never in its log.
type Live struct {
	// Busy is set while a line is on its way; a freeform session's busy-ness
	// is Freeform's.
	Busy bool `json:"busy"`
	// Verb is the busy word ("asking").
	Verb     string        `json:"verb,omitempty"`
	Freeform *Conversation `json:"freeform,omitempty"`
}

// LiveTurns bounds how much of a live transcript one response carries,
// and LiveText how much of any one turn: a runaway session must not make
// every open page download its whole history on every delta.
const (
	LiveTurns = 200
	LiveText  = 32 << 10
)

// Earlier is GET /api/sessions/{id}/live/earlier?conv=freeform&before=N:
// the turns of a live conversation that its block left out, at most
// LiveTurns of them ending just before turn N. From is the first one's
// position in the conversation, so a page asks for the ones before it
// next; Omitted is the block's own count as of this answer, so a page can
// tell a conversation that was cut back (a rewind, a clear) from one
// that only grew.
type Earlier struct {
	From    int    `json:"from"`
	Turns   []Turn `json:"turns"`
	Omitted int    `json:"omitted"`
}

// Turn is one entry of a live transcript.
type Turn struct {
	// Author is "you", "gummi", "tool", "thinking" (the agent's reasoning,
	// in Text) or the role that spoke.
	Author string `json:"author"`
	// By names the person behind a "you" turn, when it carried a name.
	By   string `json:"by,omitempty"`
	Text string `json:"text,omitempty"`
	// Time is when the turn was written, when the session recorded it.
	Time time.Time `json:"time,omitzero"`
	// Tool is set on a tool call's turn.
	Tool *ToolCall `json:"tool,omitempty"`
	// Attachments are the images a "you" turn carried, in order, as on an
	// Item.
	Attachments []AttachmentRef `json:"attachments,omitempty"`
}

// Conversation is a freeform session's working session.
type Conversation struct {
	// LastTurn is what the last finished turn cost in credits.
	LastTurn float64 `json:"lastTurn,omitempty"`
	Busy     bool    `json:"busy"`
	// Role is who speaks for the agent side, as the thread's finished
	// turns name it ("implementer" on a freeform session), so the turn being
	// written is headed the same way as the ones already written.
	Role string `json:"role,omitempty"`
	// Verb is the busy word the TUI shows under it.
	Verb      string `json:"verb,omitempty"`
	Streaming string `json:"streaming,omitempty"`
	// Turns is the conversation's settled transcript, oldest first, at
	// most the newest LiveTurns of it; Omitted counts the turns before
	// them, which GET /api/sessions/{id}/live/earlier serves on request.
	Turns   []Turn `json:"turns,omitempty"`
	Omitted int    `json:"omitted,omitempty"`
	// Sending is a line on its way that the session does not hold yet.
	Sending string `json:"sending,omitempty"`
	Err     string `json:"err,omitempty"`
	// Tool is the call in flight.
	Tool *ToolCall `json:"tool,omitempty"`
	// Todos is the agent's latest todo / plan list, when worth showing.
	Todos *TodoList `json:"todos,omitempty"`
	// Spent is the session's credits so far; Model what it runs on;
	// Context how full its window is, when the backend reports it.
	Spent   float64       `json:"spent,omitempty"`
	Model   string        `json:"model,omitempty"`
	Context *AgentContext `json:"context,omitempty"`
	// Queued is what the person said while the agent was mid-turn, oldest
	// first, waiting to go to it together as the next turn. Each can be
	// taken back by its index (POST /api/sessions/{id}/queue/{n}/take).
	Queued []string `json:"queued,omitempty"`
	// Watches is the session's running gummi watches ("w1 · command"),
	// each of which reports back to the agent as a turn of its own.
	Watches []string `json:"watches,omitempty"`
	// Objective is a freeform session's objective (DESIGN §19.11), absent
	// when it has none: the strip above the composer draws it.
	Objective *Objective `json:"objective,omitempty"`
}

// Objective is what a session keeps going toward, and where it stands.
type Objective struct {
	Text  string `json:"text"`
	Check string `json:"check,omitempty"`
	// State is active, paused, met, stuck, exhausted, capped or failed.
	State string `json:"state"`
	// Turns is how many turns gummi has sent for it, of Cap.
	Turns int `json:"turns"`
	Cap   int `json:"cap"`
	// Note is the auditor's (or the check's) last word on it.
	Note string `json:"note,omitempty"`
	// Auditing is true while the turn that just ended is being judged.
	Auditing bool `json:"auditing,omitempty"`
}

// RewindRequest is POST /api/sessions/{id}/rewind's body: how many of the
// person's own messages back to go, 1 being the last.
type RewindRequest struct {
	Back int `json:"back"`
}

// Rewound is POST /api/sessions/{id}/rewind's answer: the message the
// conversation was taken back to before, for the composer to offer for
// editing. The workspace is never rewound.
type Rewound struct {
	Text string `json:"text"`
}

// Unqueued is POST /api/sessions/{id}/queue/{n}/take's answer: the line
// taken back before it was sent, for the composer to offer for editing.
type Unqueued struct {
	Text string `json:"text"`
}
