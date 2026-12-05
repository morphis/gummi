package state

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/morphis/gummi/internal/domain"
	_ "modernc.org/sqlite"
)

func TestInitCreatesSkeleton(t *testing.T) {
	root := t.TempDir()
	w, err := Init(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{w.GummiDir(), w.StateDir()} {
		fi, err := os.Stat(dir)
		if err != nil || !fi.IsDir() {
			t.Errorf("missing dir %s (err=%v)", dir, err)
		}
	}
	if fi, err := os.Stat(w.StateDir()); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("state dir perms = %v, want 0700 (err=%v)", fi.Mode().Perm(), err)
	}
	ignore, err := os.ReadFile(filepath.Join(w.GummiDir(), ".gitignore"))
	if err != nil {
		t.Fatalf("no .gummi/.gitignore: %v", err)
	}
	if !strings.Contains(string(ignore), "\n*\n") {
		t.Errorf(".gummi/.gitignore = %q, want it to ignore everything", ignore)
	}
	seq, err := os.ReadFile(w.SeqFile())
	if err != nil || string(seq) != "0\n" {
		t.Errorf("seq file = %q, err=%v; want \"0\\n\"", seq, err)
	}
}

func TestInitIdempotent(t *testing.T) {
	root := t.TempDir()
	w, err := Init(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(w.SeqFile(), []byte("41\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Init(root); err != nil {
		t.Fatalf("second Init: %v", err)
	}
	seq, _ := os.ReadFile(w.SeqFile())
	if string(seq) != "41\n" {
		t.Errorf("re-init clobbered seq: %q", seq)
	}
}

func TestInitRefusesSymlinkedState(t *testing.T) {
	root := t.TempDir()
	elsewhere := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".gummi"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, filepath.Join(root, ".gummi", "state")); err != nil {
		t.Fatal(err)
	}
	if _, err := Init(root); err == nil {
		t.Fatal("Init accepted a symlinked state dir")
	}
}

func TestOpenRequiresInit(t *testing.T) {
	if _, err := Open(t.TempDir()); err == nil {
		t.Fatal("Open without init: want error")
	}
	root := t.TempDir()
	if _, err := Init(root); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(root); err != nil {
		t.Fatalf("Open after init: %v", err)
	}
}

func TestNextSeqSequential(t *testing.T) {
	root := t.TempDir()
	w, err := Init(root)
	if err != nil {
		t.Fatal(err)
	}
	for want := 1; want <= 3; want++ {
		got, err := NextSeq(w.SeqFile())
		if err != nil || got != want {
			t.Fatalf("NextSeq = %d, %v; want %d", got, err, want)
		}
	}
}

func TestNextSeqConcurrent(t *testing.T) {
	root := t.TempDir()
	w, err := Init(root)
	if err != nil {
		t.Fatal(err)
	}
	const n = 20
	var mu sync.Mutex
	seen := map[int]bool{}
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, err := NextSeq(w.SeqFile())
			if err != nil {
				errs <- err
				return
			}
			mu.Lock()
			defer mu.Unlock()
			if seen[v] {
				errs <- errors.New("duplicate seq value")
				return
			}
			seen[v] = true
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if len(seen) != n {
		t.Fatalf("got %d unique values, want %d", len(seen), n)
	}
}

func TestNextSeqCorruptCounter(t *testing.T) {
	root := t.TempDir()
	w, err := Init(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(w.SeqFile(), []byte("not-a-number"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NextSeq(w.SeqFile()); err == nil {
		t.Fatal("corrupt counter accepted")
	}
}

func TestNextSeqStaleLock(t *testing.T) {
	root := t.TempDir()
	w, err := Init(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(w.SeqFile()+".lock", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = NextSeq(w.SeqFile())
	if err == nil {
		t.Fatal("want deterministic error while lock is held")
	}
}

func openStore(t *testing.T) *Store {
	t.Helper()
	w, err := Init(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s, err := OpenStore(w.DBFile())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func feat(num int, title string) *domain.Session {
	id, _ := domain.NewID(domain.KindFeature, num)
	slug, _ := domain.Slugify(title)
	now := time.Now().UTC()
	return &domain.Session{
		ID: id, Num: num, Title: title, Slug: slug,
		Stage:     domain.StageTodo,
		CreatedAt: now, UpdatedAt: now,
	}
}

func TestStoreCRUD(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()

	f := feat(1, "Dark mode")
	f.OneLiner = "a toggle"
	f.Budget = domain.Budget{Envelope: 300}
	if err := s.CreateSession(ctx, f); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateSession(ctx, f); err == nil {
		t.Fatal("duplicate ID accepted")
	}

	got, err := s.GetSession(ctx, f.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "Dark mode" || got.OneLiner != "a toggle" || got.Budget.Envelope != 300 ||
		got.Stage != domain.StageTodo {
		t.Errorf("round-trip mismatch: %+v", got)
	}
	if got.CreatedAt.IsZero() || !got.CreatedAt.Equal(f.CreatedAt) {
		t.Errorf("created_at mismatch: %v vs %v", got.CreatedAt, f.CreatedAt)
	}

	got.Title = "Dark mode toggle"
	if err := s.UpdateSession(ctx, &got); err != nil {
		t.Fatal(err)
	}
	got2, err := s.GetSession(ctx, f.ID)
	if err != nil || got2.Title != "Dark mode toggle" {
		t.Fatalf("update lost: %+v err=%v", got2, err)
	}

	// stage changes must be rejected outside CloseSession
	got2.Stage = domain.StageImplement
	if err := s.UpdateSession(ctx, &got2); err == nil {
		t.Fatal("UpdateFeature accepted a stage change")
	}

	if err := s.CreateSession(ctx, feat(2, "CSV export")); err != nil {
		t.Fatal(err)
	}
	list, err := s.ListSessions(ctx)
	if err != nil || len(list) != 2 || list[0].Num != 1 || list[1].Num != 2 {
		t.Fatalf("list = %+v, err=%v", list, err)
	}

	if err := s.DeleteSession(ctx, f.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetSession(ctx, f.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after delete: err=%v, want ErrNotFound", err)
	}
	if err := s.DeleteSession(ctx, f.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("double delete: err=%v, want ErrNotFound", err)
	}
}

func TestMintSessionNumSkipsUsedNumbers(t *testing.T) {
	w, err := Init(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s, err := OpenStore(w.DBFile())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()

	// mint normally
	n, err := s.MintSessionNum(ctx, w.SeqFile())
	if err != nil || n != 1 {
		t.Fatalf("first mint = %d, %v; want 1", n, err)
	}
	if err := s.CreateSession(ctx, feat(1, "First")); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateSession(ctx, feat(2, "Second")); err != nil {
		t.Fatal(err)
	}

	// simulate a merge rewinding the committed counter below used nums
	if err := os.WriteFile(w.SeqFile(), []byte("0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	n, err = s.MintSessionNum(ctx, w.SeqFile())
	if err != nil || n != 3 {
		t.Fatalf("mint after rewind = %d, %v; want 3 (skipping used 1 and 2)", n, err)
	}
}

func TestStoreRejectsCorruptRow(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	if err := s.CreateSession(ctx, feat(1, "Fine")); err != nil {
		t.Fatal(err)
	}
	// corrupt the slug behind the store's back
	if _, err := s.db.ExecContext(ctx,
		`UPDATE sessions SET slug='../../etc' WHERE num=1`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetSession(ctx, "FD-001"); err == nil {
		t.Fatal("corrupt slug row loaded without error")
	}
}

func TestStorePersistsAcrossReopen(t *testing.T) {
	w, err := Init(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s, err := OpenStore(w.DBFile())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := s.CreateSession(ctx, feat(1, "Persist me")); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	s2, err := OpenStore(w.DBFile())
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	list, err := s2.ListSessions(ctx)
	if err != nil || len(list) != 1 || list[0].Title != "Persist me" {
		t.Fatalf("reopen lost data: %+v, err=%v", list, err)
	}
}

// TestMigrations verifies the additive severity column exists, survives
// a reopen (severity persisted through a round trip), and that opening
// the store twice is idempotent (the ALTER TABLE duplicate-column error
// is swallowed).
func TestMigrations(t *testing.T) {
	w, err := Init(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// Open twice up front to exercise the migration path twice — the
	// second open must not choke on the already-present column.
	s1, err := OpenStore(w.DBFile())
	if err != nil {
		t.Fatal(err)
	}
	s2, err := OpenStore(w.DBFile())
	if err != nil {
		t.Fatal(err)
	}
	defer s1.Close()
	defer s2.Close()

	// The severity column exists in the schema after migration.
	db, err := sql.Open("sqlite", w.DBFile())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	var n int
	if err := db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM pragma_table_info('sessions') WHERE name='severity'`,
	).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("severity column missing from features schema (count=%d)", n)
	}

	id, _ := domain.NewID(domain.KindBug, 1)
	f := feat(1, "Severe bug")
	f.ID = id
	f.Kind = domain.KindBug
	f.Severity = domain.SeverityCritical
	if err := s1.CreateSession(ctx, f); err != nil {
		t.Fatal(err)
	}

	// Severity survives a fresh open.
	s3, err := OpenStore(w.DBFile())
	if err != nil {
		t.Fatal(err)
	}
	defer s3.Close()
	got, err := s3.GetSession(ctx, f.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Severity != domain.SeverityCritical {
		t.Errorf("severity = %q, want %q after reopen", got.Severity, domain.SeverityCritical)
	}

	// The sessions flavor column exists after migration and round-trips a
	// session's pass identity through a fresh open.
	var fn int
	if err := db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM pragma_table_info('conversations') WHERE name='flavor'`,
	).Scan(&fn); err != nil {
		t.Fatal(err)
	}
	if fn != 1 {
		t.Fatalf("flavor column missing from sessions schema (count=%d)", fn)
	}
	if err := s3.SaveConversation(ctx, ConversationSnapshot{
		Session: f.ID, Stage: f.Stage, Role: "implementer",
		Flavor: "rebase", State: "done",
	}); err != nil {
		t.Fatal(err)
	}
	snaps, err := s3.LoadConversations(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(snaps) != 1 || snaps[0].Flavor != "rebase" {
		t.Errorf("restored sessions = %+v, want one rebase-flavored session", snaps)
	}
}

// TestFreshSchemaCoversWrites locks in the invariant that a fresh
// database's features table contains every column the store reads back.
// If a future column is added to featureCols but not to CREATE TABLE (or
// vice versa), the written set and the real schema diverge and this test
// fails.
//
// The database is built from the base schema constant alone - the
// migration ALTERs are deliberately skipped - so the assertion proves the
// CREATE TABLE block covers every written column. OpenStore's
// migration-path coverage is TestOldSchemaStillOpens' job; running the
// ALTERs here would let a column that exists only via a migration slip
// past (the drift FD-048 exists to prevent).
func TestFreshSchemaCoversWrites(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.ExecContext(ctx, schema); err != nil {
		t.Fatalf("building base schema: %v", err)
	}

	written := writtenSessionColumns()
	rows, err := db.QueryContext(ctx, `SELECT name FROM pragma_table_info('sessions')`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	present := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		present[name] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	var missing []string
	for name := range written {
		if !present[name] {
			missing = append(missing, name)
		}
	}
	if len(missing) != 0 {
		t.Errorf("fresh features schema missing %d written column(s): %v", len(missing), missing)
	}
}

// TestOldSchemaStillOpens hand-builds a database using the
// pre-reconciliation features table (no severity/plan_rounds/review_rounds,
// but with budget_spent), then opens the store over it. It must open
// cleanly (the ALTERs backfill the three new columns with their defaults),
// create and round-trip a feature, and leave budget_spent at its 0
// default — proving the Budget.Spent removal broke nothing and old
// databases are unharmed.
func TestOldSchemaStillOpens(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "state.db")

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(context.Background(), `CREATE TABLE sessions (
		id              TEXT PRIMARY KEY,
		num             INTEGER NOT NULL UNIQUE,
		title           TEXT NOT NULL,
		one_liner       TEXT NOT NULL DEFAULT '',
		slug            TEXT NOT NULL,
		stage           TEXT NOT NULL,
		skip_brainstorm INTEGER NOT NULL DEFAULT 0,
		skip_plan       INTEGER NOT NULL DEFAULT 0,
		profile         TEXT NOT NULL DEFAULT '',
		budget_envelope INTEGER NOT NULL DEFAULT 0,
		budget_spent    INTEGER NOT NULL DEFAULT 0,
		spend_credits   REAL NOT NULL DEFAULT 0,
		spend_est       REAL NOT NULL DEFAULT 0,
		spend_in        INTEGER NOT NULL DEFAULT 0,
		spend_out       INTEGER NOT NULL DEFAULT 0,
		created_at      TEXT NOT NULL,
		updated_at      TEXT NOT NULL,
		kind            TEXT NOT NULL DEFAULT 'feature',
		external_ref    TEXT NOT NULL DEFAULT '',
		skip_triage     INTEGER NOT NULL DEFAULT 0,
		skip_diagnose   INTEGER NOT NULL DEFAULT 0,
		quick           INTEGER NOT NULL DEFAULT 0,
		verified_at     TEXT NOT NULL DEFAULT '',
		gate_approval   TEXT NOT NULL DEFAULT '',
		fork_point      TEXT NOT NULL DEFAULT ''
	);`); err != nil {
		db.Close()
		t.Fatal(err)
	}
	db.Close()

	s, err := OpenStore(dbPath)
	if err != nil {
		t.Fatalf("open over old schema: %v", err)
	}
	defer s.Close()

	ctx := context.Background()
	f := feat(1, "Old DB feature")
	if err := s.CreateSession(ctx, f); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetSession(ctx, f.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "Old DB feature" {
		t.Errorf("round-trip title = %q", got.Title)
	}

	var severity, budgetSpent string
	if err := s.db.QueryRowContext(ctx,
		`SELECT severity, budget_spent FROM sessions WHERE id = ?`,
		string(f.ID)).Scan(&severity, &budgetSpent); err != nil {
		t.Fatal(err)
	}
	if severity != "" {
		t.Errorf("backfilled default severity = %q, want empty", severity)
	}
	if budgetSpent != "0" {
		t.Errorf("budget_spent = %q, want 0", budgetSpent)
	}
	if planRounds, err := s.Rounds(ctx, f.ID, domain.RoundKindPlan); err != nil || planRounds != 0 {
		t.Errorf("Rounds(plan) = %d, %v; want 0", planRounds, err)
	}
	if reviewRounds, err := s.Rounds(ctx, f.ID, domain.RoundKindReview); err != nil || reviewRounds != 0 {
		t.Errorf("Rounds(review) = %d, %v; want 0", reviewRounds, err)
	}
}

// TestCardEventsSchemaFreshAndMigratedMatch proves the card_events table
// (a brand-new table, unlike the columns TestOldSchemaStillOpens covers)
// ends up identical whether it comes from a fresh database built off the
// schema const alone, or from OpenStore applying that same schema const
// (CREATE TABLE IF NOT EXISTS) to a pre-existing database that predates
// card_events entirely. Both paths run the identical CREATE TABLE
// statement, so this is really pinning that invariant down, not testing
// two different code paths — the point is to fail loudly if a future
// change ever moves card_events into the migrations list instead
// (which would make it silently absent from a pre-existing database
// that already ran a stale migrations list up to some earlier point,
// since migrations are one-shot ADD COLUMNs, not idempotent creates).
func TestSessionEventsSchemaFreshAndMigratedMatch(t *testing.T) {
	ctx := context.Background()

	// Fresh: base schema const only, same shape as TestFreshSchemaCoversWrites.
	freshDB, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "fresh.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer freshDB.Close()
	if _, err := freshDB.ExecContext(ctx, schema); err != nil {
		t.Fatalf("building base schema: %v", err)
	}
	freshCols := tableColumns(t, freshDB, "session_events")

	// Migrated: a hand-built pre-existing database with no card_events
	// table at all (following TestOldSchemaStillOpens' pattern), opened
	// through the real OpenStore.
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "old.db")
	oldDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	// Same pre-reconciliation features table TestOldSchemaStillOpens
	// hand-builds: it already includes every column the schema const's
	// CREATE INDEX statements reference (e.g. external_ref), which a
	// truly minimal table would not, so it opens cleanly through the
	// real migration path.
	if _, err := oldDB.ExecContext(ctx, `CREATE TABLE sessions (
		id              TEXT PRIMARY KEY,
		num             INTEGER NOT NULL UNIQUE,
		title           TEXT NOT NULL,
		one_liner       TEXT NOT NULL DEFAULT '',
		slug            TEXT NOT NULL,
		stage           TEXT NOT NULL,
		skip_brainstorm INTEGER NOT NULL DEFAULT 0,
		skip_plan       INTEGER NOT NULL DEFAULT 0,
		profile         TEXT NOT NULL DEFAULT '',
		budget_envelope INTEGER NOT NULL DEFAULT 0,
		budget_spent    INTEGER NOT NULL DEFAULT 0,
		spend_credits   REAL NOT NULL DEFAULT 0,
		spend_est       REAL NOT NULL DEFAULT 0,
		spend_in        INTEGER NOT NULL DEFAULT 0,
		spend_out       INTEGER NOT NULL DEFAULT 0,
		created_at      TEXT NOT NULL,
		updated_at      TEXT NOT NULL,
		kind            TEXT NOT NULL DEFAULT 'feature',
		external_ref    TEXT NOT NULL DEFAULT '',
		skip_triage     INTEGER NOT NULL DEFAULT 0,
		skip_diagnose   INTEGER NOT NULL DEFAULT 0,
		quick           INTEGER NOT NULL DEFAULT 0,
		verified_at     TEXT NOT NULL DEFAULT '',
		gate_approval   TEXT NOT NULL DEFAULT '',
		fork_point      TEXT NOT NULL DEFAULT ''
	);`); err != nil {
		oldDB.Close()
		t.Fatal(err)
	}
	oldDB.Close()

	s, err := OpenStore(dbPath)
	if err != nil {
		t.Fatalf("open over pre-session_events schema: %v", err)
	}
	defer s.Close()
	migratedCols := tableColumns(t, s.db, "session_events")

	if len(freshCols) == 0 {
		t.Fatal("fresh schema has no session_events columns at all")
	}
	if !equalStringSets(freshCols, migratedCols) {
		t.Errorf("session_events columns differ:\n  fresh:    %v\n  migrated: %v", freshCols, migratedCols)
	}
}

// tableColumns returns a table's column names via pragma_table_info.
func tableColumns(t *testing.T, db *sql.DB, table string) []string {
	t.Helper()
	rows, err := db.QueryContext(context.Background(),
		`SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var cols []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		cols = append(cols, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	sort.Strings(cols)
	return cols
}

func equalStringSets(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// TestSessionStartedAtRoundTrip: a session's started_at survives a
// SaveConversation/LoadConversations round trip, the same way Flavor and Verdict do.
func TestSessionStartedAtRoundTrip(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	f := feat(1, "Started at")
	if err := s.CreateSession(ctx, f); err != nil {
		t.Fatal(err)
	}

	started := time.Now().UTC().Format(timeFmt)
	if err := s.SaveConversation(ctx, ConversationSnapshot{
		Session: f.ID, Stage: f.Stage, Role: "implementer",
		State: "running", StartedAt: started,
	}); err != nil {
		t.Fatal(err)
	}

	snaps, err := s.LoadConversations(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(snaps) != 1 {
		t.Fatalf("LoadConversations returned %d snapshots, want 1", len(snaps))
	}
	if snaps[0].StartedAt != started {
		t.Errorf("StartedAt = %q, want %q", snaps[0].StartedAt, started)
	}
}

// TestSessionMessageImagesRoundTrip: a user turn's attachment refs survive
// a SaveConversation/LoadConversations round trip alongside the message they were
// sent with.
func TestSessionMessageImagesRoundTrip(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	f := feat(1, "Images round trip")
	if err := s.CreateSession(ctx, f); err != nil {
		t.Fatal(err)
	}

	refs := []AttachmentRef{
		{ID: "abc123", Name: "shot.png", MediaType: "image/png", Size: 42},
		{ID: "def456", Name: "another.jpg", MediaType: "image/jpeg", Size: 7},
	}
	if err := s.SaveConversation(ctx, ConversationSnapshot{
		Session: f.ID, Stage: f.Stage, Role: "implementer", State: "running",
		Transcript: []ConversationMessage{
			{Author: "user", Content: "look at these", Images: refs},
			{Author: "assistant", Content: "ok"},
		},
	}); err != nil {
		t.Fatal(err)
	}

	snaps, err := s.LoadConversations(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(snaps) != 1 || len(snaps[0].Transcript) != 2 {
		t.Fatalf("LoadConversations = %+v, want one session with two messages", snaps)
	}
	got := snaps[0].Transcript[0].Images
	if len(got) != 2 || got[0] != refs[0] || got[1] != refs[1] {
		t.Errorf("Images = %+v, want %+v", got, refs)
	}
	if len(snaps[0].Transcript[1].Images) != 0 {
		t.Errorf("assistant message Images = %+v, want none", snaps[0].Transcript[1].Images)
	}
}

// TestSessionMessageStampAndAuthorRoundTrip: when a turn was written and
// who typed it survive a save and load, and a turn with neither stays
// without them — a restored thread places its runs by them.
func TestSessionMessageStampAndAuthorRoundTrip(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	f := feat(1, "Stamps round trip")
	if err := s.CreateSession(ctx, f); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 10, 23, 4, 9, 1, 500, time.UTC)
	if err := s.SaveConversation(ctx, ConversationSnapshot{
		Session: f.ID, Stage: f.Stage, Role: "implementer", State: "running",
		Transcript: []ConversationMessage{
			{Author: "user", Content: "Run 1 has reported.", At: at, By: "workflow"},
			{Author: "assistant", Content: "ok"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	snaps, err := s.LoadConversations(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(snaps) != 1 || len(snaps[0].Transcript) != 2 {
		t.Fatalf("LoadConversations = %+v", snaps)
	}
	if m := snaps[0].Transcript[0]; !m.At.Equal(at) || m.By != "workflow" {
		t.Errorf("the stamped turn came back as %v by %q", m.At, m.By)
	}
	if m := snaps[0].Transcript[1]; !m.At.IsZero() || m.By != "" {
		t.Errorf("the unstamped turn came back as %v by %q", m.At, m.By)
	}
}

// TestSessionMessageLegacyRowHasNoImages: a row written before the images
// column existed (empty string, the migration's default) decodes to no
// images rather than an error.
func TestSessionMessageLegacyRowHasNoImages(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	f := feat(1, "Legacy row")
	if err := s.CreateSession(ctx, f); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveConversation(ctx, ConversationSnapshot{
		Session: f.ID, Stage: f.Stage, Role: "implementer", State: "running",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO conversation_messages (session_id, ord, author, content, tool_status, tool_output, answered_by)
		VALUES (?,?,?,?,?,?,?)`,
		string(f.ID), 0, "user", "an old turn", "", "", ""); err != nil {
		t.Fatal(err)
	}

	msgs, err := s.loadMessages(ctx, f.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 {
		t.Fatalf("loadMessages = %+v, want one message", msgs)
	}
	if len(msgs[0].Images) != 0 {
		t.Errorf("legacy row Images = %+v, want none", msgs[0].Images)
	}
}

// writtenSessionColumns returns the set of session columns the store
// reads back (the SELECT list of sessionCols), keyed by name. It is the
// anti-drift guard for the schema: a fresh database's CREATE TABLE must
// cover every column here, or a column the code writes would be missing
// from the base schema.
func writtenSessionColumns() map[string]bool {
	cols := map[string]bool{}
	for _, c := range strings.Split(strings.ReplaceAll(sessionCols, "\n", " "), ",") {
		name := strings.TrimSpace(c)
		if name != "" {
			cols[name] = true
		}
	}
	return cols
}
