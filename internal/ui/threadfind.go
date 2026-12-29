package ui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/threadfold"
	"github.com/morphis/gummi/internal/ui/theme"
)

// Thread search and copy. Both work on the rendered body rows of the open
// conversation (so they behave the same for a standalone engine, a remote
// attach and a folded history), and take the text to copy from the message
// sources rather than the wrapped rows, so a copied message is the original
// markdown and a copied code block is not truncated to the terminal width.
//
// Keys (none is claimed by Zellij; the composer owns no alt chord here):
//
//	ctrl+f  search the thread   n/N or enter/shift+enter step, esc closes
//	alt+y   copy the last agent message
//	alt+c   select mode: j/k move over messages and code blocks, y/enter copy

type findMode int

const (
	findOff findMode = iota
	findEdit
	findNav
	findSelect
)

type findMatch struct{ row, from, to int } // cells within the row's plain text

type copyItem struct {
	code       bool
	start, end int // body rows [start,end)
	text       string
}

type threadFind struct {
	mode    findMode
	session domain.SessionID
	query   string
	cur     int
	pick    bool // choose the first match in view after the query changed
	reveal  bool // scroll the current match / selection into view once
	matches []findMatch
	items   []copyItem
	sel     int
	viewTop int // first visible body row at the last render
}

type copySrc struct {
	user bool
	text string
}

// handleFindKey claims the search/copy keys. ok reports the key was consumed.
func (m *Shell) handleFindKey(msg tea.KeyPressMsg) (tea.Cmd, bool) {
	if !m.sessionOpen || m.draftActive {
		return nil, false
	}
	key := msg.String()
	if m.find.mode == findOff {
		switch key {
		case "ctrl+f":
			m.startFind()
			return nil, true
		case "alt+y":
			return m.copyLastAgent(), true
		case "alt+c":
			m.startSelect()
			return nil, true
		}
		return nil, false
	}
	if key == "ctrl+k" || key == "f1" || key == "alt+/" {
		return nil, false
	}
	f := &m.find
	switch key {
	case "esc":
		f.mode = findOff
		if m.sessionOpen && !m.draftActive {
			m.threadInput.Focus()
		}
		return nil, true
	case "pgup", "pgdown":
		m.scrollThread(key == "pgup")
		return nil, true
	}
	if f.mode == findSelect {
		switch key {
		case "j", "down", "n":
			f.sel = min(f.sel+1, max(len(f.items)-1, 0))
			f.reveal = true
		case "k", "up", "N":
			f.sel = max(f.sel-1, 0)
			f.reveal = true
		case "g", "home":
			f.sel, f.reveal = 0, true
		case "G", "end":
			f.sel, f.reveal = max(len(f.items)-1, 0), true
		case "y", "enter", "c":
			if f.sel >= 0 && f.sel < len(f.items) {
				text := f.items[f.sel].text
				f.mode = findOff
				if m.sessionOpen && !m.draftActive {
					m.threadInput.Focus()
				}
				return m.copyText(text), true
			}
		case "ctrl+f":
			m.startFind()
		}
		return nil, true
	}
	// search: stepping keys first, everything else edits (edit) or is ignored (nav)
	switch key {
	case "enter", "ctrl+n", "down":
		f.mode = findNav
		m.stepFind(1)
		return nil, true
	case "shift+enter", "ctrl+p", "up":
		f.mode = findNav
		m.stepFind(-1)
		return nil, true
	case "ctrl+f", "/":
		f.mode = findEdit
		return nil, true
	}
	if f.mode == findNav {
		switch key {
		case "n":
			m.stepFind(1)
		case "N":
			m.stepFind(-1)
		}
		return nil, true
	}
	switch key {
	case "backspace":
		if r := []rune(f.query); len(r) > 0 {
			f.query = string(r[:len(r)-1])
		}
	case "ctrl+u":
		f.query = ""
	case "space":
		f.query += " "
	default:
		if t := msg.Key().Text; t != "" && msg.Key().Mod&(tea.ModAlt|tea.ModCtrl) == 0 {
			clean := strings.NewReplacer("\r", "", "\n", " ", "\t", " ").Replace(sanitize(t))
			f.query += clean
		} else {
			return nil, true
		}
	}
	f.cur, f.pick = 0, true
	return nil, true
}

func (m *Shell) startFind() {
	m.resetCompletions()
	m.threadInput.Blur()
	m.find = threadFind{
		mode:    findEdit,
		session: m.selectedID(),
		query:   m.find.query,
		pick:    m.find.query != "",
		viewTop: m.find.viewTop,
	}
}

