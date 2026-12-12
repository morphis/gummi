package web

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/webapi"
)

func TestTranscribeSettingsTestAndProxy(t *testing.T) {
	const wantKey = "pud_test_secret_123"

	// Fake Puder server serving /v1/models, /v1/realtime, and /v1/audio/transcriptions.
	fakePuder := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+wantKey {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"message":"invalid api key"}}`))
			return
		}
		switch r.URL.Path {
		case "/v1/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"cohere-transcribe-2-nano"}]}`))
		case "/v1/realtime":
			if r.URL.Query().Get("model") != "cohere-transcribe-2-nano" || r.URL.Query().Get("sample_rate") != "16000" {
				http.Error(w, "bad query: "+r.URL.RawQuery, http.StatusBadRequest)
				return
			}
			conn, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			defer func() { _ = conn.CloseNow() }()
			ctx := r.Context()
			for {
				typ, data, err := conn.Read(ctx)
				if err != nil {
					return
				}
				if typ == websocket.MessageBinary {
					// Echo a partial event upon receiving PCM audio.
					_ = conn.Write(ctx, websocket.MessageText, []byte(`{"type":"conversation.item.input_audio_transcription.partial","transcript":"hello world"}`))
					continue
				}
				if strings.Contains(string(data), "input_audio_buffer.commit") {
					_ = conn.Write(ctx, websocket.MessageText, []byte(`{"type":"conversation.item.input_audio_transcription.completed","transcript":"Hello world."}`))
					return
				}
			}
		case "/v1/audio/transcriptions":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"text":"uploaded clip"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer fakePuder.Close()

	h := newSessionDocsWorkspace(t, agent.NewFake("ok"))

	// Unconfigured: workspace has no transcribe metadata, WS returns 503.
	var ws webapi.Workspace
	if st := h.get("/api/workspace", &ws); st != http.StatusOK || ws.Transcribe != nil {
		t.Fatalf("unconfigured workspace = %d, transcribe = %+v", st, ws.Transcribe)
	}
	if _, resp, err := h.dialTranscribe(h.c, h.http.URL); err == nil || resp == nil || resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("unconfigured ws dial = (%v, %v), want 503", resp, err)
	}

	// Test connection with bad key reports ok: false.
	var testRes webapi.TranscribeTestResult
	if st := doJSON(t, h.c, http.MethodPost, h.http.URL, "/api/settings/transcribe/test", webapi.TranscribeRequest{
		URL:    fakePuder.URL,
		APIKey: "wrong",
	}, &testRes); st != http.StatusOK || testRes.OK {
		t.Fatalf("bad key test = %d, %+v; want ok=false", st, testRes)
	}

	// Save transcription settings.
	var settings webapi.Settings
	if st := doJSON(t, h.c, http.MethodPut, h.http.URL, "/api/settings/transcribe", webapi.TranscribeRequest{
		URL:      fakePuder.URL,
		APIKey:   wantKey,
		Model:    "cohere-transcribe-2-nano",
		Language: "en",
		Mode:     "clean",
	}, &settings); st != http.StatusOK {
		t.Fatalf("put transcribe = %d", st)
	}
	if settings.Transcribe == nil || !settings.Transcribe.Enabled || !settings.Transcribe.HasAPIKey || settings.Transcribe.Model != "cohere-transcribe-2-nano" {
		t.Fatalf("settings.Transcribe = %+v", settings.Transcribe)
	}
	// Raw API key must never appear in GET /api/settings JSON.
	rawSettings, _ := json.Marshal(settings)
	if strings.Contains(string(rawSettings), wantKey) {
		t.Fatalf("API key leaked in settings JSON: %s", rawSettings)
	}

	// Workspace now advertises transcribe metadata.
	if st := h.get("/api/workspace", &ws); st != http.StatusOK || ws.Transcribe == nil || ws.Transcribe.Language != "en" || ws.Transcribe.Mode != "clean" {
		t.Fatalf("configured workspace = %d, transcribe = %+v", st, ws.Transcribe)
	}

	// Test connection using saved key succeeds and returns discovered model.
	testRes = webapi.TranscribeTestResult{}
	if st := doJSON(t, h.c, http.MethodPost, h.http.URL, "/api/settings/transcribe/test", map[string]any{}, &testRes); st != http.StatusOK || !testRes.OK || testRes.Model != "cohere-transcribe-2-nano" {
		t.Fatalf("saved key test = %d, %+v; want ok=true", st, testRes)
	}

	// Cross-origin WS upgrade is refused with 403.
	if _, resp, err := h.dialTranscribe(h.c, "https://evil.example"); err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin ws = (%v, %v), want 403", resp, err)
	}

	// Same-origin WS relays binary audio and JSON events end-to-end.
	conn, _, err := h.dialTranscribe(h.c, h.http.URL)
	if err != nil {
		t.Fatalf("dialTranscribe: %v", err)
	}
	defer func() { _ = conn.CloseNow() }()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := conn.Write(ctx, websocket.MessageBinary, []byte{1, 2, 3, 4}); err != nil {
		t.Fatal(err)
	}
	_, msg, err := conn.Read(ctx)
	if err != nil || !strings.Contains(string(msg), `.partial"`) {
		t.Fatalf("partial read = (%q, %v)", msg, err)
	}
	if err := conn.Write(ctx, websocket.MessageText, []byte(`{"type":"input_audio_buffer.commit"}`)); err != nil {
		t.Fatal(err)
	}
	_, msg, err = conn.Read(ctx)
	if err != nil || !strings.Contains(string(msg), `"Hello world."`) {
		t.Fatalf("completed read = (%q, %v)", msg, err)
	}

	// Multipart upload proxy forwards to /v1/audio/transcriptions.
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, _ := mw.CreateFormFile("file", "clip.wav")
	_, _ = fw.Write([]byte("RIFF....WAVE"))
	_ = mw.Close()
	req, _ := http.NewRequest(http.MethodPost, h.http.URL+"/api/transcribe", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Origin", h.http.URL)
	resp, err := h.c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	gotBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(gotBody), "uploaded clip") {
		t.Fatalf("upload proxy = %d %q", resp.StatusCode, gotBody)
	}

	// Saving again with empty apiKey preserves existing key; empty URL disables.
	if st := doJSON(t, h.c, http.MethodPut, h.http.URL, "/api/settings/transcribe", webapi.TranscribeRequest{
		URL:   fakePuder.URL,
		Model: "cohere-transcribe-2-nano",
	}, &settings); st != http.StatusOK || !settings.Transcribe.HasAPIKey {
		t.Fatalf("key should be preserved on empty apiKey: %d %+v", st, settings.Transcribe)
	}
	if st := doJSON(t, h.c, http.MethodPut, h.http.URL, "/api/settings/transcribe", webapi.TranscribeRequest{URL: ""}, &settings); st != http.StatusOK || settings.Transcribe.Enabled {
		t.Fatalf("empty url should disable transcribe: %d %+v", st, settings.Transcribe)
	}
}

func doJSON(t *testing.T, c *http.Client, method, baseURL, path string, in, out any) int {
	t.Helper()
	b, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(method, baseURL+path, bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", baseURL)
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if out != nil {
		_ = json.NewDecoder(resp.Body).Decode(out)
	}
	return resp.StatusCode
}

func (h *harness) dialTranscribe(c *http.Client, origin string) (*websocket.Conn, *http.Response, error) {
	hdr := http.Header{}
	if origin != "" {
		hdr.Set("Origin", origin)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return websocket.Dial(ctx, "ws"+strings.TrimPrefix(h.http.URL, "http")+"/api/transcribe/ws?sample_rate=16000",
		&websocket.DialOptions{HTTPClient: c, HTTPHeader: hdr})
}
