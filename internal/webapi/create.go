package webapi

// CreateCardRequest is POST /api/sessions: the new-session form. It makes a
// session. Answers Session.
type CreateSessionRequest struct {
	// Kind is "freeform" or empty; the workflow kinds are refused.
	Kind  string `json:"kind"`
	Title string `json:"title"`
	// Description is the session's opening turn.
	Description string `json:"description,omitempty"`
	// Name is the session's title when a person gave it one before it
	// started; empty takes the title from the opening turn's first line.
	// A named session keeps its name: triage does not retitle it.
	Name     string `json:"name,omitempty"`
	OneLiner string `json:"oneLiner,omitempty"`
	// Envelope is the credit budget; nil takes the workspace's default.
	Envelope *int `json:"envelope,omitempty"`
	// Backend and Model are the agent and model a session (a freeform
	// session) runs on, picked in its draft's composer (DESIGN §19.8). Both
	// empty runs it on the workspace's default.
	Backend string `json:"backend,omitempty"`
	Model   string `json:"model,omitempty"`
	// Attachments are the ids of images (already uploaded via POST
	// /api/attachments) to link into the session's opening turn, stored
	// by reference.
	Attachments []string `json:"attachments,omitempty"`
}

// Form is GET /api/form: the choices the new-session form offers.
type Form struct {
	Kinds []Choice `json:"kinds"`
	// Envelope is the workspace's default envelope.
	Envelope int `json:"envelope"`
	// Models is what a session's model picker offers.
	Models SessionModels `json:"models"`
}

// SessionModels is what a session's model picker offers (DESIGN §19.8).
// There is deliberately no list of every model an agent can run kept by
// gummi: model ids are opaque strings the adapters forward verbatim, so
// the picker offers what each agent says it provides (asked live, where
// it can say so), plus the ones this workspace already uses, and takes
// any other typed in.
type SessionModels struct {
	// Default is what a new session runs on when nothing is picked: the
	// workspace's default agent and model.
	Default SessionModel `json:"default"`
	// Agents is every agent a session can be pointed at, in the order the
	// picker lists them, with whether this host can run it.
	Agents []SessionAgent `json:"agents"`
	// Recent are the pairs sessions on this workspace run on, most recently
	// changed first.
	Recent []SessionModel `json:"recent"`
}

// SessionModel is one agent-and-model pair a session runs on.
type SessionModel struct {
	Backend string `json:"backend"`
	Model   string `json:"model"`
}

// SessionAgent is one agent in the picker.
type SessionAgent struct {
	Name string `json:"name"`
	// Installed is false for an agent this host cannot start: its CLI is
	// not on PATH (or, for headless, no command line is configured).
	Installed bool `json:"installed"`
	// Models are the ids this agent offers by itself (its own catalog,
	// asked live) merged with the ids this workspace already runs on it;
	// any other id may be typed. Empty for an agent that cannot
	// enumerate — the typed entry and the workspace's ids are then all a
	// picker has.
	Models []string `json:"models"`
	// NeedsModel marks an agent that refuses to start without a model id.
	NeedsModel bool `json:"needsModel,omitempty"`
	// Hint says how this agent spells a model id, when it has a rule.
	Hint string `json:"hint,omitempty"`
	// Pattern is what a typed id must match for this agent to run it: an
	// ECMAScript regular expression, case-insensitive; empty takes any id.
	// The picker hides a typed id that does not match; the server still
	// checks every pick.
	Pattern string `json:"pattern,omitempty"`
	// Images is whether the agent can take images natively with a turn
	// (agent.Capabilities.Images) — the backend-level half of the live
	// answer Composer.Images reports for a session whose session is open. A
	// session draft's composer reads it for the agent its pair names.
	Images bool `json:"images,omitempty"`
}

// Choice is one option in a select: a value and the words for it.
type Choice struct {
	Value  string `json:"value"`
	Label  string `json:"label"`
	Detail string `json:"detail,omitempty"`
}

// CardRef names a session in a picker.
type SessionRef struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Stage string `json:"stage,omitempty"`
}
