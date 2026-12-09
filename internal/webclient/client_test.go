package webclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/morphis/gummi/internal/webapi"
)

func TestTokenStoreRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gummi", "tui-tokens.json")
	store := NewTokenStore(path)

	if got := store.Get("/proj/a", "127.0.0.1:7878"); got != "" {
		t.Fatalf("empty store returned %q", got)
	}
	if err := store.Set("/proj/a", "127.0.0.1:7878", "tok-1"); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if err := store.Set("/proj/b", "127.0.0.1:7878", "tok-2"); err != nil {
		t.Fatalf("Set second: %v", err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if mode := fi.Mode().Perm(); mode != 0o600 {
		t.Errorf("token file mode = %o, want 0600", mode)
	}
	if got := store.Get("/proj/a/", "127.0.0.1:7878"); got != "tok-1" {
		t.Errorf("Get(/proj/a/) = %q, want tok-1", got)
	}
	if got := store.Get("/proj/b", "127.0.0.1:7878"); got != "tok-2" {
		t.Errorf("Get(/proj/b) = %q, want tok-2", got)
	}
	if err := store.Delete("/proj/a", "127.0.0.1:7878"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if got := store.Get("/proj/a", "127.0.0.1:7878"); got != "" {
		t.Errorf("after Delete got %q, want empty", got)
	}
	if got := store.Get("/proj/b", "127.0.0.1:7878"); got != "tok-2" {
		t.Errorf("Delete removed unrelated key: got %q", got)
	}
}

func TestClientPairAndSSE(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/pair", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Origin") == "" {
			t.Error("missing Origin header on write")
		}
		http.SetCookie(w, &http.Cookie{Name: "gummi_web", Value: "secret-tok", Path: "/"})
		_ = json.NewEncoder(w).Encode(webapi.PairResponse{Person: "Alice", Device: "Linux · TUI", DeviceID: "dev-1"})
	})
	mux.HandleFunc("POST /api/sessions/FF-001/actions/delete", func(w http.ResponseWriter, r *http.Request) {
		var req webapi.ActionRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Confirm == "" {
			w.WriteHeader(webapi.StatusQuestion)
			_ = json.NewEncoder(w).Encode(webapi.Error{
				Error:   webapi.ConflictConfirm,
				Text:    "delete FF-001?",
				Confirm: "tok-confirm",
			})
			return
		}
		_ = json.NewEncoder(w).Encode(webapi.OK{OK: true})
	})
	mux.HandleFunc("GET /api/events", func(w http.ResponseWriter, r *http.Request) {
		ck, err := r.Cookie("gummi_web")
		if err != nil || ck.Value != "secret-tok" {
			http.Error(w, "unauth", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, ": heartbeat\n\n")
		_, _ = fmt.Fprint(w, "event: hello\ndata: {\"stream\":\"s-1\"}\n\n")
		_, _ = fmt.Fprint(w, "id: 42\nevent: live\ndata: {\"kind\":\"live\",\"id\":\"FF-001\",\"live\":{\"busy\":true}}\n\n")
		_, _ = fmt.Fprint(w, "event: resync\ndata: {}\n\n")
	})

	ts := httptest.NewServer(mux)
	defer ts.Close()

	addr := strings.TrimPrefix(ts.URL, "http://")
	c, err := New(Config{Addr: addr, HTTPClient: ts.Client(), StreamClient: ts.Client()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx := context.Background()
	resp, tok, err := c.Pair(ctx, "123456", "Alice")
	if err != nil {
		t.Fatalf("Pair: %v", err)
	}
	if resp.Person != "Alice" || tok != "secret-tok" || c.Token() != "secret-tok" {
		t.Fatalf("Pair = %+v tok=%q client.Token=%q", resp, tok, c.Token())
	}

	// Question (202) handling on Action.
	_, err = c.Action(ctx, "FF-001", "delete", webapi.ActionRequest{})
	var apiErr *APIError
	if !errors.As(err, &apiErr) || !apiErr.IsQuestion() || apiErr.Body.Confirm != "tok-confirm" {
		t.Fatalf("Action without confirm err = %v, want 202 confirm", err)
	}
	sess, err := c.Action(ctx, "FF-001", "delete", webapi.ActionRequest{Confirm: "tok-confirm"})
	if err != nil || sess != nil {
		t.Fatalf("confirmed delete = (%+v, %v), want (nil, nil)", sess, err)
	}

	// SSE decoding.
	stream, err := c.Stream(ctx, "")
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	defer func() { _ = stream.Close() }()

	ev1, err := stream.Next()
	if err != nil || ev1.Hello == nil || ev1.Hello.Stream != "s-1" {
		t.Fatalf("ev1 = (%+v, %v), want hello s-1", ev1, err)
	}
	ev2, err := stream.Next()
	if err != nil || ev2.ID != "42" || ev2.Change == nil || ev2.Change.ID != "FF-001" || ev2.Change.Live == nil || !ev2.Change.Live.Busy {
		t.Fatalf("ev2 = (%+v, %v), want live FF-001 busy", ev2, err)
	}
	ev3, err := stream.Next()
	if err != nil || !ev3.Resync {
		t.Fatalf("ev3 = (%+v, %v), want resync", ev3, err)
	}
}

func TestClientPutAttachment(t *testing.T) {
	var gotBody []byte
	var gotName, gotType, gotOrigin string
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/attachments", func(w http.ResponseWriter, r *http.Request) {
		gotBody, _ = io.ReadAll(r.Body)
		gotName, gotType, gotOrigin = r.Header.Get("X-Filename"), r.Header.Get("Content-Type"), r.Header.Get("Origin")
		if r.ContentLength != int64(len(gotBody)) {
			t.Errorf("ContentLength %d, body %d", r.ContentLength, len(gotBody))
		}
		if string(gotBody) == "toolarge" {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			_ = json.NewEncoder(w).Encode(webapi.Error{Error: "images are limited to 5 MB"})
			return
		}
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(webapi.AttachmentRef{ID: "ab12ef34", Name: "my shot.png", MediaType: "image/png", Size: int64(len(gotBody))})
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()
	c, err := New(Config{Addr: strings.TrimPrefix(ts.URL, "http://"), HTTPClient: ts.Client(), StreamClient: ts.Client()})
	if err != nil {
		t.Fatal(err)
	}
	ref, err := c.PutAttachment(context.Background(), strings.NewReader("PNGDATA"), "my shot.png", "image/png")
	if err != nil {
		t.Fatalf("PutAttachment: %v", err)
	}
	if ref.ID != "ab12ef34" || string(gotBody) != "PNGDATA" || gotType != "image/png" || gotOrigin == "" {
		t.Errorf("ref %+v body %q type %q origin %q", ref, gotBody, gotType, gotOrigin)
	}
	if name, _ := url.QueryUnescape(gotName); name != "my shot.png" {
		t.Errorf("X-Filename %q does not decode to the name", gotName)
	}
	_, err = c.PutAttachment(context.Background(), strings.NewReader("toolarge"), "x.png", "")
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusRequestEntityTooLarge || err.Error() != "images are limited to 5 MB" {
		t.Errorf("oversize err = %v", err)
	}
}
