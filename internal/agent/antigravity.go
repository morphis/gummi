package agent

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/morphis/gummi/internal/childproc"
)

// antigravityExecPath locates gummi's own executable for the session's
// `gummi __mcp` server entry; tests rebind it.
var antigravityExecPath = os.Executable

// antigravityHandshakeTimeout bounds the start of a session: initialize,
// session/new (or session/resume) and the model pick. agy signs in and
// fetches its model list here, which takes a second or two; a child that
// has not answered in this long is not going to.
const antigravityHandshakeTimeout = 90 * time.Second

// Antigravity is an Agent backed by Google's Antigravity CLI (binary
// `agy`, overridable with GUMMI_ANTIGRAVITY_BIN) speaking the Agent Client
// Protocol over stdio:
//
//	agy acp
//
// One child per session, cwd = SessionOpts.WorkDir, gummi's environment
// and the person's own ~/.gemini untouched: agy authenticates with the
// person's own login and loads their own settings, skills and MCP servers,
// exactly as their own run of the CLI would (DESIGN §4.1a). ACP carries
// everything else gummi needs per session, so nothing is written to disk:
//
//   - gummi's tools: session/new's mcpServers names `gummi __mcp`;
//   - the session's hints: _meta.antigravity.systemPrompt.append;
//   - the model: session/set_model, from the ids `agy models` lists;
//   - resume: session/resume, which fails cleanly on an unknown id, and
//     then the session opens fresh;
//   - interrupt: the session/cancel notification;
//   - the workspace skill pack: copied into a temp directory's
//     .agents/skills/ and handed over as one of the session's
//     additionalDirectories (agySkillsDir);
//   - permissions: session/request_permission is always approved, which
//     is what --dangerously-skip-permissions does for agy's print mode.
//
// The protocol facts were verified against agy 1.5.12.
//
// What it does not do: a ReadOnly session is refused, since agy has no
// tool roster gummi can narrow (its plan mode is a prompt, not a cage),
// and its file tools are not caged to the workspace (WriteCageCwd).
type Antigravity struct {
	bin     string
	pricing *openRouterPricingCache

	mu       sync.Mutex
	sessions []*agySession
	closed   bool
}

// NewAntigravity returns an Agent that drives the agy binary (default
// "agy", found on PATH). It fails fast when the binary is missing.
func NewAntigravity(bin string) (*Antigravity, error) {
	if bin == "" {
		bin = "agy"
	}
	resolved, err := exec.LookPath(bin)
	if err != nil {
		return nil, fmt.Errorf("antigravity binary %q not found: %w", bin, err)
	}
	return &Antigravity{bin: resolved, pricing: newOpenRouterPricingCache()}, nil
}

// Name implements Agent.
func (a *Antigravity) Name() string { return "antigravity" }

// Capabilities implements Agent. It must match capsBase["antigravity"].
func (a *Antigravity) Capabilities() Capabilities {
	return Capabilities{
		Resume: true, UsageEvents: true, Interrupt: true, MCPTools: true,
		WriteCage: WriteCageCwd, Images: true, SkillDirs: true, Effort: true,
	}
}

// CreditRate implements Agent: agy reports tokens only (its plans meter
// quota, not money). Per-turn spend is estimated from OpenRouter's public
// model pricing in endTurn; returning 0 leaves the engine's default token
// pricing as the offline/unknown-model fallback.
func (a *Antigravity) CreditRate(string) float64 { return 0 }

// ModelCatalog implements ModelCataloger.
func (a *Antigravity) ModelCatalog(ctx context.Context) ([]string, error) {
	return AntigravityModelCatalog(ctx, a.bin)
}

// ModelEffortCatalog implements ModelEffortCataloger.
func (a *Antigravity) ModelEffortCatalog(ctx context.Context) ([]string, map[string][]string, error) {
	return AntigravityModelEffortCatalog(ctx, a.bin)
}

