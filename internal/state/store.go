package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite" // pure-Go sqlite driver

	"github.com/morphis/gummi/internal/domain"
)

// ErrNotFound is returned when a feature ID has no row.
var ErrNotFound = errors.New("feature not found")

// Store persists features and their transition history in SQLite.
type Store struct {
	db *sql.DB
	// observer, when installed (SetObserver), hears every committed
	// hookable event. It is set once, before the store is handed to any
	// concurrent writer, so it is read without a lock.
	observer Observer
}

const schema = `
CREATE TABLE IF NOT EXISTS sessions (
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
	spend_credit_equivalent INTEGER NOT NULL DEFAULT 0,
	spend_est       REAL NOT NULL DEFAULT 0,
	spend_in        INTEGER NOT NULL DEFAULT 0,
	spend_out       INTEGER NOT NULL DEFAULT 0,
	spend_decompose_credits REAL NOT NULL DEFAULT 0,
	spend_decompose_in      INTEGER NOT NULL DEFAULT 0,
	spend_decompose_out     INTEGER NOT NULL DEFAULT 0,
	created_at      TEXT NOT NULL,
	updated_at      TEXT NOT NULL,
	kind            TEXT NOT NULL DEFAULT 'feature',
	external_ref    TEXT NOT NULL DEFAULT '',
	skip_triage     INTEGER NOT NULL DEFAULT 0,
	skip_diagnose   INTEGER NOT NULL DEFAULT 0,
	quick           INTEGER NOT NULL DEFAULT 0,
	verified_at     TEXT NOT NULL DEFAULT '',
	handed_off_at   TEXT NOT NULL DEFAULT '',
	gate_approval   TEXT NOT NULL DEFAULT '',
	severity        TEXT NOT NULL DEFAULT '',
	fork_point      TEXT NOT NULL DEFAULT '',
	landed_sha      TEXT NOT NULL DEFAULT '',
	commit_draft_fail TEXT NOT NULL DEFAULT '',
	commit_draft    TEXT NOT NULL DEFAULT '',
	commit_draft_sha TEXT NOT NULL DEFAULT '',
	repo            TEXT NOT NULL DEFAULT '',
	pr_repo         TEXT NOT NULL DEFAULT '',
	pr_number       INTEGER NOT NULL DEFAULT 0,
	pr_url          TEXT NOT NULL DEFAULT '',
	pr_head_sha     TEXT NOT NULL DEFAULT '',
	goal_id         TEXT NOT NULL DEFAULT '',
	goal_attached   INTEGER NOT NULL DEFAULT 0,
	goal_dropped_at TEXT NOT NULL DEFAULT '',
	found_by        TEXT NOT NULL DEFAULT '',
	goal_lanes      INTEGER NOT NULL DEFAULT 0,
	goal_reserve    INTEGER NOT NULL DEFAULT 0,
	goal_wrapup_at  TEXT NOT NULL DEFAULT '',
	goal_partial    TEXT NOT NULL DEFAULT '',
	research_mode   TEXT NOT NULL DEFAULT '',
	base            TEXT NOT NULL DEFAULT '',
	branch_scheme   TEXT NOT NULL DEFAULT '',
	branch          TEXT NOT NULL DEFAULT '',
	stack_id        TEXT NOT NULL DEFAULT '',
	stack_pos       INTEGER NOT NULL DEFAULT 0,
	session_backend TEXT NOT NULL DEFAULT '',
	session_model   TEXT NOT NULL DEFAULT '',
	session_effort  TEXT NOT NULL DEFAULT '',
	main_checkout   INTEGER NOT NULL DEFAULT 0,
	home            INTEGER NOT NULL DEFAULT 0,
	verified_rev    TEXT NOT NULL DEFAULT '',
	continued_as    TEXT NOT NULL DEFAULT '',
	parent_id       TEXT NOT NULL DEFAULT '',
	delegate_budget INTEGER NOT NULL DEFAULT 0,
	delegate_all    INTEGER NOT NULL DEFAULT 0,
	crew_of         TEXT NOT NULL DEFAULT '',
	crew_seq        INTEGER NOT NULL DEFAULT 0,
	crew_node       TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS sessions_external_ref ON sessions(external_ref);
-- A crew (DESIGN §24) and its nodes, retired by workflows (§25.2): kept so
-- an old database opens, and read only by the upgrade that stops an open
-- one. The crew's own session is a hidden
-- freeform child of its session (sessions.crew_of); the plan, the
-- approved plan and the open decision are JSON, read back whole.
CREATE TABLE IF NOT EXISTS crews (
	id             TEXT PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE,
	session_id     TEXT NOT NULL,
	seq            INTEGER NOT NULL,
	state          TEXT NOT NULL,
	brief          TEXT NOT NULL DEFAULT '',
	spec_rev       INTEGER NOT NULL DEFAULT 0,
	budget         INTEGER NOT NULL DEFAULT 0,
	approved       TEXT NOT NULL DEFAULT '{}',
	approved_items TEXT NOT NULL DEFAULT '[]',
	plan           TEXT NOT NULL DEFAULT '{}',
	items          TEXT NOT NULL DEFAULT '[]',
	pending        TEXT NOT NULL DEFAULT '',
	wake           TEXT NOT NULL DEFAULT '[]',
	own_spent      REAL NOT NULL DEFAULT 0,
	stopping       INTEGER NOT NULL DEFAULT 0,
	report         TEXT NOT NULL DEFAULT '',
	verified_sha   TEXT NOT NULL DEFAULT '',
	partial        INTEGER NOT NULL DEFAULT 0,
	budget_warned  INTEGER NOT NULL DEFAULT 0,
	out_of_budget  INTEGER NOT NULL DEFAULT 0,
	created_at     TEXT NOT NULL,
	updated_at     TEXT NOT NULL,
	UNIQUE(session_id, seq)
);
CREATE TABLE IF NOT EXISTS crew_nodes (
	crew_id       TEXT NOT NULL REFERENCES crews(id) ON DELETE CASCADE,
	node          TEXT NOT NULL,
	card_id       TEXT NOT NULL DEFAULT '',
	state         TEXT NOT NULL,
	planner_tries INTEGER NOT NULL DEFAULT 0,
	reason        TEXT NOT NULL DEFAULT '',
	reworks       INTEGER NOT NULL DEFAULT 0,
	envelope      INTEGER NOT NULL DEFAULT 0,
	handoff       TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (crew_id, node)
);
CREATE TABLE IF NOT EXISTS crew_preauth (
	session_id TEXT PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE,
	credits    INTEGER NOT NULL DEFAULT 0
);
-- A session's specs (DESIGN §25.3), one per piece of work: n counts from
-- 1 per session, and path is the spec's file relative to the workspace
-- root. A session's spec from before is spec 1, at its old path.
CREATE TABLE IF NOT EXISTS session_specs (
	session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
	n          INTEGER NOT NULL,
	title      TEXT NOT NULL DEFAULT '',
	path       TEXT NOT NULL,
	created_at TEXT NOT NULL,
	PRIMARY KEY (session_id, n)
);
-- Every saved state of a session's spec, numbered per spec (spec_n): a
-- run freezes one, and the Specs tab lists them. A database from before
-- many specs is rebuilt into this shape with every row on spec 1
-- (rebuildSpecRevisions).
CREATE TABLE IF NOT EXISTS spec_revisions (
	session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
	spec_n     INTEGER NOT NULL DEFAULT 1,
	rev        INTEGER NOT NULL,
	content    TEXT NOT NULL,
	by         TEXT NOT NULL DEFAULT '',
	at         TEXT NOT NULL,
	PRIMARY KEY (session_id, spec_n, rev)
);
-- A session's workflow runs (DESIGN §25) and their step instances. The
-- recipe is the copy the person allowed, kept both as its text and as the
-- parsed recipe (JSON) a planner's revision splices into; the inputs,
-- results, steers, the open decision, the judged untils, the onMax
-- answers and the commits made while it ran are JSON, read back whole. A
-- step's session is a hidden child of the session (sessions.crew_of, with
-- crew_seq the run and crew_node the step's path).
CREATE TABLE IF NOT EXISTS workflow_runs (
	session_id     TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
	n              INTEGER NOT NULL,
	recipe_name    TEXT NOT NULL DEFAULT '',
	recipe_yaml    TEXT NOT NULL DEFAULT '',
	recipe         TEXT NOT NULL DEFAULT '{}',
	inputs         TEXT NOT NULL DEFAULT '{}',
	spec_n         INTEGER NOT NULL DEFAULT 0,
	spec_rev       INTEGER NOT NULL DEFAULT 0,
	state          TEXT NOT NULL,
	estimate       INTEGER NOT NULL DEFAULT 0,
	spent          REAL NOT NULL DEFAULT 0,
	start_tree     TEXT NOT NULL DEFAULT '',
	end_tree       TEXT NOT NULL DEFAULT '',
	validated_tree TEXT NOT NULL DEFAULT '',
	results        TEXT NOT NULL DEFAULT '[]',
	report         TEXT NOT NULL DEFAULT '',
	reason         TEXT NOT NULL DEFAULT '',
	stopping       INTEGER NOT NULL DEFAULT 0,
	warned         INTEGER NOT NULL DEFAULT 0,
	out_of_budget  INTEGER NOT NULL DEFAULT 0,
	steers         TEXT NOT NULL DEFAULT '[]',
	pending        TEXT NOT NULL DEFAULT '',
	feedback       TEXT NOT NULL DEFAULT '',
	revision       INTEGER NOT NULL DEFAULT 0,
	created_at     TEXT NOT NULL,
	started_at     TEXT NOT NULL DEFAULT '',
	ended_at       TEXT NOT NULL DEFAULT '',
	updated_at     TEXT NOT NULL,
	start_head     TEXT NOT NULL DEFAULT '',
	until_results  TEXT NOT NULL DEFAULT '{}',
	on_max         TEXT NOT NULL DEFAULT '{}',
	commits        TEXT NOT NULL DEFAULT 'null',
	baseline       TEXT NOT NULL DEFAULT '',
	saved_as       TEXT NOT NULL DEFAULT '',
	start_index    TEXT NOT NULL DEFAULT '',
	active_ms      INTEGER NOT NULL DEFAULT 0,
	resumed_at     TEXT NOT NULL DEFAULT '',
	schedule_id    TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (session_id, n)
);
CREATE TABLE IF NOT EXISTS workflow_steps (
	session_id TEXT NOT NULL,
	run_n      INTEGER NOT NULL,
	path       TEXT NOT NULL,
	step_id    TEXT NOT NULL DEFAULT '',
	card_id    TEXT NOT NULL DEFAULT '',
	role       TEXT NOT NULL DEFAULT '',
	tier       TEXT NOT NULL DEFAULT '', -- the step's profile slot (named for the tier it once held)
	state      TEXT NOT NULL,
	estimate   INTEGER NOT NULL DEFAULT 0,
	allowance  INTEGER NOT NULL DEFAULT 0,
	spent      REAL NOT NULL DEFAULT 0,
	start_tree TEXT NOT NULL DEFAULT '',
	end_tree   TEXT NOT NULL DEFAULT '',
	prompt     TEXT NOT NULL DEFAULT '',
	output     TEXT NOT NULL DEFAULT '',
	reason     TEXT NOT NULL DEFAULT '',
	started_at TEXT NOT NULL DEFAULT '',
	ended_at   TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (session_id, run_n, path),
	FOREIGN KEY (session_id, run_n) REFERENCES workflow_runs(session_id, n) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS workflow_steps_card ON workflow_steps(card_id);
-- sessions_stack is created by the column migrations, not here: this
-- block runs against pre-existing databases too, where stack_id does
-- not exist until the ALTER TABLE below has run. sessions_goal is
-- placed there for exactly the same reason.

-- A stack is an ordered chain of sessions in one repo whose branches fork
-- from one another (see internal/domain/stack.go). Only the identity
-- lives here: membership and order are sessions.stack_id / stack_pos,
-- because a member list stored in two places is one that can disagree
-- with itself, and the session needs its stack anyway to resolve its base.
CREATE TABLE IF NOT EXISTS stacks (
	id         TEXT PRIMARY KEY,
	name       TEXT NOT NULL,
	repo       TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL
);

-- One row per timed trigger for freeform conversations (DESIGN §19.9): a
-- schedule that mints a new freeform session on a cron cadence, or a
-- heartbeat that sends a recurring turn into one existing session. The
-- cadence is the compiled cron string — presets never survive to here —
-- and enabled starts at 0: a definition is off until it is explicitly
-- enabled, and any later change to it forces it off again. next_run is
-- the fire the workspace's poll claims (compare-and-set), '' on a disabled
-- row; last_* is the one outcome of history the row keeps; orphan_session
-- names a session this schedule minted whose kickoff failed, which the next
-- fire retries instead of minting a second session beside it.
CREATE TABLE IF NOT EXISTS schedules (
	id            TEXT PRIMARY KEY,
	name          TEXT NOT NULL,
	kind          TEXT NOT NULL,
	target        TEXT NOT NULL DEFAULT '',
	repo          TEXT NOT NULL DEFAULT '',
	cron          TEXT NOT NULL,
	timezone      TEXT NOT NULL DEFAULT '',
	prompt        TEXT NOT NULL DEFAULT '',
	backend       TEXT NOT NULL DEFAULT '',
	model         TEXT NOT NULL DEFAULT '',
	envelope      INTEGER NOT NULL DEFAULT 0,
	enabled       INTEGER NOT NULL DEFAULT 0,
	run_requested INTEGER NOT NULL DEFAULT 0,
	last_run      TEXT NOT NULL DEFAULT '',
	next_run      TEXT NOT NULL DEFAULT '',
	last_status   TEXT NOT NULL DEFAULT '',
	last_detail   TEXT NOT NULL DEFAULT '',
	last_session     TEXT NOT NULL DEFAULT '',
	orphan_session   TEXT NOT NULL DEFAULT '',
	created_at    TEXT NOT NULL,
	spec_n        INTEGER NOT NULL DEFAULT 0
);

-- The conversations an agent dispatched (DESIGN §26.4): which agent minted
-- which session, from which run, and the envelope it carved for it. The
-- agent may read and steer only the conversations named here.
CREATE TABLE IF NOT EXISTS dispatches (
	session_id TEXT PRIMARY KEY,
	agent_id   TEXT NOT NULL,
	run_n      INTEGER NOT NULL DEFAULT 0,
	envelope   INTEGER NOT NULL DEFAULT 0,
	step_path  TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS dispatches_agent ON dispatches(agent_id);
CREATE UNIQUE INDEX IF NOT EXISTS dispatches_step ON dispatches(agent_id, run_n, step_path);

-- A swarm (DESIGN §3x): the roster a coordinating session named and the
-- board its members post on. The id is derived from the coordinator's
-- session id, so one session coordinates one swarm. monitor_wake_n notes
-- the post number the @monitor was last woken on, so an all-quiet wake
-- fires once per quiet spell. The retired workflow's crews table above is
-- dead and never read; the swarm is not its return: no stages, no plans,
-- only a roster and a board.
CREATE TABLE IF NOT EXISTS swarms (
	id          TEXT PRIMARY KEY,
	name        TEXT NOT NULL DEFAULT '',
	coordinator TEXT NOT NULL UNIQUE,
	created_at  TEXT NOT NULL,
	monitor_wake_n INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS swarm_members (
	swarm      TEXT NOT NULL,
	name       TEXT NOT NULL,
	session    TEXT NOT NULL UNIQUE,
	copy_path  TEXT NOT NULL DEFAULT '',
	read_only  INTEGER NOT NULL DEFAULT 0,
	owns       TEXT NOT NULL DEFAULT '[]',
	added_at   TEXT NOT NULL,
	removed_at TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (swarm, name)
);
CREATE TABLE IF NOT EXISTS swarm_posts (
	swarm     TEXT NOT NULL,
	n         INTEGER NOT NULL,
	from_name TEXT NOT NULL,
	text      TEXT NOT NULL,
	mentions  TEXT NOT NULL DEFAULT '',
	at        TEXT NOT NULL,
	PRIMARY KEY (swarm, n)
);

-- A teamwork (DESIGN §3y): a swarm with a scoping gate, a milestone ledger
-- and a dedicated project directory outside the workspace. Sentinel runs it
-- for the person; the orchestrator — the one child that starts sessions —
-- coordinates the roster (a swarm whose coordinator is the orchestrator);
-- the ledger is rows the coordinator maintains with tools.
CREATE TABLE IF NOT EXISTS teamworks (
	id              TEXT PRIMARY KEY,
	sentinel        TEXT NOT NULL UNIQUE,
	swarm           TEXT NOT NULL,
	orchestrator    TEXT NOT NULL DEFAULT '',
	success_auditor TEXT NOT NULL DEFAULT '',
	project         TEXT NOT NULL DEFAULT '',
	dir             TEXT NOT NULL DEFAULT '',
	phase           TEXT NOT NULL DEFAULT 'scoping',
	integrity       TEXT NOT NULL DEFAULT 'development',
	gate_mode       TEXT NOT NULL DEFAULT 'autonomous',
	generation      INTEGER NOT NULL DEFAULT 1,
	created_at      TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS teamwork_milestones (
	teamwork   TEXT NOT NULL,
	n          INTEGER NOT NULL,
	title      TEXT NOT NULL,
	state      TEXT NOT NULL DEFAULT 'pending',
	gate       TEXT NOT NULL DEFAULT '',
	notes      TEXT NOT NULL DEFAULT '',
	depends_on TEXT NOT NULL DEFAULT '[]',
	track      TEXT NOT NULL DEFAULT '',
	assignees  TEXT NOT NULL DEFAULT '[]',
	evidence   TEXT NOT NULL DEFAULT '[]',
	updated_at TEXT NOT NULL,
	PRIMARY KEY (teamwork, n)
);

-- The repositories a session has attached beside its primary one
-- (DESIGN §27): one row per (session, repo). The branch is the session's own
-- name in that repo; fork_point and landed_sha are what sessions carries
-- for the primary tree (the worktree manager keys them as "<session>@<repo>").
CREATE TABLE IF NOT EXISTS attachments (
	card       TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
	repo       TEXT NOT NULL,
	base       TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	landed_at  TEXT NOT NULL DEFAULT '',
	landed_sha TEXT NOT NULL DEFAULT '',
	fork_point TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (card, repo)
);

-- One row per (feature, round kind) live loop counter: the collapsed
-- seam behind internal/rounds, replacing the former plan_rounds and
-- review_rounds columns above. A missing row reads as 0 (no cycle
-- started); IncrementRounds is a single atomic UPDATE, never a
-- read-modify-write.
CREATE TABLE IF NOT EXISTS rounds (
	session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
	round_kind TEXT NOT NULL,
	count      INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (session_id, round_kind)
);
CREATE TABLE IF NOT EXISTS transitions (
	seq        INTEGER PRIMARY KEY AUTOINCREMENT,
	session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
	from_stage TEXT NOT NULL,
	to_stage   TEXT NOT NULL,
	actor      TEXT NOT NULL,
	at         TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS transitions_session ON transitions(session_id);

-- One row per feature that has (or had) an agent session; the durable
-- record used to restore the workspace after a restart.
CREATE TABLE IF NOT EXISTS conversations (
	session_id    TEXT PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE,
	stage         TEXT NOT NULL,
	role          TEXT NOT NULL,
	flavor        TEXT NOT NULL DEFAULT '',
	state         TEXT NOT NULL,
	agent_session TEXT NOT NULL DEFAULT '',
	spend_credits REAL NOT NULL DEFAULT 0,
	spend_credit_equivalent INTEGER NOT NULL DEFAULT 0,
	spend_in      INTEGER NOT NULL DEFAULT 0,
	spend_out     INTEGER NOT NULL DEFAULT 0,
	spend_model   TEXT NOT NULL DEFAULT '',
	activity      TEXT NOT NULL DEFAULT '',
	error         TEXT NOT NULL DEFAULT '',
	verdict       TEXT NOT NULL DEFAULT '',
	verdict_floor        TEXT NOT NULL DEFAULT '',
	verdict_floor_kind   TEXT NOT NULL DEFAULT '',
	verdict_floor_reason TEXT NOT NULL DEFAULT '',
	exhausted     INTEGER NOT NULL DEFAULT 0,
	updated_at    TEXT NOT NULL,
	started_at    TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS conversation_messages (
	seq         INTEGER PRIMARY KEY AUTOINCREMENT,
	session_id  TEXT NOT NULL REFERENCES conversations(session_id) ON DELETE CASCADE,
	ord         INTEGER NOT NULL,
	author      TEXT NOT NULL,
	content     TEXT NOT NULL,
	tool_status TEXT NOT NULL DEFAULT '',
	tool_output TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS conversation_messages_session ON conversation_messages(session_id);

-- Line comments on a feature's worktree diff (DESIGN §6.1). Anchored by
-- content hash (not line number) so they survive minor rebases; an
-- annotation whose anchor no longer matches degrades to a file comment.
CREATE TABLE IF NOT EXISTS diff_annotations (
	id         INTEGER PRIMARY KEY AUTOINCREMENT,
	session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
	file       TEXT NOT NULL,
	anchor     TEXT NOT NULL,
	excerpt    TEXT NOT NULL DEFAULT '',
	comment    TEXT NOT NULL,
	resolved   INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL,
	source_ref TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS diff_annotations_session ON diff_annotations(session_id);

-- Realized spend rolled up per (feature, stage, model, role): the
-- breakdown behind sessions.spend_* (which stays the fast feature-level
-- total). Forward-only — transitions never carried cost, so rows begin at
-- deploy. credits use the same credit-equivalent as the feature total, so
-- the breakdown sums back to sessions.spend_credits.
--
-- This is also the durable record of role→model routing: the conversations
-- table is cleared as each stage completes, so a finished feature's
-- routing (which model served which role at which stage) survives only
-- here. The helper role captures a backend's internal side-model calls
-- so they don't mis-attribute to the stage's working role.
--
-- session is the stage session that spent it — the generation key the
-- event mirror already derives from the session's start (persist.go's
-- dedupe prefix). It is in the key because a stage that bounced through
-- review→fix ran several times, and without it every pass of a stage
-- collapses into one row: the first attempt and the redo add together
-- and neither can be told from the other. Rows written before it existed
-- carry '' and still sum correctly, since StageBreakdown groups over it.
CREATE TABLE IF NOT EXISTS stage_spend (
	session_id TEXT    NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
	stage      TEXT    NOT NULL,
	session    TEXT    NOT NULL DEFAULT '',
	model      TEXT    NOT NULL,
	role       TEXT    NOT NULL,
	credits     REAL    NOT NULL DEFAULT 0,
	est_credits REAL    NOT NULL DEFAULT 0,
	input_tok   INTEGER NOT NULL DEFAULT 0,
	cached_tok  INTEGER NOT NULL DEFAULT 0,
	output_tok  INTEGER NOT NULL DEFAULT 0,
	updated_at  TEXT    NOT NULL,
	PRIMARY KEY (session_id, stage, session, model, role)
);

-- Baseline outcome of the artifact's gummi-checks, captured once on
-- the fresh worktree at approval, before any feature changes. Verify
-- diffs live results against it so pre-existing failures read as
-- FAIL (pre-existing) and only regressions count against the feature.
CREATE TABLE IF NOT EXISTS check_baseline (
	session_id TEXT    NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
	name       TEXT    NOT NULL,
	cmd        TEXT    NOT NULL,
	ok         INTEGER NOT NULL,
	exit_code  INTEGER NOT NULL DEFAULT 0,
	output     TEXT    NOT NULL DEFAULT '',
	ran_at     TEXT    NOT NULL,
	PRIMARY KEY (session_id, name)
);

-- One directed edge per dependency between two workflow sessions, kept only
-- so an old database opens: nothing writes an edge any more, and
-- DeleteFeature drops a session's incoming edges before the session itself.
CREATE TABLE IF NOT EXISTS feature_deps (
	session_id    TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
	depends_on_id TEXT NOT NULL REFERENCES sessions(id),
	PRIMARY KEY (session_id, depends_on_id)
);
CREATE INDEX IF NOT EXISTS feature_deps_depends_on ON feature_deps(depends_on_id);

-- The event log: one row per notable thing that happened on a session's
-- stage session — a message, a tool call, a stage boundary, a gate
-- crossing. It is the durable record a session's whole history is read
-- from, unlike the ephemeral conversations/conversation_messages rows, which hold
-- only the live stage and are rewritten wholesale on every save.
-- Append-only; seq is the total order. dedupe
-- carries a caller-chosen idempotency key so a mirrored write survives a
-- retried save without doubling up (see the partial unique index below);
-- '' means "always append" for events with no natural key. output holds
-- raw tool output and is the one column the retention sweep prunes
-- (PruneStageOutput) once a stage is no longer live and its tool calls
-- didn't fail — payload and every other column are kept forever.
CREATE TABLE IF NOT EXISTS session_events (
	seq        INTEGER PRIMARY KEY AUTOINCREMENT,
	session_id TEXT    NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
	stage      TEXT    NOT NULL DEFAULT '',
	kind       TEXT    NOT NULL,
	status     TEXT    NOT NULL DEFAULT '',
	at         TEXT    NOT NULL,
	payload    TEXT    NOT NULL DEFAULT '',
	output     TEXT    NOT NULL DEFAULT '',
	dedupe     TEXT    NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS session_events_session ON session_events(session_id, seq);
CREATE INDEX IF NOT EXISTS session_events_kind ON session_events(kind, session_id);
CREATE UNIQUE INDEX IF NOT EXISTS session_events_dedupe
	ON session_events(session_id, dedupe) WHERE dedupe <> '';

-- The high-water mark of a session's event log that this machine's viewer
-- has already read: the session_events.seq up through which everything has
-- been seen. One row per session that has ever been marked seen; a session
-- with no row (every session, before the first mark) reads as 0, which is
-- also below session_events' lowest real seq (an AUTOINCREMENT PK starts
-- at 1) — so "no row" and "seen through seq 0" agree on the same
-- meaning: never seen.
--
-- This is deliberately per-viewer, not part of a session's shared meaning:
-- gummi has no notion of separate users, so "seen" means "seen on this
-- machine's database," nothing more, and it is stored well away from
-- the sessions table for that reason.
CREATE TABLE IF NOT EXISTS session_last_seen (
	session_id TEXT    PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE,
	seq        INTEGER NOT NULL DEFAULT 0
);

-- A freeform session's objective (domain.Objective, DESIGN §19.11): at most
-- one per session, and no row is none. It sits beside the conversation's
-- row rather than on sessions because only a freeform session has one.
CREATE TABLE IF NOT EXISTS objectives (
	session_id   TEXT    PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE,
	text         TEXT    NOT NULL,
	check_cmd    TEXT    NOT NULL DEFAULT '',
	state        TEXT    NOT NULL,
	turns        INTEGER NOT NULL DEFAULT 0,
	stuck_streak INTEGER NOT NULL DEFAULT 0,
	note         TEXT    NOT NULL DEFAULT '',
	base_rev     TEXT    NOT NULL DEFAULT '',
	set_at       TEXT    NOT NULL,
	set_by       TEXT    NOT NULL DEFAULT ''
);
`

