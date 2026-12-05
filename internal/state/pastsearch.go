package state

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/morphis/gummi/internal/domain"
)

// PastMessage is one turn of a session's stored conversation, as
// PastMessages finds it.
type PastMessage struct {
	Feature domain.FeatureID
	// At is when the turn was written; zero for a turn stored before
	// turns carried a time.
	At      time.Time
	Author  string
	Content string
}

// PastQuery is what PastMessages looks for. Every term must appear in a
// turn (case-insensitive, ASCII); Card, when set, keeps to one card's
// conversation, and Skip leaves one out (the asking card's own). Limit
// caps the answer, newest first; Card with no terms reads that
// conversation oldest first.
type PastQuery struct {
	Terms []string
	Card  domain.FeatureID
	Skip  domain.FeatureID
	Limit int
}

// PastMessages searches what every session said: the person's and the
// agent's turns of each stored conversation (session_messages). It is
// what the past_search tool reads (DESIGN §30), so a session can find
// what an earlier one said and did in this workspace.
func (s *Store) PastMessages(ctx context.Context, q PastQuery) ([]PastMessage, error) {
	where := []string{"author IN ('user', 'assistant')", "content != ''"}
	var args []any
	if q.Card != "" {
		where = append(where, "feature_id = ?")
		args = append(args, string(q.Card))
	}
	if q.Skip != "" {
		where = append(where, "feature_id != ?")
		args = append(args, string(q.Skip))
	}
	for _, t := range q.Terms {
		where = append(where, `content LIKE ? ESCAPE '\'`)
		args = append(args, "%"+likeEscape(t)+"%")
	}
	order := "seq DESC"
	if q.Card != "" && len(q.Terms) == 0 {
		order = "ord ASC"
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 20
	}
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, `
		SELECT feature_id, at, author, content FROM session_messages
		WHERE `+strings.Join(where, " AND ")+`
		ORDER BY `+order+` LIMIT ?`, args...) // #nosec G202 -- the clauses are fixed strings; every value is a bound argument
	if err != nil {
		return nil, fmt.Errorf("searching past conversations: %w", err)
	}
	defer rows.Close()
	var out []PastMessage
	for rows.Next() {
		var m PastMessage
		var fid, at string
		if err := rows.Scan(&fid, &at, &m.Author, &m.Content); err != nil {
			return nil, err
		}
		m.Feature = domain.FeatureID(fid)
		if at != "" {
			if m.At, err = time.Parse(timeFmt, at); err != nil {
				return nil, fmt.Errorf("corrupt session_messages timestamp %q: %w", at, err)
			}
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// likeEscape escapes LIKE's wildcards in a literal term.
func likeEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}
