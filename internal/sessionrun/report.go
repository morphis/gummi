package sessionrun

import (
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/state"
)

// Input is everything Report needs, gathered by whoever has a store.
// Passing it rather than a handle is what keeps this package pure: the
// TUI reads these lazily off a workspace row, `status` reads them from a
// cold database, and both get the same answer.
type Input struct {
	Session domain.Session
	// Events is the session's whole log, oldest first. Report folds tool
	// results onto their calls itself, so a caller may pass the log
	// exactly as the store returned it.
	Events []state.SessionEvent
	// Spend is the session-grained rollup (state.Store.SessionBreakdown).
	// It, not the stage_exit payloads, is what a session's cost is read
	// from: it is written per usage sample, so it is complete even for a
	// pass that was interrupted, exhausted, or is still running.
	Spend    []state.StageSpend
	Baseline []state.CheckResult
}

// humanActors are the ways a person answers a checkpoint themselves:
// "user" is the TUI, "caller" is the headless driver's attended mode.
//
// It is written this way round on purpose, and the reasoning is
// receipt.go's: the machine actors are open-ended — "auto" is the
// unattended loop, "review" is the automatic review→fix chain,
// "autopilot" is the switch, and any future loop names itself — so
// enumerating those is how a reader silently starts miscounting the day
// one is added. The set of ways a human can reach a gate is bounded, and
// that is the smaller, more stable thing to name.
var humanActors = map[string]bool{
	"user":   true,
	"caller": true,
}

// Report derives everything one session's record can say about how it ran.
//
// It is a pure function: no store, no context, no clock. Every duration
// comes from the timestamps in the log, so a session is reported the same
// way a second after it finishes and a month later.
func Report(in Input) Run {
	evs := state.FoldToolResults(in.Events)
	run := Run{
		ID:    in.Session.ID,
		Title: in.Session.Title,
		Kind:  in.Session.Kind,
		Envelope: Envelope{
			Granted: in.Session.Budget.Envelope,
			Spent:   in.Session.Spend.CreditEquivalent(),
		},
	}
	var claimed []bool
	run.Passes, claimed = sessions(evs, in.Spend)
	run.Money = money(run.Passes, in.Spend, claimed, in.Session)
	run.Clock = clock(run.Passes, evs)
	run.Hands = hands(evs, in.Baseline)
	run.Judgment = judgment(evs)
	return run
}

// enterPayload is a stage_enter event's payload: who ran this pass.
type enterPayload struct {
	Role   string `json:"role"`
	Model  string `json:"model"`
	Flavor string `json:"flavor"`
}

// exitPayload is a stage_exit event's payload.
//
// CtxPeak/CtxLimit are the one fact nothing else kept: how close the pass
// came to its context window, stamped here because the session row
// holding the live figure is deleted the moment the stage ends.
//
// Credits is read only as a fallback for history. A session's cost
// properly comes from the session-keyed rollup, which is written per
// usage sample and is therefore complete where this payload is not — a
// pass that was interrupted or is still running leaves no stage_exit at
// all. But a session that ran before the rollup carried session keys has
// this payload and nothing else at that grain, and reconstructing its
// passes from it is strictly better than reporting them as free.
type exitPayload struct {
	Verdict  string  `json:"verdict"`
	Credits  float64 `json:"credits"`
	CtxPeak  int64   `json:"ctx_peak"`
	CtxLimit int64   `json:"ctx_limit"`
}

