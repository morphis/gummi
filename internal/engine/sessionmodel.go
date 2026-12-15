package engine

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/agentcli"
	"github.com/morphis/gummi/internal/domain"
)

// A session — a freeform session — runs on the agent and model chosen for it
// (DESIGN §19.8): by the person, by the agent that started it, or else the
// workspace default. Everything here is the engine's half of that: which
// agent a session resolves to, starting a backend the workspace did not
// launch, and switching a live session to another model with its
// conversation intact.

// SessionBackends is every backend name a session may be pointed at. It is
// the adapters startAdapter in cmd/gummi knows how to build; whether one is
// installed on this host is a separate question (agentcli.Detect) that the
// workspace asks when it offers the list.
var SessionBackends = []string{"claude", "copilot", "opencode", "antigravity", "codex", "headless"}

// ErrSessionBusy refuses a model switch while the session is mid-turn:
// the turn in flight belongs to the model that started it, and stopping
// its backend under it would lose the reply.
var ErrSessionBusy = errors.New("the session is mid-turn; stop the turn or wait for it before switching models")

// ErrSessionEffortBusy refuses an effort change while a turn is in flight.
var ErrSessionEffortBusy = errors.New("the session is mid-turn; stop the turn or wait for it before changing effort")

// sessionRole is a freeform session's agent, model and reasoning effort: the
// choices on the session when set, else the workspace default.
// A session that names no model runs on the one concreteModel pins, so the
// model shown for it is the model it runs on.
func (e *Engine) sessionRole(f domain.Session) (agentChoice, string) {
	rc := e.defaultChoice()
	if f.ChannelID != "" && e.cfg.Store != nil {
		if ch, err := e.cfg.Store.GetChannel(context.Background(), f.ChannelID); err == nil {
			if ch.DefaultBackend != "" || ch.DefaultModel != "" {
				rc = agentChoice{Model: ch.DefaultModel, Backend: ch.DefaultBackend}
			}
			if ch.DefaultEffort != "" {
				rc.Effort = ch.DefaultEffort
			}
		}
	}
	if f.SessionBackend != "" || f.SessionModel != "" {
		rc = agentChoice{Model: f.SessionModel, Backend: f.SessionBackend}
	}
	if f.SessionEffort != "" {
		rc.Effort = f.SessionEffort
	}
	rc.Model = e.concreteModel(e.backendName(rc.Backend), rc.Model)
	return rc, rc.Backend
}

// SessionEffort reports the reasoning effort a session's conversation runs
// with, resolved the way its next spawn will resolve it. Empty is the model's
// own default.
func (e *Engine) SessionEffort(f domain.Session) string {
	rc, _ := e.sessionRole(f)
	return rc.Effort
}

// SessionModel reports the backend and model a session's conversation
// runs on, resolved the way its next spawn will resolve them. An empty
// backend is the workspace's default agent, named here so the page can show
// what actually runs.
func (e *Engine) SessionModel(f domain.Session) (backend, model string) {
	rc, b := e.sessionRole(f)
	if b == "" {
		if a := e.agentFor(""); a != nil {
			b = a.Name()
		}
	}
	return b, rc.Model
}

// sessionAgent returns the agent a session runs on, starting it when the
// workspace did not: a session that asks for a backend the workspace was not
// launched with (a person picking opencode on a claude workspace) is what
// StartAgent exists for.
// Unlike agentFor it never falls back to the default for a name it does
// not know: a session that asked for opencode and silently got claude would
// be running on a model nobody chose.
func (e *Engine) sessionAgent(backend string) (agent.Agent, error) {
	if backend == "" {
		if a := e.agentFor(""); a != nil {
			return a, nil
		}
		return nil, errors.New("no agent configured")
	}
	if a, ok := e.cfg.Agents[backend]; ok {
		return a, nil
	}
	e.startedMu.Lock()
	defer e.startedMu.Unlock()
	if a, ok := e.started[backend]; ok {
		return a, nil
	}
	if e.cfg.StartAgent == nil {
		return nil, fmt.Errorf("this workspace did not start %s and cannot start one", backend)
	}
	a, err := e.cfg.StartAgent(backend)
	if err != nil {
		return nil, fmt.Errorf("starting %s: %w", backend, err)
	}
	if e.started == nil {
		e.started = map[string]agent.Agent{}
	}
	e.started[backend] = a
	return a, nil
}

