package ui

// Schedules for the web face (DESIGN §19.9, §20). A schedule row is a
// store fact; the one thing a web write needs beyond the store is the
// board's repository check (the same one the card form runs, before
// anything is stored) and, for a forced fire, the engine — the board's,
// since this process is the board. Reads are projections off the loop;
// writes run off it and report back as the notice they would have
// toasted.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/schedule"
	"github.com/morphis/gummi/internal/state"
	"github.com/morphis/gummi/internal/webapi"
)

// Schedules is GET /api/schedules: every row, oldest first.
func (b *Bridge) Schedules(ctx context.Context) (webapi.Schedules, error) {
	return webLoad(ctx, b, func(m *Shell) (func(context.Context) (webapi.Schedules, error), error) {
		store := m.store
		if store == nil {
			return nil, webErr(WebUnavailable, "this board has no store to keep schedules in")
		}
		return func(ctx context.Context) (webapi.Schedules, error) {
			rows, err := store.ListSchedules(ctx)
			if err != nil {
				return webapi.Schedules{}, err
			}
			out := webapi.Schedules{Schedules: make([]webapi.Schedule, 0, len(rows))}
			for _, sc := range rows {
				out.Schedules = append(out.Schedules, webSchedule(sc))
			}
			return out, nil
		}, nil
	})
}

func webSchedule(sc domain.Schedule) webapi.Schedule {
	out := webapi.Schedule{
		ID: string(sc.ID), Name: sc.Name, Kind: string(sc.Kind),
		Target: string(sc.Target), Repo: sc.Repo,
		Cron: sc.Cron, Timezone: sc.Timezone, Prompt: sc.Prompt,
		Backend: sc.Backend, Model: sc.Model, Envelope: sc.Envelope,
		Enabled: sc.Enabled, RunRequested: sc.RunRequested,
		LastRun: sc.LastRun, NextRun: sc.NextRun,
		LastStatus: string(sc.LastStatus), LastDetail: sc.LastDetail,
		LastCard: string(sc.LastCard), OrphanCard: string(sc.OrphanCard),
		CreatedAt: sc.CreatedAt,
	}
	return out
}

// webScheduleFire projects one fire for the page.
func webScheduleFire(f engine.ScheduleFire) webapi.ScheduleFire {
	return webapi.ScheduleFire{
		ID: string(f.ID), Name: f.Name, Kind: string(f.Kind), Forced: f.Forced,
		Status: string(f.Outcome.Status), Detail: f.Outcome.Detail,
		Card: string(f.Outcome.Card), Orphan: string(f.Outcome.Orphan), At: f.Outcome.At,
	}
}

// scheduleFromRequest builds a definition the store will accept. The
// cadence is a preset or an expression — one of the two; a preset
// compiles here, so the stored form is always the compiled cron. A
// request that names no kind reads as a heartbeat when it names a target
// and nothing otherwise.
func scheduleFromRequest(req webapi.ScheduleRequest) (*domain.Schedule, error) {
	name := scheduleNameFor(req)
	if name == "" {
		return nil, webErr(WebBadRequest, "say what the schedule asks, or name it")
	}
	id, err := domain.NewScheduleID(name)
	if err != nil {
		return nil, webErr(WebBadRequest, "%s", err)
	}
	kind := domain.ScheduleKind(strings.TrimSpace(req.Kind))
	if kind == "" && strings.TrimSpace(req.Target) != "" {
		kind = domain.ScheduleHeartbeat
	}
	if req.Cron == "" && req.Every == "" {
		req.Every, req.Cron = schedule.SplitWhen(req.When)
	}
	cron := strings.TrimSpace(req.Cron)
	if cron == "" {
		every := strings.TrimSpace(req.Every)
		if every == "" {
			return nil, webErr(WebBadRequest, "say when: 1h, @daily or a cron line like \"0 5 * * *\"")
		}
		cron, err = schedule.Compile(every)
		if err != nil {
			return nil, webErr(WebBadRequest, "%s", err)
		}
	}
	return &domain.Schedule{
		ID: id, Name: name, Kind: kind,
		Target: webID(req.Target), Repo: strings.TrimSpace(req.Repo),
		Cron: cron, Timezone: strings.TrimSpace(req.Timezone),
		Prompt:  strings.TrimSpace(req.Prompt),
		Backend: strings.TrimSpace(req.Backend), Model: strings.TrimSpace(req.Model),
		Envelope: func() int {
			if req.Envelope != nil {
				return *req.Envelope
			}
			return 0
		}(),
	}, nil
}

