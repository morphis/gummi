// Package agent is gummi's adapter layer over concrete coding agents.
// The interfaces (DESIGN §4.1) hide whether a session is backed by the
// GitHub Copilot SDK, a future opencode server, or the in-process fake
// used by tests. gummi's orchestrator speaks only this vocabulary.
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
)

// Role is a named capability slot a profile maps to a concrete model.
type Role string

const (
	RoleArchitect   Role = "architect"
	RoleImplementer Role = "implementer"
	RoleReviewer    Role = "reviewer"
	RoleScribe      Role = "scribe"
	// RoleHelper attributes a backend's internal side-model spend (a
	// title/summary call the CLI makes on its own model) in the per-stage
	// breakdown, keeping it out of the working role's row.
	RoleHelper Role = "helper"
	// RolePlanner is a workflow's planner step (DESIGN §25.4), which may
	// revise the run's remaining steps. It is
	// not a stage role, and a profile need not declare it: an undeclared
	// planner falls back to the architect's backend and model.
	RolePlanner Role = "planner"
	// RoleAuditor judges a freeform session's turn against its objective
	// (domain.Objective): a tool-less one-shot that answers CONTINUE, MET
	// or STUCK. Not a stage role, and a profile need not declare it: an
	// undeclared auditor falls back to the scribe, the profile's cheap
	// model, and failing that to the session's own.
	RoleAuditor Role = "auditor"
	// RoleTriage reads a session's first request and says whether it is
	// work for one of the workspace's workflow recipes (engine/triage.go):
	// a tool-less one-shot. Not a stage role, and a profile need not
	// declare it: an undeclared triage falls back to the scout, then the
	// scribe, then the session's own model.
	RoleTriage Role = "triage"
)

// ToolDef declares a gummi-owned client tool exposed to the agent's
// model. The adapter surfaces each invocation as EventClientToolCall
// and blocks that call until the orchestrator answers via ToolResolver
// — the mechanism behind ask_user (a blocked call costs no tokens).
type ToolDef struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	// Parameters is the tool's JSON Schema (a plain map, adapter-agnostic).
	Parameters map[string]any `json:"parameters,omitempty"`
}

// ToolCall is one in-flight client-tool invocation awaiting Resolve.
type ToolCall struct {
	ID   string
	Name string
	Args json.RawMessage
}

// ToolResolver is implemented by sessions that support client tools:
// Resolve completes the call surfaced as EventClientToolCall, feeding
// result back to the model as the tool's output.
type ToolResolver interface {
	Resolve(ctx context.Context, callID, result string) error
}

// Identified is implemented by sessions whose backend assigns a durable
// session id — e.g. the Copilot CLI, which keeps a full event log under
// ~/.copilot/session-state/<id>/. The orchestrator surfaces the id so
// the user can find that log after the session is gone.
type Identified interface {
	SessionID() string
}

// OSProcess is implemented by sessions backed by a real, independently
// supervisable OS process. Pid returns that process's pid — which, because
// every such adapter spawns with Setpgid: true and no explicit Pgid, is also
// that process's own process-group id, so a caller holding it can send the
// whole group a kill (catching any same-group child the process spawned,
// e.g. claude's own `gummi __mcp` tool child). A 0 result means no process is
// currently backing the session (not yet started, or already reaped).
type OSProcess interface {
	Pid() int
}

