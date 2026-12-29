// Package webclient is a Go HTTP + SSE client for `gummi web`'s JSON contract
// (internal/webapi). It lets a local TUI attach to a running `gummi web` host
// over loopback without duplicating workspace orchestration or weakening the
// host's pairing and same-origin boundaries.
package webclient

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/morphis/gummi/internal/webapi"
)

const (
	cookieName     = "gummi_web"
	defaultTimeout = 35 * time.Second
)

// Config configures a Client targeting one `gummi web` server.
type Config struct {
	// Addr is host:port (typically loopback, e.g. "127.0.0.1:7878").
	Addr string
	// TLS connects using https. On loopback, self-signed certificates are
	// tolerated (matching `gummi web pair`).
	TLS bool
	// Token is the paired device token sent in the gummi_web cookie.
	Token string
	// UserAgent identifies this client in `gummi web devices` and presence.
	// Defaults to a gummi-tui UA for the current OS.
	UserAgent string
	// HTTPClient overrides the underlying transport (for tests).
	HTTPClient *http.Client
	// StreamClient overrides the SSE transport (no request timeout).
	StreamClient *http.Client
}

// Client talks to one running `gummi web` server.
type Client struct {
	baseURL      string
	origin       string
	host         string
	userAgent    string
	httpClient   *http.Client
	streamClient *http.Client

	mu    sync.RWMutex
	token string
}

// APIError is a non-200 / 202-question response carrying webapi.Error.
type APIError struct {
	Status int
	Body   webapi.Error
}

func (e *APIError) Error() string {
	if e.Body.Text != "" && (e.Status == webapi.StatusQuestion || e.Body.Error == webapi.ConflictBusy) {
		return e.Body.Text
	}
	if e.Body.Error != "" {
		return e.Body.Error
	}
	return fmt.Sprintf("server returned %s", http.StatusText(e.Status))
}

// IsQuestion reports whether the server answered 202 Accepted asking for
// confirmation, missing input, or a new session.
func (e *APIError) IsQuestion() bool {
	return e.Status == webapi.StatusQuestion && webapi.IsQuestion(e.Body.Error)
}

// New builds a Client from cfg.
func New(cfg Config) (*Client, error) {
	addr := strings.TrimSpace(cfg.Addr)
	if addr == "" {
		return nil, errors.New("webclient: server address is required")
	}
	scheme := "http"
	if cfg.TLS {
		scheme = "https"
	}
	baseURL := scheme + "://" + addr
	u, err := url.Parse(baseURL)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("webclient: invalid address %q", addr)
	}
	ua := cfg.UserAgent
	if ua == "" {
		ua = defaultUserAgent()
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = newHTTPClient(cfg.TLS, defaultTimeout)
	}
	sc := cfg.StreamClient
	if sc == nil {
		sc = newHTTPClient(cfg.TLS, 0)
	}
	return &Client{
		baseURL:      baseURL,
		origin:       scheme + "://" + u.Host,
		host:         strings.ToLower(u.Host),
		userAgent:    ua,
		httpClient:   hc,
		streamClient: sc,
		token:        cfg.Token,
	}, nil
}

func newHTTPClient(tlsOn bool, timeout time.Duration) *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	if tlsOn {
		tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // local loopback server; matches cmd/gummi/web.go adminClient
	}
	return &http.Client{Transport: tr, Timeout: timeout}
}

func defaultUserAgent() string {
	switch runtime.GOOS {
	case "darwin":
		return "gummi-tui (Macintosh)"
	case "windows":
		return "gummi-tui (Windows)"
	default:
		return "gummi-tui (Linux)"
	}
}

// BaseURL returns the server URL (e.g. "http://127.0.0.1:7878").
func (c *Client) BaseURL() string { return c.baseURL }

// HostOrigin returns the lowercased host:port key matching the server's
// device-origin binding (e.g. "127.0.0.1:7878").
func (c *Client) HostOrigin() string { return c.host }

// Token returns the current device token.
func (c *Client) Token() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.token
}

// SetToken replaces the device token sent on subsequent requests.
func (c *Client) SetToken(token string) {
	c.mu.Lock()
	c.token = token
	c.mu.Unlock()
}

