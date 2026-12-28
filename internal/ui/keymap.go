package ui

import (
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/ui/statusbar"
)

// binding is one key -> action pair. Each surface declares its keys as a
// binding table so the status bar's hint row and the ? help overlay render
// from one source of truth.
type binding struct {
	key    string
	label  string
	help   string
	bar    bool
	sticky bool
}

func barHints(bs []binding) []statusbar.Hint {
	var hs []statusbar.Hint
	for _, b := range bs {
		if b.bar {
			hs = append(hs, statusbar.Hint{Key: b.key, Label: b.label, Sticky: b.sticky})
		}
	}
	return hs
}

func helpRows(bs []binding) [][2]string {
	rows := make([][2]string, 0, len(bs))
	for _, b := range bs {
		h := b.help
		if h == "" {
			h = b.label
		}
		rows = append(rows, [2]string{b.key, h})
	}
	return rows
}

func (m *Shell) activeSurface() (string, []binding) {
	switch {
	case m.draftActive && !m.railFocused:
		return "new session", m.draftBindings()
	case len(m.rows) > 0 && m.sessionOpen && !m.railFocused:
		return "session", m.sessionPageBindings()
	case len(m.rows) > 0:
		return "workspace", m.workspaceBindings()
	default:
		return "new session", m.splashBindings()
	}
}

func (m *Shell) withHelpKey(bs []binding) []binding {
	help := binding{
		key: m.helpKeyHint(), label: "help",
		help: "this table — ? types here rather than opening help",
		bar:  true,
	}
	if len(bs) == 0 {
		return []binding{help}
	}
	out := make([]binding, 0, len(bs)+1)
	out = append(out, bs[:len(bs)-1]...)
	out = append(out, help)
	return append(out, bs[len(bs)-1])
}

func (m *Shell) helpOverlay() *helpDialog {
	name, bs := m.activeSurface()
	rows := helpRows(bs)
	if name == "workspace" {
		rows = append(rows, [2]string{"", ""})
		rows = append(rows, [2]string{"", "— GLYPHS —"})
		rows = append(rows, workspaceGlyphLegend()...)
		rows = append(rows, [2]string{"~", "estimated — not yet the metered spend"})
	}
	rows = append(rows,
		[2]string{"", ""},
		[2]string{"", "— MOUSE —"},
		[2]string{"wheel", "scroll thread, session rail, or open overlay"},
		[2]string{"click", "open session, toggle activity, pick option, click pills"},
		[2]string{"drag", "select thread text; copied on release"},
		[2]string{"shift+drag", "select & copy terminal text natively (ctrl+k toggles mouse)"},
	)
	if m.zellij {
		rows = append(rows,
			[2]string{"", ""},
			[2]string{"", "— ZELLIJ —"},
			[2]string{"ctrl+]/f2", "toggle session rail (replaces alt+[)"},
			[2]string{"ctrl+e/f3", "expand/collapse tool output (replaces alt+o)"},
			[2]string{"f10", "fold/unfold the agent's todo panel (replaces alt+t)"},
			[2]string{"ctrl+↑↓", "previous / next session (replaces alt+j/k)"},
			[2]string{"ctrl+\\", "switch focus between rail and composer"},
			[2]string{"f1/f4/f5/f8/f9", "help · model · budget · stop turn · $EDITOR (replaces ctrl+g)"},
			[2]string{"/mouse", "mouse reporting starts off in Zellij for text selection; toggle here"},
		)
	}
	return &helpDialog{title: "keys · " + name, rows: rows}
}

func (m *Shell) draftBindings() []binding {
	if len(m.rows) == 0 {
		return []binding{
			{key: "alt+1..3", label: "starter", help: "start from a suggested prompt", bar: true},
			{key: "alt+m", label: "model", help: "pick agent and model", bar: true},
			{key: "alt+e", label: "effort", help: "set reasoning effort"},
			{key: "alt+b", label: "budget", help: "set session budget", bar: true},
			{key: m.editorKeyHint(), label: "editor", help: "open the composer draft in $VISUAL / $EDITOR (fallback vi)"},
			{key: "ctrl+k", label: "palette", help: "open command palette", bar: true},
			{key: m.helpKeyHint(), label: "help", help: "this table", bar: true},
			{key: "ctrl+c", label: "quit", help: "quit gummi", bar: true},
		}
	}
	escLabel := "rail"
	if m.compactMode() {
		escLabel = "sessions"
	}
	return []binding{
		{key: m.stepSessionKeyHint(), label: "sessions", help: "jump into existing sessions", bar: true},
		{key: "alt+m", label: "model", help: "pick agent and model", bar: true},
		{key: "alt+e", label: "effort", help: "set reasoning effort"},
		{key: "alt+b", label: "budget", help: "set session budget", bar: true},
		{key: m.focusKeyHint(), label: "focus", help: "toggle session rail (focus mode)", bar: true},
		{key: m.editorKeyHint(), label: "editor", help: "open the composer draft in $VISUAL / $EDITOR (fallback vi)"},
		{key: "ctrl+k", label: "palette", help: "open command palette"},
		{key: "g w", label: "swarm", help: "open teamwork/swarm overlay"},
		{key: m.helpKeyHint(), label: "help", help: "this table", bar: true},
		{key: "esc", label: escLabel, help: "move focus to the session list", bar: true},
	}
}