// OpenStore opens (creating if needed) the SQLite store at dbPath.
func OpenStore(dbPath string) (*Store, error) {
	// _txlock=immediate: transactions declare write intent at BEGIN, so
	// two connections (TUI + a concurrent CLI invocation) queue on
	// busy_timeout instead of failing with BUSY_SNAPSHOT on upgrade.
	dsn := "file:" + url.PathEscape(dbPath) +
		"?_txlock=immediate&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("opening state db: %w", err)
	}
	// modernc/sqlite serializes writes; a single connection avoids
	// SQLITE_BUSY surprises between pooled connections.
	db.SetMaxOpenConns(1)
	// Before the schema: an old database's tables move to today's names
	// first, so the schema finds them rather than minting empty ones.
	if err := renameToSessions(db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrating state db: %w", err)
	}
	if _, err := db.ExecContext(context.Background(), schema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrating state db: %w", err)
	}
	// Additive column migrations for DBs created by an earlier version;
	// a duplicate-column error means the column already exists.
	if err := applyColumnMigrations(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	// After the column migrations: the rebuild copies every current
	// column, so est_credits must already exist on an old DB.
	if err := rebuildStageSpendPK(db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrating state db: %w", err)
	}
	// And after that one: the session rebuild copies the role column the
	// rebuild above guarantees, so it must not run first.
	if err := rebuildStageSpendSession(db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrating state db: %w", err)
	}
	if err := rebuildRoundsKeyed(db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrating state db: %w", err)
	}
	// The rounds rebuild recreates features from a column list frozen at
	// the time it was written, so any column added since then is gone on a
	// database it just rebuilt. Every column migration is idempotent, so
	// running them again puts those columns back and is a no-op otherwise.
	if err := applyColumnMigrations(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := migrateReviewStage(db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrating state db: %w", err)
	}
	if err := migrateMergedStages(db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrating state db: %w", err)
	}
	return &Store{db: db}, nil
}

// rebuildRoundsKeyed migrates the two live per-feature round columns
// (plan_rounds, review_rounds) into the keyed rounds table, then drops
// them from features — the two columns the collapsed internal/rounds
// seam replaces. Idempotent gate: it runs only when features still
// carries a plan_rounds column (SQLite cannot drop a column that was
// never added, and a fresh DB's base schema never adds one), so a
// fresh DB and a re-opened already-migrated DB are both no-ops. When it
// does run, one transaction creates the rounds table (if not already
// present), copies each feature's nonzero plan_rounds/review_rounds
// into a row, then rebuilds features without the two columns — the
// same copy+rename shape as rebuildStageSpendPK.
func rebuildRoundsKeyed(db *sql.DB) error {
	ctx := context.Background()
	// A single-row aggregate scan (rather than Query+Next+Close) needs no
	// explicit Close: db has a single pooled connection (SetMaxOpenConns(1)),
	// and QueryRowContext releases it as soon as Scan returns, before the
	// PRAGMA/transaction calls further down this same function reuse it.
	var hasColumn bool
	if err := db.QueryRowContext(ctx,
		`SELECT COUNT(*) > 0 FROM pragma_table_info('sessions') WHERE name = 'plan_rounds'`,
	).Scan(&hasColumn); err != nil {
		return err
	}
	if !hasColumn {
		return nil
	}

	// features is the parent of several FK-referencing tables (transitions,
	// sessions, diff_annotations, stage_spend, check_baseline, feature_deps,
	// and now rounds); recreating it must run with FK enforcement off, per
	// SQLite's documented recipe for schema changes ALTER TABLE cannot
	// express. PRAGMA foreign_keys cannot be toggled inside a transaction,
	// so it brackets the transaction rather than living inside it.
	if _, err := db.ExecContext(ctx, `PRAGMA foreign_keys=OFF`); err != nil {
		return err
	}
	defer db.ExecContext(ctx, `PRAGMA foreign_keys=ON`) //nolint:errcheck // best-effort restore

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit

	if _, err := tx.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS rounds (
			session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
			round_kind TEXT NOT NULL,
			count      INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (session_id, round_kind)
		)`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO rounds (session_id, round_kind, count)
		SELECT id, 'plan', plan_rounds FROM sessions WHERE plan_rounds > 0`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO rounds (session_id, round_kind, count)
		SELECT id, 'review', review_rounds FROM sessions WHERE review_rounds > 0`); err != nil {
		return err
	}
	for _, stmt := range []string{
		`CREATE TABLE sessions_new (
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
			spend_decompose_credits REAL NOT NULL DEFAULT 0,
			spend_decompose_in      INTEGER NOT NULL DEFAULT 0,
			spend_decompose_out     INTEGER NOT NULL DEFAULT 0,
			created_at      TEXT NOT NULL,
			updated_at      TEXT NOT NULL,
			kind            TEXT NOT NULL DEFAULT 'feature',
			external_ref    TEXT NOT NULL DEFAULT '',
			skip_triage     INTEGER NOT NULL DEFAULT 0,
			skip_diagnose   INTEGER NOT NULL DEFAULT 0,
			quick           INTEGER NOT NULL DEFAULT 0,
			verified_at     TEXT NOT NULL DEFAULT '',
			handed_off_at   TEXT NOT NULL DEFAULT '',
			gate_approval   TEXT NOT NULL DEFAULT '',
			severity        TEXT NOT NULL DEFAULT '',
			fork_point      TEXT NOT NULL DEFAULT '',
			landed_sha      TEXT NOT NULL DEFAULT '',
			commit_draft_fail TEXT NOT NULL DEFAULT '',
			repo            TEXT NOT NULL DEFAULT '',
			pr_repo         TEXT NOT NULL DEFAULT '',
			pr_number       INTEGER NOT NULL DEFAULT 0,
			pr_url          TEXT NOT NULL DEFAULT '',
			pr_head_sha     TEXT NOT NULL DEFAULT ''
		)`,
		`INSERT INTO sessions_new
			(id, num, title, one_liner, slug, stage,
			 skip_brainstorm, skip_plan, profile,
			 budget_envelope, budget_spent, spend_credits, spend_est, spend_in, spend_out,
			 spend_decompose_credits, spend_decompose_in, spend_decompose_out,
			 created_at, updated_at,
			 kind, external_ref, skip_triage, skip_diagnose, quick, verified_at, handed_off_at, gate_approval,
			 severity, fork_point, landed_sha, commit_draft_fail, repo, pr_repo, pr_number, pr_url, pr_head_sha)
		 SELECT id, num, title, one_liner, slug, stage,
			 skip_brainstorm, skip_plan, profile,
			 budget_envelope, budget_spent, spend_credits, spend_est, spend_in, spend_out,
			 spend_decompose_credits, spend_decompose_in, spend_decompose_out,
			 created_at, updated_at,
			 kind, external_ref, skip_triage, skip_diagnose, quick, verified_at, handed_off_at, gate_approval,
			 severity, fork_point, landed_sha, commit_draft_fail, repo, pr_repo, pr_number, pr_url, pr_head_sha
		 FROM sessions`,
		`DROP TABLE sessions`,
		`ALTER TABLE sessions_new RENAME TO sessions`,
		`CREATE INDEX IF NOT EXISTS sessions_external_ref ON sessions(external_ref)`,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// rebuildStageSpendPK migrates stage_spend rows keyed (feature_id,
// stage, model) to the four-column key that includes role. One session
// can emit usage for several models under one role while another role
// works the same stage and model, and with role outside the key the
// upsert's role overwrite clobbered the earlier attribution. SQLite
// cannot alter a primary key in place, so this is the standard
// transactional table rebuild; the old key is a strict subset of the
// new one, so every existing row is admitted unchanged. Idempotent: a
// table whose key already includes role is left alone.
func rebuildStageSpendPK(db *sql.DB) error {
	ctx := context.Background()
	rows, err := db.QueryContext(ctx,
		`SELECT name FROM pragma_table_info('stage_spend') WHERE pk > 0`)
	if err != nil {
		return err
	}
	defer rows.Close()
	roleKeyed := false
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return err
		}
		if name == "role" {
			roleKeyed = true
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if roleKeyed {
		return nil
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	for _, stmt := range []string{
		`CREATE TABLE stage_spend_new (
			session_id TEXT    NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
			stage      TEXT    NOT NULL,
			model      TEXT    NOT NULL,
			role       TEXT    NOT NULL,
			credits     REAL    NOT NULL DEFAULT 0,
			est_credits REAL    NOT NULL DEFAULT 0,
			input_tok   INTEGER NOT NULL DEFAULT 0,
			cached_tok  INTEGER NOT NULL DEFAULT 0,
			output_tok  INTEGER NOT NULL DEFAULT 0,
			updated_at  TEXT    NOT NULL,
			PRIMARY KEY (session_id, stage, model, role)
		)`,
		`INSERT INTO stage_spend_new
			(session_id, stage, model, role, credits, est_credits,
			 input_tok, cached_tok, output_tok, updated_at)
		 SELECT session_id, stage, model, role, credits, est_credits,
			 input_tok, cached_tok, output_tok, updated_at
		 FROM stage_spend`,
		`DROP TABLE stage_spend`,
		`ALTER TABLE stage_spend_new RENAME TO stage_spend`,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// rebuildStageSpendSession migrates stage_spend rows keyed (feature_id,
// stage, model, role) to the five-column key that also includes the
// session that spent the credits. Without session in the key every pass
// of a stage upserts onto the same row, so a session that bounced through
// review→fix reports one number for what were several attempts and the
// redo cannot be told from the first try.
//
// Same transactional rebuild as rebuildStageSpendPK, and the same
// reasoning: SQLite cannot alter a primary key in place, and the old key
// is a strict subset of the new one, so every existing row is admitted
// unchanged under session ”. Idempotent — a table whose key already
// includes session is left alone, which is every fresh database.
func rebuildStageSpendSession(db *sql.DB) error {
	ctx := context.Background()
	rows, err := db.QueryContext(ctx,
		`SELECT name FROM pragma_table_info('stage_spend') WHERE pk > 0`)
	if err != nil {
		return err
	}
	defer rows.Close()
	sessionKeyed := false
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return err
		}
		if name == "session" {
			sessionKeyed = true
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if sessionKeyed {
		return nil
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	for _, stmt := range []string{
		`CREATE TABLE stage_spend_new (
			session_id TEXT    NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
			stage      TEXT    NOT NULL,
			session    TEXT    NOT NULL DEFAULT '',
			model      TEXT    NOT NULL,
			role       TEXT    NOT NULL,
			credits     REAL    NOT NULL DEFAULT 0,
			est_credits REAL    NOT NULL DEFAULT 0,
			input_tok   INTEGER NOT NULL DEFAULT 0,
			cached_tok  INTEGER NOT NULL DEFAULT 0,
			output_tok  INTEGER NOT NULL DEFAULT 0,
			updated_at  TEXT    NOT NULL,
			PRIMARY KEY (session_id, stage, session, model, role)
		)`,
		`INSERT INTO stage_spend_new
			(session_id, stage, session, model, role, credits, est_credits,
			 input_tok, cached_tok, output_tok, updated_at)
		 SELECT session_id, stage, '', model, role, credits, est_credits,
			 input_tok, cached_tok, output_tok, updated_at
		 FROM stage_spend`,
		`DROP TABLE stage_spend`,
		`ALTER TABLE stage_spend_new RENAME TO stage_spend`,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// applyColumnMigrations runs every migration, treating a duplicate
// column as already applied.
func applyColumnMigrations(db *sql.DB) error {
	for _, stmt := range migrations {
		if _, err := db.ExecContext(context.Background(), stmt); err != nil &&
			!strings.Contains(err.Error(), "duplicate column") {
			return fmt.Errorf("migrating state db: %w", err)
		}
	}
	return nil
}

// migrations are idempotent ADD COLUMN statements applied on open.
var migrations = []string{
	`ALTER TABLE sessions ADD COLUMN spend_credits REAL NOT NULL DEFAULT 0`,
	`ALTER TABLE sessions ADD COLUMN spend_credit_equivalent INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE sessions ADD COLUMN spend_in INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE sessions ADD COLUMN spend_out INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE sessions ADD COLUMN kind TEXT NOT NULL DEFAULT 'feature'`,
	`ALTER TABLE sessions ADD COLUMN external_ref TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE sessions ADD COLUMN skip_triage INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE sessions ADD COLUMN skip_diagnose INTEGER NOT NULL DEFAULT 0`,
	`CREATE INDEX IF NOT EXISTS sessions_external_ref ON sessions(external_ref)`,
	`ALTER TABLE conversations ADD COLUMN agent_session TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE conversations ADD COLUMN spend_credit_equivalent INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE conversation_messages ADD COLUMN tool_status TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE conversation_messages ADD COLUMN tool_output TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE sessions ADD COLUMN spend_est REAL NOT NULL DEFAULT 0`,
	`ALTER TABLE stage_spend ADD COLUMN est_credits REAL NOT NULL DEFAULT 0`,
	`ALTER TABLE conversations ADD COLUMN error TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE sessions ADD COLUMN quick INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE sessions ADD COLUMN verified_at TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE sessions ADD COLUMN handed_off_at TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE sessions ADD COLUMN gate_approval TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE sessions ADD COLUMN severity TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE sessions ADD COLUMN fork_point TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE conversations ADD COLUMN flavor TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE conversations ADD COLUMN verdict TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE sessions ADD COLUMN commit_draft_fail TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE sessions ADD COLUMN commit_draft TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE sessions ADD COLUMN commit_draft_sha TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE sessions ADD COLUMN repo TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE sessions ADD COLUMN spend_decompose_credits REAL NOT NULL DEFAULT 0`,
	`ALTER TABLE sessions ADD COLUMN spend_decompose_in INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE sessions ADD COLUMN spend_decompose_out INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE sessions ADD COLUMN pr_repo TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE sessions ADD COLUMN pr_number INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE sessions ADD COLUMN pr_url TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE sessions ADD COLUMN pr_head_sha TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE diff_annotations ADD COLUMN source_ref TEXT NOT NULL DEFAULT ''`,
	`CREATE UNIQUE INDEX IF NOT EXISTS diff_annotations_source_ref ON diff_annotations(session_id, source_ref) WHERE source_ref != ''`,
	`ALTER TABLE conversations ADD COLUMN started_at TEXT NOT NULL DEFAULT ''`,
	// The ask-answerer stamp on a user-authored transcript echo: who
	// chose an ask_user answer's text when no person typed it. The
	// session-event mirror skips that echo (the ask event beside it is the
	// durable record and already carries the true answerer), and without
	// the stamp surviving save/load the first save after a restart would
	// mirror it again as a plain user message. Empty reads as "not
	// stamped", so legacy rows mirror as they always did.
	`ALTER TABLE conversation_messages ADD COLUMN answered_by TEXT NOT NULL DEFAULT ''`,
	// The verdict floor and its reason: gummi's own deterministic judgement
	// on a stage, which outranks whatever the agent reported. The verdict it
	// floors was already persisted; the floor was not, so after a restart a
	// blocked verify could say only THAT it was blocked and never why.
	`ALTER TABLE conversations ADD COLUMN verdict_floor TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE conversations ADD COLUMN verdict_floor_reason TEXT NOT NULL DEFAULT ''`,
	// Which floor stamped the verdict floor. The floor and its reason were
	// already persisted; the kind is what makes a stamped verdict
	// re-checkable — a promise floor restored with its kind is re-run
	// against the artifact it cited on read, so correcting the artifact
	// clears the overrule instead of holding the session for a fresh verify
	// run. Empty for legacy rows.
	`ALTER TABLE conversations ADD COLUMN verdict_floor_kind TEXT NOT NULL DEFAULT ''`,
	// Whether the session stopped because the session's envelope ran out,
	// rather than because it had finished. The engine has always known the
	// difference — markExhausted/isExhausted, and the EventIdle path warns
	// that "the trailing idle must not downgrade that gate to a generic
	// finished one" — but the latch lived on the live session object and
	// had no column, and a resume is always a new process. So a writer cut
	// off mid-work was restored as StateDone, which resumeCritiqueLoop
	// reads as "the revised output is on disk: critique it". The one thing
	// a top-up is for — letting the stage that ran out finish — was the one
	// thing it could not buy.
	`ALTER TABLE conversations ADD COLUMN exhausted INTEGER NOT NULL DEFAULT 0`,
	// gate_approval vocabulary collapse: three modes became two, so every
	// spelling any older gummi could have stored is rewritten to its new
	// canonical form —
	// off/caller/gates/auto were all "a person decides", full was "nobody
	// stops it" — and the pair that loses something in the collapse
	// (gates/auto auto-crossed design gates and now stop at them) does so
	// deliberately: the new default is stricter than the old one.
	//
	// Every UPDATE is idempotent by construction (a row not matching the
	// WHERE clause is left untouched, so re-running on an already-migrated
	// or fresh DB is a no-op) and, unlike the ADD COLUMN statements above,
	// never errors — it just affects zero rows when there is nothing to do.
	`UPDATE sessions SET gate_approval = 'attended'  WHERE gate_approval IN ('auto', 'caller', 'gates', 'off')`,
	`UPDATE sessions SET gate_approval = 'autopilot' WHERE gate_approval = 'full'`,
	`ALTER TABLE sessions ADD COLUMN landed_sha TEXT NOT NULL DEFAULT ''`,
	// Goals (KindGoal): the goal a session belongs to, whether it was handed
	// to the goal rather than created by it, when the goal dropped it,
	// which goal filed it as found along the way, and the goal-only
	// settings. Every column's empty default reads as "not a goal thing",
	// so no existing row needs a value.
	`ALTER TABLE sessions ADD COLUMN goal_id TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE sessions ADD COLUMN goal_attached INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE sessions ADD COLUMN goal_dropped_at TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE sessions ADD COLUMN found_by TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE sessions ADD COLUMN goal_lanes INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE sessions ADD COLUMN goal_reserve INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE sessions ADD COLUMN goal_wrapup_at TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE sessions ADD COLUMN goal_partial TEXT NOT NULL DEFAULT ''`,
	`CREATE INDEX IF NOT EXISTS sessions_goal ON sessions(goal_id)`,
	// The research session's contract (domain.ResearchMode): empty is the
	// survey every RS session written before diagnosis existed was, so no
	// row needs a value.
	`ALTER TABLE sessions ADD COLUMN research_mode TEXT NOT NULL DEFAULT ''`,
	// The branch a session forks from and the spelling of its own branch.
	// Both empty defaults reproduce the behavior every session had before
	// either was selectable: fork from the checkout's HEAD, and spell the
	// branch `gummi/<ID>-<slug>`. That is why no row needs a backfill —
	// and why an existing session's branch is never renamed underneath it.
	`ALTER TABLE sessions ADD COLUMN base TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE sessions ADD COLUMN branch_scheme TEXT NOT NULL DEFAULT ''`,
	// The ref an adopted session was minted onto (DESIGN §10 D22). Empty
	// means the session's branch is derived from its scheme, which is every
	// session written before adoption existed — so again, no backfill.
	`ALTER TABLE sessions ADD COLUMN branch TEXT NOT NULL DEFAULT ''`,
	// Stack membership and order (internal/domain/stack.go). Empty stack
	// id reads as "not stacked", which every pre-existing session is.
	`ALTER TABLE sessions ADD COLUMN stack_id TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE teamworks ADD COLUMN success_auditor TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE sessions ADD COLUMN stack_pos INTEGER NOT NULL DEFAULT 0`,
	`CREATE INDEX IF NOT EXISTS sessions_stack ON sessions(stack_id)`,
	// The commit a check baseline was measured on. Empty for a baseline
	// taken before this column existed: its base is unknown, and a session
	// excusing checks on an unknown base is re-measured at its next
	// verify (engine.RebaselineIfBaseMoved).
	`ALTER TABLE check_baseline ADD COLUMN base_rev TEXT NOT NULL DEFAULT ''`,
	// Who wrote a diff comment at the workspace, when a named person at the web
	// face did (DESIGN §20.3). Empty is the terminal, an agent, or a row
	// written before the column existed.
	`ALTER TABLE diff_annotations ADD COLUMN author TEXT NOT NULL DEFAULT ''`,
	// The attached repository a diff comment is about (DESIGN §27); empty
	// is the session's own, which is every row written before the column.
	`ALTER TABLE diff_annotations ADD COLUMN repo TEXT NOT NULL DEFAULT ''`,
	// The agent and model a session's conversation runs on when the
	// person chose them (DESIGN §19.8). Empty is the profile's implementer,
	// which is what every row written before the columns existed ran on.
	`ALTER TABLE sessions ADD COLUMN session_backend TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE sessions ADD COLUMN session_model TEXT NOT NULL DEFAULT ''`,
	// A freeform session whose session runs in the main checkout instead of
	// its own worktree (DESIGN §19). Empty (0) is every row written
	// before the column existed, and every session that works in a worktree.
	`ALTER TABLE sessions ADD COLUMN main_checkout INTEGER NOT NULL DEFAULT 0`,
	// An agent: a freeform session that works in a home of its own instead
	// of a repository (DESIGN §19.3d). Empty (0) is every row written
	// before the column existed, and every session that is not one.
	`ALTER TABLE sessions ADD COLUMN home INTEGER NOT NULL DEFAULT 0`,
	// The branch tip a session's verify pass ran on, beside verified_at's
	// when (domain.Feature.VerifiedRev). Empty on every row stamped before
	// the column existed, which domain.Feature.MayLandAt reads as a verify
	// to run again before landing: there is no record of what it saw.
	`ALTER TABLE sessions ADD COLUMN verified_rev TEXT NOT NULL DEFAULT ''`,
	// A user turn's attachment refs (JSON-encoded []ConversationMessage.Images),
	// so an uploaded image survives a restart with the transcript entry it
	// was sent on. Empty decodes to no images — every row written before
	// attachments existed, and every turn that never carried one.
	`ALTER TABLE conversation_messages ADD COLUMN images TEXT NOT NULL DEFAULT ''`,
	// The feature a freeform session's work went on as, once a spec was
	// written from it (domain.Feature.ContinuedAs). Empty is every other
	// session, and every session closed before the column existed.
	`ALTER TABLE sessions ADD COLUMN continued_as TEXT NOT NULL DEFAULT ''`,
	// The session a child session belongs to (domain.Feature.ParentID), and
	// the vestigial delegate_* columns of the retired delegation (no
	// longer read or written). Every empty default reads as "no parent".
	`ALTER TABLE sessions ADD COLUMN parent_id TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE sessions ADD COLUMN delegate_budget INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE sessions ADD COLUMN delegate_all INTEGER NOT NULL DEFAULT 0`,
	`CREATE INDEX IF NOT EXISTS sessions_parent ON sessions(parent_id)`,
	// A session's hidden child (domain.ChildLink): the session it belongs
	// to, a number on it and a path — a workflow step's run and step path,
	// or an old crew's number and node id. Empty on every session a person
	// works.
	`ALTER TABLE sessions ADD COLUMN crew_of TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE sessions ADD COLUMN crew_seq INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE sessions ADD COLUMN crew_node TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE crews ADD COLUMN partial INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE crews ADD COLUMN budget_warned INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE crews ADD COLUMN out_of_budget INTEGER NOT NULL DEFAULT 0`,
	// A workflow run's start HEAD, its judged untils and the person's
	// onMax answers (DESIGN §25.7), for a database whose workflow_runs
	// predates them.
	`ALTER TABLE workflow_runs ADD COLUMN start_head TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE workflow_runs ADD COLUMN until_results TEXT NOT NULL DEFAULT '{}'`,
	`ALTER TABLE workflow_runs ADD COLUMN on_max TEXT NOT NULL DEFAULT '{}'`,
	// The commits a workflow run's steps made, for its block in the thread
	// (DESIGN §25.9).
	`ALTER TABLE workflow_runs ADD COLUMN commits TEXT NOT NULL DEFAULT 'null'`,
	// The paths a reading step changed, flagged in its row and the run's
	// report (DESIGN §25.4).
	`ALTER TABLE workflow_steps ADD COLUMN changed TEXT NOT NULL DEFAULT 'null'`,
	// A watch step's memory (DESIGN §28.2), as JSON; 'null' on every other.
	`ALTER TABLE workflow_steps ADD COLUMN watch TEXT NOT NULL DEFAULT 'null'`,
	// A workflow run's baseline: the done-when checks run before its first
	// step (DESIGN §25.5). Empty is no baseline, as on every run from before.
	`ALTER TABLE workflow_runs ADD COLUMN baseline TEXT NOT NULL DEFAULT ''`,
	// The workspace recipe a person saved a run's inline recipe as (DESIGN
	// §25.9). Empty is a run whose recipe nobody saved.
	`ALTER TABLE workflow_runs ADD COLUMN saved_as TEXT NOT NULL DEFAULT ''`,
	// A workflow run's index at its start, which Revert run puts back, and
	// its clock: how long it has worked, its pauses left out (DESIGN §25.9).
	`ALTER TABLE workflow_runs ADD COLUMN start_index TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE workflow_runs ADD COLUMN active_ms INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE workflow_runs ADD COLUMN resumed_at TEXT NOT NULL DEFAULT ''`,
	// When a session's turn was written, and who typed a user turn, so a
	// restored thread still places and folds its runs (DESIGN §25.9).
	// Empty on every row from before.
	`ALTER TABLE conversation_messages ADD COLUMN at TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE conversation_messages ADD COLUMN by_actor TEXT NOT NULL DEFAULT ''`,
	// The schedule that started a run (DESIGN §26.2), and the agent's spec
	// a run schedule starts its runs against. Empty and 0 on every row
	// from before, and on every run a session proposed.
	`ALTER TABLE workflow_runs ADD COLUMN schedule_id TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE schedules ADD COLUMN spec_n INTEGER NOT NULL DEFAULT 0`,
	// A person's standing allowance for a session to publish its own branch
	// and read its PR's checks (DESIGN §22.14). 0 is every row from before,
	// and every session nobody allowed.
	`ALTER TABLE sessions ADD COLUMN agent_publish INTEGER NOT NULL DEFAULT 0`,
	// The GitHub repository the allowance was given for: a session pushes
	// there and nowhere else. Empty on every row nobody allowed.
	`ALTER TABLE sessions ADD COLUMN agent_publish_repo TEXT NOT NULL DEFAULT ''`,
	// Whether an ended run's report still has to be delivered: set with the
	// write that ends it, so a crash before the delivery is redelivered.
	// 0 on every row from before, which were delivered or lost already.
	`ALTER TABLE workflow_runs ADD COLUMN report_pending INTEGER NOT NULL DEFAULT 0`,
	// The pool reads a session's legacy crews' sessions by crew_of, on every
	// tick and every step spawn.
	`CREATE INDEX IF NOT EXISTS sessions_crew_of ON sessions(crew_of)`,
	// Where a person last reverted a run's tree to, so a run reverted to
	// its start stops offering a revert. Empty on every row from before.
	`ALTER TABLE workflow_runs ADD COLUMN reverted_to TEXT NOT NULL DEFAULT ''`,
	// A person's per-session switch for workflows and specs: '' follows the
	// workspace setting, 'on' or 'off' overrides it. '' on every row from before.
	`ALTER TABLE sessions ADD COLUMN session_workflows TEXT NOT NULL DEFAULT ''`,
	// A person's standing allowance for an agent to start sessions in
	// their repositories (DESIGN §29). 0 on every row from before.
	`ALTER TABLE sessions ADD COLUMN may_start_sessions INTEGER NOT NULL DEFAULT 0`,
	// The reasoning effort chosen for this session's model. Empty is the
	// model's own default, which is every row written before the column existed.
	`ALTER TABLE sessions ADD COLUMN session_effort TEXT NOT NULL DEFAULT ''`,
	// Bounded JSON tool-call input arguments for tool-authored transcript rows.
	// Empty on every row from before and on non-tool rows.
	`ALTER TABLE conversation_messages ADD COLUMN tool_input TEXT NOT NULL DEFAULT ''`,
	// Teamwork P1: gate mode and orchestrator handoff generation.
	`ALTER TABLE teamworks ADD COLUMN gate_mode TEXT NOT NULL DEFAULT 'autonomous'`,
	`ALTER TABLE teamworks ADD COLUMN generation INTEGER NOT NULL DEFAULT 1`,
	// Teamwork P1: rich milestone fields.
	`ALTER TABLE teamwork_milestones ADD COLUMN depends_on TEXT NOT NULL DEFAULT '[]'`,
	`ALTER TABLE teamwork_milestones ADD COLUMN track TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE teamwork_milestones ADD COLUMN assignees TEXT NOT NULL DEFAULT '[]'`,
	`ALTER TABLE teamwork_milestones ADD COLUMN evidence TEXT NOT NULL DEFAULT '[]'`,
	// Teamwork P1: swarm member role enforcement fields.
	`ALTER TABLE swarm_members ADD COLUMN read_only INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE swarm_members ADD COLUMN owns TEXT NOT NULL DEFAULT '[]'`,
}

// Close releases the database.
func (s *Store) Close() error { return s.db.Close() }

const timeFmt = time.RFC3339Nano

// CreateFeature inserts a validated feature.
func (s *Store) CreateSession(ctx context.Context, f *domain.Session) error {
	if err := s.insertSession(ctx, s.db, f); err != nil {
		return err
	}
	s.observeCreated(f)
	return nil
}

// CreateDispatchedFeature inserts f and the dispatch d that minted it
// (d.Session is set to f.ID) in one transaction: a crash leaves both or
// neither, never a session no dispatch holds and no restart would find.
func (s *Store) CreateDispatchedSession(ctx context.Context, f *domain.Session, d Dispatch) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	if err := s.insertSession(ctx, tx, f); err != nil {
		return err
	}
	d.Session = f.ID
	if err := insertDispatch(ctx, tx, d); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.observeCreated(f)
	return nil
}

func (s *Store) insertSession(ctx context.Context, db execer, f *domain.Session) error {
	if err := f.Validate(); err != nil {
		return err
	}
	// Persist a concrete kind so the column never holds '' — the empty
	// default reads as a feature everywhere, but a stored value keeps
	// queries and the audit trail unambiguous.
	kind := f.Kind
	if kind == "" {
		kind = domain.KindFeature
	}
	_, err := db.ExecContext(ctx, `
		INSERT INTO sessions (id, num, title, one_liner, slug, stage,
			skip_brainstorm, skip_plan, profile,
			budget_envelope, created_at, updated_at,
			kind, external_ref, skip_triage, skip_diagnose, quick, gate_approval, severity, fork_point, landed_sha, commit_draft_fail, commit_draft, commit_draft_sha, repo,
			pr_repo, pr_number, pr_url, pr_head_sha,
			found_by,
			research_mode,
			base, branch_scheme, branch, stack_id, stack_pos,
			session_backend, session_model, session_effort, main_checkout, home,
			parent_id,
			crew_of, crew_seq, crew_node,
			may_start_sessions)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		string(f.ID), f.Num, f.Title, f.OneLiner, f.Slug, string(f.Stage),
		// the two false values are skip_brainstorm/skip_plan: vestigial
		false, false, "",
		f.Budget.Envelope,
		f.CreatedAt.UTC().Format(timeFmt), f.UpdatedAt.UTC().Format(timeFmt),
		// the three false values are skip_triage/skip_diagnose/quick, and
		// the empty gate_approval, are vestigial
		string(kind), f.ExternalRef, false, false, false, "",
		"", "", f.LandedSHA, "", "", "", "", // severity, fork_point, the commit draft and repo are vestigial
		// the pr_* columns are vestigial: gummi no longer links pull requests
		"", 0, "", "",
		// the goal_* columns are vestigial: goals are gone
		string(f.FoundBy),
		"",                // research_mode is vestigial
		"", "", "", "", 0, // base, branch_scheme, branch, stack_id, stack_pos are vestigial
		f.SessionBackend, f.SessionModel, f.SessionEffort, false, false, // main_checkout, home are vestigial
		// delegate_budget/delegate_all are vestigial: delegation is gone
		string(f.ParentID),
		string(f.Child.Of), f.Child.Seq, f.Child.Node,
		// a session may start sessions from the moment it exists: the
		// person's allowance is on by default, and theirs to take back
		// (SetMayStartSessions); its children's envelopes still come out
		// of its own
		f.IsFreeform() && !f.IsChild())
	if err != nil {
		return fmt.Errorf("creating %s: %w", f.ID, err)
	}
	return nil
}

