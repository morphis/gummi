package ui

// The web face's swarm reads (DESIGN §3x): the summary on a session's
// head, and the full roster-and-board read the Swarm pane draws. Both are
// projections off the loop: the store's rows with the engine's live states
// folded on, and nothing written.

import (
	"context"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/webapi"
)

// webSwarmSummary is the one line of swarm a session's head carries. A
// session with no swarm reads nil.
func (m *Shell) webSwarmSummary(ctx context.Context, id domain.SessionID) *webapi.SwarmSummary {
	if m.store == nil {
		return nil
	}
	sw, ok, err := m.store.SwarmOf(ctx, id)
	if err != nil {
		return nil
	}
	if !ok {
		mm, ok, err := m.store.MemberOfSession(ctx, id)
		if err != nil || !ok {
			return nil
		}
		sw, err = m.store.SwarmByID(ctx, mm.Swarm)
		if err != nil {
			return nil
		}
	}
	roster, err := m.store.MembersOf(ctx, sw.ID)
	if err != nil {
		return nil
	}
	n := 0
	for _, mm := range roster {
		if mm.OnRoster() {
			n++
		}
	}
	return &webapi.SwarmSummary{ID: sw.ID, Name: sw.Name, Members: n}
}

// webTeamworkSummary is the one line of teamwork a session's head carries,
// when it runs one as Sentinel, Orchestrator, Success Auditor, or serves on
// its team.
func (m *Shell) webTeamworkSummary(ctx context.Context, id domain.SessionID) *webapi.TeamworkSummary {
	if m.store == nil {
		return nil
	}
	var tw domain.Teamwork
	if t, ok, _ := m.store.TeamworkOf(ctx, id); ok {
		tw = t
	} else if t, ok, _ := m.store.TeamworkByOrchestrator(ctx, id); ok {
		tw = t
	} else if t, ok, _ := m.store.TeamworkBySuccessAuditor(ctx, id); ok {
		tw = t
	} else {
		mm, ok, _ := m.store.MemberOfSession(ctx, id)
		if !ok {
			return nil
		}
		t, ok, _ := m.store.TeamworkBySwarm(ctx, mm.Swarm)
		if !ok {
			return nil
		}
		tw = t
	}
	n := 0
	if ms, err := m.store.Milestones(ctx, tw.ID); err == nil {
		n = len(ms)
	}
	return &webapi.TeamworkSummary{
		Phase: tw.Phase, Project: tw.Project, Integrity: tw.Integrity,
		GateMode: tw.GateMode, Generation: tw.Generation,
		Milestones: n,
	}
}

func isSwarmCommandName(name string) bool {
	return name == domain.CoordinatorName || name == domain.SentinelName || name == domain.OrchestratorName
}

func isSwarmLeadName(name string) bool {
	return isSwarmCommandName(name) || name == domain.SuccessAuditorName
}

