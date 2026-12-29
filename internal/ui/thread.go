package ui

import (
	"fmt"
	"strings"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/state"
	"github.com/morphis/gummi/internal/threadfold"
	"github.com/morphis/gummi/internal/ui/theme"
	"github.com/morphis/gummi/internal/webapi"
)

// The session thread: a single scrollable surface a session's page opens onto.
// Top to bottom it renders the compact 2-line session header, the conversation
// (history + live transcript), a pinned amber-framed decision card when open,
// and the framed composer.

const (
	threadGutter           = 2
	composerBlankRows      = 10
	sessionCrumbRows       = 10
	headerGap              = "   "
	maxCachedSessionEvents = 16
)

type threadScrollCacheKey struct {
	session       domain.SessionID
	w, h          int
	eventsLen     int
	transcriptLen int
	lastMsgLen    int
	lastMsgHash   uint64
	outputs       bool
	focusMode     bool
	composerH     int
	hasDecision   bool
	compVisible   bool
	compItems     int
	histSearch    bool
	attachCount   int
	todoRows      int
	todoFolded    bool
	todoShown     bool
	findMode      findMode
	busy          bool
	sending       bool
	hasErr        bool
}

func (m *Shell) threadInnerWidth(w int) int {
	colW := w
	if !m.railVisible() && w > maxReadWidth {
		colW = maxReadWidth
	}
	margin := 2
	if m.compactMode() || colW < 60 {
		margin = 1
	}
	return max(colW-margin*2, 12)
}

func (m *Shell) currentThreadScrollKey(r sessionRow, w, h int, hasDecision bool) threadScrollCacheKey {
	tLen, lastLen, lastHash, busy, hasErr := m.threadTranscriptSig(r.F.ID)
	return threadScrollCacheKey{
		session:       r.F.ID,
		w:             w,
		h:             h,
		eventsLen:     len(m.sessionEvents[r.F.ID]),
		transcriptLen: tLen,
		lastMsgLen:    lastLen,
		lastMsgHash:   lastHash,
		outputs:       m.threadOutputs,
		focusMode:     m.focusMode,
		composerH:     m.threadInput.Height(),
		hasDecision:   hasDecision,
		compVisible:   m.completionsVisible(),
		compItems:     len(m.comp.items),
		histSearch:    m.histSearch.active,
		attachCount:   len(m.threadAttachments[r.F.ID]),
		todoRows:      m.todoRows,
		todoFolded:    m.todoCollapsed,
		todoShown:     m.todoShown,
		findMode:      m.find.mode,
		busy:          busy,
		sending:       m.turnSending[r.F.ID] != "",
		hasErr:        hasErr,
	}
}

func (m *Shell) threadTranscriptSig(id domain.SessionID) (n, lastLen int, lastHash uint64, busy, hasErr bool) {
	if m.remote != nil {
		if snap, ok := m.remoteSessionSnap(id); ok {
			n = len(snap.Transcript)
			busy = snap.Busy || snap.Auditing
			hasErr = snap.Err != nil
			if n > 0 {
				last := snap.Transcript[n-1].Content
				lastLen = len(last)
				lastHash = quickStringHash(last)
			}
		}
		return
	}
	if m.engine != nil {
		if ff := m.engine.Freeform(id); ff != nil {
			n, lastLen = ff.TranscriptStats()
			snap := ff.Snapshot()
			busy = snap.Busy || snap.Auditing
			hasErr = snap.Err != nil
			if len(snap.Transcript) > 0 {
				last := snap.Transcript[len(snap.Transcript)-1].Content
				lastHash = quickStringHash(last)
			}
		}
	}
	return
}

// sessionPageChrome reports extra chrome rows outside threadView (now zero:
// identity, status, and budget live in the top bar and 2-line session header).
func sessionPageChrome(int) (crumb, blank int) {
	return 0, 0
}

// threadView renders the selected session's thread into w×h.
func (m *Shell) threadView(w, h int) string { return m.threadRender(w, h, false) }

type bodyRow struct {
	text    string
	raw     bool
	eventAt int
}

