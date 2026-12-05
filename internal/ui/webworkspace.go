package ui

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/morphis/gummi/internal/coauthor"
	"github.com/morphis/gummi/internal/config"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/schedule"
	"github.com/morphis/gummi/internal/threadfold"
	"github.com/morphis/gummi/internal/webapi"
)

// Projections for the web face (DESIGN §20.1): the workspace as the TUI holds
// it, as plain values. They read the model and never do IO — they run
// inside Update, through the Bridge — so every figure is one the TUI's own
// workspace already computed or looks up in memory.

// WebBoard is the rail: every session in the workspace's order, with the header's
// counts. Viewers is left for the server, which is the one that knows who
// is connected.
func (m *Shell) WebWorkspace() webapi.Workspace {
	b := webapi.Workspace{
		Repo:    filepath.Base(m.ws.Root),
		Name:    m.name,
		Viewers: []webapi.Viewer{},
		Rows:    make([]webapi.Row, 0, len(m.rows)),
	}
	if m.today.measured && m.today.day == m.now().Format(time.DateOnly) {
		b.Today.Spent = m.today.credits
		b.Week.Spent = m.today.week
	}
	for _, r := range m.rows {
		row := m.webRow(r)
		switch row.Status {
		case webapi.StatusNeeds:
			b.Counts.Needs++
		case webapi.StatusRunning:
			b.Counts.Running++
		}
		b.Rows = append(b.Rows, row)
	}
	return b
}

// webRow projects one workspace row.
func (m *Shell) webRow(r sessionRow) webapi.Row {
	f := r.F
	row := webapi.Row{
		ID:       string(f.ID),
		Kind:     string(webKind(f)),
		Type:     f.TypeName(),
		Title:    f.Title,
		Envelope: f.Budget.Envelope,
	}
	row.MayStartSessions = r.MayStartSessions
	row.Orchestrates = r.Orchestrates
	row.Dispatched = r.Dispatched
	if r.DispatchedBy != "" {
		row.DispatchedBy = string(r.DispatchedBy)
		row.DispatchedByTitle = m.sessionTitle(r.DispatchedBy)
	}
	sp, live := m.envelopeSpend(f)
	row.Spend = sp.Credits
	if live > 0 {
		row.Spend = live
	}
	if c := m.liveSessionContext(f.ID); c.Tokens > 0 {
		row.Context = &webapi.AgentContext{Tokens: c.Tokens, Limit: c.Limit}
	}
	if o := m.freeformObjective(r); o != nil {
		row.Objective = string(o.State)
	}
	it, needs := m.inbox.get(f.ID)
	switch {
	case !f.IsFreeform():
		// a retired workflow session is shown, never run: whatever it was
		// left doing, it is retired
		row.Status = webapi.StatusRetired
	case needs:
		// needs-you outranks busy, the TUI row's own precedence: a person
		// can act on a question, not on a turn still running under it.
		row.Status = webapi.StatusNeeds
		row.Needs = webNeeds(it)
	case m.sessionBusy(r):
		row.Status = webapi.StatusRunning
		row.Running = &webapi.RowRunning{Verb: m.sessionBusyWord(r)}
	case m.freeformWatching(r):
		row.Status = webapi.StatusWatching
	case f.Stage == domain.StageDone:
		row.Status = webapi.StatusDone
	default:
		row.Status = webapi.StatusIdle
	}
	m.webRowLine(r, &row)
	return row
}

