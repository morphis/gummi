package ui

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/morphis/gummi/internal/cardrun"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/fleetrun"
	"github.com/morphis/gummi/internal/state"
	"github.com/morphis/gummi/internal/threadfold"
	"github.com/morphis/gummi/internal/webapi"
	"github.com/morphis/gummi/internal/worktree"
)

// The card's documents for the web face: its thread, spec, diff, pull
// request and run. Unlike the board projections these read the disk, the
// store, git and gh, so they cannot run inside Update. WebDocs takes what
// they need from the model inside Update — through the Bridge — and the
// reads then run on the web request's own goroutine, the way the TUI's
// own loaders run as commands off the loop. Every read and every write
// here is the function the TUI's own surface uses, so a document read in
// a browser is the document the terminal shows.

// Errors the document readers and writers report, for the server to map
// onto a status.
var (
	// ErrNoCard: the board has no such card, or none of that kind of
	// thing (an annotation) on it.
	ErrNoCard = errors.New("not found")
	// ErrMoved: what the request was made against is not there any more
	// — the line a note was on, the diff line a comment named.
	ErrMoved = errors.New("moved")
	// ErrDetached: the board has no workspace to read from.
	ErrDetached = errors.New("the board has no workspace")
)

// InvalidError is a request the readers refuse as malformed.
type InvalidError struct{ Msg string }

func (e *InvalidError) Error() string { return e.Msg }

func invalid(format string, a ...any) error { return &InvalidError{Msg: fmt.Sprintf(format, a...)} }

// WebDocs is one card's documents, as captured from the model.
type WebDocs struct {
	f     domain.Feature
	base  string
	store *state.Store
	pool  *worktree.Pool
	ws    state.Workspace
	now   func() time.Time
	live  *webapi.Live
	// locks is the board's per-card lock registry (nil in a scaffold), and
	// busy whether an agent had the card mid-turn when it was captured: the
	// two things a history rewrite asks of the model.
	locks *state.CardLocks
	busy  bool
	// eng is the board's engine, which makes a session's directory for a
	// shell; nil on a board with none.
	eng *engine.Engine
}

// WebDocs captures card id's documents for reading off the loop. It
// fails with ErrNoCard for a card the board does not have and
// ErrDetached for a board with no workspace.
func (m *Shell) WebDocs(id string) (*WebDocs, error) {
	r, ok := m.rowByID(domain.FeatureID(id))
	if !ok {
		return nil, ErrNoCard
	}
	return m.webDocsFor(r)
}

// webDocsFor captures row r's documents.
func (m *Shell) webDocsFor(r featureRow) (*WebDocs, error) {
	if !m.attached() || m.store == nil || m.wt == nil {
		return nil, ErrDetached
	}
	d := &WebDocs{
		f: r.F, base: m.baseBranch(r.F), store: m.store, pool: m.wt, ws: m.ws,
		now: m.now, locks: m.locks, busy: m.webCardBusy(r.F.ID) || m.cardBusy(r),
		eng: m.engine,
	}
	return d, nil
}

// WebThreadDocs is WebDocs for reading the thread, which also needs the
// live block and the session still writing the log's last segment.
func (m *Shell) WebThreadDocs(id string) (*WebDocs, error) {
	d, err := m.WebDocs(id)
	if err != nil {
		return nil, err
	}
	if live, ok := m.WebLive(id); ok && liveWorthSending(live) {
		d.live = &live
	}
	return d, nil
}

func liveWorthSending(l webapi.Live) bool {
	return l.Busy || l.State != "" || l.Streaming != "" || len(l.Turns) > 0 ||
		l.Consult != nil || l.Freeform != nil || l.Elsewhere != nil
}

// fresh re-reads the card: the board row is a snapshot of the last
// refresh, and a route that reports what the card is linked to or what
// it cost must not answer from one.
func (d *WebDocs) fresh(ctx context.Context) domain.Feature {
	if f, err := d.store.GetFeature(ctx, d.f.ID); err == nil {
		return f
	}
	return d.f
}

