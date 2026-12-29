package ui

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/ui/theme"
	"github.com/morphis/gummi/internal/webapi"
)

const projectCommandsCacheTTL = 5 * time.Second

type projectCommandsCacheEntry struct {
	cmds []engine.ProjectCommand
	at   time.Time
}

var (
	projectCommandsCacheMu sync.Mutex
	projectCommandsCache   = map[string]projectCommandsCacheEntry{}
)

func cachedProjectCommands(dir string) []engine.ProjectCommand {
	if dir == "" {
		return nil
	}
	now := time.Now()
	projectCommandsCacheMu.Lock()
	if entry, ok := projectCommandsCache[dir]; ok && now.Sub(entry.at) < projectCommandsCacheTTL {
		cmds := entry.cmds
		projectCommandsCacheMu.Unlock()
		return cmds
	}
	projectCommandsCacheMu.Unlock()

	cmds := engine.LoadProjectCommands(dir)
	projectCommandsCacheMu.Lock()
	projectCommandsCache[dir] = projectCommandsCacheEntry{cmds: cmds, at: time.Now()}
	projectCommandsCacheMu.Unlock()
	return cmds
}

// Inline composer autocomplete for "/" commands and "@" workspace file
// mentions, shared by the session thread composer and the new-session draft
// composer in both standalone and attached-to-web modes.

const completionMaxVisible = 6

type composerComplete struct {
	items           []webapi.Completion
	cursor          int
	touched         bool
	dismissed       bool
	query           string
	session         domain.SessionID
	seq             uint64
	knownRemoteCmds map[domain.SessionID]map[string]bool
}

type composerCompleteMsg struct {
	seq     uint64
	session domain.SessionID
	query   string
	items   []webapi.Completion
}

func (m *Shell) resetCompletions() {
	m.comp.items = nil
	m.comp.cursor = 0
	m.comp.touched = false
	m.comp.dismissed = false
	m.comp.query = ""
	m.comp.session = ""
}

func (m *Shell) completionsVisible() bool {
	return len(m.comp.items) > 0 && !m.comp.dismissed && m.threadInput.Focused() && !m.railFocused && !m.Overlay.HasDialogs()
}

// applyCompletionMsg applies an asynchronous completion response (from remote
// POST /api/sessions/{id}/composer, local project command scan, or git
// ls-files) only if it still matches the current composer text and session.
func (m *Shell) applyCompletionMsg(msg composerCompleteMsg) {
	if msg.session != "" && m.remote != nil {
		for _, it := range msg.items {
			if !strings.HasPrefix(it.Text, "/") {
				continue
			}
			// Only project and agent/backend slash commands should bypass the
			// command palette and route as a freeform turn. Session UI actions
			// (Group == "session", e.g. /model, /effort, /budget, /close) must
			// stay routed to their UI pickers/palette.
			if it.Group != "project" && it.Group != "agent" {
				continue
			}
			cmd := strings.ToLower(strings.TrimSpace(it.Text))
			if cmd == "" || cmd == "/" || strings.ContainsAny(cmd, " \t\n") {
				continue
			}
			if m.comp.knownRemoteCmds == nil {
				m.comp.knownRemoteCmds = map[domain.SessionID]map[string]bool{}
			}
			if m.comp.knownRemoteCmds[msg.session] == nil {
				m.comp.knownRemoteCmds[msg.session] = map[string]bool{}
			}
			m.comp.knownRemoteCmds[msg.session][cmd] = true
		}
	}
	if msg.seq != m.comp.seq || m.comp.dismissed {
		return
	}
	if m.threadInput.Value() != msg.query {
		return
	}
	var curSession domain.SessionID
	if !m.draftActive && m.sessionOpen {
		curSession = m.selectedID()
	}
	if msg.session != curSession {
		return
	}
	prevText := ""
	if m.comp.cursor >= 0 && m.comp.cursor < len(m.comp.items) {
		prevText = m.comp.items[m.comp.cursor].Text
	}
	m.comp.items = msg.items
	m.comp.cursor = 0
	if prevText != "" {
		for i, it := range m.comp.items {
			if it.Text == prevText {
				m.comp.cursor = i
				break
			}
		}
	}
}

