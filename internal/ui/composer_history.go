package ui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/state"
	"github.com/morphis/gummi/internal/ui/theme"
)

// composerHistory tracks ↑/↓ recall of the person's earlier lines in the
// currently open session. Zero value is inactive.
type composerHistory struct {
	active  bool
	session domain.SessionID
	entries []string // newest first
	idx     int
}

// historySearch tracks inline ctrl+r reverse search across the session's
// earlier user lines. Zero value is inactive.
type historySearch struct {
	active  bool
	session domain.SessionID
	entries []string // newest first
	query   string
	cursor  int    // index within matching entries (0 = newest match)
	saved   string // composer draft held before ctrl+r opened
}

func (m *Shell) resetHistory() {
	m.hist = composerHistory{}
	m.histSearch = historySearch{}
}

// sessionPromptHistory returns the person's earlier user messages in session
// id, newest first, sourced from the session's own conversation transcript
// (which survives restarts via Engine.Restore).
func (m *Shell) sessionPromptHistory(id domain.SessionID) []string {
	var transcript []engine.Message
	if m.remote != nil {
		if snap, ok := m.remoteSessionSnap(id); ok {
			transcript = snap.Transcript
		}
	} else if m.engine != nil {
		if ff := m.engine.Freeform(id); ff != nil {
			transcript = ff.Snapshot().Transcript
		}
	}
	if len(transcript) == 0 {
		return nil
	}
	out := make([]string, 0, len(transcript))
	for i := len(transcript) - 1; i >= 0; i-- {
		msg := transcript[i]
		if msg.Author != engine.AuthorUser {
			continue
		}
		if msg.AnsweredBy != "" {
			continue
		}
		if msg.By != "" && !state.IsPersonActor(msg.By) {
			continue
		}
		if strings.TrimSpace(msg.Content) == "" {
			continue
		}
		if len(out) > 0 && out[len(out)-1] == msg.Content {
			continue
		}
		out = append(out, msg.Content)
	}
	return out
}

// handleHistoryArrow handles ↑/↓ prompt history navigation on a session composer
// with no visible open decision. Returns true if the key was consumed.
func (m *Shell) handleHistoryArrow(r sessionRow, up bool) bool {
	cur := m.threadInput.Value()
	if m.hist.active && m.hist.session == r.F.ID && m.hist.idx >= 0 && m.hist.idx < len(m.hist.entries) && cur == m.hist.entries[m.hist.idx] {
		// A multi-line recall: the arrows move the cursor through its lines
		// and only leave the entry from its first (↑) or last (↓) row.
		if up && !m.cursorOnFirstRow() || !up && !m.cursorOnLastRow() {
			return false
		}
		if up {
			if m.hist.idx+1 < len(m.hist.entries) {
				m.hist.idx++
				m.threadInput.SetValue(m.hist.entries[m.hist.idx])
				m.threadInput.CursorEnd()
				m.resetCompletions()
			}
			return true
		}
		// down
		if m.hist.idx > 0 {
			m.hist.idx--
			m.threadInput.SetValue(m.hist.entries[m.hist.idx])
			m.threadInput.CursorEnd()
			m.resetCompletions()
		} else {
			m.hist = composerHistory{}
			m.threadInput.Reset()
			m.resetCompletions()
		}
		return true
	}
	// If the user edited a recalled line, leave history mode so ↑/↓ behave as
	// normal cursor movement inside the composer.
	if m.hist.active {
		m.hist = composerHistory{}
	}
	if !up || strings.TrimSpace(cur) != "" {
		return false
	}
	entries := m.sessionPromptHistory(r.F.ID)
	if len(entries) == 0 {
		return false
	}
	m.hist = composerHistory{
		active:  true,
		session: r.F.ID,
		entries: entries,
		idx:     0,
	}
	m.threadInput.SetValue(entries[0])
	m.threadInput.CursorEnd()
	m.resetCompletions()
	return true
}

// cursorOnFirstRow reports whether the composer's cursor is on its topmost
// visual row (a soft-wrapped line counts by rows).
func (m *Shell) cursorOnFirstRow() bool {
	return m.threadInput.Line() == 0 && m.threadInput.LineInfo().RowOffset == 0
}