// SessionOpts configures one agent session.
type SessionOpts struct {
	// WorkDir is the agent's cwd: the workspace root.
	WorkDir string
	// Role labels the session for the orchestrator and logs.
	Role Role
	// Model is the concrete model id, e.g. "gpt-5", "claude-sonnet-4.5".
	// The adapter routes it through whatever native provider config it
	// owns (Copilot's session, Claude Code's env, opencode's auth, the
	// headless child's own config).
	Model string
	// Effort is the reasoning effort level for Model (e.g. "low", "medium",
	// "high", "xhigh", "max"). Empty leaves the model's own default in force.
	// Adapters without Capabilities.Effort ignore it.
	Effort string
	// SystemHints are stage instructions appended to the agent's
	// system prompt (spec path, dev-guide, budget notes).
	SystemHints []string
	// MaxCredits caps session spend (Copilot credits, 1 = $0.01); 0
	// means uncapped. Enforced by the adapter as a backstop.
	MaxCredits float64
	// Tools are gummi-owned client tools (ignored by adapters without
	// the ClientTools capability; the orchestrator gates on it).
	Tools []ToolDef
	// OutputTokenMax, when >0, sets the per-step output-token cap.
	// Only the opencode adapter honors it (exported as
	// OPENCODE_EXPERIMENTAL_OUTPUT_TOKEN_MAX); other backends ignore it.
	OutputTokenMax int
	// DisableSubagents, when true, denies the backend's own internal
	// subagent-spawning tools (e.g. opencode's task/subagent) so swarm
	// and teamwork workers cannot multiply LLM concurrency behind the
	// coordinator's back.
	DisableSubagents bool
	// MCPSockPath is the absolute unix socket path of the session's
	// inbound MCP endpoint, stamped by the engine when the backend's
	// Capabilities().ClientTools is false so the child can serve gummi's
	// tools via `gummi __mcp`. Adapters that do not know how to consume it
	// (all real ones, until a transport consumer lands) ignore it.
	MCPSockPath string
	// GummiSessionID is the feature this session serves, as a plain string. The
	// engine stringifies it from domain.GummiSessionID at construction so this
	// package stays free of a domain import. Adapters that do not need it
	// ignore it.
	GummiSessionID string
	// ExtraReadAllows are absolute file paths the session is allowed to
	// read outside WorkDir. Adapters without a per-file allowlist (or
	// without a cage of any kind) ignore it.
	ExtraReadAllows []string
	// ScratchDir is the session's own directory for throwaway files, outside
	// WorkDir on purpose, so throwaway files never land in the workspace.
	// The session's hints send it there, so a cage
	// that denies it turns a followed instruction into a refused call.
	// Adapters with a path cage let the session read and write it;
	// adapters without one ignore it.
	ScratchDir string
	// WriteDirs are further directories outside WorkDir the session must
	// be able to write. The engine sets none since workflow runs were
	// retired (a step's run directory was the one use). Adapters with a path cage open
	// each to every file tool, as they do ScratchDir (claude --add-dir,
	// opencode's edit and write rules); adapters confined to their working
	// directory alone (WriteCageCwd) cage nothing, so they ignore it.
	WriteDirs []string
	// ImageSink stores image bytes a backend produced and returns the
	// markdown that shows them (empty when it could not). Nil means the
	// session has nowhere to keep them, and an image block is dropped.
	ImageSink func(data []byte, name string) string
	// SkillDirs are the workspace skill pack's skill directories that
	// reach this session (DESIGN §23.2): absolute, one per skill, from a
	// revision materialized for the session's life. Adapters without
	// Capabilities().SkillDirs ignore it.
	SkillDirs []string
	// ReadOnly marks a session that must never mutate the workspace:
	// triage, the objective auditor, the curator.
	// The adapter enforces it structurally — stripping every mutating
	// tool — so no setting can re-arm write access. Backends without ReadOnlyEnforce in
	// their Capabilities must refuse a ReadOnly session rather than run
	// it read-write; the engine also gates on the capability before
	// constructing one.
	ReadOnly bool
	// Watch marks a session that outlives its turns — a freeform session's —
	// and so may start work that reports after the turn ends: the
	// backend's own watch (Capabilities.NativeWatch) and backgrounded
	// commands. A stage session leaves it false: the engine closes it at
	// idle, which would kill such work with its result unread, so an
	// adapter keeps those tools away from it.
	Watch bool
	// ResumePath, when non-empty, is the absolute filesystem path an adapter
	// uses for its DURABLE conversation transcript — stamped by the engine,
	// meaningful only to adapters that know what to do with it, ignored by
	// every other adapter. When empty, an adapter that supports resume falls
	// back to its previous in-process-only behavior.
	ResumePath string
	// ResumeID, when non-empty, is the backend's OWN conversation id for a
	// session this one continues — the id an Identified adapter reported
	// earlier, handed back so the backend can pick the conversation up
	// where it stopped instead of opening a blank one.
	//
	// It is distinct from ResumePath, which names a file gummi controls;
	// this names a conversation the backend controls. It is also not a
	// request to replay a stage: the engine passes it only where the
	// in-process session is itself a continuation (a re-attach carrying
	// the prior transcript), never for a fresh stage run. Adapters that
	// cannot continue a conversation, or that cannot confirm this one
	// still exists, ignore it and open fresh — a resume is an optimization
	// and must never be a way for a session to fail to start.
	ResumeID string
}

