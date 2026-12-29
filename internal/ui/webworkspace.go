package ui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/morphis/gummi/internal/config"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/engine"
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
	if m.transcribe.Enabled() {
		b.Transcribe = &webapi.TranscribeMeta{
			Language: m.transcribe.Language,
			Mode:     m.transcribe.EffectiveMode(),
		}
	}
	if m.today.measured && m.today.day == m.now().Format(time.DateOnly) {
		b.Today.Spent = m.today.credits
		b.Week.Spent = m.today.week
	}
	for _, r := range m.rows {
		row := m.webRow(r)
		if r.TeamChild && row.Status != webapi.StatusNeeds {
			continue
		}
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

// webRow projects one workspace row using a single zero-copy FreeformSummary
// (never cloning session transcripts).
func (m *Shell) webRow(r sessionRow) webapi.Row {
	f := r.F
	envelope := f.Budget.Envelope
	if r.DispatchedBy != "" {
		envelope = 0
	}
	row := webapi.Row{
		ID:       string(f.ID),
		Kind:     string(webKind(f)),
		Type:     f.TypeName(),
		Title:    f.Title,
		Envelope: envelope,
	}
	row.MayStartSessions = r.MayStartSessions
	row.Orchestrates = r.Orchestrates
	row.Dispatched = r.Dispatched
	if r.DispatchedBy != "" {
		row.DispatchedBy = string(r.DispatchedBy)
		row.DispatchedByTitle = m.sessionTitle(r.DispatchedBy)
	}
	sp, live := m.envelopeSpend(f)
	row.Spend = sp.CreditEquivalent()
	if live > 0 {
		row.Spend = live
	}

	// Fetch local freeform summary once instead of calling Snapshot() per field.
	var (
		hasSum bool
		sum    engine.FreeformSummary
		ff     *engine.FreeformSession
	)
	if f.IsFreeform() && m.remote == nil && m.engine != nil {
		if ff = m.engine.Freeform(f.ID); ff != nil {
			sum = ff.Summary()
			hasSum = true
		}
	}

	if hasSum {
		if sum.Context.Tokens > 0 {
			row.Context = &webapi.AgentContext{Tokens: sum.Context.Tokens, Limit: sum.Context.Limit}
		}
		if sum.Objective != nil {
			row.Objective = string(sum.Objective.State)
		}
	} else {
		if c := m.liveSessionContext(f.ID); c.Tokens > 0 {
			row.Context = &webapi.AgentContext{Tokens: c.Tokens, Limit: c.Limit}
		}
		if o := m.freeformObjective(r); o != nil {
			row.Objective = string(o.State)
		}
	}

	isBusy := m.turnSending[f.ID] != ""
	if !isBusy {
		if hasSum {
			isBusy = sum.Busy || sum.Auditing
		} else {
			isBusy = m.freeformTurnBusy(r)
		}
	}
	selfBusy := isBusy
	ta := m.teamActivity(r)
	if ta.HasTeam {
		row.Team = ta.Summary
		row.TeamKind = ta.Kind
		if !isBusy && ta.Working > 0 {
			isBusy = true
		}
	}

	it, needs := m.inbox.get(f.ID)
	switch {
	case !f.IsFreeform():
		// a retired workflow session is shown, never run: whatever it was
		// left doing, it is retired
		row.Status = webapi.StatusRetired
	case f.Stage == domain.StageDone:
		// a closed session can never be answered again, even if a stale
		// inbox item briefly lingered before the close event landed
		row.Status = webapi.StatusDone
	case needs:
		// needs-you outranks busy, the TUI row's own precedence: a person
		// can act on a question, not on a turn still running under it.
		row.Status = webapi.StatusNeeds
		row.Needs = webNeeds(it)
	case isBusy:
		row.Status = webapi.StatusRunning
		verb := "working"
		switch {
		case m.turnSending[f.ID] != "":
			verb = "asking"
		case m.remote != nil:
			verb = m.remoteRowBusyWord(f.ID)
		case hasSum && sum.Auditing && !sum.Busy:
			verb = engine.ObjectiveAuditing
		}
		row.Running = &webapi.RowRunning{Verb: verb}
	case ff != nil && ff.Watching() || (m.remote != nil && m.remoteRowWatching(f.ID)):
		row.Status = webapi.StatusWatching
	default:
		row.Status = webapi.StatusIdle
	}
	m.webRowLineWithSummary(r, &row, hasSum, sum)
	if ta.HasTeam {
		if ta.ActiveAt.After(row.ActiveAt) {
			row.ActiveAt = ta.ActiveAt
		}
		if !selfBusy && row.Status != webapi.StatusNeeds && row.Status != webapi.StatusDone {
			row.Line = ""
		}
	}
	return row
}

type teamActivityState struct {
	HasTeam  bool
	Kind     string // "team" or "swarm"
	Working  int
	Open     int
	Summary  string
	ActiveAt time.Time
}

// teamActivity rolls up the live state of a teamwork Sentinel's or swarm
// coordinator's hidden child sessions without doing IO.
func (m *Shell) teamActivity(r sessionRow) teamActivityState {
	if r.F.Stage == domain.StageDone {
		return teamActivityState{}
	}
	if len(r.TeamMembers) == 0 {
		if m.remote != nil {
			if sum, kind, ok := m.remoteRowTeam(r.F.ID); ok {
				if kind == "" {
					kind = "team"
				}
				return teamActivityState{HasTeam: true, Kind: kind, Summary: sum}
			}
		}
		return teamActivityState{}
	}
	var (
		st        teamActivityState
		busyNames []string
		openAll   int
		openWork  int
	)
	for _, tm := range r.TeamMembers {
		if !tm.Active {
			continue
		}
		if st.Kind == "" && tm.Kind != "" {
			st.Kind = tm.Kind
		}
		childRow, ok := m.rowByID(tm.Session)
		if ok && childRow.F.Stage == domain.StageDone {
			continue
		}
		openAll++
		if !tm.Orchestrator {
			openWork++
		}
		if ok && childRow.LastAt.After(st.ActiveAt) {
			st.ActiveAt = childRow.LastAt
		}
		busy := m.turnSending[tm.Session] != ""
		if m.remote == nil && m.engine != nil {
			if ff := m.engine.Freeform(tm.Session); ff != nil {
				sum := ff.Summary()
				if sum.Busy || sum.Auditing {
					busy = true
				}
				if sum.LastMsgAt.After(st.ActiveAt) {
					st.ActiveAt = sum.LastMsgAt
				}
			}
		} else if ok && m.freeformTurnBusy(childRow) {
			busy = true
		}
		if busy {
			busyNames = append(busyNames, tm.Name)
		}
	}
	if openAll == 0 {
		return teamActivityState{}
	}
	if st.Kind == "" {
		st.Kind = "team"
	}
	st.HasTeam = true
	st.Working = len(busyNames)
	st.Open = openWork
	if st.Open == 0 {
		st.Open = openAll
	}
	switch {
	case st.Working == 1:
		st.Summary = busyNames[0] + " working"
	case st.Working > 1:
		st.Summary = fmt.Sprintf("%d working", st.Working)
	case st.Open == 1:
		st.Summary = "standing by"
	default:
		st.Summary = fmt.Sprintf("%d standing by", st.Open)
	}
	return st
}

// webRowLineWithSummary fills the row's live line, last activity and cadence.
func (m *Shell) webRowLineWithSummary(r sessionRow, row *webapi.Row, hasSum bool, sum engine.FreeformSummary) {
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
		if hasSum {
			switch {
			case sum.ActiveTool != "" || sum.ActiveToolLabel != "":
				tool, detail := threadfold.Sanitize(sum.ActiveTool), threadfold.Sanitize(sum.ActiveToolDetail)
				if tool == "" {
					t, d, _ := strings.Cut(threadfold.Sanitize(sum.ActiveToolLabel), "  ")
					tool, detail = strings.TrimSpace(t), strings.TrimSpace(d)
				}
				row.Line = threadfold.Doing(tool, detail)
			case sum.Streaming:
				row.Line = "Writing a reply"
			}
			if !sum.LastMsgAt.IsZero() {
				row.ActiveAt = sum.LastMsgAt
			}
		} else if m.remote != nil {
			if wr, ok := m.remote.rows[r.F.ID]; ok && wr.Line != "" {
				row.Line = wr.Line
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

// measureToday measures today's and this week's spend off the loop (throttled
// by todayEvery), feeding both the web header and the TUI rail footer & Spend
// overlay without blocking View().
func (m *Shell) measureToday() tea.Cmd {
	if m.store == nil {
		return nil
	}
	if m.today.running {
		m.today.again = true
		return nil
	}
	now := m.now()
	total := 0.0
	for _, r := range m.rows {
		total += r.F.Spend.CreditEquivalent()
	}
	for _, c := range m.children {
		total += c.Spend.CreditEquivalent()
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
		todayCredits, weekCredits, err := buildTodayAndWeekCredits(context.Background(), store, rows, children, midnight, now)
		if err != nil {
			return todaySpentMsg{err: err, at: now}
		}
		return todaySpentMsg{credits: todayCredits, week: weekCredits, at: now, day: now.Format(time.DateOnly), total: total}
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
		Agent:      webapi.SessionModel{Backend: b, Model: model},
		Transcribe: m.transcribeSettings(),
		Swarm:      m.swarmSettings(),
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

// SetSwarm is PUT /api/settings/swarm: the default orchestrator and executor
// models for swarms and teamwork.
func (b *Bridge) SetSwarm(ctx context.Context, req webapi.SwarmModels) (webapi.Settings, error) {
	var refused error
	if err := b.Do(ctx, func(m *Shell) tea.Cmd {
		if err := m.setSwarm(req); err != nil {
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

// SetTranscribe is PUT /api/settings/transcribe: writes the voice
// transcription config to the workspace's config.yaml.
func (b *Bridge) SetTranscribe(ctx context.Context, req webapi.TranscribeRequest) (webapi.Settings, error) {
	var refused error
	if err := b.Do(ctx, func(m *Shell) tea.Cmd {
		if err := m.setTranscribe(req); err != nil {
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

// TranscribeConfig returns a copy of the active layered transcription config
// for server-side proxying (never exposed to browser clients).
func (b *Bridge) TranscribeConfig(ctx context.Context) (*config.Transcribe, error) {
	var out *config.Transcribe
	if err := b.Do(ctx, func(m *Shell) tea.Cmd {
		if m.transcribe != nil {
			cp := m.transcribe.Normalized()
			out = &cp
		}
		return nil
	}); err != nil {
		return nil, err
	}
	return out, nil
}
