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
	// ChannelID and RootMessageID link a thread session to its channel and root
	// channel message (DESIGN §34).
	ChannelID     domain.ChannelID
	RootMessageID int64
}

// Mint validates in, mints the next sequence number, builds the
// domain.Session and persists it. It does not start the session's conversation:
// callers that want it running own that decision.
func Mint(ctx context.Context, store *state.Store, ws state.Workspace, in Input) (domain.Session, error) {
	title, oneLiner, _ := domain.SplitFreeform(in.Description)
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
		FoundBy:       in.FoundBy,
		ChannelID:     in.ChannelID,
		RootMessageID: in.RootMessageID,
	}
	// A session has no artifact to seed: its description is the opening
	// turn of its session and its thread is the record.
	if in.Dispatch != nil {
		if err := store.CreateDispatchedSession(ctx, &f, *in.Dispatch); err != nil {
			return domain.Session{}, err
		}
		return f, nil
	}
	if err := store.CreateSession(ctx, &f); err != nil {
		return domain.Session{}, err
	}
	return f, nil
}
