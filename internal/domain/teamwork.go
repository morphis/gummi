package domain

import (
	"time"
)

// A teamwork (DESIGN §3y) is a swarm with a scoping gate, a milestone
// ledger and a dedicated project directory: Sentinel runs it for the
// person, the Project Orchestrator — the one child that starts sessions —
// staffs and runs the team on the one roster and board, and the work
// happens for days in .gummi/teamwork/<slug>, the person's to keep.
// The ledger is rows the coordinator maintains with tools, drawn by the
// pane; the engine never advances a stage, and a milestone's gate is the
// person's decision.

// Teamwork is one teamwork's row. Its id is derived from Sentinel's
// session id (one teamwork per session, as one swarm per coordinator); the
// roster is a swarm whose coordinator is the orchestrator.
type Teamwork struct {
	ID             string
	Sentinel       SessionID
	Swarm          string // the roster's swarm id
	Orchestrator   SessionID
	SuccessAuditor SessionID
	Project        string // the slug; the directory is .gummi/teamwork/<project>
	Dir            string
	// Phase is scoping, executing or done. Scoping is the interview and
	// the prompt artifact; executing begins when the person approves and
	// the orchestrator starts.
	Phase string
	// Integrity is the scoping interview's mode: development (the
	// default), demo or benchmark. The verification briefs carry what it
	// forbids; gummi stores and renders it, and does not enforce it.
	Integrity string
	// GateMode is autonomous (the default) or human. In autonomous mode,
	// Orchestrator advances verified milestones directly; in human mode,
	// milestones pause at gated until the person approves them.
	GateMode string
	// Generation is the orchestrator handoff generation, starting at 1.
	Generation int
	CreatedAt  time.Time
}

// Teamwork phases.
const (
	PhaseScoping   = "scoping"
	PhaseExecuting = "executing"
	PhaseDone      = "done"
)

// Integrity modes, as Antigravity names them.
const (
	IntegrityDevelopment = "development"
	IntegrityDemo        = "demo"
	IntegrityBenchmark   = "benchmark"
)

// Gate modes for milestone progression.
const (
	GateModeAutonomous = "autonomous"
	GateModeHuman      = "human"
)

// TeamworkID is the id a teamwork carries: "tw-" and Sentinel's id.
func TeamworkID(sentinel SessionID) string { return "tw-" + string(sentinel) }

// Board names a teamwork's roles post under, beside the members'
// @names. A plain swarm's coordinating session posts as "coordinator".
const (
	SentinelName       = "sentinel"
	OrchestratorName   = "orchestrator"
	SuccessAuditorName = "success-auditor"
)

// Milestone is one row of the ledger: the plan's milestone, its gate (what
// decides it is done, in words the person reviews), and its state —
// pending, active, gated (its verification is reported; the person's
// decision is next) or done.
type Milestone struct {
	Teamwork  string
	N         int
	Title     string
	State     string
	Gate      string
	Notes     string
	DependsOn []int
	Track     string
	Assignees []string
	Evidence  []string
	UpdatedAt time.Time
}

// Milestone states.
const (
	MilestonePending = "pending"
	MilestoneActive  = "active"
	MilestoneGated   = "gated"
	MilestoneDone    = "done"
)

// ValidIntegrity reports whether mode is one of the teamwork's integrity
// modes.
func ValidIntegrity(mode string) bool {
	switch mode {
	case IntegrityDevelopment, IntegrityDemo, IntegrityBenchmark:
		return true
	}
	return false
}

// ValidGateMode reports whether mode is one of the teamwork's gate modes.
func ValidGateMode(mode string) bool {
	switch mode {
	case GateModeAutonomous, GateModeHuman:
		return true
	}
	return false
}
