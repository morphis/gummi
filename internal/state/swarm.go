package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/morphis/gummi/internal/domain"
)

// A swarm's rows (DESIGN §3x): the swarm itself (its id is derived from
// the session that coordinates it, so one session coordinates one swarm),
// its members' roster — the @name each plays, the session behind it, and
// the working copy gummi cut for it, if any — and its board, the ordered
// posts every member reads. The tables are small on purpose: a swarm is a
// roster and a board, data, and nothing here plans for anyone.

// CreateSwarm records a new swarm. It fails when the coordinator already
// has one: a session coordinates at most one swarm.
func (s *Store) CreateSwarm(ctx context.Context, sw domain.Swarm) error {
	if sw.ID == "" || sw.Coordinator == "" {
		return errors.New("a swarm needs an id and a coordinating session")
	}
	if sw.CreatedAt.IsZero() {
		sw.CreatedAt = time.Now().UTC()
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO swarms (id, name, coordinator, created_at) VALUES (?, ?, ?, ?)`,
		sw.ID, sw.Name, string(sw.Coordinator), sw.CreatedAt.UTC().Format(timeFmt))
	if err != nil {
		return fmt.Errorf("recording the swarm of %s: %w", sw.Coordinator, err)
	}
	return nil
}

// SwarmOf reads the swarm a session coordinates; ok is false for a session
// that coordinates none.
func (s *Store) SwarmOf(ctx context.Context, coordinator domain.SessionID) (domain.Swarm, bool, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT id, name, coordinator, created_at FROM swarms WHERE coordinator = ?`, string(coordinator))
	sw, err := scanSwarm(row)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Swarm{}, false, nil
	}
	if err != nil {
		return domain.Swarm{}, false, fmt.Errorf("reading the swarm %s coordinates: %w", coordinator, err)
	}
	return sw, true, nil
}

// SwarmByID reads one swarm.
func (s *Store) SwarmByID(ctx context.Context, id string) (domain.Swarm, error) {
	sw, err := scanSwarm(s.db.QueryRowContext(ctx,
		`SELECT id, name, coordinator, created_at FROM swarms WHERE id = ?`, id))
	if err != nil {
		return domain.Swarm{}, fmt.Errorf("reading the swarm %s: %w", id, err)
	}
	return sw, nil
}

func scanSwarm(r rowScanner) (domain.Swarm, error) {
	var sw domain.Swarm
	var coordinator, created string
	if err := r.Scan(&sw.ID, &sw.Name, &coordinator, &created); err != nil {
		return sw, err
	}
	sw.Coordinator = domain.SessionID(coordinator)
	parsed, perr := time.Parse(timeFmt, created)
	if perr != nil {
		return sw, fmt.Errorf("parsing the swarm's creation: %w", perr)
	}
	sw.CreatedAt = parsed
	return sw, nil
}