// webRowLine fills the row's live line, last activity and cadence.
func (m *Shell) webRowLine(r sessionRow, row *webapi.Row) {
	row.ActiveAt = r.LastAt
	if row.ActiveAt.IsZero() {
		row.ActiveAt = r.F.CreatedAt
	}
	if !r.ClosedAt.IsZero() {
		row.ActiveAt = r.ClosedAt
	}
	if sc := r.Schedule; sc != nil && row.Status != webapi.StatusDone {
		row.Schedule = &webapi.RowSchedule{Cadence: schedule.Words(sc.Cron)}
		if sc.Enabled {
			row.Schedule.Next = sc.NextRun
		}
	}
	switch row.Status {
	case webapi.StatusNeeds:
		if it, ok := m.inbox.get(r.F.ID); ok && !it.At.IsZero() {
			row.ActiveAt = it.At
		}
	case webapi.StatusRunning:
		row.Line = "Thinking…"
		if m.engine == nil {
			return
		}
		if ff := m.engine.Freeform(r.F.ID); ff != nil {
			snap := ff.Snapshot()
			_, streaming, tool, _ := settledTranscript(snap)
			switch {
			case tool != nil:
				row.Line = threadfold.Doing(tool.Tool, tool.Detail)
			case streaming != "":
				row.Line = "Writing a reply"
			}
			if n := len(snap.Transcript); n > 0 && !snap.Transcript[n-1].At.IsZero() {
				row.ActiveAt = snap.Transcript[n-1].At
			}
		}
	case webapi.StatusIdle, webapi.StatusPaused, webapi.StatusWatching:
		row.Line = r.LastReply
	}
}

// webKind is the session's kind with the empty default spelled out.
func webKind(f domain.Session) domain.Kind {
	if f.Kind == "" {
		return domain.KindFeature
	}
	return f.Kind
}

// webNeeds projects a needs-you item, with the word the rail heads it
// with.
func webNeeds(it attnItem) *webapi.RowNeeds {
	n := &webapi.RowNeeds{Question: it.Text}
	switch it.Kind {
	case attnFailure:
		n.Kind, n.Color, n.Word = webapi.NeedsFailure, "err", "failed"
	case attnQuestion:
		n.Kind, n.Color, n.Word = webapi.NeedsQuestion, "info", "question"
	default:
		n.Kind, n.Color, n.Word = webapi.NeedsBudget, "warn", "budget"
	}
	return n
}

// todaySpend is the workspace's spend since local midnight, with when it was
// measured and whether a measurement is out.
type todaySpend struct {
	credits float64
	// week is the last seven days' spend, today included.
	week     float64
	at       time.Time
	day      string
	measured bool
	running  bool
	// total is the workspace's all-time spend when it was measured: a row
	// load whose total moved has something new to count.
	total float64
	// due marks a measurement put off by the window, with a tick coming
	// to take it.
	due bool
	// again marks a change that arrived while a measurement was out: what
	// it reads may be older than that change, so another follows it.
	again bool
}

// todayDueMsg is the tick that takes a measurement the window put off.
type todayDueMsg struct{}

// todaySpentMsg lands a measurement of today's spend.
type todaySpentMsg struct {
	credits float64
	week    float64
	at      time.Time
	day     string
	total   float64
	err     error
}

// todayEvery bounds how often a headless workspace re-measures today's spend:
// row loads and engine events come in bursts, and the figure is a header,
// not a meter. A row load whose spend moved measures at once; anything
// else inside the window is taken once the window ends.
const todayEvery = 3 * time.Second

// measureToday is the header's spend figure, read the way the stats tab
// reads a window (fleetrun's attribution: a pass is charged to the window
// it started in) over [local midnight, now]. Only a headless workspace asks:
// the TUI has no header that shows it.
func (m *Shell) measureToday() tea.Cmd {
	if !m.headless || m.store == nil {
		return nil
	}
	if m.today.running {
		m.today.again = true
		return nil
	}
	now := m.now()
	total := 0.0
	for _, r := range m.rows {
		total += r.F.Spend.Credits
	}
	for _, c := range m.children {
		total += c.Spend.Credits
	}
	if wait := todayEvery - now.Sub(m.today.at); m.today.measured && total == m.today.total && wait > 0 && m.today.day == now.Format(time.DateOnly) {
		if m.today.due {
			return nil
		}
		m.today.due = true
		// a subscription, so a web intent never waits on the header
		return subscription(tea.Tick(wait, func(time.Time) tea.Msg { return todayDueMsg{} }))
	}
	m.today.running = true
	store, rows, children := m.store, append([]sessionRow(nil), m.rows...), m.children
	return func() tea.Msg {
		midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
		rep, err := buildWsReport(context.Background(), store, rows, children, midnight, now)
		if err != nil {
			return todaySpentMsg{err: err, at: now}
		}
		week, err := buildWsReport(context.Background(), store, rows, children, midnight.AddDate(0, 0, -6), now)
		if err != nil {
			return todaySpentMsg{err: err, at: now}
		}
		return todaySpentMsg{credits: rep.Credits, week: week.Credits, at: now, day: now.Format(time.DateOnly), total: total}
	}
}

