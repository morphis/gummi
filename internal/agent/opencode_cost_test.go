package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestOpencodeMissingOrNullCostUsesTokenFallback(t *testing.T) {
	for _, raw := range []string{
		`{"type":"step_finish","part":{"type":"step-finish","reason":"stop","tokens":{"input":100,"output":20}}}`,
		`{"type":"step_finish","part":{"type":"step-finish","reason":"stop","cost":null,"tokens":{"input":100,"output":20}}}`,
	} {
		s := newOCSession()
		var msg strings.Builder
		evs := s.mapEvent([]byte(raw), &msg)
		if len(evs) != 2 || evs[0].Kind != EventUsage {
			t.Fatalf("events = %+v, want usage and context", evs)
		}
		u := evs[0].Usage
		if u.Metered || u.Credits != 0 {
			t.Errorf("usage = %+v, want an unmetered zero-cost sample for token fallback", u)
		}
		if u.InputTokens != 100 || u.OutputTokens != 20 {
			t.Errorf("usage tokens = %+v, want input 100 and output 20", u)
		}
	}
}

func TestOpencodeV2MissingCostUsesTokenFallback(t *testing.T) {
	var ev ocV2Event
	if err := json.Unmarshal([]byte(`{"type":"session.step.ended","data":{"sessionID":"ses_1","tokens":{"input":100,"output":20}}}`), &ev); err != nil {
		t.Fatal(err)
	}
	s := newOCSession()
	u, ok := s.stepUsage(ev.stepPart())
	if !ok || u.Metered || u.Credits != 0 {
		t.Fatalf("usage = %+v, ok %v; want an unmetered sample", u, ok)
	}
}

func TestOpencodeEmptyCatalogPriceUsesTokenFallback(t *testing.T) {
	s := newOCSession()
	s.priceKnownSet = true
	s.priceKnown = false // the catalog's cost array is empty, as for skoll
	var p ocPart
	if err := json.Unmarshal([]byte(`{"type":"step-finish","cost":0,"tokens":{"input":100,"output":20}}`), &p); err != nil {
		t.Fatal(err)
	}
	u, ok := s.stepUsage(p)
	if !ok || u.Metered || u.Credits != 0 {
		t.Fatalf("usage = %+v, ok %v; want an unmetered sample for an unpriced model", u, ok)
	}
}

func TestOpencodeCatalogPriceKeepsExplicitZeroMetered(t *testing.T) {
	s := newOCSession()
	s.priceKnownSet = true
	s.priceKnown = true // the catalog has price entries, even if their value is zero
	var p ocPart
	if err := json.Unmarshal([]byte(`{"type":"step-finish","cost":0,"tokens":{"input":100,"output":20}}`), &p); err != nil {
		t.Fatal(err)
	}
	u, ok := s.stepUsage(p)
	if !ok || !u.Metered || u.Credits != 0 {
		t.Fatalf("usage = %+v, ok %v; want an authoritative zero", u, ok)
	}
}

func TestFetchContextLimitReadsCatalogPriceMetadata(t *testing.T) {
	for _, tc := range []struct {
		name string
		cost string
		want bool
	}{
		{name: "empty cost array is unpriced", cost: `[]`, want: false},
		{name: "priced entries are known", cost: `[{"input":1}]`, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/model" {
					http.NotFound(w, r)
					return
				}
				_, _ = w.Write([]byte(`{"data":[{"id":"m","providerID":"p","cost":` + tc.cost + `,"limit":{"context":123}}]}`))
			}))
			defer srv.Close()
			s := &opencodeSession{
				model: "p/m", srv: opencodeServer{base: srv.URL, v2: true},
				sctx: context.Background(), metadataDone: make(chan struct{}),
			}
			s.fetchContextLimit()
			<-s.metadataDone
			if !s.priceKnownSet || s.priceKnown != tc.want {
				t.Fatalf("priceKnownSet=%v priceKnown=%v, want set and %v", s.priceKnownSet, s.priceKnown, tc.want)
			}
			if s.ctxLimit != 123 {
				t.Fatalf("context limit = %d, want 123", s.ctxLimit)
			}
		})
	}
}