// knownAgent is sessionAgent without the start: the agent for backend if
// this engine already has one, for readers (a restore, a rate lookup) that
// must not launch a process as a side effect of asking.
func (e *Engine) knownAgent(backend string) agent.Agent {
	if backend == "" {
		return e.agentFor("")
	}
	if a, ok := e.cfg.Agents[backend]; ok {
		return a
	}
	e.startedMu.Lock()
	defer e.startedMu.Unlock()
	return e.started[backend]
}

// closeStartedAgents closes the backends sessionAgent started. The ones in
// cfg.Agents belong to whoever built the engine and are closed there.
func (e *Engine) closeStartedAgents() {
	e.startedMu.Lock()
	started := e.started
	e.started = nil
	e.startedMu.Unlock()
	for _, a := range started {
		_ = a.Close()
	}
}

// CheckSessionModel refuses a backend/model pair a session could not run,
// before anything is stored: an unknown backend, a backend that needs a
// model and got none, and the model ids the claude CLI refuses at session
// start. The adapters would refuse them too, but only when the next turn
// spawned — after the person had typed a message into a session that
// could not answer it.
func CheckSessionModel(backend, model string) error {
	model = strings.TrimSpace(model)
	known := false
	for _, b := range SessionBackends {
		if b == backend {
			known = true
			break
		}
	}
	if !known {
		return fmt.Errorf("unknown agent %q (one of %s)", backend, strings.Join(SessionBackends, ", "))
	}
	switch backend {
	case "opencode":
		if model == "" {
			return errors.New("opencode needs a model spelled provider/model")
		}
		if _, _, err := agent.SplitOpencodeModel(model); err != nil {
			return fmt.Errorf("opencode needs a model spelled provider/model, not %q", model)
		}
	case "claude":
		if foreign, provider := agent.ForeignModel(model); foreign {
			return fmt.Errorf("the claude CLI only runs Anthropic models, and %s is from %s", model, provider)
		}
		if suggest, bad := agent.ClaudeModelIDHint(model); bad {
			return fmt.Errorf("the claude CLI spells %s as %s", model, suggest)
		}
	}
	return nil
}

// SwitchSessionModel moves a session's conversation to another agent and
// model. The choice is stored on the session, so it survives a restart and is
// what the next spawn resolves; a live backend is stopped, and the next
// turn respawns on the new model with the conversation replayed to it
// (freeformReplayHint) rather than resumed, since a conversation id belongs
// to the backend and model that kept it.
//
// It refuses a retired workflow row, a closed session, a pair CheckSessionModel refuses, and a session
// that is mid-turn (ErrSessionBusy).
func (e *Engine) SwitchSessionModel(ctx context.Context, id domain.SessionID, backend, model string) error {
	model = strings.TrimSpace(model)
	if err := CheckSessionModel(backend, model); err != nil {
		return err
	}
	e.freeformMu.Lock()
	defer e.freeformMu.Unlock()
	f, err := e.session(ctx, id)
	if err != nil {
		return err
	}
	if !f.IsFreeform() {
		return fmt.Errorf("%s is a %s session: its stages take their agents from its profile", f.ID, f.Kind)
	}
	if f.Stage == domain.StageDone {
		return fmt.Errorf("%s is closed", f.ID)
	}
	if f.SessionBackend == backend && f.SessionModel == model {
		return nil
	}
	ff := e.Freeform(id)
	if ff != nil && ff.Busy() {
		return ErrSessionBusy
	}
	f.SessionBackend, f.SessionModel = backend, model
	if f.SessionEffort != "" {
		if _, err := e.CheckSessionEffort(backend, model, f.SessionEffort); err != nil {
			f.SessionEffort = ""
		}
	}
	if err := e.cfg.Store.UpdateSession(ctx, &f); err != nil {
		return err
	}
	if ff == nil {
		return nil
	}
	rc, b := e.sessionRole(f)
	ff.mu.Lock()
	ff.rc, ff.backend = rc, b
	sess := ff.sess
	ff.mu.Unlock()
	if sess == nil {
		return nil
	}
	// The conversation id the old backend kept is not the new one's to
	// resume; dropping it is what makes the next spawn replay instead.
	sess.setAgentSessionID("")
	sess.appendSystem(fmt.Sprintf("Switched to %s on %s. The conversation so far goes with it.", modelLabel(model), backend))
	if sess.Live() {
		// Stopping the backend loses nothing: what it wrote stays in the
		// worktree for the next one, and settle saves the conversation.
		ff.settle()
		sess.setState(StateDone)
		sess.stop()
		ff.dropLock()
	} else {
		e.persist(sess)
	}
	return nil
}