func (s *Store) observeCreated(f *domain.Session) {
	// The observer-only created event: the features row is the record,
	// but a hook hearing "a session was minted" should not have to poll for
	// it. CreatedAt is the session's own truth; the observer carries no
	// payload — enrichment reads the row it just landed in.
	created := f.CreatedAt
	if created.IsZero() {
		created = time.Now().UTC()
	}
	s.observe(SessionEvent{Session: f.ID, Stage: f.Stage, Kind: EventCreated, At: created})
}

const sessionCols = `id, num, title, one_liner, slug, stage,
	skip_brainstorm, skip_plan, profile,
	budget_envelope, spend_credits, spend_credit_equivalent, spend_est, spend_in, spend_out,
	spend_decompose_credits, spend_decompose_in, spend_decompose_out,
	created_at, updated_at,
	kind, external_ref, skip_triage, skip_diagnose, quick, verified_at, handed_off_at, gate_approval, severity, landed_sha, commit_draft_fail, commit_draft, commit_draft_sha, repo,
	pr_repo, pr_number, pr_url, pr_head_sha,
	found_by,
	research_mode,
	base, branch_scheme, branch, stack_id, stack_pos,
	session_backend, session_model, session_effort, main_checkout, home,
	parent_id,
	crew_of, crew_seq, crew_node`

