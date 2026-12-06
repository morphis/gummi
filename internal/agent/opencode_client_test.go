package agent

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// ocFake is a fake `opencode serve`: the HTTP surface the adapter speaks,
// with the event stream a test drives. It stands in for the real server
// through the serveOpencode seam, so the default suite spawns no real
// opencode process.
type ocFake struct {
	t         *testing.T
	srv       *httptest.Server
	base      string
	closeOnce sync.Once
	killed    atomic.Bool // the spawn seam's cancel ran

	evch chan string   // serialized bus event payloads, handed to the stream
	dead chan struct{} // closed at Close: parked handlers abort
	drop chan struct{} // a send ends the open event stream cleanly, the server still up

	mu        sync.Mutex
	msgGate   chan struct{} // released to let a blocked message POST return
	sumGate   chan struct{} // released to let a blocked summarize POST return
	failNext  atomic.Bool   // the next message POST answers 500
	sids      []string      // sessions created, in order
	msgs      []ocFakeMsg   // message POSTs received
	aborts    []string      // aborted session ids
	responds  []ocFakeReply // permission rulings received
	summaries []string      // summarized session ids
	rejected  []string      // question request ids refused
	spawns    []ocSpawn     // what serveOpencode was asked for
	catReads  atomic.Int32  // catalog reads so far
	loadReads int32         // the first this many reads answer a catalog still loading: empty, then partial
	cur       string        // the session id parts are addressed with: the last created one, or a resumed one
	sseTaken  int           // bus events the SSE handler has handed off (debug aid)
}

type ocSpawn struct {
	bin  string
	port int
	dir  string
	env  []string
}

type ocFakeMsg struct {
	SessionID string
	Body      map[string]any
}

type ocFakeReply struct {
	RequestID string
	Body      map[string]string
}

func newOcFake(t *testing.T) *ocFake {
	t.Helper()
	f := &ocFake{t: t, evch: make(chan string, 128), dead: make(chan struct{}), drop: make(chan struct{})}
	closed := make(chan struct{})
	close(closed)
	f.msgGate = closed
	f.sumGate = closed
	mux := http.NewServeMux()
	mux.HandleFunc("GET /config", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("GET /event", f.eventStream)
	mux.HandleFunc("POST /session", f.create)
	mux.HandleFunc("POST /session/{id}/message", f.message)
	mux.HandleFunc("POST /session/{id}/abort", f.abort)
	mux.HandleFunc("POST /session/{id}/summarize", f.summarize)
	mux.HandleFunc("POST /permission/{pid}/reply", f.respond)
	mux.HandleFunc("POST /question/{qid}/reject", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.rejected = append(f.rejected, r.PathValue("qid"))
		f.mu.Unlock()
		_, _ = w.Write([]byte("true"))
	})
	mux.HandleFunc("GET /config/providers", f.providers)
	f.srv = httptest.NewServer(mux)
	f.base = f.srv.URL
	t.Cleanup(f.Close)
	return f
}

// Close stops the fake's server, once — the spawn seam's cancel calls it
// too, so a test that closes the session does not double-close it. The
// dead channel goes first: handlers parked on it abort their connections
// (a server dying under an in-flight request), and Close does not wait on
// them.
func (f *ocFake) Close() {
	f.closeOnce.Do(func() {
		close(f.dead)
		f.srv.Close()
	})
}

func (f *ocFake) eventStream(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	w.(http.Flusher).Flush()
	for {
		select {
		case ev := <-f.evch:
			f.mu.Lock()
			f.sseTaken++
			f.mu.Unlock()
			_, _ = fmt.Fprintf(w, "data: %s\n\n", ev)
			w.(http.Flusher).Flush()
		case <-r.Context().Done():
			return
		case <-f.drop:
			return
		case <-f.dead:
			panic(http.ErrAbortHandler)
		}
	}
}

// dropStream ends the event stream the adapter holds, as a server that
// closes it while still running does.
func (f *ocFake) dropStream() { f.drop <- struct{}{} }

func (f *ocFake) create(w http.ResponseWriter, _ *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := fmt.Sprintf("ses_fake%03d", len(f.sids)+1)
	f.sids = append(f.sids, id)
	f.cur = id
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"id":"` + id + `"}`))
}

// message records the POST, then holds until the test releases the gate —
// the real server answers only once the turn resolves server-side, and a
// test pushes its bus events before that. A held POST unblocks when the
// turn's context is canceled (Interrupt, Close), the way a real one's
// connection does.
func (f *ocFake) message(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	f.mu.Lock()
	f.msgs = append(f.msgs, ocFakeMsg{SessionID: r.PathValue("id"), Body: body})
	gate := f.msgGate
	f.mu.Unlock()
	if r.PathValue("id") == "ses_gone" {
		http.Error(w, `{"name":"NotFound","data":{"message":"Session not found"}}`, http.StatusNotFound)
		return
	}
	select {
	case <-gate:
		if f.failNext.Load() {
			http.Error(w, `{"name":"UnknownError","data":{"message":"provider not authenticated"}}`, http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"info":{"id":"msg_out"},"parts":[]}`))
	case <-r.Context().Done():
	case <-f.dead:
		panic(http.ErrAbortHandler)
	}
}

func (f *ocFake) abort(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.aborts = append(f.aborts, r.PathValue("id"))
	f.mu.Unlock()
	_, _ = w.Write([]byte("true"))
}

func (f *ocFake) summarize(w http.ResponseWriter, r *http.Request) {
	var body map[string]string
	_ = json.NewDecoder(r.Body).Decode(&body)
	f.mu.Lock()
	f.summaries = append(f.summaries, r.PathValue("id"))
	gate := f.sumGate
	f.mu.Unlock()
	select {
	case <-gate:
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("true"))
	case <-r.Context().Done():
	case <-f.dead:
		panic(http.ErrAbortHandler)
	}
}

func (f *ocFake) respond(w http.ResponseWriter, r *http.Request) {
	var body map[string]string
	_ = json.NewDecoder(r.Body).Decode(&body)
	f.mu.Lock()
	f.responds = append(f.responds, ocFakeReply{RequestID: r.PathValue("pid"), Body: body})
	f.mu.Unlock()
	_, _ = w.Write([]byte("true"))
}

func (f *ocFake) providers(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if n := f.catReads.Add(1); n <= f.loadReads {
		if n <= f.loadReads/2 {
			_, _ = w.Write([]byte(`{"providers":[]}`))
		} else {
			_, _ = w.Write([]byte(`{"providers":[{"id":"opencode","models":{"deepseek-v4-flash":{"id":"deepseek-v4-flash"}}}]}`))
		}
		return
	}
	_, _ = w.Write([]byte(`{"providers":[{"id":"opencode","models":{"deepseek-v4-flash":{"id":"deepseek-v4-flash"},"qwen3-coder":{"id":"qwen3-coder","limit":{"context":262144,"output":65536}}}},{"id":"openrouter","models":{"z-ai/glm-5.3-flash":{"id":"z-ai/glm-5.3-flash"}}}]}`))
}