// refreshCompletions updates inline "/" and "@" completions after the composer
// text changes. Synchronous candidates appear immediately; project-file scans,
// git ls-files, and remote server queries run asynchronously off Update.
func (m *Shell) refreshCompletions(r *sessionRow) tea.Cmd {
	text := m.threadInput.Value()
	var sessID domain.SessionID
	if r != nil {
		sessID = r.F.ID
	}
	if text == m.comp.query && sessID == m.comp.session {
		return nil
	}
	m.comp.query = text
	m.comp.session = sessID
	m.comp.dismissed = false
	m.comp.touched = false

	trimmedLeft := strings.TrimLeft(text, " \t\n")
	if arg, ok := effortArgPrefix(text); ok {
		m.comp.seq++
		seq := m.comp.seq
		local := m.effortArgCompletions(r, arg)
		if r != nil && m.remote != nil {
			m.comp.items = mergeFilteredCompletions(local, m.comp.items, "/effort "+arg)
			m.clampCompletionCursor()
			return m.fetchRemoteCompletionsCmd(seq, sessID, text)
		}
		m.comp.items = local
		m.clampCompletionCursor()
		return nil
	}
	if word, ok := strings.CutPrefix(trimmedLeft, "/"); ok && !strings.ContainsAny(word, " \t\n") {
		m.comp.seq++
		seq := m.comp.seq
		if r != nil {
			local := m.localSlashCompletions(*r, word)
			// While an async remote refresh is in flight, keep any previously
			// returned server items that still match so the popup doesn't flicker.
			if m.remote != nil {
				m.comp.items = mergeFilteredCompletions(local, m.comp.items, "/"+word)
				m.clampCompletionCursor()
				return m.fetchRemoteCompletionsCmd(seq, sessID, text)
			}
			m.comp.items = local
			m.clampCompletionCursor()
			// Before the session's backend has opened, also scan workspace
			// project commands asynchronously.
			if (m.engine == nil || m.engine.Freeform(r.F.ID) == nil) && m.ws.Root != "" {
				return m.fetchLocalProjectCompletionsCmd(seq, sessID, text, word, local)
			}
			return nil
		}
		// Draft composer: offer workspace/palette commands immediately and scan
		// project command files asynchronously.
		local := draftSlashCompletions(word)
		m.comp.items = mergeFilteredCompletions(local, m.comp.items, "/"+word)
		m.clampCompletionCursor()
		if m.ws.Root != "" {
			return m.fetchLocalProjectCompletionsCmd(seq, "", text, word, local)
		}
		return nil
	}

	if word, _, _, ok := mentionWordAt(text, m.composerCursorOffset()); ok {
		m.comp.seq++
		seq := m.comp.seq
		// Narrow any existing file completions immediately to avoid flicker.
		m.comp.items = filterMentionCompletions(m.comp.items, word)
		m.clampCompletionCursor()
		if r != nil && m.remote != nil {
			return m.fetchRemoteCompletionsCmd(seq, sessID, text)
		}
		dir := m.ws.Root
		if r != nil {
			if d, ok := filesDir(m.ws, r.F); ok {
				dir = d
			}
		}
		if dir != "" {
			return m.fetchFileCompletionsCmd(seq, sessID, text, dir, word)
		}
		return nil
	}

	m.comp.items = nil
	m.comp.cursor = 0
	return nil
}

func (m *Shell) clampCompletionCursor() {
	if len(m.comp.items) == 0 {
		m.comp.cursor = 0
		return
	}
	if m.comp.cursor < 0 || m.comp.cursor >= len(m.comp.items) {
		m.comp.cursor = 0
	}
}

