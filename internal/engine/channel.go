package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/atomicfile"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/sessionmint"
)

const (
	channelReadToolName       = "channel_read"
	channelPostToolName       = "channel_post"
	channelOpenThreadToolName = "channel_open_thread"
	channelThreadReadToolName = "channel_thread_read"

	memoryChannel = "channel"

	maxChannelMemoryInline = 3 << 10
)

const channelToolHint = `You are working inside a gummi channel thread. You have four channel tools:
- channel_read: read recent top-level messages and active threads in this channel so you avoid duplicating work.
- channel_post: post a concise top-level update (milestone, summary, alert) into the channel stream, attributed to this thread.
- channel_open_thread: open a new sibling thread in this channel for a distinct issue or opportunity you discovered (subject to the channel's pool and auto-spawn setting).
- channel_thread_read: read the recent turns of another thread in this channel (read-only).
You can also read and update shared channel memory with memory_read / memory_write using which="channel".`

func channelTools() []agent.ToolDef {
	return []agent.ToolDef{
		mkTool(channelReadToolName,
			"Read recent top-level messages and active threads in this channel so parallel threads avoid duplicating work.",
			map[string]any{
				"limit":           map[string]any{"type": "integer", "description": "Maximum top-level messages to return (default 25, max 100)."},
				"include_threads": map[string]any{"type": "boolean", "description": "Include a compact list of threads in this channel (default true)."},
			}),
		mkTool(channelPostToolName,
			"Post a top-level update into this channel's stream, attributed to this thread.",
			map[string]any{
				"text": str("The message to post to the channel."),
			}, "text"),
		mkTool(channelOpenThreadToolName,
			"Post a new top-level message in this channel and start a sibling thread session under it. Carves envelope from the channel pool.",
			map[string]any{
				"message":  str("The top-level message posted to the channel stream."),
				"prompt":   str("Optional opening prompt for the new thread (defaults to message)."),
				"envelope": map[string]any{"type": "integer", "description": "Optional budget in credits (cents); defaults to the channel's default thread envelope."},
				"backend":  str("Optional agent backend override (claude, copilot, opencode, antigravity, codex)."),
				"model":    str("Optional model override."),
			}, "message"),
		mkTool(channelThreadReadToolName,
			"Read the recent conversation turns of a sibling thread in this same channel (read-only).",
			map[string]any{
				"session": str("The sibling thread's session id (e.g. FF-123)."),
				"turns":   map[string]any{"type": "integer", "description": "How many recent messages to return (default 8)."},
			}, "session"),
	}
}

// ChannelPostOpts configures an interactive channel message post.
type ChannelPostOpts struct {
	AuthorType  string
	AuthorName  string
	Attachments []string
	StartThread bool
	Backend     string
	Model       string
	Effort      string
	Envelope    int
}

// CreateChannel creates a new channel with sensible defaults (DESIGN §34).
func (e *Engine) CreateChannel(ctx context.Context, rawName, brief string) (domain.Channel, error) {
	id, err := domain.ParseChannelID(rawName)
	if err != nil {
		return domain.Channel{}, err
	}
	ch := domain.Channel{
		ID:              id,
		Instructions:    strings.TrimSpace(brief),
		Pool:            domain.DefaultChannelPool,
		DefaultEnvelope: domain.DefaultChannelThreadEnv,
		AutoSpawn:       true,
		MaxConcurrent:   domain.DefaultChannelMaxConcurrent,
	}
	if err := e.cfg.Store.CreateChannel(ctx, &ch); err != nil {
		return domain.Channel{}, err
	}
	return ch, nil
}

// detectMentionedBackend checks whether body mentions @agent or a specific
// backend (@claude, @codex, @opencode, @agy, @antigravity, @copilot).
// Returns (mentioned, backendOverride).
func detectMentionedBackend(body string) (bool, string) {
	lower := strings.ToLower(body)
	for _, field := range strings.Fields(lower) {
		tok := strings.TrimRight(field, ":,.;!?")
		switch tok {
		case "@agent":
			return true, ""
		case "@claude":
			return true, "claude"
		case "@codex":
			return true, "codex"
		case "@opencode":
			return true, "opencode"
		case "@agy", "@antigravity":
			return true, "antigravity"
		case "@copilot":
			return true, "copilot"
		}
	}
	return false, ""
}