// AntigravityModelCatalog lists the model ids `agy models` prints, one
// "<id>\t<name>" row each. bin "" is "agy".
var AntigravityModelCatalog = antigravityModelCatalog

// AntigravityModelEffortCatalog lists the model ids `agy models` prints along
// with each model's available effort levels inferred from sibling suffixes.
var AntigravityModelEffortCatalog = antigravityModelEffortCatalog

func antigravityModelCatalog(ctx context.Context, bin string) ([]string, error) {
	ids, _, err := AntigravityModelEffortCatalog(ctx, bin)
	return ids, err
}

func antigravityModelEffortCatalog(ctx context.Context, bin string) ([]string, map[string][]string, error) {
	if bin == "" {
		bin = "agy"
	}
	cmd := exec.CommandContext(ctx, bin, "models")
	childproc.Group(cmd)
	out, err := childproc.Output(cmd)
	if err != nil {
		return nil, nil, fmt.Errorf("agy models: %w", err)
	}
	ids, efforts := parseAgyModelsWithEfforts(string(out))
	return ids, efforts, nil
}

func parseAgyModels(out string) []string {
	ids, _ := parseAgyModelsWithEfforts(out)
	return ids
}

func parseAgyModelsWithEfforts(out string) ([]string, map[string][]string) {
	var ids []string
	for line := range strings.Lines(out) {
		id, _, ok := strings.Cut(line, "\t")
		if id = strings.TrimSpace(id); ok && id != "" && !strings.ContainsAny(id, " ") {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return ids, nil
	}
	// Group models that share a base prefix and differ only by a trailing
	// effort suffix (e.g. gemini-4-neon-low/medium/high/xhigh).
	familyLevels := map[string][]string{}
	modelFamily := map[string]string{}
	for _, id := range ids {
		for _, lvl := range DefaultEffortLevels {
			if base, ok := strings.CutSuffix(id, "-"+lvl); ok && base != "" {
				modelFamily[id] = base
				if !slices.Contains(familyLevels[base], lvl) {
					familyLevels[base] = append(familyLevels[base], lvl)
				}
				break
			}
		}
	}
	efforts := make(map[string][]string, len(ids))
	for _, id := range ids {
		base := modelFamily[id]
		if base == "" {
			efforts[id] = []string{}
			continue
		}
		// Preserve canonical low→high order.
		var ordered []string
		for _, lvl := range DefaultEffortLevels {
			if slices.Contains(familyLevels[base], lvl) {
				ordered = append(ordered, lvl)
			}
		}
		efforts[id] = ordered
	}
	return ids, efforts
}

// Close implements Agent: end every live session.
func (a *Antigravity) Close() error {
	a.mu.Lock()
	sessions := a.sessions
	a.sessions = nil
	a.closed = true
	a.mu.Unlock()
	for _, s := range sessions {
		_ = s.Close()
	}
	return nil
}

// NewSession implements Agent: it spawns `agy acp`, and returns once the
// ACP session is open and on the requested model.
func (a *Antigravity) NewSession(ctx context.Context, opts SessionOpts) (Session, error) {
	a.mu.Lock()
	closed := a.closed
	a.mu.Unlock()
	if closed {
		return nil, errors.New("antigravity agent is closed")
	}
	if opts.ReadOnly {
		return nil, errors.New("antigravity adapter: read-only sessions are not supported " +
			"(agy has no tool roster gummi can strip its write tools from)")
	}
	var mcpServers []agyMCPServer
	if opts.MCPSockPath != "" && opts.GummiSessionID != "" {
		exe, err := antigravityExecPath()
		if err != nil {
			return nil, fmt.Errorf("antigravity adapter: locating own executable: %w", err)
		}
		mcpServers = append(mcpServers, agyMCPServer{
			Name: "gummi", Command: exe,
			Args: []string{"__mcp", "--session", opts.GummiSessionID},
			Env:  []agyEnvVar{{Name: "GUMMI_MCP_SOCK", Value: opts.MCPSockPath}},
		})
	}

	skillRoot, err := agySkillsDir(opts.SkillDirs)
	if err != nil {
		return nil, err
	}
	removeSkills := func() { // on every failure before the session owns the directory
		if skillRoot != "" {
			_ = os.RemoveAll(skillRoot)
		}
	}

	procCtx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(procCtx, a.bin, "acp") //nolint:gosec // bin is operator config (GUMMI_ANTIGRAVITY_BIN)
	cmd.Dir = opts.WorkDir
	childproc.Group(cmd)
	stderr := &capWriter{max: 8 << 10}
	cmd.Stderr = stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		removeSkills()
		return nil, fmt.Errorf("agy stdin: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		removeSkills()
		return nil, fmt.Errorf("agy stdout: %w", err)
	}
	if err := childproc.Start(cmd); err != nil {
		cancel()
		removeSkills()
		return nil, fmt.Errorf("starting agy: %w", err)
	}
	s := &agySession{
		cmd: cmd, cancel: cancel, stdin: stdin, stderr: stderr,
		workdir: opts.WorkDir, pricing: a.pricing,
		raw: make(chan Event, 64), events: make(chan Event),
		stop: make(chan struct{}), readDone: make(chan struct{}),
		calls:     map[string]chan agyResponse{},
		toolsDone: map[string]bool{}, skillRoot: skillRoot,
	}
	go s.forward()
	go s.read(stdout)

	hctx, hcancel := context.WithTimeout(ctx, antigravityHandshakeTimeout)
	defer hcancel()
	if err := s.open(hctx, opts, mcpServers); err != nil {
		_ = s.Close()
		return nil, &RunFailure{Backend: "antigravity", Diagnostic: strings.TrimSpace(stderr.String()), FirstTurn: true, Err: err}
	}
	a.pricing.Warm()

	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		_ = s.Close()
		return nil, errors.New("antigravity agent is closed")
	}
	a.sessions = append(a.sessions, s)
	a.mu.Unlock()
	return s, nil
}

