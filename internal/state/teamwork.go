package state

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/morphis/gummi/internal/domain"
)

const (
	teamworkCols  = `id, sentinel, swarm, orchestrator, success_auditor, project, dir, phase, integrity, gate_mode, generation, created_at`
	milestoneCols = `teamwork, n, title, state, gate, notes, depends_on, track, assignees, evidence, updated_at`
)

// A teamwork's rows (DESIGN §3y): the teamwork itself — Sentinel, the
// roster's swarm, the orchestrator, the project's directory, the phase and
// the integrity mode — and its milestone ledger. Both are small, and both
// are data: the ledger is rows the coordinator maintains with tools, and
// nothing here advances a stage for anyone.

// CreateTeamwork records a new teamwork for Sentinel. It fails when
// Sentinel already runs one.
func (s *Store) CreateTeamwork(ctx context.Context, tw domain.Teamwork) error {
	if tw.ID == "" || tw.Sentinel == "" {
		return errors.New("a teamwork needs an id and a sentinel")
	}
	if tw.CreatedAt.IsZero() {
		tw.CreatedAt = time.Now().UTC()
	}
	if tw.Phase == "" {
		tw.Phase = domain.PhaseScoping
	}
	if tw.Integrity == "" {
		tw.Integrity = domain.IntegrityDevelopment
	}
	if tw.GateMode == "" {
		tw.GateMode = domain.GateModeAutonomous
	}
	if tw.Generation <= 0 {
		tw.Generation = 1
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO teamworks (`+teamworkCols+`)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		tw.ID, string(tw.Sentinel), tw.Swarm, string(tw.Orchestrator), string(tw.SuccessAuditor), tw.Project, tw.Dir,
		tw.Phase, tw.Integrity, tw.GateMode, tw.Generation, tw.CreatedAt.UTC().Format(timeFmt))
	if err != nil {
		return fmt.Errorf("recording the teamwork of %s: %w", tw.Sentinel, err)
	}
	return nil
}

// TeamworkOf reads the teamwork a session runs as Sentinel; ok is false
// for a session that runs none.
func (s *Store) TeamworkOf(ctx context.Context, sentinel domain.SessionID) (domain.Teamwork, bool, error) {
	tw, err := scanTeamwork(s.db.QueryRowContext(ctx,
		`SELECT `+teamworkCols+` FROM teamworks WHERE sentinel = ?`,
		string(sentinel)))
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Teamwork{}, false, nil
	}
	if err != nil {
		return domain.Teamwork{}, false, fmt.Errorf("reading the teamwork %s runs: %w", sentinel, err)
	}
	return tw, true, nil
}

// TeamworkByOrchestrator reads the teamwork a session orchestrates.
func (s *Store) TeamworkByOrchestrator(ctx context.Context, orchestrator domain.SessionID) (domain.Teamwork, bool, error) {
	tw, err := scanTeamwork(s.db.QueryRowContext(ctx,
		`SELECT `+teamworkCols+` FROM teamworks WHERE orchestrator = ?`,
		string(orchestrator)))
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Teamwork{}, false, nil
	}
	if err != nil {
		return domain.Teamwork{}, false, fmt.Errorf("reading the teamwork %s orchestrates: %w", orchestrator, err)
	}
	return tw, true, nil
}

// TeamworkBySuccessAuditor reads the teamwork a session audits as Success Auditor.
func (s *Store) TeamworkBySuccessAuditor(ctx context.Context, auditor domain.SessionID) (domain.Teamwork, bool, error) {
	if auditor == "" {
		return domain.Teamwork{}, false, nil
	}
	tw, err := scanTeamwork(s.db.QueryRowContext(ctx,
		`SELECT `+teamworkCols+` FROM teamworks WHERE success_auditor = ?`,
		string(auditor)))
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Teamwork{}, false, nil
	}
	if err != nil {
		return domain.Teamwork{}, false, fmt.Errorf("reading the teamwork %s audits: %w", auditor, err)
	}
	return tw, true, nil
}

