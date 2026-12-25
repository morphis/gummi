package webapi

import "time"

// Swarm is GET /api/sessions/{id}/swarm: the swarm a session coordinates
// or sits on — its roster and its board, as the pane draws them. A session
// with no swarm has no read.
type Swarm struct {
	ID          string        `json:"id"`
	Name        string        `json:"name"`
	Coordinator string        `json:"coordinator"`
	Members     []SwarmMember `json:"members"`
	Posts       []SwarmPost   `json:"posts"`
	// LastN is the board's newest post number; 0 on an empty board.
	LastN int `json:"lastN"`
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
