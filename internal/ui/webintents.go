package ui

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/state"
	"github.com/morphis/gummi/internal/webapi"
)

// The web face's writes (DESIGN §20.1). Each one is a keypress the page
// makes: it selects the session the way opening its page would, then calls
// what the TUI's key, picker row or menu entry calls — answerDecisionAt,
// routeThreadLine, runSessionAction, the session form's own submit — and lets
// webintent.go follow the flow and answer the dialogs it opens.

// Composer is POST /api/sessions/{id}/composer: what the composer would do
// with text, by the rules enter routes it with.
func (b *Bridge) Composer(ctx context.Context, id, text string) (webapi.Composer, error) {
	var (
		c  webapi.Composer
		ok bool
	)
	err := b.Do(ctx, func(m *Shell) tea.Cmd {
		r, found := m.rowByID(webID(id))
		if !found {
			return nil
		}
		ok = true
		leave := m.enterSession(r.F.ID, true)
		defer leave()
		c = m.webComposer(r, text)
		return nil
	})
	if err != nil {
		return c, err
	}
	if !ok {
		return c, refuse(WebNotFound, "no session "+id+" on this workspace")
	}
	return c, nil
}

// DraftComposer is GET /api/draft/composer: what a line typed into the
// new-session draft would do. The draft holds no session, so there is
// nothing to project off the loop — the draft's slash words are a pure
// list, the same one the TUI's draft offers.
func (b *Bridge) DraftComposer(text string) webapi.Composer {
	out := webapi.Composer{}
	if word, ok := strings.CutPrefix(strings.TrimLeft(text, " \t\n"), "/"); ok && !strings.ContainsAny(word, " \t\n") {
		out.Completions = draftSlashCompletions(word)
	}
	return out
}

// Answer is POST /api/sessions/{id}/answer: answer the pinned decision with
// one of its options, as person.
//
// The decision must still be the one the page showed — the same ref, or
// it was answered (409 "answered", naming who and what they said when the
// log has it); and the same revision, or the session moved under the page
// (409 "moved").
func (b *Bridge) Answer(ctx context.Context, id string, req webapi.AnswerRequest, person string) (webapi.Session, error) {
	id = string(webID(id))
	release, err := b.answerTurn(ctx, id)
	if err != nil {
		return webapi.Session{}, err
	}
	defer release()
	cur, werr := b.Session(ctx, id)
	if werr != nil {
		return webapi.Session{}, werr
	}
	if req.Ref == "" {
		return webapi.Session{}, refuse(WebBadRequest, "an answer names the decision it answers")
	}
	if cur.Decision == nil || cur.Decision.Ref != req.Ref || req.Against != cur.Decision.Against.Token {
		return webapi.Session{}, b.answeredOrMoved(ctx, id, req.Ref, req.Against, cur)
	}
	in := webInput{actor: state.PersonActor(person), confirm: req.Confirm}
	var label string
	out, werr := b.intent(ctx, webID(id), in, func(m *Shell, r sessionRow) (tea.Cmd, error) {
		// read again on the loop: the session may have moved between the
		// check above and now, and the answer is only ever given to the
		// decision (and the answer set) the page showed
		od := m.webOpenDecision(r)
		if od == nil || od.api.Ref != req.Ref {
			return nil, &WebError{Code: WebConflict, Reason: webapi.ConflictAnswered, Text: "someone answered it first"}
		}
		if !strings.HasPrefix(req.Against, od.api.Against.Token) {
			return nil, &WebError{Code: WebConflict, Reason: webapi.ConflictMoved, Text: "the session moved since you read it"}
		}
		label = od.optionLabel(req.Option)
		return m.webAnswer(r, od, req)
	})
	if werr != nil {
		if we, ok := IsWebError(werr); ok && (we.Reason == webapi.ConflictAnswered || we.Reason == webapi.ConflictMoved) {
			now, cerr := b.Session(ctx, id)
			if cerr != nil {
				return webapi.Session{}, cerr
			}
			return webapi.Session{}, b.answeredOrMoved(ctx, id, req.Ref, req.Against, now)
		}
		return webapi.Session{}, werr
	}
	if e := out.err(); e != nil {
		return webapi.Session{}, e
	}
	b.noteAnswer(id, webAnswerRecord{ref: req.Ref, against: req.Against, by: person, label: label})
	return b.Session(ctx, id)
}

