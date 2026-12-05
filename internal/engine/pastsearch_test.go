package engine

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/state"
)

// pastTurns is each session's stored conversation so far, for pastMessage.
var (
	pastTurnsMu sync.Mutex
	pastTurns   = map[*state.Store]map[domain.SessionID][]state.ConversationMessage{}
)

// pastMessage adds one turn to a session's stored conversation, the way the
// engine persists a session (state.SaveConversation, the whole transcript).
func pastMessage(t *testing.T, store *state.Store, id domain.SessionID, at time.Time, author, content string) {
	t.Helper()
	pastTurnsMu.Lock()
	defer pastTurnsMu.Unlock()
	if pastTurns[store] == nil {
		pastTurns[store] = map[domain.SessionID][]state.ConversationMessage{}
	}
	tr := append(pastTurns[store][id], state.ConversationMessage{Author: author, Content: content, At: at})
	pastTurns[store][id] = tr
	if err := store.SaveConversation(context.Background(), state.ConversationSnapshot{
		Session: id, Stage: domain.StageOpen, Role: "session", State: "idle", Transcript: tr,
	}); err != nil {
		t.Fatal(err)
	}
}

// pastEngine is an engine over three sessions: FF-001 asks, FF-002 and
// FF-003 left threads behind.
func pastEngine(t *testing.T) (*Engine, domain.Session, domain.Session, domain.Session) {
	t.Helper()
	e := newEngine(t, agent.NewFake("ok"))
	self := freeformSession(1, "the asking session")
	flaky := freeformSession(2, "fix the flaky parser test")
	docs := freeformSession(3, "write the deploy docs")
	for _, f := range []domain.Session{self, flaky, docs} {
		createSession(t, e.cfg.Store, f)
	}
	at := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	store := e.cfg.Store
	pastMessage(t, store, flaky.ID, at, "user", "The Parser test flakes on CI")
	pastMessage(t, store, flaky.ID, at.Add(time.Minute), "assistant", "Found it: the parser reads a map in random order")
	pastMessage(t, store, flaky.ID, at.Add(2*time.Minute), "user", "ship the fix")
	pastMessage(t, store, docs.ID, at.Add(3*time.Minute), "assistant", "The deploy docs now cover the parser flags")
	pastMessage(t, store, self.ID, at.Add(4*time.Minute), "user", "has anyone fixed the parser already?")
	return e, self, flaky, docs
}