func modelLabel(model string) string {
	if model == "" {
		return "a model of its own choosing"
	}
	return model
}

// backendSupportsEffort reports whether backend accepts SessionOpts.Effort.
func (e *Engine) backendSupportsEffort(backend string) bool {
	b := e.backendName(backend)
	if a := e.knownAgent(b); a != nil {
		return a.Capabilities().Effort
	}
	caps, ok := agent.CapabilitiesFor(b)
	return ok && caps.Effort
}

// SessionModelEfforts returns the reasoning effort levels available for
// (backend, model) from the cached model catalog, without blocking on a cold
// probe. When known is true, levels is the backend's exact advertised list for
// model (empty when the model or backend does not support configurable effort).
// When known is false, levels is agent.DefaultEffortLevels.
func (e *Engine) SessionModelEfforts(backend, model string) (levels []string, known bool) {
	b := e.backendName(backend)
	if !e.backendSupportsEffort(b) {
		return nil, true
	}
	m := e.concreteModel(b, strings.TrimSpace(model))
	e.catalogMu.Lock()
	c, ok := e.modelCatalog[b]
	var lvls []string
	var found bool
	if ok && c.efforts != nil && m != "" {
		lvls, found = c.efforts[m]
	}
	e.catalogMu.Unlock()
	if found {
		return slices.Clone(lvls), true
	}
	return slices.Clone(agent.DefaultEffortLevels), false
}

// SessionModelEffortsMap returns every model's advertised effort levels for
// backend, waiting up to ctx for a catalog probe if not yet cached.
func (e *Engine) SessionModelEffortsMap(ctx context.Context, backend string) map[string][]string {
	b := e.backendName(backend)
	if !e.backendSupportsEffort(b) {
		return nil
	}
	_, _ = e.SessionModelCatalog(ctx, b)
	e.catalogMu.Lock()
	defer e.catalogMu.Unlock()
	c, ok := e.modelCatalog[b]
	if !ok || len(c.efforts) == 0 {
		return nil
	}
	out := make(map[string][]string, len(c.efforts))
	for k, v := range c.efforts {
		out[k] = slices.Clone(v)
	}
	return out
}

// CheckSessionEffort validates rawEffort for (backend, model) and returns its
// canonical normalized form ("" for model default).
func (e *Engine) CheckSessionEffort(backend, model, rawEffort string) (string, error) {
	b := e.backendName(backend)
	supported, known := e.SessionModelEfforts(b, model)
	norm, isReset, err := agent.NormalizeEffort(rawEffort, supported...)
	if err != nil {
		return "", err
	}
	if isReset {
		return "", nil
	}
	if !e.backendSupportsEffort(b) {
		name := b
		if name == "" {
			name = "this backend"
		}
		return "", fmt.Errorf("%s does not support configurable reasoning effort", name)
	}
	if err := agent.CheckEffort(norm, supported, known); err != nil {
		return "", err
	}
	return norm, nil
}

