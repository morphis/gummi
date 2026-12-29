package ui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/morphis/gummi/internal/domain"
)

// Mouse text selection inside the thread body. With mouse reporting on, the
// terminal hands a click-drag to gummi instead of selecting, and the
// terminal's own Shift-drag selection spans whole screen rows (rail
// included). So gummi selects itself: press in the thread body, drag, release
// — the cells in between are highlighted and copied (OSC 52) with the thread's
// decoration stripped and soft-wrapped lines joined back together.

// threadSel is a selection in body coordinates (row = body index, col = cell
// within the row's text column), so it survives scrolling.
type threadSel struct {
	session domain.SessionID
	active  bool // left button held
	shown   bool // highlight drawn
	moved   bool // the pointer left the press cell
	ar, ac  int  // anchor
	cr, cc  int  // cursor
	pressX  int  // screen cell of the press, to replay it as a click
	pressY  int
}

// threadGeom is where the last render put the body rows on screen.
type threadGeom struct {
	ok      bool
	session domain.SessionID
	x, y    int // screen cell of the first visible body row's text column
	start   int // body index of the first visible row
	n       int // visible body rows
	inner   int // text column width
	body    []bodyRow
}

var selHit = lipgloss.NewStyle().Reverse(true)

// inBody reports whether the screen cell lies on a visible body row.
func (g threadGeom) inBody(x, y int) bool {
	return g.ok && g.n > 0 && y >= g.y && y < g.y+g.n && x >= g.x-1 && x < g.x+g.inner+1
}

// cell maps a screen cell to body coordinates, clamped to the body.
func (g threadGeom) cell(x, y int) (row, col int) {
	row = clamp(g.start+y-g.y, 0, max(len(g.body)-1, 0))
	return row, max(x-g.x, 0)
}

// bounds orders anchor and cursor; the end column is inclusive.
func (t threadSel) bounds() (r0, c0, r1, c1 int) {
	r0, c0, r1, c1 = t.ar, t.ac, t.cr, t.cc
	if r1 < r0 || (r1 == r0 && c1 < c0) {
		r0, c0, r1, c1 = r1, c1, r0, c0
	}
	return
}

func (m *Shell) clearThreadSel() { m.tsel = threadSel{} }

// threadSelMouse handles press / drag / release in the thread body. ok
// reports the event was claimed.
func (m *Shell) threadSelMouse(msg tea.MouseMsg) (tea.Cmd, bool) {
	ev := msg.Mouse()
	g := m.tgeom
	switch msg.(type) {
	case tea.MouseClickMsg:
		if ev.Button != tea.MouseLeft {
			return nil, false
		}
		m.clearThreadSel()
		if !m.sessionOpen || m.draftActive || !g.inBody(ev.X, ev.Y) || g.session != m.selectedID() {
			return nil, false
		}
		r, c := g.cell(ev.X, ev.Y)
		m.tsel = threadSel{session: g.session, active: true, ar: r, ac: c, cr: r, cc: c, pressX: ev.X, pressY: ev.Y}
		return nil, true
	case tea.MouseMotionMsg:
		t := &m.tsel
		if !t.active {
			return nil, false
		}
		if ev.X == t.pressX && ev.Y == t.pressY && !t.moved {
			return nil, true
		}
		// Dragging past the top or bottom edge scrolls the thread one row per
		// motion event, extending the selection into what scrolls in.
		t.cr, t.cc = g.cell(ev.X, ev.Y)
		if ev.Y < g.y {
			m.scrollThreadBy(1)
			t.cr = max(g.start-1, 0)
		} else if ev.Y >= g.y+g.n {
			m.scrollThreadBy(-1)
			t.cr = min(g.start+g.n, max(len(g.body)-1, 0))
		}
		t.moved, t.shown = true, true
		return nil, true
	case tea.MouseReleaseMsg:
		t := m.tsel
		if !t.active {
			return nil, false
		}
		m.tsel.active = false
		if !t.moved {
			m.clearThreadSel()
			// A plain click: give it to whatever sits under it (activity
			// toggles live on body rows).
			for i := len(m.hits.regions) - 1; i >= 0; i-- {
				if hr := m.hits.regions[i]; rectContains(hr.rect, t.pressX, t.pressY) {
					return m.activateHit(hr), true
				}
			}
			return nil, true
		}
		r0, c0, r1, c1 := t.bounds()
		plain := make([]string, len(g.body))
		for i, br := range g.body {
			plain[i] = ansi.Strip(br.text)
		}
		text := selectionText(plain, r0, c0, r1, c1, g.inner)
		cmd := m.copyText(text)
		if cmd != nil {
			if n := strings.Count(text, "\n") + 1; n > 1 {
				m.notice = noticeMsg{text: fmt.Sprintf("Copied %d lines", n)}
			} else {
				m.notice = noticeMsg{text: "Copied selection"}
			}
		}
		return cmd, true
	}
	return nil, false
}