// TestPastSearchFindsEveryTermInOtherThreads: a query matches a message
// holding all of its words, in any case, on any session but the asking one.
func TestPastSearchFindsEveryTermInOtherThreads(t *testing.T) {
	e, self, flaky, docs := pastEngine(t)
	ctx := context.Background()

	got := e.pastSearch(ctx, self.ID, "PARSER", "")
	for _, want := range []string{"random order", "deploy docs now cover", "The Parser test flakes", string(flaky.ID), string(docs.ID), `"fix the flaky parser test"`} {
		if !strings.Contains(got, want) {
			t.Errorf("a search for parser lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "has anyone fixed") || strings.Contains(got, string(self.ID)) {
		t.Errorf("the search read the asking session's own thread:\n%s", got)
	}

	// every term must appear: "parser map" is one message, not three
	got = e.pastSearch(ctx, self.ID, "parser Map", "")
	if !strings.Contains(got, "random order") || strings.Contains(got, "deploy docs") || strings.Contains(got, "flakes on CI") {
		t.Errorf("a two-term search is not all-terms:\n%s", got)
	}

	if got := e.pastSearch(ctx, self.ID, "kubernetes", ""); got != "nothing found" {
		t.Errorf("a search for nothing = %q", got)
	}
}

// TestPastSearchReadsOneThreadFromItsStart: session alone reads that thread
// oldest first; session with a query keeps the search to that thread.
func TestPastSearchReadsOneThreadFromItsStart(t *testing.T) {
	e, self, flaky, _ := pastEngine(t)
	ctx := context.Background()

	got := e.pastSearch(ctx, self.ID, "", string(flaky.ID))
	if !strings.HasPrefix(got, string(flaky.ID)) || !strings.Contains(got, "from its start") {
		t.Errorf("a read does not name the thread it reads:\n%s", got)
	}
	first := strings.Index(got, "flakes on CI")
	second := strings.Index(got, "random order")
	third := strings.Index(got, "ship the fix")
	if first < 0 || second < 0 || third < 0 || first >= second || second >= third {
		t.Errorf("the thread is not read oldest first:\n%s", got)
	}
	if strings.Contains(got, "deploy docs") {
		t.Errorf("a read of one session drew another's thread:\n%s", got)
	}

	// the number alone names the session too
	if alt := e.pastSearch(ctx, self.ID, "", "2"); alt != got {
		t.Errorf("reading by number = %q, want what reading by id gave", alt)
	}

	got = e.pastSearch(ctx, self.ID, "parser", string(flaky.ID))
	if strings.Contains(got, "deploy docs") || !strings.Contains(got, "random order") {
		t.Errorf("a search kept to one session left it:\n%s", got)
	}
}

// TestPastSearchRefusesWhatItCannotAnswer: no query and no session, or a session
// the workspace lacks, is refused in words, not answered with nothing.
func TestPastSearchRefusesWhatItCannotAnswer(t *testing.T) {
	e, self, _, _ := pastEngine(t)
	ctx := context.Background()
	if got := e.pastSearch(ctx, self.ID, "  ", " "); got != "give a query, a session, or both" {
		t.Errorf("an empty search = %q", got)
	}
	if got := e.pastSearch(ctx, self.ID, "parser", "FF-999"); !strings.Contains(got, `no session "FF-999"`) {
		t.Errorf("an unknown session = %q", got)
	}
}

// TestPastSearchIsOfferedBesideMemory: a session with a tool route is
// handed past_search and its hint; one with none gets neither.
func TestPastSearchIsOfferedBesideMemory(t *testing.T) {
	for _, tc := range []struct {
		name string
		caps agent.Capabilities
		want bool
	}{
		{name: "client tools", caps: agent.Capabilities{ClientTools: true, UsageEvents: true, Interrupt: true}, want: true},
		{name: "no tool route", caps: agent.Capabilities{UsageEvents: true, Interrupt: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var offered, hints []string
			ag := &agent.Fake{Responder: func(opts agent.SessionOpts, _ string) []agent.Event {
				mu.Lock()
				for _, td := range opts.Tools {
					offered = append(offered, td.Name)
				}
				hints = opts.SystemHints
				mu.Unlock()
				return []agent.Event{{Kind: agent.EventMessage, Text: "ok"}, {Kind: agent.EventIdle}}
			}}
			ag.Caps = tc.caps
			e := newEngine(t, ag)
			f := freeformSession(1, "look back")
			createSession(t, e.cfg.Store, f)
			ff, err := e.OpenFreeform(context.Background(), f)
			if err != nil {
				t.Fatal(err)
			}
			if err := ff.Send(context.Background(), "hi"); err != nil {
				t.Fatal(err)
			}
			waitFreeformIdle(t, ff)
			mu.Lock()
			tools := strings.Join(offered, ",")
			joined := strings.Join(hints, "\n")
			mu.Unlock()
			if has := strings.Contains(tools, pastSearchToolName); has != tc.want {
				t.Errorf("tools offered = %s, want past_search offered %v", tools, tc.want)
			}
			if has := strings.Contains(joined, pastSearchHint); has != tc.want {
				t.Errorf("past_search's hint present = %v, want %v", has, tc.want)
			}
		})
	}
}

// TestPastSearchFindsWhatALiveSessionSaid: a session's own turns, as the
// engine persists them, are what another session's search finds.
func TestPastSearchFindsWhatALiveSessionSaid(t *testing.T) {
	ctx := context.Background()
	ws, store := newRepo(t)
	said := freeformSession(1, "the zebra session")
	asks := freeformSession(2, "the asking session")
	createSession(t, store, said)
	createSession(t, store, asks)
	e := persistEngine(t, agent.NewFake("The zebra crossing is painted."), ws, store)
	attach(t, e, said)
	waitTurn(t, e)
	if err := e.Freeform(said.ID).Send(ctx, "what about the zebra?"); err != nil {
		t.Fatal(err)
	}
	waitTurn(t, e)
	got := e.pastSearch(ctx, asks.ID, "zebra", "")
	for _, want := range []string{"what about the zebra?", "zebra crossing is painted", string(said.ID)} {
		if !strings.Contains(got, want) {
			t.Fatalf("past_search zebra = %q, want it to hold %q", got, want)
		}
	}
}
