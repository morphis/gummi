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

// New cards from the web face. Both halves are the TUI's own card form
// (cardform.go): GET /api/form reads the choices off a form opened the
// way `n` opens it, and POST /api/cards fills one in and submits it — so
// the form's validation, its result and the shell's follow-up (createCard,
// cardCreated: the session starting at once) are the
// ones the terminal runs, not a second copy.

// webKindValue is a card type as the form's kind choice names it.
func webKindValue(ct domain.CardType) string { return string(ct.Kind) }

// WebForm is GET /api/form: the new-card form's choices.
func (m *Shell) WebForm() webapi.Form {
	f := webapi.Form{
		Kinds:    make([]webapi.Choice, 0, 1),
		Envelope: m.envelopePrefill(),
		Sessions: m.webSessionModels(),
	}
	// The form makes a session, the one kind there is to make.
	ct := domain.CardType{Kind: domain.KindFreeform}
	f.Kinds = append(f.Kinds, webapi.Choice{Value: webKindValue(ct), Label: ct.Name(), Detail: firstLineOf(cardPlaceholder)})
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
	mergeSessionCatalog(ctx, b.shell.engine, &f.Sessions)
	return f, nil
}

// webFill sets the form's rows from a request, refusing a value no row
// offers — the same set the form's own cycling can reach.
func (m *Shell) webFill(d *cardForm, req webapi.CreateCardRequest) string {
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
	if why := tooLong(d.text.CharLimit, "the card's text", text); why != "" {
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

// CreateCard is POST /api/cards: the new-card form, filled in and
// submitted as its Create button submits it. It answers the new card.
func (b *Bridge) CreateCard(ctx context.Context, req webapi.CreateCardRequest, person string) (webapi.Card, error) {
	if req.Kind != "" && req.Kind != string(domain.KindFreeform) {
		// the workflow kinds are retired: a session is the card there is
		return webapi.Card{}, refuse(WebBadRequest, "no card kind "+strconv.Quote(req.Kind)+" — only sessions are made now")
	}
	// A session is started from its first message, the way a person
	// starts a conversation, and takes its title from that message's first
	// line (domain.SplitFreeform) — the draft has no title field to fill.
	if strings.TrimSpace(req.Title) == "" && strings.TrimSpace(req.Description) == "" {
		return webapi.Card{}, refuse(WebBadRequest, "a card needs a title")
	}
	in := webInput{actor: state.PersonActor(person)}
	out, werr := b.intent(ctx, "", in, func(m *Shell, _ featureRow) (tea.Cmd, error) {
		d := m.openCardForm()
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
		return webapi.Card{}, werr
	}
	if out.created == "" {
		if e := out.err(); e != nil {
			return webapi.Card{}, e
		}
		return webapi.Card{}, refuse(WebConflict, "the card was not created")
	}
	return b.Card(ctx, string(out.created))
}
