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
	Session domain.SessionID
	// At is when the turn was written; zero for a turn stored before
	// turns carried a time.
	At      time.Time
	Author  string
	Content string
	// Ord is the turn's place in its session's transcript, the From a
	// read starts at to show the thread around it.
	Ord int
	// Matched is how many of the query's terms the turn holds: every one,
	// unless the query was Any.
	Matched int
}

// PastQuery is what PastMessages looks for. Every term must appear in a
// turn (case-insensitive, ASCII), or with Any at least one, the turns
// holding the most terms first; Session, when set, keeps to one session's
// conversation, and Skip leaves one out (the asking session's own). Limit
// caps the answer, newest first; Session with no terms reads that
// conversation oldest first, from the turn whose Ord is From on.
type PastQuery struct {
	Terms   []string
	Any     bool
	Session domain.SessionID
	Skip    domain.SessionID
	From    int
	Limit   int
}

// PastMessages searches what every session said: the person's and the
// agent's turns of each stored conversation (session_messages). It is
// what the past_search tool reads (DESIGN §30), so a session can find
// what an earlier one said and did in this workspace.
func (s *Store) PastMessages(ctx context.Context, q PastQuery) ([]PastMessage, error) {
	where := []string{"author IN ('user', 'assistant')", "content != ''"}
	var args []any
	if q.Session != "" {
		where = append(where, "session_id = ?")
		args = append(args, string(q.Session))
	}
	if q.Skip != "" {
		where = append(where, "session_id != ?")
		args = append(args, string(q.Skip))
	}
	// matched counts the terms a turn holds: LIKE is 0 or 1. Its own
	// arguments come first, as they stand first in the statement.
	matched := "0"
	var matchArgs []any
	if len(q.Terms) > 0 {
		likes := make([]string, len(q.Terms))
		for i, t := range q.Terms {
			likes[i] = `(content LIKE ? ESCAPE '\')`
			matchArgs = append(matchArgs, "%"+likeEscape(t)+"%")
		}
		matched = strings.Join(likes, " + ")
		if q.Any {
			where = append(where, "("+strings.Join(likes, " OR ")+")")
		} else {
			where = append(where, likes...)
		}
		args = append(args, matchArgs...)
	}
	order := "seq DESC"
	if q.Any {
		order = "matched DESC, seq DESC"
	}
	if q.Session != "" && len(q.Terms) == 0 {
		order = "ord ASC"
		if q.From > 0 {
			where = append(where, "ord >= ?")
			args = append(args, q.From)
		}
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 20
	}
	args = append(append(matchArgs, args...), limit)
	rows, err := s.db.QueryContext(ctx, `
		SELECT session_id, at, author, content, ord, `+matched+` AS matched FROM conversation_messages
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
		if err := rows.Scan(&fid, &at, &m.Author, &m.Content, &m.Ord, &m.Matched); err != nil {
			return nil, err
		}
		m.Session = domain.SessionID(fid)
		if at != "" {
			if m.At, err = time.Parse(timeFmt, at); err != nil {
				return nil, fmt.Errorf("corrupt conversation_messages timestamp %q: %w", at, err)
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
