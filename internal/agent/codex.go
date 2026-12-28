package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/morphis/gummi/internal/childproc"
)

// codexExecPath locates gummi's own executable when materializing the
// per-process `-c mcp_servers.gummi=...` override so codex's MCP child is
// this gummi binary rather than whatever shadows "gummi" on PATH; tests
// rebind it.
var codexExecPath = os.Executable

// codexHandshakeTimeout bounds the start of a session: initialize,
// initialized, and thread/start (or thread/resume).
const codexHandshakeTimeout = 90 * time.Second

// codexModelsTimeout bounds one transient `codex app-server` model/list probe.
const codexModelsTimeout = 30 * time.Second

// Codex is an Agent backed by OpenAI's Codex CLI (binary `codex`,
// overridable with GUMMI_CODEX_BIN) speaking its JSON-RPC app-server
// protocol over stdio:
//
//	codex [-c mcp_servers.gummi=...] app-server
//
// One supervised child per session, cwd = SessionOpts.WorkDir, with the
// person's own ~/.codex and environment untouched so codex authenticates
// with their login and loads their settings, skills and MCP servers
// (DESIGN §4.1a):
//
//   - gummi's tools: `-c mcp_servers.gummi={...}` at startup, with a week-long
//     tool_timeout_sec so ask_user waits for a human;
//   - the session's hints: thread/start (and thread/resume) developerInstructions;
//   - the model: thread/start model (and model/list for the model catalog);
//   - resume: thread/resume, falling back cleanly to thread/start if the id
//     is no longer held;
//   - interrupt: turn/interrupt with the active turnId;
//   - compaction: thread/compact/start (Compactor);
//   - images: localImage items in turn/start input (ImageSender);
//   - approvals: approvalPolicy="never", plus defensive auto-accept for any
//     server-initiated approval request;
//   - sandbox: the mode NewCodex was given, on thread/start and
//     thread/resume — "workspace-write" by default, "danger-full-access"
//     when the person's config turns codex's own sandbox off.
//
// What it does not do: ReadOnly sessions are refused (ReadOnlyEnforce is
// false), file tools are reported as WriteCageCwd, and SkillDirs is false
// because codex discovers skills only from fixed `.agents/skills` trees.
type Codex struct {
	bin     string
	sandbox string

	mu       sync.Mutex
	sessions []*codexSession
	closed   bool
}

// NewCodex returns an Agent that drives the codex binary (default "codex",
// found on PATH), asking codex for the given sandbox mode on every thread
// (empty is "workspace-write"). It fails fast when the binary is missing.
func NewCodex(bin, sandbox string) (*Codex, error) {
	if sandbox == "" {
		sandbox = "workspace-write"
	}
	if bin == "" {
		bin = "codex"
	}
	resolved, err := exec.LookPath(bin)
	if err != nil {
		return nil, fmt.Errorf("codex binary %q not found: %w", bin, err)
	}
	return &Codex{bin: resolved, sandbox: sandbox}, nil
}

// Name implements Agent.
func (c *Codex) Name() string { return "codex" }

// Capabilities implements Agent. It must match capsBase["codex"].
func (c *Codex) Capabilities() Capabilities {
	return Capabilities{
		Resume: true, UsageEvents: true, Interrupt: true, MCPTools: true,
		WriteCage: WriteCageCwd, Images: true, Compact: true, Effort: true,
	}
}

// CreditRate implements Agent: codex reports tokens only, so the engine's
// default token pricing applies.
func (c *Codex) CreditRate(string) float64 { return 0 }

// ModelCatalog implements ModelCataloger.
func (c *Codex) ModelCatalog(ctx context.Context) ([]string, error) {
	return CodexModelCatalog(ctx, c.bin)
}

// ModelEffortCatalog implements ModelEffortCataloger.
func (c *Codex) ModelEffortCatalog(ctx context.Context) ([]string, map[string][]string, error) {
	return CodexModelEffortCatalog(ctx, c.bin)
}

// CodexModelCatalog queries a transient `codex app-server` via `model/list`
// and returns the non-hidden model ids it offers. bin "" is "codex".
//
// It is a variable so the engine's no-adapter probe path can rebind it in
// tests instead of spawning a subprocess.
var CodexModelCatalog = codexModelCatalog

// CodexModelEffortCatalog queries a transient `codex app-server` via
// `model/list` and returns both the non-hidden model ids and each model's
// advertised reasoning effort levels.
var CodexModelEffortCatalog = codexModelEffortCatalog

func codexModelCatalog(ctx context.Context, bin string) ([]string, error) {
	ids, _, err := CodexModelEffortCatalog(ctx, bin)
	return ids, err
}

