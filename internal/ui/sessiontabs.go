package ui

import (
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// The thread and the stats are VIEWS, not actions: reading is what you do
// before answering, so they are tabs one keystroke away that never compete
// with the decision. The tab bar switches which full surface is MOUNTED:
// the bar is chrome drawn above whichever of the two is mounted, and
// switching is mount/unmount.
//
// The keys are alt chords because the session page's composer owns every
// printable key — the same reason alt+o toggles tool output and alt+j/k
// step sessions.
type sessionTab string

const (
	sessionTabThread sessionTab = "thread"
	// cardTabStats is where the session's money and hours went
	// (statsview.go). It is "stats" and not "run" because run is already a
	// verb here.
	sessionTabStats sessionTab = "stats"
)

// cardTabKeys maps each tab to the chord that selects it.
var sessionTabKeys = map[sessionTab]string{
	sessionTabThread: "alt+t",
	sessionTabStats:  "alt+r",
}

// activeSessionTab reports which of the two is on screen, read from the
// surfaces themselves rather than from a stored mode.
func (m *Shell) activeSessionTab() sessionTab {
	if m.stats != nil {
		return sessionTabStats
	}
	return sessionTabThread
}

// cardTabBar renders the bar. The active tab is titled, the others are
// muted and wear their chord, so the row teaches the keys instead of
// requiring them known — the same label-first, key-demoted shape the
// action list uses.
func (m *Shell) sessionTabBar(active sessionTab, w int) string {
	r, ok := m.selected()
	if !ok {
		return ""
	}
	s := m.styles
	tabs := []sessionTab{sessionTabThread}
	if statsHasRecord(r) {
		tabs = append(tabs, sessionTabStats)
	}
	out := " "
	for i, t := range tabs {
		if i > 0 {
			out += s.Faint.Render("  ·  ")
		}
		name := string(t)
		if t == active {
			out += s.PaneTitleActive.Render(name)
			continue
		}
		out += s.Muted.Render(name) + " " + s.KeyHint.Render(sessionTabKeys[t])
	}
	return ansi.Truncate(out, w, "…")
}

// cardSurface draws the bar above whichever surface is mounted, giving
// the surface the rows the bar did not take.
func (m *Shell) sessionSurface(active sessionTab, w, h int, render func(int, int) string) string {
	bar := m.sessionTabBar(active, w)
	if bar == "" || h <= 1 {
		return render(w, h)
	}
	return bar + "\n" + render(w, h-1)
}

// cardTabKey answers the chords, from whichever surface is mounted — one
// handler, so a chord can never work on one of them and not the other.
func (m *Shell) sessionTabKey(key string) (tea.Cmd, bool) {
	r, ok := m.selected()
	if !ok {
		return nil, false
	}
	tab, ok := sessionTabFor(key)
	if !ok {
		return nil, false
	}
	if tab == m.activeSessionTab() {
		// already here. Answered rather than passed on, so the chord never
		// falls through to the mounted surface and types (or scrolls)
		// instead of being the no-op it looks like.
		return nil, true
	}
	switch tab {
	case sessionTabThread:
		m.stats = nil
		return nil, true
	case sessionTabStats:
		if !statsHasRecord(r) {
			// a chord the help table lists answers, even when the surface
			// it names has nothing on it
			m.notice = noticeMsg{text: r.F.Name() + ": nothing has run on this session yet"}
			return nil, true
		}
		return m.openStats(r.F), true
	}
	return nil, false
}

// cardTabFor resolves a chord to its tab.
func sessionTabFor(key string) (sessionTab, bool) {
	for t, k := range sessionTabKeys {
		if k == key {
			return t, true
		}
	}
	return "", false
}

// cardTabBindings are the rows every session surface's key table carries,
// so the ? overlay names the way between the tabs from each.
func (m *Shell) sessionTabBindings() []binding {
	r, haveSession := m.selected()
	bs := []binding{{key: "alt+t", label: "thread", help: "the session's conversation — where you answer the decision"}}
	if !haveSession || statsHasRecord(r) {
		bs = append(bs, binding{key: "alt+r", label: "stats", help: "where the session's credits and hours went — its passes, what each cost, and how much was work done twice"})
	}
	return bs
}

// withSessionTabs splices the tab rows into a session surface's key table just
// above its last row.
//
// Last, by the convention every one of those tables already follows, is
// the way out — and it has to stay there: the status bar sheds hints
// from the second-to-last backwards precisely so a surface's escape
// hatch outlives every other row (statusbar.Render). Appending the tabs
// would bury it; prepending them would spend the bar's first, widest
// slots on navigation instead of on what enter does.
func (m *Shell) withSessionTabs(bs []binding) []binding {
	tabs := m.sessionTabBindings()
	if len(bs) == 0 {
		return tabs
	}
	out := make([]binding, 0, len(bs)+len(tabs))
	out = append(out, bs[:len(bs)-1]...)
	out = append(out, tabs...)
	return append(out, bs[len(bs)-1])
}