func (m *Shell) localSlashCompletions(r sessionRow, word string) []webapi.Completion {
	lower := strings.ToLower(word)
	var session, project, backend []webapi.Completion
	if r.F.IsFreeform() {
		var cmds []engine.ProjectCommand
		if m.engine != nil {
			if ff := m.engine.Freeform(r.F.ID); ff != nil {
				cmds = ff.Commands()
			}
		}
		if len(cmds) == 0 {
			cmds = engine.SessionCommands()
		}
		for _, c := range cmds {
			if !strings.HasPrefix(strings.ToLower(c.Name), lower) {
				continue
			}
			switch {
			case c.Backend != "":
				if len(backend) < 8 {
					backend = append(backend, webapi.Completion{Text: "/" + c.Name + " ", Detail: c.Description, Group: "agent"})
				}
			case c.Source == "":
				session = append(session, webapi.Completion{Text: "/" + c.Name + " ", Detail: c.Description, Group: "session"})
			case len(project) < 8:
				project = append(project, webapi.Completion{Text: "/" + c.Name + " ", Detail: c.Description, Group: "project"})
			}
		}
	}
	out := append(append(session, project...), backend...)
	for _, c := range m.sessionSlashCompletions(r, word) {
		if slices.ContainsFunc(out, func(o webapi.Completion) bool { return o.Text == c.Text }) {
			continue
		}
		c.Group = "session"
		out = append(out, c)
	}
	return out
}

func draftSlashCompletions(word string) []webapi.Completion {
	lower := strings.ToLower(word)
	builtins := []webapi.Completion{
		{Text: "/grill-me ", Detail: "interview me relentlessly about a plan or idea until every design decision is resolved", Group: "session"},
		{Text: "/swarm ", Detail: "start a swarm: the task in the same breath", Group: "session"},
		{Text: "/teamwork ", Detail: "run a teamwork: the goal in the same breath", Group: "session"},
		{Text: "/model ", Detail: "pick agent and model for this session", Group: "session"},
		{Text: "/effort ", Detail: "pick reasoning effort for this model", Group: "session"},
		{Text: "/budget ", Detail: "set dollar budget for this session", Group: "session"},
		{Text: "/spend ", Detail: "open workspace spend overview", Group: "session"},
		{Text: "/focus ", Detail: "toggle focus mode (hide/show rail)", Group: "session"},
		{Text: "/mouse ", Detail: "toggle mouse reporting", Group: "session"},
		{Text: "/theme ", Detail: "switch light / dark theme", Group: "session"},
		{Text: "/help ", Detail: "show keyboard shortcuts", Group: "session"},
	}
	var out []webapi.Completion
	for _, b := range builtins {
		name := strings.TrimPrefix(strings.TrimSpace(b.Text), "/")
		if strings.HasPrefix(strings.ToLower(name), lower) {
			out = append(out, b)
		}
	}
	return out
}

func mergeFilteredCompletions(base, prev []webapi.Completion, prefix string) []webapi.Completion {
	out := append([]webapi.Completion(nil), base...)
	lower := strings.ToLower(prefix)
	for _, p := range prev {
		if !strings.HasPrefix(strings.ToLower(p.Text), lower) {
			continue
		}
		if slices.ContainsFunc(out, func(o webapi.Completion) bool { return o.Text == p.Text }) {
			continue
		}
		out = append(out, p)
	}
	return out
}

func filterMentionCompletions(prev []webapi.Completion, word string) []webapi.Completion {
	lower := strings.ToLower(word)
	var out []webapi.Completion
	for _, p := range prev {
		if strings.HasPrefix(p.Text, "@") && strings.Contains(strings.ToLower(p.Text), lower) {
			out = append(out, p)
		}
	}
	return out
}

func (m *Shell) fetchRemoteCompletionsCmd(seq uint64, id domain.SessionID, text string) tea.Cmd {
	client := m.remote.client
	ctx := m.remote.ctx
	return func() tea.Msg {
		c, err := client.Composer(ctx, string(id), text)
		if err != nil {
			return nil
		}
		return composerCompleteMsg{seq: seq, session: id, query: text, items: c.Completions}
	}
}