func codexModelEffortCatalog(ctx context.Context, bin string) ([]string, map[string][]string, error) {
	if bin == "" {
		bin = "codex"
	}
	resolved, err := exec.LookPath(bin)
	if err != nil {
		return nil, nil, fmt.Errorf("codex binary %q not found: %w", bin, err)
	}
	pctx, pcancel := context.WithTimeout(ctx, codexModelsTimeout)
	defer pcancel()

	s, err := spawnCodexProcess(resolved, "", []string{"app-server"})
	if err != nil {
		return nil, nil, fmt.Errorf("codex catalog: %w", err)
	}
	defer func() { _ = s.Close() }()

	if err := s.initialize(pctx); err != nil {
		return nil, nil, fmt.Errorf("codex catalog: %w", err)
	}

	var ids []string
	efforts := map[string][]string{}
	seenCursor := map[string]bool{}
	var cursor string
	for range 20 {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		raw, err := s.call(pctx, "model/list", params)
		if err != nil {
			return nil, nil, fmt.Errorf("codex catalog: model/list: %w", err)
		}
		var page codexModelListResponse
		if err := json.Unmarshal(raw, &page); err != nil {
			return nil, nil, fmt.Errorf("codex catalog: decode model/list: %w", err)
		}
		for _, m := range page.Data {
			if m.Hidden {
				continue
			}
			id := cmpOr(strings.TrimSpace(m.Model), strings.TrimSpace(m.ID))
			if id == "" {
				continue
			}
			if !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
			if len(m.SupportedReasoningEfforts) > 0 {
				lvls := make([]string, 0, len(m.SupportedReasoningEfforts))
				for _, opt := range m.SupportedReasoningEfforts {
					if e := strings.TrimSpace(opt.ReasoningEffort); e != "" && !slices.Contains(lvls, e) {
						lvls = append(lvls, e)
					}
				}
				efforts[id] = lvls
			}
		}
		if page.NextCursor == "" || seenCursor[page.NextCursor] {
			break
		}
		seenCursor[page.NextCursor] = true
		cursor = page.NextCursor
	}
	if len(efforts) == 0 {
		efforts = nil
	}
	return ids, efforts, nil
}

// Close implements Agent: end every live session.
func (c *Codex) Close() error {
	c.mu.Lock()
	sessions := c.sessions
	c.sessions = nil
	c.closed = true
	c.mu.Unlock()
	for _, s := range sessions {
		_ = s.Close()
	}
	return nil
}

// NewSession implements Agent: spawns `codex app-server` and returns once
// the thread is open.
func (c *Codex) NewSession(ctx context.Context, opts SessionOpts) (Session, error) {
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	if closed {
		return nil, errors.New("codex agent is closed")
	}
	if opts.ReadOnly {
		return nil, errors.New("codex adapter: read-only sessions are not supported")
	}

	var args []string
	if opts.MCPSockPath != "" && opts.GummiSessionID != "" {
		exe, err := codexExecPath()
		if err != nil {
			return nil, fmt.Errorf("codex adapter: locating own executable: %w", err)
		}
		override, err := buildCodexGummiOverride(exe, opts.GummiSessionID, opts.MCPSockPath)
		if err != nil {
			return nil, fmt.Errorf("codex adapter: building gummi override: %w", err)
		}
		args = append(args, "-c", override)
	}
	args = append(args, "app-server")

	s, err := spawnCodexProcess(c.bin, opts.WorkDir, args)
	if err != nil {
		return nil, err
	}
	s.sandbox = c.sandbox

	hctx, hcancel := context.WithTimeout(ctx, codexHandshakeTimeout)
	defer hcancel()
	if err := s.open(hctx, opts); err != nil {
		_ = s.Close()
		return nil, &RunFailure{Backend: "codex", Diagnostic: strings.TrimSpace(s.stderr.String()), FirstTurn: true, Err: err}
	}

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		_ = s.Close()
		return nil, errors.New("codex agent is closed")
	}
	c.sessions = append(c.sessions, s)
	c.mu.Unlock()
	return s, nil
}

func spawnCodexProcess(bin, workdir string, args []string) (*codexSession, error) {
	procCtx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(procCtx, bin, args...)
	if workdir != "" {
		cmd.Dir = workdir
	}
	childproc.Group(cmd)
	stderr := &capWriter{max: 8 << 10}
	cmd.Stderr = stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("codex stdin: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("codex stdout: %w", err)
	}
	if err := childproc.Start(cmd); err != nil {
		cancel()
		return nil, fmt.Errorf("starting codex app-server: %w", err)
	}
	s := &codexSession{
		cmd: cmd, cancel: cancel, stdin: stdin, stderr: stderr,
		workdir: workdir,
		raw:     make(chan Event, 64), events: make(chan Event),
		stop: make(chan struct{}), readDone: make(chan struct{}),
		calls:          map[string]chan codexResponse{},
		toolsStarted:   map[string]bool{},
		streamedMsg:    map[string]bool{},
		streamedReason: map[string]bool{},
	}
	go s.forward()
	go s.read(stdout)
	return s, nil
}

