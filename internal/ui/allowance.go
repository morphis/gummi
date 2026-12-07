package ui

import (
	"context"

	tea "charm.land/bubbletea/v2"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/webapi"
)

// toggleSessionStarter gives an agent its standing allowance to start
// sessions, or takes it back (DESIGN §29): the session menu's row on an
// agent, the same switch the web page's action flips.
func (m *Shell) toggleSessionStarter(f domain.Session) tea.Cmd {
	if m.remote != nil {
		msg := f.Name() + " may start sessions now"
		if r, ok := m.rowByID(f.ID); ok && r.MayStartSessions {
			msg = f.Name() + " may no longer start sessions"
		}
		return m.remoteRunAction(f.ID, allowSessionsID, webapi.ActionRequest{}, msg)
	}
	if m.engine == nil {
		m.notice = noticeMsg{text: f.Name() + ": no agent engine to carry the allowance", isErr: true}
		return nil
	}
	eng := m.engine
	return func() tea.Msg {
		ctx := context.Background()
		allow := !eng.MayStartSessions(ctx, f.ID)
		if err := eng.SetMayStartSessions(ctx, f.ID, allow); err != nil {
			return noticeMsg{text: f.Name() + ": " + sanitize(err.Error()), isErr: true}
		}
		if allow {
			return noticeMsg{text: f.Name() + " may start sessions now", reload: true}
		}
		return noticeMsg{text: f.Name() + " may no longer start sessions", reload: true}
	}
}