// Agent creates sessions and reports what its backend can do.
type Agent interface {
	// Name identifies the backend for status displays ("copilot",
	// "opencode", the headless command's basename).
	Name() string
	// NewSession starts a session in opts.WorkDir with a role config.
	NewSession(ctx context.Context, opts SessionOpts) (Session, error)
	// Capabilities reports optional features (resume, usage events, …)
	// so callers can degrade gracefully.
	Capabilities() Capabilities
	// CreditRate returns this adapter's token→credit rate for model, in
	// credits per 1k tokens. Zero means "engine, use your default / trust
	// this adapter's native metering": Copilot self-reports credits, so it
	// returns 0; the Claude Code CLI reports USD directly, so it too returns
	// 0. Adapters that route to a rate-less endpoint (headless pointed at a
	// local llama.cpp) return the operator-configured rate so budget math
	// prices non-native traffic correctly against the same credit envelope.
	CreditRate(model string) float64
	// Close releases any backend process the agent owns.
	Close() error
}

// Capabilities advertises optional adapter features.
type Capabilities struct {
	Resume      bool // session resume across restarts
	UsageEvents bool // per-turn usage/credit events
	Interrupt   bool // mid-turn interruption
	// ClientTools reports native support for SessionOpts.Tools: the
	// session surfaces invocations as EventClientToolCall and implements
	// ToolResolver. Adapters without it fall back to a prompt convention.
	ClientTools bool
	// MCPTools reports that the adapter reaches gummi's tools via the MCP
	// endpoint at SessionOpts.MCPSockPath, not via SessionOpts.Tools.
	// Distinct from ClientTools so callers that do not bind an MCP endpoint
	// (transient sessions) still fall back to the prompt convention.
	MCPTools bool
	// ReadOnlyEnforce reports that the backend can structurally strip its
	// native write tools for a ReadOnly session (SessionOpts.ReadOnly), so
	// the read-only guarantee does not depend on any operator setting. Backends without it must refuse a ReadOnly session rather
	// than silently run read-write.
	ReadOnlyEnforce bool
	// WriteCage reports how far the backend confines its own file writes
	// to SessionOpts.WorkDir. It is what an operator needs before routing
	// a role at a backend: a role's write discipline is the backend's
	// to keep, and the two tiers below are not the same guarantee.
	WriteCage WriteCage
	// SkillDirs reports that the adapter honors SessionOpts.SkillDirs: it
	// can point the backend at skill directories outside WorkDir, in
	// addition to what it discovers itself. copilot takes an SDK field,
	// opencode a config key, claude a generated plugin
	// (claude_skills.go) and antigravity a copied .agents/skills in an
	// extra workspace directory (agySkillsDir). The pack reaches these
	// four only (DESIGN §23.2); the others run sessions without it.
	SkillDirs bool
	// SkillNamespace reports that the backend names the pack's skills
	// apart from the person's own by itself: claude's plugin calls them
	// gummi-skills:<name>. A backend without it is handed skills renamed
	// gummi-<name> (skillpack.Prefixed), since copilot and opencode let a
	// handed skill win over a person's skill of the same name.
	SkillNamespace bool
	// Images reports that the backend can take images natively with a
	// turn — the session implements ImageSender and SendTurn actually
	// reaches the model as multimodal input, not just a path the agent
	// might choose to open. True for claude, copilot and opencode; false
	// for headless (its line protocol has no image input).
	Images bool
	// NativeWatch reports that the backend has a tool of its own for
	// watching a command run on outside its turns — Claude Code's Monitor.
	// A freeform session offers gummi's watch tool to every backend that
	// does not.
	NativeWatch bool
	// Compact reports that a "/compact" line compacts the conversation:
	// Claude Code reads it off the user line itself, and opencode's
	// session is a Compactor. A freeform session offers /compact where
	// this is true.
	Compact bool
	// Effort reports that the backend accepts SessionOpts.Effort to control
	// the selected model's reasoning effort (claude --effort, copilot
	// ReasoningEffort, codex turn/start effort, antigravity thought_level,
	// opencode variant).
	Effort bool
}

// WriteCage is the confinement a backend applies to its file-writing
// tools. It describes tools only. NO backend confines shell commands: a
// bash policy is command-string based, not path based, so a real shell
// cage needs process-level confinement, which gummi does not do (the
// decision is recorded at internal/agent/opencode_config.go and in
// DESIGN §4.4). Nothing backstops what slips through: a role whose cage
// is weaker than WriteCagePaths is trusted, not contained.
type WriteCage string

