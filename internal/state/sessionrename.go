package state

import (
	"context"
	"database/sql"
	"fmt"
)

// renameToSessions moves a database written before a session was called a
// session onto today's names: the session table features becomes sessions,
// the live conversation tables sessions and session_messages become
// conversations and conversation_messages, card_events and card_last_seen
// become session_events and session_last_seen, and every live table's
// feature_id column becomes session_id. It runs before the schema, so the
// schema's CREATE … IF NOT EXISTS finds the renamed tables rather than
// minting empty ones beside them; a database that has no features table
// is already renamed (or new) and is left alone.
//
// The old indexes are dropped rather than renamed: SQLite has no RENAME
// INDEX, and the schema that runs next makes them again under their new
// names. The tables of the removed features keep their names; only their
// feature_id columns move, so the one rename rule holds everywhere.
func renameToSessions(db *sql.DB) error {
	ctx := context.Background()
	var old int
	if err := db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'features'`).Scan(&old); err != nil {
		return err
	}
	if old == 0 {
		return nil
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, idx := range []string{
		"features_external_ref", "features_goal", "features_stack", "features_parent", "features_crew_of",
		"card_events_feature", "card_events_kind", "card_events_dedupe",
		"session_messages_feature", "transitions_feature", "diff_annotations_feature",
	} {
		if _, err := tx.ExecContext(ctx, `DROP INDEX IF EXISTS `+idx); err != nil {
			return fmt.Errorf("dropping index %s: %w", idx, err)
		}
	}
	// sessions first: its name is the one features takes.
	for _, r := range [][2]string{
		{"sessions", "conversations"},
		{"session_messages", "conversation_messages"},
		{"features", "sessions"},
		{"card_events", "session_events"},
		{"card_last_seen", "session_last_seen"},
	} {
		if !hasTable(ctx, tx, r[0]) {
			continue
		}
		if _, err := tx.ExecContext(ctx, `ALTER TABLE `+r[0]+` RENAME TO `+r[1]); err != nil {
			return fmt.Errorf("renaming table %s to %s: %w", r[0], r[1], err)
		}
	}
	cols := []struct{ table, from, to string }{
		{"dispatches", "card_id", "session_id"},
		{"schedules", "last_card", "last_session"},
		{"schedules", "orphan_card", "orphan_session"},
	}
	tables, err := tablesWithColumn(ctx, tx, "feature_id")
	if err != nil {
		return err
	}
	for _, t := range tables {
		cols = append(cols, struct{ table, from, to string }{t, "feature_id", "session_id"})
	}
	for _, c := range cols {
		if !hasColumn(ctx, tx, c.table, c.from) {
			continue
		}
		if _, err := tx.ExecContext(ctx, `ALTER TABLE `+c.table+` RENAME COLUMN `+c.from+` TO `+c.to); err != nil {
			return fmt.Errorf("renaming %s.%s to %s: %w", c.table, c.from, c.to, err)
		}
	}
	return tx.Commit()
}

func hasTable(ctx context.Context, tx *sql.Tx, name string) bool {
	var n int
	_ = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, name).Scan(&n)
	return n > 0
}

func hasColumn(ctx context.Context, tx *sql.Tx, table, col string) bool {
	var n int
	_ = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?`, table, col).Scan(&n)
	return n > 0
}

// tablesWithColumn names every table that has a column called col.
func tablesWithColumn(ctx context.Context, tx *sql.Tx, col string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT m.name FROM sqlite_master m JOIN pragma_table_info(m.name) p
		WHERE m.type = 'table' AND p.name = ?`, col)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}
