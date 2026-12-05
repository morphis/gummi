package engine

// Triage: a session's first request is read once, before its agent hears
// it, by a tool-less one-shot on the session's own model that names it: a
// session minted from a sentence is titled with its first one, and
// triage's NAME line retitles it, and moves its branch to the words,
// before anyone outside this repository knows the old name
// (sessionname.go). Best effort — a triage that fails or runs out of time
// sends the request as it was, under the name it was minted with.

import (
	"context"
	"strings"
	"time"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/state"
)

const (
	// triageTimeout bounds the one-shot; the first turn waits on it.
	triageTimeout = 90 * time.Second
	// triageMinWords is the shortest request triage reads: a line shorter
	// than this makes its own title.
	triageMinWords = 8
	// triageRequestMax is how much of the request the one-shot is shown.
	triageRequestMax = 6000
	// triageSystemHint is the one-shot's whole instruction beside its
	// prompt.
	triageSystemHint = "You name a request made to a coding agent. Do not modify any file and do not run anything: " +
		"answer from what you are given."
)

// wantsTriage reports whether msg, about to go to the session as a turn,
// is read by triage first: the engine has it on, a person sent it, it is
// the conversation's first turn, it is a request of some length and not
// a command, and the card is a session that may run workflows or still carries its
// minted title (which triage may name). Asked
// before the turn is appended to the transcript.
func (ff *FreeformSession) wantsTriage(ctx context.Context, sess *Session, cmds []ProjectCommand, msg string) bool {
	if !ff.engine.cfg.Triage {
		return false
	}
	if a := actorOf(ctx); a != "" && !state.IsPersonActor(a) {
		return false
	}
	if strings.HasPrefix(strings.TrimSpace(msg), "/") {
		return false
	}
	if _, _, ok := FindProjectCommand(cmds, msg); ok {
		return false
	}
	if len(strings.Fields(msg)) < triageMinWords {
		return false
	}
	for _, m := range sess.Snapshot().Transcript {
		if m.Author == AuthorUser {
			return false
		}
	}
	f, err := ff.engine.feature(ctx, ff.id)
	if err != nil || f.IsChild() || f.Home {
		return false
	}
	// triage only names the session: nothing to do once the title is no
	// longer the one the mint derived
	derived, _, _ := domain.SplitFreeform(msg)
	return derived == f.Title
}

// triage reads msg for the session's name and returns the note the agent
// is sent ahead of it: "" when the name stands, or when the triage could
// not answer. When it renames the session, the thread gets a line saying
// so. It runs on the session's own agent and model, and its cost goes on
// the card.
func (ff *FreeformSession) triage(ctx context.Context, sess *Session, msg string) string {
	e := ff.engine
	f, err := e.feature(ctx, ff.id)
	if err != nil {
		return ""
	}
	ff.mu.Lock()
	rc, backend, workDir := ff.rc, ff.backend, ff.workDir
	ff.mu.Unlock()
	ag, err := e.sessionAgent(backend)
	if err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, triageTimeout)
	defer cancel()
	ts, err := ag.NewSession(ctx, agent.SessionOpts{
		WorkDir:     workDir,
		Role:        agent.RoleTriage,
		Model:       rc.Model,
		Permission:  e.cfg.Permission,
		ReadOnly:    ConsultConfined(ag.Capabilities()),
		SystemHints: []string{triageSystemHint},
		FeatureID:   string(ff.id),
		// No Tools and no MCP endpoint: its product is the one line.
	})
	if err != nil {
		return ""
	}
	defer func() { _ = ts.Close() }()
	if err := ts.Send(ctx, triagePrompt(msg)); err != nil {
		return ""
	}
	reply, err := collectOneShot(ctx, e, ff, ts, "triage")
	if err != nil {
		return ""
	}
	return ff.nameFromTriage(ctx, sess, f, msg, reply)
}

// nameFromTriage renames the session after the NAME line triage gave,
// when its title is still the one its mint took from this request — a
// title anyone chose since is kept. It returns the note the agent hears
// when its branch moved, and "" otherwise.
func (ff *FreeformSession) nameFromTriage(ctx context.Context, sess *Session, f domain.Feature, msg, reply string) string {
	title := parseTriageName(reply)
	if title == "" {
		return ""
	}
	if derived, _, _ := domain.SplitFreeform(msg); derived != f.Title {
		return ""
	}
	before := f.BranchName()
	n, err := ff.engine.RenameSession(ctx, ff.id, title)
	if err != nil || n.Title == f.Title {
		return ""
	}
	sess.appendToolDone("gummi named this session", true, nameReport(n))
	ff.engine.persist(sess)
	ff.engine.send(Event{Feature: ff.id, Stage: domain.StageOpen, Kind: EventUpdated})
	if n.Branch == before {
		return ""
	}
	return renameNote(n)
}

func triagePrompt(msg string) string {
	return "A person has just sent a coding agent the first message of a session, below. " +
		"Name the session the way a person titles a pull request: two to six words naming the work itself, " +
		"not the sentence that asked for it, with no ticket numbers, quotes or trailing punctuation. " +
		"Answer with exactly one line:\n" +
		"NAME: <the name>\n\n" +
		"The request:\n<<<\n" + tailRunes(strings.TrimSpace(msg), triageRequestMax) + "\n>>>"
}

// triageNameMax bounds the name triage may give: longer than this is a
// sentence again, and the name the mint gave stands.
const triageNameMax = 60

// parseTriageName reads the one-shot's NAME line: "" when there is none,
// or it is empty or runs long.
func parseTriageName(reply string) string {
	for _, line := range strings.Split(reply, "\n") {
		rest, found := strings.CutPrefix(strings.TrimLeft(strings.TrimSpace(line), "*`"), "NAME:")
		if !found {
			continue
		}
		name := strings.Join(strings.Fields(strings.Trim(strings.TrimSpace(rest), "*`'\"“”.")), " ")
		if name == "" || len(name) > triageNameMax {
			return ""
		}
		return name
	}
	return ""
}