const (
	// WriteCagePaths: the backend's file-writing tools are confined to
	// WorkDir by path, so a write naming somewhere else is refused by the
	// backend itself rather than by the model's cooperation.
	WriteCagePaths WriteCage = "paths"
	// WriteCageCwd: gummi starts the backend in WorkDir and nothing more.
	// Its tools may name any path they like, and nothing notices.
	WriteCageCwd WriteCage = "cwd"
)

// Describe renders the tier for an operator-facing report.
func (c WriteCage) Describe() string {
	switch c {
	case WriteCagePaths:
		return "file tools caged to the workspace"
	case WriteCageCwd:
		return "started in the workspace, file tools uncaged"
	}
	return "unknown"
}

// ErrBusy is Send's refusal when the backend is still streaming the
// previous turn — including the case where that turn is blocked inside a
// gummi client tool waiting on a human (ask_user). It says "not now",
// never "this session is broken": callers must keep the line and offer it
// again rather than treat it as a run failure. Engine.deliverTurn used to
// route every Send error through failRun, which turned a user typing a
// second thought while the spinner was up into a dead stage.
var ErrBusy = errors.New("a turn is already in progress")

// RunFailure is a session's terminal error when its backend genuinely
// failed a turn — a non-zero exit, a process that died mid-session, a
// structured error the backend reported itself — as opposed to ErrBusy's
// refusal. It exists because "opencode run failed: exit status 1" is the
// whole of what Go's exec package hands back on its own: a process's exit
// code says THAT it failed, never why, and why is almost always sitting
// in the backend's own stderr (or, for a CLI that is not authenticated or
// not on PATH, in plain text ahead of any JSON on stdout). Every adapter
// used to fold whatever it had into one fmt.Errorf string — readable
// once, on a screen wide enough, but not a shape a caller could act on:
// the engine persists it verbatim and the UI renders it under a session's
// ✗, and neither could single out "here is the diagnosis" from "here is
// the verb that failed" without re-parsing a sentence no adapter promised
// to keep stable.
//
// Diagnostic is the bounded, sanitized tail of whatever the backend
// itself produced — captured at the source via capWriter (a fixed-size
// ring for a long-lived child's stderr) or boundTail (applied to a
// single turn's captured output before this is constructed) — never the
// full, unbounded stream. It may be empty: a backend that failed
// silently (no stderr, a clean non-zero exit) leaves nothing to show, and
// Error() falls back to Err's own message in that case, matching every
// adapter's previous behavior.
//
// FirstTurn marks a failure on the session's first turn: no prior turn
// on this session ever reached a clean idle. It is the signal a caller
// needs to tell "this backend is probably misconfigured" (bad auth, a
// broken profile, an unreachable endpoint — the failure mode a brand
// new user hits first) from "this backend broke mid-task", and to offer
// `gummi doctor` — the one place gummi actually explains a broken
// backend (it checks auth, the profile, and per-role reachability) —
// instead of just "try again", which fails the identical way for the
// identical reason.
//
// A caller that wants to render the diagnosis on its own terms — the
// engine's failRun, then the UI under a session's ✗ — should
// errors.As for *RunFailure and read Diagnostic/FirstTurn directly
// rather than parsing them back out of a string. A caller that only
// wants the traditional one-line summary can still call Error().
type RunFailure struct {
	// Backend names the adapter ("opencode", "claude",
	// "copilot", the headless command's basename) for Error()'s prefix.
	Backend string
	// Diagnostic is the bounded, sanitized detail captured from the
	// backend — its stderr tail, or a structured error message the
	// backend reported natively. Empty when the backend gave gummi
	// nothing to show.
	Diagnostic string
	// FirstTurn is true when no turn on this session ever reached a
	// clean idle before this one failed.
	FirstTurn bool
	// Err is the underlying failure Unwrap exposes — an *exec.ExitError,
	// a scan error, or an SDK-reported error — so errors.As/errors.Is
	// still reach it through a RunFailure.
	Err error
}

func (e *RunFailure) Error() string {
	detail := e.Diagnostic
	if detail == "" && e.Err != nil {
		detail = e.Err.Error()
	}
	if detail == "" {
		detail = "no diagnostics"
	}
	return fmt.Sprintf("%s run failed: %s", e.Backend, detail)
}

func (e *RunFailure) Unwrap() error { return e.Err }

// Session is one live agent conversation bound to a feature + stage.
type Session interface {
	// Send delivers a user/orchestrator turn. It returns when the turn
	// has been accepted, not when the agent is done; watch Events for
	// completion. A backend that cannot accept a turn yet returns a
	// error wrapping ErrBusy — a refusal, not a failure.
	Send(ctx context.Context, msg string) error
	// Events streams the agent's activity. The channel closes when the
	// session closes.
	Events() <-chan Event
	// Interrupt aborts the in-flight turn.
	Interrupt(ctx context.Context) error
	// Close ends the session and releases its resources.
	Close() error
}