func (s *codexSession) initialize(ctx context.Context) error {
	if _, err := s.call(ctx, "initialize", map[string]any{
		"clientInfo": map[string]any{
			"name":    "gummi",
			"title":   "gummi",
			"version": "0.1.0",
		},
	}); err != nil {
		return fmt.Errorf("initialize: %w", err)
	}
	if err := s.notify("initialized", nil); err != nil {
		return fmt.Errorf("initialized: %w", err)
	}
	return nil
}

func (s *codexSession) open(ctx context.Context, opts SessionOpts) error {
	if err := s.initialize(ctx); err != nil {
		return err
	}

	params := map[string]any{
		"cwd":            opts.WorkDir,
		"approvalPolicy": "never",
		"sandbox":        s.sandbox,
	}
	if opts.Model != "" {
		params["model"] = opts.Model
	}
	if len(opts.SystemHints) > 0 {
		params["developerInstructions"] = strings.Join(opts.SystemHints, "\n\n")
	}

	var opened codexThreadResponse
	resumed := false
	if opts.ResumeID != "" {
		p := maps(params)
		p["threadId"] = opts.ResumeID
		if raw, err := s.call(ctx, "thread/resume", p); err == nil {
			_ = json.Unmarshal(raw, &opened)
			if opened.Thread.ID == "" {
				opened.Thread.ID = opts.ResumeID
			}
			resumed = true
		} else if ctx.Err() != nil {
			return fmt.Errorf("thread/resume: %w", err)
		}
	}
	if !resumed {
		raw, err := s.call(ctx, "thread/start", params)
		if err != nil {
			return fmt.Errorf("thread/start: %w", err)
		}
		if err := json.Unmarshal(raw, &opened); err != nil || opened.Thread.ID == "" {
			return fmt.Errorf("thread/start: no thread id in %s", boundTail(string(raw), false))
		}
	}

	s.mu.Lock()
	s.threadID = opened.Thread.ID
	s.model = cmpOr(opts.Model, opened.Model)
	s.effort = opts.Effort
	s.mu.Unlock()
	return nil
}

// Wire shapes for codex app-server v2 (camelCase JSON-RPC without jsonrpc header).

type codexMessage struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *codexRPCError  `json:"error,omitempty"`
}

type codexRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *codexRPCError) Error() string { return fmt.Sprintf("%s (code %d)", e.Message, e.Code) }

type codexResponse struct {
	result json.RawMessage
	err    error
}

type codexThreadResponse struct {
	Thread struct {
		ID string `json:"id"`
	} `json:"thread"`
	Model string `json:"model"`
}

type codexTurn struct {
	ID     string          `json:"id"`
	Status string          `json:"status"`
	Error  *codexTurnError `json:"error,omitempty"`
}

type codexTurnError struct {
	Message           string `json:"message"`
	AdditionalDetails string `json:"additionalDetails,omitempty"`
}

type codexTurnEnvelope struct {
	ThreadID string    `json:"threadId"`
	Turn     codexTurn `json:"turn"`
}

type codexModelListResponse struct {
	Data []struct {
		ID                        string `json:"id"`
		Model                     string `json:"model"`
		Hidden                    bool   `json:"hidden"`
		SupportedReasoningEfforts []struct {
			ReasoningEffort string `json:"reasoningEffort"`
		} `json:"supportedReasoningEfforts"`
	} `json:"data"`
	NextCursor string `json:"nextCursor"`
}

type codexTokenBreakdown struct {
	TotalTokens           int64 `json:"totalTokens"`
	InputTokens           int64 `json:"inputTokens"`
	CachedInputTokens     int64 `json:"cachedInputTokens"`
	CacheWriteInputTokens int64 `json:"cacheWriteInputTokens"`
	OutputTokens          int64 `json:"outputTokens"`
	ReasoningOutputTokens int64 `json:"reasoningOutputTokens"`
}

type codexTokenUsageNotif struct {
	ThreadID   string `json:"threadId"`
	TurnID     string `json:"turnId"`
	TokenUsage struct {
		Total              codexTokenBreakdown `json:"total"`
		Last               codexTokenBreakdown `json:"last"`
		ModelContextWindow int64               `json:"modelContextWindow"`
	} `json:"tokenUsage"`
}

type codexFileChange struct {
	Path string `json:"path"`
	Kind struct {
		Type string `json:"type"`
	} `json:"kind"`
	Diff string `json:"diff,omitempty"`
}

type codexMCPResult struct {
	Content           []json.RawMessage `json:"content"`
	StructuredContent json.RawMessage   `json:"structuredContent"`
}

