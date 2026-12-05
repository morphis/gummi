package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/state"
	"github.com/morphis/gummi/internal/threadfold"
	"github.com/morphis/gummi/internal/ui"
	"github.com/morphis/gummi/internal/ui/theme"
	"github.com/morphis/gummi/internal/webapi"
	"github.com/morphis/gummi/internal/worktree"
)

// docsBoard is a server over a real board: a git repository, a
// workspace, a store, a worktree pool and an engine on the fake agent,
// with one card at implement whose worktree carries every kind of change
// a diff can show.
type docsBoard struct {
	*harness
	c     *http.Client
	root  string
	wt    string // the card's worktree
	f     domain.Feature
	store *state.Store
	eng   *engine.Engine
	rev1  string // the worktree's first commit
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// docsShellSetup, when a test sets it, configures the docs board's Shell
// before its loop starts.
var docsShellSetup func(*ui.Shell)

// docsSeedSession, when a test sets it, makes the docs board's card a
// session (FF-001) rather than a retired workflow card (FD-001).
var docsSeedSession bool

func newDocsBoard(t *testing.T, ag agent.Agent, mutate ...func(*Options)) *docsBoard {
	t.Helper()
	ctx := context.Background()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	gitIn(t, root, "init", "-q", "-b", "main")
	gitIn(t, root, "config", "user.name", "t")
	gitIn(t, root, "config", "user.email", "t@e.invalid")
	writeFile(t, filepath.Join(root, "main.go"), "package main\n\nfunc a() {}\n\n// end\n")
	writeFile(t, filepath.Join(root, "gone.txt"), "bye\n")
	writeFile(t, filepath.Join(root, "old.md"), "one\ntwo\nthree\nfour\nfive\nsix\nseven\neight\n")
	writeFile(t, filepath.Join(root, "logo.png"), "\x89PNG\x00\x01\x02")
	gitIn(t, root, "add", ".")
	gitIn(t, root, "commit", "-q", "-m", "init")

	ws, err := state.Init(root, root)
	if err != nil {
		t.Fatal(err)
	}
	store, err := state.OpenStore(ws.DBFile())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	mgr, err := worktree.NewManager(ctx, root, root)
	if err != nil {
		t.Fatal(err)
	}
	pool := worktree.WrapSingle(mgr)
	eng := engine.New(engine.Config{
		Agents: map[string]agent.Agent{"": ag, ag.Name(): ag}, Store: store, Pool: pool,
		Workspace: ws, Model: "fake-model", Persist: true,
	})
	t.Cleanup(func() { eng.Close() })

	f := domain.Feature{ID: "FD-001", Num: 1, Title: "Dark mode", Slug: "dark-mode", Stage: domain.StageImplement}
	if docsSeedSession {
		f = domain.Feature{ID: "FF-001", Num: 1, Kind: domain.KindFreeform, Title: "Dark mode", Slug: "dark-mode", Stage: domain.StageOpen}
	}
	if err := store.CreateFeature(ctx, &f); err != nil {
		t.Fatal(err)
	}
	// a second card nobody has started: no document, no worktree
	later := domain.Feature{ID: "FD-002", Num: 2, Title: "Later", Slug: "later", Stage: domain.StageTodo}
	if err := store.CreateFeature(ctx, &later); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Create(ctx, &f); err != nil {
		t.Fatal(err)
	}
	wt := filepath.Join(root, f.WorktreePath())
	writeFile(t, filepath.Join(wt, "main.go"), "package main\n\nfunc a() { b() }\nfunc b() {}\n\n// end\n")
	writeFile(t, filepath.Join(wt, "new.txt"), "hello\n")
	gitIn(t, wt, "rm", "-q", "gone.txt")
	gitIn(t, wt, "mv", "old.md", "renamed.md")
	writeFile(t, filepath.Join(wt, "renamed.md"), "one\ntwo\nthree\nfour\nFIVE\nsix\nseven\neight\n")
	writeFile(t, filepath.Join(wt, "logo.png"), "\x89PNG\x00\x09\x09")
	gitIn(t, wt, "add", "-A")
	gitIn(t, wt, "commit", "-q", "-m", "work")
	rev1 := gitIn(t, wt, "rev-parse", "HEAD")

	shell := ui.NewShell(theme.GummiDark(), "v0-test")
	shell.SetCopilotHint(false)
	shell.SetMotion(false)
	shell.Attach(store, pool, ws)
	shell.AttachEngine(eng)
	// the server does not exist yet when the hook must be set; it is
	// reached through this once it does
	var publish atomic.Pointer[func(webapi.Change)]
	shell.SetChangeHook(func(c webapi.Change) {
		if p := publish.Load(); p != nil {
			(*p)(c)
		}
	})
	if docsShellSetup != nil {
		docsShellSetup(shell)
	}
	bridge := ui.NewHeadless(shell)
	go func() { _ = bridge.Run() }()
	t.Cleanup(bridge.Stop)

	h := newHarness(t, append([]func(*Options){func(o *Options) { o.Board = bridge }}, mutate...)...)
	pub := h.srv.Publish
	publish.Store(&pub)
	b := &docsBoard{harness: h, c: h.client(), root: root, wt: wt, f: f, store: store, eng: eng, rev1: rev1}
	h.pair(b.c, "Simon")

	// wait for the board's first row load
	deadline := time.Now().Add(10 * time.Second)
	for {
		res, _ := h.do(b.c, http.MethodGet, "/api/cards/"+string(f.ID), "")
		if res.StatusCode == http.StatusOK {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the board never loaded %s", f.ID)
		}
		time.Sleep(10 * time.Millisecond)
	}
	return b
}

// get decodes a GET's JSON body into v and returns the status.
func (b *docsBoard) get(path string, v any) int {
	b.t.Helper()
	return b.send(http.MethodGet, path, "", v)
}

func (b *docsBoard) send(method, path, body string, v any) int {
	b.t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, b.http.URL+path, rd)
	if err != nil {
		b.t.Fatal(err)
	}
	if method != http.MethodGet {
		req.Header.Set("Origin", b.http.URL)
	}
	res, err := b.c.Do(req)
	if err != nil {
		b.t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	raw, _ := io.ReadAll(res.Body)
	if v != nil && res.StatusCode < 300 {
		if err := json.Unmarshal(raw, v); err != nil {
			b.t.Fatalf("%s %s: %v\n%s", method, path, err, raw)
		}
	}
	return res.StatusCode
}

func pl(v any) string { raw, _ := json.Marshal(v); return string(raw) }

// The thread pages by seq, and an item that grew after it was delivered
// comes back under the same key.
func TestDocsThreadPagesAndUpsertsByKey(t *testing.T) {
	b := newDocsBoard(t, agent.NewFake("ok"))
	ctx := context.Background()
	at := time.Date(2026, 9, 27, 9, 0, 0, 0, time.UTC)
	impl, verify := domain.StageImplement, domain.StageVerify
	add := func(evs ...state.CardEvent) {
		t.Helper()
		for i := range evs {
			evs[i].Feature = b.f.ID
			at = at.Add(time.Minute)
			evs[i].At = at
		}
		if err := b.store.AppendEvents(ctx, evs); err != nil {
			t.Fatal(err)
		}
	}
	add(
		state.CardEvent{Stage: impl, Kind: state.EventStageEnter, Payload: pl(threadfold.StageEnterPayload{Role: "implementer", Model: "m-1", Flavor: "stage"})},
		state.CardEvent{Stage: impl, Kind: state.EventMessage, Payload: pl(threadfold.MessagePayload{Author: "assistant", Content: "Starting **now**."})},
		state.CardEvent{Stage: impl, Kind: state.EventTool, Status: state.StatusOK, Payload: pl(state.ToolPayload{Label: "Bash  go build", Tool: "Bash", Detail: "go build"})},
	)
	var first webapi.Thread
	if st := b.get("/api/cards/FD-001/thread", &first); st != http.StatusOK {
		t.Fatalf("thread = %d", st)
	}
	if len(first.Items) != 3 || first.Items[0].T != webapi.ItemStage || first.Items[1].T != webapi.ItemMessage || first.Items[2].T != webapi.ItemActivity {
		t.Fatalf("items = %+v", first.Items)
	}
	if first.Items[1].Author != "implementer" || first.Items[1].Text != "Starting **now**." {
		t.Errorf("message = %+v", first.Items[1])
	}
	if first.Items[0].Exited {
		t.Errorf("a running stage's divider says it exited: %+v", first.Items[0])
	}
	divider, tools := first.Items[0].Key, first.Items[2].Key

	// the tool group grows, the stage exits, and verify runs its checks
	add(
		state.CardEvent{Stage: impl, Kind: state.EventTool, Status: state.StatusFail, Output: "boom", Payload: pl(state.ToolPayload{Label: "Bash  go test", Tool: "Bash", Detail: "go test"})},
		state.CardEvent{Stage: impl, Kind: state.EventStageExit, Payload: pl(threadfold.StageExitPayload{Verdict: "done", Credits: 1.5})},
		state.CardEvent{Stage: verify, Kind: state.EventStageEnter, Payload: pl(threadfold.StageEnterPayload{Role: "gummi", Flavor: "stage"})},
		state.CardEvent{Stage: verify, Kind: state.EventTool, Status: state.StatusOK, Payload: pl(state.ToolPayload{Label: "check build: pass", MS: 900})},
		state.CardEvent{Stage: verify, Kind: state.EventTool, Status: state.StatusFail, Output: "FAIL x", Payload: pl(state.ToolPayload{Label: "check test: FAIL (exit 1)"})},
	)
	var next webapi.Thread
	b.get(fmt.Sprintf("/api/cards/FD-001/thread?after=%d", first.LastSeq), &next)
	byKey := map[string]webapi.Item{}
	for _, it := range next.Items {
		if it.Seq <= first.LastSeq {
			t.Errorf("item %s (seq %d) is not newer than after=%d", it.Key, it.Seq, first.LastSeq)
		}
		byKey[it.Key] = it
	}
	if d, ok := byKey[divider]; !ok || !d.Exited || d.Verdict != "done" {
		t.Errorf("the divider did not come back settled under its key: %+v", next.Items)
	}
	if g, ok := byKey[tools]; !ok || len(g.Items) != 1 || len(g.Items[0].Tools) != 2 || g.Items[0].Tools[1].Status != "fail" || g.Items[0].Tools[1].Output != "boom" {
		t.Errorf("the tool group did not come back grown under its key: %+v", g)
	}
	if _, ok := byKey[first.Items[1].Key]; ok {
		t.Error("an item that did not change was delivered again")
	}
	var checks []webapi.CheckRun
	for _, it := range next.Items {
		if it.T == webapi.ItemVerify {
			checks = it.Checks
		}
	}
	if len(checks) != 2 || !checks[0].OK || checks[0].Ms != 900 ||
		checks[1].OK || checks[1].Status != "FAIL (exit 1)" || checks[1].Output != "FAIL x" {
		t.Errorf("checks = %+v, want build and test", checks)
	}
	if next.LastSeq <= first.LastSeq {
		t.Errorf("lastSeq did not move: %d → %d", first.LastSeq, next.LastSeq)
	}
	var none webapi.Thread
	b.get(fmt.Sprintf("/api/cards/FD-001/thread?after=%d", next.LastSeq), &none)
	if len(none.Items) != 0 {
		t.Errorf("paging past the end returned %+v", none.Items)
	}
	if st := b.get("/api/cards/FD-001/thread?after=x", nil); st != http.StatusBadRequest {
		t.Errorf("a bad after = %d", st)
	}

}

// A running session's turn is the live conversation: what it streams, the
// tool in flight and the turns so far, on the live block and the thread.
func TestDocsLiveDuringARunningSession(t *testing.T) {
	fake := agent.NewFake("")
	fake.Responder = func(_ agent.SessionOpts, msg string) []agent.Event {
		if msg != "go on" {
			// the chat's own kickoff, which opens every attached session
			return []agent.Event{{Kind: agent.EventMessage, Text: "hi there"}, {Kind: agent.EventIdle}}
		}
		// a turn that is still going: a tool in flight, a reply arriving
		return []agent.Event{
			{Kind: agent.EventToolCall, CallID: "c1", Tool: "Bash", Detail: "go test ./..."},
			{Kind: agent.EventTextDelta, Text: "Running the te"},
		}
	}
	b := newDocsBoard(t, fake)
	ctx := context.Background()
	stream := b.events(b.c, "")
	id, _ := domain.NewID(domain.KindFreeform, 3)
	now := time.Now()
	f := domain.Feature{
		ID: id, Num: 3, Kind: domain.KindFreeform, Title: "Tidy up", Slug: "tidy-up", Stage: domain.StageOpen,
		BranchScheme: domain.BranchSchemeKind, CreatedAt: now, UpdatedAt: now,
	}
	if err := b.store.CreateFeature(ctx, &f); err != nil {
		t.Fatal(err)
	}
	ff, err := b.eng.OpenFreeform(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	if err := ff.Kickoff(ctx); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the kickoff turn to settle", func() bool { return !ff.Busy() })
	if err := ff.Send(ctx, "go on"); err != nil {
		t.Fatal(err)
	}
	path := "/api/cards/" + string(id)
	var live webapi.Live
	waitFor(t, "the live stream", func() bool {
		live = webapi.Live{}
		b.get(path+"/live", &live)
		return live.Freeform != nil && live.Freeform.Streaming != ""
	})
	conv := live.Freeform
	if !conv.Busy || conv.Streaming != "Running the te" {
		t.Errorf("live conversation = %+v, want busy with the streaming text", conv)
	}
	if conv.Tool == nil || conv.Tool.Tool != "Bash" || conv.Tool.Detail != "go test ./..." || conv.Tool.Status != "running" {
		t.Errorf("tool in flight = %+v", conv.Tool)
	}
	var said []string
	for _, tn := range conv.Turns {
		said = append(said, tn.Author+":"+tn.Text)
	}
	if got := strings.Join(said, "|"); !strings.Contains(got, "implementer:hi there|you:go on") {
		t.Errorf("turns = %q", got)
	}
	stream.until("live")

	var th webapi.Thread
	b.get(path+"/thread", &th)
	if th.Live == nil || th.Live.Freeform == nil || th.Live.Freeform.Streaming == "" {
		t.Errorf("the thread does not carry the live conversation: %+v", th.Live)
	}
}

// The earlier turns of a live conversation are asked for by number, and
// only of a conversation the card is having.
func TestDocsLiveEarlierRefusals(t *testing.T) {
	b := newDocsBoard(t, agent.NewFake("ok"))
	if st := b.get("/api/cards/FD-001/live/earlier?conv=freeform&before=x", nil); st != http.StatusBadRequest {
		t.Errorf("a bad before = %d", st)
	}
	if st := b.get("/api/cards/FD-001/live/earlier?conv=freeform&before=0", nil); st != http.StatusNotFound {
		t.Errorf("a feature card's freeform conversation = %d", st)
	}
	if st := b.get("/api/cards/FD-001/live/earlier?conv=stage&before=0", nil); st != http.StatusNotFound {
		t.Errorf("a stage run that is not running = %d", st)
	}
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestDocsStatsAndFleet(t *testing.T) {
	b := newDocsBoard(t, agent.NewFake("ok"))
	ctx := context.Background()
	now := time.Now().UTC()
	impl := domain.StageImplement
	if err := b.store.AppendEvents(ctx, []state.CardEvent{
		{Feature: b.f.ID, Stage: impl, Kind: state.EventStageEnter, At: now.Add(-time.Hour), Payload: pl(threadfold.StageEnterPayload{Role: "implementer", Model: "m-1", Flavor: "stage"})},
		{Feature: b.f.ID, Stage: impl, Kind: state.EventMessage, At: now.Add(-50 * time.Minute), Payload: pl(threadfold.MessagePayload{Author: "assistant", Content: "done"})},
		{Feature: b.f.ID, Stage: impl, Kind: state.EventStageExit, At: now.Add(-30 * time.Minute), Payload: pl(threadfold.StageExitPayload{Verdict: "done", Credits: 2})},
	}); err != nil {
		t.Fatal(err)
	}
	var st webapi.CardStats
	if code := b.get("/api/cards/FD-001/stats", &st); code != http.StatusOK {
		t.Fatalf("stats = %d", code)
	}
	if st.ID != "FD-001" || st.Stage != "implement" || len(st.Sessions) != 1 || st.Sessions[0].Role != "implementer" || st.Sessions[0].Ended.IsZero() {
		t.Errorf("stats = %+v", st)
	}
	var fl webapi.Fleet
	if code := b.get("/api/fleet", &fl); code != http.StatusOK {
		t.Fatalf("fleet = %d", code)
	}
	if len(fl.Lanes) != 1 || fl.Lanes[0].ID != "FD-001" || len(fl.Lanes[0].Blocks) != 1 || fl.To.Sub(fl.From) != 24*time.Hour {
		t.Errorf("fleet = %+v", fl)
	}
	var old webapi.Fleet
	q := "/api/fleet?from=" + now.Add(-72*time.Hour).Format(time.RFC3339) + "&to=" + now.Add(-48*time.Hour).Format(time.RFC3339)
	if code := b.get(q, &old); code != http.StatusOK || len(old.Lanes) != 0 {
		t.Errorf("an empty window = %d %+v", code, old.Lanes)
	}
	var all webapi.Fleet
	// the whole history starts where the history does, never at the zero time
	if code := b.get("/api/fleet?from=all", &all); code != http.StatusOK || len(all.Lanes) != 1 ||
		!all.From.Equal(all.Lanes[0].Blocks[0].From) || all.AllTimeCards != 2 {
		t.Errorf("all time = %d %+v", code, all)
	}
	if code := b.get("/api/fleet?from=yesterday", nil); code != http.StatusBadRequest {
		t.Errorf("a bad from = %d", code)
	}
}
