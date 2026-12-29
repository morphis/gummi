package ui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/fleetrun"
	"github.com/morphis/gummi/internal/state"
	"github.com/morphis/gummi/internal/ui/theme"
	"github.com/morphis/gummi/internal/webapi"
	"github.com/morphis/gummi/internal/webclient"
)

func newTestRemoteShell(t *testing.T, handler http.HandlerFunc) *Shell {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	addr := strings.TrimPrefix(srv.URL, "http://")
	client, err := webclient.New(webclient.Config{Addr: addr})
	if err != nil {
		t.Fatal(err)
	}
	m := NewShell(theme.GummiDark(), "v0-test")
	m.AttachRemote(client, state.Workspace{Root: t.TempDir()}, srv.URL)
	t.Cleanup(m.CloseRemote)
	return m
}

func TestRemoteSwarmOverlayAndLiveRefresh(t *testing.T) {
	var called string
	m := newTestRemoteShell(t, func(w http.ResponseWriter, r *http.Request) {
		called = r.Method + " " + r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/sessions/FF-1/swarm":
			_ = json.NewEncoder(w).Encode(webapi.Swarm{
				ID:   "sw-1",
				Name: "alpha",
				Posts: []webapi.SwarmPost{
					{N: 1, From: "coordinator", Text: "first post"},
				},
			})
		case "/api/sessions/FF-2/swarm":
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(webapi.Error{Error: "no swarm"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	m.rows = []sessionRow{
		{F: domain.Session{ID: "FF-1", Num: 1, Kind: domain.KindFreeform, Stage: domain.StageOpen, Title: "alpha"}},
		{F: domain.Session{ID: "FF-2", Num: 2, Kind: domain.KindFreeform, Stage: domain.StageOpen, Title: "solo"}},
	}

	// Open swarm on FF-1 (remote).
	cmd := m.openSwarmOverlay()
	if cmd == nil {
		t.Fatal("openSwarmOverlay returned nil cmd in remote mode")
	}
	msg := cmd()
	if called != "GET /api/sessions/FF-1/swarm" {
		t.Fatalf("unexpected request %q", called)
	}
	m.updateRemote(msg)
	sd, ok := m.Overlay.Top().(*swarmOverlayDialog)
	if !ok {
		t.Fatalf("expected *swarmOverlayDialog on top, got %T", m.Overlay.Top())
	}
	if sd.sessionID != "FF-1" || len(sd.swarm.Posts) != 1 {
		t.Fatalf("unexpected swarm dialog state: id=%q posts=%d", sd.sessionID, len(sd.swarm.Posts))
	}

	// Live refresh updates open overlay in place.
	m.updateRemote(remoteSwarmMsg{
		id:    "FF-1",
		found: true,
		swarm: webapi.Swarm{
			ID:   "sw-1",
			Name: "alpha",
			Posts: []webapi.SwarmPost{
				{N: 1, From: "coordinator", Text: "first post"},
				{N: 2, From: "worker", Text: "second post"},
			},
		},
	})
	if len(sd.swarm.Posts) != 2 {
		t.Fatalf("live refresh did not update posts: got %d", len(sd.swarm.Posts))
	}

	// ChangeWorkspace triggers a refresh command for the open swarm overlay.
	evCmd := m.handleRemoteEvent(remoteEventMsg{
		ev: webclient.StreamEvent{Change: &webapi.Change{Kind: webapi.ChangeWorkspace}},
	})
	if evCmd == nil {
		t.Fatal("expected refresh cmd on ChangeWorkspace with open swarm overlay")
	}

	// Closing overlay and pressing g w on a session with no swarm shows a notice.
	m.Overlay.Pop()
	m.sel = 1
	cmd = m.openSwarmOverlay()
	if cmd == nil {
		t.Fatal("expected remote swarm cmd for FF-2")
	}
	m.updateRemote(cmd())
	if !strings.Contains(m.notice.text, "no active swarm or teamwork") {
		t.Fatalf("expected no-swarm notice, got %q", m.notice.text)
	}
}

func TestSwarmOverlayExpandedScrollTabHitsAndClamp(t *testing.T) {
	m := NewShell(theme.GummiDark(), "v0-test")
	s := m.styles

	var lines []string
	for i := 1; i <= 25; i++ {
		lines = append(lines, fmt.Sprintf("detail line %02d", i))
	}
	sw := webapi.Swarm{
		ID:   "sw-scroll",
		Name: "very-long-swarm-name-for-narrow-header",
		Posts: []webapi.SwarmPost{
			{N: 1, From: "lead", Text: strings.Join(lines, "\n")},
			{N: 2, From: "worker", Text: "after expanded post"},
		},
	}
	d := newSwarmOverlayDialog(m, sw)

	// Narrow width hides inactive tabs and clears tabHits.
	_ = d.View(s, 36, 12)
	if len(d.tabHits) != 0 {
		t.Fatalf("expected empty tabHits when tabs collapse, got %d", len(d.tabHits))
	}

	// Tiny terminal clamps boxW/boxH to w/h.
	tiny := ansi.Strip(d.View(s, 30, 10))
	tinyLines := strings.Split(tiny, "\n")
	if len(tinyLines) > 10 {
		t.Fatalf("tiny view height %d exceeds h=10", len(tinyLines))
	}
	for i, ln := range tinyLines {
		if w := ansi.StringWidth(ln); w > 30 {
			t.Fatalf("tiny view line %d width %d exceeds w=30: %q", i, w, ln)
		}
	}

	// Expanding post 1 lets j scroll down to reveal the final line.
	d.View(s, 80, 14)
	d.HandleKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	if d.expandedPost != 1 {
		t.Fatalf("expected expandedPost=1, got %d", d.expandedPost)
	}
	foundLast := false
	for range 30 {
		v := ansi.Strip(d.View(s, 80, 14))
		if strings.Contains(v, "detail line 25") {
			foundLast = true
			break
		}
		d.HandleKey(tea.KeyPressMsg{Code: 'j', Text: "j"})
	}
	if !foundLast {
		t.Fatal("scrolling an expanded post never reached its last line")
	}

	// One more j moves cursor to post 2 and keeps it visible on screen.
	d.HandleKey(tea.KeyPressMsg{Code: 'j', Text: "j"})
	if d.cursor != 1 {
		t.Fatalf("expected cursor=1 after bottom of post 1, got %d", d.cursor)
	}
	v2 := ansi.Strip(d.View(s, 80, 14))
	if !strings.Contains(v2, "after expanded post") {
		t.Fatalf("cursor post 2 is off-screen:\n%s", v2)
	}
}

func TestRemoteEnvelopeSpendNoDoubleCount(t *testing.T) {
	m := newTestRemoteShell(t, func(w http.ResponseWriter, r *http.Request) {})
	parent := sessionRow{
		F: domain.Session{
			ID:     "FF-10",
			Kind:   domain.KindFreeform,
			Budget: domain.Budget{Envelope: 1000},
			Spend:  domain.Spend{Credits: 500, BookedCreditEquivalent: true}, // already includes child's 200
		},
	}
	child := sessionRow{
		F: domain.Session{
			ID:    "FF-11",
			Kind:  domain.KindFreeform,
			Spend: domain.Spend{Credits: 200, BookedCreditEquivalent: true},
		},
		DispatchedBy: "FF-10",
	}
	m.rows = []sessionRow{parent, child}

	sp, live := m.envelopeSpend(parent.F)
	if sp.CreditEquivalent() != 500 || live != 0 {
		t.Fatalf("remote envelopeSpend double-counted child: sp=%v live=%v, want 500/0", sp.CreditEquivalent(), live)
	}
}

func TestEnvelopeDialogWithSpendAndOmitZeroTokens(t *testing.T) {
	f := domain.Session{
		ID:     "FF-20",
		Title:  "Budget Test",
		Budget: domain.Budget{Envelope: 1000},
		Spend:  domain.Spend{Credits: 100, BookedCreditEquivalent: true},
	}
	d := newEnvelopeDialog(f, func(int) tea.Cmd { return nil }).
		withSpend(domain.Spend{Credits: 300, BookedCreditEquivalent: true}, 450)
	v := ansi.Strip(d.View(theme.New(theme.GummiDark()), 80, 24))
	if !strings.Contains(v, "$4.50") {
		t.Fatalf("expected live spend $4.50 in envelope dialog:\n%s", v)
	}
	if strings.Contains(v, "0 in · 0 out") {
		t.Fatalf("expected zero token counts to be omitted:\n%s", v)
	}
}

func TestRemoteFormMsgUpdatesDraftEnvelopeAndEffortPicker(t *testing.T) {
	m := newTestRemoteShell(t, func(w http.ResponseWriter, r *http.Request) {})
	m.OpenNewSession()
	// OpenNewSession ran before remoteFormMsg; draftEnvelope starts at DefaultEnvelopeCredits.
	if m.draftEnvelope != DefaultEnvelopeCredits {
		t.Fatalf("initial draftEnvelope = %d, want %d", m.draftEnvelope, DefaultEnvelopeCredits)
	}

	sm := webapi.SessionModels{
		Default: webapi.SessionModel{Backend: "claude", Model: "sonnet"},
		Agents: []webapi.SessionAgent{
			{Name: "claude", Installed: true, Models: []string{"sonnet"}, Effort: true, ModelEfforts: map[string][]string{"sonnet": {"low", "high"}}},
		},
	}
	ep := newEffortPickerDialog(webapi.SessionModels{}, "claude", "sonnet", "", true, nil)
	m.Overlay.Push(ep)

	m.updateRemote(remoteFormMsg{form: webapi.Form{Envelope: 2500, Models: sm}})
	if m.draftEnvelope != 2500 {
		t.Fatalf("draftEnvelope after remoteFormMsg = %d, want 2500", m.draftEnvelope)
	}
	if len(ep.models.Agents) != 1 || ep.models.Agents[0].Name != "claude" {
		t.Fatalf("effortPickerDialog was not refreshed on remoteFormMsg: %+v", ep.models)
	}

	// Subsequent remoteFormMsg must not clobber an explicit draft budget.
	m.draftEnvelope = 900
	m.updateRemote(remoteFormMsg{form: webapi.Form{Envelope: 3500, Models: sm}})
	if m.draftEnvelope != 900 {
		t.Fatalf("explicit draftEnvelope was overwritten: got %d, want 900", m.draftEnvelope)
	}
}

func TestRemoteAnswerAskNeverSendsEmpty(t *testing.T) {
	sent := false
	m := newTestRemoteShell(t, func(w http.ResponseWriter, r *http.Request) {
		sent = true
		w.WriteHeader(http.StatusOK)
	})
	cmd := m.remoteAnswerAsk("FF-99", "0", "")
	if cmd == nil {
		t.Fatal("expected notice cmd")
	}
	msg := cmd()
	n, ok := msg.(noticeMsg)
	if !ok || !n.isErr || !n.reload {
		t.Fatalf("expected error+reload noticeMsg, got %#v", msg)
	}
	if sent {
		t.Fatal("remoteAnswerAsk sent an empty HTTP request when decision was nil")
	}
}

func TestRemoteRowHelpersAndSettleCmd(t *testing.T) {
	var settled string
	m := newTestRemoteShell(t, func(w http.ResponseWriter, r *http.Request) {
		settled = r.Method + " " + r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(webapi.Session{Row: webapi.Row{ID: "FF-5"}})
	})
	m.remote.rows["FF-5"] = webapi.Row{
		ID:       "FF-5",
		Status:   webapi.StatusWatching,
		Team:     "@worker working",
		TeamKind: "swarm",
	}
	if !m.remoteRowWatching("FF-5") {
		t.Fatal("expected remoteRowWatching(FF-5) = true")
	}
	sum, kind, ok := m.remoteRowTeam("FF-5")
	if !ok || sum != "@worker working" || kind != "swarm" {
		t.Fatalf("remoteRowTeam = (%q, %q, %v)", sum, kind, ok)
	}
	ta := m.teamActivity(sessionRow{F: domain.Session{ID: "FF-5", Kind: domain.KindFreeform, Stage: domain.StageOpen}})
	if !ta.HasTeam || ta.Kind != "swarm" || ta.Summary != "@worker working" {
		t.Fatalf("teamActivity(remote) = %+v", ta)
	}
	cmd := m.remoteSettleCmd("FF-5")
	_ = cmd()
	if settled != "POST /api/sessions/FF-5/actions/settle" {
		t.Fatalf("remoteSettleCmd hit %q", settled)
	}
}

func TestSpendOverlayErrorAndTabHits(t *testing.T) {
	m := NewShell(theme.GummiDark(), "v0-test")
	rep := &fleetrun.Report{Credits: 1234}
	d := newSpendOverlayDialog(m, 2, rep)
	v := ansi.Strip(d.View(m.styles, 100, 24))
	if len(d.tabHits) != len(spendWindowLabels) {
		t.Fatalf("expected %d tabHits, got %d", len(spendWindowLabels), len(d.tabHits))
	}
	// Verify hit widths match rendered tab widths (active tab may have padding).
	for i, th := range d.tabHits {
		lbl := "[" + spendWindowLabels[i] + "]"
		var wantW int
		if i == d.preset {
			wantW = ansi.StringWidth(m.styles.TagRec.Render(lbl))
		} else {
			wantW = ansi.StringWidth(m.styles.Faint.Render(lbl))
		}
		if th.x2-th.x1 != wantW {
			t.Fatalf("tab %d width = %d, want %d", i, th.x2-th.x1, wantW)
		}
	}
	if !strings.Contains(v, "$12.34") {
		t.Fatalf("expected report total $12.34:\n%s", v)
	}

	d.setError(errors.New("boom"))
	if d.loading || d.report != nil {
		t.Fatalf("setError should clear loading and report: loading=%v report=%v", d.loading, d.report)
	}
	vErr := ansi.Strip(d.View(m.styles, 100, 24))
	if !strings.Contains(vErr, "boom") || strings.Contains(vErr, "$12.34") {
		t.Fatalf("expected error text without stale report:\n%s", vErr)
	}

	d.setReport(rep)
	if d.err != nil || d.loading {
		t.Fatalf("setReport should clear err and loading: err=%v loading=%v", d.err, d.loading)
	}
}

func TestPaletteIncludesSwarmOverlay(t *testing.T) {
	m := NewShell(theme.GummiDark(), "v0-test")
	m.openPalette("")
	pd, ok := m.Overlay.Top().(*paletteDialog)
	if !ok {
		t.Fatalf("expected *paletteDialog, got %T", m.Overlay.Top())
	}
	found := false
	for _, it := range pd.items {
		if it.key == "g w" && strings.Contains(strings.ToLower(it.label), "swarm") {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("openPalette missing Swarm / teamwork overlay (g w) item")
	}
}

func TestWebclientSwarm(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/sessions/FF-7/swarm" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(webapi.Swarm{
			ID:   "sw-7",
			Name: "seven",
			Posts: []webapi.SwarmPost{
				{N: 1, From: "coord", Text: "hi", At: time.Unix(0, 0).UTC()},
			},
		})
	}))
	defer srv.Close()
	c, err := webclient.New(webclient.Config{Addr: strings.TrimPrefix(srv.URL, "http://")})
	if err != nil {
		t.Fatal(err)
	}
	sw, err := c.Swarm(context.Background(), "FF-7")
	if err != nil {
		t.Fatalf("Swarm() error: %v", err)
	}
	if sw.ID != "sw-7" || sw.Name != "seven" || len(sw.Posts) != 1 {
		t.Fatalf("unexpected Swarm(): %+v", sw)
	}
}