// threadRender lays out the four pinned regions (head, scrollable body,
// decision card, framed composer) into w×h, painted cleanly on BgPanel.
func (m *Shell) threadRender(w, h int, measure bool) string {
	if m.sel < 0 || m.sel >= len(m.rows) || w <= 0 {
		return ""
	}
	s := m.styles
	r := m.rows[m.sel]
	r.Events = m.sessionEvents[r.F.ID]
	f := r.F

	// Center reading column when no rail is shown on wide terminals (Focus Mode).
	colW := w
	padL := 0
	if !m.railVisible() && w > maxReadWidth {
		colW = maxReadWidth
		padL = (w - colW) / 2
	}
	margin := 2
	if m.compactMode() || colW < 60 {
		margin = 1
	}
	inner := max(colW-margin*2, 12)
	sidePad := strings.Repeat(" ", padL+margin)

	paint := func(str string) string {
		if str == "" {
			return s.FillPanel("", w)
		}
		return s.FillPanel(sidePad+ansi.Truncate(str, inner, "…"), w)
	}
	paintRaw := func(str string) string {
		return s.FillPanel(sidePad+str, w)
	}
	paintBodyRow := func(br bodyRow) string {
		if br.text == "" {
			return s.FillPanel("", w)
		}
		if br.raw {
			return s.FillPanel(sidePad+br.text, w)
		}
		return s.FillPanel(sidePad+ansi.Truncate(br.text, inner, "…"), w)
	}

	sep := 0
	if h >= composerBlankRows {
		sep = 1
	}

	// --- head: pinned 2-line session header (1-line on compact <100 cols) ---
	buildHead := func(withRule bool) []string {
		raw := threadHeader(s, m, r, inner)
		var out []string
		for _, l := range raw {
			out = append(out, paint(l))
		}
		if withRule && len(out) > 0 {
			out = append(out, paint(s.Separator.Render(strings.Repeat("─", inner))))
		}
		return out
	}
	head := buildHead(sep > 0)
	headMin := buildHead(false)

	// --- body: the conversation, scrollable ---
	// Store lightweight raw inner lines here; only the visible viewport slice
	// [start:end] is padded/filled with FillPanel inside composeThread.
	var body []bodyRow
	add := func(str string) {
		body = append(body, bodyRow{text: str, eventAt: -1})
	}
	blank := func() {
		body = append(body, bodyRow{eventAt: -1})
	}

	if m.remote != nil && !f.IsFreeform() {
		if items := m.remote.threads[f.ID]; len(items) > 0 {
			for _, l := range m.remoteHistoryBlock(s, items, inner) {
				add(l)
			}
			blank()
		}
	} else if hl, at := m.cachedHistoryBlock(f.ID, s, r.Events, inner); len(hl) > 0 {
		for i, l := range hl {
			body = append(body, bodyRow{text: l, eventAt: at[i]})
		}
		blank()
	}

	m.todoLive, m.todoBusy = nil, false
	if fl := m.freeformBlock(s, r, inner); len(fl) > 0 {
		for _, l := range fl {
			body = append(body, bodyRow{text: l, raw: true, eventAt: -1})
		}
		blank()
	}

	if len(body) == 0 {
		add(threadEmptyLine(s, f))
	}
	body = trimTrailingBlankBodyRows(body)
	if !measure {
		m.applyFind(s, f.ID, body)
		m.applyThreadSel(f.ID, body)
	}

	if !measure {
		if m.threadBodySession == f.ID && m.threadScroll > 0 && len(body) > m.threadBodyLen {
			m.threadScroll += len(body) - m.threadBodyLen
		}
		m.threadBodySession = f.ID
		m.threadBodyLen = len(body)
	}

	// --- foot: framed composer pinned at bottom ---
	var footMin []string
	for _, l := range strings.Split(m.inputBlock(s, r, inner, h), "\n") {
		footMin = append(footMin, paintRaw(l))
	}
	foot := footMin
	if sep > 0 {
		foot = append([]string{s.FillPanel("", w)}, footMin...)
	}

	// --- decision: amber-framed card pinned directly above the composer ---
	budget := 0
	if h > 0 && !measure {
		reserve := 0
		if len(head) > 0 {
			reserve = 1
		}
		budget = max(h-len(foot)-reserve-sep, 1)
	}
	decisionMin := m.openDecisionBlock(s, r, inner, budget)
	if !measure {
		m.decisionDrawn = len(decisionMin) > 0
	}
	for i := range decisionMin {
		decisionMin[i] = paintRaw(decisionMin[i])
	}
	decision := decisionMin
	if len(decisionMin) > 0 && sep > 0 {
		decision = append([]string{s.FillPanel("", w)}, decisionMin...)
	}

	var strip []string
	compShown := false
	findShown := false
	if !measure {
		stripBudget := 0
		if h > 0 {
			stripBudget = max(h-len(foot)-len(head)-len(decision)-2, 4)
		}
		for _, l := range m.completionBlock(s, inner, stripBudget) {
			strip = append(strip, paintRaw(l))
		}
		compShown = len(strip) > 0
	}

	// The todo panel rides in the strip's slot, so composeThread drops it
	// before the composer or a decision; a completion popup outranks it.
	todoStrip := false
	if !measure && len(strip) == 0 && h >= todoMinHeight {
		todos := m.sessionTodos(r, m.todoLive)
		if todoVisible(todos, m.todoBusy) {
			findReserve := 0
			if m.find.mode != findOff {
				findReserve = 1
			}
			room := h - len(foot) - len(head) - len(decision) - findReserve - 6
			for _, l := range todoPanelLines(s, todos, m.todoCollapsed, m.todoKeyHint(), inner, min(room, todoMaxRows+1)) {
				strip = append(strip, paintRaw(l))
			}
			todoStrip = len(strip) > 0
		}
	}
	if !measure {
		m.todoShown = todoStrip
		m.todoRows = 0
		if todoStrip {
			m.todoRows = len(strip)
		}
		if line := m.findLine(s, inner); line != "" {
			findShown = true
			strip = append([]string{paintRaw(line)}, strip...)
			// The search line takes a strip row too; keep it in the
			// scroll-cache key so the bound moves when search opens.
			m.todoRows = len(strip)
		}
		// When the strip exceeds the remaining viewport, drop todo rows
		// before ever dropping the active search/select bar.
		if findShown && h > 0 {
			rem := h - len(foot) - len(head) - len(decision)
			if len(strip) > rem {
				remMin := h - len(footMin) - len(headMin) - len(decisionMin)
				if remMin > rem {
					rem = remMin
				}
			}
			if rem >= 1 && len(strip) > rem {
				strip = strip[:rem]
				m.todoRows = len(strip)
				if len(strip) == 1 {
					m.todoShown = false
				}
			}
		}
	}

	if !measure {
		bodyBudget := bodyWindowBudget(head, headMin, decision, decisionMin, strip, foot, footMin, len(body), h)
		maxUp := max(len(body)-bodyBudget, 0)
		m.threadScroll = clamp(m.threadScroll, 0, maxUp)
		m.threadScrollKey = m.currentThreadScrollKey(r, w, h, len(decisionMin) > 0)
		m.threadScrollMax = maxUp
		m.threadScrollValid = true
		if m.pendingScrollAnchor && m.pendingScrollAnchorSession == f.ID {
			m.pendingScrollAnchor = false
			if target := m.pendingScrollAnchorEvent; target >= 0 {
				for row, br := range body {
					if br.eventAt == target {
						m.threadScroll = clamp(len(body)-bodyBudget-row, 0, maxUp)
						break
					}
				}
			}
		}
		m.findScroll(len(body), bodyBudget, maxUp)
		m.threadScroll = clamp(m.threadScroll, 0, maxUp)
		m.threadTopEvent = -1
		if len(body) > 0 {
			start := (len(body) - m.threadScroll) - bodyBudget
			m.threadTopEvent = body[clamp(start, 0, len(body)-1)].eventAt
		}
	}

	composeH := h
	if measure {
		composeH = 0
	}
	composed, lay := composeThread(s, head, headMin, body, paintBodyRow, decision, decisionMin, strip, foot, footMin, composeH, m.threadScroll, inner, w, sidePad)
	if !measure && h > 0 {
		colX := m.mainOriginX + len(sidePad)
		m.tgeom = threadGeom{
			ok: true, session: f.ID, x: colX, y: m.mainOriginY + lay.bodyY,
			start: lay.bodyStart, n: lay.bodyN, inner: inner, body: body,
		}
		// Session header hits (actions ⋯ + budget on line 0 right, model on line 1).
		if lay.headN > 0 {
			if !m.compactMode() {
				m.addHit(uv.Rect(colX+inner-3, m.mainOriginY, 3, 1), hitSessionActions, 0)
				bw := min(inner/3, 30)
				m.addHit(uv.Rect(colX+inner-3-bw, m.mainOriginY, bw, 1), hitBudget, 0)
			} else {
				bw := min(inner/3, 30)
				m.addHit(uv.Rect(colX+inner-bw, m.mainOriginY, bw, 1), hitBudget, 0)
			}
		}
		if lay.headN >= 2 && !m.compactMode() {
			m.addHit(uv.Rect(colX, m.mainOriginY+1, inner, 1), hitModel, 0)
		}
		// Activity toggle hits in visible body lines.
		for i := 0; i < lay.winN && lay.winY+i < len(composed); i++ {
			plain := strings.TrimPrefix(ansi.Strip(composed[lay.winY+i]), sidePad)
			if strings.HasPrefix(plain, "  ▎ ▸ ") || strings.HasPrefix(plain, "  │ ▾ ") {
				m.addHit(uv.Rect(colX, m.mainOriginY+lay.winY+i, inner, 1), hitThreadActivity, 0)
			}
		}
		// Decision card option hits.
		if lay.decN > 0 && len(m.decisionRowMap) > 0 {
			for i := 0; i < lay.decN-lay.decLead && i < len(m.decisionRowMap); i++ {
				if optIdx := m.decisionRowMap[i]; optIdx >= 0 {
					m.addHit(uv.Rect(colX, m.mainOriginY+lay.decY+lay.decLead+i, inner, 1), hitDecisionOption, optIdx)
				}
			}
		}
		// Completion popup hits.
		if lay.stripN > 0 && compShown {
			stripOff := 0
			if findShown {
				stripOff = 1
			}
			compY := m.mainOriginY + lay.stripY + stripOff
			compN := max(lay.stripN-stripOff, 0)
			if compN > 0 {
				m.hits.compPopup = uv.Rect(colX, compY, inner, compN)
				for i, idx := range m.compRowMap {
					if i < compN && idx >= 0 {
						m.addHit(uv.Rect(colX, compY+i, inner, 1), hitCompletionItem, idx)
					}
				}
			}
		}
		// Framed composer hits.
		compH := lay.footN - lay.footLead
		if compH > 0 {
			compY := m.mainOriginY + lay.footY + lay.footLead
			m.addHit(uv.Rect(colX, compY, inner, compH), hitComposer, 0)
			if compH >= 4 {
				barY := compY + compH - 2
				mw := min(inner/3, 28)
				m.addHit(uv.Rect(colX+2, barY, mw, 1), hitModel, 0)
				if rowIdx := lay.footY + lay.footLead + compH - 2; rowIdx >= 0 && rowIdx < len(composed) {
					barPlain := ansi.Strip(composed[rowIdx])
					for _, label := range []string{"↵ answer", "↵ send", "■ Stop"} {
						if idx := strings.Index(barPlain, label); idx >= 0 {
							ctaX := m.mainOriginX + ansi.StringWidth(barPlain[:idx])
							ctaW := ansi.StringWidth(label)
							if label == "■ Stop" {
								rest := barPlain[idx:]
								if end := strings.Index(rest, " · "); end >= 0 {
									ctaW = ansi.StringWidth(rest[:end])
								} else {
									ctaW = ansi.StringWidth(strings.TrimRight(rest, " │"))
								}
							}
							m.addHit(uv.Rect(ctaX, barY, ctaW, 1), hitComposerCTA, 0)
							break
						}
					}
				}
			}
		}
	}
	return strings.Join(composed, "\n")
}

