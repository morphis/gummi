package agent

import (
	"context"
	"math"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const sampleOpenRouterCatalog = `{
  "data": [
    {
      "id": "google/gemini-4-neon",
      "pricing": {
        "prompt": "0.000003",
        "completion": "0.000015",
        "input_cache_read": "0.00000015"
      }
    },
    {
      "id": "google/gemini-4-neon:batch",
      "pricing": {
        "prompt": "0.0000015",
        "completion": "0.0000075",
        "input_cache_read": "0.000000075"
      }
    },
    {
      "id": "google/gemini-4-carbon",
      "pricing": {
        "prompt": "0.000004",
        "completion": "0.00002",
        "input_cache_read": "0.0000002"
      }
    },
    {
      "id": "google/gemini-helium",
      "pricing": {
        "prompt": "0.0000015",
        "completion": "0.0000075",
        "input_cache_read": "0.000000075"
      }
    },
    {
      "id": "google/gemini-4-hydrogen",
      "pricing": {
        "prompt": "0.0000015",
        "completion": "0.0000075",
        "input_cache_read": "0.000000075"
      }
    },
    {
      "id": "anthropic/claude-opus-5.5",
      "pricing": {
        "prompt": "0.000004",
        "completion": "0.00002",
        "input_cache_read": "0.0000002",
        "input_cache_write": "0.000005"
      }
    },
    {
      "id": "anthropic/claude-sonnet-5.5",
      "pricing": {
        "prompt": "0.000002",
        "completion": "0.00001",
        "input_cache_read": "0.0000001",
        "input_cache_write": "0.0000025"
      }
    },
    {
      "id": "vendor/free-model",
      "pricing": {
        "prompt": "0",
        "completion": "0"
      }
    },
    {
      "id": "openai/gpt-5.4",
      "pricing": {
        "prompt": "0.0000025",
        "completion": "0.000015"
      }
    }
  ]
}`

func TestFetchOpenRouterPricing(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(sampleOpenRouterCatalog))
	}))
	t.Cleanup(srv.Close)

	models, err := fetchOpenRouterPricing(context.Background(), srv.Client(), srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := models["vendor/free-model"]; ok {
		t.Errorf("zero-priced model should not be stored as valid pricing")
	}
	neon, ok := models["google/gemini-4-neon"]
	if !ok {
		t.Fatal("missing google/gemini-4-neon")
	}
	if neon.Prompt != 3e-6 || neon.Completion != 15e-6 || neon.InputCacheRead != 1.5e-7 {
		t.Errorf("neon pricing = %+v", neon)
	}
	opus, ok := models["anthropic/claude-opus-5.5"]
	if !ok {
		t.Fatal("missing anthropic/claude-opus-5.5")
	}
	if opus.InputCacheWrite != 5e-6 {
		t.Errorf("opus cache write = %v, want 5e-6", opus.InputCacheWrite)
	}
}

func TestLookupOpenRouterModel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(sampleOpenRouterCatalog))
	}))
	t.Cleanup(srv.Close)

	models, err := fetchOpenRouterPricing(context.Background(), srv.Client(), srv.URL)
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		model      string
		wantPrompt float64
		wantFound  bool
	}{
		{"gemini-4-neon-low", 3e-6, true},
		{"gemini-4-neon-medium", 3e-6, true},
		{"gemini-4-neon-high", 3e-6, true},
		{"gemini-4-neon-xhigh", 3e-6, true},
		{"gemini-4-carbon-high", 4e-6, true},
		{"gemini-helium-medium", 1.5e-6, true},
		{"gemini-4-hydrogen-low", 1.5e-6, true},
		{"gemini-pro-orchestrator-neon", 3e-6, true},
		{"gemini-pro-orchestrator", 4e-6, true},
		{"claude-opus-5-5-high", 4e-6, true},
		{"claude-sonnet-5-5-low", 2e-6, true},
		{"google/gemini-4-neon", 3e-6, true},
		{"gpt-5.4-high", 2.5e-6, true}, // suffix fallback skips :batch
		{"unknown-model-high", 0, false},
	}
	for _, tc := range cases {
		p, ok := lookupOpenRouterModel(models, tc.model)
		if ok != tc.wantFound {
			t.Errorf("lookup(%q) ok = %v, want %v", tc.model, ok, tc.wantFound)
			continue
		}
		if ok && math.Abs(p.Prompt-tc.wantPrompt) > 1e-12 {
			t.Errorf("lookup(%q) prompt = %v, want %v", tc.model, p.Prompt, tc.wantPrompt)
		}
	}
}

func TestTokenPricingCostUSD(t *testing.T) {
	// Gemini: no separate InputCacheWrite → cache writes use Prompt rate.
	neon := tokenPricing{Prompt: 3e-6, Completion: 15e-6, InputCacheRead: 1.5e-7}
	got := neon.costUSD(100, 5, 300, 20)
	// (100+5)*3e-6 + 300*1.5e-7 + 20*15e-6 = 0.000315 + 0.000045 + 0.0003 = 0.00066
	want := 0.00066
	if math.Abs(got-want) > 1e-12 {
		t.Errorf("neon costUSD = %.10f, want %.10f", got, want)
	}

	// Claude: explicit InputCacheWrite rate.
	opus := tokenPricing{Prompt: 4e-6, Completion: 20e-6, InputCacheRead: 2e-7, InputCacheWrite: 5e-6}
	got = opus.costUSD(10_000, 20_000, 100_000, 5_000)
	// 0.04 + 0.10 + 0.02 + 0.10 = 0.26
	want = 0.26
	if math.Abs(got-want) > 1e-12 {
		t.Errorf("opus costUSD = %.10f, want %.10f", got, want)
	}
}

