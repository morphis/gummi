package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/morphis/gummi/internal/config"
	"github.com/morphis/gummi/internal/webapi"
)

const (
	// transcribeMaxFrame bounds one WebSocket frame relayed between the page
	// and the transcription server.
	transcribeMaxFrame = 1 << 20
	// transcribeMaxUpload matches OpenAI/Puder's 25 MB multipart audio limit.
	transcribeMaxUpload = 25 << 20
	// transcribeDialTimeout bounds connecting to the upstream realtime socket.
	transcribeDialTimeout = 10 * time.Second
	// transcribeTestTimeout bounds the Settings "Test connection" probe.
	transcribeTestTimeout = 5 * time.Second
)

func (s *Server) transcribeRoutes() {
	s.api("PUT /api/settings/transcribe", s.handleSetTranscribe)
	s.api("POST /api/settings/transcribe/test", s.handleTestTranscribe)
	s.api("GET /api/transcribe/ws", s.handleTranscribeWS)
	s.api("POST /api/transcribe", s.handleTranscribeUpload)
}

// handleSetTranscribe is PUT /api/settings/transcribe: writes the voice
// transcription config and invalidates the workspace so open tabs show or
// hide the composer microphone button at once.
func (s *Server) handleSetTranscribe(w http.ResponseWriter, r *http.Request) {
	var req webapi.TranscribeRequest
	if err := readJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad request body: "+err.Error())
		return
	}
	out, err := s.opt.Workspace.SetTranscribe(r.Context(), req)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.hub.publish(webapi.Change{Kind: webapi.ChangeWorkspace})
	writeJSON(w, http.StatusOK, out)
}

// handleTestTranscribe is POST /api/settings/transcribe/test: probes the
// transcription endpoint's /v1/models route using the request's values (or
// the saved config when a field is omitted) so a person can verify the URL
// and key before or after saving.
func (s *Server) handleTestTranscribe(w http.ResponseWriter, r *http.Request) {
	saved, err := s.opt.Workspace.TranscribeConfig(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	var req webapi.TranscribeRequest
	if r.ContentLength != 0 {
		if err := readJSON(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "bad request body: "+err.Error())
			return
		}
	}
	eff := config.Transcribe{
		URL:   strings.TrimSpace(req.URL),
		Model: strings.TrimSpace(req.Model),
	}
	if eff.URL == "" && saved != nil {
		eff.URL = saved.URL
	}
	if eff.Model == "" && saved != nil {
		eff.Model = saved.Model
	}
	if strings.TrimSpace(req.APIKey) != "" {
		eff.APIKey = strings.TrimSpace(req.APIKey)
	} else if !req.ClearKey && saved != nil {
		eff.APIKey = saved.APIKey
	}
	if err := config.CheckTranscribe(&eff); err != nil {
		writeJSON(w, http.StatusOK, webapi.TranscribeTestResult{OK: false, Error: err.Error()})
		return
	}
	if !eff.Enabled() {
		writeJSON(w, http.StatusOK, webapi.TranscribeTestResult{OK: false, Error: "enter an endpoint URL first"})
		return
	}
	eff = eff.Normalized()

	ctx, cancel := context.WithTimeout(r.Context(), transcribeTestTimeout)
	defer cancel()
	probeReq, err := http.NewRequestWithContext(ctx, http.MethodGet, eff.URL+"/v1/models", nil)
	if err != nil {
		writeJSON(w, http.StatusOK, webapi.TranscribeTestResult{OK: false, Error: err.Error()})
		return
	}
	if key := eff.EffectiveAPIKey(); key != "" {
		probeReq.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := http.DefaultClient.Do(probeReq)
	if err != nil {
		writeJSON(w, http.StatusOK, webapi.TranscribeTestResult{OK: false, Error: "could not reach endpoint: " + err.Error()})
		return
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		writeJSON(w, http.StatusOK, webapi.TranscribeTestResult{OK: false, Error: fmt.Sprintf("authentication failed (HTTP %d) — check API key", resp.StatusCode)})
		return
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		writeJSON(w, http.StatusOK, webapi.TranscribeTestResult{OK: false, Error: fmt.Sprintf("endpoint returned HTTP %d", resp.StatusCode)})
		return
	}

	var list struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	_ = json.Unmarshal(body, &list)
	models := make([]string, 0, len(list.Data))
	for _, m := range list.Data {
		if m.ID != "" {
			models = append(models, m.ID)
		}
	}
	chosen := eff.Model
	if chosen == "" && len(models) > 0 {
		chosen = models[0]
	}
	writeJSON(w, http.StatusOK, webapi.TranscribeTestResult{
		OK:     true,
		Model:  chosen,
		Models: models,
	})
}

// handleTranscribeWS is GET /api/transcribe/ws: an authenticated, same-origin
// WebSocket relay to the configured transcription server's /v1/realtime
// endpoint, injecting the server-side Bearer key.
func (s *Server) handleTranscribeWS(w http.ResponseWriter, r *http.Request) {
	if !isSameOrigin(r) {
		writeError(w, http.StatusForbidden, "cross-origin transcription refused")
		return
	}
	cfg, err := s.opt.Workspace.TranscribeConfig(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	if !cfg.Enabled() {
		writeError(w, http.StatusServiceUnavailable, "voice transcription is not configured")
		return
	}
	upstreamURL, err := realtimeURL(cfg, r.URL.Query())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "invalid transcription URL: "+err.Error())
		return
	}

	dialOpts := &websocket.DialOptions{}
	if key := cfg.EffectiveAPIKey(); key != "" {
		dialOpts.HTTPHeader = http.Header{"Authorization": {"Bearer " + key}}
	}
	dialCtx, dialCancel := context.WithTimeout(r.Context(), transcribeDialTimeout)
	upstream, resp, err := websocket.Dial(dialCtx, upstreamURL, dialOpts)
	dialCancel()
	if err != nil {
		status := http.StatusBadGateway
		msg := "could not connect to transcription server: " + err.Error()
		if resp != nil {
			defer resp.Body.Close()
			if resp.StatusCode >= 400 && resp.StatusCode < 600 {
				status = resp.StatusCode
			}
			if b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096)); len(b) > 0 {
				var apiErr struct {
					Error struct {
						Message string `json:"message"`
					} `json:"error"`
				}
				if json.Unmarshal(b, &apiErr) == nil && apiErr.Error.Message != "" {
					msg = apiErr.Error.Message
				}
			}
		}
		writeError(w, status, msg)
		return
	}
	defer func() { _ = upstream.CloseNow() }()
	upstream.SetReadLimit(transcribeMaxFrame)

	client, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer func() { _ = client.CloseNow() }()
	client.SetReadLimit(transcribeMaxFrame)

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	// Relay client -> upstream and upstream -> client until either closes.
	done := make(chan struct{}, 2)
	go func() {
		_ = relayWS(ctx, upstream, client)
		cancel()
		done <- struct{}{}
	}()
	go func() {
		_ = relayWS(ctx, client, upstream)
		cancel()
		done <- struct{}{}
	}()
	<-done
}

