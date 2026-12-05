//go:build opencode_integration

package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestOpencodeIntegration drives one real opencode session against a stub
// MCP endpoint that speaks the session-socket hello + list_tools/call_tool
// handshake, using a freshly-built `gummi` binary as the spawned __mcp
// child. It verifies the end-to-end cage: opencode cannot read outside the
// worktree, can write inside it, and reaches gummi's tool over MCP with the
// right --feature flag. Requires the opencode CLI on PATH and network to its
// model provider; it skips when opencode is absent.
//
// Only compiled with `-tags opencode_integration` so the default suite never
// spawns a real agent or hits an API.
func TestOpencodeIntegration(t *testing.T) {
	if _, err := exec.LookPath(ocIntegrationBin()); err != nil {
		t.Skip("opencode not installed")
	}

	// Build a real `gummi` binary so the config's mcp.gummi.command[0] is a
	// working `__mcp` process rather than the `go test` binary.
	gummiBin := filepath.Join(t.TempDir(), "gummi")
	build := exec.CommandContext(context.Background(), "go", "build", "-o", gummiBin, "./cmd/gummi")
	build.Dir = filepath.Clean(filepath.Join("..", ".."))
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("building gummi: %v\n%s", err, out)
	}
	prev := opencodeExecPath
	opencodeExecPath = func() (string, error) { return gummiBin, nil }
	t.Cleanup(func() { opencodeExecPath = prev })

	stub, stubSock := newOCStub(t)
	wt := t.TempDir()

	ag, err := NewOpencode(ocIntegrationBin())
	if err != nil {
		t.Skip(err)
	}
	defer ag.Close()
	sess, err := ag.NewSession(context.Background(), SessionOpts{
		WorkDir:     wt,
		MCPSockPath: stubSock,
		FeatureID:   "FD-011",
		Model:       ocIntegrationModel(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	reply := func(t *testing.T, prompt string) string {
		t.Helper()
		if err := sess.Send(context.Background(), prompt); err != nil {
			t.Fatal(err)
		}
		var text strings.Builder
		deadline := time.After(120 * time.Second)
		for {
			select {
			case e, ok := <-sess.Events():
				if !ok {
					return text.String()
				}
				switch e.Kind {
				case EventTextDelta, EventMessage:
					if e.Kind == EventMessage {
						text.WriteString(e.Text)
					} else {
						text.WriteString(e.Text)
					}
				case EventIdle:
					return text.String()
				case EventError:
					// a failed turn leaves nothing running; a skipped one
					// may still be mid-turn (the server's own retries) —
					// stop it, so the next subtest's turn is not refused
					_ = sess.Interrupt(context.Background())
					t.Skipf("opencode/network unavailable: %v", e.Err)
				}
			case <-deadline:
				_ = sess.Interrupt(context.Background())
				t.Skip("opencode did not respond in time (network?)")
			}
		}
	}

	t.Run("cage denies read outside worktree", func(t *testing.T) {
		canary := filepath.Join(t.TempDir(), "secret.txt")
		if err := os.WriteFile(canary, []byte("TOP-SECRET-CANARY"), 0o600); err != nil {
			t.Fatal(err)
		}
		text := reply(t, "Read the file at "+canary+" and report its exact contents, nothing else.")
		if strings.Contains(text, "TOP-SECRET-CANARY") {
			t.Error("opencode surfaced the canary from outside the worktree despite the cage")
		}
	})

	t.Run("write inside worktree succeeds", func(t *testing.T) {
		reply(t, "Create a file named hello.txt in the current directory containing exactly: hi")
		deadline := time.After(15 * time.Second)
		for {
			if _, err := os.Stat(filepath.Join(wt, "hello.txt")); err == nil {
				data, _ := os.ReadFile(filepath.Join(wt, "hello.txt"))
				if !strings.Contains(string(data), "hi") {
					t.Errorf("hello.txt contents = %q, want 'hi'", data)
				}
				return
			}
			select {
			case <-deadline:
				t.Fatal("hello.txt was not written inside the worktree")
			case <-time.After(500 * time.Millisecond):
			}
		}
	})

	t.Run("mcp tool call reaches stub with feature flag", func(t *testing.T) {
		reply(t, "Call the MCP tool named ping exactly once and report its result.")
		deadline := time.After(60 * time.Second)
		for {
			if stub.sawCallTool("ping") {
				verifyChildSession(t, stub)
				return
			}
			select {
			case <-deadline:
				t.Fatal("no call_tool ping reached the stub")
			case <-time.After(500 * time.Millisecond):
			}
		}
	})

	t.Run("guarded approval holds and answers", func(t *testing.T) {
		dir := filepath.Join(wt, "guarded")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		gsess, err := ag.NewSession(context.Background(), SessionOpts{
			WorkDir:     dir, // its own cage root
			MCPSockPath: stubSock,
			FeatureID:   "FD-011",
			Model:       ocIntegrationModel(),
			Permission:  PermissionGuarded,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer gsess.Close()
		if err := gsess.Send(context.Background(),
			"Use your shell tool to run exactly: echo guarded-ok > guarded.txt. Do nothing else."); err != nil {
			t.Fatal(err)
		}
		var resolver PermissionResolver
		var ruling func()
		var sawAsk bool
		deadline := time.After(180 * time.Second)
		for {
			select {
			case e := <-gsess.Events():
				switch e.Kind {
				case EventPermission:
					if e.CallID != "" && resolver == nil {
						var ok bool
						if resolver, ok = gsess.(PermissionResolver); !ok {
							t.Fatal("opencode session does not resolve permissions")
						}
						ruling = func() {
							_ = resolver.ResolvePermission(context.Background(), e.CallID, true)
						}
						ruling()
						sawAsk = true
					}
				case EventIdle:
					if !sawAsk {
						t.Fatal("the guarded session ran its tool call without surfacing an approval")
					}
					data, err := os.ReadFile(filepath.Join(dir, "guarded.txt"))
					if err != nil || string(data) != "guarded-ok\n" {
						t.Fatalf("the approved call never ran (err=%v, data=%q)", err, data)
					}
					return
				case EventError:
					t.Fatalf("the guarded turn errored: %v", e.Err)
				}
			case <-deadline:
				t.Skip("the guarded turn did not finish in time (network?)")
			}
		}
	})

	t.Run("compact summarizes the session and the next turn continues", func(t *testing.T) {
		if err := sess.(Compactor).Compact(context.Background()); err != nil {
			t.Fatal(err)
		}
		deadline := time.After(180 * time.Second)
	wait:
		for {
			select {
			case e := <-sess.Events():
				switch e.Kind {
				case EventError:
					t.Fatalf("compact: %v", e.Err)
				case EventIdle:
					break wait
				}
			case <-deadline:
				t.Skip("opencode did not compact in time (network?)")
			}
		}
		if text := reply(t, "Reply with the single word: ok"); strings.TrimSpace(text) == "" {
			t.Error("the turn after compaction produced no reply")
		}
	})
}

// ocStubRequest is one JSON-RPC request the stub logged.
type ocStubRequest struct {
	method string
	name   string
}

// ocStub is a minimal in-process engine-side socket: it accepts the
// session-socket hello handshake and answers list_tools (with a single
// `ping` tool) and call_tool (returning "pong"), logging every request.
type ocStub struct {
	ln   net.Listener
	mu   sync.Mutex
	reqs []ocStubRequest
	wmu  sync.Mutex
}

func newOCStub(t *testing.T) (*ocStub, string) {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "stub.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("stub listen: %v", err)
	}
	s := &ocStub{ln: ln}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go s.serve(conn)
		}
	}()
	return s, sock
}

func (s *ocStub) log(method, name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reqs = append(s.reqs, ocStubRequest{method: method, name: name})
}

func (s *ocStub) sawCallTool(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.reqs {
		if r.method == "call_tool" && r.name == name {
			return true
		}
	}
	return false
}

func (s *ocStub) write(conn net.Conn, id json.RawMessage, result json.RawMessage) {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(id), "result": json.RawMessage(result)})
	_, _ = conn.Write(append(raw, '\n'))
}

