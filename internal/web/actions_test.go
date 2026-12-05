package web

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/morphis/gummi/internal/agent"
	"github.com/morphis/gummi/internal/webapi"
)

func (h *sessionWorkspace) actionRaw(id, action string, req webapi.ActionRequest) (int, json.RawMessage) {
	h.t.Helper()
	var raw json.RawMessage
	st := h.call(http.MethodPost, "/api/sessions/"+id+"/actions/"+action, req, &raw)
	return st, raw
}

// The budget is the budget dialog's number; delete asks first and then
// removes the session.
func TestActionBudgetAndDelete(t *testing.T) {
	h := newSessionWorkspace(t, agent.NewFake("ok"))
	c := h.create(webapi.CreateSessionRequest{Kind: "freeform", Title: "Dark mode"})
	n := 750
	if c = h.action(c.ID, "envelope", webapi.ActionRequest{Number: &n}); c.Envelope != 750 {
		t.Errorf("envelope after setting it = %d", c.Envelope)
	}
	if st, raw := h.actionRaw(c.ID, "envelope", webapi.ActionRequest{}); st != webapi.StatusQuestion || errorOf(t, raw).Needs != webapi.ActionNeedsNumber {
		t.Errorf("a budget with no number = %d %s, want 202 needs number", st, raw)
	}

	st, raw := h.actionRaw(c.ID, "delete", webapi.ActionRequest{})
	e := errorOf(t, raw)
	if st != webapi.StatusQuestion || e.Error != "confirm" || e.Needs != webapi.ActionNeedsConfirm || e.Text == "" {
		t.Fatalf("delete unconfirmed = %d %s, want 202 confirm with the question", st, raw)
	}
	if h.session(c.ID).ID != c.ID {
		t.Fatal("an unconfirmed delete removed the session")
	}
	if e.Confirm == "" || !strings.HasPrefix(e.Text, "delete “"+c.Title+"”?\n") {
		t.Fatalf("the confirm %+v carries no token, or not the question whole", e)
	}
	// a bare yes is not a yes: the JSON boolean the page used to send is
	// refused outright, and a token for another question is asked again
	if st := h.call(http.MethodPost, "/api/sessions/"+c.ID+"/actions/delete", map[string]any{"confirm": true}, nil); st != http.StatusBadRequest {
		t.Fatalf("delete with a bare confirm: true = %d, want 400", st)
	}
	if st, raw := h.actionRaw(c.ID, "delete", webapi.ActionRequest{Confirm: "c0000000000000000000000000"}); st != webapi.StatusQuestion || errorOf(t, raw).Error != "confirm" {
		t.Fatalf("delete with a token for another question = %d %s, want 202 confirm", st, raw)
	}
	if h.session(c.ID).ID != c.ID {
		t.Fatal("a delete confirmed for another question removed the session")
	}
	var ok webapi.OK
	if st := h.call(http.MethodPost, "/api/sessions/"+c.ID+"/actions/delete", webapi.ActionRequest{Confirm: e.Confirm}, &ok); st != http.StatusOK || !ok.OK {
		t.Fatalf("delete = %d %+v", st, ok)
	}
	if st := h.call(http.MethodGet, "/api/sessions/"+c.ID, nil, nil); st != http.StatusNotFound {
		t.Errorf("the deleted session still answers %d", st)
	}
	// an action the session does not offer is refused, not guessed at
	c = h.create(webapi.CreateSessionRequest{Kind: "freeform", Title: "Later"})
	if st, _ := h.actionRaw(c.ID, "clean", webapi.ActionRequest{Confirm: e.Confirm}); st != http.StatusConflict {
		t.Errorf("clean on an unlanded session = %d, want 409", st)
	}
}