// webSwarm projects a session's swarm: the roster with every member's
// derived state, what it runs on and what it has spent, and the board
// oldest first. ok is false for a session with no swarm.
func (m *Shell) webSwarm(ctx context.Context, id domain.SessionID) (webapi.Swarm, bool, error) {
	if m.store == nil || m.engine == nil {
		return webapi.Swarm{}, false, nil
	}
	var sw domain.Swarm
	s, ok, err := m.store.SwarmOf(ctx, id)
	if err != nil {
		return webapi.Swarm{}, false, err
	}
	if ok {
		sw = s
	} else {
		mm, mok, err := m.store.MemberOfSession(ctx, id)
		if err != nil {
			return webapi.Swarm{}, false, err
		}
		if mok {
			sw, err = m.store.SwarmByID(ctx, mm.Swarm)
			if err != nil {
				return webapi.Swarm{}, false, err
			}
		} else if tw, tok, _ := m.store.TeamworkOf(ctx, id); tok {
			if tw.Swarm == "" {
				// a scoping teamwork: no roster yet — the read carries the
				// ledger alone, under the teamwork's own id
				return m.teamworkShell(ctx, tw)
			}
			sw, err = m.store.SwarmByID(ctx, tw.Swarm)
			if err != nil {
				return webapi.Swarm{}, false, err
			}
		} else if tw, tok, _ := m.store.TeamworkByOrchestrator(ctx, id); tok {
			if tw.Swarm == "" {
				return m.teamworkShell(ctx, tw)
			}
			sw, err = m.store.SwarmByID(ctx, tw.Swarm)
			if err != nil {
				return webapi.Swarm{}, false, err
			}
		} else if tw, tok, _ := m.store.TeamworkBySuccessAuditor(ctx, id); tok {
			if tw.Swarm == "" {
				return m.teamworkShell(ctx, tw)
			}
			sw, err = m.store.SwarmByID(ctx, tw.Swarm)
			if err != nil {
				return webapi.Swarm{}, false, err
			}
		} else {
			return webapi.Swarm{}, false, nil
		}
	}
	roster, err := m.store.MembersOf(ctx, sw.ID)
	if err != nil {
		return webapi.Swarm{}, false, err
	}
	posts, err := m.store.PostsSince(ctx, sw.ID, 0)
	if err != nil {
		return webapi.Swarm{}, false, err
	}
	last, err := m.store.LastPostN(ctx, sw.ID)
	if err != nil {
		return webapi.Swarm{}, false, err
	}
	// each member's newest post: number and first words
	type lastPost struct {
		n     int
		words string
	}
	lastBy := map[string]lastPost{}
	for _, p := range posts {
		l := lastPost{n: p.N, words: headWords(p.Text, 80)}
		if prev, seen := lastBy[p.From]; !seen || p.N > prev.n {
			lastBy[p.From] = l
		}
	}
	tw, isTeamwork, _ := m.store.TeamworkBySwarm(ctx, sw.ID)
	out := webapi.Swarm{ID: sw.ID, Name: sw.Name, Coordinator: string(sw.Coordinator), LastN: last}
	// Lead rows sit above the workers: Sentinel, Orchestrator (and optional
	// Success Auditor) for a teamwork; coordinator for a plain swarm.
	members := make([]domain.SwarmMember, 0, len(roster)+3)
	if isTeamwork {
		if tw.Sentinel != "" {
			if _, err := m.store.GetSession(ctx, tw.Sentinel); err == nil {
				members = append(members, domain.SwarmMember{
					Swarm: sw.ID, Name: domain.SentinelName, Session: tw.Sentinel, AddedAt: tw.CreatedAt,
				})
			}
		}
		if sw.Coordinator != "" {
			if _, err := m.store.GetSession(ctx, sw.Coordinator); err == nil {
				members = append(members, domain.SwarmMember{
					Swarm: sw.ID, Name: domain.OrchestratorName, Session: sw.Coordinator, AddedAt: sw.CreatedAt,
				})
			}
		}
		if tw.SuccessAuditor != "" {
			onRoster := false
			for _, rm := range roster {
				if rm.Name == domain.SuccessAuditorName || rm.Session == tw.SuccessAuditor {
					onRoster = true
					break
				}
			}
			if !onRoster {
				if _, err := m.store.GetSession(ctx, tw.SuccessAuditor); err == nil {
					members = append(members, domain.SwarmMember{
						Swarm: sw.ID, Name: domain.SuccessAuditorName, Session: tw.SuccessAuditor, AddedAt: tw.CreatedAt,
					})
				}
			}
		}
	} else if _, err := m.store.GetSession(ctx, sw.Coordinator); err == nil {
		members = append(members, domain.SwarmMember{
			Swarm: sw.ID, Name: domain.CoordinatorName, Session: sw.Coordinator, AddedAt: sw.CreatedAt,
		})
	}
	members = append(members, roster...)
	for _, mm := range members {
		row, err := m.store.GetSession(ctx, mm.Session)
		if err != nil {
			return webapi.Swarm{}, false, err
		}
		isCommand := isSwarmCommandName(mm.Name)
		isSyntheticAuditor := isTeamwork && mm.Name == domain.SuccessAuditorName && mm.Session == tw.SuccessAuditor
		st := "waiting"
		switch {
		case !isCommand && ((!isSyntheticAuditor && !mm.OnRoster()) || row.Stage == domain.StageDone):
			st = "retired"
		default:
			if mf := m.engine.Freeform(mm.Session); mf != nil && (mf.Busy() || len(mf.Queued()) > 0) {
				st = "active"
			} else if left, bounded := m.engine.SessionPoolLeft(ctx, row); bounded && left <= 0 {
				st = "paused"
			}
		}
		_, model := m.engine.SessionModel(row)
		lp := lastBy[mm.Name]
		spent := row.Spend.CreditEquivalent()
		if isCommand {
			spent = m.engine.SessionPoolSpent(ctx, row)
		}
		envelope := row.Budget.Envelope
		if _, dispatched := m.engine.StartedBy(ctx, mm.Session); dispatched {
			envelope = 0
		}
		var ctxInfo *webapi.AgentContext
		if mf := m.engine.Freeform(mm.Session); mf != nil {
			if c := mf.Summary().Context; c.Tokens > 0 {
				ctxInfo = &webapi.AgentContext{Tokens: c.Tokens, Limit: c.Limit}
			}
		}
		out.Members = append(out.Members, webapi.SwarmMember{
			Name: mm.Name, Session: string(mm.Session), State: st,
			Model: model, Spent: spent, Envelope: envelope,
			LastN: lp.n, LastWords: lp.words,
			Copy:     mm.OnRoster() && !isSwarmLeadName(mm.Name) && mm.CopyPath != "",
			ReadOnly: mm.ReadOnly,
			Owns:     mm.Owns,
			Context:  ctxInfo,
		})
	}
	for _, p := range posts {
		out.Posts = append(out.Posts, webapi.SwarmPost{N: p.N, From: p.From, Text: p.Text, Mentions: p.Mentions, At: p.At})
	}
	if isTeamwork {
		ledger := &webapi.TeamworkLedger{
			Phase: tw.Phase, Project: tw.Project, Integrity: tw.Integrity,
			GateMode: tw.GateMode, Generation: tw.Generation,
			Dir: tw.Dir, Orchestrator: string(tw.Orchestrator),
		}
		if ms, err := m.store.Milestones(ctx, tw.ID); err == nil {
			for _, mm := range ms {
				ledger.Milestones = append(ledger.Milestones, webapi.TeamworkMilestone{
					N: mm.N, Title: mm.Title, State: mm.State, Gate: mm.Gate, Notes: mm.Notes,
					DependsOn: mm.DependsOn, Track: mm.Track, Assignees: mm.Assignees, Evidence: mm.Evidence,
				})
			}
		}
		out.Teamwork = ledger
	}
	return out, true, nil
}

