package engine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/domain"
)

// mcpNonce returns a short random hex string distinguishing one unix-socket
// bind from another: every endpoint in this package names its socket after
// the caller it serves, and a caller can rebind (an idle timeout respawning
// a consult backend) while the old socket is still on disk. Falls back to a
// timestamp if the system random source is somehow unavailable: any
// distinguishing value is enough here, this is not security-sensitive, and
// a bind that still collides just fails loudly (Listen returns an error)
// rather than corrupting anything.
func mcpNonce() string {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

// resolveFeature resolves a session tool's "id" argument to a stored feature:
// a number, a canonical id or an external ref, as the store reads a typed
// session name (ResolveFeature) — the reading cmd/gummi's verbs use too.
func (e *Engine) resolveSession(ctx context.Context, idOrRef string) (domain.Session, error) {
	return e.cfg.Store.ResolveSession(ctx, idOrRef)
}

// cardIDArgs is the {"id": "..."} argument shape the session read handlers
// below take. A consult session never lets a caller fill it: its tool
// schemas carry no id, and dispatchConsultTool forces the bound session's in.
type sessionIDArgs struct {
	ID string `json:"id"`
}

// cardStatusItem is card_status's JSON object result.
type sessionStatusItem struct {
	ID           string  `json:"id"`
	Kind         string  `json:"kind"`
	Title        string  `json:"title"`
	Stage        string  `json:"stage"`
	SpendCredits float64 `json:"spend_credits"`
	Envelope     int     `json:"envelope"`
	Verified     bool    `json:"verified"`
	// Ending is how the session left gummi: "landed" or "handed_off",
	// or empty while it is still open — the same word every
	// other surface uses. It replaces the `done`/`handed_off` pair, which
	// took two booleans to name one fact.
	// "is the session closed" is stage == "done".
	Ending domain.Ending `json:"ending,omitempty"`
}

// cardStatus answers card_status: a JSON snapshot of the session's stage and
// spend.
func (e *Engine) sessionStatus(ctx context.Context, args json.RawMessage) (string, error) {
	var a sessionIDArgs
	if err := json.Unmarshal(args, &a); err != nil || a.ID == "" {
		return "", fmt.Errorf("card_status: id is required")
	}
	f, err := e.resolveSession(ctx, a.ID)
	if err != nil {
		return "", err
	}
	kind := f.Kind
	if kind == "" {
		kind = domain.KindFeature
	}
	item := sessionStatusItem{
		ID: string(f.ID), Kind: string(kind), Title: f.Title, Stage: string(f.Stage),
		SpendCredits: f.Spend.Credits, Envelope: f.Budget.Envelope,
		Verified: !f.VerifiedAt.IsZero(),
		Ending:   f.Ending(false),
	}
	b, err := json.Marshal(item)
	return string(b), err
}

const (
	boundInfoToolName = "session_info"
)

// consultTools is the fixed, read-only tool set a session's ConsultSession
// advertises: what card_status answers, but with no "id"
// parameter at all — the schema itself is what keeps a consult session from
// ever answering about a different session than the one it is bound to (a
// cross-session consult is out of scope), rather than a runtime check that
// could be gotten around by an argument the model is never even offered.
func consultTools() []agent.ToolDef {
	return []agent.ToolDef{consultStatusTool()}
}

func consultStatusTool() agent.ToolDef {
	return agent.ToolDef{
		Name: boundInfoToolName,
		Description: "Read-only snapshot of this session: stage, spend/budget and " +
			"verified/done flags. Returns a JSON object. Always answers for the one session " +
			"this conversation is bound to — there is no id to name a different one.",
		Parameters: map[string]any{"type": "object", "properties": map[string]any{}},
	}
}

// dispatchConsultTool routes a ConsultSession's read-only tool
// calls, forcing the bound session's id in as the argument the zero-parameter
// schema never lets the model supply — the handlers above answer for the
// bound session no matter what (or nothing) the model's own args carried.
func (e *Engine) dispatchConsultTool(ctx context.Context, id domain.SessionID, name string, _ json.RawMessage) (string, error) {
	forced, err := json.Marshal(sessionIDArgs{ID: string(id)})
	if err != nil {
		return "", err
	}
	switch name {
	case boundInfoToolName:
		return e.sessionStatus(ctx, forced)
	default:
		return "", fmt.Errorf("unknown tool %q", name)
	}
}