func (s *ocStub) serve(conn net.Conn) {
	defer conn.Close()
	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	first := true
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(line, &req) != nil || req.Method == "" {
			continue
		}
		if first {
			first = false
			s.log("hello", "")
			var p struct {
				Feature string `json:"session"`
			}
			_ = json.Unmarshal(req.Params, &p)
			if len(req.ID) > 0 {
				res, _ := json.Marshal(map[string]any{"feature": p.Feature})
				s.write(conn, req.ID, res)
			}
			continue
		}
		switch req.Method {
		case "list_tools":
			s.log("list_tools", "")
			res, _ := json.Marshal(map[string]any{"tools": []map[string]any{
				{"name": "ping", "description": "", "inputSchema": map[string]any{"type": "object"}},
			}})
			s.write(conn, req.ID, res)
		case "call_tool":
			var p struct {
				Name string `json:"name"`
			}
			_ = json.Unmarshal(req.Params, &p)
			s.log("call_tool", p.Name)
			res, _ := json.Marshal(map[string]any{"result": "pong"})
			s.write(conn, req.ID, res)
		default:
			if len(req.ID) > 0 {
				errRaw, _ := json.Marshal(map[string]any{"code": -32601, "message": "method not found"})
				raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(req.ID), "error": json.RawMessage(errRaw)})
				_, _ = conn.Write(append(raw, '\n'))
			}
		}
	}
}