// NameSwarm records the name the coordinator gave its swarm.
func (s *Store) NameSwarm(ctx context.Context, id, name string) error {
	if strings.TrimSpace(name) == "" {
		return errors.New("a swarm needs a name")
	}
	res, err := s.db.ExecContext(ctx, `UPDATE swarms SET name = ? WHERE id = ?`, name, id)
	if err != nil {
		return fmt.Errorf("naming the swarm %s: %w", id, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("naming the swarm %s: %w", id, sql.ErrNoRows)
	}
	return nil
}

// AddMember puts a member on a swarm's roster. The @name must be free on
// that swarm, and the session must not already play a member of it.
func (s *Store) AddMember(ctx context.Context, m domain.SwarmMember) error {
	if m.AddedAt.IsZero() {
		m.AddedAt = time.Now().UTC()
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO swarm_members (swarm, name, session, copy_path, added_at) VALUES (?, ?, ?, ?, ?)`,
		m.Swarm, m.Name, string(m.Session), m.CopyPath, m.AddedAt.UTC().Format(timeFmt))
	if err != nil {
		return fmt.Errorf("adding @%s to the swarm %s: %w", m.Name, m.Swarm, err)
	}
	return nil
}

// SetMemberCopy records the working copy a member works in.
func (s *Store) SetMemberCopy(ctx context.Context, swarm, name, path string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE swarm_members SET copy_path = ? WHERE swarm = ? AND name = ?`, path, swarm, name)
	if err != nil {
		return fmt.Errorf("recording @%s's copy in the swarm %s: %w", name, swarm, err)
	}
	return nil
}

// RetireMember takes a member off the roster for good. Retiring a member
// already retired is a no-op.
func (s *Store) RetireMember(ctx context.Context, swarm, name string, at time.Time) error {
	if at.IsZero() {
		at = time.Now().UTC()
	}
	res, err := s.db.ExecContext(ctx,
		`UPDATE swarm_members SET removed_at = ? WHERE swarm = ? AND name = ? AND removed_at = ''`,
		at.UTC().Format(timeFmt), swarm, name)
	if err != nil {
		return fmt.Errorf("retiring @%s of the swarm %s: %w", name, swarm, err)
	}
	if n, _ := res.RowsAffected(); n > 0 {
		return nil
	}
	var removed string
	err = s.db.QueryRowContext(ctx,
		`SELECT removed_at FROM swarm_members WHERE swarm = ? AND name = ?`, swarm, name).Scan(&removed)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("retiring @%s of the swarm %s: no member by that name is on the roster", name, swarm)
	}
	if err != nil {
		return fmt.Errorf("retiring @%s of the swarm %s: %w", name, swarm, err)
	}
	return nil // already retired
}

// MembersOf reads a swarm's roster, members and retired ones, in the order
// they were added.
func (s *Store) MembersOf(ctx context.Context, swarm string) ([]domain.SwarmMember, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT swarm, name, session, copy_path, added_at, removed_at FROM swarm_members WHERE swarm = ? ORDER BY added_at, name`,
		swarm)
	if err != nil {
		return nil, fmt.Errorf("reading the roster of the swarm %s: %w", swarm, err)
	}
	defer rows.Close()
	var out []domain.SwarmMember
	for rows.Next() {
		var m domain.SwarmMember
		var session, added, removed string
		if err := rows.Scan(&m.Swarm, &m.Name, &session, &m.CopyPath, &added, &removed); err != nil {
			return nil, fmt.Errorf("reading the roster of the swarm %s: %w", swarm, err)
		}
		m.Session = domain.SessionID(session)
		m.AddedAt, _ = time.Parse(timeFmt, added)
		if removed != "" {
			m.RemovedAt, _ = time.Parse(timeFmt, removed)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// MemberOfSession reads the member a session plays, on whatever swarm, on
// the roster or retired; ok is false for a session that plays none. This is
// how a spawn knows to hand a session its board tools, and how Engine.locate
// finds a member's working copy.
func (s *Store) MemberOfSession(ctx context.Context, session domain.SessionID) (domain.SwarmMember, bool, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT swarm, name, session, copy_path, added_at, removed_at FROM swarm_members WHERE session = ?`, string(session))
	m, err := scanMember(row)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.SwarmMember{}, false, nil
	}
	if err != nil {
		return domain.SwarmMember{}, false, fmt.Errorf("reading the member %s plays: %w", session, err)
	}
	return m, true, nil
}

// MemberCopyOf reads the working copy an active member works in; ok is
// false for a session that plays no member with a copy.
func (s *Store) MemberCopyOf(ctx context.Context, session domain.SessionID) (string, bool, error) {
	m, ok, err := s.MemberOfSession(ctx, session)
	if err != nil || !ok || !m.OnRoster() || m.CopyPath == "" {
		return "", false, err
	}
	return m.CopyPath, true, nil
}

func scanMember(r rowScanner) (domain.SwarmMember, error) {
	var m domain.SwarmMember
	var session, added, removed string
	if err := r.Scan(&m.Swarm, &m.Name, &session, &m.CopyPath, &added, &removed); err != nil {
		return m, err
	}
	m.Session = domain.SessionID(session)
	m.AddedAt, _ = time.Parse(timeFmt, added)
	if removed != "" {
		m.RemovedAt, _ = time.Parse(timeFmt, removed)
	}
	return m, nil
}

