package webapi

import "time"

// Workspace is GET /api/workspace: the rail of sessions and the header above it.
type Workspace struct {
	// Repo names the workspace: its directory's base name.
	Repo string `json:"repo"`
	// Name is what this gummi instance is called (config.yaml's name),
	// omitted when it has none.
	Name string `json:"name,omitempty"`
	// Today is what the workspace spent since local midnight.
	Today Today `json:"today"`
	// Week is what it spent in the last seven days, today included.
	Week Today `json:"week"`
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
	// Transcribe is set when a speech-to-text endpoint is configured for
	// voice dictation in the web composer.
	Transcribe *TranscribeMeta `json:"transcribe,omitempty"`
}

// TranscribeMeta is the public summary of voice transcription carried on
// Workspace so the composer can show the microphone button and language/mode
// badge without exposing credentials.
type TranscribeMeta struct {
	Language string `json:"language,omitempty"`
	Mode     string `json:"mode,omitempty"`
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

// The rail's groups. A session is in exactly one: a session of a retired
// kind is retired whatever else is true of it; otherwise needs outranks
// running (the TUI's own precedence — a question over a turn still going),
// running outranks paused, and the rest follow whether the session is
// closed.
const (
	StatusNeeds   RowStatus = "needs"
	StatusRunning RowStatus = "running"
	StatusPaused  RowStatus = "paused"
	StatusIdle    RowStatus = "idle"
	// StatusWatching is a freeform session with no turn in flight but a watch
	// still open: the agent will speak up on its own.
	StatusWatching RowStatus = "watching"
	StatusDone     RowStatus = "done"
	// StatusRetired is a row of a retired workflow kind (feature, bug,
	// research, goal) left in an old database: shown, never run.
	StatusRetired RowStatus = "retired"
)

// Row is one session on the rail.
type Row struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	// Type is what kind of session this is in a person's words (Feature, Bug,
	// Research, Goal, Session, Agent): what the page says beside the title.
	// Kind stays the machine's word — a session and an agent share one.
	Type   string    `json:"type"`
	Title  string    `json:"title"`
	Status RowStatus `json:"status"`
	// Needs is set when the session is in the needs-you queue.
	Needs *RowNeeds `json:"needs,omitempty"`
	// Running is set while an agent is working on the session.
	Running *RowRunning `json:"running,omitempty"`
	// Line is the row's one live line: what a running session is doing now,
	// or the first line of the agent's last reply on one at rest. A
	// needs-you row says its question (Needs) instead.
	Line string `json:"line,omitempty"`
	// ActiveAt is the row's last activity: when its question was asked, its
	// last turn written, or it was closed.
	ActiveAt time.Time `json:"activeAt,omitzero"`
	// Schedule is set on a session a schedule runs into: its cadence.
	Schedule *RowSchedule `json:"schedule,omitempty"`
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
	// Objective is a freeform session's objective state (active, paused, met,
	// stuck, exhausted, capped, failed), empty when it has none: the row's
	// mark, coloured by it.
	Objective string `json:"objective,omitempty"`
	// Team is a teamwork/swarm owner's live team activity summary (e.g.
	// "@r2-worker working", "2 working", "2 standing by"), empty when the
	// session has no active team. TeamKind is "team" or "swarm".
	Team     string `json:"team,omitempty"`
	TeamKind string `json:"teamKind,omitempty"`
	// DispatchedBy is the agent (its id) that started this session;
	// DispatchedByTitle its title. Dispatched is, on an agent, how many of
	// the sessions it started are still open (DESIGN §29).
	DispatchedBy      string `json:"dispatchedBy,omitempty"`
	DispatchedByTitle string `json:"dispatchedByTitle,omitempty"`
	Dispatched        int    `json:"dispatched,omitempty"`
	// MayStartSessions is, on an agent, the person's standing allowance
	// for it to start sessions of its own (DESIGN §29).
	MayStartSessions bool `json:"mayStartSessions,omitempty"`
	// Orchestrates is whether this session has started sessions of its
	// own, open or closed: what makes it an agent on the page. The
	// allowance is on by default, so it alone says nothing.
	Orchestrates bool `json:"orchestrates,omitempty"`
}