// ---------------------------------------------------------------- thread

// Thread is the card's folded log (threadfold.Items) with the items
// newer than after, and the live block. d must come from WebThreadDocs.
func (d *WebDocs) Thread(ctx context.Context, after int64) (webapi.Thread, error) {
	evs, err := d.store.Events(ctx, d.f.ID)
	if err != nil {
		return webapi.Thread{}, err
	}
	spend, err := d.store.StageBreakdown(ctx, d.f.ID)
	if err != nil {
		spend = nil
	}
	items := threadfold.Items(evs, threadfold.Options{Spend: spend})
	var last int64
	for _, it := range items {
		last = max(last, it.Seq)
	}
	converted := make([]webapi.Item, 0, len(items))
	for _, it := range items {
		converted = append(converted, webItem(it))
	}
	out := webapi.Thread{Items: []webapi.Item{}, Live: d.live, LastSeq: max(last, 0)}
	for _, it := range groupActivity(converted) {
		if it.Seq > after {
			out.Items = append(out.Items, it)
		}
	}
	return out, nil
}

// webItem maps one folded item onto the wire.
func webItem(it threadfold.Item) webapi.Item {
	out := webapi.Item{
		Key: it.Key, Seq: it.Seq, T: webapi.ItemType(it.T), Time: it.At, Stage: string(it.Stage),
		Role: it.Role, Model: it.Model, Flavor: it.Flavor, Author: it.Author, Text: it.Text, Via: it.Via,
		Exited: it.Exited, Verdict: it.Verdict, Credits: it.Credits, Outcome: it.Outcome, By: it.By,
		Supersedes: it.Supersedes,
	}
	for _, a := range it.Attachments {
		out.Attachments = append(out.Attachments, webapi.AttachmentRef{ID: a.ID, Name: a.Name, MediaType: a.MediaType, Size: a.Size})
	}
	for _, c := range it.Tools {
		out.Tools = append(out.Tools, webapi.ToolCall{
			Tool: c.Tool, Label: c.Label, Detail: c.Detail, Status: c.Status, Ms: c.MS, Output: c.Output, Parent: c.Parent,
		})
	}
	if it.Receipt != nil {
		out.Receipt = &webapi.Receipt{Kind: it.Receipt.Kind, OK: it.Receipt.OK, Text: it.Receipt.Text, By: it.Receipt.By}
		out.By = it.Receipt.By
	}
	for _, c := range it.Checks {
		out.Checks = append(out.Checks, webapi.CheckRun{
			Name: c.Name, OK: c.OK, Ms: c.MS, Output: c.Output, Status: c.Status,
		})
	}
	if it.Decision != nil {
		out.Decision = &webapi.ThreadDecision{
			ID: it.Decision.ID, Kind: webapi.DecisionKind(it.Decision.Kind), Question: it.Decision.Question,
		}
	}
	return out
}

// ------------------------------------------------------------------ spec

func (d *WebDocs) rel(path string) string {
	if r, err := filepath.Rel(d.pool.Root(), path); err == nil {
		return filepath.ToSlash(r)
	}
	return path
}

// docTitle is the document's own `# ` title, or fallback.
func docTitle(content, fallback string) string {
	for _, l := range strings.Split(content, "\n") {
		if t, ok := strings.CutPrefix(l, "# "); ok {
			return strings.TrimSpace(t)
		}
	}
	return fallback
}

// ---------------------------------------------------------------- memory

