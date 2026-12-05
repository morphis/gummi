package ui

import (
	"strings"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/ui/statusbar"
)

// binding is one key → action pair. Each surface declares its keys as a
// binding table next to its key handler — the single source of truth
// that both the status bar's hint row and the ? help overlay render
// from, so neither can drift from what the handler actually answers to.
type binding struct {
	key   string // as displayed: "j/k", "enter", "1..9"
	label string // short action name for the status-bar hint row
	help  string // fuller phrasing for the help overlay; label when empty
	bar   bool   // curated into the status bar (the row fits ~6 hints)
	// sticky marks a bar row that names something consequential enough
	// that dropping it silently would mislead rather than merely
	// declutter — statusbar.Render sheds every other hint before it ever
	// touches one of these (F15: a pinned decision's "enter <option>" row
	// can attach an agent and spend credits, so the width squeeze must
	// never quietly leave "choose · esc" with no sign enter does anything
	// at all). Use sparingly — a bar where everything is sticky is a bar
	// that never sheds, which is exactly what the fits-most-terminals
	// contract depends on NOT happening for the ordinary rows.
	sticky bool
}

// barHints filters a table down to the status-bar subset.
func barHints(bs []binding) []statusbar.Hint {
	var hs []statusbar.Hint
	for _, b := range bs {
		if b.bar {
			hs = append(hs, statusbar.Hint{Key: b.key, Label: b.label, Sticky: b.sticky})
		}
	}
	return hs
}

// helpRows renders a table into help-overlay rows.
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

// activeSurface names the surface that owns the main pane and returns
// its key table — the same precedence mainView paints by, including the
// workspace-tab scope (boardSurfacesLive), so the status bar's hint row and
// the ? overlay describe the surface actually on screen rather than one
// parked on a tab you left.
func (m *Shell) activeSurface() (string, []binding) {
	live := m.workspaceSurfacesLive()
	switch {
	case live && m.draft != nil:
		return "new session", m.draftBindings()
	// the inbox owns the main pane whenever it's active. It has its own
	// table now (inboxview.go), not a placeholder.
	case m.tab == TabStats:
		return "stats", m.wsStatsBindings()
	case m.tab == TabInbox:
		return "inbox", m.inboxBindings()
	case m.tab == TabWorkspace && len(m.rows) > 0 && m.sessionOpen:
		return "session", m.sessionPageBindings()
	case m.tab == TabWorkspace && len(m.rows) > 0:
		return "workspace", m.backlogBindings()
	default:
		return "workspace", m.splashBindings()
	}
}

// withHelpKey appends the alt+/ row to a surface's table.
//
// It exists for the surfaces that cannot spend ? on help — the chat's
// message box, the bug-import filter — because there a question mark is
// ordinary punctuation the user is trying to type. Those are exactly the
// surfaces whose key rules are least guessable, so leaving them with no
// route to their own table was the worst place to leave one.
// bar: true, so the row reaches the STATUS BAR and not only the table it
// describes. Without it the session page offered no route to help anywhere on
// screen: ? types into the composer, the bar never named an alternative,
// and the space menu's "Show the keys for this surface" row advertised ? —
// so alt+/ was documented in exactly one place, the last row of the table
// you needed it to open (round 3 §2.3). It goes last in the table, which
// is what makes it the first hint the bar sheds when it is tight
// (statusbar.Render drops from the second-to-last backwards): help earns a
// slot when there is room, never at the cost of what enter does.
func withHelpKey(bs []binding) []binding {
	help := binding{
		key: "alt+/", label: "help",
		help: "this table — ? types here rather than opening help",
		bar:  true,
	}
	if len(bs) == 0 {
		return []binding{help}
	}
	// SPLICED ABOVE THE LAST ROW, not appended after it — withSessionTabs'
	// convention, for withSessionTabs' reason. Every table here ends with its
	// way out, and the status bar sheds hints from the second-to-last
	// backwards precisely so that row outlives the rest. Appending help
	// made IT last and pushed esc into the first slot to be dropped: the
	// session page's bar went from "… · esc workspace" to "… · alt+/ help" with
	// no way out named at all. Second-to-last is the right place for help
	// anyway — it is the first thing a tight bar should give up.
	out := make([]binding, 0, len(bs)+1)
	out = append(out, bs[:len(bs)-1]...)
	out = append(out, help)
	return append(out, bs[len(bs)-1])
}

