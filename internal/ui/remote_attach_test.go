package ui

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/morphis/gummi/internal/webapi"
	"github.com/morphis/gummi/internal/webclient"
)

// pngBytes is the smallest valid PNG header the fake host never inspects.
var pngBytes = []byte("\x89PNG\r\n\x1a\nfake")

// fakeWebHost records what a remote-attached TUI uploads and sends.
type fakeWebHost struct {
	mu      sync.Mutex
	uploads []string // decoded X-Filename of each upload
	sends   []webapi.SendRequest
}

func attachedToFakeHost(t *testing.T) (*Shell, *fakeWebHost) {
	t.Helper()
	host := &fakeWebHost{}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/attachments", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		name, _ := url.QueryUnescape(r.Header.Get("X-Filename"))
		host.mu.Lock()
		host.uploads = append(host.uploads, name)
		id := "att" + string(rune('0'+len(host.uploads)))
		host.mu.Unlock()
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(webapi.AttachmentRef{ID: id, Name: name, MediaType: "image/png", Size: int64(len(body))})
	})
	mux.HandleFunc("POST /api/sessions/{id}/send", func(w http.ResponseWriter, r *http.Request) {
		var req webapi.SendRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		host.mu.Lock()
		host.sends = append(host.sends, req)
		host.mu.Unlock()
		_ = json.NewEncoder(w).Encode(webapi.SendResponse{})
	})
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	c, err := webclient.New(webclient.Config{Addr: strings.TrimPrefix(ts.URL, "http://"), HTTPClient: ts.Client(), StreamClient: ts.Client()})
	if err != nil {
		t.Fatal(err)
	}
	m := buildPerfShell(2, 2, false, false)
	m.remote.client = c
	m.remote.ctx = context.Background()
	return m, host
}

func writePNG(t *testing.T, dir, name string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, pngBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestRemoteAttachUploadsThroughTheWebAPI: pasting or @-mentioning an image
// path while attached to a gummi web uploads it to the host and sends its id
// with the line, instead of refusing with a notice.
func TestRemoteAttachUploadsThroughTheWebAPI(t *testing.T) {
	m, host := attachedToFakeHost(t)
	dir := t.TempDir()
	m.ws.Root = dir
	shot := writePNG(t, dir, "my shot.png")
	other := writePNG(t, dir, "other.png")
	r := m.rows[m.sel]

	// bracketed paste of the path: uploaded off the loop, chip appears
	cmd := m.handleThreadPaste(tea.PasteMsg{Content: strings.ReplaceAll(shot, " ", `\ `)})
	if cmd == nil {
		t.Fatalf("paste of an image path did nothing; notice %+v", m.notice)
	}
	msg, ok := cmd().(attachmentAddedMsg)
	if !ok || msg.err != nil {
		t.Fatalf("paste result = %#v", msg)
	}
	m.applyAttachmentAdded(msg)
	if refs := m.threadAttachments[r.F.ID]; len(refs) != 1 || refs[0].ID != "att1" || refs[0].Name != "my shot.png" {
		t.Fatalf("pending attachments = %+v", refs)
	}

	// @path inside the submitted text is extracted and uploaded too
	m.threadInput.SetValue("what is this @" + other)
	text, ok := m.extractInlineImageMentions(r.F.ID, strings.TrimSpace(m.threadInput.Value()))
	if !ok || text != "what is this" {
		t.Fatalf("extract = %q, %v; notice %+v", text, ok, m.notice)
	}
	cmd = m.sendThreadMessage(r.F, text)
	if cmd == nil {
		t.Fatal("no send command")
	}
	cmd()
	host.mu.Lock()
	defer host.mu.Unlock()
	if len(host.uploads) != 2 || host.uploads[0] != "my shot.png" || host.uploads[1] != "other.png" {
		t.Errorf("uploads = %v", host.uploads)
	}
	if len(host.sends) != 1 || host.sends[0].Text != "what is this" || strings.Join(host.sends[0].Attachments, ",") != "att1,att2" {
		t.Errorf("sends = %+v", host.sends)
	}
	if len(m.threadAttachments[r.F.ID]) != 0 {
		t.Error("pending attachments not consumed by the send")
	}
}

// A refusal from the host (not an image, too large) reaches the person as a
// notice naming the file.
func TestRemoteAttachShowsTheHostsRefusal(t *testing.T) {
	m, _ := attachedToFakeHost(t)
	m.remote.client = nil
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		_ = json.NewEncoder(w).Encode(webapi.Error{Error: "images are limited to 5 MB"})
	}))
	defer ts.Close()
	c, err := webclient.New(webclient.Config{Addr: strings.TrimPrefix(ts.URL, "http://"), HTTPClient: ts.Client(), StreamClient: ts.Client()})
	if err != nil {
		t.Fatal(err)
	}
	m.remote.client = c
	dir := t.TempDir()
	m.ws.Root = dir
	cmd := m.attachImageCmd(m.rows[m.sel].F.ID, writePNG(t, dir, "big.png"))
	msg := cmd().(attachmentAddedMsg)
	m.applyAttachmentAdded(msg)
	if !m.notice.isErr || !strings.Contains(m.notice.text, "big.png") || !strings.Contains(m.notice.text, "5 MB") {
		t.Errorf("notice = %+v", m.notice)
	}
}