// push puts one bus event on the stream; it fails the test rather than
// dropping an event, so an assertion never races a full buffer.
func (f *ocFake) push(ev string) {
	f.t.Helper()
	select {
	case f.evch <- ev:
	case <-time.After(5 * time.Second):
		f.t.Fatal("the event bus never took the event")
	}
}

// lastSession is the id the fake last handed out.
func (f *ocFake) lastSession() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.sids) == 0 {
		return ""
	}
	return f.sids[len(f.sids)-1]
}

// partEvent is one finished message-part event's payload, addressed to
// the session the fake is talking to — the last one created, or the one a
// test's resumed session continues.
func (f *ocFake) partEvent(typ, id, body string) string {
	f.mu.Lock()
	sid := f.cur
	f.mu.Unlock()
	return fmt.Sprintf(`{"type":"message.part.updated","properties":{"sessionID":%q,"part":%s}}`, sid,
		partJSON(typ, id, sid, body))
}

func partJSON(typ, id, sid, body string) string {
	switch typ {
	case "text", "reasoning":
		return fmt.Sprintf(`{"id":%q,"sessionID":%q,"messageID":"msg_x","type":%q,"text":%q,"time":{"start":1,"end":2}}`, id, sid, typ, body)
	case "step-finish":
		return fmt.Sprintf(`{"id":%q,"sessionID":%q,"messageID":"msg_x","type":"step-finish","reason":"stop","cost":0.05,"tokens":{"input":100,"output":20}}`, id, sid)
	case "tool":
		return fmt.Sprintf(`{"id":%q,"sessionID":%q,"messageID":"msg_x","type":"tool","tool":"bash","callID":"c1","state":%s}`, id, sid, body)
	}
	return ""
}

// holdTurns makes the next message POST block until releaseTurn: the turn
// then resolves only when the test says so.
func (f *ocFake) holdTurns() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.msgGate = make(chan struct{})
}

func (f *ocFake) releaseTurn() {
	f.mu.Lock()
	gate := f.msgGate
	f.mu.Unlock()
	close(gate)
}

// holdSummarize makes the next summarize POST block until releaseSummarize.
func (f *ocFake) holdSummarize() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sumGate = make(chan struct{})
}

func (f *ocFake) releaseSummarize() {
	f.mu.Lock()
	gate := f.sumGate
	f.mu.Unlock()
	close(gate)
}

// waitPosted blocks until the session's turn has POSTed its message.
func (f *ocFake) waitPosted(t *testing.T) {
	f.waitPostedN(t, 1)
}

// waitPostedN blocks until n message POSTs have been recorded.
func (f *ocFake) waitPostedN(t *testing.T, n int) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		f.mu.Lock()
		got := len(f.msgs)
		f.mu.Unlock()
		if got >= n {
			return
		}
		select {
		case <-deadline:
			t.Fatalf("only %d/%d message POSTs recorded", got, n)
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// stubServeOpencode rebinds the spawn seam to start the fake, returning
// what every spawn was asked for (binary, port, dir, env).
func stubServeOpencode(t *testing.T) (*ocFake, *[]ocSpawn) {
	t.Helper()
	f := newOcFake(t)
	old := serveOpencode
	serveOpencode = func(_ context.Context, bin string, port int, dir string, env []string) (*opencodeProc, error) {
		f.mu.Lock()
		f.spawns = append(f.spawns, ocSpawn{bin: bin, port: port, dir: dir, env: env})
		f.mu.Unlock()
		var once sync.Once
		return &opencodeProc{
			cmd:    &exec.Cmd{},
			url:    f.base,
			cancel: func() { once.Do(func() { f.killed.Store(true); f.Close() }) },
			stderr: &strings.Builder{},
		}, nil
	}
	t.Cleanup(func() { serveOpencode = old })
	return f, &f.spawns
}

// ocSession opens an opencode session against the stubbed seam.
func ocSession(t *testing.T, opts SessionOpts) *opencodeSession {
	t.Helper()
	o := &Opencode{bin: "opencode"}
	sess, err := o.NewSession(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sess.Close() })
	return sess.(*opencodeSession)
}

// waitTurnEnd drains events until the turn ends idle, failing the test on
// a terminal error (a *RunFailure) — everything before it is returned.
func waitTurnEnd(t *testing.T, sess Session) []Event {
	t.Helper()
	var got []Event
	deadline := time.After(10 * time.Second)
	for {
		select {
		case e := <-sess.Events():
			got = append(got, e)
			if e.Kind == EventIdle {
				return got
			}
			if e.Kind == EventError && errors.As(e.Err, new(*RunFailure)) {
				t.Fatalf("turn failed: %v", e.Err)
			}
		case <-deadline:
			t.Fatalf("no idle; events so far: %+v", got)
		}
	}
}

// waitTurnFailure drains events until a *RunFailure arrives and returns
// it — the terminal shape a failed turn ends on, never a trailing idle.
func waitTurnFailure(t *testing.T, sess Session) *RunFailure {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		select {
		case e := <-sess.Events():
			if e.Kind == EventIdle {
				t.Fatal("turn ended idle; want a failure")
			}
			if e.Kind == EventError {
				var rf *RunFailure
				if errors.As(e.Err, &rf) {
					return rf
				}
			}
		case <-deadline:
			t.Fatal("no failure within the window")
		}
	}
}