type threadLayout struct {
	headN int
	winY  int
	winN  int
	// body rows inside the window: screen row of the first, its body
	// index, and how many (the window may carry scroll notes around them)
	bodyY     int
	bodyStart int
	bodyN     int
	decY      int
	decN      int
	decLead   int
	stripY    int
	stripN    int
	footY     int
	footN     int
	footLead  int
}

func bodyWindowBudget(head, headMin, decision, decisionMin, strip, foot, footMin []string, bodyLen, h int) int {
	if h <= 0 {
		return bodyLen
	}
	if len(foot) >= h {
		return 0
	}
	if len(foot)+len(decision)+len(head)+len(strip) > h {
		head, decision, foot = headMin, decisionMin, footMin
	}
	remaining := h - len(foot)
	if len(decision) > remaining {
		return 0
	}
	remaining -= len(decision)
	if len(head) > remaining {
		return 0
	}
	remaining -= len(head)
	if len(strip) <= remaining {
		remaining -= len(strip)
	}
	if bodyLen > remaining && remaining >= 2 {
		return remaining - 2
	}
	if bodyLen > remaining {
		return remaining
	}
	return bodyLen
}

func composeThread(s *theme.Styles, head, headMin []string, body []bodyRow, paintRow func(bodyRow) string, decision, decisionMin, strip, foot, footMin []string, h, up, inner, fullW int, sidePad string) ([]string, threadLayout) {
	paintSlice := func(rows []bodyRow) []string {
		out := make([]string, len(rows))
		for i, br := range rows {
			out[i] = paintRow(br)
		}
		return out
	}
	if h <= 0 {
		out := append([]string{}, head...)
		out = append(out, paintSlice(body)...)
		out = append(out, decision...)
		return append(append(out, strip...), foot...), threadLayout{}
	}
	if len(foot) >= h {
		return foot[len(foot)-h:], threadLayout{}
	}
	decLead := len(decision) - len(decisionMin)
	if len(foot)+len(decision)+len(head)+len(strip) > h {
		head, decision, foot = headMin, decisionMin, footMin
		decLead = 0
	}
	remaining := h - len(foot)
	if len(decision) > remaining {
		decision = decision[:remaining]
		head, body = nil, nil
		remaining = 0
	} else {
		remaining -= len(decision)
	}
	if len(head) > remaining {
		head = trimTrailingBlankLines(head[:remaining])
		body = nil
		remaining = 0
	} else {
		remaining -= len(head)
	}
	if len(strip) > remaining {
		strip = nil
	} else {
		remaining -= len(strip)
	}

	var window []string
	bodyLead, bodyStart, bodyN := 0, 0, len(body)
	if len(body) > remaining && remaining >= 2 {
		budget := remaining - 2
		up = clamp(up, 0, len(body)-budget)
		end := len(body) - up
		start := end - budget
		mark := func(arrow, key string, n int) string {
			note := scrollNote(s.Faint.Render, arrow, n)
			if note != "" {
				note += s.Faint.Render(" · ") + s.KeyHint.Render(key)
			}
			return s.FillPanel(sidePad+ansi.Truncate(note, inner, "…"), fullW)
		}
		bodyLead, bodyStart, bodyN = 1, start, budget
		window = make([]string, 0, budget+2)
		window = append(window, mark("↑", "pgup", start))
		for _, br := range body[start:end] {
			window = append(window, paintRow(br))
		}
		window = append(window, mark("↓", "pgdn", len(body)-end))
	} else if len(body) > remaining {
		up = clamp(up, 0, len(body)-remaining)
		end := len(body) - up
		bodyStart, bodyN = end-remaining, remaining
		window = paintSlice(body[end-remaining : end])
	} else {
		window = paintSlice(body)
	}

	out := append([]string{}, head...)
	winY := len(out)
	out = append(out, window...)
	for len(out)+len(decision)+len(strip)+len(foot) < h {
		out = append(out, s.FillPanel("", fullW))
	}
	decY := len(out)
	out = append(out, decision...)
	lead := len(foot) - len(footMin)
	out = append(out, foot[:lead]...)
	stripY := len(out)
	out = append(out, strip...)
	footY := len(out) - lead
	out = append(out, foot[lead:]...)
	return out, threadLayout{
		headN:     len(head),
		winY:      winY,
		winN:      len(window),
		bodyY:     winY + bodyLead,
		bodyStart: bodyStart,
		bodyN:     bodyN,
		decY:      decY,
		decN:      len(decision),
		decLead:   decLead,
		stripY:    stripY,
		stripN:    len(strip),
		footY:     footY,
		footN:     len(foot),
		footLead:  lead,
	}
}