// SetTeamworkSuccessAuditor records the Success Auditor session for a teamwork.
func (s *Store) SetTeamworkSuccessAuditor(ctx context.Context, teamworkID string, auditor domain.SessionID) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE teamworks SET success_auditor = ? WHERE id = ?`,
		string(auditor), teamworkID)
	if err != nil {
		return fmt.Errorf("setting success auditor of teamwork %s: %w", teamworkID, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("setting success auditor of teamwork %s: %w", teamworkID, sql.ErrNoRows)
	}
	return nil
}

// IncrementTeamworkGeneration atomically increments a teamwork's orchestrator
// handoff generation and returns the new generation number.
func (s *Store) IncrementTeamworkGeneration(ctx context.Context, teamworkID string) (int, error) {
	var gen int
	err := s.db.QueryRowContext(ctx,
		`UPDATE teamworks
		 SET generation = CASE WHEN generation < 1 THEN 2 ELSE generation + 1 END
		 WHERE id = ?
		 RETURNING generation`,
		teamworkID).Scan(&gen)
	if err != nil {
		return 0, fmt.Errorf("incrementing generation of teamwork %s: %w", teamworkID, err)
	}
	return gen, nil
}

// TeamworkByID reads one teamwork.
func (s *Store) TeamworkByID(ctx context.Context, id string) (domain.Teamwork, error) {
	tw, err := scanTeamwork(s.db.QueryRowContext(ctx,
		`SELECT `+teamworkCols+` FROM teamworks WHERE id = ?`, id))
	if err != nil {
		return domain.Teamwork{}, fmt.Errorf("reading the teamwork %s: %w", id, err)
	}
	return tw, nil
}

// TeamworkBySwarm reads the teamwork a roster serves, when it serves one.
func (s *Store) TeamworkBySwarm(ctx context.Context, swarm string) (domain.Teamwork, bool, error) {
	tw, err := scanTeamwork(s.db.QueryRowContext(ctx,
		`SELECT `+teamworkCols+` FROM teamworks WHERE swarm = ?`, swarm))
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Teamwork{}, false, nil
	}
	if err != nil {
		return domain.Teamwork{}, false, fmt.Errorf("reading the teamwork of the roster %s: %w", swarm, err)
	}
	return tw, true, nil
}

// TeamworkChild is one child session belonging to a teamwork or swarm
// (either a teamwork's Project Orchestrator or a roster member).
type TeamworkChild struct {
	Session      domain.SessionID
	Name         string
	Kind         string // "team" or "swarm"
	Orchestrator bool
	Active       bool
}

// TeamworkChildrenBySentinel returns every teamwork's and plain swarm's child
// sessions keyed by the owning top-level session ID (Sentinel for teamworks,
// coordinator for plain swarms). Active is true for the orchestrator and
// on-roster members, false for retired members.
func (s *Store) TeamworkChildrenBySentinel(ctx context.Context) (map[domain.SessionID][]TeamworkChild, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT sentinel, orchestrator, 'orchestrator', 1, 1, 'team'
		FROM teamworks
		WHERE orchestrator != ''
		UNION ALL
		SELECT sentinel, success_auditor, 'success-auditor', 0, 1, 'team'
		FROM teamworks
		WHERE success_auditor != ''
		UNION ALL
		SELECT t.sentinel, m.session, '@' || m.name, 0, CASE WHEN m.removed_at = '' THEN 1 ELSE 0 END, 'team'
		FROM swarm_members m
		JOIN teamworks t ON t.swarm = m.swarm
		WHERE m.session != ''
		UNION ALL
		SELECT s.coordinator, m.session, '@' || m.name, 0, CASE WHEN m.removed_at = '' THEN 1 ELSE 0 END, 'swarm'
		FROM swarm_members m
		JOIN swarms s ON s.id = m.swarm
		LEFT JOIN teamworks t ON t.swarm = s.id
		WHERE t.id IS NULL AND m.session != ''`)
	if err != nil {
		return nil, fmt.Errorf("listing teamwork children by sentinel: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[domain.SessionID][]TeamworkChild{}
	for rows.Next() {
		var sentinel, session, name, kind string
		var orch, active int
		if err := rows.Scan(&sentinel, &session, &name, &orch, &active, &kind); err != nil {
			return nil, fmt.Errorf("scanning teamwork child: %w", err)
		}
		if sentinel == "" || session == "" {
			continue
		}
		sid := domain.SessionID(sentinel)
		out[sid] = append(out[sid], TeamworkChild{
			Session:      domain.SessionID(session),
			Name:         name,
			Kind:         kind,
			Orchestrator: orch != 0,
			Active:       active != 0,
		})
	}
	return out, rows.Err()
}

// TeamworkChildSessions returns every session that belongs under a teamwork
// (its Project Orchestrator and every member on its roster, active or
// retired). These live inside the Teamwork pane and stay hidden from the
// workspace session rail.
func (s *Store) TeamworkChildSessions(ctx context.Context) (map[domain.SessionID]bool, error) {
	bySentinel, err := s.TeamworkChildrenBySentinel(ctx)
	if err != nil {
		return nil, err
	}
	out := map[domain.SessionID]bool{}
	for _, kids := range bySentinel {
		for _, k := range kids {
			out[k.Session] = true
		}
	}
	return out, nil
}

func scanTeamwork(r rowScanner) (domain.Teamwork, error) {
	var tw domain.Teamwork
	var sentinel, orchestrator, successAuditor, created string
	if err := r.Scan(&tw.ID, &sentinel, &tw.Swarm, &orchestrator, &successAuditor, &tw.Project, &tw.Dir, &tw.Phase, &tw.Integrity, &tw.GateMode, &tw.Generation, &created); err != nil {
		return tw, err
	}
	tw.Sentinel = domain.SessionID(sentinel)
	tw.Orchestrator = domain.SessionID(orchestrator)
	tw.SuccessAuditor = domain.SessionID(successAuditor)
	if tw.GateMode == "" {
		tw.GateMode = domain.GateModeAutonomous
	}
	if tw.Generation <= 0 {
		tw.Generation = 1
	}
	parsed, terr := time.Parse(timeFmt, created)
	if terr != nil {
		return tw, fmt.Errorf("parsing the teamwork's creation: %w", terr)
	}
	tw.CreatedAt = parsed
	return tw, nil
}

// UpdateTeamwork writes the fields a teamwork's own tools change: the
// roster, the orchestrator, the success auditor, the project, the directory,
// the phase, the integrity mode, the gate mode and the generation.
func (s *Store) UpdateTeamwork(ctx context.Context, tw domain.Teamwork) error {
	gateMode := tw.GateMode
	if gateMode == "" {
		gateMode = domain.GateModeAutonomous
	}
	gen := tw.Generation
	if gen <= 0 {
		gen = 1
	}
	res, err := s.db.ExecContext(ctx,
		`UPDATE teamworks SET swarm = ?, orchestrator = ?, success_auditor = ?, project = ?, dir = ?, phase = ?, integrity = ?, gate_mode = ?, generation = ? WHERE id = ?`,
		tw.Swarm, string(tw.Orchestrator), string(tw.SuccessAuditor), tw.Project, tw.Dir, tw.Phase, tw.Integrity, gateMode, gen, tw.ID)
	if err != nil {
		return fmt.Errorf("updating the teamwork %s: %w", tw.ID, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("updating the teamwork %s: %w", tw.ID, sql.ErrNoRows)
	}
	return nil
}

// SetPlan replaces a teamwork's milestone ledger with the plan's rows: the
// plan artifact, as the ledger carries it.
func (s *Store) SetPlan(ctx context.Context, teamwork string, milestones []domain.Milestone) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("setting the plan of %s: %w", teamwork, err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	if _, err := tx.ExecContext(ctx, `DELETE FROM teamwork_milestones WHERE teamwork = ?`, teamwork); err != nil {
		return fmt.Errorf("setting the plan of %s: %w", teamwork, err)
	}
	now := time.Now().UTC().Format(timeFmt)
	for i, m := range milestones {
		if strings.TrimSpace(m.Title) == "" {
			return fmt.Errorf("setting the plan of %s: milestone %d has no title", teamwork, i+1)
		}
		state := m.State
		if state == "" {
			state = domain.MilestonePending
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO teamwork_milestones (`+milestoneCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			teamwork, i+1, m.Title, state, m.Gate, m.Notes,
			marshalJSONInts(m.DependsOn), m.Track, marshalJSONStrings(m.Assignees), marshalJSONStrings(m.Evidence), now); err != nil {
			return fmt.Errorf("setting the plan of %s: %w", teamwork, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("setting the plan of %s: %w", teamwork, err)
	}
	return nil
}

// AddMilestone appends a milestone to a teamwork's ledger, preserving all
// existing rows. When m.N <= 0 it assigns max(n)+1.
func (s *Store) AddMilestone(ctx context.Context, m domain.Milestone) (domain.Milestone, error) {
	if m.Teamwork == "" {
		return domain.Milestone{}, errors.New("a milestone needs a teamwork id")
	}
	if strings.TrimSpace(m.Title) == "" {
		return domain.Milestone{}, fmt.Errorf("adding milestone to %s: title is required", m.Teamwork)
	}
	if m.State == "" {
		m.State = domain.MilestonePending
	}
	now := time.Now().UTC()
	m.UpdatedAt = now
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.Milestone{}, fmt.Errorf("adding milestone to %s: %w", m.Teamwork, err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	if m.N <= 0 {
		if err := tx.QueryRowContext(ctx,
			`SELECT COALESCE(MAX(n), 0) + 1 FROM teamwork_milestones WHERE teamwork = ?`,
			m.Teamwork).Scan(&m.N); err != nil {
			return domain.Milestone{}, fmt.Errorf("adding milestone to %s: %w", m.Teamwork, err)
		}
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO teamwork_milestones (`+milestoneCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		m.Teamwork, m.N, m.Title, m.State, m.Gate, m.Notes,
		marshalJSONInts(m.DependsOn), m.Track, marshalJSONStrings(m.Assignees), marshalJSONStrings(m.Evidence),
		now.Format(timeFmt)); err != nil {
		return domain.Milestone{}, fmt.Errorf("adding milestone %d to %s: %w", m.N, m.Teamwork, err)
	}
	if err := tx.Commit(); err != nil {
		return domain.Milestone{}, fmt.Errorf("adding milestone %d to %s: %w", m.N, m.Teamwork, err)
	}
	return m, nil
}

// Milestones reads a teamwork's ledger in plan order.
func (s *Store) Milestones(ctx context.Context, teamwork string) ([]domain.Milestone, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+milestoneCols+` FROM teamwork_milestones WHERE teamwork = ? ORDER BY n`, teamwork)
	if err != nil {
		return nil, fmt.Errorf("reading the milestones of %s: %w", teamwork, err)
	}
	defer rows.Close()
	var out []domain.Milestone
	for rows.Next() {
		m, err := scanMilestone(rows)
		if err != nil {
			return nil, fmt.Errorf("reading the milestones of %s: %w", teamwork, err)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// UpdateMilestone writes one milestone's state and notes.
func (s *Store) UpdateMilestone(ctx context.Context, teamwork string, n int, state, notes string) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE teamwork_milestones SET state = ?, notes = ?, updated_at = ? WHERE teamwork = ? AND n = ?`,
		state, notes, time.Now().UTC().Format(timeFmt), teamwork, n)
	if err != nil {
		return fmt.Errorf("updating milestone %d of %s: %w", n, teamwork, err)
	}
	if c, _ := res.RowsAffected(); c == 0 {
		return fmt.Errorf("updating milestone %d of %s: no such milestone", n, teamwork)
	}
	return nil
}

// MilestonePatch carries optional fields to update on a milestone row.
// Nil fields are left untouched.
type MilestonePatch struct {
	Title     *string
	State     *string
	Gate      *string
	Notes     *string
	DependsOn *[]int
	Track     *string
	Assignees *[]string
	Evidence  *[]string
}

// PatchMilestone updates the non-nil fields of one milestone row.
func (s *Store) PatchMilestone(ctx context.Context, teamwork string, n int, patch MilestonePatch) error {
	if patch.Title != nil && strings.TrimSpace(*patch.Title) == "" {
		return fmt.Errorf("patching milestone %d of %s: title cannot be empty", n, teamwork)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("patching milestone %d of %s: %w", n, teamwork, err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit

	m, err := scanMilestone(tx.QueryRowContext(ctx,
		`SELECT `+milestoneCols+` FROM teamwork_milestones WHERE teamwork = ? AND n = ?`, teamwork, n))
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("patching milestone %d of %s: no such milestone", n, teamwork)
	}
	if err != nil {
		return fmt.Errorf("patching milestone %d of %s: %w", n, teamwork, err)
	}
	if patch.Title != nil {
		m.Title = *patch.Title
	}
	if patch.State != nil {
		m.State = *patch.State
	}
	if patch.Gate != nil {
		m.Gate = *patch.Gate
	}
	if patch.Notes != nil {
		m.Notes = *patch.Notes
	}
	if patch.DependsOn != nil {
		m.DependsOn = *patch.DependsOn
	}
	if patch.Track != nil {
		m.Track = *patch.Track
	}
	if patch.Assignees != nil {
		m.Assignees = *patch.Assignees
	}
	if patch.Evidence != nil {
		m.Evidence = *patch.Evidence
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE teamwork_milestones
		 SET title = ?, state = ?, gate = ?, notes = ?, depends_on = ?, track = ?, assignees = ?, evidence = ?, updated_at = ?
		 WHERE teamwork = ? AND n = ?`,
		m.Title, m.State, m.Gate, m.Notes,
		marshalJSONInts(m.DependsOn), m.Track, marshalJSONStrings(m.Assignees), marshalJSONStrings(m.Evidence),
		time.Now().UTC().Format(timeFmt), teamwork, n); err != nil {
		return fmt.Errorf("patching milestone %d of %s: %w", n, teamwork, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("patching milestone %d of %s: %w", n, teamwork, err)
	}
	return nil
}

func scanMilestone(r rowScanner) (domain.Milestone, error) {
	var m domain.Milestone
	var dependsOn, assignees, evidence, updated string
	if err := r.Scan(&m.Teamwork, &m.N, &m.Title, &m.State, &m.Gate, &m.Notes, &dependsOn, &m.Track, &assignees, &evidence, &updated); err != nil {
		return m, err
	}
	m.DependsOn = unmarshalJSONInts(dependsOn)
	m.Assignees = unmarshalJSONStrings(assignees)
	m.Evidence = unmarshalJSONStrings(evidence)
	m.UpdatedAt, _ = time.Parse(timeFmt, updated)
	return m, nil
}

func marshalJSONInts(in []int) string {
	if len(in) == 0 {
		return "[]"
	}
	b, err := json.Marshal(in)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func unmarshalJSONInts(raw string) []int {
	if raw == "" || raw == "[]" {
		return nil
	}
	var out []int
	if err := json.Unmarshal([]byte(raw), &out); err != nil || len(out) == 0 {
		return nil
	}
	return out
}

func marshalJSONStrings(in []string) string {
	if len(in) == 0 {
		return "[]"
	}
	b, err := json.Marshal(in)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func unmarshalJSONStrings(raw string) []string {
	if raw == "" || raw == "[]" {
		return nil
	}
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil || len(out) == 0 {
		return nil
	}
	return out
}