// SwitchSessionEffort changes a freeform session's reasoning effort. The
// choice is stored on the session so it survives restarts. On a live backend
// implementing agent.EffortSetter the change takes effect immediately in-place;
// otherwise (or when SetEffort returns agent.ErrEffortNeedsRestart) the idle
// backend is stopped while keeping its ResumeID so the next turn resumes the
// same conversation with the new effort.
func (e *Engine) SwitchSessionEffort(ctx context.Context, id domain.SessionID, rawEffort string) (string, error) {
	e.freeformMu.Lock()
	defer e.freeformMu.Unlock()
	f, err := e.session(ctx, id)
	if err != nil {
		return "", err
	}
	if !f.IsFreeform() {
		return "", fmt.Errorf("%s is a %s session: only freeform sessions can set effort", f.ID, f.Kind)
	}
	if f.Stage == domain.StageDone {
		return "", fmt.Errorf("%s is closed", f.ID)
	}
	b, mod := e.SessionModel(f)
	norm, err := e.CheckSessionEffort(b, mod, rawEffort)
	if err != nil {
		return "", err
	}
	ff := e.Freeform(id)
	if ff != nil && ff.Busy() {
		return "", ErrSessionEffortBusy
	}
	prev := f.SessionEffort
	if prev == norm {
		return norm, nil
	}
	f.SessionEffort = norm
	if err := e.cfg.Store.UpdateSession(ctx, &f); err != nil {
		return "", err
	}
	if ff == nil {
		e.send(Event{Session: id, Kind: EventUpdated})
		return norm, nil
	}
	rc, back := e.sessionRole(f)
	ff.mu.Lock()
	ff.rc, ff.backend = rc, back
	sess := ff.sess
	ff.mu.Unlock()
	if sess == nil {
		e.send(Event{Session: id, Kind: EventUpdated})
		return norm, nil
	}
	if sess.Live() {
		if es, ok := sess.agent().(agent.EffortSetter); ok {
			if err := es.SetEffort(ctx, norm); err == nil {
				sess.appendSystem(effortSwitchNote(norm, mod, false))
				e.persist(sess)
				e.send(Event{Session: id, Kind: EventUpdated})
				return norm, nil
			} else if !errors.Is(err, agent.ErrEffortNeedsRestart) {
				// Roll back on live refusal.
				f.SessionEffort = prev
				_ = e.cfg.Store.UpdateSession(ctx, &f)
				rcPrev, backPrev := e.sessionRole(f)
				ff.mu.Lock()
				ff.rc, ff.backend = rcPrev, backPrev
				ff.mu.Unlock()
				return "", err
			}
		}
		// Keep agentSessionID intact so the next turn resumes the same backend
		// conversation with the new effort level.
		sess.appendSystem(effortSwitchNote(norm, mod, true))
		ff.settle()
		sess.setState(StateDone)
		sess.stop()
		ff.dropLock()
		e.send(Event{Session: id, Kind: EventUpdated})
		return norm, nil
	}
	sess.appendSystem(effortSwitchNote(norm, mod, false))
	e.persist(sess)
	e.send(Event{Session: id, Kind: EventUpdated})
	return norm, nil
}

func effortSwitchNote(effort, model string, nextTurn bool) string {
	tail := ""
	if nextTurn {
		tail = " Takes effect on the next turn."
	}
	if effort == "" {
		if model != "" {
			return fmt.Sprintf("Reset reasoning effort to %s's default.%s", model, tail)
		}
		return "Reset reasoning effort to the model default." + tail
	}
	if model != "" {
		return fmt.Sprintf("Set reasoning effort to %s for %s.%s", effort, model, tail)
	}
	return fmt.Sprintf("Set reasoning effort to %s.%s", effort, tail)
}

// SessionSuggestions is the model the workspace's sessions start on,
// under its backend. It is the picker's suggestion half, merged with the
// backend's own answer about itself (SessionModelCatalog) into what a
// session's picker offers (SessionModelChoices). There is no registry of
// every model an agent can run baked into gummi: model ids are opaque
// strings the adapters forward verbatim.
func (e *Engine) SessionSuggestions() map[string][]string {
	d := e.defaultChoice()
	b := d.Backend
	if b == "" {
		if a := e.agentFor(""); a != nil {
			b = a.Name()
		}
	}
	m := e.concreteModel(b, d.Model)
	if b == "" || m == "" {
		return map[string][]string{}
	}
	return map[string][]string{b: {m}}
}

// HasAgent reports whether this engine already holds a backend named name,
// started with the workspace or since, for a session.
func (e *Engine) HasAgent(name string) bool {
	return name != "" && e.knownAgent(name) != nil
}

// SessionCreditRate is the token→credit rate the workspace can price a
// session pair at — the agent's own answer for the model named (a BYOK
// backend's operator-configured rate, for instance), asked of an agent
// the workspace already holds. It never starts a backend to ask, and zero
// means the workspace cannot price the pair: named models on managed
// backends carry no rate here, and none is invented for them.
func (e *Engine) SessionCreditRate(backend, model string) float64 {
	a := e.knownAgent(backend)
	if a == nil {
		return 0
	}
	return a.CreditRate(model)
}