type rowScanner interface{ Scan(dest ...any) error }

func scanSession(r rowScanner) (domain.Session, error) {
	var f domain.Session
	var id, stage, created, updated, kind, verified, handedOff string
	var foundBy string
	var parentID, crewOf string
	// The five skip_* columns are vestigial: SkipFlags went with the
	// three-graph era (there is one graph and nothing left to skip), but
	// the columns stay so an older gummi can still read the database and
	// so no rebuild is needed to drop them. Scanned into a bin.
	var vestigialSkips [5]bool
	// gate_approval is vestigial too: it was a workflow session's autopilot
	// mode.
	var vestigialGate string
	// profile, severity, research_mode, the commit draft, the linked pull
	// request and the stack position are vestigial: profiles, bug severity,
	// research modes, landing, publishing and stacks are gone. fork_point,
	// verified_rev and continued_as are not selected at all: nothing reads them.
	var vestigialProfile, severity, mode, draftFail, draft, draftSHA, prRepo, prURL, prHead, stackID string
	var repo, base, branchScheme, branch string
	var mainCheckout, home bool
	var prNumber, stackPos int
	err := r.Scan(&id, &f.Num, &f.Title, &f.OneLiner, &f.Slug, &stage,
		&vestigialSkips[0], &vestigialSkips[1], &vestigialProfile,
		&f.Budget.Envelope,
		&f.Spend.Credits, &f.Spend.BookedCreditEquivalent, &f.Spend.EstimatedCredits, &f.Spend.InputTokens, &f.Spend.OutputTokens,
		&f.Spend.DecomposeCredits, &f.Spend.DecomposeInputTokens, &f.Spend.DecomposeOutputTokens,
		&created, &updated,
		&kind, &f.ExternalRef, &vestigialSkips[2], &vestigialSkips[3], &vestigialSkips[4], &verified, &handedOff, &vestigialGate, &severity, &f.LandedSHA, &draftFail, &draft, &draftSHA, &repo,
		&prRepo, &prNumber, &prURL, &prHead,
		&foundBy,
		&mode,
		&base, &branchScheme, &branch, &stackID, &stackPos,
		&f.SessionBackend, &f.SessionModel, &f.SessionEffort, &mainCheckout, &home,
		&parentID,
		&crewOf, &f.Child.Seq, &f.Child.Node)
	if err != nil {
		return f, err
	}
	f.ParentID = domain.SessionID(parentID)
	f.Child.Of = domain.SessionID(crewOf)
	f.FoundBy = domain.SessionID(foundBy)
	f.ID = domain.SessionID(id)
	f.Kind = domain.Kind(kind)
	f.Stage = domain.Stage(stage)
	if f.CreatedAt, err = time.Parse(timeFmt, created); err != nil {
		return f, fmt.Errorf("feature %s: corrupt created_at %q: %w", id, created, err)
	}
	if f.UpdatedAt, err = time.Parse(timeFmt, updated); err != nil {
		return f, fmt.Errorf("feature %s: corrupt updated_at %q: %w", id, updated, err)
	}
	// verified_at is empty until the verify gate stamps it; only a
	// non-empty value is parsed, so an un-verified feature reads as zero.
	if verified != "" {
		if f.VerifiedAt, err = time.Parse(timeFmt, verified); err != nil {
			return f, fmt.Errorf("feature %s: corrupt verified_at %q: %w", id, verified, err)
		}
	}
	// handed_off_at is empty on every session but one ended by hand-off, and
	// is read back exactly the way verified_at is.
	if handedOff != "" {
		if f.HandedOffAt, err = time.Parse(timeFmt, handedOff); err != nil {
			return f, fmt.Errorf("feature %s: corrupt handed_off_at %q: %w", id, handedOff, err)
		}
	}
	// A corrupt row (hand-edited DB, bad migration) must fail here, not
	// flow onward: IDs and slugs feed file names and paths.
	if err := f.Validate(); err != nil {
		return f, fmt.Errorf("corrupt feature row: %w", err)
	}
	return f, nil
}

