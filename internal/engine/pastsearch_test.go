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

	got := e.pastSearch(ctx, self.ID, "PARSER", "", 0)
	for _, want := range []string{"random order", "deploy docs now cover", "The Parser test flakes", string(flaky.ID), string(docs.ID), `"fix the flaky parser test"`} {
		if !strings.Contains(got, want) {
			t.Errorf("a search for parser lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "has anyone fixed") || strings.Contains(got, string(self.ID)) {
		t.Errorf("the search read the asking session's own thread:\n%s", got)
	}

	// every term must appear: "parser map" is one message, not three
	got = e.pastSearch(ctx, self.ID, "parser Map", "", 0)
	if !strings.Contains(got, "random order") || strings.Contains(got, "deploy docs") || strings.Contains(got, "flakes on CI") {
		t.Errorf("a two-term search is not all-terms:\n%s", got)
	}

	if got := e.pastSearch(ctx, self.ID, "kubernetes", "", 0); got != "nothing found" {
		t.Errorf("a search for nothing = %q", got)
	}
	if got := e.pastSearch(ctx, self.ID, "kubernetes helm", "", 0); got != "nothing found" {
		t.Errorf("a search none of whose words appear = %q", got)
	}
}

// TestPastSearchFallsBackToTheClosestTurns: when no turn holds every word,
// the turns holding the most of them come back, said so and ranked, rather
// than nothing.
func TestPastSearchFallsBackToTheClosestTurns(t *testing.T) {
	e, self, _, _ := pastEngine(t)
	ctx := context.Background()

	got := e.pastSearch(ctx, self.ID, "parser map kubernetes", "", 0)
	if !strings.HasPrefix(got, `no turn holds all of "parser map kubernetes"`) {
		t.Fatalf("a partial answer does not say so:\n%s", got)
	}
	best := strings.Index(got, "random order")
	other := strings.Index(got, "deploy docs now cover")
	if best < 0 || other < 0 || best > other {
		t.Errorf("the turn holding two words is not ranked above those holding one:\n%s", got)
	}
	if !strings.Contains(got, "(2 of 3 words)") || !strings.Contains(got, "(1 of 3 words)") {
		t.Errorf("a partial hit does not say how many words it holds:\n%s", got)
	}
	if strings.Contains(got, "has anyone fixed") {
		t.Errorf("the fallback read the asking session's own thread:\n%s", got)
	}

	// a search every word of which is found somewhere together is not partial
	if got := e.pastSearch(ctx, self.ID, "parser map", "", 0); strings.Contains(got, "no turn holds") {
		t.Errorf("an all-terms hit was answered as partial:\n%s", got)
	}
}

// TestPastSearchReadsFromAHitsTurn: a hit names its turn, and a read of its
// session from that turn starts there instead of at the thread's start.
func TestPastSearchReadsFromAHitsTurn(t *testing.T) {
	e, self, flaky, _ := pastEngine(t)
	ctx := context.Background()

	if got := e.pastSearch(ctx, self.ID, "random order", "", 0); !strings.Contains(got, "turn 1,") {
		t.Errorf("a hit does not name its turn:\n%s", got)
	}
	got := e.pastSearch(ctx, self.ID, "", string(flaky.ID), 1)
	if !strings.Contains(got, "from turn 1") {
		t.Errorf("a read from a turn does not say where it starts:\n%s", got)
	}
	if strings.Contains(got, "flakes on CI") || !strings.Contains(got, "random order") || !strings.Contains(got, "ship the fix") {
		t.Errorf("a read from turn 1 is not the thread from there on:\n%s", got)
	}
	if !strings.Contains(got, "[turn 2,") {
		t.Errorf("a read does not number its turns:\n%s", got)
	}
}

// TestPastSearchReadsOneThreadFromItsStart: session alone reads that thread
// oldest first; session with a query keeps the search to that thread.
func TestPastSearchReadsOneThreadFromItsStart(t *testing.T) {
	e, self, flaky, _ := pastEngine(t)
	ctx := context.Background()

	got := e.pastSearch(ctx, self.ID, "", string(flaky.ID), 0)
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
	if alt := e.pastSearch(ctx, self.ID, "", "2", 0); alt != got {
		t.Errorf("reading by number = %q, want what reading by id gave", alt)
	}

	got = e.pastSearch(ctx, self.ID, "parser", string(flaky.ID), 0)
	if strings.Contains(got, "deploy docs") || !strings.Contains(got, "random order") {
		t.Errorf("a search kept to one session left it:\n%s", got)
	}
}

// TestPastSearchRefusesWhatItCannotAnswer: no query and no session, or a session
// the workspace lacks, is refused in words, not answered with nothing.
func TestPastSearchRefusesWhatItCannotAnswer(t *testing.T) {
	e, self, _, _ := pastEngine(t)
	ctx := context.Background()
	if got := e.pastSearch(ctx, self.ID, "  ", " ", 0); got != "give a query, a session, or both" {
		t.Errorf("an empty search = %q", got)
	}
	if got := e.pastSearch(ctx, self.ID, "parser", "FF-999", 0); !strings.Contains(got, `no session "FF-999"`) {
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
	got := e.pastSearch(ctx, asks.ID, "zebra", "", 0)
	for _, want := range []string{"what about the zebra?", "zebra crossing is painted", string(said.ID)} {
		if !strings.Contains(got, want) {
			t.Fatalf("past_search zebra = %q, want it to hold %q", got, want)
		}
	}
}