// runCleanTurn sends one turn that relays a text part and resolves, and
// waits for its idle.
func runCleanTurn(t *testing.T, f *ocFake, sess *opencodeSession) {
	t.Helper()
	f.holdTurns()
	if err := sess.Send(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	f.waitPosted(t)
	f.push(f.partEvent("text", "p", "ok"))
	f.releaseTurn()
	waitTurnEnd(t, sess)
}

func TestOpencodeServerSpawn(t *testing.T) {
	f, spawns := stubServeOpencode(t)
	wt := t.TempDir()
	sess := ocSession(t, SessionOpts{WorkDir: wt, Model: "opencode/x", GummiSessionID: "FD-011"})
	if n := len(*spawns); n != 1 {
		t.Fatalf("spawns = %d, want one at NewSession", n)
	}
	sp := (*spawns)[0]
	if sp.dir != wt {
		t.Errorf("spawn dir = %q, want the session's worktree", sp.dir)
	}
	env := strings.Join(sp.env, "\n")
	if sess.configPath == "" || !strings.Contains(env, "OPENCODE_CONFIG="+sess.configPath) {
		t.Errorf("spawn env does not name the session's config path:\n%s", env)
	}
	if sp.bin != "opencode" {
		t.Errorf("spawn bin = %q", sp.bin)
	}
	if sess.srv.base != f.base {
		t.Errorf("client base = %q, want the fake server's %q", sess.srv.base, f.base)
	}
	if sess.srv.password == "" {
		t.Error("the client carries no password for the server it spawned")
	}
}

func TestOpencodeCloseKillsServer(t *testing.T) {
	f, _ := stubServeOpencode(t)
	sess := ocSession(t, SessionOpts{WorkDir: t.TempDir(), Model: "opencode/x"})
	path := sess.configPath
	if err := sess.Close(); err != nil {
		t.Fatal(err)
	}
	if !f.killed.Load() {
		t.Error("Close did not kill the server process")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("config file still present after Close (stat=%v)", err)
	}
}

// TestOpencodeServerTurnRoundTrip: one turn is one message POST; the
// server session's id is read from the create response; the bus's parts
// map through the same grammar the CLI lines did — text, tool, usage,
// idle — and every turn carries the stage hints in its system field.
func TestOpencodeServerTurnRoundTrip(t *testing.T) {
	f, _ := stubServeOpencode(t)
	sess := ocSession(t, SessionOpts{
		WorkDir: t.TempDir(), Model: "opencode/x",
		SystemHints: []string{"STAGE-HINTS"},
	})
	f.holdTurns()
	ctx := context.Background()
	if err := sess.Send(ctx, "review the staged diff"); err != nil {
		t.Fatal(err)
	}
	f.waitPosted(t)
	f.push(f.partEvent("text", "p1", "Looking at the failure."))
	f.push(f.partEvent("tool", "t1", `{"status":"completed","input":{"command":"make test"},"output":"ok"}`))
	f.push(f.partEvent("step-finish", "s1", ""))
	f.releaseTurn()

	sawIdle := false
	for _, e := range waitTurnEnd(t, sess) {
		switch e.Kind {
		case EventToolCall:
			if e.Tool != "bash" || e.Detail != "make test" {
				t.Errorf("tool call = %s %q", e.Tool, e.Detail)
			}
		case EventToolResult:
			if e.Result == nil || !e.Result.OK {
				t.Errorf("tool result = %+v, want a successful one", e.Result)
			}
		case EventUsage:
			if e.Usage.InputTokens != 100 || e.Usage.OutputTokens != 20 || e.Usage.Credits < 4.99 || e.Usage.Credits > 5.01 {
				t.Errorf("usage = %+v, want in100/out20/credits~5", e.Usage)
			}
		case EventMessage:
			if e.Text != "Looking at the failure." {
				t.Errorf("final message = %q", e.Text)
			}
		case EventIdle:
			sawIdle = true
		}
	}
	if !sawIdle {
		t.Error("turn never ended idle")
	}
	// the conversation id is the create response's, not a scraped one
	if id := sess.SessionID(); id != f.lastSession() || id == "" {
		t.Errorf("SessionID = %q, want the created %q", id, f.lastSession())
	}
	// the first turn's POST carried the model and the hints in front of
	// the prompt
	f.mu.Lock()
	msg := f.msgs[0]
	f.mu.Unlock()
	model, _ := msg.Body["model"].(map[string]any)
	if model == nil || model["providerID"] != "opencode" || model["modelID"] != "x" {
		t.Errorf("message model = %v", msg.Body["model"])
	}
	parts, _ := msg.Body["parts"].([]any)
	if len(parts) != 1 {
		t.Fatalf("parts = %v", msg.Body["parts"])
	}
	text, _ := parts[0].(map[string]any)
	if text["text"] != "review the staged diff" {
		t.Errorf("first turn's prompt = %q, want the message alone", text["text"])
	}
	if msg.Body["system"] != "STAGE-HINTS" {
		t.Errorf("first turn's system = %v, want the stage hints", msg.Body["system"])
	}

	// a second turn carries the plain message and the hints again — in
	// the system field, which outlives a compaction — and continues the
	// same server session
	f.holdTurns()
	if err := sess.Send(ctx, "go on"); err != nil {
		t.Fatal(err)
	}
	f.waitPostedN(t, 2)
	f.push(f.partEvent("text", "p2", "Done."))
	f.releaseTurn()
	waitTurnEnd(t, sess)
	f.mu.Lock()
	msg2 := f.msgs[1]
	f.mu.Unlock()
	parts2, _ := msg2.Body["parts"].([]any)
	text2, _ := parts2[0].(map[string]any)
	if text2["text"] != "go on" {
		t.Errorf("second turn's prompt = %q, want the message alone", text2["text"])
	}
	if msg2.Body["system"] != "STAGE-HINTS" {
		t.Errorf("second turn's system = %v, want the stage hints on every turn", msg2.Body["system"])
	}
	if msg2.SessionID != sess.sessionIDValue() {
		t.Errorf("second turn addressed %q, want the session's own id", msg2.SessionID)
	}
}

// TestOpencodeServerImagesBecomeParts: a turn's images ride the message
// as file parts, inline as data URIs and named.
func TestOpencodeServerImagesBecomeParts(t *testing.T) {
	f, _ := stubServeOpencode(t)
	dir := t.TempDir()
	img := dir + "/shot.png"
	if err := os.WriteFile(img, []byte("PNGDATA"), 0o600); err != nil {
		t.Fatal(err)
	}
	sess := ocSession(t, SessionOpts{WorkDir: dir, Model: "opencode/x"})
	f.holdTurns()
	sender, ok := Session(sess).(ImageSender)
	if !ok {
		t.Fatal("opencode session does not implement ImageSender")
	}
	if err := sender.SendTurn(context.Background(), Turn{
		Text:   "what is this",
		Images: []Image{{Path: img, MediaType: "image/png"}},
	}); err != nil {
		t.Fatal(err)
	}
	f.waitPostedN(t, 1)
	f.push(f.partEvent("text", "p1", "A screenshot."))
	f.releaseTurn()
	waitTurnEnd(t, sess)
	f.mu.Lock()
	parts, _ := f.msgs[0].Body["parts"].([]any)
	f.mu.Unlock()
	if len(parts) != 2 {
		t.Fatalf("parts = %d, want a file part then the text", len(parts))
	}
	file, _ := parts[0].(map[string]any)
	if file["type"] != "file" || file["mime"] != "image/png" || file["filename"] != "shot.png" {
		t.Errorf("file part = %v", file)
	}
	uri, _ := file["url"].(string)
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(uri, "data:image/png;base64,"))
	if err != nil || string(raw) != "PNGDATA" {
		t.Errorf("file part's payload did not decode to the attachment (err=%v, uri=%q)", err, uri[:40])
	}
}