// AddSpend accumulates a usage sample onto a feature's running total.
// estimated is the token-derived portion of credits (the whole sample when
// the provider reported no cost, zero when it did), kept as its own
// accumulator so displays can label estimates. New rows are marked as
// booked credit-equivalent. A legacy raw row is converted once with the old
// default fallback before the first new sample; its provenance cannot be
// recovered, so preserving that fallback is safer than inventing a price.
// It is a metering side-channel (does not touch updated_at or require
// full-feature validation), so it stays cheap and lock-light.
func (s *Store) AddSpend(ctx context.Context, id domain.SessionID, credits, estimated float64, in, out int64) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE sessions SET
			spend_credits = CASE
				WHEN spend_credit_equivalent = 1 THEN spend_credits + ?
				ELSE
					CASE WHEN spend_credits > 0 THEN spend_credits
						ELSE (spend_in + spend_out) / 1000.0 * ?
					END + ?
				END,
			spend_est = CASE
				WHEN spend_credit_equivalent = 1 THEN spend_est + ?
				ELSE
					CASE
						WHEN spend_est <> 0 THEN spend_est
						WHEN spend_credits <= 0 AND (spend_in + spend_out) > 0
							THEN (spend_in + spend_out) / 1000.0 * ?
						ELSE 0
					END + ?
				END,
			spend_in = spend_in + ?,
			spend_out = spend_out + ?,
			spend_credit_equivalent = 1
		WHERE id = ?`,
		credits, domain.ByokCreditsPer1KTokens, credits,
		estimated, domain.ByokCreditsPer1KTokens, estimated,
		in, out, string(id))
	if err != nil {
		return fmt.Errorf("metering %s: %w", id, err)
	}
	return nil
}

// StageSpend is one rollup row from stage_spend: the realized cost a
// stage incurred on a given model, in credits and tokens. Session names
// the stage session that spent it, and is empty on a row rolled up
// across sessions (StageBreakdown) or written before the column existed.
type StageSpend struct {
	Stage            domain.Stage
	Pass             string
	Model            string
	Role             string
	Credits          float64
	EstimatedCredits float64 // token-derived subset of Credits
	InputTokens      int64
	CachedTokens     int64
	OutputTokens     int64
	UpdatedAt        time.Time
}

// SpendSample is one metering sample to accumulate onto the rollup. It
// is a struct rather than ten positional arguments because five of them
// are strings and two more are floats: a transposed pair would be
// silently wrong, and the one thing a spend meter must never be is
// quietly wrong.
type SpendSample struct {
	Stage domain.Stage
	// Pass is the stage session that spent it — the generation key
	// persist.go derives from the session's start time. Empty attributes
	// the sample to the stage as a whole, which is what every row written
	// before the column existed reads as.
	Pass         string
	Role         string
	Model        string
	Credits      float64
	Estimated    float64 // the token-derived subset of Credits
	InputTokens  int64
	CachedTokens int64
	OutputTokens int64
}

// RecordStageSpend accumulates one usage sample onto the (feature, stage,
// session, model, role) rollup behind features.spend_* — the per-stage
// breakdown. sample.Credits is the same credit-equivalent AddSpend
// receives, so the breakdown sums back to the feature total. Like AddSpend
// it is a cheap metering side-channel (an UPSERT, no validation). An empty
// model is stored as "unknown" so the row is never keyed on ” and the
// breakdown still accounts for the spend. Role is part of the key: one
// model can serve two roles on the same stage (e.g. a critique pass
// reusing the plan stage), and each keeps its own attribution.
func (s *Store) RecordStageSpend(ctx context.Context, id domain.SessionID, sample SpendSample) error {
	model := sample.Model
	if model == "" {
		model = "unknown"
	}
	now := time.Now().UTC().Format(timeFmt)
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO stage_spend
			(session_id, stage, session, model, role, credits, est_credits, input_tok, cached_tok, output_tok, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(session_id, stage, session, model, role) DO UPDATE SET
			credits     = credits     + excluded.credits,
			est_credits = est_credits + excluded.est_credits,
			input_tok   = input_tok   + excluded.input_tok,
			cached_tok  = cached_tok  + excluded.cached_tok,
			output_tok  = output_tok  + excluded.output_tok,
			updated_at  = excluded.updated_at`,
		string(id), string(sample.Stage), sample.Pass, model, sample.Role,
		sample.Credits, sample.Estimated, sample.InputTokens, sample.CachedTokens, sample.OutputTokens, now)
	if err != nil {
		return fmt.Errorf("metering stage %s/%s for %s: %w", sample.Stage, model, id, err)
	}
	return nil
}