// webAnswerRecord is the last answer a person gave from the web to one of
// a session's decisions: the decision, the revision it was given against,
// who gave it and the answer's label. An answer that leaves the session
// where it stood ("stop here" at a gate parks the run, and the gate stays
// pinned with a different answer set) moves the revision without leaving
// anything in the log a later reader could name the answerer from — and a
// second person who answered the same revision is told who got there
// first, not that the session "moved".
type webAnswerRecord struct {
	ref, against, by, label string
}

// noteAnswer records an answer given through the web.
func (b *Bridge) noteAnswer(id string, rec webAnswerRecord) {
	if rec.ref == "" || rec.against == "" {
		return
	}
	if rec.by == "" {
		rec.by = "someone"
	}
	b.turnsMu.Lock()
	defer b.turnsMu.Unlock()
	if b.answered == nil {
		b.answered = map[string]webAnswerRecord{}
	}
	b.answered[id] = rec
}

// refOf is the decision ref an Against token was issued for: the token is
// the ref, then "#" and the answer set's hash, then "@" and the revision.
func refOf(token string) string {
	if i := strings.IndexAny(token, "#@"); i >= 0 {
		return token[:i]
	}
	return token
}

// answeredBy is the recorded answer to ref given against the very
// revision against names, if there is one.
func (b *Bridge) answeredBy(id, ref, against string) (webAnswerRecord, bool) {
	b.turnsMu.Lock()
	defer b.turnsMu.Unlock()
	rec, ok := b.answered[id]
	if !ok || against == "" || rec.ref != ref || rec.against != against {
		return webAnswerRecord{}, false
	}
	return rec, true
}

// optionLabel is the label of one of the decision's options, or the id
// itself when the decision has no such option.
func (od *webOpenDecision) optionLabel(id string) string {
	for _, o := range od.api.Options {
		if o.ID == id {
			return o.Label
		}
	}
	return id
}

// answeredOrMoved is the 409 for an answer to a decision that is no
// longer the one pinned: "answered" when the log has an answer to that
// very decision, "moved" when the session simply stands somewhere else now
// (a decision that changed kind, a stop nobody answered).
//
// An answer given from the web to the very revision the page answered
// against is named first: it is the one case the log cannot tell apart
// from a session that moved on its own (an answer that leaves the session on
// its stage, such as "stop here").
func (b *Bridge) answeredOrMoved(ctx context.Context, id, ref, against string, cur webapi.Session) error {
	if rec, ok := b.answeredBy(id, ref, against); ok {
		return &WebError{
			Code: WebConflict, Reason: webapi.ConflictAnswered,
			Text: "answered by " + rec.by + " — " + rec.label, By: rec.by, Receipt: rec.by + " chose “" + rec.label + "”",
		}
	}
	still := cur.Decision != nil && cur.Decision.Ref == ref
	// a stop is answered by closing the session; one that only changed
	// kind where it stands (idle, then a budget stop) was answered by
	// nobody — it moved. A stop's ref ends in the stage it was raised at,
	// and a session's stage is open until it is closed (done).
	if parts := strings.SplitN(ref, ":", 3); len(parts) == 3 && parts[0] != "ask" &&
		(parts[2] == string(domain.StageDone)) == (cur.Status == webapi.StatusDone) {
		still = true
	}
	if by, receipt, ok := b.shell.answerTo(ctx, webID(id), ref); ok && !still {
		text := "someone answered it first"
		if receipt != "" {
			text = receipt
		}
		return &WebError{Code: WebConflict, Reason: webapi.ConflictAnswered, Text: text, By: by, Receipt: receipt}
	}
	// a session that pins nothing now — an interactive session mid-turn, a
	// session a goal conducts or another process drives — has no decision to
	// name, whatever stage the stale answer was for
	now := "nothing is waiting on you"
	switch {
	case cur.Decision == nil:
	case still:
		now = cur.Decision.Against.Label
	default:
		now = cur.Decision.Question
	}
	return &WebError{Code: WebConflict, Reason: webapi.ConflictMoved, Text: "the session moved since you read it — now " + now}
}