// TestOpencodeServerInterruptYieldsIdle: "stop" aborts the message
// server-side; the turn ends idle with the partial work the bus already
// relayed — never an error.
func TestOpencodeServerInterruptYieldsIdle(t *testing.T) {
	f, _ := stubServeOpencode(t)
	sess := ocSession(t, SessionOpts{WorkDir: t.TempDir(), Model: "opencode/x"})
	f.holdTurns()
	ctx := context.Background()
	if err := sess.Send(ctx, "review the staged diff"); err != nil {
		t.Fatal(err)
	}
	f.waitPosted(t)
	f.push(f.partEvent("text", "p1", "working"))
	sawText := false
	deadline := time.After(5 * time.Second)
	for !sawText {
		select {
		case e := <-sess.Events():
			if e.Kind == EventTextDelta {
				sawText = true
			}
			if e.Kind == EventError {
				t.Fatalf("event before interrupt: %v", e.Err)
			}
			if e.Kind == EventIdle {
				t.Fatal("the turn ended before the interrupt")
			}
		case <-deadline:
			t.Fatal("no text event before interrupt")
		}
	}
	if err := sess.Interrupt(ctx); err != nil {
		t.Fatal(err)
	}
	sawIdle := false
	for !sawIdle {
		select {
		case e := <-sess.Events():
			switch e.Kind {
			case EventIdle:
				sawIdle = true
			case EventError:
				t.Fatalf("interrupt surfaced as error: %v", e.Err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("interrupted turn never went idle")
		}
	}
	f.releaseTurn()
	deadline = time.After(5 * time.Second)
	for {
		f.mu.Lock()
		aborts := append([]string(nil), f.aborts...)
		f.mu.Unlock()
		if len(aborts) == 1 && aborts[0] == f.lastSession() {
			break
		}
		select {
		case <-deadline:
			t.Fatalf("aborts = %v, want one against the turn's session", aborts)
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// TestOpencodeServerCloseMidTurnYieldsIdle: a session closed with a turn
// in flight ends that turn interrupted-idle — the same way a deliberate
// abort does, never failed.
func TestOpencodeServerCloseMidTurnYieldsIdle(t *testing.T) {
	f, _ := stubServeOpencode(t)
	sess := ocSession(t, SessionOpts{WorkDir: t.TempDir(), Model: "opencode/x"})
	f.holdTurns()
	if err := sess.Send(context.Background(), "review the staged diff"); err != nil {
		t.Fatal(err)
	}
	f.waitPosted(t)
	f.push(f.partEvent("text", "p1", "partial work"))
	if err := sess.Close(); err != nil {
		t.Fatal(err)
	}
	sawIdle := false
	for !sawIdle {
		select {
		case e, ok := <-sess.Events():
			if !ok {
				t.Fatal("the event stream closed before the turn ended idle")
			}
			switch e.Kind {
			case EventIdle:
				sawIdle = true
			case EventError:
				t.Fatalf("a close mid-turn surfaced as error: %v", e.Err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("the close mid-turn never yielded an idle")
		}
	}
	f.releaseTurn()
}

// The server dying on its own — the stream ends with no abort and no
// close — fails the turn, like today's truncated stream, so the
// orchestrator never advances on partial output.
func TestOpencodeServerDeathMidTurnFails(t *testing.T) {
	f, _ := stubServeOpencode(t)
	sess := ocSession(t, SessionOpts{WorkDir: t.TempDir(), Model: "opencode/x"})
	f.holdTurns()
	if err := sess.Send(context.Background(), "review the staged diff"); err != nil {
		t.Fatal(err)
	}
	f.waitPosted(t)
	f.push(f.partEvent("text", "p1", "partial"))
	f.Close()
	rf := waitTurnFailure(t, sess)
	if rf.Backend != "opencode" {
		t.Errorf("RunFailure.Backend = %q", rf.Backend)
	}
}

// TestOpencodeModelCatalogWaitsForProviders: a server that is up but still
// loading its catalog answers an empty list, then a partial one (opencode
// 2.x does for about two seconds); the probe takes the list only once it
// has stopped changing, so neither stage reaches a picker.
func TestOpencodeModelCatalogWaitsForProviders(t *testing.T) {
	f, _ := stubServeOpencode(t)
	f.loadReads = 4
	oldRetry, oldSettle := opencodeCatalogRetry, opencodeCatalogSettle
	opencodeCatalogRetry, opencodeCatalogSettle = time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() { opencodeCatalogRetry, opencodeCatalogSettle = oldRetry, oldSettle })
	bindir := t.TempDir()
	if err := os.WriteFile(filepath.Join(bindir, "opencode"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bindir+string(os.PathListSeparator)+os.Getenv("PATH"))
	ids, err := OpencodeModelCatalog(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 3 {
		t.Fatalf("ids = %v, want the three the loaded catalog lists", ids)
	}
	if n := f.catReads.Load(); n <= f.loadReads+1 {
		t.Errorf("catalog reads = %d: the probe took the list before it had settled", n)
	}
}

// TestOpencodeServerModelCatalog: the providers endpoint maps 1:1 to
// catalog ids, and the no-adapter probe answers by spawning a transient
// serve with default env and no session config, killing it after.
func TestOpencodeServerModelCatalog(t *testing.T) {
	f, spawns := stubServeOpencode(t)
	// the probe resolves the binary before it spawns; any executable will do
	bindir := t.TempDir()
	if err := os.WriteFile(filepath.Join(bindir, "opencode"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bindir+string(os.PathListSeparator)+os.Getenv("PATH"))
	ids, err := OpencodeModelCatalog(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"opencode/deepseek-v4-flash", "opencode/qwen3-coder", "openrouter/z-ai/glm-5.3-flash"}
	if len(ids) != len(want) {
		t.Fatalf("ids = %v, want %v", ids, want)
	}
	for i, w := range want {
		if ids[i] != w {
			t.Errorf("ids[%d] = %q, want %q", i, ids[i], w)
		}
	}
	if n := len(*spawns); n != 1 {
		t.Fatalf("probe spawns = %d, want one transient serve", n)
	}
	sp := (*spawns)[0]
	env := strings.Join(sp.env, "\n")
	if strings.Contains(env, "OPENCODE_CONFIG=") {
		t.Errorf("the probe's server ran with a session config:\n%s", env)
	}
	if sp.dir == "" {
		t.Error("the probe spawned with no directory at all")
	}
	if !f.killed.Load() {
		t.Error("the transient server was not killed after it answered")
	}
}

// TestOpencodeServerPermissionEvents: a guarded workspace's held tool call
// surfaces as an EventPermission named by the server's request id, and
// the answer goes to the server's permission reply endpoint — "once" for
// approve, "reject" for deny.
func TestOpencodeServerPermissionEvents(t *testing.T) {
	f, _ := stubServeOpencode(t)
	sess := ocSession(t, SessionOpts{WorkDir: t.TempDir(), Model: "opencode/x"})
	f.holdTurns()
	if err := sess.Send(context.Background(), "review the staged diff"); err != nil {
		t.Fatal(err)
	}
	f.waitPosted(t)
	f.push(`{"type":"permission.asked","properties":{"id":"perm_1","sessionID":"` + f.lastSession() +
		`","permission":"bash","patterns":["make test"],"tool":{"messageID":"msg_x","callID":"c9"}}}`)
	var perm Event
	deadline := time.After(10 * time.Second)
	for perm.Kind != EventPermission {
		select {
		case e := <-sess.Events():
			if e.Kind == EventError {
				t.Fatalf("turn errored: %v", e.Err)
			}
			if e.Kind == EventPermission {
				perm = e
			}
		case <-deadline:
			t.Fatal("no permission event")
		}
	}
	if perm.Tool != "bash" || perm.Detail != "make test" || perm.CallID != "perm_1" {
		t.Errorf("permission event = %+v, want bash/make test/perm_1", perm)
	}
	resolver, ok := Session(sess).(PermissionResolver)
	if !ok {
		t.Fatal("opencode session does not implement PermissionResolver")
	}
	if err := resolver.ResolvePermission(context.Background(), "perm_1", true); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	responds := append([]ocFakeReply(nil), f.responds...)
	f.mu.Unlock()
	if len(responds) != 1 || responds[0].RequestID != "perm_1" || responds[0].Body["reply"] != "once" {
		t.Errorf("responds = %+v, want perm_1 approved once", responds)
	}
	if err := resolver.ResolvePermission(context.Background(), "perm_1", false); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	responds = f.responds
	f.mu.Unlock()
	if responds[1].Body["reply"] != "reject" {
		t.Errorf("deny reply = %v, want reject", responds[1].Body)
	}
	f.push(f.partEvent("text", "p", "done"))
	f.releaseTurn()
	waitTurnEnd(t, sess)
}

// TestOpencodeServerPermissionFromChildSession: a task tool's child
// session asks under its own session id. The foreign ask still surfaces
// as the session's decision, not dropped like every other foreign-session
// bus event, and its answer reaches the server by request id.
func TestOpencodeServerPermissionFromChildSession(t *testing.T) {
	f, _ := stubServeOpencode(t)
	sess := ocSession(t, SessionOpts{WorkDir: t.TempDir(), Model: "opencode/x"})
	f.holdTurns()
	if err := sess.Send(context.Background(), "review the staged diff"); err != nil {
		t.Fatal(err)
	}
	f.waitPosted(t)
	f.push(`{"type":"permission.asked","properties":{"id":"perm_child","sessionID":"ses_child","permission":"bash","patterns":["make test"],"tool":{"messageID":"msg_x","callID":"c9"}}}`)
	var perm Event
	deadline := time.After(10 * time.Second)
	for perm.Kind != EventPermission {
		select {
		case e := <-sess.Events():
			if e.Kind == EventError {
				t.Fatalf("turn errored: %v", e.Err)
			}
			if e.Kind == EventPermission {
				perm = e
			}
		case <-deadline:
			t.Fatal("no permission event for the child session's ask")
		}
	}
	if perm.CallID != "perm_child" {
		t.Errorf("permission event call id = %q, want perm_child", perm.CallID)
	}
	resolver, ok := Session(sess).(PermissionResolver)
	if !ok {
		t.Fatal("opencode session does not implement PermissionResolver")
	}
	if err := resolver.ResolvePermission(context.Background(), "perm_child", true); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	responds := append([]ocFakeReply(nil), f.responds...)
	f.mu.Unlock()
	if len(responds) != 1 || responds[0].RequestID != "perm_child" || responds[0].Body["reply"] != "once" {
		t.Errorf("responds = %+v, want perm_child approved once", responds)
	}
	f.push(f.partEvent("text", "p", "done"))
	f.releaseTurn()
	waitTurnEnd(t, sess)
}

// TestOpencodeServerCountsChildAndOffTurnSpend: a task tool's subagent
// runs as a child session, and its grandchildren under it; what their
// steps cost is this session's spend, though their parts are not shown.
// Another session's steps are not. A step-finish that arrives with no turn
// open — a compaction's — is spend too, relayed without a context size.
func TestOpencodeServerCountsChildAndOffTurnSpend(t *testing.T) {
	f, _ := stubServeOpencode(t)
	sess := ocSession(t, SessionOpts{WorkDir: t.TempDir(), Model: "opencode/x"})
	f.holdTurns()
	if err := sess.Send(context.Background(), "delegate the search"); err != nil {
		t.Fatal(err)
	}
	f.waitPosted(t)
	root := f.lastSession()
	created := func(id, parent string) string {
		return fmt.Sprintf(`{"type":"session.created","properties":{"sessionID":%q,"info":{"id":%q,"parentID":%q}}}`, id, id, parent)
	}
	stepIn := func(sid string) string {
		return fmt.Sprintf(`{"type":"message.part.updated","properties":{"sessionID":%q,"part":%s}}`, sid,
			partJSON("step-finish", "sf_"+sid, sid, ""))
	}
	f.push(created("ses_child", root))
	f.push(created("ses_grand", "ses_child"))
	f.push(created("ses_other", "ses_elsewhere"))
	f.push(stepIn("ses_child"))
	f.push(stepIn("ses_grand"))
	f.push(stepIn("ses_other"))
	f.push(f.partEvent("text", "p", "done"))
	f.releaseTurn()
	var credits float64
	for _, e := range waitTurnEnd(t, sess) {
		switch e.Kind {
		case EventUsage:
			credits += e.Usage.Credits
		case EventContext:
			t.Errorf("a child's step set the context size: %+v", e.Context)
		}
	}
	if credits != 10 {
		t.Errorf("turn spend = %v credits, want 10 (child and grandchild, not the other session)", credits)
	}

	f.push(f.partEvent("step-finish", "sf_off", ""))
	select {
	case e := <-sess.Events():
		if e.Kind != EventUsage || e.Usage.Credits != 5 {
			t.Errorf("off-turn step-finish = %+v, want its usage", e)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no usage for a step-finish with no turn open")
	}
}

// TestOpencodeServerStreamsPartDeltas: opencode 1.2.16 streams a part's
// text as message.part.delta events between the part's opening and its
// finish, so text and reasoning reach the caller as they are written. The
// finished part then relays nothing the deltas already did, and the
// turn's message is the whole text once. The shapes are 1.2.16's.
func TestOpencodeServerStreamsPartDeltas(t *testing.T) {
	f, _ := stubServeOpencode(t)
	sess := ocSession(t, SessionOpts{WorkDir: t.TempDir(), Model: "opencode/x"})
	f.holdTurns()
	if err := sess.Send(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	f.waitPosted(t)
	sid := f.lastSession()
	open := func(id, typ string) string {
		return fmt.Sprintf(`{"type":"message.part.updated","properties":{"sessionID":%q,"part":{"id":%q,"sessionID":%q,"messageID":"msg_x","type":%q,"text":"","time":{"start":1}}}}`, sid, id, sid, typ)
	}
	delta := func(id, d string) string {
		return fmt.Sprintf(`{"type":"message.part.delta","properties":{"sessionID":%q,"messageID":"msg_x","partID":%q,"field":"text","delta":%q}}`, sid, id, d)
	}
	f.push(open("r1", "reasoning"))
	f.push(delta("r1", "Look at "))
	f.push(delta("r1", "main.go"))
	f.push(f.partEvent("reasoning", "r1", "Look at main.go"))
	f.push(open("p1", "text"))
	f.push(delta("p1", "Ah"))
	f.push(delta("p1", "oy"))
	// a delta for a part never opened as text (the prompt's own) is not ours
	f.push(delta("prompt", "go"))
	f.push(f.partEvent("text", "p1", "Ahoy!"))
	f.releaseTurn()
	var reasoning, text []string
	var final string
	for _, e := range waitTurnEnd(t, sess) {
		switch e.Kind {
		case EventReasoningDelta:
			reasoning = append(reasoning, e.Text)
		case EventTextDelta:
			text = append(text, e.Text)
		case EventMessage:
			final = e.Text
		}
	}
	if strings.Join(reasoning, "|") != "Look at |main.go" {
		t.Errorf("reasoning deltas = %q, want streamed as written and not repeated at the finish", reasoning)
	}
	if strings.Join(text, "|") != "Ah|oy|!" {
		t.Errorf("text deltas = %q, want the two deltas and then only the finish's remainder", text)
	}
	if final != "Ahoy!" {
		t.Errorf("final message = %q, want the whole text once", final)
	}
}

// TestOpencodeServerThoughtClosesTheTextBeforeIt: prose, a thought, then
// more prose and a tool call is two messages, each its own text once. The
// engine opens a new bubble after a thought, so a message still carrying
// the first stretch would show it twice.
func TestOpencodeServerThoughtClosesTheTextBeforeIt(t *testing.T) {
	f, _ := stubServeOpencode(t)
	sess := ocSession(t, SessionOpts{WorkDir: t.TempDir(), Model: "opencode/x"})
	f.holdTurns()
	if err := sess.Send(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	f.waitPosted(t)
	sid := f.lastSession()
	open := func(id, typ string) string {
		return fmt.Sprintf(`{"type":"message.part.updated","properties":{"sessionID":%q,"part":{"id":%q,"sessionID":%q,"messageID":"msg_x","type":%q,"text":"","time":{"start":1}}}}`, sid, id, sid, typ)
	}
	delta := func(id, d string) string {
		return fmt.Sprintf(`{"type":"message.part.delta","properties":{"sessionID":%q,"messageID":"msg_x","partID":%q,"field":"text","delta":%q}}`, sid, id, d)
	}
	f.push(open("p1", "text"))
	f.push(delta("p1", "The remove completed."))
	f.push(f.partEvent("text", "p1", "The remove completed."))
	f.push(open("r1", "reasoning"))
	f.push(delta("r1", "check the state"))
	f.push(f.partEvent("reasoning", "r1", "check the state"))
	f.push(open("p2", "text"))
	f.push(delta("p2", "Cleanup is done."))
	f.push(f.partEvent("text", "p2", "Cleanup is done."))
	f.push(f.partEvent("tool", "t1", `{"status":"running","input":{"command":"make test"}}`))
	f.releaseTurn()
	var messages []string
	for _, e := range waitTurnEnd(t, sess) {
		if e.Kind == EventMessage {
			messages = append(messages, e.Text)
		}
	}
	if strings.Join(messages, "|") != "The remove completed.|Cleanup is done." {
		t.Errorf("messages = %q, want each stretch of prose once, split at the thought", messages)
	}
}

// TestOpencodeServerAnnouncesARunningToolCall: a tool call shows as
// activity once it is running — opencode repeats the running state as
// the call's metadata moves, and it is announced once — and its finished
// part then reports only the outcome.
func TestOpencodeServerAnnouncesARunningToolCall(t *testing.T) {
	f, _ := stubServeOpencode(t)
	sess := ocSession(t, SessionOpts{WorkDir: t.TempDir(), Model: "opencode/x"})
	f.holdTurns()
	if err := sess.Send(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	f.waitPosted(t)
	f.push(f.partEvent("tool", "t1", `{"status":"pending","input":{}}`))
	running := f.partEvent("tool", "t1", `{"status":"running","input":{"command":"make test"}}`)
	f.push(running)
	var call Event
	deadline := time.After(5 * time.Second)
	for call.Kind != EventToolCall {
		select {
		case e := <-sess.Events():
			call = e
		case <-deadline:
			t.Fatal("the running call was not announced before it finished")
		}
	}
	if call.Tool != "bash" || call.Detail != "make test" || call.CallID != "c1" {
		t.Errorf("tool call = %+v, want bash/make test/c1", call)
	}
	f.push(running)
	f.push(f.partEvent("tool", "t1", `{"status":"completed","input":{"command":"make test"},"output":"PASS"}`))
	f.push(f.partEvent("text", "p", "tests pass"))
	f.releaseTurn()
	var calls, results int
	for _, e := range waitTurnEnd(t, sess) {
		switch e.Kind {
		case EventToolCall:
			calls++
		case EventToolResult:
			results++
			if e.CallID != "c1" || e.Result == nil || !e.Result.OK || e.Result.Output != "PASS" {
				t.Errorf("result = %+v, want c1 passing with its output", e)
			}
		}
	}
	if calls != 0 || results != 1 {
		t.Errorf("after the announcement: %d calls, %d results; want 0 and 1", calls, results)
	}
}

// TestOpencodeServerRejectsTheQuestionTool: a question opencode's own
// question tool raises is refused at once, so the turn carries on instead
// of holding on an answer gummi never gives.
func TestOpencodeServerRejectsTheQuestionTool(t *testing.T) {
	f, _ := stubServeOpencode(t)
	sess := ocSession(t, SessionOpts{WorkDir: t.TempDir(), Model: "opencode/x"})
	f.holdTurns()
	if err := sess.Send(context.Background(), "pick one"); err != nil {
		t.Fatal(err)
	}
	f.waitPosted(t)
	f.push(`{"type":"question.asked","properties":{"id":"que_1","sessionID":"` + f.lastSession() +
		`","questions":[{"question":"tea or coffee?","header":"drink","options":[{"label":"tea"}]}]}}`)
	deadline := time.Now().Add(5 * time.Second)
	for {
		f.mu.Lock()
		got := append([]string(nil), f.rejected...)
		f.mu.Unlock()
		if len(got) == 1 && got[0] == "que_1" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("rejected questions = %v, want [que_1]", got)
		}
		time.Sleep(10 * time.Millisecond)
	}
	f.push(f.partEvent("text", "p", "went with tea"))
	f.releaseTurn()
	waitTurnEnd(t, sess)
}

// TestOpencodeServerResumeFallback: a resume handed an id the server no
// longer knows never fails the turn — the first 404 drops the id and
// runs the turn again on a fresh conversation, stage hints back on the
// wire, at most once.
func TestOpencodeServerResumeFallback(t *testing.T) {
	f, _ := stubServeOpencode(t)
	sess := ocSession(t, SessionOpts{
		WorkDir: t.TempDir(), Model: "opencode/x",
		ResumeID: "ses_gone", SystemHints: []string{"STAGE-HINTS"},
	})
	if id := sess.SessionID(); id != "ses_gone" {
		t.Fatalf("SessionID = %q, want the handed-in id before the first turn", id)
	}
	f.holdTurns()
	if err := sess.Send(context.Background(), "review the staged diff"); err != nil {
		t.Fatal(err)
	}
	// the lost attempt 404s before the gate; the fresh retry's turn does
	// not, so it resolves only when released — with the retry's own text
	// on the bus first
	deadline := time.After(5 * time.Second)
	for {
		f.mu.Lock()
		n := len(f.msgs)
		f.mu.Unlock()
		if n >= 2 {
			break
		}
		select {
		case <-deadline:
			t.Fatalf("the fresh retry never POSTed (%d attempts seen)", n)
		case <-time.After(10 * time.Millisecond):
		}
	}
	f.push(f.partEvent("text", "p", "ok"))
	f.releaseTurn()
	waitTurnEnd(t, sess)
	f.mu.Lock()
	msgs := append([]ocFakeMsg(nil), f.msgs...)
	created := append([]string(nil), f.sids...)
	f.mu.Unlock()
	if len(msgs) != 2 {
		t.Fatalf("message POSTs = %d, want the lost attempt and the fresh retry", len(msgs))
	}
	if msgs[0].SessionID != "ses_gone" {
		t.Errorf("first attempt addressed %q, want the handed-in id", msgs[0].SessionID)
	}
	if msgs[1].SessionID != created[0] {
		t.Errorf("retry addressed %q, want the fresh %q", msgs[1].SessionID, created[0])
	}
	if id := sess.SessionID(); id != created[0] {
		t.Errorf("SessionID = %q, want the fresh conversation's id", id)
	}
	if msgs[0].Body["system"] != "STAGE-HINTS" {
		t.Errorf("the resumed attempt carried no hints: %v", msgs[0].Body["system"])
	}
	if msgs[1].Body["system"] != "STAGE-HINTS" {
		t.Errorf("the fresh retry carried no hints: %v", msgs[1].Body["system"])
	}
}

// A turn that resolves with nothing relayed is a backend that died
// silently, not a real empty pass: it surfaces as a failure.
func TestOpencodeServerZeroEventTurn(t *testing.T) {
	_, _ = stubServeOpencode(t)
	sess := ocSession(t, SessionOpts{WorkDir: t.TempDir(), Model: "opencode/x"})
	if err := sess.Send(context.Background(), "critique the plan"); err != nil {
		t.Fatal(err)
	}
	rf := waitTurnFailure(t, sess)
	if !rf.FirstTurn {
		t.Error("RunFailure.FirstTurn = false on the session's first turn")
	}
	if !strings.Contains(strings.ToLower(rf.Error()), "no output") {
		t.Errorf("failure = %q, want the silent-backend wording", rf.Error())
	}
}

// A message POST the server refuses carries the server's own reason in
// the failure, not just a status.
func TestOpencodeServerTurnFailureCarriesDiagnostic(t *testing.T) {
	f, _ := stubServeOpencode(t)
	f.failNext.Store(true)
	sess := ocSession(t, SessionOpts{WorkDir: t.TempDir(), Model: "opencode/x"})
	if err := sess.Send(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	rf := waitTurnFailure(t, sess)
	if !strings.Contains(rf.Error(), "provider not authenticated") {
		t.Errorf("failure = %q, want the server's own reason", rf.Error())
	}
}

// TestOpencodeServerSessionErrorIsTheTurnsOneFailure: opencode publishes
// a failed turn's cause on the bus ("Model not found: …") and answers the
// POST with an opaque 500. The turn ends on one failure carrying the
// bus's cause — not the cause and then the 500 as a second error that
// overwrites it.
func TestOpencodeServerSessionErrorIsTheTurnsOneFailure(t *testing.T) {
	f, _ := stubServeOpencode(t)
	sess := ocSession(t, SessionOpts{WorkDir: t.TempDir(), Model: "opencode/nope"})
	f.holdTurns()
	f.failNext.Store(true)
	if err := sess.Send(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	f.waitPosted(t)
	f.push(`{"type":"session.error","properties":{"sessionID":"` + f.lastSession() +
		`","error":{"name":"UnknownError","data":{"message":"Model not found: opencode/nope."}}}}`)
	// the bus event must land before the POST answers, as on the real server
	time.Sleep(100 * time.Millisecond)
	f.releaseTurn()
	var errs []error
	deadline := time.After(5 * time.Second)
collect:
	for {
		select {
		case e := <-sess.Events():
			if e.Kind == EventIdle {
				t.Fatal("turn ended idle; want a failure")
			}
			if e.Kind == EventError {
				errs = append(errs, e.Err)
			}
		case <-time.After(500 * time.Millisecond):
			if len(errs) > 0 {
				break collect
			}
		case <-deadline:
			t.Fatal("no failure within the window")
		}
	}
	if len(errs) != 1 {
		t.Fatalf("errors = %v, want exactly one", errs)
	}
	var rf *RunFailure
	if !errors.As(errs[0], &rf) || !strings.Contains(rf.Error(), "Model not found: opencode/nope.") {
		t.Errorf("failure = %v, want a RunFailure carrying the bus's cause", errs[0])
	}
}

// A model id without its provider is refused when the session opens, not
// sent to the server as a provider with no model.
func TestOpencodeRejectsAModelWithoutAProvider(t *testing.T) {
	stubServeOpencode(t)
	o := &Opencode{bin: "opencode"}
	for _, m := range []string{"", "claude-sonnet-5", "opencode/", "/x"} {
		if _, err := o.NewSession(context.Background(), SessionOpts{WorkDir: t.TempDir(), Model: m}); err == nil {
			t.Errorf("model %q accepted, want refused", m)
		}
	}
	if p, id, err := SplitOpencodeModel("openrouter/z-ai/glm-5.3-flash"); err != nil || p != "openrouter" || id != "z-ai/glm-5.3-flash" {
		t.Errorf("split = %q %q %v, want openrouter + z-ai/glm-5.3-flash", p, id, err)
	}
}

// TestOpencodeServerRejectsConcurrentSend: a second Send while a turn is
// in flight is a refusal (ErrBusy), never a failure.
func TestOpencodeServerRejectsConcurrentSend(t *testing.T) {
	f, _ := stubServeOpencode(t)
	sess := ocSession(t, SessionOpts{WorkDir: t.TempDir(), Model: "opencode/x"})
	f.holdTurns()
	if err := sess.Send(context.Background(), "one"); err != nil {
		t.Fatal(err)
	}
	if err := sess.Send(context.Background(), "two"); !errors.Is(err, ErrBusy) {
		t.Errorf("second Send = %v, want ErrBusy", err)
	}
	f.waitPosted(t)
	f.push(f.partEvent("text", "p", "ok"))
	f.releaseTurn()
	waitTurnEnd(t, sess)
}

// Pid implements OSProcess against the session's server, so a supervisor
// outside this process can find what the session owns.
func TestOpencodeServerPid(t *testing.T) {
	_, _ = stubServeOpencode(t)
	sess := ocSession(t, SessionOpts{WorkDir: t.TempDir(), Model: "opencode/x"})
	p, ok := Session(sess).(OSProcess)
	if !ok {
		t.Fatal("opencode session does not implement OSProcess")
	}
	// the stub's proc carries no real process: Pid reads 0 there; a real
	// spawn's pid is the server's own (integration coverage)
	if p.Pid() != 0 {
		t.Errorf("Pid = %d, want 0 with no real process behind the stub", p.Pid())
	}
}

// The readiness poll must survive a request the starting server holds
// unanswered: each poll runs on its own clock and asks again.
func TestOpencodeServerWaitReadyOutlivesAHeldRequest(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			<-r.Context().Done() // the first poll is never answered
			return
		}
		if r.URL.Path != "/config" {
			t.Errorf("polled %s", r.URL.Path)
		}
		if u, p, _ := r.BasicAuth(); u != "opencode" || p != "pw" {
			t.Errorf("auth = %q/%q", u, p)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	o := opencodeServer{base: srv.URL, password: "pw"}
	if err := o.waitReady(context.Background(), 10*time.Second, nil); err != nil {
		t.Fatal(err)
	}
}

// A server process that exits while starting fails the readiness wait at
// once — not after the full window, which a dead server can never meet.
func TestOpencodeServerWaitReadyFailsFastWhenTheServerExits(t *testing.T) {
	port, err := freeLoopbackPort() // nothing listens on it: every poll is refused
	if err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	close(exited)
	start := time.Now()
	err = opencodeServer{base: fmt.Sprintf("http://127.0.0.1:%d", port)}.waitReady(context.Background(), 30*time.Second, exited)
	if err == nil || !strings.Contains(err.Error(), "exited") {
		t.Fatalf("waitReady = %v, want the server's exit", err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("waitReady took %s on a dead server, want an immediate failure", d)
	}
}

// A closed session leaves the agent's list, so a long-lived workspace does
// not hold every session it ever opened.
func TestOpencodeForgetsClosedSessions(t *testing.T) {
	stubServeOpencode(t)
	o := &Opencode{bin: "opencode"}
	a, err := o.NewSession(context.Background(), SessionOpts{WorkDir: t.TempDir(), Model: "opencode/x"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := o.NewSession(context.Background(), SessionOpts{WorkDir: t.TempDir(), Model: "opencode/x"})
	if err != nil {
		t.Fatal(err)
	}
	_ = a.Close()
	o.mu.Lock()
	left := slices.Clone(o.sessions)
	o.mu.Unlock()
	if len(left) != 1 || left[0] != b {
		t.Errorf("sessions after one close = %v, want only the open one", left)
	}
	if err := o.Close(); err != nil {
		t.Fatal(err)
	}
	if len(o.sessions) != 0 {
		t.Errorf("sessions after the agent closed = %d, want none", len(o.sessions))
	}
}

// waitRunFailure reads the session's events until its turn fails, and
// returns that failure.
func waitRunFailure(t *testing.T, sess Session) *RunFailure {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		select {
		case e := <-sess.Events():
			var rf *RunFailure
			if e.Kind == EventError && errors.As(e.Err, &rf) {
				return rf
			}
			if e.Kind == EventIdle {
				t.Fatal("the turn ended idle, want a failure")
			}
		case <-deadline:
			t.Fatal("no failure")
		}
	}
}

// TestOpencodeStreamDroppedMidTurnCarriesOn: a 1.x server that drops its
// event stream mid-turn while it keeps running does not fail the turn.
// The bus is opened again, the turn ends when its POST does, and a part
// that was streaming across the gap relays the text its lost deltas held.
func TestOpencodeStreamDroppedMidTurnCarriesOn(t *testing.T) {
	f, _ := stubServeOpencode(t)
	sess := ocSession(t, SessionOpts{WorkDir: t.TempDir(), Model: "opencode/x"})
	f.holdTurns()
	if err := sess.Send(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	f.waitPosted(t)
	sid := f.lastSession()
	f.push(fmt.Sprintf(`{"type":"message.part.updated","properties":{"sessionID":%q,"part":{"id":"p1","sessionID":%q,"messageID":"msg_x","type":"text","text":"","time":{"start":1}}}}`, sid, sid))
	f.push(fmt.Sprintf(`{"type":"message.part.delta","properties":{"sessionID":%q,"messageID":"msg_x","partID":"p1","field":"text","delta":"Half "}}`, sid))
	f.dropStream()
	f.push(f.partEvent("text", "p1", "Half and the rest."))
	f.releaseTurn()
	var text []string
	var final string
	for _, e := range waitTurnEnd(t, sess) {
		switch e.Kind {
		case EventTextDelta:
			text = append(text, e.Text)
		case EventMessage:
			final = e.Text
		case EventError:
			t.Errorf("unexpected error event: %v", e.Err)
		}
	}
	if got := strings.Join(text, ""); got != "Half and the rest." {
		t.Errorf("streamed text = %q, want the whole part once", got)
	}
	if final != "Half and the rest." {
		t.Errorf("final message = %q", final)
	}
}

// TestOpencodeStreamLostNamesItsCause:a turn whose event stream ends
// under it fails naming why — the server still running, the server gone
// with its status and last output, a 1.x instance reset, an event too
// large to read — rather than one sentence for all of them.
func TestOpencodeStreamLostNamesItsCause(t *testing.T) {
	start := func(t *testing.T) (*ocFake, *opencodeSession) {
		f, _ := stubServeOpencode(t)
		sess := ocSession(t, SessionOpts{WorkDir: t.TempDir(), Model: "opencode/x"})
		f.holdTurns()
		if err := sess.Send(context.Background(), "go"); err != nil {
			t.Fatal(err)
		}
		f.waitPosted(t)
		return f, sess
	}

	t.Run("closed while running, again and again", func(t *testing.T) {
		f, sess := start(t)
		for range ocBusQuickDrops + 1 {
			f.dropStream()
		}
		rf := waitRunFailure(t, sess)
		if !strings.Contains(rf.Error(), "closed its event stream mid-turn (the server is still running)") {
			t.Errorf("failure = %q", rf.Error())
		}
		// the bus is opened again, so the next turn's text still arrives
		f.releaseTurn()
		f.holdTurns()
		if err := sess.Send(context.Background(), "again"); err != nil {
			t.Fatal(err)
		}
		f.waitPostedN(t, 2)
		f.push(f.partEvent("text", "p2", "back"))
		deadline := time.After(10 * time.Second)
		for relayed := false; !relayed; {
			select {
			case e := <-sess.Events():
				relayed = e.Kind == EventTextDelta && e.Text == "back"
			case <-deadline:
				t.Fatal("the next turn's text never arrived: the bus was not opened again")
			}
		}
		f.releaseTurn()
		waitTurnEnd(t, sess)
	})

	t.Run("server exited", func(t *testing.T) {
		f, sess := start(t)
		cmd := exec.Command("sh", "-c", "exit 3")
		_ = cmd.Run()
		exited := make(chan struct{})
		close(exited)
		stderr := &strings.Builder{}
		stderr.WriteString("starting\n\nfatal: out of memory\n")
		sess.mu.Lock()
		sess.proc.cmd, sess.proc.exited, sess.proc.stderr = cmd, exited, stderr
		sess.mu.Unlock()
		f.dropStream()
		got := waitRunFailure(t, sess).Error()
		if want := "the opencode server exited mid-turn (exit status 3); its last output: starting | fatal: out of memory"; !strings.Contains(got, want) {
			t.Errorf("failure = %q, want it to hold %q", got, want)
		}
	})

	t.Run("instance reset", func(t *testing.T) {
		f, sess := start(t)
		f.push(`{"type":"server.instance.disposed","properties":{"directory":"/w"}}`)
		f.dropStream()
		if got := waitRunFailure(t, sess).Error(); !strings.Contains(got, "reset its instance for this directory mid-turn") {
			t.Errorf("failure = %q", got)
		}
	})

	t.Run("event too large", func(t *testing.T) {
		f, sess := start(t)
		f.push(`{"type":"message.part.updated","properties":{"part":{"text":"` + strings.Repeat("x", ocMaxSSEEvent) + `"}}}`)
		if got := waitRunFailure(t, sess).Error(); !strings.Contains(got, "an event over 8 MB") {
			t.Errorf("failure = %q", got)
		}
	})
}