// SessionModelRule says whether backend refuses to start without a model
// id, how it spells one, and a pattern a typed id must match (an
// ECMAScript regular expression, case-insensitive, for the page; empty
// takes any id), so the picker offers no pair CheckSessionModel would
// refuse. The pattern is a courtesy, not the check: CheckSessionModel is.
func SessionModelRule(backend string) (needsModel bool, hint, pattern string) {
	switch backend {
	case "opencode":
		return true, "provider/model, e.g. anthropic/claude-sonnet-5-5", `^[^/\s]+/\S+$`
	case "claude":
		var alts []string
		for _, p := range agent.ForeignModelPrefixes() {
			alts = append(alts, regexp.QuoteMeta(p))
		}
		return false, "versions with dashes, e.g. claude-haiku-4-5", `^(?!(` + strings.Join(alts, "|") + `))(?!\S*\d\.\d)`
	}
	return false, "", ""
}

// modelCatalogTTL is how long one backend's own answer about its models
// is trusted (SessionModelCatalog): the probe is a subprocess or RPC read
// a picker may repeat, and asking an agent what it offers on every open
// of that picker would pay for the same answer over and over.
const modelCatalogTTL = 5 * time.Minute

// modelCatalogTimeout bounds one probe. A backend that takes this long
// to answer "what models do you have" is not worth waiting for: the
// picker keeps its suggestions and its typed entry.
const modelCatalogTimeout = 15 * time.Second

// catalogNow is the catalog cache's clock, a var so a test can move it.
var catalogNow = func() time.Time { return time.Now() }

// modelCatalogEntry is one cached probe result: the ids (nil when the
// probe failed or the backend cannot say), whether it said anything, and
// when it was asked.
type modelCatalogEntry struct {
	ids     []string
	efforts map[string][]string
	ok      bool
	at      time.Time
}

// SessionModelCatalog reports the model ids backend offers by itself —
// the agent's own answer, asked live: from an adapter this workspace already
// runs when it can enumerate (agent.ModelCataloger), or, for opencode,
// from its CLI, which answers without an adapter to start. It never
// starts a backend just to be asked, so a workspace that runs no copilot
// reports no copilot catalog and the picker falls back to the suggested
// ids and typed entry. ok is false when this backend cannot say, or its
// probe failed or timed out — or ctx ended before the answer came. Answers
// are cached for modelCatalogTTL, negative ones included. Past that span
// the old answer is still what a caller gets — a probe can take seconds (a
// CLI started to list what it offers), and a form should not wait on it
// every few minutes — while a refresh asks again in the background.
//
// The probe itself never runs on a caller's context: one probe per backend
// runs at a time, bounded by its own timeout, and every caller with nothing
// cached waits on it for as long as its own context allows. A caller that
// stops waiting neither kills the probe nor keeps its answer out of the
// cache, so a reader with a short deadline (the new-session form) costs the
// next reader nothing.
func (e *Engine) SessionModelCatalog(ctx context.Context, backend string) ([]string, bool) {
	if backend == "" {
		a := e.agentFor("")
		if a == nil {
			return nil, false
		}
		backend = a.Name()
	}
	e.catalogMu.Lock()
	if e.modelCatalog == nil {
		e.modelCatalog = map[string]modelCatalogEntry{}
	}
	c, cached := e.modelCatalog[backend]
	asking := e.catalogAsk[backend]
	if asking == nil && (!cached || catalogNow().Sub(c.at) >= modelCatalogTTL) {
		if base := e.catalogBaseLocked(); base.Err() == nil {
			asking = e.startCatalogAskLocked(backend)
			e.catalogWG.Add(1)
			go e.askModelCatalog(base, backend, asking)
		}
	}
	e.catalogMu.Unlock()
	if asking == nil && !cached {
		// the workspace is closing: nothing is asked any more
		return nil, false
	}
	if cached {
		return c.ids, c.ok
	}
	select {
	case <-asking:
	case <-ctx.Done():
		return nil, false
	}
	e.catalogMu.Lock()
	c = e.modelCatalog[backend]
	e.catalogMu.Unlock()
	return c.ids, c.ok
}

