package ui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
)

// hitKind identifies an interactive screen region recorded during draw so
// handleMouse can dispatch clicks without duplicating layout math.
type hitKind int

const (
	hitNone hitKind = iota
	hitNewSession
	hitSessionRow
	hitFoldEarlier
	hitSpendFooter
	hitFocusToggle
	hitPalette
	hitBudget
	hitSessionActions
	hitModel
	hitStarter
	hitComposer
	hitComposerCTA
	hitDecisionOption
	hitCompletionItem
	hitThreadActivity
)

type hitRegion struct {
	rect  uv.Rectangle
	kind  hitKind
	index int
}

// uiHits stores the screen-space interactive hitboxes computed on the last
// draw frame. Cleared at the start of draw().
type uiHits struct {
	regions   []hitRegion
	compPopup uv.Rectangle
	railBodyH int
	railRows  int
	railStart int
}

func (m *Shell) resetHits() {
	m.tgeom.ok = false
	m.hits.regions = m.hits.regions[:0]
	m.hits.compPopup = uv.Rectangle{}
	m.hits.railBodyH = 0
	m.hits.railRows = 0
	m.hits.railStart = 0
}

func (m *Shell) addHit(r uv.Rectangle, kind hitKind, index int) {
	if r.Empty() {
		return
	}
	m.hits.regions = append(m.hits.regions, hitRegion{rect: r, kind: kind, index: index})
}

func rectContains(r uv.Rectangle, x, y int) bool {
	return !r.Empty() && x >= r.Min.X && x < r.Max.X && y >= r.Min.Y && y < r.Max.Y
}

// SetMouse enables or disables terminal mouse reporting (cell-motion clicks
// and scroll wheel). On by default; set false when GUMMI_MOUSE=off.
func (m *Shell) SetMouse(enabled bool) { m.mouseEnabled = enabled }

// MouseEnabled reports whether terminal mouse reporting is enabled.
func (m *Shell) MouseEnabled() bool { return m.mouseEnabled }

// toggleMouse flips terminal mouse reporting live (for users who want plain
// click-drag text copy without holding Shift).
func (m *Shell) toggleMouse() {
	m.mouseEnabled = !m.mouseEnabled
	if m.mouseEnabled {
		m.notice = noticeMsg{text: "mouse support enabled — drag in the thread to copy text"}
	} else {
		m.notice = noticeMsg{text: "mouse support paused — drag to select text; toggle back via ctrl+k"}
	}
}

// scrollRailBy shifts the left session rail's viewport by delta lines
// (positive scrolls down, negative scrolls up).
func (m *Shell) scrollRailBy(delta int) {
	if m.hits.railBodyH <= 0 || m.hits.railRows <= m.hits.railBodyH {
		m.railScroll = 0
		m.railScrollPinned = false
		return
	}
	if !m.railScrollPinned {
		m.railScroll = m.hits.railStart
		m.railScrollPinned = true
	}
	maxStart := max(m.hits.railRows-m.hits.railBodyH, 0)
	m.railScroll = clamp(m.railScroll+delta, 0, maxStart)
}

// handleMouse routes mouse clicks and wheel events across overlays, rail,
// thread, draft starters, decision cards, completion popups, and headers.
func (m *Shell) handleMouse(msg tea.MouseMsg) tea.Cmd {
	if consumed, cmd := m.Overlay.HandleMouse(msg); consumed {
		return cmd
	}
	if cmd, ok := m.threadSelMouse(msg); ok {
		return cmd
	}
	ev := msg.Mouse()
	l := m.computeLayout()

	switch em := msg.(type) {
	case tea.MouseWheelMsg:
		up := em.Button == tea.MouseWheelUp
		down := em.Button == tea.MouseWheelDown
		if !up && !down {
			return nil
		}
		if rectContains(m.hits.compPopup, ev.X, ev.Y) && m.completionsVisible() {
			if up {
				if m.comp.cursor > 0 {
					m.comp.cursor--
				}
			} else if m.comp.cursor < len(m.comp.items)-1 {
				m.comp.cursor++
			}
			return nil
		}
		if rectContains(l.Rail, ev.X, ev.Y) {
			if up {
				m.scrollRailBy(-3)
			} else {
				m.scrollRailBy(3)
			}
			return nil
		}
		if rectContains(l.Main, ev.X, ev.Y) {
			if m.sessionOpen && !m.draftActive {
				if up {
					m.scrollThreadBy(3)
				} else {
					m.scrollThreadBy(-3)
				}
				return nil
			}
			if !m.draftActive && len(m.rows) > 0 {
				if up {
					m.moveSel(-1)
				} else {
					m.moveSel(1)
				}
				return nil
			}
		}
		return nil

	case tea.MouseClickMsg:
		if em.Button != tea.MouseLeft {
			return nil
		}
		// Walk in reverse so more specific regions registered later win over
		// their containing pane/composer box.
		for i := len(m.hits.regions) - 1; i >= 0; i-- {
			hr := m.hits.regions[i]
			if !rectContains(hr.rect, ev.X, ev.Y) {
				continue
			}
			return m.activateHit(hr)
		}
		if rectContains(l.Rail, ev.X, ev.Y) {
			m.railFocused = true
			m.blurThreadInput()
			return nil
		}
		return nil
	}
	return nil
}