// scheduleNameFor is the schedule's name: the one a person gave, else
// the first words of what it asks, else — a heartbeat with no prompt of
// its own — the session it wakes. Both faces leave the name optional, so
// the rule lives here, behind both.
func scheduleNameFor(req webapi.ScheduleRequest) string {
	if name := strings.TrimSpace(req.Name); name != "" {
		return name
	}
	words := strings.Fields(req.Prompt)
	var name string
	for _, w := range words {
		if len(name)+1+len(w) > 32 || len(strings.Fields(name)) == 5 {
			break
		}
		name = strings.TrimSpace(name + " " + w)
	}
	if name == "" && len(words) > 0 {
		name = string([]rune(words[0])[:min(len([]rune(words[0])), 32)])
	}
	if name == "" && strings.TrimSpace(req.Target) != "" {
		name = strings.ToLower(strings.TrimSpace(req.Target)) + " heartbeat"
	}
	return strings.TrimRight(name, ".,;:!?")
}

// scheduleFromForm validates a request-shaped definition against what
// this board runs, before anything is stored: the cadence compiles (the
// write boundary's own precedence — a cron named beside a preset wins),
// the store's structural rules run on the definition the write will
// receive, a mint's repository is one the board serves, and the pair a
// mint names is one its sessions could run, the session picker's
// refusal applied at the dialog rather than at the first fire. The
// structural front-run is what keeps the terminal's dialog open on a
// refusal — a brakeless mint, a targetless heartbeat — instead of
// closing it and naming the store's refusal as a notice after the fact.
// It is the shared front door of the web routes and the terminal's
// dialog; the store's own checks re-run behind it. It runs on the loop:
// requireRepo and the session check read the board's model.
func (m *Shell) scheduleFromForm(req webapi.ScheduleRequest) (*domain.Schedule, error) {
	sc, err := scheduleFromRequest(req)
	if err != nil {
		return nil, err
	}
	if sc.Kind == domain.ScheduleHeartbeat {
		// A heartbeat has no repository, envelope or pair of its own;
		// the target's session is the spender, and the store's
		// validation refuses the rest.
		sc.Repo, sc.Envelope, sc.Backend, sc.Model = "", 0, "", ""
	}
	if err := sc.Validate(); err != nil {
		return nil, webErr(WebConflict, "%s", err)
	}
	if sc.Kind == domain.ScheduleHeartbeat {
		// the fire's own refusals (fireHeartbeat), run at the door: a
		// target that is gone or closed would only turn the schedule off
		// the first time it fired
		target, ok := m.heartbeatTarget(sc.Target)
		switch {
		case !ok:
			return nil, webErr(WebConflict, "%s is not a card on this board — a heartbeat needs an open session to send to", sc.Target)
		case !target.IsFreeform():
			return nil, webErr(WebConflict, "heartbeat target %s is not a freeform card", sc.Target)
		case target.Stage == domain.StageDone:
			return nil, webErr(WebConflict, "%s is closed — a heartbeat needs an open session to send to", sc.Target)
		}
		return sc, nil
	}
	if problem := m.checkSessionPick(sc.Backend, sc.Model); problem != "" {
		return nil, webErr(WebConflict, "%s", problem)
	}
	if err := m.requireRepo(sc.Repo); err != nil {
		return nil, webErr(WebConflict, "%s", sanitize(err.Error()))
	}
	return sc, nil
}

// heartbeatTarget finds the card a heartbeat names: the board's row, or
// — for a card minted since the rows were last read — the store's.
func (m *Shell) heartbeatTarget(id domain.FeatureID) (domain.Feature, bool) {
	if row, ok := m.rowByID(id); ok {
		return row.F, true
	}
	if m.store == nil {
		return domain.Feature{}, false
	}
	f, err := m.store.GetFeature(context.Background(), id)
	return f, err == nil
}

// scheduleHandles grabs, on the loop, what a schedule write needs off it:
// the store and the board's now. The repository check and the pair check
// run inside scheduleFromForm, which every write calls on the loop.
func (m *Shell) scheduleHandles() (*state.Store, time.Time) {
	return m.store, m.now()
}