// helpOverlay builds the ? dialog for whichever surface is active.
//
// The workspace's own table (workspaceBindings, reached here through backlog.go's
// backlogBindings — the list level's own minor relabeling of it) used to
// render through
// helpRows as one flat, roughly-alphabetical list of ~30 keys, with
// nothing to tell a first-time reader "how do I start this session" from
// "z collapses the branch in place" (round 2 UX drive §7). boardHelpRows
// below is that same slice grouped by what the key is FOR, so the two
// or three keys that actually move a session lead the table instead of
// hiding in it alphabetically.
func (m *Shell) helpOverlay() *helpDialog {
	name, bs := m.activeSurface()
	rows := helpRows(bs)
	if name == "workspace" {
		rows = workspaceHelpRows(bs)
	}
	return &helpDialog{title: "keys · " + name, rows: rows}
}

// boardHelpKeyGroup buckets a workspace-table key by what pressing it is
// for — the grouping boardHelpRows renders as headed sections. Anything
// not named here (there should be nothing: every workspaceBindings() key is
// covered) reads as the last group rather than silently vanishing.
var workspaceHelpKeyGroup = map[string]int{
	// works the selected session: open it, read it, stop it, fund it, end it
	"enter": 0, "t": 0, "s": 0, "d": 0, "p": 0, "u": 0, "a": 0, "h": 0,
	// its branch: land it, keep it current, tidy it
	"m": 1, "r": 1, "z": 1, "c": 1, "C": 1, "o": 1,
	// a new session, or one gone
	"n": 2, "T": 2, "D": 2,
}

// boardHelpGroupCount is len(the distinct groups boardHelpKeyGroup
// assigns) plus the unnamed catch-all every other key falls into.
const workspaceHelpGroupCount = 4

// boardHelpGroupTitles names the sections in boardHelpRows' render
// order; index boardHelpGroupCount-1 (last) is the catch-all — moving
// round the workspace, its tabs and the windows it opens, help and quit.
var workspaceHelpGroupTitles = [workspaceHelpGroupCount]string{
	"this session",
	"its branch",
	"new and gone",
	"around the workspace",
}

// boardHelpRows renders bs (workspaceBindings, or backlogBindings' minor
// relabeling of it) as headed sections instead of one flat list —
// boardHelpKeyGroup decides which, each section keeping bs' own key
// order — followed by the workspace's glyph legend (boardGlyphLegend,
// workspace.go), which that file's own owner built for exactly this pass
// (its doc comment: "keymap.go ... outside this package's write scope
// for this pass, so the wiring itself is left to their owner") because
// the ? overlay explained keys only and never the marks a workspace row can
// carry (§7's other finding). helpDialog (dialogs.go) renders a flat
// [2]string list with no header styling of its own, so a section title
// is a row with an empty key column — the same shape a plain binding
// renders, just with nothing in the key gutter to draw the eye there —
// set off by a blank row rather than true weight; dialogs.go is outside
// this pass's file list, so this is what a heading can be without
// touching it.
//
// ⟲ (the corrective-round counter) and ~ (the estimated-spend prefix)
// are workspace.go's own two gaps in boardGlyphLegend — thread.go and
// spendformat.go own their meaning, not workspace.go, so it left them out
// rather than guess. Both are spelled out here anyway: the pass that
// owns those two files can fold them into boardGlyphLegend itself later
// and these two rows become redundant, but until then "? never explains
// ⟲" is exactly the gap this section exists to close.
func workspaceHelpRows(bs []binding) [][2]string {
	groups := make([][]binding, workspaceHelpGroupCount)
	for _, b := range bs {
		g, ok := workspaceHelpKeyGroup[b.key]
		if !ok {
			g = workspaceHelpGroupCount - 1
		}
		groups[g] = append(groups[g], b)
	}
	var rows [][2]string
	heading := func(title string) {
		if len(rows) > 0 {
			rows = append(rows, [2]string{"", ""})
		}
		rows = append(rows, [2]string{"", "— " + strings.ToUpper(title) + " —"})
	}
	for i, title := range workspaceHelpGroupTitles {
		if len(groups[i]) == 0 {
			continue
		}
		heading(title)
		rows = append(rows, helpRows(groups[i])...)
	}
	heading("glyphs")
	rows = append(rows, workspaceGlyphLegend()...)
	rows = append(rows,
		[2]string{"~", "estimated — not yet the metered spend"},
	)
	return rows
}