// teamworkShell is the read a scoping teamwork serves: no roster yet, so
// the payload carries the teamwork's own id, its ledger, and Sentinel (plus
// Orchestrator / Success Auditor if already started).
func (m *Shell) teamworkShell(ctx context.Context, tw domain.Teamwork) (webapi.Swarm, bool, error) {
	out := webapi.Swarm{ID: tw.ID, Name: tw.Project, Coordinator: string(tw.Sentinel)}
	addLead := func(name string, sid domain.SessionID) {
		if sid == "" {
			return
		}
		row, err := m.store.GetSession(ctx, sid)
		if err != nil {
			return
		}
		st := "waiting"
		if !isSwarmCommandName(name) && row.Stage == domain.StageDone {
			st = "retired"
		} else if mf := m.engine.Freeform(sid); mf != nil && (mf.Busy() || len(mf.Queued()) > 0) {
			st = "active"
		} else if left, bounded := m.engine.SessionPoolLeft(ctx, row); bounded && left <= 0 {
			st = "paused"
		}
		_, model := m.engine.SessionModel(row)
		spent := row.Spend.CreditEquivalent()
		if isSwarmCommandName(name) {
			spent = m.engine.SessionPoolSpent(ctx, row)
		}
		envelope := row.Budget.Envelope
		if _, dispatched := m.engine.StartedBy(ctx, sid); dispatched {
			envelope = 0
		}
		var ctxInfo *webapi.AgentContext
		if mf := m.engine.Freeform(sid); mf != nil {
			if c := mf.Summary().Context; c.Tokens > 0 {
				ctxInfo = &webapi.AgentContext{Tokens: c.Tokens, Limit: c.Limit}
			}
		}
		out.Members = append(out.Members, webapi.SwarmMember{
			Name: name, Session: string(sid), State: st,
			Model: model, Spent: spent, Envelope: envelope,
			Context: ctxInfo,
		})
	}
	addLead(domain.SentinelName, tw.Sentinel)
	addLead(domain.OrchestratorName, tw.Orchestrator)
	addLead(domain.SuccessAuditorName, tw.SuccessAuditor)
	ledger := &webapi.TeamworkLedger{
		Phase: tw.Phase, Project: tw.Project, Integrity: tw.Integrity,
		GateMode: tw.GateMode, Generation: tw.Generation,
		Dir: tw.Dir, Orchestrator: string(tw.Orchestrator),
	}
	if ms, err := m.store.Milestones(ctx, tw.ID); err == nil {
		for _, mm := range ms {
			ledger.Milestones = append(ledger.Milestones, webapi.TeamworkMilestone{
				N: mm.N, Title: mm.Title, State: mm.State, Gate: mm.Gate, Notes: mm.Notes,
				DependsOn: mm.DependsOn, Track: mm.Track, Assignees: mm.Assignees, Evidence: mm.Evidence,
			})
		}
	}
	out.Teamwork = ledger
	return out, true, nil
}