// RowSchedule is a scheduled session's cadence, in words.
type RowSchedule struct {
	Cadence string `json:"cadence"`
	// Next is when it fires next; absent while the schedule is off.
	Next time.Time `json:"next,omitzero"`
}

// NeedsKind is why a session is waiting on a person.
type NeedsKind string

// The needs-you kinds, matching the TUI's attention queue.
const (
	NeedsQuestion NeedsKind = "question"
	NeedsFailure  NeedsKind = "failure"
	NeedsBudget   NeedsKind = "budget"
)

// RowNeeds is a session's needs-you entry.
type RowNeeds struct {
	Kind NeedsKind `json:"kind"`
	// Color is the token the page tints the entry with ("warn", "err",
	// "info").
	Color string `json:"color"`
	// Question is the entry's one line.
	Question string `json:"question"`
	// Word is the badge the rail shows ("question", "failed"),
	// said by the server so the page never guesses an outcome from a kind.
	Word string `json:"word,omitempty"`
}

// RowRunning is a working session's activity line.
type RowRunning struct {
	// Verb is what the agent is doing, in the TUI's words ("working",
	// "asking").
	Verb string `json:"verb"`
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
	// Agent is the agent and model a new session runs on when nothing is
	// picked: the workspace's default (config.yaml's agent block).
	Agent SessionModel `json:"agent"`
	// Transcribe is the workspace's voice transcription configuration
	// (without the raw API key).
	Transcribe *TranscribeSettings `json:"transcribe,omitempty"`
	// Swarm is the workspace's default models for swarm and teamwork roles
	// (orchestrator and executor).
	Swarm *SwarmModels `json:"swarm,omitempty"`
}

// SwarmModels is the swarm and teamwork model defaults section of
// GET /api/settings and the body of PUT /api/settings/swarm.
type SwarmModels struct {
	Orchestrator SessionModel `json:"orchestrator"`
	Executor     SessionModel `json:"executor"`
}

// TranscribeSettings is the voice transcription section of GET/PUT settings.
// The API key itself is never returned; HasAPIKey and EnvAPIKey tell the page
// whether a key is already configured in config.yaml or the environment.
type TranscribeSettings struct {
	Enabled   bool   `json:"enabled"`
	URL       string `json:"url,omitempty"`
	HasAPIKey bool   `json:"hasApiKey,omitempty"`
	EnvAPIKey bool   `json:"envApiKey,omitempty"`
	Model     string `json:"model,omitempty"`
	Language  string `json:"language,omitempty"`
	Mode      string `json:"mode,omitempty"`
}

// TranscribeRequest is PUT /api/settings/transcribe's body.
type TranscribeRequest struct {
	URL      string `json:"url"`
	APIKey   string `json:"apiKey,omitempty"`
	ClearKey bool   `json:"clearKey,omitempty"`
	Model    string `json:"model,omitempty"`
	Language string `json:"language,omitempty"`
	Mode     string `json:"mode,omitempty"`
}

// TranscribeTestResult is POST /api/settings/transcribe/test's answer.
type TranscribeTestResult struct {
	OK     bool     `json:"ok"`
	Model  string   `json:"model,omitempty"`
	Models []string `json:"models,omitempty"`
	Error  string   `json:"error,omitempty"`
}

// AgentRequest is PUT /api/settings/agent's body: the workspace's default
// agent and model.
type AgentRequest struct {
	Backend string `json:"backend"`
	Model   string `json:"model"`
}

// SettingsRequest is PUT /api/settings' body. An empty Name clears the
// name.
type SettingsRequest struct {
	Name string `json:"name"`
}