func (c *Client) newRequest(ctx context.Context, method, path string, body any) (*http.Request, error) {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, r)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", c.userAgent)
	req.Header.Set("Origin", c.origin)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if tok := c.Token(); tok != "" {
		req.Header.Set("Cookie", cookieName+"="+tok)
	}
	return req, nil
}

func (c *Client) doJSON(ctx context.Context, method, path string, in, out any) error {
	req, err := c.newRequest(ctx, method, path, in)
	if err != nil {
		return err
	}
	res, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	// Capture any renewed device cookie from the server.
	for _, ck := range res.Cookies() {
		if ck.Name == cookieName && ck.Value != "" {
			c.SetToken(ck.Value)
		}
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	if err != nil {
		return err
	}
	if res.StatusCode == webapi.StatusQuestion || res.StatusCode >= 400 {
		var apiErr webapi.Error
		if json.Unmarshal(raw, &apiErr) != nil {
			apiErr.Error = strings.TrimSpace(string(raw))
		}
		return &APIError{Status: res.StatusCode, Body: apiErr}
	}
	if out != nil && len(raw) > 0 && res.StatusCode != http.StatusNoContent {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("decoding %s %s: %w", method, path, err)
		}
	}
	return nil
}

// doRaw sends a prepared request and decodes the JSON answer the way doJSON
// does, for the calls whose body is not JSON.
func doRaw[T any](c *Client, req *http.Request) (T, error) {
	var out T
	res, err := c.httpClient.Do(req)
	if err != nil {
		return out, err
	}
	defer func() { _ = res.Body.Close() }()
	for _, ck := range res.Cookies() {
		if ck.Name == cookieName && ck.Value != "" {
			c.SetToken(ck.Value)
		}
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	if err != nil {
		return out, err
	}
	if res.StatusCode >= 400 {
		var apiErr webapi.Error
		if json.Unmarshal(raw, &apiErr) != nil {
			apiErr.Error = strings.TrimSpace(string(raw))
		}
		return out, &APIError{Status: res.StatusCode, Body: apiErr}
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return out, fmt.Errorf("decoding %s %s: %w", req.Method, req.URL.Path, err)
	}
	return out, nil
}

// Identity queries GET /api/identity.
func (c *Client) Identity(ctx context.Context) (webapi.Identity, error) {
	var out webapi.Identity
	err := c.doJSON(ctx, http.MethodGet, "/api/identity", nil, &out)
	return out, err
}

// RequestPairing asks the server to print a fresh pairing code in its terminal
// (POST /api/pair/request).
func (c *Client) RequestPairing(ctx context.Context) error {
	return c.doJSON(ctx, http.MethodPost, "/api/pair/request", nil, nil)
}

// Pair redeems a pairing code (POST /api/pair), updating the client's token
// from the returned Set-Cookie header and returning that token to persist.
func (c *Client) Pair(ctx context.Context, code, name string) (webapi.PairResponse, string, error) {
	var out webapi.PairResponse
	err := c.doJSON(ctx, http.MethodPost, "/api/pair", webapi.PairRequest{
		Code: strings.TrimSpace(code),
		Name: strings.TrimSpace(name),
	}, &out)
	if err != nil {
		return webapi.PairResponse{}, "", err
	}
	return out, c.Token(), nil
}

// Workspace fetches GET /api/workspace.
func (c *Client) Workspace(ctx context.Context) (webapi.Workspace, error) {
	var out webapi.Workspace
	err := c.doJSON(ctx, http.MethodGet, "/api/workspace", nil, &out)
	return out, err
}

// Session fetches GET /api/sessions/{id}.
func (c *Client) Session(ctx context.Context, id string) (webapi.Session, error) {
	var out webapi.Session
	err := c.doJSON(ctx, http.MethodGet, "/api/sessions/"+url.PathEscape(id), nil, &out)
	return out, err
}

// Thread fetches GET /api/sessions/{id}/thread.
func (c *Client) Thread(ctx context.Context, id string, after int64) (webapi.Thread, error) {
	path := "/api/sessions/" + url.PathEscape(id) + "/thread"
	if after > 0 {
		path += "?after=" + strconv.FormatInt(after, 10)
	}
	var out webapi.Thread
	err := c.doJSON(ctx, http.MethodGet, path, nil, &out)
	return out, err
}

// Live fetches GET /api/sessions/{id}/live.
func (c *Client) Live(ctx context.Context, id string) (webapi.Live, error) {
	var out webapi.Live
	err := c.doJSON(ctx, http.MethodGet, "/api/sessions/"+url.PathEscape(id)+"/live", nil, &out)
	return out, err
}

// Swarm fetches GET /api/sessions/{id}/swarm.
func (c *Client) Swarm(ctx context.Context, id string) (webapi.Swarm, error) {
	var out webapi.Swarm
	err := c.doJSON(ctx, http.MethodGet, "/api/sessions/"+url.PathEscape(id)+"/swarm", nil, &out)
	return out, err
}

// Form fetches GET /api/form (default envelope and live model catalogs).
func (c *Client) Form(ctx context.Context) (webapi.Form, error) {
	var out webapi.Form
	err := c.doJSON(ctx, http.MethodGet, "/api/form", nil, &out)
	return out, err
}

// Fleet fetches GET /api/fleet for [from, to]. A zero from requests "all".
func (c *Client) Fleet(ctx context.Context, from, to time.Time) (webapi.Fleet, error) {
	q := url.Values{}
	if from.IsZero() {
		q.Set("from", "all")
	} else {
		q.Set("from", from.UTC().Format(time.RFC3339))
	}
	if !to.IsZero() {
		q.Set("to", to.UTC().Format(time.RFC3339))
	}
	var out webapi.Fleet
	err := c.doJSON(ctx, http.MethodGet, "/api/fleet?"+q.Encode(), nil, &out)
	return out, err
}

// Settings fetches GET /api/settings.
func (c *Client) Settings(ctx context.Context) (webapi.Settings, error) {
	var out webapi.Settings
	err := c.doJSON(ctx, http.MethodGet, "/api/settings", nil, &out)
	return out, err
}

// SetSettings updates workspace settings (PUT /api/settings).
func (c *Client) SetSettings(ctx context.Context, req webapi.SettingsRequest) (webapi.Settings, error) {
	var out webapi.Settings
	err := c.doJSON(ctx, http.MethodPut, "/api/settings", req, &out)
	return out, err
}

// SetAgent updates the workspace default agent and model (PUT /api/settings/agent).
func (c *Client) SetAgent(ctx context.Context, req webapi.AgentRequest) (webapi.Settings, error) {
	var out webapi.Settings
	err := c.doJSON(ctx, http.MethodPut, "/api/settings/agent", req, &out)
	return out, err
}

// SetSwarm updates the workspace default orchestrator and executor models
// for swarms and teamwork (PUT /api/settings/swarm).
func (c *Client) SetSwarm(ctx context.Context, req webapi.SwarmModels) (webapi.Settings, error) {
	var out webapi.Settings
	err := c.doJSON(ctx, http.MethodPut, "/api/settings/swarm", req, &out)
	return out, err
}

// FirstRun fetches GET /api/firstrun.
func (c *Client) FirstRun(ctx context.Context) (webapi.FirstRun, error) {
	var out webapi.FirstRun
	err := c.doJSON(ctx, http.MethodGet, "/api/firstrun", nil, &out)
	return out, err
}

// AnswerFirstRun submits POST /api/firstrun.
func (c *Client) AnswerFirstRun(ctx context.Context, req webapi.FirstRunRequest) (webapi.FirstRunDone, error) {
	var out webapi.FirstRunDone
	err := c.doJSON(ctx, http.MethodPost, "/api/firstrun", req, &out)
	return out, err
}

// CreateSession submits POST /api/sessions.
func (c *Client) CreateSession(ctx context.Context, req webapi.CreateSessionRequest) (webapi.Session, error) {
	var out webapi.Session
	err := c.doJSON(ctx, http.MethodPost, "/api/sessions", req, &out)
	return out, err
}

// Send submits a composer line (POST /api/sessions/{id}/send).
func (c *Client) Send(ctx context.Context, id string, req webapi.SendRequest) (webapi.SendResponse, error) {
	var out webapi.SendResponse
	err := c.doJSON(ctx, http.MethodPost, "/api/sessions/"+url.PathEscape(id)+"/send", req, &out)
	return out, err
}

// PutAttachment uploads one image (POST /api/attachments): the raw bytes as
// the body, the file's name percent-encoded in X-Filename, the way the page
// does. The server sniffs the type, so contentType is display only. The
// reference it returns is what a later Send or CreateSession names.
func (c *Client) PutAttachment(ctx context.Context, body io.Reader, name, contentType string) (webapi.AttachmentRef, error) {
	// a little over the server's 5 MB cap: enough for it to refuse the file
	// itself, with its own message, rather than see a silently cut one
	data, err := io.ReadAll(io.LimitReader(body, 6<<20))
	if err != nil {
		return webapi.AttachmentRef{}, err
	}
	req, err := c.newRequest(ctx, http.MethodPost, "/api/attachments", nil)
	if err != nil {
		return webapi.AttachmentRef{}, err
	}
	req.Body = io.NopCloser(bytes.NewReader(data))
	req.ContentLength = int64(len(data))
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("X-Filename", url.QueryEscape(name))
	return doRaw[webapi.AttachmentRef](c, req)
}

// Composer classifies text and returns slash/file completions for session id
// (POST /api/sessions/{id}/composer).
func (c *Client) Composer(ctx context.Context, id, text string) (webapi.Composer, error) {
	var out webapi.Composer
	err := c.doJSON(ctx, http.MethodPost, "/api/sessions/"+url.PathEscape(id)+"/composer", webapi.SendRequest{Text: text}, &out)
	return out, err
}

// Answer answers a pinned decision (POST /api/sessions/{id}/answer).
func (c *Client) Answer(ctx context.Context, id string, req webapi.AnswerRequest) (webapi.Session, error) {
	var out webapi.Session
	err := c.doJSON(ctx, http.MethodPost, "/api/sessions/"+url.PathEscape(id)+"/answer", req, &out)
	return out, err
}

// Action runs a session action (POST /api/sessions/{id}/actions/{action}).
// When the action deleted the session (server returns {"ok": true}), the
// returned *webapi.Session is nil with nil error.
func (c *Client) Action(ctx context.Context, id, action string, req webapi.ActionRequest) (*webapi.Session, error) {
	httpReq, err := c.newRequest(ctx, http.MethodPost, "/api/sessions/"+url.PathEscape(id)+"/actions/"+url.PathEscape(action), req)
	if err != nil {
		return nil, err
	}
	res, err := c.httpClient.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer func() { _ = res.Body.Close() }()
	for _, ck := range res.Cookies() {
		if ck.Name == cookieName && ck.Value != "" {
			c.SetToken(ck.Value)
		}
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	if err != nil {
		return nil, err
	}
	if res.StatusCode == webapi.StatusQuestion || res.StatusCode >= 400 {
		var apiErr webapi.Error
		if json.Unmarshal(raw, &apiErr) != nil {
			apiErr.Error = strings.TrimSpace(string(raw))
		}
		return nil, &APIError{Status: res.StatusCode, Body: apiErr}
	}
	var sess webapi.Session
	if err := json.Unmarshal(raw, &sess); err != nil {
		return nil, fmt.Errorf("decoding action %s response: %w", action, err)
	}
	if sess.ID == "" {
		return nil, nil
	}
	return &sess, nil
}

// Rewind calls POST /api/sessions/{id}/rewind.
func (c *Client) Rewind(ctx context.Context, id string, back int) (webapi.Rewound, error) {
	var out webapi.Rewound
	err := c.doJSON(ctx, http.MethodPost, "/api/sessions/"+url.PathEscape(id)+"/rewind", webapi.RewindRequest{Back: back}, &out)
	return out, err
}

// Unqueue calls POST /api/sessions/{id}/queue/{n}/take.
func (c *Client) Unqueue(ctx context.Context, id string, n int) (webapi.Unqueued, error) {
	var out webapi.Unqueued
	err := c.doJSON(ctx, http.MethodPost, "/api/sessions/"+url.PathEscape(id)+"/queue/"+strconv.Itoa(n)+"/take", nil, &out)
	return out, err
}

// Focus tells the server which session this event stream currently views so
// live deltas for that session are pushed inline (POST /api/events/focus).
func (c *Client) Focus(ctx context.Context, streamID, sessionID string) error {
	if streamID == "" {
		return nil
	}
	return c.doJSON(ctx, http.MethodPost, "/api/events/focus", webapi.FocusRequest{
		Stream:  streamID,
		Session: sessionID,
	}, nil)
}

// Restart asks the web host to restart in place (POST /api/restart).
func (c *Client) Restart(ctx context.Context) error {
	return c.doJSON(ctx, http.MethodPost, "/api/restart", nil, nil)
}
