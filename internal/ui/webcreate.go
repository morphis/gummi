package ui

import (
	"context"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/morphis/gummi/internal/attachment"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/state"
	"github.com/morphis/gummi/internal/webapi"
)

// New sessions from the web face. Both halves are the TUI's own session form
// (cardform.go): GET /api/form reads the choices off a form opened the
// way `n` opens it, and POST /api/sessions fills one in and submits it — so
// the form's validation, its result and the shell's follow-up (createCard,
// cardCreated: the session starting at once) are the
// ones the terminal runs, not a second copy.

// webKindValue is a session type as the form's kind choice names it.
func webKindValue(ct domain.SessionType) string { return string(ct.Kind) }

// WebForm is GET /api/form: the new-session form's choices.
func (m *Shell) WebForm() webapi.Form {
	f := webapi.Form{
		Kinds:    make([]webapi.Choice, 0, 1),
		Envelope: m.envelopePrefill(),
		Models:   m.webSessionModels(),
	}
	// The form makes a session, the one kind there is to make.
	ct := domain.SessionType{Kind: domain.KindFreeform}
	f.Kinds = append(f.Kinds, webapi.Choice{Value: webKindValue(ct), Label: ct.Name(), Detail: firstLineOf(sessionPlaceholder)})
	return f
}

func firstLineOf(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}

// Form is GET /api/form: WebForm's choices, with each installed agent's
// model list replaced by the merged view (SessionModelChoices) — the
// agent's own catalog where it can say one,. The merge asks a backend and possibly runs its CLI, so it
// happens here, off the loop; WebForm built the same rows inline from
// SessionSuggestions alone.
func (b *Bridge) Form(ctx context.Context) (webapi.Form, error) {
	var f webapi.Form
	if err := b.Do(ctx, func(m *Shell) tea.Cmd {
		f = m.WebForm()
		return nil
	}); err != nil {
		return webapi.Form{}, err
	}
	mergeSessionCatalog(ctx, b.shell.engine, &f.Models)
	return f, nil
}

// webFill sets the form's rows from a request, refusing a value no row
// offers — the same set the form's own cycling can reach.
func (m *Shell) webFill(d *sessionForm, req webapi.CreateSessionRequest) string {
	if req.Backend != "" || strings.TrimSpace(req.Model) != "" {
		if problem := m.checkSessionPick(req.Backend, req.Model); problem != "" {
			return problem
		}
		d.sessionBackend, d.sessionModel = req.Backend, strings.TrimSpace(req.Model)
	}
	text := strings.TrimSpace(req.Title)
	var body []string
	if s := strings.TrimSpace(req.Description); s != "" {
		body = append(body, s)
	}
	if len(req.Attachments) > 0 {
		if m.engine == nil {
			return m.noAgent(" (attachments need the workspace's store)")
		}
		refs, err := m.engine.Attachments().Resolve(req.Attachments)
		if err != nil {
			return err.Error()
		}
		for _, ref := range refs {
			body = append(body, attachment.Link(ref))
		}
	}
	if len(body) > 0 {
		text += "\n\n" + strings.Join(body, "\n\n")
	}
	if why := tooLong(d.text.CharLimit, "the session's text", text); why != "" {
		return why
	}
	d.text.SetValue(text)
	if name := strings.TrimSpace(req.Name); name != "" {
		if why := tooLong(d.name.CharLimit, "the session's name", name); why != "" {
			return why
		}
		d.name.SetValue(name)
	}
	if req.Envelope != nil {
		if why := tooLong(d.env.CharLimit, "that budget", domain.DollarsInput(*req.Envelope)); why != "" {
			return why
		}
		d.env.SetValue(domain.DollarsInput(*req.Envelope))
	}
	return ""
}

// CreateCard is POST /api/sessions: the new-session form, filled in and
// submitted as its Create button submits it. It answers the new session.
func (b *Bridge) CreateSession(ctx context.Context, req webapi.CreateSessionRequest, person string) (webapi.Session, error) {
	if req.Kind != "" && req.Kind != string(domain.KindFreeform) {
		// the workflow kinds are retired: a session is the session there is
		return webapi.Session{}, refuse(WebBadRequest, "no session kind "+strconv.Quote(req.Kind)+" — only sessions are made now")
	}
	// A session is started from its first message, the way a person
	// starts a conversation, and takes its title from that message's first
	// line (domain.SplitFreeform) — the draft has no title field to fill.
	if strings.TrimSpace(req.Title) == "" && strings.TrimSpace(req.Description) == "" {
		return webapi.Session{}, refuse(WebBadRequest, "a session needs a title")
	}
	in := webInput{actor: state.PersonActor(person)}
	out, werr := b.intent(ctx, "", in, func(m *Shell, _ sessionRow) (tea.Cmd, error) {
		d := m.openSessionForm()
		if problem := m.webFill(d, req); problem != "" {
			return nil, refuse(WebBadRequest, problem)
		}
		done, cmd := d.submit()
		if !done {
			return nil, refuse(WebBadRequest, d.errText)
		}
		return cmd, nil
	})
	if werr != nil {
		return webapi.Session{}, werr
	}
	if out.created == "" {
		if e := out.err(); e != nil {
			return webapi.Session{}, e
		}
		return webapi.Session{}, refuse(WebConflict, "the session was not created")
	}
	return b.Session(ctx, string(out.created))
}