func (m *Shell) startSelect() {
	m.resetCompletions()
	m.threadInput.Blur()
	m.find = threadFind{mode: findSelect, session: m.selectedID(), sel: -1, reveal: true}
}

func (m *Shell) stepFind(d int) {
	f := &m.find
	n := len(f.matches)
	if n == 0 {
		return
	}
	f.cur = ((f.cur+d)%n + n) % n
	f.reveal = true
}

// threadFindBindings is the status-bar / help row set while the mode is on.
func (m *Shell) threadFindBindings() []binding {
	if m.find.mode == findSelect {
		return []binding{
			{key: "j/k ↑↓", label: "move", help: "move over messages and code blocks", bar: true},
			{key: "y/enter", label: "copy", help: "copy the highlighted message or code block", bar: true, sticky: true},
			{key: "esc", label: "cancel", help: "leave select mode", bar: true},
		}
	}
	return []binding{
		{key: "n/N", label: "next/prev", help: "next / previous match (enter / shift+enter too)", bar: true},
		{key: "ctrl+f", label: "edit", help: "edit the search text again", bar: true},
		{key: "esc", label: "close", help: "close search", bar: true},
	}
}

// ---- copy ----

func (m *Shell) copyText(text string) tea.Cmd {
	if strings.TrimSpace(text) == "" {
		m.notice = noticeMsg{text: "Nothing to copy", isErr: true}
		return nil
	}
	m.notice = noticeMsg{text: "Copied"}
	return tea.SetClipboard(text)
}

func (m *Shell) copyLastAgent() tea.Cmd {
	srcs := m.copySources()
	for i := len(srcs) - 1; i >= 0; i-- {
		if !srcs[i].user && strings.TrimSpace(srcs[i].text) != "" {
			return m.copyText(srcs[i].text)
		}
	}
	m.notice = noticeMsg{text: "No agent message to copy", isErr: true}
	return nil
}

// copySources lists the session's messages in display order: stored history
// first, then the live conversation.
func (m *Shell) copySources() []copySrc {
	r, ok := m.selected()
	if !ok {
		return nil
	}
	var out []copySrc
	add := func(it threadfold.Item) {
		switch it.T {
		case threadfold.ItemYou:
			out = append(out, copySrc{user: true, text: it.Text})
		case threadfold.ItemMessage:
			out = append(out, copySrc{text: it.Text})
		}
	}
	if m.remote != nil && !r.F.IsFreeform() {
		for _, it := range m.remote.threads[r.F.ID] {
			add(webItemToThreadfold(it))
		}
		return out
	}
	for _, it := range threadfold.Items(m.sessionEvents[r.F.ID]) {
		add(it)
	}
	if !r.F.IsFreeform() {
		return out
	}
	var snap engine.Snapshot
	if m.remote != nil {
		snap, _ = m.remoteSessionSnap(r.F.ID)
	} else if m.engine != nil {
		if ff := m.engine.Freeform(r.F.ID); ff != nil {
			snap = ff.Snapshot()
		}
	}
	for _, msg := range snap.Transcript {
		if isActivityMsg(msg) {
			continue
		}
		out = append(out, copySrc{user: msg.Author == engine.AuthorUser, text: msg.Content})
	}
	return out
}

// fencedBlocks returns the contents of the markdown fenced blocks in text.
func fencedBlocks(text string) []string {
	var blocks []string
	var cur []string
	in := false
	for _, l := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), "```") {
			if in {
				blocks = append(blocks, strings.Join(cur, "\n"))
				cur = nil
			}
			in = !in
			continue
		}
		if in {
			cur = append(cur, l)
		}
	}
	return blocks
}

func normFind(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }

func srcKey(text string) string {
	for _, l := range strings.Split(text, "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "```") {
			continue
		}
		// Strip leading markdown block markers so headings, quotes, lists,
		// tables, and inline-styled opening words match rendered body text.
		if h, ok := stripMarkdownHeading(l); ok {
			l = h
		} else if q, ok := quoteBody(l); ok {
			l = q
		} else if _, mk, rest := splitListPrefix(l, len(l)); mk != "" {
			l = rest
		}
		if strings.HasPrefix(l, "|") {
			l = strings.ReplaceAll(l, "|", " ")
		}
		l = strings.NewReplacer("`", "", "**", "", "__", "", "~~", "", "*", "").Replace(l)
		k := normFind(l)
		if k != "" {
			r := []rune(k)
			return string(r[:min(len(r), 12)])
		}
	}
	return ""
}

const codeRowPrefix = "  │ "