// webAnswer runs one option of an open decision: an ask's option (or its
// chat row, with the words as the answer), or a
// stop's workflow answer — with words, the line the TUI's composer would
// have carried to the word-eating option.
func (m *Shell) webAnswer(r sessionRow, od *webOpenDecision, req webapi.AnswerRequest) (tea.Cmd, error) {
	words := strings.TrimSpace(req.Words)
	switch od.api.Kind {
	case webapi.DecisionAsk:
		if req.Option == webOptionChat {
			if words == "" {
				return nil, refuse(WebBadRequest, "chatting about it answers with your words — send some")
			}
			if why := tooLong(m.threadInput.CharLimit, "that answer", words); why != "" {
				return nil, refuse(WebBadRequest, why)
			}
			m.threadInput.SetValue(words)
			m.intent.resetComposer = true
			return m.answerAskWith(r, words), nil
		}
		if words != "" {
			return nil, refuse(WebBadRequest, "an option is its own answer — send words with the chat option")
		}
		cursor, picked, err := askPicks(od, req.Option)
		if err != nil {
			return nil, refuse(WebBadRequest, err.Error())
		}
		return m.answerDecisionAt(r, od.d, cursor, picked), nil
	}
	i, ok := od.index[req.Option]
	if !ok {
		return nil, refuse(WebBadRequest, "no option "+strconv.Quote(req.Option)+" on this decision")
	}
	if words != "" {
		if i != od.d.wordConsumer() {
			return nil, refuse(WebBadRequest, "“"+od.d.actions[i].label+"” takes no words")
		}
		if parseInput(words).Kind != verbNone {
			// words carried with an answer are prose for it; a "/verb"
			// is a command, which the composer sends as one
			return nil, refuse(WebBadRequest, "those words are a command — send it from the composer, not with an answer")
		}
		// the line and the decision are one control (DESIGN §6.3): a line
		// typed at a stop is read, and carried by the word-eating answer
		if why := tooLong(m.threadInput.CharLimit, "that line", words); why != "" {
			return nil, refuse(WebBadRequest, why)
		}
		m.threadInput.SetValue(words)
		m.intent.resetComposer = true
		return m.routeThreadLine(r, words, func() *threadDecision { return od.d }), nil
	}
	if a := od.d.actions[i]; a.key == "" && i == od.d.wordConsumer() {
		// a row that IS the composer's words (a send-back with no key of
		// its own, "open a bug from this"): picked bare, the TUI says what
		// it wants rather than doing anything, and so does this
		return nil, &WebError{
			Code: WebConflict, Reason: webapi.ConflictNeeds, Needs: string(webapi.ActionNeedsMessage),
			Text: "say what is wrong — your words go with “" + a.label + "”",
		}
	}
	m.clearTransientNotice()
	return m.answerDecisionAt(r, od.d, i, nil), nil
}

// askPicks reads an ask's option ids: one index, or — for a multi-pick
// ask — several, comma-separated.
func askPicks(od *webOpenDecision, option string) (int, map[int]bool, error) {
	ids := strings.Split(option, ",")
	picked := map[int]bool{}
	cursor := -1
	for _, raw := range ids {
		i, ok := od.index[strings.TrimSpace(raw)]
		if !ok || i >= len(od.d.ask.Options) {
			return 0, nil, fmt.Errorf("no option %q on this question", raw)
		}
		if cursor < 0 {
			cursor = i
		}
		picked[i] = true
	}
	if len(picked) > 1 && !od.d.ask.MultiPick {
		return 0, nil, fmt.Errorf("this question takes one answer")
	}
	return cursor, picked, nil
}

