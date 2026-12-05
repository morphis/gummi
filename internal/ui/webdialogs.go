package ui

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/webapi"
)

// The dialogs a web intent can meet on the way through a TUI flow, and
// how each is answered from a request instead of a keyboard. Every answer
// goes through the dialog's own submit — the same body its enter, y or
// ctrl+s runs — so validation, the follow-up question and the command it
// starts are the dialog's, not a copy of them.

// webAnswer is what answering a dialog did.
type webAnswer struct {
	// cmd is what the dialog's submit started.
	cmd tea.Cmd
	// wait: the dialog cannot be answered yet (a draft is still out);
	// the intent asks again when its next message lands.
	wait bool
	// keep: the dialog stays open (it moved to a second question the
	// request already answered, and closes itself).
	keep bool
	// dismiss: the dialog is not the request's to answer (webInput.land);
	// it is closed unanswered.
	dismiss bool
	// needs names the input the request did not carry; question is what
	// the dialog asked; draft, on a landing, the message it holds; token,
	// on a confirmation, the yes to that question (webConfirmToken).
	needs    webapi.ActionNeeds
	question string
	draft    *string
	token    string
	// option, on a confirmation, names the choice it carries beside its
	// yes (webapi.Error.Option).
	option string
	// refused is the dialog's own refusal of the value it was given.
	refused string
	// newSession is a line the dialog would start a new session with.
	newSession string
}

// webAnswerable is a dialog a web intent can answer.
type webAnswerable interface {
	webAnswer(m *Shell, in *webInput) webAnswer
}

// webConfirmToken is the yes to one question: the dialog that asks it,
// the session it is about and every word of it. The page gets it with the
// question (a 409 "confirm") and sends it back when the person has read
// that question and said yes — so a yes is never given to a question
// nobody was shown: one that reads differently now (a goal that has
// grown a session, a check list that changed, a hand-off that would now
// leave a dependent behind) has another token, and is asked again.
func webConfirmToken(dialog string, session domain.SessionID, question string) string {
	sum := sha256.Sum256([]byte(dialog + "\x00" + string(session) + "\x00" + question))
	return "c" + hex.EncodeToString(sum[:12])
}

// takeConfirm reports whether the request said yes to the question token
// was issued for, and spends that yes: it answers the one dialog it was
// issued for, once. A second confirmation the same flow reaches — even one
// asking the very same words — is asked on its own.
func (in *webInput) takeConfirm(token string) bool {
	fields := strings.Fields(in.confirm)
	i := slices.Index(fields, token)
	if i < 0 {
		return false
	}
	in.confirm = strings.Join(slices.Delete(fields, i, i+1), " ")
	return true
}

// confirmAsk is the answer a confirmation gives a request that did not
// say yes to it: its question, whole, and the token that answers it.
func confirmAsk(dialog string, session domain.SessionID, question string) webAnswer {
	return webAnswer{needs: webapi.ActionNeedsConfirm, question: question, token: webConfirmToken(dialog, session, question)}
}

// A confirm answers yes only when the request carries the yes to its own
// question: the page shows the question the server asked — this one, word
// for word, line breaks and all — and sends back the token it came with.
// A request that did not is told the question. A confirm about another
// session is not the request's at all: the yes the page sent was for its own
// session's question, and taking it as another's would spend or destroy on a
// session nobody looked at.
func (d *confirmDialog) webAnswer(_ *Shell, in *webInput) webAnswer {
	if d.session != "" && d.session != in.session {
		return webAnswer{dismiss: true}
	}
	q := d.question
	detail := d.detail
	if d.webDetail != "" {
		detail = d.webDetail
	}
	if detail = strings.TrimSpace(detail); detail != "" {
		q += "\n" + detail
	}
	if !in.takeConfirm(webConfirmToken(d.id, in.session, q)) {
		return confirmAsk(d.id, in.session, q)
	}
	return webAnswer{cmd: d.onConfirm()}
}

// The budget dialog takes the number.
func (d *envelopeDialog) webAnswer(_ *Shell, in *webInput) webAnswer {
	if in.number == nil {
		return webAnswer{needs: webapi.ActionNeedsNumber, question: "set " + d.session.Name() + "'s budget (dollars; 0 = uncapped)"}
	}
	if *in.number < 0 {
		return webAnswer{refused: "a budget is $0 (uncapped) or more"}
	}
	// the page sends credits, the unit the contract carries; the
	// dialog's own field holds dollars
	if why := tooLong(d.input.CharLimit, "that budget", domain.DollarsInput(*in.number)); why != "" {
		return webAnswer{refused: why}
	}
	d.input.SetValue(domain.DollarsInput(*in.number))
	done, cmd := d.submit()
	switch {
	case done:
		return webAnswer{cmd: cmd}
	case d.problem != "":
		return webAnswer{refused: d.problem}
	}
	return webAnswer{cmd: cmd}
}

// The new-session form a flow opens seeded with a line (the re-entry's "not
// this session's work") goes back to the page, which has its own form.
func (d *sessionForm) webAnswer(_ *Shell, _ *webInput) webAnswer {
	text := strings.TrimSpace(d.Text())
	if text == "" {
		text = " "
	}
	return webAnswer{newSession: text}
}

// tooLong is the refusal for a value longer than the terminal's input
// takes, or "" when it fits. A web request is never cut down to fit: a
// landing message trimmed at its limit, or a budget losing a digit, is a
// different answer from the one the person gave.
func tooLong(limit int, what, value string) string {
	if limit <= 0 || utf8.RuneCountInString(value) <= limit {
		return ""
	}
	return fmt.Sprintf("%s is too long — at most %d characters", what, limit)
}