// Memory is a freeform card's project memory as it stands: the
// workspace's global memory and the card's own session memory — the
// documents its session reads at spawn (engine.memoryCard) and fills as
// it works, shown the way a workflow card's spec is. A workflow card
// answers None with Why, the way Spec answers a freeform card: its
// document is its spec, and memory belongs to no stage of it.
//
// A read, like Spec's: it reports what is on disk and says nothing about
// the session — the files are plain markdown, editable by hand. The
// card's session memory is migrated off its former file name first, so a
// card whose notes still sit in plan.md reads them under the current
// one; the migration never replaces an existing file, so it needs no
// lock.
func (d *WebDocs) Memory() (webapi.Memory, error) {
	if !d.f.IsFreeform() {
		return webapi.Memory{None: true, Why: "memory is a freeform session's; this card's documents are its stages'"}, nil
	}
	global, err := d.memoryDoc(d.ws.GlobalMemoryFile())
	if err != nil {
		return webapi.Memory{}, err
	}
	if _, err := d.ws.LegacyPlanRename(d.f.ID); err != nil {
		return webapi.Memory{}, err
	}
	mem, err := d.memoryDoc(d.ws.SessionMemoryFile(d.f.ID))
	if err != nil {
		return webapi.Memory{}, err
	}
	dead, err := d.memoryDoc(filepath.Join(d.ws.SessionMemoryDir(d.f.ID), "dead-ends.md"))
	if err != nil {
		return webapi.Memory{}, err
	}
	return webapi.Memory{
		Dir:      d.rel(d.ws.MemoryDir()),
		Global:   global,
		Memory:   mem,
		DeadEnds: dead,
	}, nil
}

// memoryDoc reads one memory file for the wire. A file nothing has
// written yet reads as empty text — the page's placeholder — not an
// error; any other read failure propagates.
func (d *WebDocs) memoryDoc(path string) (webapi.MemoryDoc, error) {
	rel := d.rel(path)
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return webapi.MemoryDoc{Path: rel}, nil
	}
	if err != nil {
		return webapi.MemoryDoc{}, err
	}
	return webapi.MemoryDoc{Path: rel, Text: strings.TrimRight(string(raw), "\n")}, nil
}

// ----------------------------------------------------------------- files

// FilesDir is the card's worktree, the one directory the page may open
// files from (webapi.Files); ok is false while it has none.
func (d *WebDocs) FilesDir(ctx context.Context) (string, bool) {
	return filesDir(ctx, d.pool, d.f)
}

// TermDir is where a shell in the card opens (the web face's Terminal
// tab): its worktree or home when it has one, else the directory an open
// session's next turn would work in, made now when create is set. Without
// create a session's directory that is not there yet reads "", nil: one
// can be made.
func (d *WebDocs) TermDir(ctx context.Context, create bool) (string, error) {
	if dir, ok := filesDir(ctx, d.pool, d.f); ok {
		return dir, nil
	}
	if !termMakeable(d.f) {
		return "", refuse(WebNotFound, d.f.Name()+" has no worktree on the machine hosting the board")
	}
	if !create {
		return "", nil
	}
	if d.eng == nil {
		return "", ErrDetached
	}
	return d.eng.WorkDir(ctx, d.f)
}

// termMakeable is whether a card with no directory on disk may have one
// made for a shell: an open session, which would make it on its next turn
// anyway.
func termMakeable(f domain.Feature) bool {
	return f.IsFreeform() && !f.IsChild() && f.Stage != domain.StageDone
}

// filesDir is a card's branch worktree when it exists, or an agent's
// home. A research card's scratch tree is left out: it is a throwaway
// checkout, not the card's.
func filesDir(ctx context.Context, pool *worktree.Pool, f domain.Feature) (string, bool) {
	if pool == nil || f.Kind == domain.KindResearch {
		return "", false
	}
	if f.Home {
		// an agent's files are its home's, once a turn has made it:
		// looking is not what creates one
		return pool.HomeIfMade(&f)
	}
	if ok, err := pool.Exists(ctx, &f); err != nil || !ok {
		return "", false
	}
	dir, err := pool.Path(&f)
	return dir, err == nil
}

// ----------------------------------------------------------------- stats

// Stats is the card's run: cardrun's report over the inputs every
// surface gathers (cardrun.Gather).
func (d *WebDocs) Stats(ctx context.Context) (webapi.CardStats, error) {
	f := d.fresh(ctx)
	in, err := cardrun.Gather(ctx, d.store, f)
	if err != nil {
		return webapi.CardStats{}, err
	}
	return WebCardStats(cardrun.Report(in)), nil
}

