package webapi

// Session is GET /api/sessions/{id}: the session page's head, its pinned decision
// and what else can be done to it.
type Session struct {
	Row
	// OneLiner is the session's short summary.
	OneLiner string `json:"oneLiner,omitempty"`
	// Decision is the one open decision the page pins, ranked the way the
	// TUI ranks it; nil when nothing is waiting on a person.
	Decision *Decision `json:"decision,omitempty"`
	// DecisionsMore counts the other open decisions behind it.
	DecisionsMore int `json:"decisionsMore"`
	// Actions is the session's menu: every non-decision action the TUI offers
	// on it right now.
	Actions []Action `json:"actions"`
	// Composer says what a line typed into the session's composer would do.
	Composer Composer `json:"composer"`
	// Model is the agent and model a session (a freeform session) runs on,
	// resolved the way its next turn will resolve them; nil on a session in
	// the workflow, whose stages take theirs from its profile.
	Model *SessionModel `json:"model,omitempty"`
	// Files is where the page may open the session's worktree files from;
	// nil while the session has no worktree on this machine.
	Files *Files `json:"files,omitempty"`
	// Terminal says the page may open a shell in the session's worktree: the
	// server was started with --terminal and the session has one, or is an
	// open session, whose tree opening the shell makes.
	Terminal bool `json:"terminal,omitempty"`
}

// Files maps a session's worktree onto the server: a file at Dir/<path> is
// served at URL<path>. An agent names the files it writes by their
// absolute path, and the page links a path under Dir to the copy at URL.
// URL carries its own key rather than relying on the device cookie: the
// file is served sandboxed, as a page of no origin, and the cookie does
// not reach the stylesheets and scripts it loads beside it.
type Files struct {
	Dir string `json:"dir"`
	URL string `json:"url"`
}

// DecisionKind classifies an open decision.
type DecisionKind string

// The decision kinds. They match the durable decision_open record's kinds,
// plus confirm for a TUI confirmation a web intent has to put to a person.
const (
	DecisionGate     DecisionKind = "gate"
	DecisionAsk      DecisionKind = "ask"
	DecisionVerify   DecisionKind = "verify"
	DecisionConflict DecisionKind = "conflict"
	DecisionBudget   DecisionKind = "budget"
	DecisionIdle     DecisionKind = "idle"
	DecisionConfirm  DecisionKind = "confirm"
	// DecisionFailure is a stage that failed (the session errored, or the
	// backend could not serve it); DecisionClosed a session that has ended,
	// with the answers that remain (a follow-up bug, adopting it back).
	// Neither is a durable record; both are what the TUI's session page pins.
	DecisionFailure DecisionKind = "failure"
	DecisionClosed  DecisionKind = "closed"
)

// Anchor names the tab a decision is about, which the page shows beside it.
type Anchor string

// The anchors.
const (
	AnchorThread Anchor = "thread"
)

// Decision is an open decision with its answers. Options are regenerated
// on every read and never stored (DESIGN §10 decision 18).
type Decision struct {
	// Ref identifies the decision: an ask's decision id, or a workflow
	// decision's record id. An answer names it back.
	Ref      string       `json:"ref"`
	Kind     DecisionKind `json:"kind"`
	Question string       `json:"question"`
	// Word is the decision's one-word name as the page heads it ("design
	// gate", "verify passed", "working"): said by the server, which knows
	// the outcome behind a kind, so the page never derives it.
	Word string `json:"word,omitempty"`
	// Tone tints it: "ok", "warn", "err" or "info"; empty takes the
	// stage's own hue (a clean gate).
	Tone   string `json:"tone,omitempty"`
	Anchor Anchor `json:"anchor"`
	// Against is the revision the decision was raised on (§20.1). An
	// answer sends Against.Token back and is refused with 409 if the session
	// has moved since.
	Against Against  `json:"against"`
	Options []Option `json:"options"`
	// Multi marks a question that takes several of its options at once:
	// the answer names them comma-separated ("0,2").
	Multi bool `json:"multi,omitempty"`
}

// Against is a decision's revision: an opaque token for the server, and a
// label for a person ("spec a1b2c3d", "verify run 3 on 9f8e7d6").
type Against struct {
	Token string `json:"token"`
	Label string `json:"label"`
}

