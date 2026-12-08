package web

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/engine"
	"github.com/morphis/gummi/internal/webapi"
)

// namedFake is the fake agent under a real backend's name, so a session
// can name it the way a person names opencode in the picker.
type namedFake struct {
	*agent.Fake
	name string
}

func (n namedFake) Name() string { return n.name }

// TestTheFormOffersTheModelsTheAgentSaysItProvides: the picker's model
// list is the agent's own answer about itself (asked live, merged with
// the workspace's default model), not only what the workspace already
// runs — and it is filled off the loop, so the workspace did not block on the
// ask.
func TestTheFormOffersTheModelsTheAgentSaysItProvides(t *testing.T) {
	t.Setenv("GUMMI_CLAUDE_BIN", "claude-not-in-this-test")
	fake := agent.NewFake("on it")
	fake.Models = []string{"openai/z-model", "openai/a-model"}
	h := newSessionWorkspace(t, namedFake{Fake: fake, name: "opencode"})

	var form webapi.Form
	if st := h.call(http.MethodGet, "/api/form", nil, &form); st != http.StatusOK {
		t.Fatalf("form = %d", st)
	}
	i := slices.IndexFunc(form.Models.Agents, func(a webapi.SessionAgent) bool { return a.Name == "opencode" })
	if i < 0 {
		t.Fatal("the picker has no opencode row")
	}
	if got := form.Models.Agents[i].Models; !slices.Equal(got, []string{"fake-model", "openai/a-model", "openai/z-model"}) {
		t.Errorf("opencode's models = %v, want the agent's own catalog", got)
	}
	// an agent this host cannot start is not probed: its row holds only the
	// model a session on it would be pinned to, never a catalog
	if j := slices.IndexFunc(form.Models.Agents, func(a webapi.SessionAgent) bool { return a.Name == "claude" }); j < 0 || form.Models.Agents[j].Installed || !slices.Equal(form.Models.Agents[j].Models, []string{"sonnet"}) {
		t.Errorf("claude = %+v, want not installed and only its pinned model", form.Models.Agents)
	}
}

