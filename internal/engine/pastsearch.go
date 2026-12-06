package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/state"
)

// past_search: what earlier sessions in this workspace said and did
// (DESIGN §30). Every session works in the one workspace, so the next one
// should not start blind: beside the memory and the skill pack, a session
// may search the threads every other session left behind, or read one of
// them through, the way a person scrolls back. Read-only, answered at
// once, on every session.
const (
	pastSearchToolName = "past_search"

	// pastHitsMax caps a search's hits; pastReadMax a thread read through.
	pastHitsMax = 20
	pastReadMax = 60
	// pastSnippet is how much of a hit's message is shown around the
	// first term; pastReadSnippet how much of each turn a read shows.
	pastSnippet     = 320
	pastReadSnippet = 1200
)

func pastSearchTool() agent.ToolDef {
	return agent.ToolDef{
		Name: pastSearchToolName,
		Description: "Search what earlier sessions in this workspace said: the person's and the agent's " +
			"turns of every other session's conversation, newest first. Give query (words that must all appear, any case) " +
			"to search; when no turn holds them all, the turns holding the most of them come back instead. " +
			"Give session (an id from a hit) to keep to one thread, or session alone to read that thread " +
			"from its start, or from the turn a hit names with from.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"query": map[string]any{
					"type":        "string",
					"description": "Words that must all appear in a message.",
				},
				"session": map[string]any{
					"type":        "string",
					"description": "A session id (e.g. FF-12): search or read that session's thread only.",
				},
				"from": map[string]any{
					"type":        "integer",
					"description": "With session and no query: read the thread from this turn on (a hit's turn number) instead of from its start.",
				},
			},
		},
	}
}

const pastSearchHint = `past_search finds what earlier sessions in this workspace said and did:
search every other session's thread by keyword, then read the one that
matters from its start or from a hit's turn. Look before you redo work
someone already did.`

// handlePastSearch answers past_search.
func (e *Engine) handlePastSearch(s *Conversation, tc *agent.ToolCall) {
	if tc == nil {
		return
	}
	var a struct {
		Query   string `json:"query"`
		Session string `json:"session"`
		From    int    `json:"from"`
	}
	_ = json.Unmarshal(tc.Args, &a)
	e.resolveNow(s, tc.ID, e.pastSearch(context.Background(), s.Session.ID, a.Query, a.Session, a.From))
}

// pastSearch is past_search's answer for the session self. A search no
// turn answers with every term falls back to the turns holding the most of
// them, said so, rather than to "nothing found": an agent's query words are
// a guess at the words a past thread used. from starts a read of session
// at that turn.
func (e *Engine) pastSearch(ctx context.Context, self domain.SessionID, query, session string, from int) string {
	terms := strings.Fields(query)
	session = strings.TrimSpace(session)
	if len(terms) == 0 && session == "" {
		return "give a query, a session, or both"
	}
	q := state.PastQuery{Terms: terms, Skip: self, Limit: pastHitsMax}
	if session != "" {
		f, err := e.cfg.Store.ResolveSession(ctx, session)
		if err != nil {
			return fmt.Sprintf("no session %q in this workspace", session)
		}
		q.Session, q.Skip = f.ID, ""
		if len(terms) == 0 {
			q.Limit, q.From = pastReadMax, max(from, 0)
		}
	}
	msgs, err := e.cfg.Store.PastMessages(ctx, q)
	if err != nil {
		return err.Error()
	}
	partial := false
	if len(msgs) == 0 && len(terms) > 1 {
		q.Any, partial = true, true
		if msgs, err = e.cfg.Store.PastMessages(ctx, q); err != nil {
			return err.Error()
		}
	}
	if len(msgs) == 0 {
		return "nothing found"
	}
	titles := map[domain.SessionID]string{}
	title := func(id domain.SessionID) string {
		if t, ok := titles[id]; ok {
			return t
		}
		t := string(id)
		if f, err := e.cfg.Store.GetSession(ctx, id); err == nil {
			t = fmt.Sprintf("%s %q (%s, %s)", id, f.Title, f.TypeName(), f.Stage)
		}
		titles[id] = t
		return t
	}
	reading := session != "" && len(terms) == 0
	var b strings.Builder
	switch {
	case reading && q.From > 0:
		fmt.Fprintf(&b, "%s, from turn %d:\n", title(q.Session), q.From)
	case reading:
		fmt.Fprintf(&b, "%s, from its start:\n", title(q.Session))
	case partial:
		fmt.Fprintf(&b, "no turn holds all of %q; the turns holding the most of its words:\n", strings.Join(terms, " "))
	}
	for _, p := range msgs {
		if strings.TrimSpace(p.Content) == "" {
			continue
		}
		at := "earlier"
		if !p.At.IsZero() {
			at = p.At.Local().Format("2006-01-02 15:04")
		}
		if reading {
			fmt.Fprintf(&b, "\n[turn %d, %s %s]\n%s\n", p.Ord, at, p.Author, clipRunes(p.Content, pastReadSnippet))
			continue
		}
		words := ""
		if partial {
			words = fmt.Sprintf(" (%d of %d words)", p.Matched, len(terms))
		}
		fmt.Fprintf(&b, "\n%s — turn %d, %s, %s%s:\n%s\n", title(p.Session), p.Ord, at, p.Author, words, snippetAround(p.Content, terms, pastSnippet))
	}
	switch {
	case !reading && len(msgs) == pastHitsMax:
		b.WriteString("\n(more hits than shown: narrow the query or name a session)")
	case reading && len(msgs) == pastReadMax:
		fmt.Fprintf(&b, "\n(the thread goes on: read on with from %d)", msgs[len(msgs)-1].Ord+1)
	}
	return strings.TrimSpace(b.String())
}

// snippetAround is up to n runes of text on one line, around the first
// term found in it.
func snippetAround(text string, terms []string, n int) string {
	text = oneLine(text)
	lower := strings.ToLower(text)
	at := -1
	for _, t := range terms {
		if i := strings.Index(lower, strings.ToLower(t)); i >= 0 && (at < 0 || i < at) {
			at = i
		}
	}
	if at < 0 || utf8.RuneCountInString(text) <= n {
		return clipRunes(text, n)
	}
	start := max(utf8.RuneCountInString(text[:at])-n/3, 0)
	r := []rune(text)
	end := min(start+n, len(r))
	out := string(r[start:end])
	if start > 0 {
		out = "…" + out
	}
	if end < len(r) {
		out += "…"
	}
	return out
}

// clipRunes is s cut to n runes, marked when cut.
func clipRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n]) + "…"
}