// CreateSchedule is POST /api/schedules: a definition, stored disabled.
// A mint body's repo goes through the board's repository check before
// the store write — the same check the card form runs.
func (b *Bridge) CreateSchedule(ctx context.Context, req webapi.ScheduleRequest) (webapi.Schedule, error) {
	var (
		sc    *domain.Schedule
		store *state.Store
		now   time.Time
		werr  error
	)
	if err := b.Do(ctx, func(m *Shell) tea.Cmd {
		store, now = m.scheduleHandles()
		sc, werr = m.scheduleFromForm(req)
		return nil
	}); err != nil {
		return webapi.Schedule{}, err
	}
	if werr != nil {
		return webapi.Schedule{}, werr
	}
	if store == nil {
		return webapi.Schedule{}, webErr(WebUnavailable, "this board has no store to keep schedules in")
	}
	if _, err := store.Schedule(ctx, sc.ID); err == nil {
		// the store's own refusal names the CLI's rm; the page has a
		// Delete button and a name field instead
		return webapi.Schedule{}, webErr(WebConflict, "a schedule named %q already exists — delete it first, or choose another name", sc.Name)
	}
	sc.CreatedAt = now
	if err := store.CreateSchedule(ctx, sc); err != nil {
		return webapi.Schedule{}, webScheduleErr(err)
	}
	if _, err := b.Await(ctx, func(m *Shell) (tea.Cmd, error) {
		return m.scheduleNotice(fmt.Sprintf("schedule %s added — off until you enable it", sc.ID)), nil
	}); err != nil {
		return webapi.Schedule{}, err
	}
	return webSchedule(*sc), nil
}

// UpdateSchedule is PATCH /api/schedules/{id}: a definition edit. The
// store forces the row off — a cadence the person has not re-approved is
// a cadence that must not fire — so the answer says to re-enable it.
func (b *Bridge) UpdateSchedule(ctx context.Context, id string, req webapi.ScheduleRequest) (webapi.Schedule, error) {
	var (
		sc    *domain.Schedule
		store *state.Store
		werr  error
	)
	if err := b.Do(ctx, func(m *Shell) tea.Cmd {
		store, _ = m.scheduleHandles()
		sc, werr = m.scheduleFromForm(req)
		return nil
	}); err != nil {
		return webapi.Schedule{}, err
	}
	if werr != nil {
		return webapi.Schedule{}, werr
	}
	if store == nil {
		return webapi.Schedule{}, webErr(WebUnavailable, "this board has no store to keep schedules in")
	}
	current, err := store.Schedule(ctx, domain.ScheduleID(id))
	if err != nil {
		return webapi.Schedule{}, webScheduleErr(err)
	}
	if current.Kind == domain.ScheduleRun {
		return webapi.Schedule{}, webErr(WebConflict, "a run schedule is the agent's proposal and is not edited: a changed recipe is a new proposal")
	}
	// The identity is not what an edit changes: the row's id and kind
	// stay, and a heartbeat keeps its target unless the request names
	// another freeform card.
	sc.ID = current.ID
	sc.Kind = current.Kind
	sc.CreatedAt = current.CreatedAt
	if sc.Kind == domain.ScheduleHeartbeat {
		sc.Repo, sc.Envelope, sc.Backend, sc.Model = "", 0, "", ""
		if sc.Target == "" {
			sc.Target = current.Target
		}
	} else {
		sc.Target = ""
	}
	if err := store.UpdateScheduleDefinition(ctx, sc); err != nil {
		return webapi.Schedule{}, webScheduleErr(err)
	}
	_, err = b.Await(ctx, func(m *Shell) (tea.Cmd, error) {
		return m.scheduleNotice(fmt.Sprintf("schedule %s edited — off until you enable it again", sc.ID)), nil
	})
	if err != nil {
		return webapi.Schedule{}, err
	}
	return webSchedule(*sc), nil
}