// waitTranscript waits for a session's conversation to hold want.
func waitTranscript(t *testing.T, h *sessionWorkspace, id, want string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if ff := h.eng.Freeform(domain.SessionID(id)); ff != nil {
			for _, m := range ff.Snapshot().Transcript {
				if strings.Contains(m.Content, want) {
					return
				}
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s's conversation never held %q", id, want)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// A session is started from its draft: the agent and model picked in the
// composer, and the first message verbatim as its first turn. The session
// says what it runs on, and the picker offers that pair back as recent.
func TestASessionStartsOnTheModelItsDraftPicked(t *testing.T) {
	h := newSessionWorkspace(t, namedFake{Fake: agent.NewFake("on it"), name: "opencode"})

	var form webapi.Form
	if st := h.call(http.MethodGet, "/api/form", nil, &form); st != http.StatusOK {
		t.Fatalf("form = %d", st)
	}
	names := make([]string, 0, len(form.Models.Agents))
	for _, a := range form.Models.Agents {
		names = append(names, a.Name)
	}
	if !slices.Equal(names, engine.SessionBackends) {
		t.Errorf("the picker offers %v, want every session backend %v", names, engine.SessionBackends)
	}
	if i := slices.IndexFunc(form.Models.Agents, func(a webapi.SessionAgent) bool { return a.Name == "opencode" }); i < 0 || !form.Models.Agents[i].Installed || !form.Models.Agents[i].NeedsModel {
		t.Errorf("opencode, which this workspace runs, is not offered as installed and needing a model: %+v", form.Models.Agents)
	}

	opening := "The retry test flakes on CI.\n\nFind out why, and keep the fix small."
	c := h.create(webapi.CreateSessionRequest{Kind: "freeform", Description: opening, Backend: "opencode", Model: "openai/gpt-5"})
	if c.Model == nil || c.Model.Backend != "opencode" || c.Model.Model != "openai/gpt-5" {
		t.Fatalf("the session runs on %+v, want opencode/openai/gpt-5", c.Model)
	}
	if c.Title != "The retry test flakes on CI." {
		t.Errorf("title = %q, want the opening's first line", c.Title)
	}
	waitTranscript(t, h, c.ID, "keep the fix small")

	if st := h.call(http.MethodGet, "/api/form", nil, &form); st != http.StatusOK {
		t.Fatalf("form = %d", st)
	}
	if !slices.Contains(form.Models.Recent, webapi.SessionModel{Backend: "opencode", Model: "openai/gpt-5"}) {
		t.Errorf("the pair a session runs on is not offered as recent: %+v", form.Models.Recent)
	}
}

// What a session may not be started on is refused before anything is
// minted: a retired workflow kind, a pair no agent could run,
// and an agent this host does not have.
func TestASessionDraftRefusesWhatCannotRun(t *testing.T) {
	h := newSessionWorkspace(t, namedFake{Fake: agent.NewFake("ok"), name: "opencode"})
	for _, req := range []webapi.CreateSessionRequest{
		{Kind: "feature", Title: "Configurable retries"},
		{Kind: "freeform", Description: "anything", Backend: "claude", Model: "gpt-5"},
		{Kind: "freeform", Description: "anything", Backend: "opencode"},
		{Kind: "freeform", Description: "anything", Model: "gpt-5"},
	} {
		var e webapi.Error
		if st := h.call(http.MethodPost, "/api/sessions", req, &e); st != http.StatusBadRequest {
			t.Errorf("%+v = %d %+v, want a refusal", req, st, e)
		}
	}
	rows, err := h.store.ListSessions(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Errorf("a refused draft minted %d sessions", len(rows))
	}
}

// A session's menu switches its model; the next turn runs on the new one,
// and a session in the workflow is offered no such switch.
func TestASessionSwitchesItsModelFromItsMenu(t *testing.T) {
	h := newSessionWorkspace(t, namedFake{Fake: agent.NewFake("done"), name: "opencode"})
	c := h.create(webapi.CreateSessionRequest{Kind: "freeform", Description: "tidy the help text", Backend: "opencode", Model: "openai/gpt-5"})
	waitTranscript(t, h, c.ID, "done")
	for deadline := time.Now().Add(10 * time.Second); h.eng.Freeform(domain.SessionID(c.ID)).Busy(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the opening turn never ended")
		}
	}

	// an idle session is waiting for its next turn, not on a decision: the
	// composer is a line to the agent, and its endings are in its menu
	if d := h.session(c.ID).Decision; d != nil {
		t.Errorf("an idle session pins a decision: %s %q", d.Kind, d.Question)
	}
	if !slices.ContainsFunc(h.session(c.ID).Actions, func(a webapi.Action) bool { return a.ID == "model" && a.Needs == webapi.ActionNeedsModel }) {
		t.Fatalf("a session's menu offers no model switch: %+v", h.session(c.ID).Actions)
	}
	if st, _ := h.actionRaw(c.ID, "model", webapi.ActionRequest{Backend: "claude", Model: "gpt-5"}); st != http.StatusBadRequest {
		t.Errorf("switching claude to a gpt model = %d, want a refusal", st)
	}
	h.action(c.ID, "model", webapi.ActionRequest{Backend: "opencode", Model: "openai/gpt-5-mini"})
	got := h.waitSession(c.ID, "the new model", func(c webapi.Session) bool { return c.Model != nil && c.Model.Model == "openai/gpt-5-mini" })
	if got.Model.Backend != "opencode" {
		t.Errorf("after the switch the session runs on %+v", got.Model)
	}
	row, err := h.store.GetSession(t.Context(), domain.SessionID(c.ID))
	if err != nil {
		t.Fatal(err)
	}
	if row.SessionModel != "openai/gpt-5-mini" {
		t.Errorf("the session holds model %q after the switch", row.SessionModel)
	}
}

// A person renames a session from its menu: the title is the field's
// default, and the branch takes the new title's words.
func TestASessionIsRenamedFromItsMenu(t *testing.T) {
	h := newSessionWorkspace(t, namedFake{Fake: agent.NewFake("done"), name: "opencode"})
	s := h.create(webapi.CreateSessionRequest{Kind: "freeform", Description: "Retry the sync", Backend: "opencode", Model: "openai/gpt-5"})
	waitTranscript(t, h, s.ID, "done")
	for deadline := time.Now().Add(10 * time.Second); h.eng.Freeform(domain.SessionID(s.ID)).Busy(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the opening turn never ended")
		}
	}
	i := slices.IndexFunc(h.session(s.ID).Actions, func(a webapi.Action) bool { return a.ID == "rename" })
	if i < 0 {
		t.Fatalf("a session offers no rename: %+v", h.session(s.ID).Actions)
	}
	if a := h.session(s.ID).Actions[i]; a.Needs != webapi.ActionNeedsText || a.Default != "Retry the sync" {
		t.Fatalf("rename asks for %q with %q", a.Needs, a.Default)
	}
	h.action(s.ID, "rename", webapi.ActionRequest{Message: "Retry sync on timeout"})
	for deadline := time.Now().Add(10 * time.Second); h.record(s.ID).Title != "Retry sync on timeout"; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the session is still %q", h.record(s.ID).Title)
		}
	}
}