// ErrSteerUnsupported reports that a session cannot soft-steer an in-flight
// turn (for example, the backend lacks mid-turn steering or no turn is
// currently active). Callers fall back to SendTurn or Interrupt.
var ErrSteerUnsupported = errors.New("soft mid-turn steering unsupported")

// Steerer is implemented by sessions whose backend can inject a steering
// message into an in-flight turn (at the next step/model-call boundary)
// without aborting an active tool execution. CanSoftSteer reports whether
// this live session currently supports soft steering (for example,
// opencode 2.x does while 1.x does not). Steer returns nil once the
// backend has accepted the steering message into the running turn, or an
// error (wrapping ErrSteerUnsupported when unsupported or no turn is
// active) so callers fall back cleanly to SendTurn or Interrupt.
type Steerer interface {
	CanSoftSteer() bool
	Steer(ctx context.Context, msg string) error
}

// Image is one attachment carried natively with a Turn: an absolute host
// path to a file already written to the attachment store (see
// internal/attachment), plus its sniffed media type.
type Image struct {
	Path      string
	MediaType string
}

// Turn is a user/orchestrator turn that may carry images alongside its
// text. SendTurn is the only path that accepts one; Send remains the
// text-only case (equivalent to Turn{Text: msg}).
type Turn struct {
	Text   string
	Images []Image
}

// ImageSender is implemented by sessions whose backend can carry images
// natively with a turn (Capabilities.Images true). A session without it,
// or whose capability/model says no, returns an error wrapping
// ErrImagesUnsupported from SendTurn rather than silently dropping the
// images and sending the text alone.
type ImageSender interface {
	SendTurn(ctx context.Context, turn Turn) error
}

// Compactor is implemented by sessions whose backend can compact its own
// conversation — replace the history with a summary of it — through
// something other than a user line. Compact runs like a turn: it returns
// once started, ends with EventIdle (or EventError), refuses with ErrBusy
// while a turn is in flight, and Interrupt stops it. A backend that reads
// "/compact" off an ordinary user line (Claude Code) needs no Compactor.
type Compactor interface {
	Compact(ctx context.Context) error
}

// Commander is implemented by sessions whose backend says which slash
// commands it answers itself — its built-ins and the skills it found,
// home and plugin ones included. A line naming one is sent as typed and
// the backend runs it. The names come without their slash, and the list is
// empty until the backend has said: Claude Code says so in the system/init
// line that opens each turn, so nothing is known before the first one.
type Commander interface {
	SlashCommands() []string
}

// BackgroundWork is implemented by sessions whose backend process can run
// child/subagent work after the parent turn has idled (for example,
// opencode's background subagent sessions). The engine's idle reaper keeps
// the backend alive while HasBackgroundWork reports true.
type BackgroundWork interface {
	HasBackgroundWork() bool
}

// ErrImagesUnsupported is the refusal a Turn carrying images gets when
// the session cannot deliver them — not an ImageSender, a capability that
// reports false, or (copilot) a model reported without vision support. A
// caller must treat it as a refusal before anything is sent or recorded,
// the same rule ErrBusy's undo follows.
var ErrImagesUnsupported = errors.New("this session cannot take images")

// EventKind classifies a streamed Event.
type EventKind string

const (
	// EventTextDelta is an incremental chunk of assistant text.
	EventTextDelta EventKind = "text-delta"
	// EventReasoningDelta is an incremental chunk of the assistant's
	// reasoning ("thinking"). Display-only live progress: it is never
	// part of the reply text, so consumers that accumulate a reply must
	// not collect it.
	EventReasoningDelta EventKind = "reasoning-delta"
	// EventMessage is a complete assistant message.
	EventMessage EventKind = "message"
	// EventToolCall reports a tool invocation (name in Tool).
	EventToolCall EventKind = "tool-call"
	// EventToolResult reports a tool invocation finishing (Result
	// populated), correlated to its EventToolCall by CallID. Only some
	// backends emit it; without one a tool call's outcome stays unknown.
	EventToolResult EventKind = "tool-result"
	// EventClientToolCall reports the model invoking a gummi-owned client
	// tool (ToolCall populated). The call blocks until the orchestrator
	// answers via ToolResolver.Resolve.
	EventClientToolCall EventKind = "client-tool-call"
	// EventUsage carries per-turn spend (Usage populated).
	EventUsage EventKind = "usage"
	// EventContext reports the conversation's context-window usage
	// (Context populated): current tokens vs the model's limit.
	EventContext EventKind = "context"
	// EventTurnStarted reports the backend beginning a turn nobody sent it
	// — Claude Code waking on a Monitor event. It ends with EventIdle like
	// any other turn; a consumer that tracks busy-ness sets it here.
	EventTurnStarted EventKind = "turn-started"
	// EventIdle marks the agent finished its turn and awaits input.
	EventIdle EventKind = "idle"
	// EventBudgetExhausted reports the session hit its credit cap; the
	// in-flight response completes (soft stop) but no more turns run.
	EventBudgetExhausted EventKind = "budget-exhausted"
	// EventError reports a session error (Err populated).
	EventError EventKind = "error"
)