// applyThreadSel paints the selection highlight onto body. It runs on every
// render, after applyFind.
func (m *Shell) applyThreadSel(id domain.SessionID, body []bodyRow) {
	t := m.tsel
	if !t.shown {
		return
	}
	if t.session != id {
		m.clearThreadSel()
		return
	}
	r0, c0, r1, c1 := t.bounds()
	for i := max(r0, 0); i <= r1 && i < len(body); i++ {
		text := body[i].text
		w := ansi.StringWidth(text)
		from, to := 0, w
		if i == r0 {
			from = c0
		}
		if i == r1 {
			to = min(c1+1, w)
		}
		if from >= to {
			continue
		}
		body[i].text = ansi.Cut(text, 0, from) + selHit.Render(ansi.Strip(ansi.Cut(text, from, to))) + ansi.Cut(text, to, w)
	}
}

// rowDecor reports the thread decoration at the start of a plain body row:
// the user-message bar or a code block's gutter.
func rowDecor(p string) (cells int, code bool) {
	switch {
	case strings.HasPrefix(p, codeRowPrefix):
		return ansi.StringWidth(codeRowPrefix), true
	case p == "  │":
		return 3, true
	case strings.HasPrefix(p, "▎ "):
		return 2, false
	}
	return 0, false
}

func isListStart(s string) bool {
	for _, p := range []string{"- ", "* ", "• ", "+ ", "> "} {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	return i > 0 && i < len(s) && (s[i] == '.' || s[i] == ')')
}

// selectionText extracts rows r0..r1 (from c0 on the first row to c1
// inclusive on the last) as plain text: decoration stripped, common indent
// removed, and rows that only broke because they hit the column width
// joined back into one line.
func selectionText(plain []string, r0, c0, r1, c1, width int) string {
	type line struct {
		text string
		code bool
		full int // width of the whole rendered row, for wrap detection
	}
	var lines []line
	for i := max(r0, 0); i <= r1 && i < len(plain); i++ {
		p := plain[i]
		w := ansi.StringWidth(p)
		from, to := 0, w
		if i == r0 {
			from = c0
		}
		if i == r1 {
			to = min(c1+1, w)
		}
		deco, code := rowDecor(p)
		from = max(from, deco)
		seg := ""
		if from < to {
			seg = strings.TrimRight(ansi.Cut(p, from, to), " ")
		}
		lines = append(lines, line{text: seg, code: code, full: ansi.StringWidth(strings.TrimRight(p, " "))})
	}
	partial := func(i int) bool { return i == 0 && c0 > 0 }
	// common indent of the prose rows (code keeps its own indentation)
	indent := -1
	for i, l := range lines {
		if l.code || strings.TrimSpace(l.text) == "" || partial(i) {
			continue
		}
		n := len(l.text) - len(strings.TrimLeft(l.text, " "))
		if indent < 0 || n < indent {
			indent = n
		}
	}
	var b strings.Builder
	for i, l := range lines {
		t := l.text
		if !l.code && indent > 0 && !partial(i) {
			t = t[min(indent, len(t)-len(strings.TrimLeft(t, " "))):]
		}
		if i > 0 {
			prev := lines[i-1]
			next := strings.TrimLeft(t, " ")
			word := next
			if k := strings.IndexByte(word, ' '); k >= 0 {
				word = word[:k]
			}
			if !prev.code && !l.code && prev.text != "" && next != "" && !isListStart(next) &&
				prev.full+1+ansi.StringWidth(word) > width {
				prevNoSpace := !strings.Contains(strings.TrimRight(prev.text, " "), " ")
				lastTok := prev.text
				if sp := strings.LastIndexByte(lastTok, ' '); sp >= 0 {
					lastTok = lastTok[sp+1:]
				}
				hardBreak := prev.full >= width && (prevNoSpace || strings.Contains(lastTok, "://") || strings.Contains(lastTok, "/"))
				if !hardBreak {
					b.WriteByte(' ')
				}
				t = next
			} else {
				b.WriteByte('\n')
			}
		}
		b.WriteString(t)
	}
	return strings.Trim(b.String(), "\n")
}