// StageBreakdown returns a feature's per-stage/model spend rollup summed
// across sessions, ordered by workflow stage position then descending
// credits (so each stage's dominant model leads). It is the read behind
// the dashboard breakdown, and its rows carry no Session — a stage that
// ran four times reports one row per (stage, model, role), exactly as it
// did before sessions entered the key. Callers that need to tell one pass
// from another want SessionBreakdown.
func (s *Store) StageBreakdown(ctx context.Context, id domain.SessionID) ([]StageSpend, error) {
	return s.spendRows(ctx, `
		SELECT stage, '', model, role, SUM(credits), SUM(est_credits),
			SUM(input_tok), SUM(cached_tok), SUM(output_tok), MAX(updated_at)
		FROM stage_spend WHERE session_id = ?
		GROUP BY stage, model, role`, id)
}

// SessionBreakdown returns the same rollup at its finest grain: one row
// per (stage, session, model, role). This is what tells a stage's first
// attempt from the redo that followed it — the question StageBreakdown
// cannot answer, because it sums exactly the dimension that distinguishes
// them.
//
// Unlike a stage_exit event's payload, which carries a session's credits
// only if the session actually exited, these rows are written per usage
// sample. A stage that was interrupted, exhausted or is still running is
// therefore accounted for here and nowhere else.
func (s *Store) SessionBreakdown(ctx context.Context, id domain.SessionID) ([]StageSpend, error) {
	return s.spendRows(ctx, `
		SELECT stage, session, model, role, credits, est_credits,
			input_tok, cached_tok, output_tok, updated_at
		FROM stage_spend WHERE session_id = ?`, id)
}