// Option is one answer to a decision.
type Option struct {
	// ID is what an answer names; it is stable only within one read. A
	// workflow answer's id is its action ("advance", "bounce"); an ask's
	// option is its index ("0", "1"; several comma-separated for a
	// multi-pick question) and its chat row "chat"; the confirm chip's are
	// "go" and "keep".
	ID     string `json:"id"`
	Label  string `json:"label"`
	Detail string `json:"detail,omitempty"`
	// Words marks an option that takes a note ("send back with …").
	Words bool `json:"words"`
	// Methods lists the landing methods the option offers ("squash",
	// "merge"), present only on a landing that may keep the branch's
	// commits as a merge commit. The answer names one as AnswerRequest.Method.
	Methods []string `json:"methods,omitempty"`
	// PushTo names the remote a landing's base is pushed to afterwards,
	// where the session's repository closes sessions by push.
	PushTo string `json:"pushTo,omitempty"`
	// Relabel is the label to show once words have been typed, when the
	// option reads differently with a note than without.
	Relabel string `json:"relabel,omitempty"`
	// Chat marks the "chat about this" answer to an ask: it opens a
	// conversation instead of answering.
	Chat bool `json:"chat,omitempty"`
	// Danger marks an answer that discards or cannot be undone.
	Danger bool `json:"danger,omitempty"`
}

// ActionNeeds is the input an action asks for before it runs.
type ActionNeeds string

// The inputs an action can need. The page collects the value and sends it
// in ActionRequest; nothing is asked for in a follow-up dialog.
const (
	ActionNeedsMessage ActionNeeds = "message"
	ActionNeedsNumber  ActionNeeds = "number"
	// ActionNeedsConfirm: the action asks a yes before it acts. The page
	// collects nothing first: it sends the action bare, shows the question
	// the "confirm" question answers with, and sends its token back
	// (AnswerRequest.Confirm).
	ActionNeedsConfirm ActionNeeds = "confirm"
	// ActionNeedsText: one line of text (ActionRequest.Message), such as a
	// pull request's URL or number; empty is an answer too when Detail
	// says so.
	ActionNeedsText ActionNeeds = "text"
	// ActionNeedsModel: a session's agent and model (ActionRequest.Backend
	// and ActionRequest.Model), picked from Form.Sessions or typed.
	ActionNeedsModel ActionNeeds = "model"
	// ActionNeedsSchedule: a heartbeat for this session. The page opens its
	// schedule form aimed at the session and writes through /api/schedules;
	// the action itself takes no request.
	ActionNeedsSchedule ActionNeeds = "schedule"
)

// Action is one entry in a session's menu.
type Action struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	// Key is the TUI's key for it, shown as a hint.
	Key    string `json:"key,omitempty"`
	Danger bool   `json:"danger,omitempty"`
	// Needs names the input the page must collect first; empty runs at once.
	Needs  ActionNeeds `json:"needs,omitempty"`
	Detail string      `json:"detail,omitempty"`
	// Methods lists the landing methods the action offers ("squash",
	// "merge"), present only on a landing that may keep the branch's
	// commits as a merge commit. The request names one as ActionRequest.Method.
	Methods []string `json:"methods,omitempty"`
	// PushTo names the remote a landing's base is pushed to afterwards,
	// where the session's repository closes sessions by push.
	PushTo string `json:"pushTo,omitempty"`
	// Default is the input's suggested value: the landing message the
	// verify gate drafted, the current envelope, the current dependencies
	// (comma-separated ids).
	Default string `json:"default,omitempty"`
	// Choices are the values a profile or repository picker offers.
	Choices []Choice `json:"choices,omitempty"`
}

// Route is where a composer line goes.
type Route string

// The composer routes, in the TUI's own terms.
const (
	RouteSteer    Route = "steer"
	RouteConsult  Route = "consult"
	RouteFreeform Route = "freeform"
	RouteAnswer   Route = "answer"
	RouteVerb     Route = "verb"
	RouteBlocked  Route = "blocked"
	// RouteMenu: the line names an action the session has but is not one of
	// its answers right now ("/rebase" at a gate). The TUI opens its menu
	// filtered by the word; the page opens the session's actions.
	RouteMenu Route = "menu"
)