func (m *Shell) fetchLocalProjectCompletionsCmd(seq uint64, id domain.SessionID, text, word string, base []webapi.Completion) tea.Cmd {
	dir := m.ws.Root
	lower := strings.ToLower(word)
	baseCopy := append([]webapi.Completion(nil), base...)
	return func() tea.Msg {
		cmds := cachedProjectCommands(dir)
		if len(cmds) == 0 {
			return nil
		}
		out := baseCopy
		added := 0
		for _, c := range cmds {
			if added >= 8 {
				break
			}
			if !strings.HasPrefix(strings.ToLower(c.Name), lower) {
				continue
			}
			cand := webapi.Completion{Text: "/" + c.Name + " ", Detail: c.Description, Group: "project"}
			if slices.ContainsFunc(out, func(o webapi.Completion) bool { return o.Text == cand.Text }) {
				continue
			}
			out = append(out, cand)
			added++
		}
		return composerCompleteMsg{seq: seq, session: id, query: text, items: out}
	}
}

func (m *Shell) fetchFileCompletionsCmd(seq uint64, id domain.SessionID, text, dir, word string) tea.Cmd {
	return func() tea.Msg {
		items := fileCompletions(dir, word)
		return composerCompleteMsg{seq: seq, session: id, query: text, items: items}
	}
}

// handleCompletionKey intercepts navigation/acceptance keys while the inline
// completion popup is visible. Returns (cmd, true) if the key was handled.
func (m *Shell) handleCompletionKey(key string, r *sessionRow) (tea.Cmd, bool) {
	if !m.completionsVisible() {
		return nil, false
	}
	switch key {
	case "up", "ctrl+p":
		m.comp.cursor = (m.comp.cursor - 1 + len(m.comp.items)) % len(m.comp.items)
		m.comp.touched = true
		return nil, true
	case "down", "ctrl+n":
		m.comp.cursor = (m.comp.cursor + 1) % len(m.comp.items)
		m.comp.touched = true
		return nil, true
	case "tab":
		return m.acceptCompletion(m.comp.items[m.comp.cursor]), true
	case "esc":
		m.comp.dismissed = true
		return nil, true
	case "enter":
		cur := m.comp.items[m.comp.cursor]
		if strings.HasPrefix(cur.Text, "@") {
			if m.comp.touched {
				return m.acceptCompletion(cur), true
			}
			m.resetCompletions()
			return nil, false
		}
		text := strings.TrimSpace(m.threadInput.Value())
		if m.comp.touched || !m.isExactSlashInput(r, text) {
			return m.acceptCompletion(cur), true
		}
		m.resetCompletions()
		return nil, false
	}
	return nil, false
}

// isExactSlashInput reports whether text is already a complete slash command
// or bare "/" (so pressing Enter without navigating the list submits it
// directly instead of requiring a second Enter).
func (m *Shell) isExactSlashInput(r *sessionRow, text string) bool {
	if text == "/" {
		return true
	}
	lower := strings.ToLower(text)
	for _, it := range m.comp.items {
		if strings.ToLower(strings.TrimSpace(it.Text)) == lower {
			return true
		}
	}
	if r != nil {
		if parseInput(text).Kind == verbCommand {
			return true
		}
		if m.isProjectCommand(*r, text) {
			return true
		}
	}
	return false
}