// sessions walks the log's stage boundaries into one entry per pass.
//
// Not every pass closes. A session that was interrupted, or that ended
// without reaching the state the mirror writes a stage_exit from, leaves
// an enter with no exit — the same incompleteness that makes the
// stage_exit payload an unreliable place to read a pass's cost from.
// Such a pass is not dropped: two different things leave that shape, and
// only one of them is a gap.
//
//   - A pass superseded by a later stage_enter is over, whatever the log
//     failed to say: a session holds its own exclusive lock for as long as
//     anything drives it, so two stage sessions never run on one session at
//     once. It is closed at the moment the next one began, and marked
//     EndInferred so nothing reads that boundary as recorded.
//   - The last pass, with nothing after it, is genuinely still open —
//     which on a live session is the pass someone is asking about, and the
//     one it would be worst to drop.
func sessions(evs []state.SessionEvent, spend []state.StageSpend) ([]Pass, []bool) {
	var out []Pass
	open := -1
	for _, ev := range evs {
		switch ev.Kind {
		case state.EventStageEnter:
			if open >= 0 {
				out[open].Ended = ev.At
				out[open].Closed = true
				out[open].EndInferred = true
			}
			var p enterPayload
			_ = json.Unmarshal([]byte(ev.Payload), &p)
			open = len(out)
			out = append(out, Pass{
				Stage: ev.Stage, Role: p.Role, Flavor: p.Flavor, Model: p.Model,
				Started: ev.At,
			})
		case state.EventStageExit:
			if open < 0 {
				continue
			}
			var p exitPayload
			_ = json.Unmarshal([]byte(ev.Payload), &p)
			out[open].Ended = ev.At
			out[open].Closed = true
			out[open].Verdict = p.Verdict
			out[open].ContextPeak = p.CtxPeak
			out[open].ContextLimit = p.CtxLimit
			out[open].exitCredits = p.Credits
			open = -1
		case state.EventMessage:
			if open >= 0 {
				out[open].Turns++
			}
		case state.EventTool:
			if open < 0 {
				continue
			}
			out[open].Tools++
			if ev.Status == state.StatusFail {
				out[open].ToolFails++
			}
		}
	}
	return out, attachSpend(out, spend)
}

// attachSpend files each rollup row on the pass that spent it, and
// returns which rows it filed — the rest are the session's spend outside
// any pass (money's Charges).
//
// The rollup's session key is the generation the mirror stamped on that
// pass's events — the pass's own start, in Unix nanoseconds, which is
// also the moment its stage_enter records (engine's Session.generation).
// So a pass claims the rows filed under its own start first, exactly.
// Only then are any keys still unclaimed matched to the passes still
// without one, by their order within a (stage, role): the order both
// were written in, which is how a record whose times do not line up
// with its keys is still read. The order is never tried first, because
// it is wrong the moment a pass spent nothing: a pass cut off before its
// first sample leaves no row, and matching by order handed its
// successor's row to it and left the successor to be reconstructed
// from its own stage_exit — the same credits counted twice.
//
// Rows with no session key at all (written before the key existed, or
// by something that is not a stage session — a one-shot, a goal's lead)
// belong to no pass, and neither does a row filed under a pass's key by
// another role (a backend's helper call): each is left for the session's
// totals to pick up rather than guessed onto one.
func attachSpend(sess []Pass, spend []state.StageSpend) []bool {
	claimed := make([]bool, len(spend))
	if len(sess) == 0 {
		return claimed
	}
	byKey := map[string][]int{}
	for i, r := range spend {
		if r.Pass != "" {
			byKey[r.Pass] = append(byKey[r.Pass], i)
		}
	}
	taken := map[string]bool{}
	file := func(p *Pass, key string) {
		taken[key] = true
		p.Key = key
		for _, i := range byKey[key] {
			r := spend[i]
			if r.Role != p.Role || r.Stage != p.Stage {
				continue
			}
			claimed[i] = true
			p.Credits += r.Credits
			p.Estimated += r.EstimatedCredits
			p.InputTokens += r.InputTokens
			p.CachedTokens += r.CachedTokens
			p.OutputTokens += r.OutputTokens
			if p.Model == "" {
				p.Model = r.Model
			}
		}
	}
	exact := make([]bool, len(sess))
	for i := range sess {
		if sess[i].Started.IsZero() {
			continue
		}
		key := strconv.FormatInt(sess[i].Started.UnixNano(), 10)
		if len(byKey[key]) > 0 {
			file(&sess[i], key)
			exact[i] = true
		}
	}

	// The fallback: every distinct key no pass claimed by its start, per
	// (stage, role), in the order the rollup first wrote them.
	type slot struct{ stage, role string }
	keys := map[slot][]string{}
	seen := map[string]bool{}
	ordered := make([]int, 0, len(spend))
	for i := range spend {
		ordered = append(ordered, i)
	}
	sort.SliceStable(ordered, func(a, b int) bool {
		return spend[ordered[a]].UpdatedAt.Before(spend[ordered[b]].UpdatedAt)
	})
	for _, i := range ordered {
		r := spend[i]
		if r.Pass == "" || taken[r.Pass] {
			continue
		}
		s := slot{string(r.Stage), r.Role}
		id := s.stage + "\x00" + s.role + "\x00" + r.Pass
		if !seen[id] {
			seen[id] = true
			keys[s] = append(keys[s], r.Pass)
		}
	}
	used := map[slot]int{}
	for i := range sess {
		if exact[i] {
			continue
		}
		s := slot{string(sess[i].Stage), sess[i].Role}
		n := used[s]
		if n >= len(keys[s]) {
			// No keyed row for this pass. On a session recorded before the
			// rollup carried session keys that is every pass, and the
			// stage_exit payload is the only per-pass figure that exists —
			// so it is used, and the pass says so (Reconstructed) rather
			// than presenting a reconstruction as a measurement.
			if sess[i].exitCredits > 0 {
				sess[i].Credits = sess[i].exitCredits
				sess[i].Reconstructed = true
			}
			continue
		}
		used[s] = n + 1
		file(&sess[i], keys[s][n])
	}
	return claimed
}

