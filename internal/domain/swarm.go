package domain

import (
	"strings"
	"time"
)

// A swarm (DESIGN §3x) is a named team of sessions in the one workspace:
// the session that named it is its coordinator, the sessions it started for
// the pieces are members with @names, and every member reads and writes one
// shared board. A swarm is a roster and a board — data, never a workflow:
// the coordinator and its members are ordinary freeform sessions, and the
// swarm holds nothing that plans for them.

// Swarm is one swarm's row: its id, the name the coordinator gave it
// (empty until swarm_start names it), the session that coordinates it, and
// when it was made. A session coordinates at most one swarm, and a swarm's
// id is derived from that session's id, so no sequence file is kept.
type Swarm struct {
	ID          string
	Name        string
	Coordinator SessionID
	CreatedAt   time.Time
}

// SwarmID is the id a swarm carries: "sw-" and its coordinator's id.
func SwarmID(coordinator SessionID) string { return "sw-" + string(coordinator) }

// SwarmMember is one member of a swarm: its @name, the session that plays
// it, and — when the coordinator gave the member its own working copy of
// the workspace — where that copy lives. RemovedAt zero is a member still
// on the roster; a removed member is retired for good and never revived:
// the coordinator adds a new member under a new name instead.
type SwarmMember struct {
	Swarm    string
	Name     string
	Session  SessionID
	CopyPath string
	ReadOnly bool
	Owns     []string
	AddedAt  time.Time
	// RemovedAt is when the member left the roster, or zero while it is on
	// it.
	RemovedAt time.Time
}

// OnRoster reports whether the member has not been retired.
func (m SwarmMember) OnRoster() bool { return m.RemovedAt.IsZero() }

// SwarmPost is one post on a swarm's board: its number (1 up, per swarm),
// the member name or "coordinator" that posted it, its text, the member
// names its @mentions resolved to, and when it was posted. The board is the
// swarm's one conversation: workers do not message each other privately,
// so the whole team talk stays here, in order.
type SwarmPost struct {
	Swarm    string
	N        int
	From     string
	Text     string
	Mentions []string
	At       time.Time
}

// CoordinatorName is the board name the coordinating session posts under.
const CoordinatorName = "coordinator"

// reservedMemberNames are names no member may take: one is the
// coordinator's board name, the other addresses every member at once.
var reservedMemberNames = map[string]bool{CoordinatorName: true, "all": true}

// ValidMemberName reports whether name can be a member's @name: 1–32
// characters of lowercase letter, digit or dash, not a reserved name.
func ValidMemberName(name string) bool {
	if name == "" || len(name) > 32 || reservedMemberNames[name] {
		return false
	}
	for _, r := range name {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
			return false
		}
	}
	return true
}

// MentionsIn resolves the @mentions in text against a swarm's member
// names: an exact @name names that member; @all names every member on the
// roster; any other @word names every member whose name carries it as the
// part before a dash-numbered tail, so a numbered pool (@fix-1 … @fix-4)
// is addressed as @fix. The result is deduplicated in roster order.
func MentionsIn(text string, names []string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(n string) {
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	for _, tok := range strings.Fields(text) {
		tok = strings.Trim(tok, `.,;:!?()"`)
		if !strings.HasPrefix(tok, "@") {
			continue
		}
		word := strings.ToLower(strings.TrimPrefix(tok, "@"))
		switch {
		case word == "all":
			for _, n := range names {
				add(n)
			}
		case contains(names, word):
			add(word)
		default:
			for _, n := range names {
				if strings.HasPrefix(n, word+"-") && numberedTail(n[len(word)+1:]) {
					add(n)
				}
			}
		}
	}
	return out
}

func contains(names []string, name string) bool {
	for _, n := range names {
		if n == name {
			return true
		}
	}
	return false
}

// numberedTail reports whether s is all digits — the tail of a numbered
// pool member such as fix-3.
func numberedTail(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