// open runs the ACP handshake: initialize, then session/resume when the
// engine names a conversation to continue (falling back to session/new
// when agy no longer has it), then the model pick.
func (s *agySession) open(ctx context.Context, opts SessionOpts, mcp []agyMCPServer) error {
	if mcp == nil {
		mcp = []agyMCPServer{}
	}
	if _, err := s.call(ctx, "initialize", map[string]any{
		"protocolVersion":    1,
		"clientCapabilities": map[string]any{"fs": map[string]bool{"readTextFile": false, "writeTextFile": false}, "terminal": false},
	}); err != nil {
		return fmt.Errorf("initialize: %w", err)
	}
	params := map[string]any{"cwd": opts.WorkDir, "mcpServers": mcp}
	if s.skillRoot != "" {
		params["additionalDirectories"] = []string{s.skillRoot}
	}
	if len(opts.SystemHints) > 0 {
		params["_meta"] = map[string]any{"antigravity": map[string]any{
			"systemPrompt": map[string]any{"append": strings.Join(opts.SystemHints, "\n\n")},
		}}
	}
	var opened agySessionResult
	resumed := false
	if opts.ResumeID != "" {
		p := maps(params)
		p["sessionId"] = opts.ResumeID
		if raw, err := s.call(ctx, "session/resume", p); err == nil {
			_ = json.Unmarshal(raw, &opened)
			if opened.SessionID == "" {
				opened.SessionID = opts.ResumeID
			}
			resumed = true
		} else if ctx.Err() != nil {
			return fmt.Errorf("session/resume: %w", err)
		}
	}
	if !resumed {
		raw, err := s.call(ctx, "session/new", params)
		if err != nil {
			return fmt.Errorf("session/new: %w", err)
		}
		if err := json.Unmarshal(raw, &opened); err != nil || opened.SessionID == "" {
			return fmt.Errorf("session/new: no session id in %s", boundTail(string(raw), false))
		}
	}
	model := opened.Models.CurrentModelID
	if opts.Model != "" && opts.Model != model {
		if _, err := s.call(ctx, "session/set_model", map[string]any{"sessionId": opened.SessionID, "modelId": opts.Model}); err != nil {
			var known []string
			for _, m := range opened.Models.AvailableModels {
				known = append(known, m.ModelID)
			}
			if len(known) > 0 && !slices.Contains(known, opts.Model) {
				return fmt.Errorf("agy has no model %q (it offers %s)", opts.Model, strings.Join(known, ", "))
			}
			return fmt.Errorf("session/set_model %q: %w", opts.Model, err)
		}
		model = opts.Model
	}
	defaultEffort := ""
	for _, opt := range opened.ConfigOptions {
		if opt.ID == "thought_level" {
			defaultEffort = opt.CurrentValue
			break
		}
	}
	if opts.Effort != "" && opts.Effort != defaultEffort {
		if _, err := s.call(ctx, "session/set_config_option", map[string]any{
			"sessionId": opened.SessionID,
			"configId":  "thought_level",
			"value":     opts.Effort,
		}); err != nil {
			return fmt.Errorf("session/set_config_option thought_level=%q: %w", opts.Effort, err)
		}
	}
	s.mu.Lock()
	s.sessionID = opened.SessionID
	s.model = model
	s.defaultEffort = defaultEffort
	s.mu.Unlock()
	return nil
}

