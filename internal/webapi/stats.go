package webapi

import "time"

// SessionStats is GET /api/sessions/{id}/stats: the session's run as sessionrun
// reports it — the same fold the TUI's run tab reads,
// so the two cannot disagree about what a session cost.
type SessionStats struct {
	ID       string       `json:"id"`
	Title    string       `json:"title"`
	Kind     string       `json:"kind"`
	Passes   []StatPass   `json:"passes"`
	Money    StatMoney    `json:"money"`
	Clock    StatClock    `json:"clock"`
	Hands    StatHands    `json:"hands"`
	Judgment StatJudgment `json:"judgment"`
	// Envelope is the budget and how much of it is left.
	Envelope StatEnvelope `json:"envelope"`
}

// StatPass is one pass: one conversation the session's record brackets.
type StatPass struct {
	Model   string    `json:"model,omitempty"`
	Started time.Time `json:"started"`
	// Ended is absent while the pass is still open.
	Ended       time.Time `json:"ended,omitzero"`
	EndInferred bool      `json:"endInferred,omitempty"`
	Turns       int       `json:"turns"`
	Tools       int       `json:"tools"`
	ToolFails   int       `json:"toolFails"`
	Credits     float64   `json:"credits"`
	Estimated   float64   `json:"estimated,omitempty"`
	// Tokens is what the pass spent in tokens — the grain Credits is the
	// sum of. Absent when the backend reported no token figures.
	Tokens Tokens `json:"tokens,omitzero"`
	// ContextPeak and ContextLimit are how close the pass came to its
	// context window; absent when the backend never reported occupancy.
	ContextPeak  int64 `json:"contextPeak,omitempty"`
	ContextLimit int64 `json:"contextLimit,omitempty"`
	// Reconstructed marks Credits as read off the pass's own exit record
	// rather than measured per usage sample.
	Reconstructed bool `json:"reconstructed,omitempty"`
}

// StatMoney is where the credits went.
type StatMoney struct {
	Credits   float64 `json:"credits"`
	Estimated float64 `json:"estimated"`
	// Elsewhere is what no pass accounts for (a session's own turns, a
	// one-shot, a decomposition) — so the pass rows plus this come to
	// Credits, the figure the workspace prints.
	Elsewhere float64  `json:"elsewhere"`
	ByModel   []Bucket `json:"byModel"`
	// Tokens is every token the session spent.
	Tokens Tokens `json:"tokens,omitzero"`
}

// Bucket is one named share of a total.
type Bucket struct {
	Name    string  `json:"name"`
	Credits float64 `json:"credits"`
}

// StatClock is where the hours went, in milliseconds.
type StatClock struct {
	AgentMs   int64 `json:"agentMs"`
	OnYouMs   int64 `json:"onYouMs"`
	IdleMs    int64 `json:"idleMs"`
	ElapsedMs int64 `json:"elapsedMs"`
}

// StatHands is what the session did, as against what it decided.
type StatHands struct {
	Turns     int `json:"turns"`
	ToolCalls int `json:"toolCalls"`
	ToolFails int `json:"toolFails"`
	// Tools is every recorded agent tool call, by name and descending
	// count. It is omitted — never empty — when the session's backend
	// recorded none, so "this backend reports no tool calls" stays a
	// different fact on the wire from "this session made none". The tag is
	// omitzero, not the repo's usual omitempty: omitempty collapses nil
	// and empty, and only the nil side may read as absent.
	Tools     []StatToolUse  `json:"tools,omitzero"`
	Skills    []StatToolUse  `json:"skills,omitempty"`
	Subagents []StatToolUse  `json:"subagents,omitempty"`
	Checks    []StatCheckRun `json:"checks,omitempty"`
}

// StatToolUse is one tool the session called, and how that went.
type StatToolUse struct {
	Name  string `json:"name"`
	Calls int    `json:"calls"`
	Fails int    `json:"fails,omitempty"`
	// Detail is the argument of the most recent call — on a skill or a
	// subagent, the only thing that says what was delegated.
	Detail string `json:"detail,omitempty"`
	// TotalMs is the summed duration of the calls that reported one.
	TotalMs int64 `json:"totalMs,omitempty"`
}

// StatCheckRun is one named gummi check and its tally across the session.
type StatCheckRun struct {
	Name  string `json:"name"`
	Runs  int    `json:"runs"`
	Fails int    `json:"fails,omitempty"`
	// Excused marks a failure written off as pre-existing by the session's
	// baseline.
	Excused bool `json:"excused,omitempty"`
}

// StatJudgment is where the session stopped for someone: the questions it
// asked, split by who answered them, and every time it parked.
type StatJudgment struct {
	Asks StatAnswered `json:"asks"`
	// Parks is every time the session stopped and waited for someone. The
	// ones the workspace process quit made are already out — the fold leaves
	// them off, and the projection does not re-filter.
	Parks []StatPark `json:"parks,omitempty"`
}

