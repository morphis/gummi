package state

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/morphis/gummi/internal/domain"
)

// ErrChannelNotFound is returned when a channel ID has no row.
var ErrChannelNotFound = errors.New("channel not found")

const channelCols = `id, topic, instructions, pool_cents, default_envelope_cents,
	auto_spawn, ambient_mode, rollup_posts, max_concurrent, default_backend, default_model, default_effort,
	created_at, updated_at, archived_at`

// CreateChannel inserts a new channel. Zero timestamps are filled with now.
func (s *Store) CreateChannel(ctx context.Context, ch *domain.Channel) error {
	if err := ch.Validate(); err != nil {
		return err
	}
	now := time.Now().UTC()
	if ch.CreatedAt.IsZero() {
		ch.CreatedAt = now
	}
	if ch.UpdatedAt.IsZero() {
		ch.UpdatedAt = ch.CreatedAt
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO channels (
		id, topic, instructions, pool_cents, default_envelope_cents,
		auto_spawn, ambient_mode, rollup_posts, max_concurrent, default_backend, default_model, default_effort,
		created_at, updated_at, archived_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '')`,
		string(ch.ID), ch.Topic, ch.Instructions, ch.Pool, ch.DefaultEnvelope,
		ch.AutoSpawn, ch.AmbientMode, ch.RollupPosts, ch.MaxConcurrent, ch.DefaultBackend, ch.DefaultModel, ch.DefaultEffort,
		ch.CreatedAt.UTC().Format(timeFmt), ch.UpdatedAt.UTC().Format(timeFmt))
	if err != nil {
		return fmt.Errorf("creating channel #%s: %w", ch.ID, err)
	}
	return nil
}

// GetChannel loads one channel by its slug ID.
func (s *Store) GetChannel(ctx context.Context, id domain.ChannelID) (domain.Channel, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+channelCols+` FROM channels WHERE id = ?`, string(id))
	ch, err := scanChannel(row)
	if errors.Is(err, sql.ErrNoRows) {
		return ch, fmt.Errorf("channel #%s: %w", id, ErrChannelNotFound)
	}
	return ch, err
}

// ListChannels returns all non-archived channels ordered by creation time.
func (s *Store) ListChannels(ctx context.Context) ([]domain.Channel, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+channelCols+` FROM channels WHERE archived_at = '' ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Channel
	for rows.Next() {
		ch, err := scanChannel(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, ch)
	}
	return out, rows.Err()
}

// UpdateChannel persists editable fields on an existing channel.
func (s *Store) UpdateChannel(ctx context.Context, ch *domain.Channel) error {
	if err := ch.Validate(); err != nil {
		return err
	}
	ch.UpdatedAt = time.Now().UTC()
	res, err := s.db.ExecContext(ctx, `UPDATE channels SET
		topic = ?, instructions = ?, pool_cents = ?, default_envelope_cents = ?,
		auto_spawn = ?, ambient_mode = ?, rollup_posts = ?, max_concurrent = ?, default_backend = ?, default_model = ?,
		default_effort = ?, updated_at = ?
	WHERE id = ?`,
		ch.Topic, ch.Instructions, ch.Pool, ch.DefaultEnvelope,
		ch.AutoSpawn, ch.AmbientMode, ch.RollupPosts, ch.MaxConcurrent, ch.DefaultBackend, ch.DefaultModel,
		ch.DefaultEffort, ch.UpdatedAt.UTC().Format(timeFmt), string(ch.ID))
	if err != nil {
		return fmt.Errorf("updating channel #%s: %w", ch.ID, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("channel #%s: %w", ch.ID, ErrChannelNotFound)
	}
	return nil
}

// ArchiveChannel soft-archives a channel.
func (s *Store) ArchiveChannel(ctx context.Context, id domain.ChannelID) error {
	now := time.Now().UTC().Format(timeFmt)
	res, err := s.db.ExecContext(ctx,
		`UPDATE channels SET archived_at = ?, updated_at = ? WHERE id = ?`, now, now, string(id))
	if err != nil {
		return fmt.Errorf("archiving channel #%s: %w", id, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("channel #%s: %w", id, ErrChannelNotFound)
	}
	return nil
}

func scanChannel(r rowScanner) (domain.Channel, error) {
	var ch domain.Channel
	var id, created, updated, archived string
	var autoSpawn, ambientMode, rollupPosts int
	err := r.Scan(
		&id, &ch.Topic, &ch.Instructions, &ch.Pool, &ch.DefaultEnvelope,
		&autoSpawn, &ambientMode, &rollupPosts, &ch.MaxConcurrent, &ch.DefaultBackend, &ch.DefaultModel, &ch.DefaultEffort,
		&created, &updated, &archived,
	)
	if err != nil {
		return ch, err
	}
	ch.ID = domain.ChannelID(id)
	ch.AutoSpawn = autoSpawn == 1
	ch.AmbientMode = ambientMode == 1
	ch.RollupPosts = rollupPosts == 1
	if ch.CreatedAt, err = parseOptTime(created); err != nil {
		return ch, fmt.Errorf("channel #%s: corrupt created_at %q", id, created)
	}
	if ch.UpdatedAt, err = parseOptTime(updated); err != nil {
		return ch, fmt.Errorf("channel #%s: corrupt updated_at %q", id, updated)
	}
	if ch.ArchivedAt, err = parseOptTime(archived); err != nil {
		return ch, fmt.Errorf("channel #%s: corrupt archived_at %q", id, archived)
	}
	return ch, nil
}

// CreateChannelMessage appends a top-level message to a channel and stamps its ID.
func (s *Store) CreateChannelMessage(ctx context.Context, msg *domain.ChannelMessage) error {
	if msg.CreatedAt.IsZero() {
		msg.CreatedAt = time.Now().UTC()
	}
	if msg.AuthorType == "" {
		msg.AuthorType = domain.ChannelAuthorHuman
	}
	attJSON := "[]"
	if len(msg.Attachments) > 0 {
		b, err := json.Marshal(msg.Attachments)
		if err != nil {
			return fmt.Errorf("marshaling channel attachments: %w", err)
		}
		attJSON = string(b)
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO channel_messages (
		channel_id, author_type, author_name, session_id, is_thread_root, body, attachments, created_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		string(msg.ChannelID), msg.AuthorType, msg.AuthorName, string(msg.SessionID),
		msg.IsThreadRoot, msg.Body, attJSON, msg.CreatedAt.UTC().Format(timeFmt))
	if err != nil {
		return fmt.Errorf("creating message in #%s: %w", msg.ChannelID, err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return err
	}
	msg.ID = id
	return nil
}

// AttachMessageThread binds a newly minted thread session to an existing
// channel message as its thread root.
func (s *Store) AttachMessageThread(ctx context.Context, msgID int64, sessionID domain.SessionID) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE channel_messages SET session_id = ?, is_thread_root = 1 WHERE id = ?`,
		string(sessionID), msgID)
	return err
}

// GetChannelMessage loads one message by its row ID.
func (s *Store) GetChannelMessage(ctx context.Context, msgID int64) (domain.ChannelMessage, error) {
	row := s.db.QueryRowContext(ctx, `SELECT id, channel_id, author_type, author_name, session_id, is_thread_root, body, attachments, created_at
		FROM channel_messages WHERE id = ?`, msgID)
	msg, err := scanChannelMessage(row)
	if errors.Is(err, sql.ErrNoRows) {
		return msg, ErrNotFound
	}
	return msg, err
}

// ListChannelMessages returns the latest limit messages in chronological order
// (limit <= 0 returns all messages, capped at 500).
func (s *Store) ListChannelMessages(ctx context.Context, channelID domain.ChannelID, limit int) ([]domain.ChannelMessage, error) {
	if limit <= 0 || limit > 500 {
		limit = 500
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, channel_id, author_type, author_name, session_id, is_thread_root, body, attachments, created_at
		FROM (
			SELECT id, channel_id, author_type, author_name, session_id, is_thread_root, body, attachments, created_at
			FROM channel_messages
			WHERE channel_id = ?
			ORDER BY id DESC
			LIMIT ?
		) ORDER BY id ASC`, string(channelID), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.ChannelMessage
	for rows.Next() {
		msg, err := scanChannelMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, msg)
	}
	return out, rows.Err()
}

// ListChannelMessagesBefore returns up to limit messages in channelID with
// id < beforeID, ordered chronologically. Used to supply ambient context to a
// newly started thread.
func (s *Store) ListChannelMessagesBefore(ctx context.Context, channelID domain.ChannelID, beforeID int64, limit int) ([]domain.ChannelMessage, error) {
	if limit <= 0 || limit > 100 {
		limit = 12
	}
	if beforeID <= 0 {
		return s.ListChannelMessages(ctx, channelID, limit)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, channel_id, author_type, author_name, session_id, is_thread_root, body, attachments, created_at
		FROM (
			SELECT id, channel_id, author_type, author_name, session_id, is_thread_root, body, attachments, created_at
			FROM channel_messages
			WHERE channel_id = ? AND id < ?
			ORDER BY id DESC
			LIMIT ?
		) ORDER BY id ASC`, string(channelID), beforeID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.ChannelMessage
	for rows.Next() {
		msg, err := scanChannelMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, msg)
	}
	return out, rows.Err()
}

func scanChannelMessage(r rowScanner) (domain.ChannelMessage, error) {
	var msg domain.ChannelMessage
	var cid, sid, attJSON, created string
	var isRoot int
	err := r.Scan(&msg.ID, &cid, &msg.AuthorType, &msg.AuthorName, &sid, &isRoot, &msg.Body, &attJSON, &created)
	if err != nil {
		return msg, err
	}
	msg.ChannelID = domain.ChannelID(cid)
	msg.SessionID = domain.SessionID(sid)
	msg.IsThreadRoot = isRoot == 1
	if attJSON != "" && attJSON != "[]" {
		_ = json.Unmarshal([]byte(attJSON), &msg.Attachments)
	}
	if msg.CreatedAt, err = parseOptTime(created); err != nil {
		return msg, fmt.Errorf("channel message %d: corrupt created_at %q", msg.ID, created)
	}
	return msg, nil
}

// ListChannelSessions returns all sessions belonging to channelID, newest first.
func (s *Store) ListChannelSessions(ctx context.Context, channelID domain.ChannelID) ([]domain.Session, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+sessionCols+` FROM sessions WHERE channel_id = ? ORDER BY updated_at DESC, num DESC`,
		string(channelID))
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

// ChannelPoolCommitted reports the total realized spend (in credits) across all
// sessions in channelID, plus the sum of remaining reserved envelopes on open
// sessions, so the engine can enforce the channel's pool ceiling without
// over-committing concurrent threads.
func (s *Store) ChannelPoolCommitted(ctx context.Context, channelID domain.ChannelID) (spent float64, reserved int, err error) {
	sessions, err := s.ListChannelSessions(ctx, channelID)
	if err != nil {
		return 0, 0, err
	}
	for _, f := range sessions {
		spent += f.Spend.CreditEquivalent()
		if f.Stage != domain.StageDone {
			if f.Budget.Envelope > 0 {
				reserved += f.Budget.Envelope
			}
		} else {
			// Closed sessions only commit what they actually spent.
			reserved += int(f.Spend.CreditEquivalent() + 0.5)
		}
	}
	return spent, reserved, nil
}

// ListChannelSchedules returns all schedules bound to channelID.
func (s *Store) ListChannelSchedules(ctx context.Context, channelID domain.ChannelID) ([]domain.Schedule, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+scheduleCols+` FROM schedules WHERE channel_id = ? ORDER BY name ASC`,
		string(channelID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Schedule
	for rows.Next() {
		sc, err := scanSchedule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sc)
	}
	return out, rows.Err()
}