// EnableSchedule is POST /api/schedules/{id}/enable: on goes with the
// first fire the cadence computes from now.
func (b *Bridge) EnableSchedule(ctx context.Context, id string) (webapi.Schedule, error) {
	var store *state.Store
	var now time.Time
	if err := b.Do(ctx, func(m *Shell) tea.Cmd {
		store, now = m.scheduleHandles()
		return nil
	}); err != nil {
		return webapi.Schedule{}, err
	}
	if store == nil {
		return webapi.Schedule{}, webErr(WebUnavailable, "this board has no store to keep schedules in")
	}
	sc, err := store.Schedule(ctx, domain.ScheduleID(id))
	if err != nil {
		return webapi.Schedule{}, webScheduleErr(err)
	}
	next, err := schedule.NextRun(sc.Cron, sc.Timezone, now)
	if err != nil {
		return webapi.Schedule{}, webScheduleErr(err)
	}
	if err := store.SetScheduleEnabled(ctx, sc.ID, true, next); err != nil {
		return webapi.Schedule{}, webScheduleErr(err)
	}
	sc, _ = store.Schedule(ctx, sc.ID)
	_, err = b.Await(ctx, func(m *Shell) (tea.Cmd, error) {
		return m.scheduleNotice(fmt.Sprintf("schedule %s enabled — first fire %s", sc.ID, next.Format(time.DateTime))), nil
	})
	if err != nil {
		return webapi.Schedule{}, err
	}
	return webSchedule(sc), nil
}

// DisableSchedule is POST /api/schedules/{id}/disable.
func (b *Bridge) DisableSchedule(ctx context.Context, id string) (webapi.Schedule, error) {
	var store *state.Store
	if err := b.Do(ctx, func(m *Shell) tea.Cmd {
		store, _ = m.scheduleHandles()
		return nil
	}); err != nil {
		return webapi.Schedule{}, err
	}
	if store == nil {
		return webapi.Schedule{}, webErr(WebUnavailable, "this board has no store to keep schedules in")
	}
	sc, err := store.Schedule(ctx, domain.ScheduleID(id))
	if err != nil {
		return webapi.Schedule{}, webScheduleErr(err)
	}
	if err := store.SetScheduleEnabled(ctx, sc.ID, false, time.Time{}); err != nil {
		return webapi.Schedule{}, webScheduleErr(err)
	}
	sc, _ = store.Schedule(ctx, sc.ID)
	_, err = b.Await(ctx, func(m *Shell) (tea.Cmd, error) {
		return m.scheduleNotice(fmt.Sprintf("schedule %s disabled", sc.ID)), nil
	})
	if err != nil {
		return webapi.Schedule{}, err
	}
	return webSchedule(sc), nil
}

// RunScheduleNow is POST /api/schedules/{id}/run: the forced fire, the
// board's engine running it — the same path the TUI's run-now key takes.
// The fire's outcome is the answer, and the board toasts it like any
// other fire (a busy skip says nothing: it is recorded, not announced).
func (b *Bridge) RunScheduleNow(ctx context.Context, id string) (webapi.ScheduleFire, error) {
	return webLoad(ctx, b, func(m *Shell) (func(context.Context) (webapi.ScheduleFire, error), error) {
		eng := m.engine
		if eng == nil {
			return nil, webErr(WebUnavailable, "this board has no agent to fire")
		}
		return func(ctx context.Context) (webapi.ScheduleFire, error) {
			fire, err := eng.RunSchedule(ctx, domain.ScheduleID(id), time.Now())
			if err != nil {
				return webapi.ScheduleFire{}, webScheduleErr(err)
			}
			out := webScheduleFire(fire)
			if out.Status != string(domain.ScheduleSkippedBusy) {
				b.deliver(noticeMsg{
					text:   sanitize(scheduleFireNotice(fire)),
					isErr:  fire.Outcome.Status == domain.ScheduleFailed,
					reload: true,
				})
			}
			return out, nil
		}, nil
	})
}

// DeleteSchedule is DELETE /api/schedules/{id}: the row goes; the cards
// it minted stay on the board like any freeform card.
func (b *Bridge) DeleteSchedule(ctx context.Context, id string) (WebOutcome, error) {
	var store *state.Store
	if err := b.Do(ctx, func(m *Shell) tea.Cmd { store = m.store; return nil }); err != nil {
		return WebOutcome{}, err
	}
	if store == nil {
		return WebOutcome{}, webErr(WebUnavailable, "this board has no store to keep schedules in")
	}
	if err := store.DeleteSchedule(ctx, domain.ScheduleID(id)); err != nil {
		return WebOutcome{}, webScheduleErr(err)
	}
	out, err := b.Await(ctx, func(m *Shell) (tea.Cmd, error) {
		return m.scheduleNotice(fmt.Sprintf("schedule %s deleted", id)), nil
	})
	out.ID = id
	return out, err
}

