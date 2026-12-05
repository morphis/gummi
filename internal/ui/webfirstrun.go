package ui

// The first-run setup for the web face: GET /api/firstrun and its answer.
// The page decides nothing — it shows what the Shell says is pending and
// posts the person's answer back, which internal/firstrun checks against
// what was offered.

import (
	"context"

	tea "charm.land/bubbletea/v2"

	"github.com/morphis/gummi/internal/firstrun"
	"github.com/morphis/gummi/internal/webapi"
)

// FirstRun is GET /api/firstrun.
func (b *Bridge) FirstRun(ctx context.Context) (webapi.FirstRun, error) {
	var (
		pending bool
		ops     firstRunOps
	)
	if err := b.Do(ctx, func(m *Shell) tea.Cmd { pending, ops = m.firstRun, m.firstRunOps(); return nil }); err != nil {
		return webapi.FirstRun{}, err
	}
	if !pending {
		return webFirstRun(nil), nil
	}
	w := ops.load(ctx)
	if err := b.Do(ctx, func(m *Shell) tea.Cmd { m.firstRunWiz = &w; return nil }); err != nil {
		return webapi.FirstRun{}, err
	}
	return webFirstRun(&w), nil
}

// AnswerFirstRun is POST /api/firstrun.
func (b *Bridge) AnswerFirstRun(ctx context.Context, req webapi.FirstRunRequest) (webapi.FirstRunDone, error) {
	var (
		pending bool
		ops     firstRunOps
		wiz     *firstrun.Wizard
	)
	if err := b.Do(ctx, func(m *Shell) tea.Cmd {
		pending, ops, wiz = m.firstRun, m.firstRunOps(), m.firstRunWiz
		return nil
	}); err != nil {
		return webapi.FirstRunDone{}, err
	}
	if !pending {
		return webapi.FirstRunDone{}, webErr(WebConflict, "the first-run setup is already done")
	}
	if req.Skip {
		if err := b.Do(ctx, func(m *Shell) tea.Cmd { m.firstRun = false; return nil }); err != nil {
			return webapi.FirstRunDone{}, err
		}
		return webapi.FirstRunDone{Notice: firstrun.Skipped()}, nil
	}
	if wiz == nil {
		w := ops.load(ctx)
		wiz = &w
	}
	ans := firstrun.Answer{Backend: req.Agent, Model: req.Model}
	if err := ops.save(ctx, *wiz, ans); err != nil {
		return webapi.FirstRunDone{}, webErr(WebBadRequest, "%s", sanitize(err.Error()))
	}
	if err := b.Do(ctx, func(m *Shell) tea.Cmd { m.firstRun = false; return nil }); err != nil {
		return webapi.FirstRunDone{}, err
	}
	return webapi.FirstRunDone{Notice: firstrun.Saved(ans)}, nil
}

// webFirstRun projects the wizard for the page; nil is nothing pending.
func webFirstRun(w *firstrun.Wizard) webapi.FirstRun {
	out := webapi.FirstRun{Agents: []webapi.FirstRunAgent{}}
	if w == nil {
		return out
	}
	out.Pending, out.Agent, out.AskAgent = true, w.Agent, w.AskAgent
	for _, a := range w.Agents {
		wa := webapi.FirstRunAgent{Name: a.Name, Status: string(a.Status), Hint: a.Hint, Models: a.Models, Model: a.Model}
		if wa.Models == nil {
			wa.Models = []string{}
		}
		out.Agents = append(out.Agents, wa)
	}
	return out
}