// cursorOnLastRow is cursorOnFirstRow's mirror for the bottom visual row.
func (m *Shell) cursorOnLastRow() bool {
	li := m.threadInput.LineInfo()
	return m.threadInput.Line() == m.threadInput.LineCount()-1 && li.RowOffset >= li.Height-1
}

// startHistorySearch opens inline ctrl+r reverse search over the session's
// earlier lines.
func (m *Shell) startHistorySearch(r sessionRow) {
	entries := m.sessionPromptHistory(r.F.ID)
	if len(entries) == 0 {
		m.notice = noticeMsg{text: "no prompt history in this session yet", id: r.F.ID}
		return
	}
	m.resetCompletions()
	m.hist = composerHistory{}
	m.histSearch = historySearch{
		active:  true,
		session: r.F.ID,
		entries: entries,
		saved:   m.threadInput.Value(),
	}
}

func (hs historySearch) matches() []string {
	if !hs.active {
		return nil
	}
	q := strings.ToLower(strings.TrimSpace(hs.query))
	if q == "" {
		return hs.entries
	}
	var out []string
	for _, e := range hs.entries {
		if strings.Contains(strings.ToLower(e), q) {
			out = append(out, e)
		}
	}
	return out
}

func (hs historySearch) currentMatch() (string, int, int) {
	ms := hs.matches()
	if len(ms) == 0 {
		return "", 0, 0
	}
	idx := hs.cursor
	if idx < 0 || idx >= len(ms) {
		idx = 0
	}
	return ms[idx], idx, len(ms)
}

// handleHistorySearchKey routes a keypress while inline ctrl+r reverse search
// is active.
func (m *Shell) handleHistorySearchKey(msg tea.KeyPressMsg) tea.Cmd {
	switch msg.String() {
	case "esc", "ctrl+c":
		saved := m.histSearch.saved
		m.histSearch = historySearch{}
		m.threadInput.SetValue(saved)
		m.threadInput.CursorEnd()
		return nil
	case "enter", "tab":
		match, _, total := m.histSearch.currentMatch()
		m.histSearch = historySearch{}
		if total > 0 {
			m.threadInput.SetValue(match)
			m.threadInput.CursorEnd()
		}
		return nil
	case "ctrl+r", "up", "ctrl+p":
		ms := m.histSearch.matches()
		if len(ms) > 0 {
			m.histSearch.cursor = (m.histSearch.cursor + 1) % len(ms)
		}
		return nil
	case "down", "ctrl+n":
		ms := m.histSearch.matches()
		if len(ms) > 0 {
			m.histSearch.cursor = (m.histSearch.cursor - 1 + len(ms)) % len(ms)
		}
		return nil
	case "backspace":
		if r := []rune(m.histSearch.query); len(r) > 0 {
			m.histSearch.query = string(r[:len(r)-1])
			m.histSearch.cursor = 0
		}
		return nil
	case "ctrl+u":
		m.histSearch.query = ""
		m.histSearch.cursor = 0
		return nil
	default:
		if msg.Text != "" {
			m.histSearch.query += msg.Text
			m.histSearch.cursor = 0
		}
		return nil
	}
}

// historySearchLines renders the compact inline reverse-search strip pinned
// above the composer while ctrl+r is active.
func (m *Shell) historySearchLines(s *theme.Styles, w int) []string {
	if !m.histSearch.active {
		return nil
	}
	match, idx, total := m.histSearch.currentMatch()
	prefix := s.AccentBold.Render("reverse-search") + s.Faint.Render(" (") + s.Base.Render(m.histSearch.query) + s.Faint.Render("): ")
	var body string
	if total == 0 {
		body = s.Error.Render("no match")
	} else {
		oneLine := strings.Join(strings.Fields(sanitize(match)), " ")
		counter := s.Faint.Render(fmt.Sprintf(" [%d/%d]", idx+1, total))
		avail := max(w-ansi.StringWidth(prefix)-ansi.StringWidth(counter)-2, 8)
		body = s.Base.Render(ansi.Truncate(oneLine, avail, "…")) + counter
	}
	hint := s.Faint.Render("  ctrl+r/↑↓ next · ↵ select · esc cancel")
	line1 := ansi.Truncate(prefix+body, w, "…")
	if ansi.StringWidth(line1)+ansi.StringWidth(hint) <= w {
		return []string{line1 + hint}
	}
	return []string{line1, ansi.Truncate(hint, w, "…")}
}