// WebCardStats projects a card's run onto the wire.
func WebCardStats(r cardrun.Run) webapi.CardStats {
	out := webapi.CardStats{
		ID: string(r.ID), Title: r.Title, Kind: string(r.Kind), Stage: string(r.Stage),
		Sessions: make([]webapi.StatSession, 0, len(r.Sessions)),
		Money: webapi.StatMoney{
			Credits: r.Money.Credits, Estimated: r.Money.Estimated,
			FirstPass: r.Money.FirstPass, Rework: r.Money.Rework,
			Corrected: r.Money.Corrected, Reproved: r.Money.Reproved,
			Elsewhere: r.Money.Elsewhere, ElsewhereBy: webBuckets(r.Money.ElsewhereBy),
			ByStage: webBuckets(r.Money.ByStage), ByRole: webBuckets(r.Money.ByRole), ByModel: webBuckets(r.Money.ByModel),
		},
		Clock: webapi.StatClock{
			AgentMs: r.Clock.Agent.Milliseconds(), OnYouMs: r.Clock.OnYou.Milliseconds(),
			IdleMs: r.Clock.Idle.Milliseconds(), ElapsedMs: r.Clock.Elapsed.Milliseconds(),
			ToFirstGateMs: r.Clock.ToFirstGate.Milliseconds(), ToVerifiedMs: r.Clock.ToVerified.Milliseconds(),
		},
		Hands:    webStatHands(r.Hands),
		Judgment: webStatJudgment(r.Judgment),
		Envelope: webapi.StatEnvelope{Credits: r.Envelope.Granted, Left: float64(r.Envelope.Granted) - r.Envelope.Spent},
	}
	for _, s := range r.Sessions {
		ws := webapi.StatSession{
			Stage: string(s.Stage), Role: s.Role, Flavor: s.Flavor, Model: s.Model, Started: s.Started,
			EndInferred: s.EndInferred, Turns: s.Turns, Tools: s.Tools, ToolFails: s.ToolFails,
			Credits: s.Credits, Estimated: s.Estimated, Verdict: s.Verdict,
			Tokens:      webapi.Tokens{Input: s.InputTokens, Cached: s.CachedTokens, Output: s.OutputTokens},
			ContextPeak: s.ContextPeak, ContextLimit: s.ContextLimit,
			Redo: s.Redo, RedoReason: s.RedoReason, Reconstructed: s.Reconstructed,
		}
		if s.Closed {
			ws.Ended = s.Ended
		}
		out.Sessions = append(out.Sessions, ws)
	}
	return out
}

// webStatHands projects the card's hands. Tools keeps nil as nil: the
// wire's absent array is "this backend reports no tool calls", a fact
// about the record that an empty array ("this card made none") must not
// collapse into.
func webStatHands(h cardrun.Hands) webapi.StatHands {
	out := webapi.StatHands{
		Turns: h.Turns, ToolCalls: h.ToolCalls, ToolFails: h.ToolFails,
		Skills:    make([]webapi.StatToolUse, 0, len(h.Skills)),
		Subagents: make([]webapi.StatToolUse, 0, len(h.Subagents)),
		Checks:    make([]webapi.StatCheckRun, 0, len(h.Checks)),
	}
	if h.Tools != nil {
		out.Tools = make([]webapi.StatToolUse, 0, len(h.Tools))
		for _, t := range h.Tools {
			out.Tools = append(out.Tools, webStatToolUse(t))
		}
	}
	for _, t := range h.Skills {
		out.Skills = append(out.Skills, webStatToolUse(t))
	}
	for _, t := range h.Subagents {
		out.Subagents = append(out.Subagents, webStatToolUse(t))
	}
	for _, c := range h.Checks {
		out.Checks = append(out.Checks, webapi.StatCheckRun{Name: c.Name, Runs: c.Runs, Fails: c.Fails, Excused: c.Excused})
	}
	return out
}