// Usage is the spend for one model call. Credits meter native provider
// billing (Copilot's AI credits, Claude Code's USD-derived credits);
// Tokens meter adapters that surface token counts only. Either may be zero.
type Usage struct {
	Credits float64
	// BookedCreditEquivalent marks an accumulated conversation's Credits as
	// already expressed in gummi credits. Per-event adapter samples leave it
	// false; snapshots use it to distinguish booked spend from legacy raw
	// provider credits.
	BookedCreditEquivalent bool
	// InputTokens counts the uncached input side: fresh input plus any
	// prompt-cache writes. Cache reads live in CachedTokens — adapters
	// whose upstream reports a cache-inclusive input count must split it,
	// so every metering path shares one convention and cumulative-minus-
	// settled deltas never go negative.
	InputTokens  int64
	OutputTokens int64
	// CachedTokens is the count read from the prompt cache (a subset of
	// the input side, billed cheaper); metering-only, kept for the
	// per-stage breakdown. Reasoning tokens are folded into OutputTokens
	// (billed as output), so there is no separate reasoning field.
	CachedTokens int64
	Model        string
	// Estimate marks Credits as adapter-derived (tokens × a realized
	// rate) rather than provider-metered: a live mid-turn figure a later
	// Settled event reconciles. Displays label it, and the reconciliation
	// clears it — it never lingers as real cost.
	Estimate bool
	// Settled marks a provider-metered reconciliation for Model: Credits
	// is the (signed) correction that brings the model's cumulative spend
	// to the provider's actual figure, superseding every estimate emitted
	// for it so far. An event with Settled set never carries tokens.
	Settled bool
	// Metered marks Credits as the provider's metered figure for this
	// sample, authoritative even at zero: the engine records it as-is and
	// must not re-price the tokens or book the sample as an estimate.
	// Credits-metering sessions (hosted Copilot) set it on every sample;
	// rate-less backends leave it unset so the engine's token-priced
	// fallback still covers them.
	Metered bool
	// Helper marks spend on a model the backend used internally (title
	// generation, summarization) rather than the session's working model —
	// real cost, but not the role's stage work. Metering attributes it to a
	// helper slot so a token-less helper call doesn't inflate or
	// mis-attribute the stage role's own row.
	Helper bool
}

// Context is the conversation's context-window occupancy: Tokens
// currently in the window against the model's Limit (0 = unknown).
type Context struct {
	Tokens int64
	Limit  int64
}

// ToolResult is the outcome of one tool execution (EventToolResult).
// Output is bounded at the source (boundTail) so a chatty tool can't
// blow up transcripts or the state db; failures keep a longer tail than
// successes because they are the forensic case.
type ToolResult struct {
	OK     bool
	Output string // captured output (failure message first when it failed)
}

// Event is one item in a session's activity stream.
type Event struct {
	Kind     EventKind
	Text     string          // text for deltas/messages
	Tool     string          // tool name for tool-call events
	Detail   string          // tool-call salient argument (command, path, …); may be empty
	Input    json.RawMessage // bounded JSON tool-call input (<= ToolInputCap); nil if absent or over cap
	CallID   string          // backend tool-call id, pairing tool-result to tool-call
	Parent   string          // tool-call/result: the CallID of the subagent spawn that made this call; empty for the agent's own
	ToolCall *ToolCall       // populated for EventClientToolCall
	Result   *ToolResult     // populated for EventToolResult
	Usage    Usage           // populated for EventUsage
	Context  Context         // populated for EventContext
	Err      error           // populated for EventError
}