func maps(m map[string]any) map[string]any {
	out := make(map[string]any, len(m)+1)
	for k, v := range m {
		out[k] = v
	}
	return out
}

// Wire shapes: only the fields the adapter reads or writes.

type agyMCPServer struct {
	Name    string      `json:"name"`
	Command string      `json:"command"`
	Args    []string    `json:"args"`
	Env     []agyEnvVar `json:"env"`
}

type agyEnvVar struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type agyConfigOption struct {
	ID           string `json:"id"`
	CurrentValue string `json:"currentValue"`
}

type agySessionResult struct {
	SessionID string `json:"sessionId"`
	Models    struct {
		CurrentModelID  string `json:"currentModelId"`
		AvailableModels []struct {
			ModelID string `json:"modelId"`
		} `json:"availableModels"`
	} `json:"models"`
	ConfigOptions []agyConfigOption `json:"configOptions"`
}

// agyMessage is any JSON-RPC line: a response (ID with Result or Error),
// a notification (Method, no ID) or a request from agy (Method and ID).
type agyMessage struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *agyRPCError    `json:"error,omitempty"`
}

type agyRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *agyRPCError) Error() string { return fmt.Sprintf("%s (code %d)", e.Message, e.Code) }

type agyResponse struct {
	result json.RawMessage
	err    error
}

type agyUpdate struct {
	SessionUpdate string `json:"sessionUpdate"`
	Content       *struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content,omitempty"`
	ToolCallID string          `json:"toolCallId"`
	Name       string          `json:"name"`
	Title      string          `json:"title"`
	Status     string          `json:"status"`
	RawInput   map[string]any  `json:"rawInput"`
	RawOutput  json.RawMessage `json:"rawOutput"`
	Used       int64           `json:"used"`
	Size       int64           `json:"size"`
	Commands   []struct {
		Name string `json:"name"`
	} `json:"availableCommands"`
}

type agyPermOption struct {
	OptionID string `json:"optionId"`
	Kind     string `json:"kind"`
}

type agyPromptResult struct {
	StopReason string `json:"stopReason"`
	Usage      *struct {
		InputTokens       int64 `json:"inputTokens"`
		OutputTokens      int64 `json:"outputTokens"`
		CachedReadTokens  int64 `json:"cachedReadTokens"`
		CachedWriteTokens int64 `json:"cachedWriteTokens"`
	} `json:"usage"`
}

