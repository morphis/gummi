package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	openRouterModelsURL     = "https://openrouter.ai/api/v1/models"
	openRouterPricingTTL    = 6 * time.Hour
	openRouterRetryBackoff  = 5 * time.Minute
	openRouterFetchTimeout  = 10 * time.Second
	openRouterLookupTimeout = 2 * time.Second
	openRouterMaxBodyBytes  = 8 << 20

	// creditsPerUSD converts US dollars to gummi credits (1 credit = $0.01).
	creditsPerUSD = 100.0
)

// tokenPricing holds per-token USD prices for one model from OpenRouter.
type tokenPricing struct {
	Prompt          float64 // USD per uncached input token
	Completion      float64 // USD per output token (includes reasoning/thinking)
	InputCacheRead  float64 // USD per prompt-cache read token
	InputCacheWrite float64 // USD per prompt-cache write token (0 falls back to Prompt)
}

func (p tokenPricing) valid() bool {
	return p.Prompt > 0 || p.Completion > 0
}

// costUSD returns the estimated USD spend for one turn's token counts.
func (p tokenPricing) costUSD(input, cacheWrite, cacheRead, output int64) float64 {
	writeRate := p.InputCacheWrite
	if writeRate <= 0 {
		writeRate = p.Prompt
	}
	var usd float64
	if input > 0 {
		usd += float64(input) * p.Prompt
	}
	if cacheWrite > 0 {
		usd += float64(cacheWrite) * writeRate
	}
	if cacheRead > 0 {
		usd += float64(cacheRead) * p.InputCacheRead
	}
	if output > 0 {
		usd += float64(output) * p.Completion
	}
	return usd
}

// openRouterPricingCache caches the public OpenRouter model catalog in memory
// so Antigravity turns can estimate per-model token spend without hitting the
// network on every turn.
type openRouterPricingCache struct {
	mu           sync.Mutex
	models       map[string]tokenPricing
	fetchedAt    time.Time
	lastFailedAt time.Time
	inflight     chan struct{}

	ttl     time.Duration
	backoff time.Duration
	now     func() time.Time
	fetch   func(ctx context.Context) (map[string]tokenPricing, error)
}

func newOpenRouterPricingCache() *openRouterPricingCache {
	client := &http.Client{Timeout: openRouterFetchTimeout}
	return &openRouterPricingCache{
		ttl:     openRouterPricingTTL,
		backoff: openRouterRetryBackoff,
		now:     time.Now,
		fetch: func(ctx context.Context) (map[string]tokenPricing, error) {
			return fetchOpenRouterPricing(ctx, client, openRouterModelsURL)
		},
	}
}

// Warm starts a background fetch when the cache is empty or stale and not in
// failure backoff. It never blocks the caller.
func (c *openRouterPricingCache) Warm() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.fetch == nil || c.inflight != nil || c.isFreshLocked() || c.inBackoffLocked() {
		return
	}
	c.startFetchLocked()
}

