package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/morphis/gummi/internal/domain"
)

// SetMayStartSessions records a person's standing allowance for the agent
// id to start sessions in their repositories (DESIGN §29), or takes it
// back. A session is created with it on (insertSession); this is how a
// person turns it off, or on again. Only a person's face calls it; no agent
// reaches it.
func (s *Store) SetMayStartSessions(ctx context.Context, id domain.SessionID, allow bool) error {
	res, err := s.db.ExecContext(ctx, `UPDATE sessions SET may_start_sessions = ? WHERE id = ?`, allow, string(id))
	if err != nil {
		return fmt.Errorf("setting the session allowance for %s: %w", id, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("setting the session allowance for %s: %w", id, sql.ErrNoRows)
	}
	return nil
}

// MayStartSessions reports whether a person allowed the agent id to start
// sessions. A session with no row reads false.
func (s *Store) MayStartSessions(ctx context.Context, id domain.SessionID) (bool, error) {
	var allow bool
	err := s.db.QueryRowContext(ctx, `SELECT may_start_sessions FROM sessions WHERE id = ?`, string(id)).Scan(&allow)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("reading the session allowance for %s: %w", id, err)
	}
	return allow, nil
}

// SessionStarters lists every session a person allowed to start sessions, in
// one query: what the workspace reads so a refresh is not a query per session.
func (s *Store) SessionStarters(ctx context.Context) (map[domain.SessionID]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM sessions WHERE may_start_sessions != 0`)
	if err != nil {
		return nil, fmt.Errorf("listing session starters: %w", err)
	}
	defer rows.Close()
	out := map[domain.SessionID]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[domain.SessionID(id)] = true
	}
	return out, rows.Err()
}
