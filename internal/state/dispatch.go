package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/morphis/gummi/internal/domain"
)

// Dispatch records that an agent started a session (DESIGN §29): the
// session, the agent that holds it, and the envelope the agent carved out
// of its own pool for it. A row is never removed: the session stays the
// agent's for as long as both exist.
type Dispatch struct {
	Card     domain.FeatureID
	Agent    domain.FeatureID
	Envelope int
	// CreatedAt is when the session was started.
	CreatedAt time.Time
}

// execer is what an insert runs on: the store's database or a transaction.
type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// An old database's rows carry the run and step that dispatched them; a
// new row leaves run_n at 0 and names its own card as the step, so the
// (agent, run, step) index that once kept a step from dispatching twice
// never refuses two sessions of one agent.
const dispatchCols = `card_id, agent_id, envelope, created_at`

// RecordDispatch notes that d.Agent started d.Card.
func (s *Store) RecordDispatch(ctx context.Context, d Dispatch) error {
	return insertDispatch(ctx, s.db, d)
}

func insertDispatch(ctx context.Context, db execer, d Dispatch) error {
	if d.CreatedAt.IsZero() {
		d.CreatedAt = time.Now().UTC()
	}
	_, err := db.ExecContext(ctx,
		`INSERT INTO dispatches (card_id, agent_id, envelope, created_at, run_n, step_path) VALUES (?, ?, ?, ?, 0, ?)`,
		string(d.Card), string(d.Agent), d.Envelope, d.CreatedAt.UTC().Format(timeFmt), string(d.Card))
	if err != nil {
		return fmt.Errorf("recording the dispatch of %s: %w", d.Card, err)
	}
	return nil
}

func scanDispatch(r rowScanner) (Dispatch, error) {
	var d Dispatch
	var card, agent, created string
	if err := r.Scan(&card, &agent, &d.Envelope, &created); err != nil {
		return d, err
	}
	d.Card, d.Agent = domain.FeatureID(card), domain.FeatureID(agent)
	d.CreatedAt, _ = time.Parse(timeFmt, created)
	return d, nil
}

// DispatchOf reads the dispatch that started card; ok is false for a card
// no agent started.
func (s *Store) DispatchOf(ctx context.Context, card domain.FeatureID) (Dispatch, bool, error) {
	d, err := scanDispatch(s.db.QueryRowContext(ctx,
		`SELECT `+dispatchCols+` FROM dispatches WHERE card_id = ?`, string(card)))
	if errors.Is(err, sql.ErrNoRows) {
		return d, false, nil
	}
	return d, err == nil, err
}

// DispatchesByCard reads every dispatch in one query, keyed by the session
// it started: what the board reads so a refresh is not a query per card.
func (s *Store) DispatchesByCard(ctx context.Context) (map[domain.FeatureID]Dispatch, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+dispatchCols+` FROM dispatches`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[domain.FeatureID]Dispatch{}
	for rows.Next() {
		d, err := scanDispatch(rows)
		if err != nil {
			return nil, err
		}
		out[d.Card] = d
	}
	return out, rows.Err()
}

// Dispatched lists the sessions agent started, oldest first.
func (s *Store) Dispatched(ctx context.Context, agent domain.FeatureID) ([]Dispatch, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+dispatchCols+` FROM dispatches WHERE agent_id = ? ORDER BY created_at, card_id`, string(agent))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Dispatch
	for rows.Next() {
		d, err := scanDispatch(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}
