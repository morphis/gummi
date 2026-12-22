package state

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/morphis/gummi/internal/domain"
)

// AttachmentRef is one image a user turn carried, durable enough to
// survive a restart alongside the transcript entry it was sent on: the
// store id a later read serves from, the name it was uploaded under, its
// media type, and its size.
type AttachmentRef struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	MediaType string `json:"mediaType"`
	Size      int64  `json:"size"`
}

// ConversationMessage is one persisted transcript turn.
type ConversationMessage struct {
	Author  string // "user" | "assistant" | "system" | "tool"
	Content string
	// Tool-authored turns only: the call's outcome ("", "ok", "fail"),
	// its captured output, and its bounded JSON input arguments, so the
	// evidence survives a restart.
	ToolStatus string
	ToolOutput string
	ToolInput  json.RawMessage
	// AnsweredBy carries the ask-answerer stamp on a user-authored turn
	// that is the echo of an ask_user answer rather than a typed message
	// ("autopilot" when the unattended loop answered its own question).
	// It must survive save/load or the session-event mirror's skip of that
	// echo silently fails on the first save after a restart. Empty for
	// every turn a person typed and for all legacy rows, both of which
	// read as "not stamped" and mirror as today.
	AnsweredBy string
	// Images are the attachments a user turn carried, in order. Empty for
	// every turn without one and for all legacy rows.
	Images []AttachmentRef
	// At is when the turn was written and By who typed a user turn (a
	// person's actor, or gummi's own: a run's report, an objective). A
	// thread places a workflow run among the turns, and folds an ended
	// one once a person spoke after it, by these, so they survive a
	// restart. Zero and empty on every legacy row.
	At time.Time
	By string
}

// encodeImages JSON-encodes a message's attachment refs for storage, "" for
// none so a legacy or image-less row round-trips as an empty column.
func encodeImages(refs []AttachmentRef) (string, error) {
	if len(refs) == 0 {
		return "", nil
	}
	b, err := json.Marshal(refs)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// decodeImages is encodeImages's inverse; "" decodes to no images.
func decodeImages(s string) ([]AttachmentRef, error) {
	if s == "" {
		return nil, nil
	}
	var refs []AttachmentRef
	if err := json.Unmarshal([]byte(s), &refs); err != nil {
		return nil, err
	}
	return refs, nil
}

// ConversationSnapshot is the durable record of a feature's agent session,
// written by the engine and reloaded on restart. It uses primitive
// fields so the state layer needn't depend on engine/agent types.
type ConversationSnapshot struct {
	Session      domain.SessionID
	Stage        domain.Stage
	Role         string
	State        string
	AgentSession string // backend session id (its on-disk log), "" if none
	SpendCredits float64
	// SpendCreditEquivalent says SpendCredits is already booked in gummi
	// credits. False identifies a legacy raw snapshot, whose old token
	// fallback must remain available until new usage converts it.
	SpendCreditEquivalent bool
	SpendIn               int64
	SpendOut              int64
	SpendModel            string
	Activity              []string
	// Error is the last run error's text, persisted so a failed run can be
	// reconstructed into the needs-attention queue after a restart. Empty
	// for clean sessions.
	Error string
	// Exhausted is true when this session stopped because the session's
	// envelope ran out rather than because it was finished. A resume reads
	// it to tell a stage that still owes work from one that is done — see
	// the migration note in store.go.
	Exhausted bool
	// StartedAt is when this session generation began (RFC3339Nano),
	// stamped once when the session is first created and carried
	// unchanged across saves within the same generation. It doubles as
	// an idempotency discriminator for mirrored event-log writes, and
	// anchors the session boundary when a session's history is rendered.
	// Empty for legacy rows saved before this column existed.
	StartedAt  string
	Transcript []ConversationMessage
}

// activitySep joins activity lines for storage; tool-call strings never
// contain a newline (they are short labels), so this round-trips.
const activitySep = "\n"

// SaveConversation upserts a session snapshot and replaces its transcript,
// atomically. The feature must exist (FK).
func (s *Store) SaveConversation(ctx context.Context, snap ConversationSnapshot) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after commit

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO conversations (session_id, stage, role, state, agent_session,
			spend_credits, spend_credit_equivalent, spend_in, spend_out, spend_model, activity, error,
			exhausted, updated_at, started_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(session_id) DO UPDATE SET
			stage=excluded.stage, role=excluded.role,
			state=excluded.state, agent_session=excluded.agent_session,
			spend_credits=excluded.spend_credits, spend_credit_equivalent=excluded.spend_credit_equivalent,
			spend_in=excluded.spend_in, spend_out=excluded.spend_out, spend_model=excluded.spend_model,
			activity=excluded.activity, error=excluded.error,
			exhausted=excluded.exhausted,
			updated_at=excluded.updated_at, started_at=excluded.started_at`,
		string(snap.Session), string(snap.Stage), snap.Role, snap.State, snap.AgentSession,
		snap.SpendCredits, snap.SpendCreditEquivalent, snap.SpendIn, snap.SpendOut, snap.SpendModel,
		strings.Join(snap.Activity, activitySep), snap.Error, snap.Exhausted,
		time.Now().UTC().Format(timeFmt), snap.StartedAt); err != nil {
		return fmt.Errorf("saving session %s: %w", snap.Session, err)
	}

	if _, err := tx.ExecContext(ctx,
		`DELETE FROM conversation_messages WHERE session_id = ?`, string(snap.Session)); err != nil {
		return err
	}
	for i, m := range snap.Transcript {
		images, err := encodeImages(m.Images)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO conversation_messages (session_id, ord, author, content, tool_status, tool_output, tool_input, answered_by, images, at, by_actor)
			VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
			string(snap.Session), i, m.Author, m.Content, m.ToolStatus, m.ToolOutput, string(m.ToolInput), m.AnsweredBy, images, formatAt(m.At), m.By); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// DeleteSession removes a feature's persisted session (and messages).
func (s *Store) DeleteConversation(ctx context.Context, id domain.SessionID) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM conversations WHERE session_id = ?`, string(id))
	return err
}