// copyItems derives the message and code-block targets from the rendered body
// rows, pairing each with its source text (falling back to the rendered text).
func copyItems(plain []string, srcs []copySrc) []copyItem {
	type rng struct {
		user       bool
		start, end int
	}
	var ranges []rng
	isStatusStrip := func(p string) bool {
		return strings.HasPrefix(p, "▎ ") && (strings.Contains(p, "Working…") || strings.Contains(p, "Sending…") || strings.Contains(p, engine.ObjectiveAuditing+"…"))
	}
	isUserRow := func(p string) bool {
		return strings.HasPrefix(p, "▎ ") && !isStatusStrip(p)
	}
	isAgent := func(p string) bool { return strings.HasPrefix(p, "◆ Agent") || strings.HasPrefix(p, "· gummi") }
	for i := 0; i < len(plain); i++ {
		p := plain[i]
		switch {
		case isAgent(p):
			// body rows are indented (or blank); the next unindented row is the next block
			j := i + 1
			for j < len(plain) && (plain[j] == "" || strings.HasPrefix(plain[j], " ")) {
				j++
			}
			for j > i+1 && plain[j-1] == "" {
				j--
			}
			ranges = append(ranges, rng{false, i, j})
			i = j - 1
		case isUserRow(p) && (i == 0 || !isUserRow(plain[i-1])):
			j := i + 1
			for j < len(plain) && isUserRow(plain[j]) {
				j++
			}
			ranges = append(ranges, rng{true, i, j})
			i = j - 1
		}
	}
	var items []copyItem
	ptr := 0
	for _, rg := range ranges {
		body := normFind(strings.Join(plain[rg.start:rg.end], " "))
		text := ""
		var src *copySrc
		for k := ptr; k < len(srcs); k++ {
			if srcs[k].user != rg.user {
				continue
			}
			if key := srcKey(srcs[k].text); key != "" && strings.Contains(body, key) {
				src = &srcs[k]
				ptr = k + 1
				break
			}
		}
		if src != nil {
			text = src.text
		} else {
			var b []string
			for _, p := range plain[rg.start+1 : rg.end] {
				b = append(b, strings.TrimPrefix(strings.TrimPrefix(p, "▎ "), codeRowPrefix))
			}
			text = strings.TrimSpace(strings.Join(b, "\n"))
		}
		items = append(items, copyItem{start: rg.start, end: rg.end, text: text})
		if rg.user {
			continue
		}
		var blocks []string
		if src != nil {
			blocks = fencedBlocks(src.text)
		}
		n := 0
		for i := rg.start; i < rg.end; i++ {
			if !strings.HasPrefix(plain[i], codeRowPrefix) && plain[i] != "  │" {
				continue
			}
			j := i
			for j < rg.end && (strings.HasPrefix(plain[j], codeRowPrefix) || plain[j] == "  │") {
				j++
			}
			ct := ""
			if n < len(blocks) {
				ct = blocks[n]
			} else {
				var b []string
				for _, p := range plain[i:j] {
					b = append(b, strings.TrimRight(strings.TrimPrefix(p, codeRowPrefix), " "))
				}
				ct = strings.Join(b, "\n")
			}
			items = append(items, copyItem{code: true, start: i, end: j, text: ct})
			n++
			i = j - 1
		}
	}
	return items
}

// ---- render hooks (called from threadRender) ----

var (
	findHit    = lipgloss.NewStyle().Reverse(true)
	findHitCur = lipgloss.NewStyle().Reverse(true).Bold(true).Underline(true)
)