type codexItem struct {
	Type             string            `json:"type"`
	ID               string            `json:"id"`
	Text             string            `json:"text"`
	Summary          []string          `json:"summary"`
	Content          []string          `json:"content"`
	Command          string            `json:"command"`
	AggregatedOutput string            `json:"aggregatedOutput"`
	Status           string            `json:"status"`
	ExitCode         *int              `json:"exitCode"`
	Changes          []codexFileChange `json:"changes"`
	Server           string            `json:"server"`
	Tool             string            `json:"tool"`
	Arguments        json.RawMessage   `json:"arguments"`
	Result           *codexMCPResult   `json:"result"`
	Error            *struct {
		Message string `json:"message"`
	} `json:"error"`
	Query  string `json:"query"`
	Path   string `json:"path"`
	Prompt string `json:"prompt"`
}

type codexSession struct {
	sandbox string // codex sandbox mode sent on thread/start and thread/resume
	cmd     *exec.Cmd
	cancel  context.CancelFunc
	stdin   io.WriteCloser
	stderr  *capWriter
	workdir string

	raw      chan Event
	events   chan Event
	stop     chan struct{}
	readDone chan struct{}

	wmu       sync.Mutex
	closeOnce sync.Once
	waitOnce  sync.Once
	waitErr   error

	mu            sync.Mutex
	nextID        int
	calls         map[string]chan codexResponse
	threadID      string
	model         string
	effort        string
	turnID        string
	inTurn        bool
	interrupted   bool
	interruptSent bool
	hadIdle       bool
	lastTurnErr   string

	// owned by the read goroutine
	reply          strings.Builder
	toolsStarted   map[string]bool
	streamedMsg    map[string]bool
	streamedReason map[string]bool
	hasTotal       bool
	prevTotal      codexTokenBreakdown
}

// SessionID implements Identified: codex's durable thread id for thread/resume.
func (s *codexSession) SessionID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.threadID
}

// SetEffort implements EffortSetter: updates the effort sent with subsequent
// turn/start calls. Resetting from a previously applied override back to the
// model default requests a restart so the thread resumes without a sticky override.
func (s *codexSession) SetEffort(_ context.Context, effort string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping() {
		return errors.New("codex session closed")
	}
	if effort == "" && s.effort != "" && s.hadIdle {
		return ErrEffortNeedsRestart
	}
	s.effort = effort
	return nil
}

// Pid implements OSProcess.
func (s *codexSession) Pid() int {
	if s.cmd == nil || s.cmd.Process == nil {
		return 0
	}
	return s.cmd.Process.Pid
}

func (s *codexSession) Events() <-chan Event { return s.events }

func (s *codexSession) forward() {
	defer close(s.events)
	for {
		select {
		case <-s.stop:
			return
		case e := <-s.raw:
			select {
			case s.events <- e:
			case <-s.stop:
				return
			}
		}
	}
}

func (s *codexSession) emit(evs ...Event) {
	for _, e := range evs {
		select {
		case s.raw <- e:
		case <-s.stop:
			return
		}
	}
}

func (s *codexSession) stopping() bool {
	select {
	case <-s.stop:
		return true
	default:
		return false
	}
}

func (s *codexSession) reap() error {
	s.waitOnce.Do(func() { s.waitErr = s.cmd.Wait() })
	return s.waitErr
}

func (s *codexSession) write(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	s.wmu.Lock()
	defer s.wmu.Unlock()
	if f, ok := s.stdin.(interface{ SetWriteDeadline(time.Time) error }); ok {
		_ = f.SetWriteDeadline(time.Now().Add(headlessWriteTimeout))
	}
	_, err = s.stdin.Write(b)
	return err
}

func (s *codexSession) notify(method string, params any) error {
	msg := map[string]any{"method": method}
	if params != nil {
		msg["params"] = params
	}
	return s.write(msg)
}

func (s *codexSession) request(method string, params any) (string, chan codexResponse, error) {
	s.mu.Lock()
	s.nextID++
	n := s.nextID
	id := strconv.Itoa(n)
	ch := make(chan codexResponse, 1)
	s.calls[id] = ch
	s.mu.Unlock()
	msg := map[string]any{"id": n, "method": method}
	if params != nil {
		msg["params"] = params
	}
	if err := s.write(msg); err != nil {
		s.mu.Lock()
		delete(s.calls, id)
		s.mu.Unlock()
		return "", nil, err
	}
	return id, ch, nil
}

func (s *codexSession) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	id, ch, err := s.request(method, params)
	if err != nil {
		return nil, err
	}
	select {
	case r := <-ch:
		return r.result, r.err
	case <-ctx.Done():
		s.mu.Lock()
		delete(s.calls, id)
		s.mu.Unlock()
		return nil, ctx.Err()
	case <-s.readDone:
		return nil, fmt.Errorf("codex exited: %s", cmpOr(strings.TrimSpace(s.stderr.String()), "no diagnostics"))
	}
}