// Send is POST /api/sessions/{id}/send: one composer line, routed as enter
// routes it. The route is reported; a line the TUI would hand to its
// menu is not run (route "menu"), and a turn the agent refused because
// it is mid-turn comes back as 409 "busy" with the line.
func (b *Bridge) Send(ctx context.Context, id string, req webapi.SendRequest, person string) (webapi.SendResponse, error) {
	id = string(webID(id))
	text := strings.TrimSpace(req.Text)
	if text == "" {
		return webapi.SendResponse{}, refuse(WebBadRequest, "an empty line sends nothing")
	}
	release, err := b.answerTurn(ctx, id)
	if err != nil {
		return webapi.SendResponse{}, err
	}
	defer release()
	if err := b.checkAgainst(ctx, id, "", req.Against); err != nil {
		return webapi.SendResponse{}, err
	}
	var route webapi.Route
	out, werr := b.intent(ctx, webID(id), webInput{actor: state.PersonActor(person), confirm: req.Confirm},
		func(m *Shell, r sessionRow) (tea.Cmd, error) {
			if err := m.checkAgainstOnLoop(r, "", req.Against); err != nil {
				return nil, err
			}
			decide := func() *threadDecision { return m.openDecision(r) }
			route, _ = m.webLineRoute(r, text, m.classifyThreadLine(r, text, decide))
			var images []engine.AttachmentRef
			if len(req.Attachments) > 0 {
				if route != webapi.RouteSteer && route != webapi.RouteFreeform {
					return nil, refuse(WebBadRequest, "images go with a turn to a running agent, not a "+string(route)+" line")
				}
				if m.engine == nil {
					return nil, refuse(WebUnavailable, m.noAgent(""))
				}
				refs, rerr := m.engine.Attachments().Resolve(req.Attachments)
				if rerr != nil {
					return nil, refuse(WebBadRequest, rerr.Error())
				}
				images = make([]engine.AttachmentRef, len(refs))
				for i, ref := range refs {
					images[i] = engine.AttachmentRef{ID: ref.ID, Name: ref.Name, MediaType: ref.MediaType, Size: ref.Size}
				}
			}
			if route == webapi.RouteMenu {
				return nil, nil
			}
			if why := tooLong(m.threadInput.CharLimit, "that line", text); why != "" {
				return nil, refuse(WebBadRequest, why)
			}
			m.threadInput.SetValue(text)
			m.intent.resetComposer = true
			m.intent.images = images
			return m.routeThreadLine(r, text, decide), nil
		})
	if werr != nil {
		return webapi.SendResponse{}, werr
	}
	if e := out.err(); e != nil {
		return webapi.SendResponse{}, e
	}
	session, werr := b.Session(ctx, id)
	if werr != nil {
		return webapi.SendResponse{}, werr
	}
	return webapi.SendResponse{Route: route, Session: session}, nil
}

// Rewind is POST /api/sessions/{id}/rewind: a freeform conversation taken
// back to before the person's back-th latest message
// (engine.FreeformSession.Rewind — the conversation, never the branch).
// Mid-turn, over an open question, or past the start, it is a 409.
func (b *Bridge) Rewind(ctx context.Context, id string, back int) (webapi.Rewound, error) {
	fid := webID(id)
	var text string
	rerr := engine.ErrNothingToRewind
	if err := b.Do(ctx, func(m *Shell) tea.Cmd {
		if m.engine != nil {
			if ff := m.engine.Freeform(fid); ff != nil {
				text, rerr = ff.Rewind(back)
			}
		}
		return nil
	}); err != nil {
		return webapi.Rewound{}, err
	}
	if rerr != nil {
		return webapi.Rewound{}, refuse(WebConflict, rerr.Error())
	}
	return webapi.Rewound{Text: text}, nil
}

// Unqueue is POST /api/sessions/{id}/queue/{n}/take: a line said to a
// freeform session mid-turn, taken back before the agent hears it
// (engine.FreeformSession.Unqueue). One that has gone already is a 409,
// since the page was showing a queue that has since moved on.
func (b *Bridge) Unqueue(ctx context.Context, id string, n int) (webapi.Unqueued, error) {
	fid := webID(id)
	var text string
	var ok bool
	if err := b.Do(ctx, func(m *Shell) tea.Cmd {
		if m.engine != nil {
			if ff := m.engine.Freeform(fid); ff != nil {
				text, ok = ff.Unqueue(n)
			}
		}
		return nil
	}); err != nil {
		return webapi.Unqueued{}, err
	}
	if !ok {
		return webapi.Unqueued{}, refuse(WebConflict, "that line is no longer waiting: it has gone to the agent")
	}
	return webapi.Unqueued{Text: text}, nil
}