// catalogBaseLocked is the context every probe runs on: the engine's own,
// cancelled by Close. Callers hold catalogMu.
func (e *Engine) catalogBaseLocked() context.Context {
	if e.catalogCtx == nil {
		e.catalogCtx, e.catalogCancel = context.WithCancel(context.Background())
	}
	return e.catalogCtx
}

// stopCatalogProbes cancels every probe under way and waits for each to be
// gone, its process group with it, so none outlives the workspace.
func (e *Engine) stopCatalogProbes() {
	e.catalogMu.Lock()
	e.catalogBaseLocked()
	e.catalogCancel()
	e.catalogMu.Unlock()
	e.catalogWG.Wait()
}

// startCatalogAskLocked marks a probe of backend as running and returns
// what ends it; callers hold catalogMu.
func (e *Engine) startCatalogAskLocked(backend string) chan struct{} {
	if e.catalogAsk == nil {
		e.catalogAsk = map[string]chan struct{}{}
	}
	done := make(chan struct{})
	e.catalogAsk[backend] = done
	return done
}

// askModelCatalog probes backend, caches the answer and lets go of the
// running probe done marks. It runs off any caller's request, on the
// engine's catalog context.
func (e *Engine) askModelCatalog(ctx context.Context, backend string, done chan struct{}) {
	defer e.catalogWG.Done()
	pctx, cancel := context.WithTimeout(ctx, modelCatalogTimeout)
	defer cancel()
	ids, efforts, ok := e.probeModelCatalog(pctx, backend)

	e.catalogMu.Lock()
	e.modelCatalog[backend] = modelCatalogEntry{ids: ids, efforts: efforts, ok: ok, at: catalogNow()}
	delete(e.catalogAsk, backend)
	close(done)
	e.catalogMu.Unlock()
}

// WarmModelCatalogs asks each backend for its catalog in the background,
// so the first picker or form that needs one finds it already cached —
// or joins the ask already under way — instead of starting it then.
func (e *Engine) WarmModelCatalogs(backends ...string) {
	for _, b := range backends {
		go e.SessionModelCatalog(context.Background(), b)
	}
}

// probeModelCatalog asks backend itself, un-cached: the adapter it holds
// when the adapter can enumerate, else the probes that need no adapter
// (opencode's and claude's CLIs answer without a started backend — no
// session involved, just their own catalog).
func (e *Engine) probeModelCatalog(ctx context.Context, backend string) ([]string, map[string][]string, bool) {
	if a := e.knownAgent(backend); a != nil {
		if ec, ok := a.(agent.ModelEffortCataloger); ok {
			ids, efforts, err := ec.ModelEffortCatalog(ctx)
			if err != nil || len(ids) == 0 {
				return nil, nil, false
			}
			return ids, efforts, true
		}
		cl, ok := a.(agent.ModelCataloger)
		if !ok {
			return nil, nil, false
		}
		ids, err := cl.ModelCatalog(ctx)
		if err != nil || len(ids) == 0 {
			return nil, nil, false
		}
		var efforts map[string][]string
		if ep, ok := a.(interface{ CatalogModelEfforts() map[string][]string }); ok {
			efforts = ep.CatalogModelEfforts()
		}
		return ids, efforts, true
	}
	bin, _ := agentcli.Binary(backend)
	return agent.ProbeModelCatalog(ctx, backend, bin)
}

// SessionModelChoices is what a session's model picker offers for
// backend: the ids the backend itself provides (SessionModelCatalog)
// merged with the model the workspace's sessions start on there
// (SessionSuggestions), deduplicated and sorted. It is the one merged
// view both faces show, so the terminal and the page cannot disagree
// about what a picker offers. It does IO (the catalog probe), so it runs
// off a UI's render loop; the picker data a loop builds inline uses
// SessionSuggestions alone and takes the merged view off it.
func (e *Engine) SessionModelChoices(ctx context.Context, backend string) []string {
	catalog, _ := e.SessionModelCatalog(ctx, backend)
	// the model a session on backend is pinned to is always on offer, so
	// a picker never needs a row for "the agent's default"
	suggest := append(e.SessionSuggestions()[backend], e.concreteModel(e.backendName(backend), ""))
	seen := make(map[string]bool, len(catalog)+len(suggest))
	var out []string
	for _, src := range [2][]string{catalog, suggest} {
		for _, id := range src {
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}
