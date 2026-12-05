package webapi

// Workspace is GET /api/workspace: the rail of sessions and the header above it.
type Workspace struct {
	// Repo names the workspace: its directory's base name.
	Repo string `json:"repo"`
	// Name is what this gummi instance is called (config.yaml's name),
	// omitted when it has none.
	Name string `json:"name,omitempty"`
	// Today is what the workspace spent since local midnight.
	Today Today `json:"today"`
	// Counts are the header's two numbers.
	Counts Counts `json:"counts"`
	// Viewers is who else has the workspace open.
	Viewers []Viewer `json:"viewers"`
	// Rows is every session, in the TUI workspace's order. The page groups them
	// by Status; it does not reorder within a group.
	Rows []Row `json:"rows"`
	// EventID is the event stream's last id as this read began: a page
	// opens GET /api/events?since=<it> and is told only what changed after
	// the read, rather than refetching everything it just read.
	EventID string `json:"eventId,omitempty"`
}

// Today is the header's spend line.
type Today struct {
	Spent float64 `json:"spent"`
}

// Counts are how many sessions need a person and how many are running.
type Counts struct {
	Needs   int `json:"needs"`
	Running int `json:"running"`
}

// RowStatus is the one word the rail groups a session under.
type RowStatus string

// The rail's groups. A session is in exactly one: needs outranks running
// (the TUI's own precedence — a raised gate over a check still going),
// running outranks paused, and the rest follow the session's stage.
const (
	StatusNeeds   RowStatus = "needs"
	StatusRunning RowStatus = "running"
	StatusPaused  RowStatus = "paused"
	StatusIdle    RowStatus = "idle"
	// StatusWatching is a freeform session with no turn in flight but a watch
	// still open: the agent will speak up on its own.
	StatusWatching RowStatus = "watching"
	StatusTodo     RowStatus = "todo"
	StatusDone     RowStatus = "done"
)

// Row is one session on the rail.
type Row struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	// Type is what kind of session this is in a person's words (Feature, Bug,
	// Research, Goal, Session, Agent): what the page says beside the title.
	// Kind stays the machine's word — a session and an agent share one.
	Type  string `json:"type"`
	Title string `json:"title"`
	// Stage is the workflow stage (domain.Stage's text).
	Stage  string    `json:"stage"`
	Status RowStatus `json:"status"`
	// Needs is set when the session is in the needs-you queue.
	Needs *RowNeeds `json:"needs,omitempty"`
	// Running is set while an agent is working on the session.
	Running *RowRunning `json:"running,omitempty"`
	// Word is an idle session's state in a few words ("ready to land",
	// "2 open comments", "nothing committed yet"), said by the server so the page
	// tells sessions apart without guessing; "" for any other session or status.
	Word string `json:"word,omitempty"`
	// Spend is the session's credits so far, its workflow runs' steps
	// included (live while a session runs); Envelope its budget, 0 when
	// uncapped.
	Spend    float64 `json:"spend"`
	Envelope int     `json:"envelope"`
	// Context is the running session's context-window occupancy, when one
	// is live and its backend reports it. Nil otherwise — a session with no
	// live session, or whose backend never reports tokens, has none to
	// show.
	Context *AgentContext `json:"context,omitempty"`
	// Elsewhere marks a session another gummi process is driving: this workspace
	// may watch it and not steer it.
	Elsewhere bool `json:"elsewhere,omitempty"`
	// Severity is a bug's severity.
	Severity string `json:"severity,omitempty"`
	// Objective is a freeform session's objective state (active, paused, met,
	// stuck, exhausted, capped, failed), empty when it has none: the row's
	// mark, coloured by it.
	Objective string `json:"objective,omitempty"`
	// Waits names the sessions this one's dependencies are waiting on.
	Waits []string `json:"waits,omitempty"`
	// DispatchedBy is the agent (its id) that started this session;
	// DispatchedByTitle its title. Dispatched is, on an agent, how many of
	// the sessions it started are still open (DESIGN §29).
	DispatchedBy      string `json:"dispatchedBy,omitempty"`
	DispatchedByTitle string `json:"dispatchedByTitle,omitempty"`
	Dispatched        int    `json:"dispatched,omitempty"`
	// MayStartSessions is, on an agent, the person's standing allowance
	// for it to start sessions of its own (DESIGN §29).
	MayStartSessions bool `json:"mayStartSessions,omitempty"`
}

// NeedsKind is why a session is waiting on a person.
type NeedsKind string

// The needs-you kinds, matching the TUI's attention queue.
const (
	NeedsGate     NeedsKind = "gate"
	NeedsQuestion NeedsKind = "question"
	NeedsFailure  NeedsKind = "failure"
	NeedsBudget   NeedsKind = "budget"
)

// RowNeeds is a session's needs-you entry.
type RowNeeds struct {
	Kind NeedsKind `json:"kind"`
	// Color is the token the page tints the entry with ("warn", "err",
	// "info"): an escalated gate reads differently from a clean one.
	Color string `json:"color"`
	// Question is the entry's one line.
	Question string `json:"question"`
	// Word is the badge the rail shows ("design gate", "verify failed"),
	// said by the server so the page never guesses an outcome from a kind.
	Word string `json:"word,omitempty"`
}

// RowRunning is a working session's activity line.
type RowRunning struct {
	// Verb is what the agent is doing, in the TUI's words ("planning",
	// "running checks").
	Verb string `json:"verb"`
	// Pausing marks a pause asked for and not yet taken.
	Pausing bool `json:"pausing,omitempty"`
}

// Settings is GET /api/settings and PUT /api/settings' answer: the
// workspace's own knobs. Name is what this instance is called, empty when
// it is unnamed; Repo is the workspace folder's name, which the page
// shows in its place until a name is set.
type Settings struct {
	Name string `json:"name"`
	Repo string `json:"repo"`
	// MaxName is the longest name the workspace accepts, in characters.
	MaxName int `json:"maxName"`
	// CoAuthors are the people named in a Co-authored-by trailer on every
	// commit made in this workspace, each "Name <email>". Empty means no
	// trailer.
	CoAuthors []string `json:"coAuthors"`
	// MaxCoAuthors is how many the workspace accepts.
	MaxCoAuthors int `json:"maxCoAuthors"`
	// Agent is the agent and model a new session runs on when nothing is
	// picked: the workspace's default (config.yaml's agent block).
	Agent SessionModel `json:"agent"`
}

// AgentRequest is PUT /api/settings/agent's body: the workspace's default
// agent and model.
type AgentRequest struct {
	Backend string `json:"backend"`
	Model   string `json:"model"`
}

// CoAuthorsRequest is PUT /api/settings/coauthors' body: the whole list,
// each entry "Name <email>". An empty list switches the trailer off.
type CoAuthorsRequest struct {
	CoAuthors []string `json:"coAuthors"`
}

// SettingsRequest is PUT /api/settings' body. An empty Name clears the
// name.
type SettingsRequest struct {
	Name string `json:"name"`
}