// Action is POST /api/sessions/{id}/actions/{action}: one entry of the
// session's menu, run as the menu runs it, with the request's values
// answering the dialogs it opens. A nil session with no error means the
// action removed the session (delete).
func (b *Bridge) Action(ctx context.Context, id, action string, req webapi.ActionRequest, person string) (*webapi.Session, error) {
	id = string(webID(id))
	in := webInput{
		actor: state.PersonActor(person), message: req.Message, number: req.Number,
		confirm: req.Confirm,
	}
	release, err := b.answerTurn(ctx, id)
	if err != nil {
		return nil, err
	}
	defer release()
	if err := b.checkAgainst(ctx, id, action, req.Against); err != nil {
		return nil, err
	}
	var answered string
	out, werr := b.intent(ctx, webID(id), in, func(m *Shell, r sessionRow) (tea.Cmd, error) {
		if err := m.checkAgainstOnLoop(r, action, req.Against); err != nil {
			return nil, err
		}
		if od := m.webOpenDecision(r); od != nil && req.Against != "" {
			if i := slices.IndexFunc(od.api.Options, func(o webapi.Option) bool { return o.ID == action }); i >= 0 {
				// the action is one of the pinned decision's answers:
				// a second person answering the same stop is told who
				// took it (answeredOrMoved)
				answered = od.api.Options[i].Label
			}
		}
		return m.webAction(r, action, req)
	})
	if werr != nil {
		return nil, werr
	}
	if e := out.err(); e != nil {
		return nil, e
	}
	if answered != "" {
		b.noteAnswer(id, webAnswerRecord{ref: refOf(req.Against), against: req.Against, by: person, label: answered})
	}
	session, werr := b.Session(ctx, id)
	if werr != nil {
		if we, ok := IsWebError(werr); ok && we.Code == WebNotFound && action == "delete" {
			return nil, nil
		}
		return nil, werr
	}
	return &session, nil
}

// needsAgainst reports whether a write must carry the pinned decision's
// token: a composer line (action "") always does while a decision is
// pinned, and so does every action but the decision-independent ones
// (webapi.DecisionIndependentActions) — and one of those too when it is
// also one of the decision's own answers.
func needsAgainst(action string, d *webapi.Decision) bool {
	if d == nil {
		return false
	}
	if action == "" || slices.ContainsFunc(d.Options, func(o webapi.Option) bool {
		return o.ID == action || strings.HasPrefix(o.ID, action+"#")
	}) {
		return true
	}
	return !slices.Contains(webapi.DecisionIndependentActions, action)
}

// unseenDecision is the 409 for a write that carried no revision while
// the session pins a decision it has to be read against: the page has not
// shown it (or shows an older session), so it reads the session again first.
func unseenDecision(id string, d *webapi.Decision) error {
	return &WebError{
		Code: WebConflict, Reason: webapi.ConflictMoved,
		Text: "the session moved since you read it — now " + d.Against.Label + " (" + id + " has a decision waiting; read it before acting)",
	}
}

// checkAgainst refuses a write sent against a pinned decision the session
// has moved past (409 "moved"): the page sends the token it showed, and a
// line or an action meant for that stop is not run at another. A write
// with no token is refused the same way while the session pins a decision,
// unless it is one that does not answer it (needsAgainst); action is the
// menu entry, or "" for a composer line.
func (b *Bridge) checkAgainst(ctx context.Context, id, action, against string) error {
	cur, err := b.Session(ctx, id)
	if err != nil {
		return err
	}
	if against == "" {
		if needsAgainst(action, cur.Decision) {
			return unseenDecision(id, cur.Decision)
		}
		return nil
	}
	if cur.Decision == nil || cur.Decision.Against.Token != against {
		now := "nothing is waiting on you"
		if cur.Decision != nil {
			now = cur.Decision.Against.Label
		}
		return &WebError{Code: WebConflict, Reason: webapi.ConflictMoved, Text: "the session moved since you read it — now " + now}
	}
	return nil
}