// LoadConversations returns every persisted session with its transcript,
// ordered by feature number.
func (s *Store) LoadConversations(ctx context.Context) ([]ConversationSnapshot, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT s.session_id, s.stage, s.role, s.state, s.agent_session,
			s.spend_credits, s.spend_credit_equivalent, s.spend_in, s.spend_out, s.spend_model, s.activity, s.error,
			s.exhausted, s.started_at
		FROM conversations s JOIN sessions f ON f.id = s.session_id
		ORDER BY f.num`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []ConversationSnapshot
	for rows.Next() {
		var snap ConversationSnapshot
		var fid, stage, activity string
		if err := rows.Scan(&fid, &stage, &snap.Role, &snap.State, &snap.AgentSession,
			&snap.SpendCredits, &snap.SpendCreditEquivalent, &snap.SpendIn, &snap.SpendOut, &snap.SpendModel, &activity, &snap.Error,
			&snap.Exhausted, &snap.StartedAt); err != nil {
			return nil, err
		}
		snap.Session = domain.SessionID(fid)
		snap.Stage = domain.Stage(stage)
		if activity != "" {
			snap.Activity = strings.Split(activity, activitySep)
		}
		out = append(out, snap)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	for i := range out {
		msgs, err := s.loadMessages(ctx, out[i].Session)
		if err != nil {
			return nil, err
		}
		out[i].Transcript = msgs
	}
	return out, nil
}

func (s *Store) loadMessages(ctx context.Context, id domain.SessionID) ([]ConversationMessage, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT author, content, tool_status, tool_output, tool_input, answered_by, images, at, by_actor
		FROM conversation_messages WHERE session_id = ? ORDER BY ord`, string(id))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ConversationMessage
	for rows.Next() {
		var m ConversationMessage
		var toolInput, images, at string
		if err := rows.Scan(&m.Author, &m.Content, &m.ToolStatus, &m.ToolOutput, &toolInput, &m.AnsweredBy, &images, &at, &m.By); err != nil {
			return nil, err
		}
		if toolInput != "" {
			m.ToolInput = json.RawMessage(toolInput)
		}
		if at != "" {
			m.At, _ = time.Parse(timeFmt, at) // an unreadable stamp reads as none, as on a legacy row
		}
		if m.Images, err = decodeImages(images); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// formatAt is a turn's stamp as stored: "" for none.
func formatAt(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(timeFmt)
}
