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
	"github.com/morphis/gummi/internal/worktree"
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

// resolveFeature resolves a card tool's "id" argument to a stored feature:
// a number, a canonical id or an external ref, as the store reads a typed
// card name (ResolveFeature) — the reading cmd/gummi's verbs use too.
func (e *Engine) resolveFeature(ctx context.Context, idOrRef string) (domain.Feature, error) {
	return e.cfg.Store.ResolveFeature(ctx, idOrRef)
}

// workspaceBranchState collapses the worktree pool's branch queries into
// one word, exactly like cmd/gummi/status.go's branchState (unreachable
// from here for the same package-main reason resolveFeature is). A nil
// pool (an engine wired without one, e.g. a bare unit test) reads as
// "none" rather than panicking.
func workspaceBranchState(ctx context.Context, pool *worktree.Pool, f *domain.Feature) string {
	if pool == nil {
		return "none"
	}
	exists, err := pool.BranchExists(ctx, f)
	if err != nil || !exists {
		return "none"
	}
	return "created"
}

// cardIDArgs is the {"id": "..."} argument shape the card read handlers
// below take. A consult session never lets a caller fill it: its tool
// schemas carry no id, and dispatchConsultTool forces the bound card's in.
type cardIDArgs struct {
	ID string `json:"id"`
}

// cardStatusItem is card_status's JSON object result.
type cardStatusItem struct {
	ID           string  `json:"id"`
	Kind         string  `json:"kind"`
	Title        string  `json:"title"`
	Stage        string  `json:"stage"`
	Branch       string  `json:"branch"`
	BranchState  string  `json:"branch_state"`
	SpendCredits float64 `json:"spend_credits"`
	Envelope     int     `json:"envelope"`
	Verified     bool    `json:"verified"`
	// Ending is how the card left gummi: "landed" or "handed_off",
	// or empty while it is still open — the same word every
	// other surface uses. It replaces the `done`/`handed_off` pair, which
	// took two booleans to name one fact.
	// "is the card closed" is stage == "done".
	Ending domain.Ending `json:"ending,omitempty"`
}

// cardStatus answers card_status: a JSON snapshot of the card's stage, branch,
// spend and open diff comments.
func (e *Engine) cardStatus(ctx context.Context, args json.RawMessage) (string, error) {
	var a cardIDArgs
	if err := json.Unmarshal(args, &a); err != nil || a.ID == "" {
		return "", fmt.Errorf("card_status: id is required")
	}
	f, err := e.resolveFeature(ctx, a.ID)
	if err != nil {
		return "", err
	}
	kind := f.Kind
	if kind == "" {
		kind = domain.KindFeature
	}
	bs := workspaceBranchState(ctx, e.pool, &f)
	item := cardStatusItem{
		ID: string(f.ID), Kind: string(kind), Title: f.Title, Stage: string(f.Stage),
		Branch: f.BranchName(), BranchState: bs,
		SpendCredits: f.Spend.Credits, Envelope: f.Budget.Envelope,
		Verified: !f.VerifiedAt.IsZero(),
		Ending:   f.Ending(false),
	}
	b, err := json.Marshal(item)
	return string(b), err
}

const (
	cardStatusToolName = "card_status"
)

// consultTools is the fixed, read-only tool set a card's ConsultSession
// advertises: what card_status answers, but with no "id"
// parameter at all — the schema itself is what keeps a consult session from
// ever answering about a different card than the one it is bound to (a
// cross-card consult is out of scope), rather than a runtime check that
// could be gotten around by an argument the model is never even offered.
func consultTools() []agent.ToolDef {
	return []agent.ToolDef{consultStatusTool()}
}

func consultStatusTool() agent.ToolDef {
	return agent.ToolDef{
		Name: cardStatusToolName,
		Description: "Read-only snapshot of this card: stage, branch state, spend/budget and " +
			"verified/done flags. Returns a JSON object. Always answers for the one card " +
			"this conversation is bound to — there is no id to name a different one.",
		Parameters: map[string]any{"type": "object", "properties": map[string]any{}},
	}
}

// dispatchConsultTool routes a ConsultSession's read-only tool
// calls, forcing the bound card's id in as the argument the zero-parameter
// schema never lets the model supply — the handlers above answer for the
// bound card no matter what (or nothing) the model's own args carried.
func (e *Engine) dispatchConsultTool(ctx context.Context, id domain.FeatureID, name string, _ json.RawMessage) (string, error) {
	forced, err := json.Marshal(cardIDArgs{ID: string(id)})
	if err != nil {
		return "", err
	}
	switch name {
	case cardStatusToolName:
		return e.cardStatus(ctx, forced)
	default:
		return "", fmt.Errorf("unknown tool %q", name)
	}
}