// headWords is the post's first words, cut to n characters at a space.
func headWords(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	cut := s[:n]
	if i := strings.LastIndexByte(cut, ' '); i > n/2 {
		cut = cut[:i]
	}
	return cut + "…"
}

// Bridge.Swarm is GET /api/sessions/{id}/swarm, finished off the loop.
func (b *Bridge) Swarm(ctx context.Context, id string) (webapi.Swarm, error) {
	var (
		out  webapi.Swarm
		ok   bool
		oerr error
	)
	err := b.Do(ctx, func(m *Shell) tea.Cmd {
		out, ok, oerr = m.webSwarm(ctx, webID(id))
		return nil
	})
	if err == nil {
		err = oerr
	}
	if err != nil {
		return webapi.Swarm{}, err
	}
	if !ok {
		return webapi.Swarm{}, refuse(WebNotFound, "no swarm on session "+id)
	}
	return out, nil
}

// StopSwarmMember interrupts the in-flight turn of memberName on id's swarm.
func (b *Bridge) StopSwarmMember(ctx context.Context, id, memberName string) error {
	var oerr error
	err := b.Do(ctx, func(m *Shell) tea.Cmd {
		if m.engine == nil {
			oerr = refuse(WebNotFound, "no engine attached")
			return nil
		}
		oerr = m.engine.StopSwarmMember(ctx, webID(id), memberName)
		return nil
	})
	if err == nil {
		err = oerr
	}
	return err
}

// RetireSwarmMember removes memberName from id's swarm and cleans up its worktree.
func (b *Bridge) RetireSwarmMember(ctx context.Context, id, memberName string) error {
	var oerr error
	err := b.Do(ctx, func(m *Shell) tea.Cmd {
		if m.engine == nil {
			oerr = refuse(WebNotFound, "no engine attached")
			return nil
		}
		oerr = m.engine.RetireSwarmMember(ctx, webID(id), memberName)
		return nil
	})
	if err == nil {
		err = oerr
	}
	return err
}

// ApproveMilestone approves a gated milestone on id's teamwork.
func (b *Bridge) ApproveMilestone(ctx context.Context, id string, n int) error {
	var oerr error
	err := b.Do(ctx, func(m *Shell) tea.Cmd {
		if m.engine == nil {
			oerr = refuse(WebNotFound, "no engine attached")
			return nil
		}
		oerr = m.engine.ApproveMilestone(ctx, webID(id), n)
		return nil
	})
	if err == nil {
		err = oerr
	}
	return err
}

// HoldMilestone holds a gated milestone on id's teamwork with an optional note.
func (b *Bridge) HoldMilestone(ctx context.Context, id string, n int, note string) error {
	var oerr error
	err := b.Do(ctx, func(m *Shell) tea.Cmd {
		if m.engine == nil {
			oerr = refuse(WebNotFound, "no engine attached")
			return nil
		}
		oerr = m.engine.HoldMilestone(ctx, webID(id), n, note)
		return nil
	})
	if err == nil {
		err = oerr
	}
	return err
}

// TeamworkArtifactsDir returns the teamwork artifacts directory for session id.
func (b *Bridge) TeamworkArtifactsDir(ctx context.Context, id string) (string, error) {
	var (
		dir  string
		ok   bool
		oerr error
	)
	err := b.Do(ctx, func(m *Shell) tea.Cmd {
		if m.engine == nil {
			oerr = refuse(WebNotFound, "no engine attached")
			return nil
		}
		dir, ok, oerr = m.engine.TeamworkArtifactsDir(ctx, webID(id))
		return nil
	})
	if err == nil {
		err = oerr
	}
	if err != nil {
		return "", err
	}
	if !ok || dir == "" {
		return "", refuse(WebNotFound, "no teamwork artifacts for session "+id)
	}
	return dir, nil
}