// PostChannelMessage appends a top-level message to channelID. If the message
// mentions an agent (or opts.StartThread is true), it also mints and starts a
// thread session under that message.
func (e *Engine) PostChannelMessage(ctx context.Context, channelID domain.ChannelID, body string, opts ChannelPostOpts) (domain.ChannelMessage, *domain.Session, error) {
	ch, err := e.cfg.Store.GetChannel(ctx, channelID)
	if err != nil {
		return domain.ChannelMessage{}, nil, err
	}
	body = strings.TrimSpace(body)
	if body == "" && len(opts.Attachments) == 0 {
		return domain.ChannelMessage{}, nil, errors.New("message body is empty")
	}
	authorType := opts.AuthorType
	if authorType == "" {
		authorType = domain.ChannelAuthorHuman
	}
	authorName := strings.TrimSpace(opts.AuthorName)
	if authorName == "" && authorType == domain.ChannelAuthorHuman {
		authorName = "You"
	}

	mentioned, mentionBackend := detectMentionedBackend(body)
	startThread := opts.StartThread || mentioned

	msg := domain.ChannelMessage{
		ChannelID:   ch.ID,
		AuthorType:  authorType,
		AuthorName:  authorName,
		Body:        body,
		Attachments: opts.Attachments,
		CreatedAt:   time.Now().UTC(),
	}
	if err := e.cfg.Store.CreateChannelMessage(ctx, &msg); err != nil {
		return domain.ChannelMessage{}, nil, err
	}

	if !startThread {
		return msg, nil, nil
	}

	backend := opts.Backend
	model := opts.Model
	effort := opts.Effort
	if backend == "" && mentionBackend != "" {
		backend = mentionBackend
	}
	if backend == "" && model == "" {
		backend = ch.DefaultBackend
		model = ch.DefaultModel
	}
	if effort == "" {
		effort = ch.DefaultEffort
	}

	env := opts.Envelope
	if env <= 0 {
		env = ch.DefaultEnvelope
	}
	if env <= 0 {
		env = domain.DefaultChannelThreadEnv
	}

	sess, err := e.startChannelThread(ctx, ch, &msg, body, env, backend, model, effort, opts.Attachments)
	if err != nil {
		return msg, nil, err
	}
	return msg, &sess, nil
}

func (e *Engine) startChannelThread(ctx context.Context, ch domain.Channel, msg *domain.ChannelMessage, prompt string, envelope int, backend, model, effort string, images []string) (domain.Session, error) {
	if ch.Pool > 0 {
		_, reserved, err := e.cfg.Store.ChannelPoolCommitted(ctx, ch.ID)
		if err != nil {
			return domain.Session{}, err
		}
		avail := ch.Pool - reserved
		if avail <= 0 {
			return domain.Session{}, fmt.Errorf("channel #%s pool ($%.2f) is exhausted; raise the pool in channel Info", ch.ID, float64(ch.Pool)/100)
		}
		if envelope > avail {
			envelope = avail
		}
	}

	sess, err := sessionmint.Mint(ctx, e.cfg.Store, e.cfg.Workspace, sessionmint.Input{
		Description:    prompt,
		Envelope:       envelope,
		SessionBackend: backend,
		SessionModel:   model,
		SessionEffort:  effort,
		ChannelID:      ch.ID,
		RootMessageID:  msg.ID,
	})
	if err != nil {
		return domain.Session{}, err
	}
	if err := e.cfg.Store.AttachMessageThread(ctx, msg.ID, sess.ID); err != nil {
		return sess, err
	}
	msg.SessionID = sess.ID
	msg.IsThreadRoot = true

	// Kick off the thread session asynchronously so the HTTP/MCP call returns
	// immediately while the agent streams its reply.
	ff, err := e.OpenFreeform(ctx, sess)
	if err == nil {
		turnCtx := context.WithoutCancel(ctx)
		go func() {
			if len(images) > 0 {
				refs := make([]AttachmentRef, 0, len(images))
				for _, ref := range images {
					refs = append(refs, AttachmentRef{ID: ref})
				}
				_ = ff.SendTurn(turnCtx, prompt, refs)
				return
			}
			_ = ff.Send(turnCtx, prompt)
		}()
	}
	return sess, nil
}