func webStatToolUse(t cardrun.ToolUse) webapi.StatToolUse {
	return webapi.StatToolUse{Name: t.Name, Calls: t.Calls, Fails: t.Fails, Detail: t.Detail, TotalMs: t.Total.Milliseconds()}
}

// webStatJudgment projects what the card decided. The parks pass through
// as-is: the fold already leaves out the parks a board quit made, and a
// second copy of that exclusion here is one more rule to keep in step.
func webStatJudgment(j cardrun.Judgment) webapi.StatJudgment {
	out := webapi.StatJudgment{
		Gates: webStatAnswered(j.Gates), Asks: webStatAnswered(j.Asks),
		Parks: make([]webapi.StatPark, 0, len(j.Parks)),
	}
	for _, p := range j.Parks {
		out.Parks = append(out.Parks, webapi.StatPark{Reason: p.Reason, Detail: p.Detail, At: p.At})
	}
	return out
}

func webStatAnswered(a cardrun.Answered) webapi.StatAnswered {
	return webapi.StatAnswered{Total: a.Total, ByYou: a.ByYou, ByMachine: a.ByMachine}
}

func webTokens(t fleetrun.Tokens) webapi.Tokens {
	return webapi.Tokens{Input: t.Input, Cached: t.Cached, Output: t.Output}
}

func webBuckets(bs []cardrun.Bucket) []webapi.Bucket {
	out := make([]webapi.Bucket, 0, len(bs))
	for _, b := range bs {
		out = append(out, webapi.Bucket{Name: b.Name, Credits: b.Credits})
	}
	return out
}

// ----------------------------------------------------------------- fleet

// WebFleet is the board's stats tab over any window, captured from the
// model for reading off the loop.
type WebFleet struct {
	store *state.Store
	rows  []featureRow
	// busy is the board's running set at capture (Shell.boardBusy), so
	// the page's "running now" is the header pill's count.
	busy map[domain.FeatureID]bool
	// children are the sessions' hidden child cards, folded into their
	// session's row (withChildren).
	children map[domain.FeatureID]domain.Feature
	now      func() time.Time
	// eng reads the skill curator's ledger (curatorRuns); nil on a board
	// with no engine.
	eng *engine.Engine
}

// WebFleet captures the board's rows for the fleet report.
func (m *Shell) WebFleet() (*WebFleet, error) {
	if !m.attached() || m.store == nil {
		return nil, ErrDetached
	}
	return &WebFleet{store: m.store, rows: append([]featureRow(nil), m.rows...), children: m.children, busy: m.boardBusy(), now: m.now, eng: m.engine}, nil
}

// FleetDefaultWindow is the window the fleet opens on when the page asks
// for none: the TUI stats tab's own default.
func FleetDefaultWindow() time.Duration { return wsWindows[wsDefaultPreset] }

// Report folds the fleet over [from, to) — the stats tab's own builder
// (buildFleetReport), so the page and the tab cannot disagree. A zero
// from is the workspace's whole history; a zero to is now.
func (w *WebFleet) Report(ctx context.Context, from, to time.Time) (webapi.Fleet, error) {
	now := w.now()
	if to.IsZero() || to.After(now) {
		to = now
	}
	if !from.IsZero() && !from.Before(to) {
		return webapi.Fleet{}, invalid("the window must start before it ends")
	}
	rep, err := buildFleetReport(ctx, w.store, w.rows, w.children, fleetrun.Window{From: from, To: to}, now, w.busy, curatorRuns(w.eng))
	if err != nil {
		return webapi.Fleet{}, err
	}
	return WebFleetReport(*rep), nil
}