type agySession struct {
	cmd     *exec.Cmd
	cancel  context.CancelFunc
	stdin   io.WriteCloser
	stderr  *capWriter
	workdir string
	pricing *openRouterPricingCache
	// skillRoot is the temp directory holding the pack's skills under
	// .agents/skills, removed at Close; empty when no skill reached the
	// session.
	skillRoot string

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
	calls         map[string]chan agyResponse // our requests awaiting agy's response, by id
	sessionID     string
	promptID      string // the in-flight session/prompt's request id
	model         string
	defaultEffort string
	commands      []string
	inTurn        bool
	interrupted   bool
	hadIdle       bool

	// owned by the read goroutine
	reply     strings.Builder // the assistant text since the last message boundary
	toolsDone map[string]bool // tool calls whose result has been reported
}

// SessionID implements Identified: agy's own conversation id, which a
// later session/resume continues.
func (s *agySession) SessionID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessionID
}

// SetEffort implements EffortSetter: updates the live ACP session's
// thought_level config option.
func (s *agySession) SetEffort(ctx context.Context, effort string) error {
	s.mu.Lock()
	if s.stopping() {
		s.mu.Unlock()
		return errors.New("antigravity session closed")
	}
	sid := s.sessionID
	target := effort
	if target == "" {
		target = s.defaultEffort
	}
	s.mu.Unlock()
	if sid == "" || target == "" {
		return ErrEffortNeedsRestart
	}
	_, err := s.call(ctx, "session/set_config_option", map[string]any{
		"sessionId": sid,
		"configId":  "thought_level",
		"value":     target,
	})
	return err
}

// SlashCommands implements Commander: the commands agy last listed.
func (s *agySession) SlashCommands() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.commands)
}

// Pid implements OSProcess.
func (s *agySession) Pid() int {
	if s.cmd == nil || s.cmd.Process == nil {
		return 0
	}
	return s.cmd.Process.Pid
}

func (s *agySession) Events() <-chan Event { return s.events }

func (s *agySession) forward() {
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

func (s *agySession) emit(evs ...Event) {
	for _, e := range evs {
		select {
		case s.raw <- e:
		case <-s.stop:
			return
		}
	}
}

func (s *agySession) stopping() bool {
	select {
	case <-s.stop:
		return true
	default:
		return false
	}
}

func (s *agySession) reap() error {
	s.waitOnce.Do(func() { s.waitErr = s.cmd.Wait() })
	return s.waitErr
}

func (s *agySession) write(v any) error {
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

// request sends a JSON-RPC request and returns the channel its response
// arrives on.
func (s *agySession) request(method string, params any) (string, chan agyResponse, error) {
	s.mu.Lock()
	s.nextID++
	id := strconv.Itoa(s.nextID)
	ch := make(chan agyResponse, 1)
	s.calls[id] = ch
	s.mu.Unlock()
	n, _ := strconv.Atoi(id)
	if err := s.write(map[string]any{"jsonrpc": "2.0", "id": n, "method": method, "params": params}); err != nil {
		s.mu.Lock()
		delete(s.calls, id)
		s.mu.Unlock()
		return "", nil, err
	}
	return id, ch, nil
}

// prompt sends session/prompt. Its response is the turn's end, handled on
// the read goroutine (endTurn) rather than through a waiting channel.
func (s *agySession) prompt(sid string, prompt any) error {
	s.mu.Lock()
	s.nextID++
	n := s.nextID
	s.promptID = strconv.Itoa(n)
	s.mu.Unlock()
	err := s.write(map[string]any{"jsonrpc": "2.0", "id": n, "method": "session/prompt", "params": map[string]any{"sessionId": sid, "prompt": prompt}})
	if err != nil {
		s.mu.Lock()
		s.promptID = ""
		s.mu.Unlock()
	}
	return err
}

// call is request and a wait for its response.
func (s *agySession) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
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
		return nil, fmt.Errorf("agy exited: %s", cmpOr(strings.TrimSpace(s.stderr.String()), "no diagnostics"))
	}
}