// Composer is the session's composer state, and the answer to POST
// /api/sessions/{id}/composer (a SendRequest's Text): what sending that line
// would do, asked as a person types. That route changes nothing.
type Composer struct {
	// Says is the line under the composer that tells a person what sending
	// will do ("steers the implementer mid-turn").
	Says  string `json:"says"`
	Route Route  `json:"route"`
	// Images is whether the session's current agent (its backend and,
	// where knowable, its model) can take images with a turn. The page
	// offers the composer's attach control only when this is true.
	Images bool `json:"images,omitempty"`
	// Completions are the commands a partly typed "/word" could become —
	// a freeform session's repository command files, then the session's own
	// vocabulary (the actions its menu offers, named the way the TUI's "/"
	// menu names them) — best first; the page offers them above the
	// composer, and picking one puts "/name " in the field. A line ending
	// in "@word" is offered the worktree's files the word could name
	// instead, and picking one replaces just that word with "@path ".
	Completions []Completion `json:"completions,omitempty"`
}

// Completion is one command (or, for an "@word", one file) a composer line
// could be completed to.
type Completion struct {
	// Text is what picking it puts in the field: "/name ", or "@path " in
	// place of the "@word" the line ends with.
	Text   string `json:"text"`
	Detail string `json:"detail,omitempty"`
	// Group is what kind of command it is, for the picker's headings:
	// "session" (the session's own, offered on every agent), "project" (a
	// command file in the repository), "agent" (a command or skill the
	// session's agent answers itself, sent to it as typed), "session" (the
	// session's own actions) or "file".
	Group string `json:"group,omitempty"`
}

// AttachmentRef is a stored image, as a request names it (an id the page
// already uploaded) or a response describes it back: GET/POST
// /api/attachments.
type AttachmentRef struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	MediaType string `json:"mediaType"`
	Size      int64  `json:"size"`
}

// AnswerRequest is POST /api/sessions/{id}/answer.
type AnswerRequest struct {
	Ref    string `json:"ref"`
	Option string `json:"option"`
	Words  string `json:"words,omitempty"`
	// Method is the landing method, "squash" or "merge", when the answer
	// lands the branch and the option offers a choice (Option.Methods).
	// Empty is squash.
	Method string `json:"method,omitempty"`
	// KeepBranch asks that an answer which closes the session (a landing, a
	// hand-off) leave its worktree and branch standing. Unset, a closed
	// session's worktree and branch go with it, unless the branch is the only
	// copy of its work.
	KeepBranch bool `json:"keepBranch,omitempty"`
	// Against is the Decision.Against.Token the answer was given against.
	Against string `json:"against"`
	// Confirm answers the confirmations the answer's flow raises on the
	// way (the TUI's y). It holds the token of each confirmation the
	// person was shown and said yes to, space-separated, exactly as a
	// "confirm" question handed it out (Error.Confirm). A token is bound to the
	// question it was issued with — the dialog, the session and the
	// question's whole text — and answers that one question once: a
	// question that reads differently now (a goal that has grown a session, a
	// check list that changed) is asked again, and a second question in
	// the same flow gets a token of its own. There is no bare "yes": a
	// page never confirms a question before the server has asked it.
	Confirm string `json:"confirm,omitempty"`
}

// The words Error.Error carries for a write that did not go through
// and says why in a way the page answers specially.
//
// Two kinds of answer wear them, and they are told apart by status:
//
//   - A refusal is a 409: the session moved, someone answered first, the
//     agent is busy (the line handed back). Any other 409 is a refusal
//     too, and Error.Error is the workspace's own sentence for it.
//   - A question is a 202 Accepted (StatusQuestion): the request was
//     understood and nothing was done, because its flow stopped at
//     something only the person can answer — an input it needs, a
//     confirmation to give, a line that reads as a new session. Nothing is
//     wrong, so it is not an HTTP error; the body is the same Error
//     shape, and the request sent again with the answer goes on (see
//     IsQuestion).
const (
	ConflictMoved    = "moved"
	ConflictAnswered = "answered"
	ConflictBusy     = "busy"
	// ConflictNeeds (a question): the flow stopped at an input the
	// request carried no answer for. Needs names the input, Text the
	// question; ask the person and send the request again with it.
	ConflictNeeds = "needs"
	// ConflictConfirm (a question): the flow stopped at a confirmation.
	// Text is the question, Confirm its token; the yes is the request
	// sent again with that token (AnswerRequest.Confirm).
	ConflictConfirm = "confirm"
	// ConflictNewCard (a question): the line reads as separate work. Text
	// is the line; the page opens the new-session form seeded with it.
	ConflictNewSession = "newsession"
)

