package state

import (
	"context"
	"time"

	"github.com/morphis/gummi/internal/domain"
)

// LastTurn is the newest of a session's stored conversation: the agent's
// last reply in full, and when anything was last written.
type LastTurn struct {
	Reply string
	At    time.Time
}

// LastTurns reads every stored conversation's LastTurn in two queries.
func (s *Store) LastTurns(ctx context.Context) (map[domain.SessionID]LastTurn, error) {
	out := map[domain.SessionID]LastTurn{}
	scan := func(query string, set func(*LastTurn, string)) error {
		rows, err := s.db.QueryContext(ctx, query)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id, v string
			if err := rows.Scan(&id, &v); err != nil {
				return err
			}
			t := out[domain.SessionID(id)]
			set(&t, v)
			out[domain.SessionID(id)] = t
		}
		return rows.Err()
	}
	err := scan(`SELECT session_id, content FROM conversation_messages WHERE seq IN
		(SELECT MAX(seq) FROM conversation_messages WHERE author = 'assistant' AND content <> '' GROUP BY session_id)`,
		func(t *LastTurn, v string) { t.Reply = v })
	if err != nil {
		return nil, err
	}
	err = scan(`SELECT session_id, MAX(at) FROM conversation_messages GROUP BY session_id`,
		func(t *LastTurn, v string) { t.At, _ = time.Parse(timeFmt, v) })
	return out, err
}