func (m *Shell) maxThreadScroll(w, h int) int {
	if m.sel < 0 || m.sel >= len(m.rows) {
		return 0
	}
	r := m.rows[m.sel]
	key := m.currentThreadScrollKey(r, w, h, m.openDecision(r) != nil)
	if m.threadScrollValid && m.threadScrollKey == key {
		return m.threadScrollMax
	}
	// Cold cache (e.g. scroll called before first render at this size): render
	// once and cache the exact viewport clamp.
	m.threadRender(w, h, false)
	if m.threadScrollValid {
		return m.threadScrollMax
	}
	return 0
}

func trimTrailingBlankBodyRows(rows []bodyRow) []bodyRow {
	for len(rows) > 0 {
		t := rows[len(rows)-1].text
		if t != "" && strings.TrimSpace(ansi.Strip(t)) != "" {
			break
		}
		rows = rows[:len(rows)-1]
	}
	return rows
}

func trimTrailingBlankLines(lines []string) []string {
	for len(lines) > 0 && strings.TrimSpace(ansi.Strip(lines[len(lines)-1])) == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// threadHeader renders the modern 2-line session header (or 1-line compact
// status bar on <100 col terminals where title & budget sit in the top bar).
func threadHeader(s *theme.Styles, m *Shell, r sessionRow, inner int) []string {
	f := r.F
	wr := m.webRow(r)
	_, fullModel, shortModel := m.sessionModelDisplay(f)

	// Status tag matching web UI (amber Needs you, blue Running, neutral Open, green Done).
	var statusTag string
	switch wr.Status {
	case webapi.StatusNeeds:
		statusTag = s.TagNeeds.Render("● Needs you")
	case webapi.StatusRunning:
		statusTag = s.TagRun.Render("● Running")
	case webapi.StatusWatching:
		statusTag = s.TagRun.Render("◎ Watching")
	case webapi.StatusDone:
		statusTag = s.TagDone.Render("✓ Done")
	case webapi.StatusRetired:
		statusTag = s.TagOpen.Render("○ retired " + strings.ToLower(f.TypeName()))
	default:
		statusTag = s.TagOpen.Render("● Open")
	}

	// Compact <100 col: title + budget live in the top bar; render 1 crisp meta row
	// (when threadView is called directly on a very short frame, keep budget visible).
	if m.compactMode() {
		left := statusTag + " " + s.Faint.Render(f.ID.Ref())
		if shortModel != "" {
			left += s.Faint.Render(" · ") + s.Muted.Render(shortModel)
		}
		right := s.Faint.Render(m.stepSessionKeyHint())
		if r.DispatchedBy == "" && f.Budget.Envelope > 0 && inner >= 44 {
			sp, live := m.envelopeSpend(f)
			spent := sp.CreditEquivalent()
			if live > 0 {
				spent = live
			}
			right = s.Muted.Render(fmt.Sprintf("◔ %s / %s", domain.FormatDollars(spent), domain.FormatDollars(float64(f.Budget.Envelope))))
		}
		if ansi.StringWidth(left)+ansi.StringWidth(right)+1 > inner {
			return []string{ansi.Truncate(left, inner, "…")}
		}
		if ctx := m.liveSessionContext(f.ID); ctx.Tokens > 0 {
			var avail int
			if right != "" {
				avail = inner - ansi.StringWidth(left) - ansi.StringWidth(right) - 3
			} else {
				avail = inner - ansi.StringWidth(left) - 1
			}
			if meter := fitHeaderContextMeter(s, ctx, avail); meter != "" {
				if right != "" {
					right = meter + "  " + right
				} else {
					right = meter
				}
			}
		}
		gap := max(inner-ansi.StringWidth(left)-ansi.StringWidth(right), 1)
		return []string{left + strings.Repeat(" ", gap) + right}
	}

	// Wide / desktop: 2-line header.
	// Line 1: Bold title on left, quiet budget gauge + actions trigger (⋯) on right.
	budgetStr := formatHeaderBudget(s, m, f)
	actionsBtn := s.TopMuted.Render("⋯")
	rightPart := actionsBtn
	if budgetStr != "" {
		rightPart = budgetStr + " " + actionsBtn
	}
	titleRoom := max(inner-ansi.StringWidth(rightPart)-2, 8)
	title := s.Title.Render(ansi.Truncate(sanitize(f.Title), titleRoom, "…"))
	gap := max(inner-ansi.StringWidth(title)-ansi.StringWidth(rightPart), 1)
	line1 := title + strings.Repeat(" ", gap) + rightPart

	// Line 2: Status tag · #num · Model · started HH:MM · parent/child count.
	meta := []string{statusTag + " " + s.Faint.Render(f.ID.Ref())}
	if f.IsFreeform() && fullModel != "" {
		meta = append(meta, s.Muted.Render(fullModel))
	}
	if !f.CreatedAt.IsZero() {
		meta = append(meta, s.Muted.Render("started "+f.CreatedAt.Format("15:04")))
	}
	if r.DispatchedBy != "" {
		meta = append(meta, s.Muted.Render("started by "+m.sessionName(r.DispatchedBy)))
	} else if r.Dispatched > 0 {
		meta = append(meta, s.Muted.Render(fmt.Sprintf("started %d session%s", r.Dispatched, plural(r.Dispatched))))
	}
	if !f.IsFreeform() {
		meta = append(meta, s.Faint.Render("read-only"))
	}
	line2 := strings.Join(meta, s.Faint.Render(" · "))
	if ctx := m.liveSessionContext(f.ID); ctx.Tokens > 0 {
		avail := inner - ansi.StringWidth(line2) - 2
		if meter := fitHeaderContextMeter(s, ctx, avail); meter != "" {
			gap2 := max(inner-ansi.StringWidth(line2)-ansi.StringWidth(meter), 2)
			line2 += strings.Repeat(" ", gap2) + meter
		}
	}
	return []string{line1, line2}
}

// formatHeaderBudget renders the right-aligned session budget readout matching
// the web UI: quiet ring + "$1.42 / $20 (alt+b)", turning amber at >=90%.
func formatHeaderBudget(s *theme.Styles, m *Shell, f domain.Session) string {
	sp, live := m.envelopeSpend(f)
	spent := sp.CreditEquivalent()
	est := estMark(sp)
	if live > 0 {
		spent = live
		est = "~"
	}
	envelope := f.Budget.Envelope
	if r, ok := m.rowByID(f.ID); ok && r.DispatchedBy != "" {
		envelope = 0
	}
	if envelope > 0 {
		env := float64(envelope)
		pct := int((spent / env) * 100)
		ring := budgetRingGlyph(pct)
		text := fmt.Sprintf("%s %s%s / %s", ring, est, domain.FormatDollars(spent), domain.FormatDollars(env))
		if pct >= 90 {
			return s.TagNeeds.Render(fmt.Sprintf("%s · %d%% (alt+b raise)", text, min(pct, 999)))
		}
		return s.Muted.Render(text) + " " + s.Faint.Render("(alt+b)")
	}
	if !sp.Zero() || live > 0 {
		return s.Muted.Render("◔ " + est + domain.FormatDollars(spent))
	}
	return ""
}

func budgetRingGlyph(pct int) string {
	switch {
	case pct >= 90:
		return "◕"
	case pct >= 50:
		return "◑"
	case pct > 0:
		return "◔"
	default:
		return "○"
	}
}

func threadEmptyLine(s *theme.Styles, f domain.Session) string {
	if f.OneLiner != "" {
		return s.Subtle.Render(sanitize(f.OneLiner))
	}
	return s.Faint.Render("No messages yet — type below to start.")
}

// remoteHistoryBlock renders a retired workflow session's folded webapi.Items
// when the TUI is attached to a remote gummi web host.
func (m *Shell) remoteHistoryBlock(s *theme.Styles, items []webapi.Item, w int) []string {
	var lines []string
	for _, it := range items {
		if len(lines) == 0 {
			lines = append(lines, boundaryRule(s, "history", "", "", it.Time, w), "")
		}
		tf := webItemToThreadfold(it)
		lines = append(lines, historyItemLines(s, tf, w, m.threadOutputs)...)
	}
	return lines
}

func webItemToThreadfold(it webapi.Item) threadfold.Item {
	out := threadfold.Item{
		Seq:    it.Seq,
		Key:    it.Key,
		T:      threadfold.ItemType(it.T),
		At:     it.Time,
		Author: it.Author,
		Text:   it.Text,
		Via:    it.Via,
		By:     it.By,
	}
	if it.T == webapi.ItemActivity {
		out.T = threadfold.ItemTools
		for _, sub := range it.Items {
			for _, tc := range sub.Tools {
				out.Tools = append(out.Tools, webToolCallToThreadfold(tc))
			}
		}
	} else {
		for _, tc := range it.Tools {
			out.Tools = append(out.Tools, webToolCallToThreadfold(tc))
		}
	}
	return out
}

func webToolCallToThreadfold(tc webapi.ToolCall) threadfold.ToolCall {
	st := tc.Status
	switch st {
	case "ok":
		st = state.StatusOK
	case "fail":
		st = state.StatusFail
	}
	skill := tc.Skill
	if skill == "" {
		skill = threadfold.SkillCallFromLabel(tc.Tool, tc.Detail, tc.Label)
	}
	return threadfold.ToolCall{
		Tool:   tc.Tool,
		Label:  tc.Label,
		Detail: tc.Detail,
		Status: st,
		MS:     tc.Ms,
		Output: tc.Output,
		Parent: tc.Parent,
		Skill:  skill,
		Input:  tc.Input,
	}
}

// historyBlock renders stored session events from threadfold.Items.
func (m *Shell) historyBlock(s *theme.Styles, events []state.SessionEvent, w int) (lines []string, at []int) {
	for i, it := range threadfold.Items(events) {
		if len(lines) == 0 {
			lines = append(lines, boundaryRule(s, "history", "", "", it.At, w), "")
			at = append(at, -1, -1)
		}
		if it.T != threadfold.ItemTools {
			for _, l := range historyItemLines(s, it, w, m.threadOutputs) {
				lines = append(lines, l)
				at = append(at, i*historyCallSlots)
			}
			continue
		}
		for j, c := range it.Tools {
			one := it
			one.Tools = []threadfold.ToolCall{c}
			for _, l := range historyItemLines(s, one, w, m.threadOutputs) {
				lines = append(lines, l)
				at = append(at, i*historyCallSlots+min(j, historyCallSlots-1))
			}
		}
	}
	return lines, at
}

const historyCallSlots = 1 << 16

func historyItemLines(s *theme.Styles, it threadfold.Item, w int, showOutput bool) []string {
	switch it.T {
	case threadfold.ItemYou:
		return renderUserMessage(s, it.Author, it.Text, it.At, w)
	case threadfold.ItemMessage:
		return renderAgentMessage(s, "Agent", "", it.Text, it.At, w)
	case threadfold.ItemTools:
		var out []string
		for _, c := range it.Tools {
			lineW := max(w-6-subagentIndentW(c.Parent), 8)
			sk := c.Skill
			if sk == "" {
				sk = threadfold.SkillCallFromLabel(c.Tool, c.Detail, c.Label)
			}
			var lineView string
			if sk != "" {
				lineView = skillToolLineView(s, sk, lineW)
			} else {
				lineView = toolLineView(s, todoCallLabel(c.Tool, c.Label, c.Input), lineW)
			}
			out = append(out, "  "+subagentIndent(s, c.Parent)+eventMarker(s, c.Status)+lineView)
			if showOutput {
				out = append(out, toolDiffLines(s, c.Tool, c.Detail, c.Label, c.Input, c.Parent, w)...)
			}
			if c.Output != "" {
				status := engine.ToolPending
				switch c.Status {
				case state.StatusOK:
					status = engine.ToolOK
				case state.StatusFail:
					status = engine.ToolFail
				}
				out = append(out, toolOutputLines(s, status, c.Output, w, showOutput)...)
			}
		}
		return out
	default:
		return []string{"  " + eventMarker(s, "") + s.Muted.Render(ansi.Truncate(it.Text, max(w-4, 8), "…"))}
	}
}

func (m *Shell) freeformBlock(s *theme.Styles, r sessionRow, w int) []string {
	if !r.F.IsFreeform() {
		return nil
	}
	sending := m.turnSending[r.F.ID]
	if m.remote != nil {
		snap, ok := m.remoteSessionSnap(r.F.ID)
		if !ok || (len(snap.Transcript) == 0 && snap.Err == nil && !snap.Busy && !snap.Auditing && sending == "") {
			if sending != "" {
				return m.askingLines(s, sending, w)
			}
			return m.freeformAbsentLines(s, r, w)
		}
		return m.conversationLines(s, r, snap, w, sending)
	}
	var ff *engine.FreeformSession
	if m.engine != nil {
		ff = m.engine.Freeform(r.F.ID)
	}
	if ff == nil {
		if sending != "" {
			return m.askingLines(s, sending, w)
		}
		return m.freeformAbsentLines(s, r, w)
	}
	snap := ff.Snapshot()
	if len(snap.Transcript) == 0 && sending == "" {
		return m.freeformAbsentLines(s, r, w)
	}
	return m.conversationLines(s, r, snap, w, sending)
}

func (m *Shell) conversationLines(s *theme.Styles, r sessionRow, snap engine.Snapshot, w int, sending string) []string {
	m.todoLive, m.todoBusy = liveTodos(snap.Transcript), snap.Busy
	lines := m.cachedTranscriptLines(r.F.ID, s, snap, w, m.threadOutputs, m.now(), false, m.outputsKeyHint())
	if snap.Err != nil {
		for _, l := range strings.Split(wrapError(snap.Err.Error(), max(w-4, 8)), "\n") {
			lines = append(lines, s.Fill(s.Error.Render("  "+l), w, s.Theme.ErrorSoft))
		}
		lines = append(lines, "")
	}
	if sending != "" && !delivered(snap, sending) {
		lines = append(lines, m.askingLines(s, sending, w)...)
	}
	// Live working strip with elapsed time and live turn spend.
	if snap.Auditing && !snap.Busy {
		lines = append(lines, s.Fill(s.Info.Bold(true).Render("▎")+" "+s.Info.Bold(true).Render(m.spinner()+" "+engine.ObjectiveAuditing+"…"), w, s.Theme.InfoSoft))
	} else if snap.Busy {
		lines = append(lines, m.liveWorkingLine(s, snap, w))
	}
	if q := queuedLines(s, snap.Queued, w); len(q) > 0 {
		lines = append(lines, "")
		lines = append(lines, q...)
	}
	return lines
}

// liveWorkingLine renders a full-width InfoSoft-tinted live status strip
// ("▎ ⣾ Working… · Bash git status · 14s"). It is the session page's one
// animated busy cue and its one clock: the header names the status without
// motion, and Stop lives only in the composer, beside where the person types.
func (m *Shell) liveWorkingLine(s *theme.Styles, snap engine.Snapshot, w int) string {
	parts := []string{s.Info.Bold(true).Render(m.spinner() + " Working…")}
	if tool := activeToolSummary(snap); tool != "" {
		parts = append(parts, s.Subtle.Render(ansi.Truncate(sanitize(tool), max(w/3, 14), "…")))
	}
	if start := turnStartTime(snap); !start.IsZero() {
		if sec := int(m.now().Sub(start).Seconds()); sec >= 1 {
			parts = append(parts, s.Subtle.Render(formatDurationCompact(sec)))
		}
	}
	left := s.Info.Bold(true).Render("▎") + " " + strings.Join(parts, s.Faint.Render(" · "))
	return s.Fill(ansi.Truncate(left, max(w, 8), "…"), w, s.Theme.InfoSoft)
}

func activeToolSummary(snap engine.Snapshot) string {
	for i := len(snap.Transcript) - 1; i >= 0; i-- {
		msg := snap.Transcript[i]
		if msg.Author == engine.AuthorUser {
			break
		}
		if msg.Author == engine.AuthorTool && msg.ToolStatus == engine.ToolPending {
			if t := strings.TrimSpace(oneLineText(msg.Content)); t != "" {
				return t
			}
			return strings.TrimSpace(msg.Tool)
		}
	}
	return ""
}

func turnStartTime(snap engine.Snapshot) time.Time {
	for i := len(snap.Transcript) - 1; i >= 0; i-- {
		if snap.Transcript[i].Author == engine.AuthorUser && !snap.Transcript[i].At.IsZero() {
			return snap.Transcript[i].At
		}
	}
	return time.Time{}
}

func formatDurationCompact(sec int) string {
	if sec < 60 {
		return fmt.Sprintf("%ds", sec)
	}
	return fmt.Sprintf("%dm%02ds", sec/60, sec%60)
}

func (m *Shell) freeformAbsentLines(s *theme.Styles, r sessionRow, w int) []string {
	if r.F.Stage == domain.StageDone {
		return nil
	}
	return []string{"  " + s.Faint.Render(ansi.Truncate("Type below to start.", max(w-2, 8), "…"))}
}

func delivered(snap engine.Snapshot, text string) bool {
	for i := len(snap.Transcript) - 1; i >= 0; i-- {
		if msg := snap.Transcript[i]; msg.Author == engine.AuthorUser {
			return msg.Content == text
		}
	}
	return false
}

func (m *Shell) askingLines(s *theme.Styles, text string, w int) []string {
	out := renderUserMessage(s, "you", text, m.now(), w)
	out = append(out, "")
	out = append(out, s.Fill(s.Info.Bold(true).Render("▎")+" "+s.Info.Bold(true).Render(m.spinner()+" Sending…"), w, s.Theme.InfoSoft))
	return out
}

func boundaryRule(s *theme.Styles, stage, role, model string, at time.Time, w int) string {
	label := stage
	if role != "" {
		label += " · " + role
	}
	if model != "" {
		label += " · " + model
	}
	ts := ""
	if !at.IsZero() {
		ts = at.Format("15:04")
	}
	head := "── " + label + " "
	tail := "──"
	if ts != "" {
		tail = " " + ts + " ──"
	}
	fill := max(w-ansi.StringWidth(head)-ansi.StringWidth(tail), 0)
	return s.Faint.Render(head + strings.Repeat("─", fill) + tail)
}

func eventMarker(s *theme.Styles, status string) string {
	switch status {
	case state.StatusOK:
		return s.Success.Render("✓ ")
	case state.StatusFail:
		return s.Error.Render("✗ ")
	case threadfold.StatusWatching:
		return s.Info.Render("◎ ")
	default:
		return s.Faint.Render("· ")
	}
}