// money splits the session's realized spend by where it went.
//
// The total is the session's own counter — the figure the workspace prints
// on the session and the envelope is drawn against — and every split sums
// back to it. The passes take what they spent; whatever of the counter
// no pass accounts for is itemized as Charges (see Charge) and totalled
// as Elsewhere, so the passes' credits plus Elsewhere is Credits on every
// session whose two meters agree.
func money(sess []Pass, spend []state.StageSpend, claimed []bool, f domain.Session) Money {
	m := Money{
		Credits:   f.Spend.CreditEquivalent(),
		Estimated: f.Spend.EstimatedCredits,
	}
	byModel := map[string]float64{}
	var rowsTotal float64
	for _, r := range spend {
		byModel[r.Model] += r.Credits
		rowsTotal += r.Credits
		m.InputTokens += r.InputTokens
		m.CachedTokens += r.CachedTokens
		m.OutputTokens += r.OutputTokens
	}
	// What a reconstructed pass took off its stage_exit is already in an
	// unkeyed row of the same (stage, role): that is the row the rollup
	// wrote for it before it carried keys. It is netted out of that row
	// rather than counted again beside the pass.
	type slot struct{ stage, role string }
	recon := map[slot]float64{}
	for _, s := range sess {
		if s.Reconstructed {
			recon[slot{string(s.Stage), s.Role}] += s.Credits
		}
	}
	for i, r := range spend {
		if claimed[i] {
			continue
		}
		c := chargeOf(r)
		netted := false
		if k := (slot{string(r.Stage), r.Role}); r.Pass == "" && recon[k] > 0 {
			net := min(recon[k], c.Credits)
			recon[k] -= net
			c.Credits -= net
			c.Estimated = min(c.Estimated, c.Credits)
			netted = true
		}
		if c.Credits <= crumb && (netted || c.tokens() == 0) {
			continue
		}
		m.Charges = append(m.Charges, c)
	}
	for _, c := range Unrecorded(f, rowsTotal) {
		m.Charges = append(m.Charges, c)
		byModel[unknownModel] += c.Credits
	}
	for _, c := range m.Charges {
		m.Elsewhere += c.Credits
	}
	m.ByModel = buckets(byModel)
	return m
}

// crumb is the smallest share of a credit a split reports. The counter
// and the rollup are summed in floating point from the same samples, and
// a difference below this is their rounding, not spend nobody recorded.
const crumb = 0.005

// unknownModel is the rollup's own name for a sample that named no model
// (state.Store.RecordStageSpend), used for spend that has no row at all.
const unknownModel = "unknown"

// chargeOf is a rollup row as a Charge, stamped with its last sample.
func chargeOf(r state.StageSpend) Charge {
	return Charge{
		Stage: r.Stage, Role: r.Role, Model: r.Model, At: r.UpdatedAt,
		Credits: r.Credits, Estimated: r.EstimatedCredits,
		InputTokens: r.InputTokens, CachedTokens: r.CachedTokens, OutputTokens: r.OutputTokens,
	}
}