// StatAnswered is a count of decisions split by who took them.
type StatAnswered struct {
	Total     int `json:"total"`
	ByYou     int `json:"byYou"`
	ByMachine int `json:"byMachine"`
}

// StatPark is one time the session stopped and waited for someone.
type StatPark struct {
	Reason string    `json:"reason"`
	Detail string    `json:"detail,omitempty"`
	At     time.Time `json:"at"`
}

// StatEnvelope is the budget a session runs against.
type StatEnvelope struct {
	Credits int     `json:"credits"`
	Left    float64 `json:"left"`
}

// Fleet is GET /api/fleet?from=&to=: the whole workspace's run over a window,
// fleetrun's fold.
type Fleet struct {
	From      time.Time `json:"from"`
	To        time.Time `json:"to"`
	Credits   float64   `json:"credits"`
	Estimated float64   `json:"estimated"`
	ByModel   []Bucket  `json:"byModel"`
	AgentMs   int64     `json:"agentMs"`
	OnYouMs   int64     `json:"onYouMs"`
	IdleMs    int64     `json:"idleMs"`
	ElapsedMs int64     `json:"elapsedMs"`
	Running   int       `json:"running"`
	PeakLanes int       `json:"peakLanes"`
	// Tokens is what the window's passes spent in tokens — the passes
	// Credits covers and no others.
	Tokens Tokens `json:"tokens"`
	// Busiest is the stretch of the window with the most agent time;
	// absent when nothing ran.
	Busiest *Busiest `json:"busiest,omitempty"`
	Lanes   []Lane   `json:"lanes"`
	// ByDay is the window's spend by local day, oldest first, days with
	// nothing included; an all-history window starts at its first spend.
	ByDay []DaySpend `json:"byDay"`
	// AllTimeCredits and AllTimeSessions are the ledger beyond the window.
	AllTimeCredits  float64 `json:"allTimeCredits"`
	AllTimeSessions int     `json:"allTimeSessions"`
	// Curator is the skill curator's lane and spend (DESIGN §23.4): beside
	// the lanes and never one of them — a curator's spend is never a
	// session's, so it is in neither Credits nor AllTimeCredits. Absent
	// where the curator never ran.
	Curator *FleetCurator `json:"curator,omitempty"`
}

// DaySpend is one local day's spend.
type DaySpend struct {
	// Date is the day as YYYY-MM-DD in the workspace's zone.
	Date    string  `json:"date"`
	Credits float64 `json:"credits"`
	// Top is the title of the session that spent the most that day.
	Top string `json:"top,omitempty"`
}

// FleetCurator is the curator's lane: its runs in the window (a run is
// charged to the window it started in) and its whole ledger.
type FleetCurator struct {
	Credits        float64 `json:"credits"`
	Runs           int     `json:"runs"`
	Running        bool    `json:"running,omitempty"`
	AllTimeCredits float64 `json:"allTimeCredits"`
	AllTimeRuns    int     `json:"allTimeRuns"`
	// Blocks are the runs clipped to the window; an open run has no To.
	Blocks []Span `json:"blocks"`
}

// Tokens is a token count split the way the adapters report it.
type Tokens struct {
	Input  int64 `json:"input"`
	Cached int64 `json:"cached"`
	Output int64 `json:"output"`
}

// Busiest is the window's busiest stretch: where it starts, how long it
// is (an hour, or a day on a long window), and the agent time inside it.
type Busiest struct {
	From    time.Time `json:"from"`
	LenMs   int64     `json:"lenMs"`
	AgentMs int64     `json:"agentMs"`
}

// Lane is one session's row on the fleet timeline.
type Lane struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Kind  string `json:"kind"`
	// Model is the model the lane's window spend mostly went to.
	Model   string  `json:"model,omitempty"`
	Ending  string  `json:"ending,omitempty"`
	Credits float64 `json:"credits"`
	// Tokens is what the lane's window passes spent, charged on the same
	// rule as Credits.
	Tokens  Tokens `json:"tokens"`
	Running bool   `json:"running,omitempty"`
	// OpenWaitFrom is when the decision the session still waits on was
	// raised, when one is open.
	OpenWaitFrom time.Time `json:"openWaitFrom,omitzero"`
	Blocks       []Span    `json:"blocks"`
	Waits        []Span    `json:"waits,omitempty"`
	// ClosedAt is when the session was closed, when that fell inside the
	// window.
	ClosedAt time.Time `json:"closedAt,omitzero"`
}

// Span is one stretch on a lane: a run of the session, or a wait. An open
// span has no To.
type Span struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to,omitzero"`
}