// scheduleNotice is a schedule verb's toast: a notice on the loop and a
// reload, since a row changed. A schedule verb's refusals answer the
// request directly; what reaches here as a notice is a success.
func (m *Shell) scheduleNotice(text string) tea.Cmd {
	return func() tea.Msg { return noticeMsg{text: sanitize(text), reload: true} }
}

// webScheduleErr classes a schedule refusal: a missing row is not found,
// anything else is the board or the store saying no.
func webScheduleErr(err error) error {
	if err == nil {
		return nil
	}
	if _, ok := IsWebError(err); ok {
		return err
	}
	if errors.Is(err, state.ErrNotFound) {
		return webErr(WebNotFound, "%s", sanitize(err.Error()))
	}
	return webErr(WebConflict, "%s", sanitize(err.Error()))
}

// scheduleBrakeWords is the envelope field's guidance when the workspace
// cannot price the pair a mint names: what the brake is for, in words.
const scheduleBrakeWords = "the budget caps what each session it starts may spend; one stops when it is spent"

// scheduleEnvelopeHint is the envelope field's guidance for the pair the
// form picked: where the workspace can price the pair (a BYOK backend's
// operator-configured rate), it estimates what a credit buys on it;
// anywhere else it says what the brake is for. No per-model pricing is
// invented: named models on managed backends are not priced here.
func scheduleEnvelopeHint(eng *engine.Engine, backend, model string) string {
	rate := 0.0
	if eng != nil && backend != "" {
		rate = eng.SessionCreditRate(backend, model)
	}
	if rate <= 0 {
		return scheduleBrakeWords
	}
	tokens := 1000 / rate
	buys := fmt.Sprintf("%.0f", tokens)
	if tokens >= 1000 {
		buys = fmt.Sprintf("%.1fk", tokens/1000)
	}
	return fmt.Sprintf("1¢ ≈ %s tokens on this model at %g¢ per 1k — %s", buys, rate, scheduleBrakeWords)
}

// schedulePreview answers a preview request: the cadence inputs read the
// way the write boundary reads them, plus the envelope hint for the pair
// the form picked. It runs on the loop — pure over the schedule package
// beside the board's now and the engine's rate read, none of which may
// race a render — and costs no IO.
func (m *Shell) schedulePreview(req webapi.SchedulePreviewRequest) webapi.SchedulePreview {
	if req.Cron == "" && req.Every == "" {
		req.Every, req.Cron = schedule.SplitWhen(req.When)
	}
	res := schedule.Preview(req.Every, req.Cron, req.Timezone, m.now())
	out := webapi.SchedulePreview{Cron: res.Cron, Fires: []time.Time{}}
	if res.Err != nil {
		out.Error = res.Err.Error()
	}
	out.Fires = append(out.Fires, res.Next...)
	out.EnvelopeHint = scheduleEnvelopeHint(m.engine, req.Backend, req.Model)
	return out
}

// SchedulePreview is POST /api/schedules/preview: what the cadence
// inputs would store and when they would next fire, answered before
// anything is stored. A refused cadence answers 200 with the refusal in
// words, so a form shows it where the person is typing.
func (b *Bridge) SchedulePreview(ctx context.Context, req webapi.SchedulePreviewRequest) (webapi.SchedulePreview, error) {
	var out webapi.SchedulePreview
	if err := b.Do(ctx, func(m *Shell) tea.Cmd { out = m.schedulePreview(req); return nil }); err != nil {
		return webapi.SchedulePreview{}, err
	}
	return out, nil
}

// ScheduleCatalog is GET /api/schedules/catalog: the session picker's
// catalog, for the schedule forms' backend and model pickers — the same
// rows a freeform card's picker offers, with the pair a mint names
// checked against the same refusals at save.
func (b *Bridge) ScheduleCatalog(ctx context.Context) (webapi.SessionModels, error) {
	var out webapi.SessionModels
	if err := b.Do(ctx, func(m *Shell) tea.Cmd { out = m.webSessionModels(); return nil }); err != nil {
		return webapi.SessionModels{}, err
	}
	mergeSessionCatalog(ctx, b.shell.engine, &out)
	return out, nil
}