// AllStageBreakdowns returns the stage/model/role spend rollup for every
// session in a single query, avoiding N+1 queries during workspace row loads.
func (s *Store) AllStageBreakdowns(ctx context.Context) (map[domain.SessionID][]StageSpend, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT session_id, stage, '', model, role, SUM(credits), SUM(est_credits),
			SUM(input_tok), SUM(cached_tok), SUM(output_tok), MAX(updated_at)
		FROM stage_spend
		GROUP BY session_id, stage, model, role`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[domain.SessionID][]StageSpend{}
	for rows.Next() {
		var sid, stage, updated string
		var r StageSpend
		if err := rows.Scan(&sid, &stage, &r.Pass, &r.Model, &r.Role, &r.Credits, &r.EstimatedCredits,
			&r.InputTokens, &r.CachedTokens, &r.OutputTokens, &updated); err != nil {
			return nil, err
		}
		r.Stage = domain.Stage(stage)
		if r.UpdatedAt, err = time.Parse(timeFmt, updated); err != nil {
			return nil, fmt.Errorf("corrupt stage_spend timestamp %q: %w", updated, err)
		}
		id := domain.SessionID(sid)
		out[id] = append(out[id], r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for id, sl := range out {
		sort.SliceStable(sl, func(i, j int) bool {
			if sl[i].Credits != sl[j].Credits {
				return sl[i].Credits > sl[j].Credits
			}
			return sl[i].Pass < sl[j].Pass
		})
		out[id] = sl
	}
	return out, nil
}

// spendRows runs a stage_spend query whose columns are, in order: stage,
// session, model, role, credits, est_credits, input, cached, output,
// updated_at — and sorts the result dominant row first.
func (s *Store) spendRows(ctx context.Context, query string, id domain.SessionID) ([]StageSpend, error) {
	rows, err := s.db.QueryContext(ctx, query, string(id))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []StageSpend
	for rows.Next() {
		var r StageSpend
		var stage, updated string
		if err := rows.Scan(&stage, &r.Pass, &r.Model, &r.Role, &r.Credits, &r.EstimatedCredits,
			&r.InputTokens, &r.CachedTokens, &r.OutputTokens, &updated); err != nil {
			return nil, err
		}
		r.Stage = domain.Stage(stage)
		if r.UpdatedAt, err = time.Parse(timeFmt, updated); err != nil {
			return nil, fmt.Errorf("corrupt stage_spend timestamp %q: %w", updated, err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Credits != out[j].Credits {
			return out[i].Credits > out[j].Credits
		}
		return out[i].Pass < out[j].Pass
	})
	return out, nil
}

// CheckResult is one gummi-check outcome in an old workflow session's
// baseline: how the command fared before the session changed anything.
type CheckResult struct {
	Name     string
	Cmd      string
	OK       bool
	ExitCode int
	Output   string
	RanAt    time.Time
	// BaseRev is the commit the check was measured on — the session's fork
	// point at the time. An excusal is a claim about that commit, and
	// stops being one once the session's base has moved; "" for a baseline
	// taken before this was recorded.
	BaseRev string
}

// ExcusedChecks names the baseline checks that were ALREADY failing on
// the fresh branch, in baseline order. Engine.checkReport writes each of
// these off as "FAIL (pre-existing)" at verify and does not floor the
// verdict for them — only regressions count against a feature — so a repo
// whose `lint` has been red for a month has silently lost that gate on
// every session.
//
// That carve-out is right; its invisibility was not. The names are a
// durable fact about the session, derivable from the baseline alone with no
// new writes, and every surface that reports a verify pass should be able
// to say what the pass did not cover. Empty when the branch was born
// clean, which is the ordinary case.
func ExcusedChecks(baseline []CheckResult) []string {
	var out []string
	for _, r := range baseline {
		if !r.OK {
			out = append(out, r.Name)
		}
	}
	return out
}

// CheckBaseline returns the check baseline an old session's workflow took,
// empty when none was ever taken (every session now) — callers degrade to
// treating every failure as live.
func (s *Store) CheckBaseline(ctx context.Context, id domain.SessionID) ([]CheckResult, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT name, cmd, ok, exit_code, output, ran_at, base_rev
		FROM check_baseline WHERE session_id = ? ORDER BY name`, string(id))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CheckResult
	for rows.Next() {
		var r CheckResult
		var ranAt string
		if err := rows.Scan(&r.Name, &r.Cmd, &r.OK, &r.ExitCode, &r.Output, &ranAt, &r.BaseRev); err != nil {
			return nil, err
		}
		if r.RanAt, err = time.Parse(timeFmt, ranAt); err != nil {
			return nil, fmt.Errorf("corrupt check_baseline timestamp %q: %w", ranAt, err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetSession loads one session by ID.
func (s *Store) GetSession(ctx context.Context, id domain.SessionID) (domain.Session, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT `+sessionCols+` FROM sessions WHERE id = ?`, string(id))
	f, err := scanSession(row)
	if errors.Is(err, sql.ErrNoRows) {
		return f, fmt.Errorf("%s: %w", id, ErrNotFound)
	}
	return f, err
}

// FeatureByNum returns the feature with sequence number n, or ErrNotFound.
// Numbers are unique across kinds, so a number alone names one session.
func (s *Store) SessionByNum(ctx context.Context, n int) (domain.Session, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT `+sessionCols+` FROM sessions WHERE num = ?`, n)
	f, err := scanSession(row)
	if errors.Is(err, sql.ErrNoRows) {
		return f, fmt.Errorf("#%d: %w", n, ErrNotFound)
	}
	return f, err
}

// ResolveFeature loads the session a person or an agent named: its canonical
// id, an external correlation ref persisted at creation, or its number
// ("178" or "#178") — tried in that order. The ref comes before the number
// because a ref was the only reading of a bare number before sessions were
// typed by one: a driver that mints with --ref 42 must keep reaching its
// own session, not session 42. It is the one reading of a typed session name; the
// CLI and a session's conversation tools share it.
func (s *Store) ResolveSession(ctx context.Context, arg string) (domain.Session, error) {
	if id, err := domain.ParseSessionID(arg); err == nil {
		return s.GetSession(ctx, id)
	}
	f, err := s.SessionByExternalRef(ctx, arg)
	if err == nil || !errors.Is(err, ErrNotFound) {
		return f, err
	}
	if n, ok := domain.ParseRef(arg); ok {
		return s.SessionByNum(ctx, n)
	}
	return domain.Session{}, fmt.Errorf("no session %q (not a session's number or id, and no session carries it as an external ref): %w", arg, err)
}

// FeatureByExternalRef returns the feature carrying the given external
// reference (e.g. a GitHub issue URL), or ErrNotFound. Bug ingestion uses
// it to skip sources already imported, so re-ingesting a repo never mints
// duplicate bugs. An empty ref never matches (manual items share "").
func (s *Store) SessionByExternalRef(ctx context.Context, ref string) (domain.Session, error) {
	if ref == "" {
		return domain.Session{}, ErrNotFound
	}
	row := s.db.QueryRowContext(ctx,
		`SELECT `+sessionCols+` FROM sessions WHERE external_ref = ? ORDER BY num LIMIT 1`, ref)
	f, err := scanSession(row)
	if errors.Is(err, sql.ErrNoRows) {
		return f, fmt.Errorf("external ref %q: %w", ref, ErrNotFound)
	}
	return f, err
}

// ListFeatures returns all features ordered by number.
func (s *Store) ListSessions(ctx context.Context) ([]domain.Session, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+sessionCols+` FROM sessions ORDER BY num`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Session
	for rows.Next() {
		f, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// UpdateSession rewrites a session's mutable fields (everything except
// ID/Num/CreatedAt). A session's stage changes only through CloseSession,
// which records history; UpdateSession refuses stage changes.
func (s *Store) UpdateSession(ctx context.Context, f *domain.Session) error {
	if err := f.Validate(); err != nil {
		return err
	}
	cur, err := s.GetSession(ctx, f.ID)
	if err != nil {
		return err
	}
	if cur.Stage != f.Stage {
		return fmt.Errorf("updating %s: stage changes must go through CloseSession (have %s, got %s)", f.ID, cur.Stage, f.Stage)
	}
	now := time.Now().UTC()
	_, err = s.db.ExecContext(ctx, `
		UPDATE sessions SET title=?, one_liner=?, slug=?,
			budget_envelope=?, session_backend=?, session_model=?, session_effort=?, updated_at=?
		WHERE id=?`,
		f.Title, f.OneLiner, f.Slug,
		f.Budget.Envelope, f.SessionBackend, f.SessionModel, f.SessionEffort,
		now.Format(timeFmt), string(f.ID))
	if err != nil {
		return fmt.Errorf("updating %s: %w", f.ID, err)
	}
	return nil
}

// DeleteSession removes a session and (via cascade) its history. A legacy
// dependency edge onto it, which no cascade covers, goes first.
func (s *Store) DeleteSession(ctx context.Context, id domain.SessionID) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM feature_deps WHERE depends_on_id=?`, string(id)); err != nil {
		return fmt.Errorf("deleting %s: %w", id, err)
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE id=?`, string(id))
	if err != nil {
		return fmt.Errorf("deleting %s: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("%s: %w", id, ErrNotFound)
	}
	return nil
}

// CloseSession closes a session: it writes domain.StageDone and records the
// crossing in the session's history, in the same transaction as the stage
// write, so a session's ending is as auditable as any other change. It
// closes a session (a freeform session) and a legacy workflow session alike —
// the latter is never run again, and closing it is how a person puts it
// away. What it deliberately does NOT do is append a gate event: nothing
// gated this, and recording one would claim a checkpoint was answered
// that never existed.
func (s *Store) CloseSession(ctx context.Context, id domain.SessionID, actor string) (domain.Session, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.Session{}, err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after commit

	row := tx.QueryRowContext(ctx,
		`SELECT `+sessionCols+` FROM sessions WHERE id = ?`, string(id))
	f, err := scanSession(row)
	if errors.Is(err, sql.ErrNoRows) {
		return f, fmt.Errorf("%s: %w", id, ErrNotFound)
	}
	if err != nil {
		return f, err
	}
	if f.Stage == domain.StageDone {
		return f, nil
	}
	now := time.Now().UTC()
	if _, err := tx.ExecContext(ctx,
		`UPDATE sessions SET stage=?, updated_at=? WHERE id=?`,
		string(domain.StageDone), now.Format(timeFmt), string(id)); err != nil {
		return f, fmt.Errorf("closing %s: %w", id, err)
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO transitions (session_id, from_stage, to_stage, actor, at) VALUES (?,?,?,?,?)`,
		string(id), string(f.Stage), string(domain.StageDone), actor, now.Format(timeFmt)); err != nil {
		return f, fmt.Errorf("recording %s's close: %w", id, err)
	}
	if err := tx.Commit(); err != nil {
		return f, err
	}
	f.Stage, f.UpdatedAt = domain.StageDone, now
	return f, nil
}

// mintRetries bounds MintFeatureNum's search for a free number.
const mintRetries = 1000

// MintFeatureNum advances the seq counter until it yields a number no
// stored feature uses, and returns it. This is DESIGN §10 decision 2's
// retry-on-conflict: .gummi/seq is committed to git, so merges and
// reverts can rewind it below numbers already minted; blindly trusting
// it would collide with the num UNIQUE constraint.
func (s *Store) MintSessionNum(ctx context.Context, seqFile string) (int, error) {
	for range mintRetries {
		n, err := NextSeq(seqFile)
		if err != nil {
			return 0, err
		}
		var used int
		if err := s.db.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM sessions WHERE num = ?`, n).Scan(&used); err != nil {
			return 0, err
		}
		if used == 0 {
			return n, nil
		}
	}
	return 0, fmt.Errorf("no free feature number within %d attempts from %s; the seq counter looks badly out of sync with the state db", mintRetries, seqFile)
}

// ClosedAt is when the session was last closed: the newest transition
// into done (CloseSession records one), the moment every ending shares.
// Zero when it has none — an open session, or a row older than the
// transitions table.
// AllClosedAt returns the latest StageDone transition timestamp for every
// session in a single query, avoiding N+1 queries during workspace row loads.
func (s *Store) AllClosedAt(ctx context.Context) (map[domain.SessionID]time.Time, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT t.session_id, t.at
		FROM transitions t
		INNER JOIN (
			SELECT session_id, MAX(seq) AS max_seq
			FROM transitions WHERE to_stage = ?
			GROUP BY session_id
		) latest ON t.session_id = latest.session_id AND t.seq = latest.max_seq`,
		string(domain.StageDone))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[domain.SessionID]time.Time{}
	for rows.Next() {
		var sid, at string
		if err := rows.Scan(&sid, &at); err != nil {
			return nil, err
		}
		t, err := time.Parse(timeFmt, at)
		if err != nil {
			return nil, fmt.Errorf("corrupt transition timestamp %q: %w", at, err)
		}
		out[domain.SessionID(sid)] = t
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Store) ClosedAt(ctx context.Context, id domain.SessionID) (time.Time, error) {
	var at string
	err := s.db.QueryRowContext(ctx, `
		SELECT at FROM transitions WHERE session_id = ? AND to_stage = ?
		ORDER BY seq DESC LIMIT 1`, string(id), string(domain.StageDone)).Scan(&at)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	t, err := time.Parse(timeFmt, at)
	if err != nil {
		return time.Time{}, fmt.Errorf("corrupt transition timestamp %q: %w", at, err)
	}
	return t, nil
}

// migrateReviewStage moves sessions off the retired Review stage. Review stopped being a stage when the critique it performed
// became the pass the work stage ends with, so `implement → review →
// verify` collapsed to `implement → verify` and a stored session sitting at
// `review` has no forward edge left — it would load fine and then refuse
// to advance, with nothing on screen to explain why.
//
// Verify is the destination because that is where a passing review sent
// the session, and a session at review has by definition already produced the
// diff a critique would judge. The alternative — rewinding to the work
// stage — would re-run work that is finished.
//
// Research moves too: its critique now runs at investigate, judging the
// evidence before shape converges on it, so a research session that had
// already reached Review has been shaped and belongs at verify for the
// same reason.
func migrateReviewStage(db *sql.DB) error {
	_, err := db.ExecContext(context.Background(),
		`UPDATE sessions SET stage = 'verify' WHERE stage = 'review'`)
	return err
}

// migrateMergedStages maps every session off the thirteen-stage era onto the
// five stages that replaced it.
//
// The plan for this change called for wipe-and-reseed, on the grounds
// that the mapping is lossy: "a session at brainstorm and one at plan are
// not the same state". That was true when brainstorm, spec and plan were
// three stages. Collapsing them into one IS the change — the two sessions
// genuinely are in the same state afterwards, and calling that data loss
// confuses the semantics of the merge with corruption. So this migrates
// rather than destroys: nobody has to throw away a workspace to take an
// upgrade.
//
// The design stages all become plan: brainstorm/spec/plan for a feature,
// triage/diagnose for a bug, investigate/shape for research. They were
// one slot spelled three ways, which is the whole thesis of the merge.
// Fix becomes implement for the same reason. Todo, verify and done are
// unchanged, and review was already retired by migrateReviewStage.
//
// Research is the one kind whose order changed rather than collapsed:
// the old graph surveyed (investigate) and then converged (shape), while
// the merged one converges at the design stage and gathers the evidence
// at implement. An old investigate session therefore lands at plan, not at
// implement — behind its design gate rather than past it, which is the
// direction a migration is allowed to be wrong in.
//
// A session mid-design loses which sub-stage it was in, and that is the only
// thing lost. It is the fact the merge deliberately stops tracking; the
// artifact it wrote, its worktree, its branch, its events and its spend
// all survive untouched.
//
// Idempotent by construction: every UPDATE is a no-op once its rows are
// gone, so re-running on a migrated or fresh database does nothing.
func migrateMergedStages(db *sql.DB) error {
	for _, stmt := range []string{
		`UPDATE sessions SET stage = 'plan' WHERE stage IN
			('brainstorm', 'spec', 'triage', 'diagnose', 'investigate', 'shape')`,
		`UPDATE sessions SET stage = 'implement' WHERE stage = 'fix'`,
	} {
		if _, err := db.ExecContext(context.Background(), stmt); err != nil {
			return err
		}
	}
	return nil
}

// DataVersion is SQLite's data_version for the store's connection: it
// moves when another connection — another gummi process, a headless verb
// beside a workspace — commits to the database, and never for this
// connection's own writes. A workspace polls it to learn that the store moved
// under it (a session minted or driven from the CLI) without re-reading
// everything on every tick.
func (s *Store) DataVersion(ctx context.Context) (int64, error) {
	var v int64
	err := s.db.QueryRowContext(ctx, "PRAGMA data_version").Scan(&v)
	return v, err
}

// Changes is DataVersion's other half: how many rows this process's own
// connection has written since it opened (SQLite's total_changes). The
// store holds one connection (SetMaxOpenConns(1)), so every write made
// through it — the engine's spend booking, a verified stamp, a check
// baseline — moves it, and nothing another process does ever does. A
// workspace polls both to learn the store moved, whoever moved it.
func (s *Store) Changes(ctx context.Context) (int64, error) {
	var v int64
	err := s.db.QueryRowContext(ctx, "SELECT total_changes()").Scan(&v)
	return v, err
}