// channelSystemHint returns the channel brief and inlined channel memory for a
// session belonging to a channel.
func (e *Engine) channelSystemHint(ctx context.Context, f domain.Session) string {
	if f.ChannelID == "" {
		return ""
	}
	ch, err := e.cfg.Store.GetChannel(ctx, f.ChannelID)
	if err != nil {
		return channelToolHint
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Channel: #%s\n", ch.ID)
	if ch.Topic != "" {
		fmt.Fprintf(&b, "Topic: %s\n", ch.Topic)
	}
	if ch.Instructions != "" {
		fmt.Fprintf(&b, "\nStanding instructions for #%s:\n%s\n", ch.ID, ch.Instructions)
	}
	if mem, ok := e.ReadChannelMemory(ch.ID); ok && strings.TrimSpace(mem) != "" {
		if len(mem) > maxChannelMemoryInline {
			mem = mem[:maxChannelMemoryInline] + "\n…(truncated; call memory_read(which=\"channel\") for the full file)"
		}
		fmt.Fprintf(&b, "\nChannel memory (.gummi/memory/channels/%s.md):\n%s\n", ch.ID, mem)
	}
	b.WriteString("\n")
	b.WriteString(channelToolHint)
	return b.String()
}

// ReadChannelMemory returns a channel's shared memory markdown file if present.
func (e *Engine) ReadChannelMemory(id domain.ChannelID) (string, bool) {
	if e.cfg.Workspace.Root == "" || !id.Valid() {
		return "", false
	}
	s, _, ok, err := readMemoryFile(e.cfg.Workspace.ChannelMemoryFile(id), maxMemoryFile)
	if err != nil || !ok {
		return "", false
	}
	return s, true
}

// WriteChannelMemory writes or appends to a channel's shared memory markdown file.
func (e *Engine) WriteChannelMemory(id domain.ChannelID, content string, addTo bool) error {
	if e.cfg.Workspace.Root == "" {
		return errors.New("no workspace: engine has no .gummi")
	}
	if !id.Valid() {
		return fmt.Errorf("invalid channel id %q", id)
	}
	path := e.cfg.Workspace.ChannelMemoryFile(id)
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	out := content
	if addTo {
		if prev, ok := e.ReadChannelMemory(id); ok && prev != "" {
			if !strings.HasSuffix(prev, "\n") {
				prev += "\n"
			}
			out = prev + content
		}
	}
	if len(out) > maxMemoryFile {
		return fmt.Errorf("channel memory exceeds %d byte cap", maxMemoryFile)
	}
	return atomicfile.Write(path, []byte(out), 0o644)
}

func (e *Engine) handleChannelTool(s *Conversation, tc *agent.ToolCall) {
	if tc == nil {
		return
	}
	f, err := e.cfg.Store.GetSession(context.Background(), s.Session.ID)
	if err != nil || f.ChannelID == "" {
		e.resolveNow(s, tc.ID, tc.Name+" is only available inside a channel thread")
		return
	}
	switch tc.Name {
	case channelReadToolName:
		e.resolveNow(s, tc.ID, e.toolChannelRead(f.ChannelID, tc.Args))
	case channelPostToolName:
		e.resolveNow(s, tc.ID, e.toolChannelPost(f, tc.Args))
	case channelOpenThreadToolName:
		e.resolveNow(s, tc.ID, e.toolChannelOpenThread(f, tc.Args))
	case channelThreadReadToolName:
		e.resolveNow(s, tc.ID, e.toolChannelThreadRead(f.ChannelID, tc.Args))
	default:
		e.resolveNow(s, tc.ID, fmt.Sprintf("unknown channel tool %q", tc.Name))
	}
}

func (e *Engine) toolChannelRead(cid domain.ChannelID, raw json.RawMessage) string {
	var a struct {
		Limit          int   `json:"limit"`
		IncludeThreads *bool `json:"include_threads"`
	}
	_ = json.Unmarshal(raw, &a)
	if a.Limit <= 0 || a.Limit > 100 {
		a.Limit = 25
	}
	incThreads := a.IncludeThreads == nil || *a.IncludeThreads
	ctx := context.Background()
	msgs, err := e.cfg.Store.ListChannelMessages(ctx, cid, a.Limit)
	if err != nil {
		return "channel_read failed: " + err.Error()
	}
	var b strings.Builder
	fmt.Fprintf(&b, "#%s — last %d messages:\n", cid, len(msgs))
	for _, m := range msgs {
		ts := m.CreatedAt.UTC().Format("15:04")
		if m.IsThreadRoot && m.SessionID != "" {
			fmt.Fprintf(&b, "- [%s] %s (%s, thread %s): %s\n", ts, m.AuthorName, m.AuthorType, m.SessionID, m.Body)
		} else if m.SessionID != "" {
			fmt.Fprintf(&b, "- [%s] %s (from %s): %s\n", ts, m.AuthorName, m.SessionID, m.Body)
		} else {
			fmt.Fprintf(&b, "- [%s] %s: %s\n", ts, m.AuthorName, m.Body)
		}
	}
	if incThreads {
		sessions, err := e.cfg.Store.ListChannelSessions(ctx, cid)
		if err == nil && len(sessions) > 0 {
			b.WriteString("\nThreads in #" + string(cid) + ":\n")
			for _, sess := range sessions {
				st := string(sess.Stage)
				if ff := e.Freeform(sess.ID); ff != nil && ff.Busy() {
					st = "working"
				}
				fmt.Fprintf(&b, "- %s (%s): %s [$%.2f / $%.2f]\n",
					sess.ID, st, sess.Title, sess.Spend.Credits/100, float64(sess.Budget.Envelope)/100)
			}
		}
	}
	return b.String()
}

func (e *Engine) toolChannelPost(caller domain.Session, raw json.RawMessage) string {
	var a struct {
		Text string `json:"text"`
	}
	_ = json.Unmarshal(raw, &a)
	text := strings.TrimSpace(a.Text)
	if text == "" {
		return "channel_post: text is required"
	}
	msg := domain.ChannelMessage{
		ChannelID:  caller.ChannelID,
		AuthorType: domain.ChannelAuthorAgent,
		AuthorName: "Agent",
		SessionID:  caller.ID,
		Body:       text,
		CreatedAt:  time.Now().UTC(),
	}
	if err := e.cfg.Store.CreateChannelMessage(context.Background(), &msg); err != nil {
		return "channel_post failed: " + err.Error()
	}
	return fmt.Sprintf("posted to #%s (message %d)", caller.ChannelID, msg.ID)
}

func (e *Engine) toolChannelOpenThread(caller domain.Session, raw json.RawMessage) string {
	var a struct {
		Message  string `json:"message"`
		Prompt   string `json:"prompt"`
		Envelope int    `json:"envelope"`
		Backend  string `json:"backend"`
		Model    string `json:"model"`
	}
	_ = json.Unmarshal(raw, &a)
	msgText := strings.TrimSpace(a.Message)
	if msgText == "" {
		return "channel_open_thread: message is required"
	}
	ctx := context.Background()
	ch, err := e.cfg.Store.GetChannel(ctx, caller.ChannelID)
	if err != nil {
		return "channel_open_thread failed: " + err.Error()
	}
	if !ch.AutoSpawn {
		return fmt.Sprintf("channel_open_thread refused: auto-spawn is disabled on #%s", ch.ID)
	}
	if ch.MaxConcurrent > 0 {
		sessions, err := e.cfg.Store.ListChannelSessions(ctx, ch.ID)
		if err == nil {
			active := 0
			for _, sess := range sessions {
				if ff := e.Freeform(sess.ID); ff != nil && ff.Busy() {
					active++
				}
			}
			if active >= ch.MaxConcurrent {
				return fmt.Sprintf("channel_open_thread refused: #%s already has %d active threads (max %d)", ch.ID, active, ch.MaxConcurrent)
			}
		}
	}
	prompt := strings.TrimSpace(a.Prompt)
	if prompt == "" {
		prompt = msgText
	}
	msg := domain.ChannelMessage{
		ChannelID:  ch.ID,
		AuthorType: domain.ChannelAuthorAgent,
		AuthorName: "Agent",
		Body:       msgText,
		CreatedAt:  time.Now().UTC(),
	}
	if err := e.cfg.Store.CreateChannelMessage(ctx, &msg); err != nil {
		return "channel_open_thread failed: " + err.Error()
	}
	env := a.Envelope
	if env <= 0 {
		env = ch.DefaultEnvelope
	}
	backend := a.Backend
	model := a.Model
	if backend == "" && model == "" {
		backend = ch.DefaultBackend
		model = ch.DefaultModel
	}
	sess, err := e.startChannelThread(ctx, ch, &msg, prompt, env, backend, model, ch.DefaultEffort, nil)
	if err != nil {
		return "channel_open_thread failed: " + err.Error()
	}
	return fmt.Sprintf("opened thread %s in #%s (message %d)", sess.ID, ch.ID, msg.ID)
}

func (e *Engine) toolChannelThreadRead(cid domain.ChannelID, raw json.RawMessage) string {
	var a struct {
		Session string `json:"session"`
		Turns   int    `json:"turns"`
	}
	_ = json.Unmarshal(raw, &a)
	if a.Turns <= 0 || a.Turns > 40 {
		a.Turns = 8
	}
	ctx := context.Background()
	target, err := e.cfg.Store.ResolveSession(ctx, a.Session)
	if err != nil {
		return "channel_thread_read: " + err.Error()
	}
	if target.ChannelID != cid {
		return fmt.Sprintf("channel_thread_read refused: %s does not belong to #%s", target.ID, cid)
	}
	events, err := e.cfg.Store.Events(ctx, target.ID)
	if err != nil {
		return "channel_thread_read failed: " + err.Error()
	}
	var lines []string
	for _, ev := range events {
		if ev.Payload == "" {
			continue
		}
		lines = append(lines, fmt.Sprintf("[%s] %s", ev.Kind, ev.Payload))
	}
	if len(lines) > a.Turns {
		lines = lines[len(lines)-a.Turns:]
	}
	if len(lines) == 0 {
		return fmt.Sprintf("%s (%s): no turns recorded yet", target.ID, target.Title)
	}
	return fmt.Sprintf("%s (%s) — last %d entries:\n%s", target.ID, target.Title, len(lines), strings.Join(lines, "\n"))
}