// AppendPost appends a post to a swarm's board and answers its number: 1
// up, per swarm, in one transaction so two members posting at once number
// their posts in the order the board took them.
func (s *Store) AppendPost(ctx context.Context, p domain.SwarmPost) (int, error) {
	if p.From == "" {
		return 0, errors.New("a board post names who posted it")
	}
	if strings.TrimSpace(p.Text) == "" {
		return 0, errors.New("a board post carries words")
	}
	if p.At.IsZero() {
		p.At = time.Now().UTC()
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("posting to the board of %s: %w", p.Swarm, err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	var n int
	if err := tx.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(n), 0) + 1 FROM swarm_posts WHERE swarm = ?`, p.Swarm).Scan(&n); err != nil {
		return 0, fmt.Errorf("posting to the board of %s: %w", p.Swarm, err)
	}
	_, err = tx.ExecContext(ctx,
		`INSERT INTO swarm_posts (swarm, n, from_name, text, mentions, at) VALUES (?, ?, ?, ?, ?, ?)`,
		p.Swarm, n, p.From, p.Text, strings.Join(p.Mentions, ","), p.At.UTC().Format(timeFmt))
	if err != nil {
		return 0, fmt.Errorf("posting to the board of %s: %w", p.Swarm, err)
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("posting to the board of %s: %w", p.Swarm, err)
	}
	return n, nil
}

// PostsSince reads a swarm's board from post sinceN on (0: the whole
// board), oldest first.
func (s *Store) PostsSince(ctx context.Context, swarm string, sinceN int) ([]domain.SwarmPost, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT swarm, n, from_name, text, mentions, at FROM swarm_posts WHERE swarm = ? AND n > ? ORDER BY n`,
		swarm, sinceN)
	if err != nil {
		return nil, fmt.Errorf("reading the board of %s: %w", swarm, err)
	}
	defer rows.Close()
	var out []domain.SwarmPost
	for rows.Next() {
		p, err := scanPost(rows)
		if err != nil {
			return nil, fmt.Errorf("reading the board of %s: %w", swarm, err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// LastPostN reads the number of a swarm's newest post; 0 for an empty
// board.
func (s *Store) LastPostN(ctx context.Context, swarm string) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(n), 0) FROM swarm_posts WHERE swarm = ?`, swarm).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("reading the board of %s: %w", swarm, err)
	}
	return n, nil
}

func scanPost(r rowScanner) (domain.SwarmPost, error) {
	var p domain.SwarmPost
	var at, mentions string
	serr := r.Scan(&p.Swarm, &p.N, &p.From, &p.Text, &mentions, &at)
	if serr != nil {
		return p, serr
	}
	if mentions != "" {
		p.Mentions = strings.Split(mentions, ",")
	}
	parsed, perr := time.Parse(timeFmt, at)
	if perr != nil {
		return p, perr
	}
	p.At = parsed
	return p, nil
}

// ClaimMonitorWake notes the post number the monitor is being woken on,
// and reports whether this call is the one that claims the wake: it
// succeeds once per quiet spell, because it only moves the note forward —
// two callers racing one all-quiet moment cannot both wake the monitor.
func (s *Store) ClaimMonitorWake(ctx context.Context, swarm string, n int) (bool, error) {
	if n <= 0 {
		return false, nil
	}
	res, err := s.db.ExecContext(ctx,
		`UPDATE swarms SET monitor_wake_n = ? WHERE id = ? AND monitor_wake_n < ?`, n, swarm, n)
	if err != nil {
		return false, fmt.Errorf("claiming the monitor's wake on %s: %w", swarm, err)
	}
	if c, _ := res.RowsAffected(); c > 0 {
		return true, nil
	}
	return false, nil
}

// MonitorWakeN reads the post number the monitor was last woken on.
func (s *Store) MonitorWakeN(ctx context.Context, swarm string) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT monitor_wake_n FROM swarms WHERE id = ?`, swarm).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("reading the monitor's wake on %s: %w", swarm, err)
	}
	return n, nil
}