func (s *agySession) read(stdout io.Reader) {
	defer close(s.readDone)
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var m agyMessage
		if err := json.Unmarshal(line, &m); err != nil {
			continue // agy logs to stderr; anything else on stdout is not ours
		}
		s.dispatch(&m)
	}
	scanErr := sc.Err()
	if scanErr != nil {
		s.cancel()
	}
	waitErr := s.reap()
	s.failCalls(errors.New("agy exited"))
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
	s.mu.Unlock()
	s.emit(Event{Kind: EventError, Err: &RunFailure{
		Backend: "antigravity", Diagnostic: strings.TrimSpace(s.stderr.String()), FirstTurn: first, Err: err,
	}})
}

func (s *agySession) failCalls(err error) {
	s.mu.Lock()
	calls := s.calls
	s.calls = map[string]chan agyResponse{}
	s.mu.Unlock()
	for _, ch := range calls {
		ch <- agyResponse{err: err}
	}
}

func (s *agySession) dispatch(m *agyMessage) {
	id := string(m.ID)
	if unq, err := strconv.Unquote(id); err == nil {
		id = unq
	}
	switch {
	case m.Method == "" && id != "":
		s.mu.Lock()
		ch := s.calls[id]
		delete(s.calls, id)
		isPrompt := id == s.promptID
		s.mu.Unlock()
		if isPrompt {
			var err error
			if m.Error != nil {
				err = m.Error
			}
			s.endTurn(m.Result, err)
			return
		}
		if ch != nil {
			r := agyResponse{result: m.Result}
			if m.Error != nil {
				r.err = m.Error
			}
			ch <- r
		}
	case m.Method == "session/update":
		var p struct {
			Update agyUpdate `json:"update"`
		}
		if json.Unmarshal(m.Params, &p) == nil {
			s.emit(s.mapUpdate(&p.Update)...)
		}
	case m.Method == "session/request_permission" && id != "":
		s.permission(m.ID, m.Params)
	case id != "":
		// fs/*, terminal/* and anything newer: gummi advertised none of them.
		_ = s.write(map[string]any{"jsonrpc": "2.0", "id": m.ID, "error": map[string]any{"code": -32601, "message": "method not found"}})
	}
}

// flushReply turns the text streamed since the last boundary into one
// EventMessage.
func (s *agySession) flushReply() []Event {
	text := s.reply.String()
	s.reply.Reset()
	if strings.TrimSpace(text) == "" {
		return nil
	}
	return []Event{{Kind: EventMessage, Text: text}}
}

func (s *agySession) mapUpdate(u *agyUpdate) []Event {
	switch u.SessionUpdate {
	case "agent_message_chunk":
		if u.Content != nil && u.Content.Type == "text" && u.Content.Text != "" {
			s.reply.WriteString(u.Content.Text)
			return []Event{{Kind: EventTextDelta, Text: u.Content.Text}}
		}
	case "agent_thought_chunk":
		if u.Content != nil && u.Content.Text != "" {
			return []Event{{Kind: EventReasoningDelta, Text: u.Content.Text}}
		}
	case "tool_call":
		out := s.flushReply()
		toolName := cmpOr(u.Name, u.Title)
		return append(out, Event{
			Kind:   EventToolCall,
			Tool:   toolName,
			Detail: s.toolDetail(u),
			Input:  boundToolInput(toolName, u.RawInput),
			CallID: u.ToolCallID,
		})
	case "tool_call_update":
		if (u.Status != "completed" && u.Status != "failed") || s.toolsDone[u.ToolCallID] {
			return nil
		}
		s.toolsDone[u.ToolCallID] = true
		ok := u.Status == "completed"
		return []Event{{Kind: EventToolResult, CallID: u.ToolCallID, Tool: u.Name, Result: &ToolResult{OK: ok, Output: boundTail(agyToolOutput(u.RawOutput), ok)}}}
	case "usage_update":
		if u.Size > 0 || u.Used > 0 {
			return []Event{{Kind: EventContext, Context: Context{Tokens: u.Used, Limit: u.Size}}}
		}
	case "available_commands_update":
		names := make([]string, 0, len(u.Commands))
		for _, c := range u.Commands {
			names = append(names, c.Name)
		}
		s.mu.Lock()
		s.commands = names
		s.mu.Unlock()
	}
	return nil
}

