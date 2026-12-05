// Package threadfold folds a session's event log into the shape a thread is
// drawn from.
//
// A fold is a pure function of a session's card_events rows (state.SessionEvent,
// as Store.Events returns them, oldest first). A session's own conversation is
// not in its log — it is the live conversation both faces draw — so only two
// things fold: the turns of a retired session's consult, and the history of a
// retired workflow session left in an old database (DESIGN §29.9), which
// reads as plain messages, tool calls and one line per ask, park or pause.
// Its stages, gates, verdicts and checks are not drawn. Nothing here does IO,
// holds state, or knows how anything is drawn.
//
// Two faces read it: the TUI's session thread and the web page's (Items),
// so a page in a browser says what the terminal says about the same
// session.
package threadfold

import "github.com/morphis/gummi/internal/state"

// MessagePayload mirrors the JSON shape of a message or consult row in
// card_events. It lives with the fold rather than in the store because it
// is a reading-side concern; a tool row's payload is the store's own
// state.ToolPayload.
type MessagePayload struct {
	Author  string `json:"author"`
	Content string `json:"content"`
	// By is who typed a user line (state.PersonActor), when a
	// person's name came with it.
	By string `json:"by,omitempty"`
	// Images are the attachments a user turn carried, in order.
	Images []state.AttachmentRef `json:"images,omitempty"`
}
