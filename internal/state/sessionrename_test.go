package state

import (
	"context"
	"database/sql"
	"net/url"
	"testing"
	"time"

	"github.com/morphis/gummi/internal/domain"
)

// TestAnOldDatabaseIsRenamedOnOpen: a database written while a session was
// still a feature — its tables features, sessions, session_messages,
// card_events and card_last_seen, its feature_id, card_id, last_card and
// orphan_card columns — opens with every row where today's names read it.
func TestAnOldDatabaseIsRenamedOnOpen(t *testing.T) {
	ctx := context.Background()
	w, err := Init(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s, err := OpenStore(w.DBFile())
	if err != nil {
		t.Fatal(err)
	}
	f := feat(1, "Rename me")
	if err := s.CreateSession(ctx, f); err != nil {
		t.Fatal(err)
	}
	agent := feat(2, "Its agent")
	if err := s.CreateSession(ctx, agent); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	if err := s.SaveConversation(ctx, ConversationSnapshot{
		Session: f.ID, Stage: f.Stage, Role: "implementer", State: "interactive",
		Transcript: []ConversationMessage{{Author: "user", Content: "hello zebra"}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendEvent(ctx, SessionEvent{Session: f.ID, Stage: f.Stage, Kind: "message", At: now, Payload: "{}"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetLastSeen(ctx, f.ID, 7); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordDispatch(ctx, Dispatch{Session: f.ID, Agent: agent.ID, Envelope: 50, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()

	// Put the database back as an older gummi left it.
	db, err := sql.Open("sqlite", "file:"+url.PathEscape(w.DBFile()))
	if err != nil {
		t.Fatal(err)
	}
	idx := indexNames(t, db)
	for _, n := range idx {
		if _, err := db.ExecContext(ctx, `DROP INDEX `+n); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{
		`ALTER TABLE conversation_messages RENAME COLUMN session_id TO feature_id`,
		`ALTER TABLE conversations RENAME COLUMN session_id TO feature_id`,
		`ALTER TABLE session_events RENAME COLUMN session_id TO feature_id`,
		`ALTER TABLE session_last_seen RENAME COLUMN session_id TO feature_id`,
		`ALTER TABLE stage_spend RENAME COLUMN session_id TO feature_id`,
		`ALTER TABLE dispatches RENAME COLUMN session_id TO card_id`,
		`ALTER TABLE schedules RENAME COLUMN last_session TO last_card`,
		`ALTER TABLE schedules RENAME COLUMN orphan_session TO orphan_card`,
		`ALTER TABLE sessions RENAME TO features`,
		`ALTER TABLE conversations RENAME TO sessions`,
		`ALTER TABLE conversation_messages RENAME TO session_messages`,
		`ALTER TABLE session_events RENAME TO card_events`,
		`ALTER TABLE session_last_seen RENAME TO card_last_seen`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	_ = db.Close()

	s, err = OpenStore(w.DBFile())
	if err != nil {
		t.Fatalf("opening the old database: %v", err)
	}
	defer s.Close()
	if got, err := s.GetSession(ctx, f.ID); err != nil || got.Title != "Rename me" {
		t.Fatalf("the session = %+v, %v", got, err)
	}
	convs, err := s.LoadConversations(ctx)
	if err != nil || len(convs) != 1 || len(convs[0].Transcript) != 1 || convs[0].Transcript[0].Content != "hello zebra" {
		t.Fatalf("the conversations = %+v, %v", convs, err)
	}
	if evs, err := s.Events(ctx, f.ID); err != nil || len(evs) != 1 {
		t.Fatalf("the events = %+v, %v", evs, err)
	}
	if seq, err := s.LastSeen(ctx, f.ID); err != nil || seq != 7 {
		t.Fatalf("last seen = %d, %v", seq, err)
	}
	if d, ok, err := s.DispatchOf(ctx, f.ID); err != nil || !ok || d.Agent != agent.ID {
		t.Fatalf("the dispatch = %+v, %v, %v", d, ok, err)
	}
	for _, c := range []struct{ table, col string }{
		{"schedules", "last_session"}, {"schedules", "orphan_session"}, {"stage_spend", "session_id"},
	} {
		var n int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?`, c.table, c.col).Scan(&n); err != nil || n != 1 {
			t.Errorf("%s.%s is not there: %d, %v", c.table, c.col, n, err)
		}
	}
	var old int
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE name IN ('features', 'card_events', 'card_last_seen', 'session_messages')`).Scan(&old)
	if old != 0 {
		t.Errorf("%d old tables are still there", old)
	}
	_ = domain.StageOpen
}

// indexNames lists the database's own indexes (not the automatic ones).
func indexNames(t *testing.T, db *sql.DB) []string {
	t.Helper()
	rows, err := db.QueryContext(context.Background(), `SELECT name FROM sqlite_master WHERE type = 'index' AND sql IS NOT NULL`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var idx []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		idx = append(idx, n)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return idx
}
