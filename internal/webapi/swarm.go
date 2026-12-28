package webapi

import "time"

// Swarm is GET /api/sessions/{id}/swarm: the swarm a session coordinates
// or sits on — its roster and its board, as the pane draws them. When the
// roster serves a teamwork, the read carries the teamwork's ledger too. A
// session with neither has no read.
type Swarm struct {
	ID          string        `json:"id"`
	Name        string        `json:"name"`
	Coordinator string        `json:"coordinator"`
	Members     []SwarmMember `json:"members"`
	Posts       []SwarmPost   `json:"posts"`
	// LastN is the board's newest post number; 0 on an empty board.
	LastN int `json:"lastN"`
	// Teamwork is the teamwork the roster serves, when it does.
	Teamwork *TeamworkLedger `json:"teamwork,omitempty"`
}

// SwarmMember is one member of the roster, as the Members tab draws it:
// its @name, the session behind it, the state the engine derives, what it
// runs on and what it has spent of its envelope, and its latest post.
type SwarmMember struct {
	Name    string `json:"name"`
	Session string `json:"session"`
	// State is active, waiting, paused or retired. Active is a turn in
	// flight or queued; waiting is asleep on the board; paused is out of
	// envelope until a board mention, a model switch or a person message;
	// retired is off the roster for good.
	State    string  `json:"state"`
	Model    string  `json:"model,omitempty"`
	Spent    float64 `json:"spent,omitempty"`
	Envelope int     `json:"envelope,omitempty"`
	// LastN and LastWords are the member's newest post's number and first
	// words; LastN 0 is a member that never posted.
	LastN     int    `json:"lastN,omitempty"`
	LastWords string `json:"lastWords,omitempty"`
	// Copy says the member works in its own copy of the workspace.
	Copy bool `json:"copy,omitempty"`
	// ReadOnly says the member cannot modify workspace files.
	ReadOnly bool `json:"readOnly,omitempty"`
	// Owns lists exclusive path/glob patterns assigned to the member.
	Owns []string `json:"owns,omitempty"`
	// Context is the member's live context-window occupancy when reported.
	Context *AgentContext `json:"context,omitempty"`
}

// SwarmPost is one post on the board.
type SwarmPost struct {
	N        int       `json:"n"`
	From     string    `json:"from"`
	Text     string    `json:"text"`
	Mentions []string  `json:"mentions,omitempty"`
	At       time.Time `json:"at"`
}

// SwarmSummary is the one line of swarm a session's head carries, when it
// has one: the pane's affordance and the head's lineage read it.
type SwarmSummary struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Members int    `json:"members"`
}

// TeamworkSummary is the one line of teamwork a session's head carries:
// the phase, the project, and how many milestones the ledger holds.
type TeamworkSummary struct {
	Phase      string `json:"phase"`
	Project    string `json:"project,omitempty"`
	Integrity  string `json:"integrity,omitempty"`
	GateMode   string `json:"gateMode,omitempty"`
	Generation int    `json:"generation,omitempty"`
	Milestones int    `json:"milestones"`
}

// TeamworkLedger is the teamwork a swarm read serves, when its roster is a
// teamwork's: the ledger beside the board.
type TeamworkLedger struct {
	Phase        string              `json:"phase"`
	Project      string              `json:"project,omitempty"`
	Integrity    string              `json:"integrity,omitempty"`
	GateMode     string              `json:"gateMode,omitempty"`
	Generation   int                 `json:"generation,omitempty"`
	Dir          string              `json:"dir,omitempty"`
	Orchestrator string              `json:"orchestrator,omitempty"`
	Milestones   []TeamworkMilestone `json:"milestones"`
}

// TeamworkMilestone is one row of the ledger.
type TeamworkMilestone struct {
	N         int      `json:"n"`
	Title     string   `json:"title"`
	State     string   `json:"state"`
	Gate      string   `json:"gate,omitempty"`
	Notes     string   `json:"notes,omitempty"`
	DependsOn []int    `json:"dependsOn,omitempty"`
	Track     string   `json:"track,omitempty"`
	Assignees []string `json:"assignees,omitempty"`
	Evidence  []string `json:"evidence,omitempty"`
}

// MilestoneHoldRequest is the body of POST /api/sessions/{id}/teamwork/milestones/{n}/hold.
type MilestoneHoldRequest struct {
	Note string `json:"note"`
}

// TeamworkArtifactList is the response of GET /api/sessions/{id}/teamwork/artifacts.
type TeamworkArtifactList struct {
	Files []string `json:"files"`
}

// TeamworkArtifactContent is the response of GET /api/sessions/{id}/teamwork/artifacts/{name...}.
type TeamworkArtifactContent struct {
	Name    string `json:"name"`
	Content string `json:"content"`
}