func (m *Shell) todaySpent(msg todaySpentMsg) tea.Cmd {
	m.today.running = false
	again := m.today.again
	m.today.again = false
	if msg.err != nil {
		return nil
	}
	m.today = todaySpend{credits: msg.credits, week: msg.week, at: msg.at, day: msg.day, measured: true, total: msg.total, due: m.today.due}
	if again {
		return m.measureToday()
	}
	return nil
}

// WebSettings is GET /api/settings: what the settings dialog holds.
func (m *Shell) WebSettings() webapi.Settings {
	b, model := m.agentDefault()
	return webapi.Settings{
		Name: m.name, Repo: filepath.Base(m.ws.Root), MaxName: config.MaxNameLen,
		CoAuthors: append([]string{}, coauthor.CoAuthors()...), MaxCoAuthors: config.MaxCoAuthors,
		Agent: webapi.SessionModel{Backend: b, Model: model},
	}
}

// Settings is GET /api/settings.
func (b *Bridge) Settings(ctx context.Context) (webapi.Settings, error) {
	var out webapi.Settings
	if err := b.Do(ctx, func(m *Shell) tea.Cmd { out = m.WebSettings(); return nil }); err != nil {
		return webapi.Settings{}, err
	}
	return out, nil
}

// SetCoAuthors is PUT /api/settings/coauthors: the people named in a
// Co-authored-by trailer on every commit made in this workspace from here
// on. A list the workspace refuses is a bad request.
func (b *Bridge) SetCoAuthors(ctx context.Context, req webapi.CoAuthorsRequest) (webapi.Settings, error) {
	var refused error
	if err := b.Do(ctx, func(m *Shell) tea.Cmd {
		if err := m.setCoAuthors(req.CoAuthors); err != nil {
			refused = webErr(WebBadRequest, "%s", err.Error())
		}
		return nil
	}); err != nil {
		return webapi.Settings{}, err
	}
	if refused != nil {
		return webapi.Settings{}, refused
	}
	return b.Settings(ctx)
}

// SetAgent is PUT /api/settings/agent: the agent and model a new session
// runs on when none is picked — the same write the settings dialog makes.
func (b *Bridge) SetAgent(ctx context.Context, req webapi.AgentRequest) (webapi.Settings, error) {
	var refused error
	if err := b.Do(ctx, func(m *Shell) tea.Cmd {
		if err := m.setAgent(strings.TrimSpace(req.Backend), strings.TrimSpace(req.Model)); err != nil {
			refused = webErr(WebBadRequest, "%s", err.Error())
		}
		return nil
	}); err != nil {
		return webapi.Settings{}, err
	}
	if refused != nil {
		return webapi.Settings{}, refused
	}
	return b.Settings(ctx)
}

// SetSettings is PUT /api/settings: the same write the terminal's
// settings dialog makes. A name the workspace refuses is a bad request.
func (b *Bridge) SetSettings(ctx context.Context, req webapi.SettingsRequest) (webapi.Settings, error) {
	var refused error
	if err := b.Do(ctx, func(m *Shell) tea.Cmd {
		if err := m.setName(req.Name); err != nil {
			refused = webErr(WebBadRequest, "%s", err.Error())
		}
		return nil
	}); err != nil {
		return webapi.Settings{}, err
	}
	if refused != nil {
		return webapi.Settings{}, refused
	}
	return b.Settings(ctx)
}