// StatusQuestion is the status a question is answered with: 202
// Accepted — understood, not done, answer this. A question is ordinary
// control flow, and a 4xx would have every browser log it as a failed
// load on every landing, confirmation and hand-off.
const StatusQuestion = 202

// IsQuestion reports whether an Error.Error word is a question (answered
// with StatusQuestion) rather than a refusal (409).
func IsQuestion(word string) bool {
	switch word {
	case ConflictNeeds, ConflictConfirm, ConflictNewSession:
		return true
	}
	return false
}

// SendRequest is POST /api/sessions/{id}/send: one composer line.
type SendRequest struct {
	Text string `json:"text"`
	// Against is the pinned decision's Against.Token as the page showed
	// it: a line sent against a session that has moved since is refused with
	// 409 "moved" rather than routed at a stop nobody saw. Required while
	// the session pins a decision.
	Against string `json:"against,omitempty"`
	// Attachments are the ids of images (already uploaded via POST
	// /api/attachments) to send with this line. Only the steer, consult
	// and freeform-turn routes accept them; every other route refuses a
	// line that carries any with a 4xx, and nothing is recorded.
	Attachments []string `json:"attachments,omitempty"`
	// Confirm is the token a "confirm" refusal of this same line handed
	// out; the line sent again with it is that question's yes, and
	// nothing else's (AnswerRequest.Confirm).
	Confirm string `json:"confirm,omitempty"`
}

// SendResponse says where the line went and returns the session as it now
// stands.
type SendResponse struct {
	Route   Route   `json:"route"`
	Session Session `json:"session"`
}

// ActionRequest is POST /api/sessions/{id}/actions/{action}: the input the
// action's Needs asked for.
type ActionRequest struct {
	Message string `json:"message,omitempty"`
	// Method is the landing method, "squash" or "merge", when the action
	// lands the branch and offers a choice (Action.Methods). Empty is squash.
	Method string `json:"method,omitempty"`
	// KeepBranch asks that an action which closes the session (a landing, a
	// hand-off) leave its worktree and branch standing (AnswerRequest.KeepBranch).
	KeepBranch bool `json:"keepBranch,omitempty"`
	Number     *int `json:"number,omitempty"`
	// Confirm is the token(s) of the confirmation(s) the server asked on an
	// earlier try ("confirm" question) and the person said yes to (AnswerRequest.Confirm).
	Confirm string `json:"confirm,omitempty"`
	// Backend and Model are the model switch's answer: the agent and model
	// a session runs on from its next turn.
	Backend string `json:"backend,omitempty"`
	Model   string `json:"model,omitempty"`
	// Against is the pinned decision's Against.Token as the page showed
	// it: an action is refused with 409 "moved" if the session moved since.
	// On a session that pins a decision it is required, except for the
	// actions that do not answer it (DecisionIndependentActions).
	Against string `json:"against,omitempty"`
}

// DecisionIndependentActions are the session actions that neither answer nor
// move past a pinned decision, so they run without an Against: the menu
// entries that change what the session may spend, which model a session runs
// on and whether an agent may start sessions, and the ones that copy
// or remove it (each of those asks its own
// question first). Every other action — a crossing, a landing, a
// send-back, a run, a pause, a rebase, a hand-off — and every composer line (SendRequest) sent while a decision is pinned
// must carry the token the page showed, and is refused with 409 "moved"
// without one. An action that is also one of the pinned decision's
// options is never independent.
var DecisionIndependentActions = []string{
	"envelope", "duplicate", "delete", "clean", "model", "rename", "allow-sessions",
}