// Unrecorded is the part of a session's counter that no rollup row records:
// the counter less rowsTotal, the sum of the session's stage_spend rows.
// The two are written beside each other for every stage session, lead
// turn and one-shot, so on most sessions this is nothing. What it is when
// it is not: a decomposition pass at ingest, which books the counter
// alone (state.Store.AddDecomposeSpend), and spend older than the
// rollup. Both are charged to the session's creation — the moment a
// decomposition runs, and the only one the record holds for the other.
//
// It is exported because the all-time ledger folds the same counters
// and rows at workspace scale, and a second derivation of what is
// missing from the rows is how the two scales would start to disagree.
func Unrecorded(f domain.Session, rowsTotal float64) []Charge {
	rest := f.Spend.CreditEquivalent() - rowsTotal
	if rest <= crumb {
		return nil
	}
	var out []Charge
	if d := min(rest, f.Spend.DecomposeCredits); d > crumb {
		out = append(out, Charge{Role: "decompose", Model: unknownModel, At: f.CreatedAt, Credits: d})
		rest -= d
	}
	if rest > crumb {
		out = append(out, Charge{Role: "unrecorded", Model: unknownModel, At: f.CreatedAt, Credits: rest})
	}
	return out
}

// buckets turns a name→credits map into the largest-first slice every
// display wants, ties broken by name so the order never wobbles.
func buckets(m map[string]float64) []Bucket {
	if len(m) == 0 {
		return nil
	}
	out := make([]Bucket, 0, len(m))
	for k, v := range m {
		out = append(out, Bucket{Name: k, Credits: v})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Credits != out[j].Credits {
			return out[i].Credits > out[j].Credits
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// clock measures the session's two times — the one an agent was working and
// the one the session merely existed — and the distance between them.
func clock(sess []Pass, evs []state.SessionEvent) Clock {
	var c Clock
	var first, last time.Time
	asks := AskSpans(evs)
	for _, s := range sess {
		if s.Started.IsZero() {
			continue
		}
		if first.IsZero() || s.Started.Before(first) {
			first = s.Started
		}
		if s.Closed {
			// a pass blocked on its own question was not working
			// through it: that stretch is the reader's (AskSpans)
			c.Agent += WorkingTime(s.Started, s.Ended, asks)
			if s.Ended.After(last) {
				last = s.Ended
			}
		}
	}
	if !first.IsZero() && last.After(first) {
		c.Elapsed = last.Sub(first)
	}
	// Waiting is what is left over, and it is floored at zero rather than
	// allowed to go negative: overlapping runs on the same session should
	// not produce negative waiting time.
	if c.Waiting = c.Elapsed - c.Agent; c.Waiting < 0 {
		c.Waiting = 0
	}
	if first.IsZero() {
		return c
	}
	// OnYou is the part of that a person was actually asked for, and Idle
	// the rest. The record of the asking is the decision log, so the
	// split is read from it rather than assumed: whatever is left once
	// the open decisions are accounted for is time nothing ran and
	// nobody had been asked.
	c.OnYou = openDecisionTime(evs, first, last)
	if c.OnYou > c.Waiting {
		// A decision can be open while a session runs — a gate
		// pre-opened as a crossing is attempted, say. That time is the
		// agent's, not the reader's, and the residual is the ceiling on
		// what can be charged to a person. An ask is the exception, and
		// it is already out of Agent above: a session blocked on its own
		// question is not working, so its wait lands in the residual.
		c.OnYou = c.Waiting
	}
	c.Idle = c.Waiting - c.OnYou
	return c
}

// openDecisionTime is how long the session stood at a decision nobody had
// answered yet, over the session's own life — WaitTime at this horizon.
// One still open at the end of the session's life runs to last: the session
// really was waiting then, and the alternative is to report the longest
// wait on the record as no wait at all.
func openDecisionTime(evs []state.SessionEvent, first, last time.Time) time.Duration {
	return WaitTime(evs, first, last)
}

// correlatingID is the decision id a gate or ask event answers, or "" on
// an event that answers none. The two payload shapes carry the id under
// the same key, so one decode serves both.
func correlatingID(ev state.SessionEvent) string {
	var p struct {
		ID string `json:"id"`
	}
	if json.Unmarshal([]byte(ev.Payload), &p) != nil {
		return ""
	}
	return p.ID
}

// hands tallies what the session did: its turns, its tool calls by name, the
// two kinds of delegation worth naming on their own, and gummi's own
// checks.
//
// Tools is left nil when the log holds no agent tool call at all. That is
// not the same as a session that called nothing: three of gummi's six
// backends report no tool outcomes, and until a call is recorded at call
// time they recorded nothing whatsoever. A nil says "this record has no
// tool calls in it"; a reader must not print that as a zero.
func hands(evs []state.SessionEvent, baseline []state.CheckResult) Hands {
	var h Hands
	excused := map[string]bool{}
	for _, name := range state.ExcusedChecks(baseline) {
		excused[name] = true
	}
	tools := map[string]*ToolUse{}
	var order []string
	checks := map[string]*CheckRun{}
	var checkOrder []string

	for _, ev := range evs {
		switch ev.Kind {
		case state.EventMessage:
			h.Turns++
		case state.EventTool:
			var p state.ToolPayload
			_ = json.Unmarshal([]byte(ev.Payload), &p)
			// gummi's own verification runs carry no tool name and
			// announce themselves in the label; they are a different kind
			// of thing from an agent reaching for a tool, and counting
			// them together would flatter both.
			if name, ok := checkName(p, ev); ok {
				c := checks[name]
				if c == nil {
					c = &CheckRun{Name: name, Excused: excused[name]}
					checks[name] = c
					checkOrder = append(checkOrder, name)
				}
				c.Runs++
				if ev.Status == state.StatusFail {
					c.Fails++
				}
				continue
			}
			if p.Tool == "" {
				continue // an activity note, not a call
			}
			t := tools[p.Tool]
			if t == nil {
				t = &ToolUse{Name: p.Tool}
				tools[p.Tool] = t
				order = append(order, p.Tool)
			}
			t.Calls++
			h.ToolCalls++
			if ev.Status == state.StatusFail {
				t.Fails++
				h.ToolFails++
			}
			if p.Detail != "" {
				t.Detail = p.Detail
			}
			t.Total += time.Duration(p.MS) * time.Millisecond
		}
	}

	for _, name := range order {
		h.Tools = append(h.Tools, *tools[name])
	}
	sort.SliceStable(h.Tools, func(i, j int) bool { return h.Tools[i].Calls > h.Tools[j].Calls })
	for _, name := range checkOrder {
		h.Checks = append(h.Checks, *checks[name])
	}
	h.Skills = pick(h.Tools, isSkill)
	h.Subagents = pick(h.Tools, isSubagent)
	return h
}

// checkName recovers a gummi check's name from its event, or reports
// that the event is not one. Checks announce themselves as
// "check <name>: <outcome>" and carry no tool name, so the two tests
// together are what tells gummi's own run apart from an agent's call to a
// tool that happens to be called "check".
func checkName(p state.ToolPayload, _ state.SessionEvent) (string, bool) {
	if p.Tool != "" || !strings.HasPrefix(p.Label, "check ") {
		return "", false
	}
	name, _, ok := strings.Cut(strings.TrimPrefix(p.Label, "check "), ":")
	if !ok || name == "" {
		return "", false
	}
	return name, true
}

// isSkill and isSubagent name the two kinds of delegation. Both are
// matched on the tool's name as the backend gave it, case-insensitively,
// because every backend spells its own.
func isSkill(t ToolUse) bool {
	return strings.EqualFold(t.Name, "skill") || strings.EqualFold(t.Name, "skill_read")
}

// isSubagent matches the delegation tools by exact name — Claude Code's
// task/agent — never by substring: an MCP tool
// that merely talks about subagents (list_subagents) delegated nothing.
func isSubagent(t ToolUse) bool {
	switch strings.ToLower(t.Name) {
	case "task", "agent", "subagent":
		return true
	}
	return false
}

func pick(all []ToolUse, want func(ToolUse) bool) []ToolUse {
	var out []ToolUse
	for _, t := range all {
		if want(t) {
			out = append(out, t)
		}
	}
	return out
}

// judgment tallies the session's questions by who answered them, and every
// time it stopped.
func judgment(evs []state.SessionEvent) Judgment {
	var j Judgment
	for _, ev := range evs {
		switch ev.Kind {
		case state.EventAsk:
			var p state.AskPayload
			_ = json.Unmarshal([]byte(ev.Payload), &p)
			count(&j.Asks, firstNonEmpty(p.By, p.Actor))
		case state.EventPark:
			var p state.ParkPayload
			_ = json.Unmarshal([]byte(ev.Payload), &p)
			// A park recorded because the workspace process quit is not the
			// session stopping to wait for anyone; it is gummi going away.
			if p.Reason == state.ParkReasonQuit {
				continue
			}
			j.Parks = append(j.Parks, Park{Reason: p.Reason, Detail: p.Detail, At: ev.At})
		}
	}
	return j
}

func count(a *Answered, actor string) {
	a.Total++
	if humanActors[actor] || state.IsPersonActor(actor) {
		a.ByYou++
		return
	}
	a.ByMachine++
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