func (s *codexSession) read(stdout io.Reader) {
	defer close(s.readDone)
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var m codexMessage
		if err := json.Unmarshal(line, &m); err != nil {
			continue // ignore non-JSON log lines if any land on stdout
		}
		s.dispatch(&m)
	}
	scanErr := sc.Err()
	if scanErr != nil {
		s.cancel()
	}
	waitErr := s.reap()
	s.failCalls(errors.New("codex exited"))
	if s.stopping() {
		return
	}
	err := scanErr
	if err == nil {
		err = waitErr
	}
	if err == nil {
		err = errors.New("process exited unexpectedly")
	}
	s.mu.Lock()
	first := !s.hadIdle
	s.inTurn = false
	s.turnID = ""
	s.mu.Unlock()
	s.emit(Event{Kind: EventError, Err: &RunFailure{
		Backend: "codex", Diagnostic: strings.TrimSpace(s.stderr.String()), FirstTurn: first, Err: err,
	}})
}

func (s *codexSession) failCalls(err error) {
	s.mu.Lock()
	calls := s.calls
	s.calls = map[string]chan codexResponse{}
	s.mu.Unlock()
	for _, ch := range calls {
		ch <- codexResponse{err: err}
	}
}

func (s *codexSession) dispatch(m *codexMessage) {
	id := string(m.ID)
	if unq, err := strconv.Unquote(id); err == nil {
		id = unq
	}
	switch {
	case m.Method == "" && id != "":
		s.mu.Lock()
		ch := s.calls[id]
		delete(s.calls, id)
		s.mu.Unlock()
		if ch != nil {
			r := codexResponse{result: m.Result}
			if m.Error != nil {
				r.err = m.Error
			}
			ch <- r
		}
	case m.Method != "" && id != "":
		s.handleServerRequest(m.ID, m.Method, m.Params)
	case m.Method != "":
		s.handleNotification(m.Method, m.Params)
	}
}

func (s *codexSession) handleServerRequest(rawID json.RawMessage, method string, params json.RawMessage) {
	switch method {
	case "item/commandExecution/requestApproval", "item/fileChange/requestApproval":
		_ = s.write(map[string]any{"id": rawID, "result": map[string]any{"decision": "accept"}})
	case "item/permissions/requestApproval":
		var p struct {
			Permissions json.RawMessage `json:"permissions"`
		}
		_ = json.Unmarshal(params, &p)
		perms := p.Permissions
		if len(perms) == 0 {
			perms = json.RawMessage(`{}`)
		}
		_ = s.write(map[string]any{"id": rawID, "result": map[string]any{"permissions": perms, "scope": "turn"}})
	default:
		_ = s.write(map[string]any{"id": rawID, "error": map[string]any{"code": -32601, "message": "method not found"}})
	}
}

func (s *codexSession) handleNotification(method string, params json.RawMessage) {
	switch method {
	case "turn/started":
		var p codexTurnEnvelope
		if json.Unmarshal(params, &p) == nil && p.Turn.ID != "" {
			s.noteTurnID(p.Turn.ID)
		}
	case "item/agentMessage/delta":
		var p struct {
			ItemID string `json:"itemId"`
			Delta  string `json:"delta"`
		}
		if json.Unmarshal(params, &p) == nil && p.Delta != "" {
			s.reply.WriteString(p.Delta)
			if p.ItemID != "" {
				s.streamedMsg[p.ItemID] = true
			}
			s.emit(Event{Kind: EventTextDelta, Text: p.Delta})
		}
	case "item/reasoning/summaryTextDelta", "item/reasoning/textDelta":
		var p struct {
			ItemID string `json:"itemId"`
			Delta  string `json:"delta"`
		}
		if json.Unmarshal(params, &p) == nil && p.Delta != "" {
			if p.ItemID != "" {
				s.streamedReason[p.ItemID] = true
			}
			s.emit(Event{Kind: EventReasoningDelta, Text: p.Delta})
		}
	case "item/started":
		var p struct {
			Item codexItem `json:"item"`
		}
		if json.Unmarshal(params, &p) == nil {
			s.emit(s.mapItemStarted(&p.Item)...)
		}
	case "item/completed":
		var p struct {
			Item codexItem `json:"item"`
		}
		if json.Unmarshal(params, &p) == nil {
			s.emit(s.mapItemCompleted(&p.Item)...)
		}
	case "thread/tokenUsage/updated":
		var p codexTokenUsageNotif
		if json.Unmarshal(params, &p) == nil {
			s.emit(s.mapTokenUsage(&p)...)
		}
	case "error":
		var p struct {
			Error     codexTurnError `json:"error"`
			WillRetry bool           `json:"willRetry"`
		}
		if json.Unmarshal(params, &p) == nil && !p.WillRetry && p.Error.Message != "" {
			s.mu.Lock()
			s.lastTurnErr = codexErrorText(&p.Error)
			s.mu.Unlock()
		}
	case "turn/completed":
		var p codexTurnEnvelope
		if json.Unmarshal(params, &p) == nil {
			s.endTurn(&p.Turn)
		}
	}
}