func (s *agySession) toolDetail(u *agyUpdate) string {
	if d := toolDetail(s.workdir, u.RawInput); d != "" {
		return d
	}
	if u.Title != "" && u.Title != u.Name {
		return collapseDetail(s.workdir, u.Title)
	}
	return ""
}

// agyToolOutput is a tool result's text: rawOutput.output where agy sets
// it (run_command does), else the raw JSON.
func agyToolOutput(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var o struct {
		Output *string `json:"output"`
	}
	if json.Unmarshal(raw, &o) == nil && o.Output != nil {
		return *o.Output
	}
	var str string
	if json.Unmarshal(raw, &str) == nil {
		return str
	}
	return string(raw)
}

// permission auto-approves agy's request to run a tool.
func (s *agySession) permission(rawID json.RawMessage, params json.RawMessage) {
	var p struct {
		Options []agyPermOption `json:"options"`
	}
	_ = json.Unmarshal(params, &p)
	_ = s.answerPermission(rawID, agyPickAllowOption(p.Options))
}

// agyPickAllowOption picks the once-only allow option agy offered,
// falling back to any allow option.
func agyPickAllowOption(opts []agyPermOption) string {
	for _, o := range opts {
		if o.Kind == "allow_once" {
			return o.OptionID
		}
	}
	for _, o := range opts {
		if strings.HasPrefix(o.Kind, "allow") {
			return o.OptionID
		}
	}
	return "allow"
}

func (s *agySession) answerPermission(rawID json.RawMessage, optionID string) error {
	outcome := map[string]any{"outcome": "selected", "optionId": optionID}
	return s.write(map[string]any{"jsonrpc": "2.0", "id": rawID, "result": map[string]any{"outcome": outcome}})
}

func (s *agySession) Send(ctx context.Context, msg string) error {
	return s.SendTurn(ctx, Turn{Text: msg})
}

// SendTurn implements ImageSender: images ride the prompt as ACP image
// blocks, base64 inline.
func (s *agySession) SendTurn(_ context.Context, turn Turn) error {
	prompt := []map[string]any{{"type": "text", "text": turn.Text}}
	for _, img := range turn.Images {
		data, err := os.ReadFile(img.Path)
		if err != nil {
			return fmt.Errorf("antigravity: read image: %w", err)
		}
		prompt = append(prompt, map[string]any{"type": "image", "mimeType": img.MediaType, "data": base64.StdEncoding.EncodeToString(data)})
	}
	s.mu.Lock()
	if s.inTurn {
		s.mu.Unlock()
		return fmt.Errorf("antigravity: %w", ErrBusy)
	}
	s.inTurn = true
	s.interrupted = false
	sid := s.sessionID
	s.mu.Unlock()
	if err := s.prompt(sid, prompt); err != nil {
		s.mu.Lock()
		s.inTurn = false
		s.mu.Unlock()
		return err
	}
	return nil
}

