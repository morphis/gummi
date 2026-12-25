// Package sessionmint owns the one recipe for minting a new session in the
// workspace from a free-form description: split the description, slugify
// the title, mint the next sequence number, build the domain.Session and
// persist it.
//
// Every caller mints through it: the workspace's form and the web face's
// POST /api/sessions, a follow-up filed from a finished session, a schedule's
// fire, and a session starting one of its own. sessionmint knows nothing
// about any of them; it takes an Input describing exactly the decisions a
// mint needs.
//
// The workflow kinds (feature, bug, research, goal) are no longer
// minted: a row of one in an old database is read, never made.
package sessionmint

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/state"
)

// Input describes one session to mint. It is deliberately shaped around what
// the mint recipe itself needs to make its decisions, not around either
// caller's own option struct — driver.Options carries run-loop concerns
// (timeouts, autonomy, verbosity) that have nothing to do with minting,
// and a future MCP-only concern should land here, not leak the other way.
//
// Every field is a plain value or a single callback; sessionmint holds no
// reference to an *engine.Engine or a *driver.Driver; wiring those in
// would immediately create the import cycle this package exists to avoid.
type Input struct {
	// Dispatch, when set, is the dispatch minting this session: the session
	// and the dispatch record (its Session set to the new id) are written in
	// one transaction, so a crash leaves both or neither.
	Dispatch *state.Dispatch
	// Description is the free-form input text: its first line is the
	// title (domain.SplitFreeform), and the whole of it is the session's
	// opening turn, which the caller sends.
	Description string
	// Title is the name a person gave the session before it started; empty
	// takes it from Description's first line. A titled session keeps the
	// words it was opened with as its one-liner.
	Title string
	// Envelope is the session's credit budget ceiling.
	Envelope int
	// SessionBackend, SessionModel and SessionEffort are the agent, model and
	// reasoning effort a freeform session's conversation runs on (DESIGN §19.8);
	// empty backend/model is the workspace's default agent, empty effort is the
	// model's default.
	SessionBackend string
	SessionModel   string
	SessionEffort  string
	// ExternalRef is an optional external correlation id (e.g. a GitHub
	// issue reference), persisted as Feature.ExternalRef and echoed by
	// callers that track it.
	ExternalRef string
	// FoundBy records the session that filed this one: a finished session whose
	// follow-up this is. Provenance only — it blocks and schedules nothing.
	FoundBy domain.SessionID
}

// Mint validates in, mints the next sequence number, builds the
// domain.Session and persists it. It does not start the session's conversation:
// callers that want it running own that decision.
func Mint(ctx context.Context, store *state.Store, ws state.Workspace, in Input) (domain.Session, error) {
	// The team commands (DESIGN §3x, §3y): a person opening a session with
	// "/swarm <task>" or "/teamwork <goal>" — or an agent, a driver or a
	// schedule doing the same — mints that session as its swarm's
	// coordinator or its teamwork's Sentinel. The row is written here, at
	// the one mint everything mints through, so the session spawns with its
	// tools already in hand. The opening turn keeps the words the person
	// typed; the title reads the task without the command.
	task := in.Description
	command := ""
	if cmd, t, ok := openingCommand(in.Description); ok {
		command, task = cmd, t
	} else if cmd, isBare := bareOpening(in.Description); isBare {
		return domain.Session{}, fmt.Errorf("a /%s needs its task in the same breath: /%s <what it is to do>", cmd, cmd)
	} else if t, ok := stripLeadingCommand(in.Description, "grill-me"); ok {
		if t != "" {
			task = t
		} else {
			task = "Grill me"
		}
	}
	title, oneLiner, _ := domain.SplitFreeform(task)
	if named := domain.DeriveTitle(in.Title); named != "" && named != title {
		if oneLiner == "" {
			oneLiner = title
		}
		title = named
	}
	slug, err := domain.Slugify(title)
	if err != nil {
		return domain.Session{}, err
	}
	num, err := store.MintSessionNum(ctx, ws.SeqFile())
	if err != nil {
		return domain.Session{}, err
	}
	id, err := domain.NewID(domain.KindFreeform, num)
	if err != nil {
		return domain.Session{}, err
	}
	now := time.Now()
	f := domain.Session{
		ID: id, Num: num, Kind: domain.KindFreeform, Title: title, OneLiner: oneLiner,
		Slug: slug, Stage: domain.StageOpen,
		Budget:         domain.Budget{Envelope: in.Envelope},
		SessionBackend: in.SessionBackend, SessionModel: in.SessionModel, SessionEffort: in.SessionEffort,
		ExternalRef: in.ExternalRef, CreatedAt: now, UpdatedAt: now,
		FoundBy: in.FoundBy,
	}
	// A session has no artifact to seed: its description is the opening
	// turn of its session and its thread is the record.
	if in.Dispatch != nil {
		// The dispatch makes the session a hidden child of the session
		// that started it: no session starts another, so a child carries
		// no agent tools and no allowance — the flag every gate reads is
		// the child link, not the dispatch row.
		f.Child = domain.ChildLink{Of: in.Dispatch.Agent, Seq: 1}
		if err := store.CreateDispatchedSession(ctx, &f, *in.Dispatch); err != nil {
			return domain.Session{}, err
		}
		return f, rowForOpening(ctx, store, f.ID, command)
	}
	if err := store.CreateSession(ctx, &f); err != nil {
		return domain.Session{}, err
	}
	if err := rowForOpening(ctx, store, f.ID, command); err != nil {
		return domain.Session{}, err
	}
	return f, nil
}