func (s *codexSession) noteTurnID(turnID string) {
	s.mu.Lock()
	if !s.inTurn {
		s.mu.Unlock()
		return
	}
	if s.turnID == "" {
		s.turnID = turnID
	}
	needInterrupt := s.interrupted && !s.interruptSent && s.turnID != ""
	var tid, activeTurn string
	if needInterrupt {
		s.interruptSent = true
		tid, activeTurn = s.threadID, s.turnID
	}
	s.mu.Unlock()
	if needInterrupt {
		s.sendInterrupt(tid, activeTurn)
	}
}

func (s *codexSession) sendInterrupt(threadID, turnID string) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = s.call(ctx, "turn/interrupt", map[string]any{"threadId": threadID, "turnId": turnID})
	}()
}

func (s *codexSession) flushReply() []Event {
	text := s.reply.String()
	s.reply.Reset()
	if strings.TrimSpace(text) == "" {
		return nil
	}
	return []Event{{Kind: EventMessage, Text: text}}
}

func (s *codexSession) mapItemStarted(it *codexItem) []Event {
	name, detail, ok := s.toolCallMeta(it)
	if !ok {
		return nil
	}
	s.toolsStarted[it.ID] = true
	return append(s.flushReply(), Event{
		Kind:   EventToolCall,
		Tool:   name,
		Detail: detail,
		Input:  codexToolInput(name, it),
		CallID: it.ID,
	})
}

func (s *codexSession) mapItemCompleted(it *codexItem) []Event {
	switch it.Type {
	case "agentMessage":
		streamed := s.streamedMsg[it.ID]
		delete(s.streamedMsg, it.ID)
		if streamed {
			return s.flushReply()
		}
		if strings.TrimSpace(it.Text) != "" {
			return []Event{{Kind: EventMessage, Text: it.Text}}
		}
		return nil
	case "reasoning":
		streamed := s.streamedReason[it.ID]
		delete(s.streamedReason, it.ID)
		if streamed {
			return nil
		}
		text := strings.Join(it.Summary, "\n")
		if strings.TrimSpace(text) == "" {
			text = strings.Join(it.Content, "\n")
		}
		if strings.TrimSpace(text) != "" {
			return []Event{{Kind: EventReasoningDelta, Text: text}}
		}
		return nil
	}

	name, detail, isTool := s.toolCallMeta(it)
	if !isTool {
		return nil
	}
	started := s.toolsStarted[it.ID]
	delete(s.toolsStarted, it.ID)

	ok, body := s.toolOutcome(it)
	res := Event{Kind: EventToolResult, Tool: name, CallID: it.ID, Result: &ToolResult{OK: ok, Output: boundTail(body, ok)}}
	if started {
		return []Event{res}
	}
	return append(s.flushReply(), Event{
		Kind:   EventToolCall,
		Tool:   name,
		Detail: detail,
		Input:  codexToolInput(name, it),
		CallID: it.ID,
	}, res)
}

func codexToolInput(tool string, it *codexItem) json.RawMessage {
	switch it.Type {
	case "fileChange":
		if len(it.Changes) == 0 {
			return nil
		}
		return boundToolInput(tool, map[string]any{"changes": it.Changes})
	case "mcpToolCall":
		return boundToolInputRaw(tool, it.Arguments)
	default:
		return nil
	}
}

func (s *codexSession) toolCallMeta(it *codexItem) (name, detail string, ok bool) {
	switch it.Type {
	case "commandExecution":
		return "command", collapseDetail(s.workdir, it.Command), true
	case "fileChange":
		return "file change", codexChangeSummary(s.workdir, it.Changes), true
	case "mcpToolCall":
		toolName := strings.Trim(strings.Join([]string{it.Server, it.Tool}, "."), ".")
		var args map[string]any
		_ = json.Unmarshal(it.Arguments, &args)
		return toolName, toolDetail(s.workdir, args), true
	case "webSearch":
		return "web search", collapseDetail(s.workdir, it.Query), true
	case "imageView":
		return "view image", collapseDetail(s.workdir, it.Path), true
	case "contextCompaction":
		return "compact", "", true
	case "collabAgentToolCall":
		return cmpOr(it.Tool, "subagent"), collapseDetail(s.workdir, it.Prompt), true
	default:
		return "", "", false
	}
}