// acceptCompletion replaces the active "/word" or trailing "@word" in the
// composer with c.Text and closes the popup. When an accepted "@path" points
// to an existing local image file on a freeform session, it attaches the image
// as a chip instead of leaving the path in the composer.
func (m *Shell) acceptCompletion(c webapi.Completion) tea.Cmd {
	cur := m.threadInput.Value()
	if strings.HasPrefix(c.Text, "@") && !m.draftActive {
		if r, ok := m.selected(); ok && r.F.IsFreeform() {
			if path, isImg := resolveImageMention(strings.TrimSpace(c.Text), m.ws.Root); isImg {
				cursor := m.composerCursorOffset()
				var next string
				var nextPos int
				if _, start, end, found := mentionWordAt(cur, cursor); found {
					left := strings.TrimRight(cur[:start], " \t")
					right := cur[end:]
					if left != "" && right != "" && !strings.HasPrefix(right, " ") && !strings.HasPrefix(right, "\t") && !strings.HasPrefix(right, "\n") {
						next = left + " " + right
					} else {
						next = left + right
					}
					nextPos = len(left)
				} else {
					next = cur
					nextPos = cursor
				}
				m.threadInput.SetValue(next)
				m.setComposerCursorOffset(next, nextPos)
				m.resetCompletions()
				m.comp.query = next
				return m.attachImageCmd(r.F.ID, path)
			}
		}
	}
	var next string
	var nextPos int
	if strings.HasPrefix(c.Text, "@") {
		cursor := m.composerCursorOffset()
		if _, start, end, found := mentionWordAt(cur, cursor); found {
			right := cur[end:]
			insert := c.Text
			if strings.HasSuffix(insert, " ") && (strings.HasPrefix(right, " ") || strings.HasPrefix(right, "\t")) {
				insert = strings.TrimSuffix(insert, " ")
			}
			next = cur[:start] + insert + right
			nextPos = start + len(insert)
		} else if idx := strings.LastIndexAny(cur[:cursor], " \t\n"); idx >= 0 {
			next = cur[:idx+1] + c.Text + cur[cursor:]
			nextPos = idx + 1 + len(c.Text)
		} else {
			next = c.Text + cur[cursor:]
			nextPos = len(c.Text)
		}
	} else {
		next = c.Text
		nextPos = len(next)
	}
	m.threadInput.SetValue(next)
	m.setComposerCursorOffset(next, nextPos)
	if m.draftActive {
		m.draftText = next
	}
	m.resetCompletions()
	m.comp.query = next
	return nil
}

// runDraftSlashBuiltin handles built-in workspace slash commands submitted
// from the new-session draft composer (e.g. /spend, /model, /budget, /theme).
// Returns (cmd, true) if handled.
func (m *Shell) runDraftSlashBuiltin(text string) (tea.Cmd, bool) {
	word, ok := strings.CutPrefix(strings.TrimSpace(text), "/")
	if !ok {
		return nil, false
	}
	fields := strings.Fields(word)
	if len(fields) == 0 {
		return nil, false
	}
	name := strings.ToLower(fields[0])
	switch name {
	case "model":
		m.threadInput.Reset()
		m.draftText = ""
		return m.openModelPicker(), true
	case "effort":
		m.threadInput.Reset()
		m.draftText = ""
		if len(fields) == 1 {
			return m.openEffortPicker(), true
		}
		curB, curM := m.draftBackend, m.draftModel
		if curB == "" && curM == "" {
			if m.remote != nil {
				curB, curM = m.remote.defaultAgent.Backend, m.remote.defaultAgent.Model
			} else if m.engine != nil {
				curB, curM = m.engine.DefaultChoice()
			}
		}
		norm, problem := m.checkSessionEffortPick(curB, curM, strings.Join(fields[1:], " "))
		if problem != "" {
			m.notice = noticeMsg{text: problem, isErr: true}
			return nil, true
		}
		m.draftEffort = norm
		m.notice = noticeMsg{text: "new session effort set to " + agent.EffortLabel(norm)}
		return nil, true
	case "budget":
		m.threadInput.Reset()
		m.draftText = ""
		m.openDraftBudgetDialog()
		return nil, true
	case "spend":
		m.threadInput.Reset()
		m.draftText = ""
		return m.openSpendOverlay(), true
	case "focus":
		m.threadInput.Reset()
		m.draftText = ""
		m.toggleFocusMode()
		return nil, true
	case "mouse":
		m.threadInput.Reset()
		m.draftText = ""
		m.toggleMouse()
		return nil, true
	case "theme":
		m.threadInput.Reset()
		m.draftText = ""
		m.cycleTheme()
		return nil, true
	case "help":
		m.threadInput.Reset()
		m.draftText = ""
		m.Overlay.Push(m.helpOverlay())
		return nil, true
	case "grill-me", "swarm", "teamwork":
		return m.submitDraft(text), true
	}
	// If it matches a session built-in command or workspace project command file,
	// submit it as a new session.
	if _, _, ok := engine.FindProjectCommand(engine.SessionCommands(), text); ok {
		return m.submitDraft(text), true
	}
	if m.ws.Root != "" {
		if _, _, ok := engine.FindProjectCommand(cachedProjectCommands(m.ws.Root), text); ok {
			return m.submitDraft(text), true
		}
	}
	return nil, false
}

