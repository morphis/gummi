package ui

import (
	"context"
	"slices"
	"time"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/fleetrun"
	"github.com/morphis/gummi/internal/sessionrun"
	"github.com/morphis/gummi/internal/state"
	"github.com/morphis/gummi/internal/webapi"
)

// wsWindows is the fleet window presets, shortest first. Zero is the
// workspace's whole history.
var wsWindows = []time.Duration{
	6 * time.Hour,
	24 * time.Hour,
	7 * 24 * time.Hour,
	30 * 24 * time.Hour,
	0,
}

// wsDefaultPreset is the default fleet window: a day.
const wsDefaultPreset = 1

// buildWsReport gathers the fold's inputs over [from, now] for workspace
// spend summaries. It reads running off the record (fleetrun.Input.Busy nil).
func buildWsReport(ctx context.Context, store *state.Store, rows []sessionRow, children map[domain.SessionID]domain.Session, from, now time.Time) (*fleetrun.Report, error) {
	return buildFleetReport(ctx, store, rows, children, fleetrun.Window{From: from, To: now}, now, nil, nil)
}

// curatorRuns is the skill curator's ledger as the fold reads it: when each
// run went and what it spent.
func curatorRuns(eng *engine.Engine) []fleetrun.CuratorRun {
	if eng == nil {
		return nil
	}
	runs, err := eng.CuratorRuns()
	if err != nil {
		return nil
	}
	out := make([]fleetrun.CuratorRun, 0, len(runs))
	for _, r := range runs {
		out = append(out, fleetrun.CuratorRun{Start: r.Start, End: r.End, Credits: r.Credits})
	}
	return out
}

// buildFleetReport builds a fleetrun.Report over any window. now is the clock
// an open session is counted to, busy is the workspace's own reading of which
// sessions are running (nil to read it off the record), and curator is the
// skill curator's ledger.
func buildFleetReport(ctx context.Context, store *state.Store, rows []sessionRow, children map[domain.SessionID]domain.Session, w fleetrun.Window, now time.Time, busy map[domain.SessionID]bool, curator []fleetrun.CuratorRun) (*fleetrun.Report, error) {
	rows, kids := withChildren(ctx, store, rows, children)
	from := w.From
	evs, err := store.WorkspaceEvents(ctx, from)
	if err != nil {
		return nil, err
	}
	active := map[domain.SessionID]bool{}
	for _, ev := range evs {
		active[ev.Session] = true
	}
	for i := range rows {
		r := &rows[i]
		if busy[r.F.ID] || (r.F.Spend.Credits > 0 && !r.F.CreatedAt.Before(from)) {
			active[r.F.ID] = true
			continue
		}
		for _, sp := range r.StageSpend {
			if !sp.UpdatedAt.Before(from) {
				active[r.F.ID] = true
				break
			}
		}
	}
	var sessions []fleetrun.Session
	for i := range rows {
		r := rows[i]
		if !active[r.F.ID] {
			continue
		}
		log, err := store.Events(ctx, r.F.ID)
		if err != nil {
			continue
		}
		spend, err := store.SessionBreakdown(ctx, r.F.ID)
		if err != nil {
			spend = nil
		}
		for _, kid := range kids[r.F.ID] {
			if bd, err := store.SessionBreakdown(ctx, kid); err == nil {
				spend = append(spend, bd...)
			}
		}
		sessions = append(sessions, fleetrun.Session{
			Session:  r.F,
			ClosedAt: r.ClosedAt,
			Run:      sessionrun.Report(sessionrun.Input{Session: r.F, Events: log, Spend: spend}),
			Events:   log,
			Spend:    spend,
		})
	}
	all := make([]fleetrun.AllTimeRow, 0, len(rows))
	for i := range rows {
		r := rows[i]
		all = append(all, fleetrun.AllTimeRow{Session: r.F, StageSpend: r.StageSpend})
	}
	rep := fleetrun.Fold(fleetrun.Input{Now: now, Window: w, Sessions: sessions, Rows: all, Busy: busy, Curator: curator})
	return &rep, nil
}

// withChildren folds every session's hidden children into the session's row.
func withChildren(ctx context.Context, store *state.Store, rows []sessionRow, children map[domain.SessionID]domain.Session) (out []sessionRow, kids map[domain.SessionID][]domain.SessionID) {
	if len(children) == 0 {
		return rows, nil
	}
	at := make(map[domain.SessionID]int, len(rows))
	for i, r := range rows {
		at[r.F.ID] = i
	}
	ids := make([]domain.SessionID, 0, len(children))
	for id := range children {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	out = append([]sessionRow(nil), rows...)
	kids = map[domain.SessionID][]domain.SessionID{}
	for _, id := range ids {
		c := children[id]
		i, ok := at[c.Child.Of]
		if !ok {
			continue
		}
		r := &out[i]
		addSpend(&r.F.Spend, c.Spend)
		if bd, err := store.StageBreakdown(ctx, id); err == nil {
			r.StageSpend = append(r.StageSpend[:len(r.StageSpend):len(r.StageSpend)], bd...)
		}
		kids[c.Child.Of] = append(kids[c.Child.Of], id)
	}
	return out, kids
}

// workspaceBusy is the workspace's own set of running sessions: every row
// whose web status is running.
func (m *Shell) workspaceBusy() map[domain.SessionID]bool {
	out := map[domain.SessionID]bool{}
	for _, r := range m.rows {
		if m.webRow(r).Status == webapi.StatusRunning {
			out[r.F.ID] = true
		}
	}
	return out
}