// checkAgainstOnLoop is checkAgainst's second half, on the loop itself:
// the stop and its answer set are the ones the page was shown (the
// revision half, a commit, is what checkAgainst read off the loop).
func (m *Shell) checkAgainstOnLoop(r sessionRow, action, against string) error {
	od := m.webOpenDecision(r)
	if against == "" {
		if od != nil && needsAgainst(action, &od.api) {
			return unseenDecision(string(r.F.ID), &od.api)
		}
		return nil
	}
	if od == nil || !strings.HasPrefix(against, od.api.Against.Token) {
		return &WebError{Code: WebConflict, Reason: webapi.ConflictMoved, Text: "the session moved since you read it"}
	}
	return nil
}

// webAction runs one menu entry. It must be on the session's menu right now
// — the same list the TUI's ↑ and "/" offer, which is also what withholds
// a verb from a session something else is driving.
func (m *Shell) webAction(r sessionRow, id string, req webapi.ActionRequest) (tea.Cmd, error) {
	var entry *webapi.Action
	acts := m.webActions(r)
	for i := range acts {
		if acts[i].ID == id {
			entry = &acts[i]
			break
		}
	}
	if entry == nil {
		return nil, refuse(WebConflict, id+" is not offered on "+r.F.Name()+" right now")
	}
	msg := strings.TrimSpace(req.Message)
	m.clearTransientNotice()
	switch id {
	case "model":
		if m.engine == nil {
			return nil, webErr(WebUnavailable, "%s", m.noAgent(" (set a model/provider to enable agents)"))
		}
		if problem := m.checkSessionPick(req.Backend, req.Model); problem != "" || req.Backend == "" {
			if problem == "" {
				problem = "say which agent the session should run on"
			}
			return nil, refuse(WebBadRequest, problem)
		}
		if ff := m.engine.Freeform(r.F.ID); ff != nil && ff.Busy() {
			return nil, &WebError{Code: WebConflict, Reason: webapi.ConflictBusy, Text: engine.ErrSessionBusy.Error()}
		}
		return m.switchSessionModel(r.F.ID, req.Backend, strings.TrimSpace(req.Model)), nil
	case "effort":
		if m.engine == nil {
			return nil, webErr(WebUnavailable, "%s", m.noAgent(" (set a model/provider to enable agents)"))
		}
		b, mod := m.engine.SessionModel(r.F)
		norm, problem := m.checkSessionEffortPick(b, mod, req.Effort)
		if problem != "" {
			return nil, refuse(WebBadRequest, problem)
		}
		if ff := m.engine.Freeform(r.F.ID); ff != nil && ff.Busy() {
			return nil, &WebError{Code: WebConflict, Reason: webapi.ConflictBusy, Text: engine.ErrSessionEffortBusy.Error()}
		}
		return m.switchSessionEffort(r.F.ID, norm), nil
	case "objective":
		if msg == "" {
			return nil, refuse(WebBadRequest, "say what done looks like, or pause, resume, stop or clear")
		}
		return m.objectiveSession(r.F.ID, msg), nil
	case "rename":
		if msg == "" {
			return nil, refuse(WebBadRequest, "give the session a title")
		}
		if m.engine != nil {
			if ff := m.engine.Freeform(r.F.ID); ff != nil && ff.Busy() {
				return nil, &WebError{Code: WebConflict, Reason: webapi.ConflictBusy, Text: "the session is mid-turn; rename it once this turn ends"}
			}
		}
		return m.renameSession(r.F.ID, msg), nil
	case "newbug":
		if msg == "" {
			return nil, &WebError{
				Code: WebConflict, Reason: webapi.ConflictNeeds, Needs: string(webapi.ActionNeedsMessage),
				Text: "say what is wrong — your words go with it",
			}
		}
		return m.deliverWords(r, id, msg), nil
	}
	return m.runSessionAction(sessionAction{id: entry.ID, key: entry.Key, label: entry.Label, why: entry.Detail, danger: entry.Danger}), nil
}