func (m *Shell) activateHit(hr hitRegion) tea.Cmd {
	switch hr.kind {
	case hitNewSession:
		m.railScrollPinned = false
		m.OpenNewSession()
		return m.remoteSyncFocusCmd()
	case hitSessionRow:
		if hr.index >= 0 && hr.index < len(m.rows) {
			m.railScrollPinned = false
			return m.jumpToSession(m.rows[hr.index].F.ID)
		}
		return nil
	case hitFoldEarlier:
		m.toggleArchive()
		return nil
	case hitSpendFooter:
		return m.openSpendOverlay()
	case hitFocusToggle:
		m.toggleFocusMode()
		return nil
	case hitPalette:
		m.openPalette("")
		return nil
	case hitBudget:
		if m.draftActive {
			m.openDraftBudgetDialog()
			return nil
		}
		return m.workspaceVerb("u")
	case hitSessionActions:
		if r, ok := m.selected(); ok && m.sessionOpen {
			m.openSessionActions(r)
		}
		return nil
	case hitModel:
		return m.openModelPicker()
	case hitStarter:
		if hr.index >= 0 && hr.index < len(draftStarters) {
			return m.submitDraft(draftStarters[hr.index])
		}
		return nil
	case hitCompletionItem:
		if m.completionsVisible() && hr.index >= 0 && hr.index < len(m.comp.items) {
			return m.acceptCompletion(m.comp.items[hr.index])
		}
		return nil
	case hitDecisionOption:
		r, ok := m.selected()
		if !ok {
			return nil
		}
		d := m.visibleDecision(r)
		if d == nil {
			return nil
		}
		m.railFocused = false
		m.focusThreadInput()
		m.threadFreeForm = false
		m.syncDecision(d)
		if d.ask != nil && d.ask.MultiPick && len(d.ask.Options) > 0 && hr.index < len(d.ask.Options) {
			m.decisionCursor = hr.index
			m.decisionPicked[hr.index] = !m.decisionPicked[hr.index]
			return nil
		}
		m.decisionCursor = hr.index
		m.threadScroll = 0
		return m.answerDecision(r, d)
	case hitThreadActivity:
		m.threadOutputs = !m.threadOutputs
		return nil
	case hitComposerCTA:
		if m.draftActive {
			text := strings.TrimSpace(m.threadInput.Value())
			if text == "" {
				m.railFocused = false
				m.focusThreadInput()
				return nil
			}
			m.resetCompletions()
			if strings.HasPrefix(text, "/") {
				if cmd, handled := m.runDraftSlashBuiltin(text); handled {
					return cmd
				}
				filter := strings.TrimSpace(text[1:])
				m.threadInput.Reset()
				m.draftText = ""
				m.openPalette(filter)
				return nil
			}
			return m.submitDraft(text)
		}
		if r, ok := m.selected(); ok && m.sessionOpen {
			m.resetCompletions()
			m.resetHistory()
			text := strings.TrimSpace(m.threadInput.Value())
			if text == "" {
				if m.sessionBusy(r) {
					return m.parkVerb()
				}
				if !m.threadFreeForm {
					if d := m.visibleDecision(r); d != nil {
						m.syncDecision(d)
						m.threadScroll = 0
						return m.answerDecision(r, d)
					}
					if m.openDecision(r) != nil {
						m.notice = noticeMsg{text: "the decision needs more room than this window has — make the terminal taller to answer it", isErr: true}
						return nil
					}
					if r.F.IsFreeform() && len(m.threadAttachments[r.F.ID]) > 0 {
						m.threadScroll = 0
						return m.sendThreadMessage(r.F, "")
					}
				}
				m.railFocused = false
				m.focusThreadInput()
				return nil
			}
			m.threadScroll = 0
			if r.F.IsFreeform() && strings.EqualFold(text, "/model") {
				m.threadInput.Reset()
				return m.openModelPicker()
			}
			if r.F.IsFreeform() && strings.EqualFold(text, "/effort") {
				m.threadInput.Reset()
				return m.openEffortPicker()
			}
			return m.submitThreadLine(r, text)
		}
		return nil
	case hitComposer:
		m.railFocused = false
		m.focusThreadInput()
		return nil
	}
	return nil
}

// toggleFocusMode shows or hides the left session rail and keeps keyboard
// focus on the main composer if the rail disappears while focused.
func (m *Shell) toggleFocusMode() {
	m.focusMode = !m.focusMode
	if m.focusMode && m.railFocused {
		m.railFocused = false
		m.focusThreadInput()
	}
}