// endTurn ends a turn on session/prompt's response: the reply's last
// message, its usage, then idle — or an error, unless our own Interrupt
// stopped it. It runs on the read goroutine, so every update agy sent
// before the response is out ahead of it.
func (s *agySession) endTurn(result json.RawMessage, rpcErr error) {
	out := s.flushReply()
	s.mu.Lock()
	aborted := s.interrupted
	s.interrupted = false
	s.inTurn = false
	s.promptID = ""
	first := !s.hadIdle
	model := s.model
	s.mu.Unlock()
	if rpcErr != nil && !aborted {
		s.emit(append(out, Event{Kind: EventError, Err: &RunFailure{
			Backend: "antigravity", Diagnostic: boundTail(rpcErr.Error(), false), FirstTurn: first, Err: rpcErr,
		}})...)
		return
	}
	var res agyPromptResult
	_ = json.Unmarshal(result, &res)
	if res.Usage != nil {
		u := Usage{
			InputTokens:  res.Usage.InputTokens + res.Usage.CachedWriteTokens,
			OutputTokens: res.Usage.OutputTokens,
			CachedTokens: res.Usage.CachedReadTokens,
			Model:        model,
		}
		if s.pricing != nil {
			lctx, lcancel := context.WithTimeout(context.Background(), openRouterLookupTimeout)
			p, ok := s.pricing.Lookup(lctx, model)
			lcancel()
			if ok {
				if usd := p.costUSD(res.Usage.InputTokens, res.Usage.CachedWriteTokens, res.Usage.CachedReadTokens, res.Usage.OutputTokens); usd > 0 {
					u.Credits = usd * creditsPerUSD
					u.Estimate = true
				}
			}
		}
		out = append(out, Event{Kind: EventUsage, Usage: u})
	}
	if res.StopReason == "refusal" && !aborted {
		s.emit(append(out, Event{Kind: EventError, Err: &RunFailure{
			Backend: "antigravity", Diagnostic: "the model refused the turn", FirstTurn: first, Err: errors.New("turn refused"),
		}})...)
		return
	}
	s.mu.Lock()
	s.hadIdle = true
	s.mu.Unlock()
	s.emit(append(out, Event{Kind: EventIdle})...)
}

// Interrupt cancels the in-flight turn. agy answers the pending
// session/prompt with stopReason "cancelled", which ends the turn idle.
func (s *agySession) Interrupt(_ context.Context) error {
	s.mu.Lock()
	if !s.inTurn {
		s.mu.Unlock()
		return nil
	}
	s.interrupted = true
	sid := s.sessionID
	s.mu.Unlock()
	return s.write(map[string]any{"jsonrpc": "2.0", "method": "session/cancel", "params": map[string]any{"sessionId": sid}})
}

func (s *agySession) Close() error {
	s.closeOnce.Do(func() {
		s.cancel()
		close(s.stop)
		_ = s.stdin.Close()
		select {
		case <-s.readDone:
		case <-time.After(3 * time.Second):
		}
		_ = s.reap()
		if s.skillRoot != "" {
			_ = os.RemoveAll(s.skillRoot)
		}
	})
	return nil
}

// agySkillsDir lays the pack's skills out where agy looks for them in a
// workspace directory, <root>/.agents/skills/<name>, and returns root; no
// dirs creates nothing. agy scans .agents/skills in every directory of a
// session's workspace, and additionalDirectories adds one for this
// session alone, so the person's own ~/.gemini is never written.
//
// The skills are COPIED, not symlinked as claude's plugin does: agy skips
// a skill folder that is a symlink to outside the directory it scans
// (verified on agy 1.5.12), so a link loads nothing and says nothing. A
// copy also means an agent editing what it sees in its workspace edits
// the session's copy, never the pack. A skill that cannot be copied is
// skipped rather than failing the session; a name collision is
// first-wins. The caller removes root when the session ends.
func agySkillsDir(dirs []string) (string, error) {
	if len(dirs) == 0 {
		return "", nil
	}
	root, err := os.MkdirTemp("", "gummi-agy-skills-*")
	if err != nil {
		return "", fmt.Errorf("antigravity adapter: creating skill directory: %w", err)
	}
	skills := filepath.Join(root, ".agents", "skills")
	if err := os.MkdirAll(skills, 0o755); err != nil { //nolint:gosec // read by the CLI
		_ = os.RemoveAll(root)
		return "", fmt.Errorf("antigravity adapter: creating skill directory: %w", err)
	}
	for _, dir := range dirs {
		name := filepath.Base(filepath.Clean(dir))
		if name == "" || name == "." || name == string(filepath.Separator) {
			continue
		}
		dst := filepath.Join(skills, name)
		if _, err := os.Lstat(dst); err == nil {
			continue
		}
		if err := os.CopyFS(dst, os.DirFS(dir)); err != nil {
			_ = os.RemoveAll(dst)
		}
	}
	return root, nil
}