func TestOpenRouterPricingCacheTTLAndBackoff(t *testing.T) {
	var calls atomic.Int32
	var shouldFail atomic.Bool
	now := time.Date(2026, 12, 27, 15, 0, 0, 0, time.UTC)
	var nowMu sync.Mutex

	cache := &openRouterPricingCache{
		ttl:     time.Hour,
		backoff: 5 * time.Minute,
		now: func() time.Time {
			nowMu.Lock()
			defer nowMu.Unlock()
			return now
		},
		fetch: func(ctx context.Context) (map[string]tokenPricing, error) {
			calls.Add(1)
			if shouldFail.Load() {
				return nil, context.DeadlineExceeded
			}
			return map[string]tokenPricing{
				"google/gemini-4-neon": {Prompt: 3e-6, Completion: 15e-6},
			}, nil
		},
	}

	// Concurrent cold lookups coalesce into a single fetch.
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p, ok := cache.Lookup(context.Background(), "gemini-4-neon-high")
			if !ok || p.Prompt != 3e-6 {
				t.Errorf("Lookup = (%+v, %v)", p, ok)
			}
		}()
	}
	wg.Wait()
	if got := calls.Load(); got != 1 {
		t.Fatalf("cold lookups made %d fetches, want 1", got)
	}

	// Within TTL, no new fetch.
	nowMu.Lock()
	now = now.Add(30 * time.Minute)
	nowMu.Unlock()
	if _, ok := cache.Lookup(context.Background(), "gemini-4-neon-low"); !ok {
		t.Fatal("cached lookup failed within TTL")
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("within TTL made %d fetches, want 1", got)
	}

	// Past TTL with fetch error: retains previous catalog and backs off retries.
	shouldFail.Store(true)
	nowMu.Lock()
	now = now.Add(time.Hour)
	nowMu.Unlock()
	if _, ok := cache.Lookup(context.Background(), "gemini-4-neon-low"); !ok {
		t.Fatal("stale catalog should remain usable on refresh error")
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("after TTL made %d fetches, want 2", got)
	}
	if _, ok := cache.Lookup(context.Background(), "gemini-4-neon-low"); !ok {
		t.Fatal("lookup during backoff failed")
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("during backoff made %d fetches, want 2", got)
	}
}

func TestAntigravityTurnOpenRouterPricing(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(sampleOpenRouterCatalog))
	}))
	t.Cleanup(srv.Close)

	ag, _ := newFakeAgy(t)
	ag.pricing = &openRouterPricingCache{
		ttl:     time.Hour,
		backoff: time.Minute,
		now:     time.Now,
		fetch: func(ctx context.Context) (map[string]tokenPricing, error) {
			return fetchOpenRouterPricing(ctx, srv.Client(), srv.URL)
		},
	}

	s, err := ag.NewSession(context.Background(), SessionOpts{
		WorkDir: t.TempDir(), Model: "gemini-4-neon-low",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Send(context.Background(), "hi"); err != nil {
		t.Fatal(err)
	}
	evs := collectTurn(t, s)
	var usage *Usage
	for i := range evs {
		if evs[i].Kind == EventUsage {
			usage = &evs[i].Usage
		}
	}
	if usage == nil {
		t.Fatalf("no EventUsage in %+v", evs)
	}
	// fakeAgyScript emits: inputTokens=100, cachedWriteTokens=5, cachedReadTokens=300, outputTokens=20.
	// google/gemini-4-neon: $0.00066 USD = 0.066 credits.
	wantCredits := 0.066
	if math.Abs(usage.Credits-wantCredits) > 1e-9 {
		t.Errorf("usage.Credits = %.9f, want %.9f", usage.Credits, wantCredits)
	}
	if !usage.Estimate || usage.Metered {
		t.Errorf("usage flags = Estimate:%v Metered:%v, want Estimate:true Metered:false", usage.Estimate, usage.Metered)
	}
}

func TestAntigravityTurnOpenRouterPricingFallbackOnError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)

	ag, _ := newFakeAgy(t)
	ag.pricing = &openRouterPricingCache{
		ttl:     time.Hour,
		backoff: time.Minute,
		now:     time.Now,
		fetch: func(ctx context.Context) (map[string]tokenPricing, error) {
			return fetchOpenRouterPricing(ctx, srv.Client(), srv.URL)
		},
	}

	s, err := ag.NewSession(context.Background(), SessionOpts{
		WorkDir: t.TempDir(), Model: "gemini-4-neon-low",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Send(context.Background(), "hi"); err != nil {
		t.Fatal(err)
	}
	evs := collectTurn(t, s)
	var usage *Usage
	for i := range evs {
		if evs[i].Kind == EventUsage {
			usage = &evs[i].Usage
		}
	}
	if usage == nil {
		t.Fatalf("no EventUsage in %+v", evs)
	}
	if usage.Credits != 0 || usage.Estimate {
		t.Errorf("fallback usage = %+v, want Credits=0 Estimate=false", *usage)
	}
}