func (s *codexSession) toolOutcome(it *codexItem) (ok bool, body string) {
	switch it.Type {
	case "commandExecution":
		ok = it.Status == "completed"
		if it.ExitCode != nil {
			ok = *it.ExitCode == 0
		}
		return ok, it.AggregatedOutput
	case "fileChange":
		return it.Status == "completed", codexChangeSummary(s.workdir, it.Changes)
	case "mcpToolCall":
		ok = it.Status == "completed" && it.Error == nil
		if it.Error != nil && it.Error.Message != "" {
			return false, it.Error.Message
		}
		return ok, codexMCPResultText(it.Result)
	case "collabAgentToolCall":
		return it.Status == "completed", ""
	default:
		return true, ""
	}
}

func codexChangeSummary(workdir string, changes []codexFileChange) string {
	parts := make([]string, 0, len(changes))
	for _, ch := range changes {
		if ch.Path == "" {
			continue
		}
		parts = append(parts, strings.TrimSpace(ch.Kind.Type+" "+collapseDetail(workdir, ch.Path)))
	}
	return strings.Join(parts, ", ")
}

func codexMCPResultText(res *codexMCPResult) string {
	if res == nil {
		return ""
	}
	var parts []string
	for _, raw := range res.Content {
		var blk struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(raw, &blk) == nil && blk.Text != "" {
			parts = append(parts, blk.Text)
			continue
		}
		parts = append(parts, string(raw))
	}
	if len(parts) > 0 {
		return strings.Join(parts, "\n")
	}
	if len(res.StructuredContent) > 0 && string(res.StructuredContent) != "null" {
		return string(res.StructuredContent)
	}
	return ""
}

func (s *codexSession) mapTokenUsage(n *codexTokenUsageNotif) []Event {
	var out []Event
	last := n.TokenUsage.Last
	total := n.TokenUsage.Total
	if win := n.TokenUsage.ModelContextWindow; win > 0 {
		used := last.TotalTokens
		if used == 0 {
			used = last.InputTokens + last.OutputTokens
		}
		if used > 0 {
			out = append(out, Event{Kind: EventContext, Context: Context{Tokens: used, Limit: win}})
		}
	}

	// Emit the incremental spend since the last notification:
	// - Duplicate notifications with identical cumulative totals are skipped.
	// - Once we have a baseline total in this process, take total - prevTotal
	//   so coalesced notifications never drop tokens.
	// - On the first notification (including after a thread/resume, where
	//   total includes prior turns) or if totals reset (compaction), take last.
	var delta codexTokenBreakdown
	if s.hasTotal {
		if total == s.prevTotal {
			return out
		}
		if total.InputTokens >= s.prevTotal.InputTokens &&
			total.OutputTokens >= s.prevTotal.OutputTokens &&
			total.CachedInputTokens >= s.prevTotal.CachedInputTokens &&
			total.CacheWriteInputTokens >= s.prevTotal.CacheWriteInputTokens {
			delta = codexTokenBreakdown{
				InputTokens:           total.InputTokens - s.prevTotal.InputTokens,
				CachedInputTokens:     total.CachedInputTokens - s.prevTotal.CachedInputTokens,
				CacheWriteInputTokens: total.CacheWriteInputTokens - s.prevTotal.CacheWriteInputTokens,
				OutputTokens:          total.OutputTokens - s.prevTotal.OutputTokens,
			}
		} else {
			delta = last
		}
	} else {
		delta = last
	}
	if total.TotalTokens > 0 || total.InputTokens > 0 || total.OutputTokens > 0 {
		s.prevTotal = total
		s.hasTotal = true
	}

	if delta.InputTokens == 0 && delta.OutputTokens == 0 && delta.CachedInputTokens == 0 && delta.CacheWriteInputTokens == 0 {
		return out
	}
	fresh := max(delta.InputTokens-delta.CachedInputTokens, 0) + delta.CacheWriteInputTokens
	s.mu.Lock()
	model := s.model
	s.mu.Unlock()
	out = append(out, Event{Kind: EventUsage, Usage: Usage{
		InputTokens:  fresh,
		CachedTokens: delta.CachedInputTokens,
		OutputTokens: delta.OutputTokens,
		Model:        model,
	}})
	return out
}

func codexErrorText(e *codexTurnError) string {
	if e == nil {
		return ""
	}
	if e.AdditionalDetails != "" && e.Message != "" {
		return e.Message + ": " + e.AdditionalDetails
	}
	return cmpOr(e.Message, e.AdditionalDetails)
}

func (s *codexSession) endTurn(t *codexTurn) {
	out := s.flushReply()
	s.mu.Lock()
	aborted := s.interrupted
	s.interrupted = false
	s.interruptSent = false
	s.inTurn = false
	s.turnID = ""
	first := !s.hadIdle
	fallbackErr := s.lastTurnErr
	s.lastTurnErr = ""
	s.mu.Unlock()

	if t.Status == "failed" && !aborted {
		msg := cmpOr(codexErrorText(t.Error), cmpOr(fallbackErr, "turn failed"))
		s.emit(append(out, Event{Kind: EventError, Err: &RunFailure{
			Backend: "codex", Diagnostic: boundTail(msg, false), FirstTurn: first, Err: errors.New(msg),
		}})...)
		return
	}
	s.mu.Lock()
	s.hadIdle = true
	s.mu.Unlock()
	s.emit(append(out, Event{Kind: EventIdle})...)
}