// applyFind marks matches / the selection in body and records what the
// scroll step needs. It runs on every render while a mode is active.
func (m *Shell) applyFind(s *theme.Styles, id domain.SessionID, body []bodyRow) {
	f := &m.find
	if f.mode == findOff {
		return
	}
	if f.session != id {
		m.find = threadFind{}
		return
	}
	plain := make([]string, len(body))
	for i, br := range body {
		plain[i] = ansi.Strip(br.text)
	}
	f.matches = f.matches[:0]
	f.items = nil
	if f.mode == findSelect {
		f.items = copyItems(plain, m.copySources())
		if f.sel < 0 || f.sel >= len(f.items) {
			f.sel = len(f.items) - 1
		}
		if f.sel < 0 {
			return
		}
		it := f.items[f.sel]
		for i := it.start; i < it.end && i < len(body); i++ {
			if body[i].text != "" {
				body[i].text = s.AccentBold.Render("▌") + ansi.Cut(body[i].text, 1, ansi.StringWidth(body[i].text)+1)
			}
		}
		return
	}
	q := strings.ToLower(f.query)
	if q == "" {
		return
	}
	for i, p := range plain {
		var lpBuf strings.Builder
		byteToCell := make([]int, 0, len(p)+1)
		cell := 0
		for _, r := range p {
			rs := string(r)
			rw := ansi.StringWidth(rs)
			lr := strings.ToLower(rs)
			for k := 0; k < len(lr); k++ {
				byteToCell = append(byteToCell, cell)
			}
			lpBuf.WriteString(lr)
			cell += rw
		}
		byteToCell = append(byteToCell, cell)
		lp := lpBuf.String()
		for off := 0; ; {
			k := strings.Index(lp[off:], q)
			if k < 0 {
				break
			}
			at := off + k
			endByte := at + len(q)
			if endByte >= len(byteToCell) {
				break
			}
			from := byteToCell[at]
			to := byteToCell[endByte]
			if to <= from {
				to = from + ansi.StringWidth(q)
			}
			f.matches = append(f.matches, findMatch{row: i, from: from, to: to})
			off = at + max(len(q), 1)
		}
	}
	if f.pick {
		f.pick = false
		f.cur = 0
		for i, mt := range f.matches {
			if mt.row >= f.viewTop {
				f.cur = i
				break
			}
		}
		f.reveal = len(f.matches) > 0
	}
	f.cur = clamp(f.cur, 0, max(len(f.matches)-1, 0))
	for i := 0; i < len(f.matches); {
		j := i
		for j < len(f.matches) && f.matches[j].row == f.matches[i].row {
			j++
		}
		row := f.matches[i].row
		text := body[row].text
		var b strings.Builder
		pos := 0
		w := ansi.StringWidth(text)
		for k := i; k < j; k++ {
			mt := f.matches[k]
			if mt.from < pos {
				continue
			}
			b.WriteString(ansi.Cut(text, pos, mt.from))
			st := findHit
			if k == f.cur {
				st = findHitCur
			}
			b.WriteString(st.Render(ansi.Strip(ansi.Cut(text, mt.from, mt.to))))
			pos = mt.to
		}
		b.WriteString(ansi.Cut(text, pos, w))
		body[row].text = b.String()
		i = j
	}
}

// findScroll brings the current match / selection into view once per jump.
func (m *Shell) findScroll(nBody, budget, maxUp int) {
	f := &m.find
	if f.mode == findOff {
		return
	}
	f.viewTop = max(nBody-clamp(m.threadScroll, 0, maxUp)-budget, 0)
	if !f.reveal {
		return
	}
	f.reveal = false
	row := -1
	if f.mode == findSelect {
		if f.sel >= 0 && f.sel < len(f.items) {
			row = f.items[f.sel].start
		}
	} else if f.cur < len(f.matches) {
		row = f.matches[f.cur].row
	}
	if row < 0 || (row >= f.viewTop && row < f.viewTop+budget && f.mode != findSelect) {
		return
	}
	start := max(row-budget/3, 0)
	m.threadScroll = clamp(nBody-budget-start, 0, maxUp)
	f.viewTop = max(nBody-m.threadScroll-budget, 0)
}

// findLine is the strip row shown above the composer while a mode is on.
func (m *Shell) findLine(s *theme.Styles, inner int) string {
	f := &m.find
	switch f.mode {
	case findEdit, findNav:
		pos := "no matches"
		if len(f.matches) > 0 {
			pos = itoa(f.cur+1) + "/" + itoa(len(f.matches))
		}
		if f.query == "" {
			pos = ""
		}
		cursor := ""
		if f.mode == findEdit {
			cursor = s.Accent.Render("▏")
		}
		prefix := s.AccentBold.Render("search ")
		right := s.Faint.Render(pos + "  ↵ next · esc close")
		qBudget := max(inner-ansi.StringWidth(prefix)-ansi.StringWidth(cursor)-ansi.StringWidth(right)-1, 4)
		qDisp := f.query
		if ansi.StringWidth(qDisp) > qBudget {
			qDisp = "…" + ansi.Cut(qDisp, ansi.StringWidth(qDisp)-qBudget+1, ansi.StringWidth(qDisp))
		}
		left := prefix + s.Base.Render(qDisp) + cursor
		gap := max(inner-ansi.StringWidth(left)-ansi.StringWidth(right), 1)
		return left + strings.Repeat(" ", gap) + right
	case findSelect:
		what := "nothing to copy"
		if f.sel >= 0 && f.sel < len(f.items) {
			what = "message"
			if f.items[f.sel].code {
				what = "code block"
			}
			what += " " + itoa(f.sel+1) + "/" + itoa(len(f.items))
		}
		return s.AccentBold.Render("copy ") + s.Base.Render(what) + s.Faint.Render("  j/k move · y/↵ copy · esc cancel")
	}
	return ""
}