// Lookup returns the cached per-token pricing for model, waiting up to ctx for
// an in-flight or newly started fetch when the cache is cold or stale.
func (c *openRouterPricingCache) Lookup(ctx context.Context, model string) (tokenPricing, bool) {
	if c == nil || strings.TrimSpace(model) == "" {
		return tokenPricing{}, false
	}
	c.mu.Lock()
	if c.isFreshLocked() {
		p, ok := lookupOpenRouterModel(c.models, model)
		c.mu.Unlock()
		return p, ok
	}
	if c.inflight == nil && c.fetch != nil && !c.inBackoffLocked() {
		c.startFetchLocked()
	}
	wait := c.inflight
	c.mu.Unlock()

	if wait != nil {
		select {
		case <-wait:
		case <-ctx.Done():
		}
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	return lookupOpenRouterModel(c.models, model)
}

func (c *openRouterPricingCache) isFreshLocked() bool {
	return len(c.models) > 0 && !c.fetchedAt.IsZero() && c.now().Sub(c.fetchedAt) < c.ttl
}

func (c *openRouterPricingCache) inBackoffLocked() bool {
	return !c.lastFailedAt.IsZero() && c.now().Sub(c.lastFailedAt) < c.backoff
}

func (c *openRouterPricingCache) startFetchLocked() {
	ch := make(chan struct{})
	c.inflight = ch
	fetch := c.fetch
	go func() {
		defer close(ch)
		fctx, cancel := context.WithTimeout(context.Background(), openRouterFetchTimeout)
		defer cancel()
		models, err := fetch(fctx)
		c.mu.Lock()
		defer c.mu.Unlock()
		c.inflight = nil
		if err == nil && len(models) > 0 {
			c.models = models
			c.fetchedAt = c.now()
			c.lastFailedAt = time.Time{}
			return
		}
		c.lastFailedAt = c.now()
	}()
}

type openRouterModelsResponse struct {
	Data []struct {
		ID      string `json:"id"`
		Pricing struct {
			Prompt          string `json:"prompt"`
			Completion      string `json:"completion"`
			InputCacheRead  string `json:"input_cache_read"`
			InputCacheWrite string `json:"input_cache_write"`
		} `json:"pricing"`
	} `json:"data"`
}

func fetchOpenRouterPricing(ctx context.Context, client *http.Client, url string) (map[string]tokenPricing, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("openrouter pricing request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("openrouter pricing fetch: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("openrouter pricing status %d", resp.StatusCode)
	}
	var payload openRouterModelsResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, openRouterMaxBodyBytes)).Decode(&payload); err != nil {
		return nil, fmt.Errorf("openrouter pricing decode: %w", err)
	}
	out := make(map[string]tokenPricing, len(payload.Data))
	for _, m := range payload.Data {
		id := strings.ToLower(strings.TrimSpace(m.ID))
		if id == "" {
			continue
		}
		p := tokenPricing{
			Prompt:          parseOpenRouterPrice(m.Pricing.Prompt),
			Completion:      parseOpenRouterPrice(m.Pricing.Completion),
			InputCacheRead:  parseOpenRouterPrice(m.Pricing.InputCacheRead),
			InputCacheWrite: parseOpenRouterPrice(m.Pricing.InputCacheWrite),
		}
		if p.valid() {
			out[id] = p
		}
	}
	return out, nil
}

func parseOpenRouterPrice(s string) float64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || v < 0 {
		return 0
	}
	return v
}

var claudeDashVersionRe = regexp.MustCompile(`-(\d+)-(\d+)$`)

// agyOpenRouterAliases maps Antigravity's orchestrator model ids to the
// underlying Gemini models they dispatch to (`agy models` displays them as
// "Orchestrator (Neon)" and "Orchestrator (Carbon)").
var agyOpenRouterAliases = map[string]string{
	"gemini-pro-orchestrator-neon": "google/gemini-4-neon",
	"gemini-pro-orchestrator":      "google/gemini-4-carbon",
}

func stripEffortSuffix(id string) string {
	for _, lvl := range knownEffortLevels {
		if base, ok := strings.CutSuffix(id, "-"+lvl); ok && base != "" {
			return base
		}
	}
	return id
}

func openRouterModelCandidates(model string) []string {
	id := strings.ToLower(strings.TrimSpace(model))
	if id == "" {
		return nil
	}
	var cands []string
	add := func(s string) {
		if s == "" {
			return
		}
		for _, prev := range cands {
			if prev == s {
				return
			}
		}
		cands = append(cands, s)
	}

	if strings.Contains(id, "/") {
		add(id)
		add(stripEffortSuffix(id))
		return cands
	}

	base := stripEffortSuffix(id)
	if alias, ok := agyOpenRouterAliases[base]; ok {
		add(alias)
	}
	switch {
	case strings.HasPrefix(base, "gemini-"):
		add("google/" + base)
	case strings.HasPrefix(base, "claude-"):
		if dotted := claudeDashVersionRe.ReplaceAllString(base, "-$1.$2"); dotted != base {
			add("anthropic/" + dotted)
		}
		add("anthropic/" + base)
	}
	return cands
}

func lookupOpenRouterModel(models map[string]tokenPricing, model string) (tokenPricing, bool) {
	if len(models) == 0 {
		return tokenPricing{}, false
	}
	for _, cand := range openRouterModelCandidates(model) {
		if p, ok := models[cand]; ok && p.valid() {
			return p, true
		}
	}
	base := stripEffortSuffix(strings.ToLower(strings.TrimSpace(model)))
	if base == "" || strings.Contains(base, "/") {
		return tokenPricing{}, false
	}
	suffix := "/" + base
	var bestID string
	var best tokenPricing
	for id, p := range models {
		if strings.Contains(id, ":") || !strings.HasSuffix(id, suffix) || !p.valid() {
			continue
		}
		if bestID == "" || id < bestID {
			bestID = id
			best = p
		}
	}
	if bestID != "" {
		return best, true
	}
	return tokenPricing{}, false
}