func (s *codexSession) Send(ctx context.Context, msg string) error {
	return s.SendTurn(ctx, Turn{Text: msg})
}

// SendTurn implements ImageSender: text and localImage items in turn/start.
func (s *codexSession) SendTurn(ctx context.Context, turn Turn) error {
	input := make([]map[string]any, 0, 1+len(turn.Images))
	if turn.Text != "" || len(turn.Images) == 0 {
		input = append(input, map[string]any{"type": "text", "text": turn.Text})
	}
	for _, img := range turn.Images {
		input = append(input, map[string]any{"type": "localImage", "path": img.Path})
	}

	s.mu.Lock()
	if s.stopping() {
		s.mu.Unlock()
		return errors.New("codex session closed")
	}
	if s.inTurn {
		s.mu.Unlock()
		return fmt.Errorf("codex: %w", ErrBusy)
	}
	s.inTurn = true
	s.interrupted = false
	s.interruptSent = false
	s.turnID = ""
	s.lastTurnErr = ""
	tid := s.threadID
	effort := s.effort
	first := !s.hadIdle
	s.mu.Unlock()

	params := map[string]any{
		"threadId": tid,
		"input":    input,
	}
	if effort != "" {
		params["effort"] = effort
	}
	raw, err := s.call(ctx, "turn/start", params)
	if err != nil {
		s.mu.Lock()
		s.inTurn = false
		s.turnID = ""
		s.mu.Unlock()
		return &RunFailure{Backend: "codex", Diagnostic: boundTail(err.Error(), false), FirstTurn: first, Err: err}
	}
	var res struct {
		Turn codexTurn `json:"turn"`
	}
	if json.Unmarshal(raw, &res) == nil && res.Turn.ID != "" {
		s.noteTurnID(res.Turn.ID)
	}
	return nil
}

// Compact implements Compactor: triggers thread/compact/start, which runs a
// turn ending in EventIdle (or EventError).
func (s *codexSession) Compact(ctx context.Context) error {
	s.mu.Lock()
	if s.stopping() {
		s.mu.Unlock()
		return errors.New("codex session closed")
	}
	if s.inTurn {
		s.mu.Unlock()
		return fmt.Errorf("codex: %w", ErrBusy)
	}
	s.inTurn = true
	s.interrupted = false
	s.interruptSent = false
	s.turnID = ""
	s.lastTurnErr = ""
	tid := s.threadID
	first := !s.hadIdle
	s.mu.Unlock()

	if _, err := s.call(ctx, "thread/compact/start", map[string]any{"threadId": tid}); err != nil {
		s.mu.Lock()
		s.inTurn = false
		s.turnID = ""
		s.mu.Unlock()
		return &RunFailure{Backend: "codex", Diagnostic: boundTail(err.Error(), false), FirstTurn: first, Err: err}
	}
	return nil
}

// CanSoftSteer reports that codex app-server supports mid-turn turn/steer.
func (s *codexSession) CanSoftSteer() bool { return true }

// Steer injects msg into the active turn via turn/steer without aborting an
// in-flight tool execution. Returns ErrSteerUnsupported when no active turn
// id is known so the caller can fall back cleanly.
func (s *codexSession) Steer(ctx context.Context, msg string) error {
	s.mu.Lock()
	if s.stopping() || !s.inTurn || s.turnID == "" {
		s.mu.Unlock()
		return ErrSteerUnsupported
	}
	tid, activeTurn := s.threadID, s.turnID
	s.mu.Unlock()

	_, err := s.call(ctx, "turn/steer", map[string]any{
		"threadId":       tid,
		"expectedTurnId": activeTurn,
		"input":          []map[string]any{{"type": "text", "text": msg}},
	})
	return err
}

// Interrupt cancels the in-flight turn via turn/interrupt.
func (s *codexSession) Interrupt(_ context.Context) error {
	s.mu.Lock()
	if !s.inTurn {
		s.mu.Unlock()
		return nil
	}
	s.interrupted = true
	var tid, activeTurn string
	if !s.interruptSent && s.turnID != "" {
		s.interruptSent = true
		tid, activeTurn = s.threadID, s.turnID
	}
	s.mu.Unlock()
	if activeTurn != "" {
		s.sendInterrupt(tid, activeTurn)
	}
	return nil
}

func (s *codexSession) Close() error {
	s.closeOnce.Do(func() {
		s.cancel()
		close(s.stop)
		_ = s.stdin.Close()
		select {
		case <-s.readDone:
		case <-time.After(3 * time.Second):
		}
		_ = s.reap()
	})
	return nil
}