// WebFleetReport projects the fleet fold onto the wire.
func WebFleetReport(r fleetrun.Report) webapi.Fleet {
	out := webapi.Fleet{
		From: r.Window.From, To: r.Window.To,
		Credits: r.Credits, Estimated: r.Estimated, Rework: r.Rework, Corrected: r.Corrected, Reproved: r.Reproved,
		ByStage: webBuckets(r.ByStage), ByModel: webBuckets(r.ByModel),
		AgentMs: r.Agent.Milliseconds(), OnYouMs: r.OnYou.Milliseconds(), IdleMs: r.Idle.Milliseconds(),
		ElapsedMs: r.Elapsed.Milliseconds(),
		Running:   r.Running, PeakLanes: r.PeakLanes,
		Tokens:         webTokens(r.Tokens),
		Lanes:          make([]webapi.Lane, 0, len(r.Lanes)),
		AllTimeCredits: r.AllTime.Credits, AllTimeCards: r.AllTime.Cards,
	}
	// An all-history window starts at the zero time in the fold; on the
	// wire it starts where the history does — the first activity the
	// fold measured its rate from — or, when nothing ever ran, at its
	// own end: an empty window, never the year 1.
	if out.From.IsZero() {
		out.From = r.Window.To
		if r.RateSpan > 0 {
			out.From = r.Window.To.Add(-r.RateSpan)
		}
	}
	if r.BusiestAgent > 0 {
		out.Busiest = &webapi.Busiest{From: r.Busiest, LenMs: r.BusiestLen.Milliseconds(), AgentMs: r.BusiestAgent.Milliseconds()}
	}
	for _, l := range r.Lanes {
		wl := webapi.Lane{
			ID: string(l.ID), Title: l.Title, Kind: string(l.Kind), Ending: string(l.Ending),
			Credits: l.Credits, Redo: l.Redo, Tokens: webTokens(l.Tokens), Note: l.Note,
			Running: l.Running, OpenWaitFrom: l.OpenWaitFrom,
			Blocks: make([]webapi.Span, 0, len(l.Blocks)), Gates: l.Gates, LandedAt: l.LandedAt,
		}
		for _, b := range l.Blocks {
			sp := webapi.Span{From: b.From, To: b.To, Stage: string(b.Stage)}
			if b.Open {
				sp.To = time.Time{}
			}
			wl.Blocks = append(wl.Blocks, sp)
		}
		for _, sp := range l.Waits {
			wl.Waits = append(wl.Waits, webapi.Span{From: sp.From, To: sp.To})
		}
		out.Lanes = append(out.Lanes, wl)
	}
	if cu := r.Curator; cu.AllTimeRuns > 0 {
		out.Curator = &webapi.FleetCurator{
			Credits: cu.Credits, Runs: cu.Runs, Running: cu.Running,
			AllTimeCredits: cu.AllTimeCredits, AllTimeRuns: cu.AllTimeRuns,
			Blocks: make([]webapi.Span, 0, len(cu.Blocks)),
		}
		for _, b := range cu.Blocks {
			sp := webapi.Span{From: b.From, To: b.To}
			if b.Open {
				sp.To = time.Time{}
			}
			out.Curator.Blocks = append(out.Curator.Blocks, sp)
		}
	}
	return out
}

// groupActivity folds each run of tool calls and thoughts between two other
// items into one activity item. A run keeps its first item's key, so it
// stays the same row as it grows.
func groupActivity(items []webapi.Item) []webapi.Item {
	out := make([]webapi.Item, 0, len(items))
	for _, it := range items {
		if !isActivity(it) {
			out = append(out, it)
			continue
		}
		if n := len(out); n > 0 && out[n-1].T == webapi.ItemActivity {
			a := &out[n-1]
			a.Items = append(a.Items, it)
			a.Seq = max(a.Seq, it.Seq)
			continue
		}
		out = append(out, webapi.Item{Key: "act:" + it.Key, Seq: it.Seq, T: webapi.ItemActivity, Time: it.Time, Stage: it.Stage, Items: []webapi.Item{it}})
	}
	return out
}

func isActivity(it webapi.Item) bool {
	return it.T == webapi.ItemTools || it.T == webapi.ItemMessage && it.Author == string(engine.AuthorThinking)
}
