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
	"errors"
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
	// The swarm command (DESIGN §3x): a person opening a session with
	// "/swarm <task>" — or an agent, a driver or a schedule doing the same
	// — mints that session as its swarm's coordinator. The swarm's row is
	// written here, at the one mint everything mints through, so the
	// session spawns with its board tools already in hand. The opening
	// turn keeps the words the person typed; the title reads the task
	// without the command.
	task := in.Description
	if t, ok := swarmTask(in.Description); ok {
		task = t
	} else if strings.HasPrefix(strings.TrimSpace(in.Description), "/swarm") {
		return domain.Session{}, errors.New("a /swarm needs its task in the same breath: /swarm <what the swarm is to do>")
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
		return f, swarmForMint(ctx, store, f.ID, in.Description)
	}
	if err := store.CreateSession(ctx, &f); err != nil {
		return domain.Session{}, err
	}
	if err := swarmForMint(ctx, store, f.ID, in.Description); err != nil {
		return domain.Session{}, err
	}
	return f, nil
}

// swarmTask reports the task text behind a mint's "/swarm <task>" opening
// line; ok is false for a description that starts with anything else. A
// bare "/swarm" is refused by the mint: the task comes in the same breath,
// the way the command is meant to be typed.
func swarmTask(description string) (string, bool) {
	d := strings.TrimSpace(description)
	rest, ok := strings.CutPrefix(d, "/swarm")
	if !ok {
		return "", false
	}
	task := strings.TrimSpace(rest)
	if task == "" {
		return "", false
	}
	return task, true
}

// swarmForMint records the swarm a "/swarm" mint coordinates. The row must
// exist before the session's first spawn, which is where its board tools
// are decided, so a failure here fails the mint: a session told to
// coordinate with no board behind it would spend its first turn finding out
// it cannot.
func swarmForMint(ctx context.Context, store *state.Store, id domain.SessionID, description string) error {
	if _, ok := swarmTask(description); !ok {
		return nil
	}
	return store.CreateSwarm(ctx, domain.Swarm{
		ID:          domain.SwarmID(id),
		Coordinator: id,
		CreatedAt:   time.Now(),
	})
}
