package threadfold

import "github.com/morphis/gummi/internal/state"

// AskedBy names who answered an ask. By is what the caller stated
// outright and is what this trusts; Actor is the older field, inferred
// from the session's stored mode, and stands in only for rows written
// before By existed (AskPayload's own doc comment).
func AskedBy(p state.AskPayload) string {
	if p.By != "" {
		return p.By
	}
	return p.Actor
}