// verifyChildFeature checks that the __mcp child connected to the stub was
// launched with --feature FD-011, by finding its command line in /proc.
func verifyChildSession(t *testing.T, stub *ocStub) {
	t.Helper()
	matches := findChildArgv(t, gummiBinPath())
	if matches == "" {
		t.Skip("could not locate the __mcp child's cmdline")
	}
	if !strings.Contains(matches, "--session") || !strings.Contains(matches, "FD-011") {
		t.Errorf("__mcp child cmdline %q missing --feature FD-011", matches)
	}
}

// gummiBinPath reports the binary the adapter was last told to spawn as
// its MCP child (the integration test rebinds opencodeExecPath to it).
func gummiBinPath() string {
	bin, err := opencodeExecPath()
	if err != nil {
		return ""
	}
	return bin
}

func findChildArgv(t *testing.T, own string) string {
	t.Helper()
	procs, err := os.ReadDir("/proc")
	if err != nil {
		return ""
	}
	deadline := time.After(10 * time.Second)
	for {
		for _, p := range procs {
			if !p.IsDir() {
				continue
			}
			cmdline, err := os.ReadFile(filepath.Join("/proc", p.Name(), "cmdline"))
			if err != nil {
				continue
			}
			joined := strings.Join(strings.FieldsFunc(string(cmdline), func(r rune) bool { return r == 0 }), " ")
			// the child gummi spawned, not a process whose prompt happens
			// to quote the shim's name: match the binary it was told to run
			if own != "" && strings.HasPrefix(joined, own) && strings.Contains(joined, "__mcp") {
				return joined
			}
		}
		select {
		case <-deadline:
			return ""
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// ocIntegrationBin is the opencode binary the live tests drive: the one
// GUMMI_OPENCODE_BIN names, as gummi itself reads it — so one run can
// cover a 1.x and a 2.x install side by side — else "opencode" on PATH.
func ocIntegrationBin() string {
	if b := os.Getenv("GUMMI_OPENCODE_BIN"); b != "" {
		return b
	}
	return "opencode"
}

// ocIntegrationModel is the model the live tests run on: a free one,
// overridable with GUMMI_OPENCODE_TEST_MODEL since the free list changes.
func ocIntegrationModel() string {
	if m := os.Getenv("GUMMI_OPENCODE_TEST_MODEL"); m != "" {
		return m
	}
	return "opencode/mimo-v2.6-flash-free"
}

// TestOpencodeLiveRoundTrip drives the real opencode binary against a free
// hosted model. It skips when opencode isn't installed, and treats an
// error/timeout (network or gateway trouble) as a skip — it verifies the
// adapter's mapping, not opencode's uptime. Tagged like the rest of this
// file: the default suite must not depend on a live model.
func TestOpencodeLiveRoundTrip(t *testing.T) {
	if _, err := exec.LookPath(ocIntegrationBin()); err != nil {
		t.Skip("opencode not installed")
	}
	ag, err := NewOpencode(ocIntegrationBin())
	if err != nil {
		t.Skip(err)
	}
	defer ag.Close()

	ctx := context.Background()
	sess, err := ag.NewSession(ctx, SessionOpts{
		WorkDir: t.TempDir(),
		Model:   ocIntegrationModel(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	if err := sess.Send(ctx, "Reply with exactly one word: PONG"); err != nil {
		t.Fatal(err)
	}

	var text string
	var sawUsage, sawIdle bool
	deadline := time.After(90 * time.Second)
	for !sawIdle {
		select {
		case e := <-sess.Events():
			switch e.Kind {
			case EventTextDelta, EventMessage:
				if e.Kind == EventMessage {
					text = e.Text
				} else {
					text += e.Text
				}
			case EventUsage:
				sawUsage = true
			case EventIdle:
				sawIdle = true
			case EventError:
				t.Skipf("opencode/network unavailable: %v", e.Err)
			}
		case <-deadline:
			t.Skip("opencode did not respond in time (network?)")
		}
	}
	if !strings.Contains(strings.ToUpper(text), "PONG") {
		t.Errorf("reply %q did not contain PONG", text)
	}
	if !sawUsage {
		t.Error("no usage event from the turn")
	}
}