// workspaceBindings is the workspace's key table. The bar subset adapts to the
// selected session: a session another process drives reads "watch" on enter.
func (m *Shell) workspaceBindings() []binding {
	enter := binding{key: "enter", label: "open", help: "open the session's page — its thread and decisions", bar: true}
	pause := binding{key: "p", label: "stop", help: "stop the session's turn in flight"}
	peek := binding{key: "t", label: "open", help: "open its thread without starting or attaching anything"}
	bs := []binding{
		{key: "j/k ↓↑", label: "select", help: "select session"},
		{key: "space", label: "commands", help: "open the command menu — everything that belongs to no session", bar: true},
		{key: "pgup/pgdn", label: "ends", help: "jump to the first/last session"},
		{key: "1..9", label: "jump", help: "jump to session"},
		enter,
		pause,
		peek,
		{key: "h", label: "close", help: closeHelp},
		{key: "u", label: "budget", help: "set its budget (dollars; 0 = uncapped)"},
		{key: "a", label: "attach", help: "open a terminal agent in the workspace"},
		{key: "tab", label: "next tab", help: "cycle the tabs (workspace, stats, inbox, agent)"},
		{key: tabChords, label: "tab", help: "jump straight to workspace / stats / inbox / agent"},
		{key: "i", label: "inbox", help: "open the needs-you inbox"},
		{key: "W", label: "this week", help: "what the last seven days produced: endings, cost, rework"},
		{key: "L", label: "schedules", help: "schedules and heartbeats — what comes back on a clock without a person typing"},
		{key: "E", label: "skills", help: "the skill pack and its curator — pin, revert, run now"},
		{key: "n", label: "new", help: "new session — say what you want done, or paste an issue link to import one", bar: true},
		{key: "f", label: "fold archive", help: "fold or unfold the archive of sessions that settled a while ago"},
		{key: "D", label: "delete", help: "delete it (uppercase: it destroys work)"},
		{key: "?", label: "help", bar: true},
		{key: "q", label: "quit"},
	}
	if r, ok := m.selected(); ok && r.watchOnly() {
		// another gummi process is driving this session: every verb that would write to it is
		// refused (shell.go's workspaceVerb), so the bar and the ? help
		// overlay must stop offering them — the same reasoning as the
		// research-session filter below. enter still works, as the way to
		// watch the run.
		filtered := bs[:0:0]
		for _, b := range bs {
			if foreignBlockedKeys[b.key] {
				continue
			}
			if b.key == "enter" {
				b.label = "watch"
				b.help = "follow the live agent stream of " + r.watchDriver() + ", which drives this session"
			}
			filtered = append(filtered, b)
		}
		return filtered
	}
	if r, ok := m.selected(); ok && r.F.Kind == domain.KindResearch {
		// research sessions carry no branch and never get a worktree: every
		// key below refuses with a notice (shell.go), so surfacing them
		// here — in both the status bar and the ? help overlay, the
		// single slice both render from — would mislead. "a" belongs in
		// this list for the same reason as the branch verbs and was
		// missed: raw-attach needs a worktree to attach into.
		filtered := bs[:0:0]
		for _, b := range bs {
			switch b.key {
			case "a", "d", "h", "r", "m", "c", "z":
				continue
			}
			filtered = append(filtered, b)
		}
		bs = filtered
	}
	return bs
}

// splashBindings is the empty-workspace table: only creation and global
// keys apply before the first session exists (fewer still when detached).
func (m *Shell) splashBindings() []binding {
	if !m.attached() {
		return []binding{
			{key: "?", label: "help", bar: true},
			{key: "q", label: "quit", bar: true},
		}
	}
	return []binding{
		{key: "space", label: "commands", help: "open the command menu — everything that belongs to no session", bar: true},
		{key: "n", label: "new", help: "new session — say what you want done, or paste an issue link to import one", bar: true},
		{key: "?", label: "help", bar: true},
		{key: "q", label: "quit", bar: true},
	}
}