// relayWS copies frames from src to dst until ctx is cancelled or src closes.
func relayWS(ctx context.Context, dst, src *websocket.Conn) error {
	for {
		typ, data, err := src.Read(ctx)
		if err != nil {
			code := websocket.CloseStatus(err)
			if code == websocket.StatusNormalClosure || code == websocket.StatusGoingAway {
				_ = dst.Close(code, "")
			}
			return err
		}
		if err := dst.Write(ctx, typ, data); err != nil {
			return err
		}
	}
}

// handleTranscribeUpload is POST /api/transcribe: proxies a multipart audio
// upload to the configured transcription server's /v1/audio/transcriptions
// endpoint with the server-side Bearer key.
func (s *Server) handleTranscribeUpload(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.opt.Workspace.TranscribeConfig(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	if !cfg.Enabled() {
		writeError(w, http.StatusServiceUnavailable, "voice transcription is not configured")
		return
	}
	ctype := r.Header.Get("Content-Type")
	if !strings.HasPrefix(strings.ToLower(ctype), "multipart/form-data") {
		writeError(w, http.StatusBadRequest, "expected multipart/form-data body")
		return
	}

	body := http.MaxBytesReader(w, r.Body, transcribeMaxUpload)
	upReq, err := http.NewRequestWithContext(r.Context(), http.MethodPost, cfg.URL+"/v1/audio/transcriptions", body)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	upReq.Header.Set("Content-Type", ctype)
	if key := cfg.EffectiveAPIKey(); key != "" {
		upReq.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := http.DefaultClient.Do(upReq)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "audio file exceeds 25 MB limit")
			return
		}
		writeError(w, http.StatusBadGateway, "transcription server unreachable: "+err.Error())
		return
	}
	defer resp.Body.Close()

	if ct := resp.Header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, io.LimitReader(resp.Body, 4<<20))
}

// realtimeURL builds the upstream ws(s)://…/v1/realtime URL from cfg and
// validated query parameters (sample_rate).
func realtimeURL(cfg *config.Transcribe, clientQuery url.Values) (string, error) {
	u, err := url.Parse(cfg.URL)
	if err != nil {
		return "", err
	}
	switch u.Scheme {
	case "https":
		u.Scheme = "wss"
	case "http":
		u.Scheme = "ws"
	default:
		return "", fmt.Errorf("unsupported scheme %q", u.Scheme)
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/v1/realtime"
	q := url.Values{}
	if cfg.Model != "" {
		q.Set("model", cfg.Model)
	}
	if sr := strings.TrimSpace(clientQuery.Get("sample_rate")); sr != "" {
		if n, err := strconv.Atoi(sr); err == nil && n >= 8000 && n <= 48000 {
			q.Set("sample_rate", strconv.Itoa(n))
		}
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}
