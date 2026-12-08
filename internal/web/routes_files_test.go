package web

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/webapi"
)

// An agent names a file it wrote by its absolute path; the session's head
// tells a paired device where the workspace is served, and the file comes
// back sandboxed, with no cookie, from that URL alone.
func TestFilesServesTheWorkspaceSandboxed(t *testing.T) {
	b := newSessionDocsWorkspace(t, agent.NewFake("ok"))
	writeFile(t, filepath.Join(b.wt, "mockup", "page.html"), "<h1>mockup</h1>")
	outside := t.TempDir()
	writeFile(t, filepath.Join(outside, "secret.txt"), "outside")
	if err := os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(b.wt, "escape.txt")); err != nil {
		t.Fatal(err)
	}
	// a link inside the workspace pointing into gummi's own directory
	if err := os.Symlink(filepath.Join(".gummi", "state"), filepath.Join(b.wt, "state-link")); err != nil {
		t.Fatal(err)
	}

	var c webapi.Session
	if st := b.get("/api/sessions/FF-001", &c); st != http.StatusOK {
		t.Fatalf("session = %d", st)
	}
	if c.Files == nil || c.Files.Dir != b.wt || c.Files.URL != b.srv.filesURL("FF-001") {
		t.Fatalf("session files = %+v, want dir %q", c.Files, b.wt)
	}

	// a fresh client: the URL is the key, not the cookie
	get := func(path string) (int, http.Header, string) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, b.http.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		return res.StatusCode, res.Header, string(body)
	}
	code, hdr, body := get(c.Files.URL + "mockup/page.html")
	if code != http.StatusOK || body != "<h1>mockup</h1>" {
		t.Fatalf("page = %d %q", code, body)
	}
	if ct := hdr.Get("Content-Type"); ct != "text/html; charset=utf-8" {
		t.Errorf("content type = %q", ct)
	}
	if csp := hdr.Get("Content-Security-Policy"); csp != filesCSP {
		t.Errorf("csp = %q, want the sandbox", csp)
	}
	if cd := hdr.Get("Content-Disposition"); cd != "" {
		t.Errorf("inline content-disposition = %q, want empty", cd)
	}

	// ?download=1 forces an attachment download with nosniff and preserves filename.
	writeFile(t, filepath.Join(b.wt, "out", "my planter.3mf"), "PK\x03\x04fake3mf")
	code, hdr, body = get(c.Files.URL + "out/my%20planter.3mf?download=1")
	if code != http.StatusOK || body != "PK\x03\x04fake3mf" {
		t.Fatalf("download = %d %q", code, body)
	}
	if cd := hdr.Get("Content-Disposition"); cd != `attachment; filename="my planter.3mf"` {
		t.Errorf("content-disposition = %q", cd)
	}
	if nosniff := hdr.Get("X-Content-Type-Options"); nosniff != "nosniff" {
		t.Errorf("x-content-type-options = %q", nosniff)
	}

	// Markdown / YAML / source files render inline as plain text (not downloaded)
	// unless ?download=1 is requested.
	writeFile(t, filepath.Join(b.wt, "notes.md"), "# Notes\n")
	code, hdr, _ = get(c.Files.URL + "notes.md")
	if code != http.StatusOK {
		t.Fatalf("notes.md = %d", code)
	}
	if ct := hdr.Get("Content-Type"); ct != "text/plain; charset=utf-8" {
		t.Errorf("notes.md content-type = %q, want text/plain; charset=utf-8", ct)
	}
	code, hdr, _ = get(c.Files.URL + "notes.md?download=1")
	if code != http.StatusOK {
		t.Fatalf("notes.md?download=1 = %d", code)
	}
	if cd := hdr.Get("Content-Disposition"); cd != "attachment; filename=notes.md" {
		t.Errorf("notes.md?download=1 content-disposition = %q", cd)
	}

	for name, path := range map[string]string{
		"wrong key":         "/files/FF-001/nope/mockup/page.html",
		"another session's": b.srv.filesURL("FD-002") + "mockup/page.html",
		"a directory":       c.Files.URL + "mockup",
		"a symlink out":     c.Files.URL + "escape.txt",
		"dot-dot":           c.Files.URL + "..%2fsecret.txt",
		"git's own":         c.Files.URL + ".git",
		"gummi's own":       c.Files.URL + ".gummi/state/gummi.db",
		"gummi's dir":       c.Files.URL + ".gummi",
		"a link into gummi": c.Files.URL + "state-link/gummi.db",
		"a file not there":  c.Files.URL + "nope.html",
	} {
		if code, _, body := get(path); code == http.StatusOK {
			t.Errorf("%s: %s = 200 %q", name, path, body)
		}
	}
}