// TestASessionEffortViaFormActionAndSlash exercises /effort across every web
// surface: GET /api/form (per-model effort catalog), POST /api/sessions with
// initial effort, POST /api/sessions/{id}/actions/effort, composer /effort
// completions, and sending /effort <level> in the thread composer.
func TestASessionEffortViaFormActionAndSlash(t *testing.T) {
	fake := agent.NewFake("done")
	fake.Models = []string{"openai/gpt-5", "openai/gpt-5-mini"}
	fake.ModelEfforts = map[string][]string{
		"openai/gpt-5":      {"low", "medium", "high"},
		"openai/gpt-5-mini": {"low", "medium"},
	}
	h := newSessionWorkspace(t, namedFake{Fake: fake, name: "opencode"})

	// GET /api/form advertises Effort and ModelEfforts on opencode.
	var form webapi.Form
	if st := h.call(http.MethodGet, "/api/form", nil, &form); st != http.StatusOK {
		t.Fatalf("GET /api/form = %d", st)
	}
	var ocAgent *webapi.SessionAgent
	for i := range form.Models.Agents {
		if form.Models.Agents[i].Name == "opencode" {
			ocAgent = &form.Models.Agents[i]
			break
		}
	}
	if ocAgent == nil || !ocAgent.Effort || !slices.Equal(ocAgent.ModelEfforts["openai/gpt-5"], []string{"low", "medium", "high"}) {
		t.Fatalf("form opencode agent = %+v, want Effort=true and gpt-5 efforts [low medium high]", ocAgent)
	}

	// Create session with initial effort "high".
	c := h.create(webapi.CreateSessionRequest{
		Kind: "freeform", Description: "Audit the parser",
		Backend: "opencode", Model: "openai/gpt-5", Effort: "high",
	})
	waitTranscript(t, h, c.ID, "done")
	for deadline := time.Now().Add(10 * time.Second); h.eng.Freeform(domain.SessionID(c.ID)).Busy(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the opening turn never ended")
		}
	}
	sess := h.session(c.ID)
	if sess.Model == nil || sess.Model.Effort != "high" {
		t.Fatalf("initial session model = %+v, want effort high", sess.Model)
	}
	if !slices.ContainsFunc(sess.Actions, func(a webapi.Action) bool { return a.ID == "effort" && a.Needs == webapi.ActionNeedsEffort }) {
		t.Fatalf("session actions missing effort: %+v", sess.Actions)
	}

	// Composer "/effort " completes the model's supported effort levels.
	var comp webapi.Composer
	if st := h.call(http.MethodPost, "/api/sessions/"+c.ID+"/composer", map[string]string{"text": "/effort "}, &comp); st != http.StatusOK {
		t.Fatalf("POST composer = %d", st)
	}
	var compTexts []string
	for _, it := range comp.Completions {
		compTexts = append(compTexts, it.Text)
	}
	if !slices.Equal(compTexts, []string{"/effort default", "/effort low", "/effort medium", "/effort high"}) {
		t.Fatalf("composer /effort completions = %v", compTexts)
	}

	// Action refuses unsupported level ("max" not in gpt-5's advertised list).
	if st, _ := h.actionRaw(c.ID, "effort", webapi.ActionRequest{Effort: "max"}); st != http.StatusBadRequest {
		t.Fatalf("unsupported effort action status = %d, want 400", st)
	}

	// Action switches effort to "low".
	h.action(c.ID, "effort", webapi.ActionRequest{Effort: "low"})
	got := h.waitSession(c.ID, "effort low", func(s webapi.Session) bool { return s.Model != nil && s.Model.Effort == "low" })
	if got.Model.Effort != "low" {
		t.Fatalf("session effort after action = %+v, want low", got.Model)
	}

	// Sending "/effort medium" through the composer updates effort to "medium".
	var sent webapi.SendResponse
	if st := h.call(http.MethodPost, "/api/sessions/"+c.ID+"/send", webapi.SendRequest{Text: "/effort medium"}, &sent); st != http.StatusOK {
		t.Fatalf("POST send /effort medium = %d", st)
	}
	got = h.waitSession(c.ID, "effort medium", func(s webapi.Session) bool { return s.Model != nil && s.Model.Effort == "medium" })
	if got.Model.Effort != "medium" {
		t.Fatalf("session effort after /effort medium = %+v", got.Model)
	}

	// Sending "/effort default" resets effort to "".
	if st := h.call(http.MethodPost, "/api/sessions/"+c.ID+"/send", webapi.SendRequest{Text: "/effort default"}, &sent); st != http.StatusOK {
		t.Fatalf("POST send /effort default = %d", st)
	}
	got = h.waitSession(c.ID, "effort default", func(s webapi.Session) bool { return s.Model != nil && s.Model.Effort == "" })
	if got.Model.Effort != "" {
		t.Fatalf("session effort after /effort default = %+v", got.Model)
	}
}