// OpeningCommand reports the team command a mint's opening line starts with
// ("swarm" or "teamwork"), or "" when it starts with neither (or has no task).
func OpeningCommand(description string) string {
	cmd, _, _ := openingCommand(description)
	return cmd
}

// openingCommand reports the team command a mint's opening line starts
// with, and the task behind it: "/swarm" mints a swarm's coordinator,
// "/teamwork" a teamwork's Sentinel. ok is false for a line that starts
// with neither. A bare "/swarm" or "/teamwork" is refused by the mint: the
// task comes in the same breath, the way the commands are meant to be
// typed.
func openingCommand(description string) (command, task string, ok bool) {
	d := strings.TrimSpace(description)
	for _, cmd := range []string{"teamwork", "swarm"} {
		if rest, is := strings.CutPrefix(d, "/"+cmd); is {
			task := strings.TrimSpace(rest)
			if task == "" {
				return "", "", false
			}
			return cmd, task, true
		}
	}
	return "", "", false
}

// bareOpening reports the team command a mint's opening line names with no
// task behind it.
func bareOpening(description string) (string, bool) {
	d := strings.TrimSpace(description)
	if d == "/swarm" {
		return "swarm", true
	}
	if d == "/teamwork" {
		return "teamwork", true
	}
	return "", false
}

// stripLeadingCommand strips a leading "/<name>" (case-insensitive, followed
// by whitespace or end of string) from description and returns the trimmed
// remainder, so a session minted with "/grill-me <topic>" is titled by its
// topic rather than the command word.
func stripLeadingCommand(description, name string) (string, bool) {
	d := strings.TrimSpace(description)
	prefix := "/" + name
	if len(d) < len(prefix) || !strings.EqualFold(d[:len(prefix)], prefix) {
		return "", false
	}
	rest := d[len(prefix):]
	if rest != "" && rest[0] != ' ' && rest[0] != '\t' && rest[0] != '\n' && rest[0] != '\r' {
		return "", false
	}
	return strings.TrimSpace(rest), true
}

// rowForOpening records the row a team command's mint coordinates: a swarm
// for "/swarm", a teamwork in its scoping phase for "/teamwork". The row
// must exist before the session's first spawn, which is where its tools are
// decided, so a failure here fails the mint: a session told to coordinate
// with nothing behind it would spend its first turn finding out it cannot.
func rowForOpening(ctx context.Context, store *state.Store, id domain.SessionID, command string) error {
	if command == "" {
		return nil
	}
	if command == "swarm" {
		return store.CreateSwarm(ctx, domain.Swarm{
			ID:          domain.SwarmID(id),
			Coordinator: id,
			CreatedAt:   time.Now(),
		})
	}
	return store.CreateTeamwork(ctx, domain.Teamwork{
		ID:        domain.TeamworkID(id),
		Sentinel:  id,
		CreatedAt: time.Now(),
	})
}