func (m *Shell) workspaceBindings() []binding {
	bs := []binding{
		{key: "enter", label: "open", help: "open the selected session", bar: true},
		{key: "n", label: "new", help: "open a new session thread", bar: true},
		{key: "ctrl+k", label: "palette", help: "jump to any session or command", bar: true},
		{key: "S", label: "spend", help: "workspace spend overview", bar: true},
		{key: "g w", label: "swarm", help: "open teamwork/swarm overlay"},
		{key: "j/k ↓↑", label: "select", help: "select session"},
		{key: "pgup/pgdn", label: "ends", help: "jump to the first/last session"},
		{key: "1..9", label: "jump", help: "jump to session"},
		{key: "t", label: "open", help: "open the selected session's thread"},
		{key: "p", label: "stop", help: "stop the session's turn in flight"},
		{key: "h", label: "close", help: closeHelp},
		{key: "u", label: "budget", help: "set its budget (dollars; 0 = uncapped)"},
		{key: "a", label: "attach", help: "open a terminal agent in the workspace"},
		{key: "f", label: "earlier", help: "fold or unfold older closed sessions"},
		{key: "[", label: "focus", help: "toggle session rail"},
		{key: "D", label: "delete", help: "delete session (destroys its record)"},
		{key: "?", label: "help", bar: true},
		{key: "q", label: "quit", bar: true},
	}
	if r, ok := m.selected(); ok && r.F.Kind == domain.KindResearch {
		filtered := bs[:0:0]
		for _, b := range bs {
			switch b.key {
			case "a", "h":
				continue
			}
			filtered = append(filtered, b)
		}
		bs = filtered
	}
	return bs
}

func (m *Shell) sessionPageBindings() []binding {
	if m.find.mode != findOff {
		return m.threadFindBindings()
	}
	if m.threadInput.Focused() {
		return m.withHelpKey(m.threadInputBindings())
	}
	return []binding{
		{key: "esc", label: "sessions", help: "back to the session list", bar: true},
		{key: "J/K", label: "prev/next", help: "previous / next session", bar: true},
		{key: "pgup/pgdn", label: "scroll", help: "scroll the thread", bar: true},
		{key: "/", label: "compose", help: "focus the composer", bar: true},
		m.threadOutputsBinding(),
		m.todoBinding(),
		{key: "ctrl+f", label: "search", help: "search this conversation"},
		{key: "alt+y", label: "copy", help: "copy the last agent message"},
		{key: "alt+c", label: "select", help: "select a message or code block to copy"},
		{key: "ctrl+k", label: "palette", help: "open command palette"},
		{key: "g w", label: "swarm", help: "open teamwork/swarm overlay"},
		{key: "j/k ↓↑", label: "move", help: "move the action cursor"},
		{key: "enter", label: "run", help: "run the highlighted action"},
		{key: "p", label: "stop", help: "stop the session's turn in flight"},
		{key: "h", label: "close", help: closeHelp},
		{key: "u", label: "budget", help: "set its budget"},
		{key: "D", label: "delete", help: "delete session"},
		{key: "?", label: "help", bar: true},
	}
}

func (m *Shell) splashBindings() []binding {
	if !m.attached() {
		return []binding{
			{key: "?", label: "help", bar: true},
			{key: "q", label: "quit", bar: true},
		}
	}
	return []binding{
		{key: "n", label: "new", help: "start a new session", bar: true},
		{key: "ctrl+k", label: "palette", help: "open command palette", bar: true},
		{key: "?", label: "help", bar: true},
		{key: "q", label: "quit", bar: true},
	}
}