// completionBlock renders the inline autocomplete popover directly above the
// composer, or nil when no completions are visible.
func (m *Shell) completionBlock(s *theme.Styles, w, maxRows int) []string {
	if !m.completionsVisible() || w < 18 {
		return nil
	}
	innerW := w - 2
	maxVis := completionMaxVisible
	if maxRows > 0 {
		// Reserve 3 rows: top border, footer rule/line, bottom border.
		avail := maxRows - 3
		if avail <= 0 {
			return nil
		}
		if avail < maxVis {
			maxVis = avail
		}
	}
	items := m.comp.items
	n := len(items)
	cur := clamp(m.comp.cursor, 0, n-1)
	start := 0
	if n > maxVis {
		start = clamp(cur-maxVis/2, 0, n-maxVis)
	}
	end := min(start+maxVis, n)

	bdr := s.Base.Foreground(s.Theme.AccentLine)
	wrapPanel := func(str string) string {
		return bdr.Render("│") + s.FillPanel(str, innerW) + bdr.Render("│")
	}

	out := make([]string, 0, (end-start)+4)
	out = append(out, bdr.Render("╭"+strings.Repeat("─", innerW)+"╮"))
	m.compRowMap = []int{-1}

	// Compute a neat aligned column width for command names.
	nameCol := 0
	for i := start; i < end; i++ {
		if l := ansi.StringWidth(strings.TrimSpace(items[i].Text)); l > nameCol {
			nameCol = l
		}
	}
	nameCol = min(nameCol, max(innerW/2, 12))

	for i := start; i < end; i++ {
		it := items[i]
		isSel := i == cur
		name := ansi.Truncate(strings.TrimSpace(it.Text), nameCol, "…")
		marker := "  "
		nameStyle := s.AccentBold
		detStyle := s.Muted
		grpStyle := s.Faint
		if isSel {
			marker = s.SelMarker.Render("▸ ")
			nameStyle = s.BandText
			detStyle = s.BandTextDim
			grpStyle = s.BandTextDim
		}

		grp := ""
		if it.Group != "" && innerW >= 44 {
			grp = " " + grpStyle.Render(it.Group) + " "
		}
		left := " " + marker + padRight(nameStyle.Render(name), nameCol)
		det := ""
		if d := strings.TrimSpace(oneLineText(it.Detail)); d != "" && it.Detail != "file" {
			rem := innerW - ansi.StringWidth(left) - ansi.StringWidth(grp) - 3
			if rem >= 8 {
				det = "  " + detStyle.Render(ansi.Truncate(sanitize(d), rem, "…"))
			}
		}
		row := left + det
		gap := max(innerW-ansi.StringWidth(row)-ansi.StringWidth(grp), 0)
		full := row + strings.Repeat(" ", gap) + grp
		if isSel {
			out = append(out, bdr.Render("│")+s.Band(full, innerW, true)+bdr.Render("│"))
		} else {
			out = append(out, wrapPanel(full))
		}
		m.compRowMap = append(m.compRowMap, i)
	}

	fLeft := " " + s.KeyHint.Render("tab") + " " + s.Faint.Render("accept · ") +
		s.KeyHint.Render("↑↓") + " " + s.Faint.Render("pick · ") +
		s.KeyHint.Render("esc") + " " + s.Faint.Render("close")
	fRight := ""
	if n > maxVis {
		fRight = s.Faint.Render(fmt.Sprintf("%d/%d ", cur+1, n))
	}
	if ansi.StringWidth(fLeft)+ansi.StringWidth(fRight)+1 > innerW {
		fLeft = " " + s.KeyHint.Render("tab") + " " + s.Faint.Render("accept")
	}
	fGap := max(innerW-ansi.StringWidth(fLeft)-ansi.StringWidth(fRight), 1)
	out = append(out,
		wrapPanel(ansi.Truncate(fLeft, max(innerW-ansi.StringWidth(fRight), 1), "…")+strings.Repeat(" ", fGap)+fRight),
		bdr.Render("╰"+strings.Repeat("─", innerW)+"╯"),
	)
	return out
}
