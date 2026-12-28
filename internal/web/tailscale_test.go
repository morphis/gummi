package web

import (
	"context"
	"fmt"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"tailscale.com/ipn/ipnstate"
)

// Bringing a tsnet node up needs a tailnet and a login, so what is tested
// here is the part a person reads: the URL printed in the terminal, which
// has to be the one a browser can actually open.
func TestTailnetURL(t *testing.T) {
	cases := []struct {
		name string
		net  Tailnet
		want string
	}{
		{
			name: "https on the default port drops the port",
			net:  Tailnet{DNSName: "gummi.tail1234.ts.net", TLS: true, Port: 443},
			want: "https://gummi.tail1234.ts.net",
		},
		{
			name: "http on a chosen port keeps it",
			net:  Tailnet{DNSName: "gummi.tail1234.ts.net", Port: 7878},
			want: "http://gummi.tail1234.ts.net:7878",
		},
		{
			name: "no MagicDNS name falls back to the tailnet address",
			net:  Tailnet{IPs: []netip.Addr{netip.MustParseAddr("100.64.0.7")}, Port: 7878},
			want: "http://100.64.0.7:7878",
		},
		{
			name: "an IPv6 tailnet address is bracketed",
			net:  Tailnet{IPs: []netip.Addr{netip.MustParseAddr("fd7a:115c:a1e0::7")}, Port: 7878},
			want: "http://[fd7a:115c:a1e0::7]:7878",
		},
		{
			name: "https on a chosen port keeps it too",
			net:  Tailnet{DNSName: "gummi.tail1234.ts.net", TLS: true, Port: 8443},
			want: "https://gummi.tail1234.ts.net:8443",
		},
		{
			name: "nothing to say yet",
			net:  Tailnet{Port: 7878},
			want: "",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.net.URL(); got != c.want {
				t.Errorf("URL() = %q, want %q", got, c.want)
			}
		})
	}
}

// Close on a node that never came up must not panic — `gummi web` defers it
// on every path, including the ones where Listen failed.
func TestTailnetCloseOnAnEmptyNode(t *testing.T) {
	var tn Tailnet
	if err := tn.Close(); err != nil {
		t.Errorf("Close on an empty node = %v, want nil", err)
	}
}

type fakeTailnetClient struct {
	mu          sync.Mutex
	status      *ipnstate.Status
	statusErr   error
	loginStarts int
	loginErr    error
}

func (f *fakeTailnetClient) StatusWithoutPeers(context.Context) (*ipnstate.Status, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.status, f.statusErr
}

func (f *fakeTailnetClient) StartLoginInteractive(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.loginStarts++
	return f.loginErr
}

func TestTailnetWatcherExpiryWarnings(t *testing.T) {
	base := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	now := base
	var logs []string
	var logins []string
	w := &tailnetWatcher{
		onLogin: func(u string) { logins = append(logins, u) },
		logf:    func(format string, args ...any) { logs = append(logs, fmt.Sprintf(format, args...)) },
		now:     func() time.Time { return now },
	}
	lc := &fakeTailnetClient{}
	ctx := context.Background()

	// Key expiry disabled: quiet, slow poll.
	lc.status = &ipnstate.Status{BackendState: "Running", Self: &ipnstate.PeerStatus{}}
	if fast := w.step(ctx, lc); fast {
		t.Fatal("fastPoll = true with no expiry, want false")
	}
	if len(logs) != 0 {
		t.Fatalf("unexpected logs with no expiry: %v", logs)
	}

	// Expiry > 7 days away: still quiet.
	far := base.Add(30 * 24 * time.Hour)
	lc.status = &ipnstate.Status{BackendState: "Running", Self: &ipnstate.PeerStatus{KeyExpiry: &far}}
	if fast := w.step(ctx, lc); fast || len(logs) != 0 {
		t.Fatalf("far expiry: fast=%v logs=%v, want false and no logs", fast, logs)
	}

	// Within 7 days: warns once, does not repeat on subsequent polls.
	soon := base.Add(5 * 24 * time.Hour)
	lc.status.Self.KeyExpiry = &soon
	w.step(ctx, lc)
	w.step(ctx, lc)
	if len(logs) != 1 || !strings.Contains(logs[0], "expires in 5 days") {
		t.Fatalf("7-day warning logs = %v, want single 'expires in 5 days' warning", logs)
	}

	// Within 24 hours: warns once more, does not repeat.
	urgent := base.Add(12 * time.Hour)
	lc.status.Self.KeyExpiry = &urgent
	w.step(ctx, lc)
	w.step(ctx, lc)
	if len(logs) != 2 || !strings.Contains(logs[1], "expires in 12 hours") {
		t.Fatalf("24-hour warning logs = %v, want second 'expires in 12 hours' warning", logs)
	}

	// Extending the key beyond 7 days resets the warning state so a future
	// approaching expiry warns again.
	lc.status.Self.KeyExpiry = &far
	w.step(ctx, lc)
	lc.status.Self.KeyExpiry = &soon
	w.step(ctx, lc)
	if len(logs) != 3 {
		t.Fatalf("after extension and re-entry, logs = %v, want 3 warnings", logs)
	}
	if len(logins) != 0 || lc.loginStarts != 0 {
		t.Fatalf("unexpected login triggers during pre-expiry warnings: logins=%v starts=%d", logins, lc.loginStarts)
	}
}

func TestTailnetWatcherMidRunExpiryAndRecovery(t *testing.T) {
	base := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	now := base
	var logs []string
	var logins []string
	w := &tailnetWatcher{
		onLogin: func(u string) { logins = append(logins, u) },
		logf:    func(format string, args ...any) { logs = append(logs, fmt.Sprintf(format, args...)) },
		now:     func() time.Time { return now },
	}
	lc := &fakeTailnetClient{}
	ctx := context.Background()

	// Key expires mid-run with no AuthURL yet: logs expiry once, requests
	// interactive login once, switches to fast poll.
	past := base.Add(-time.Minute)
	lc.status = &ipnstate.Status{
		BackendState: "NeedsLogin",
		Self:         &ipnstate.PeerStatus{KeyExpiry: &past},
	}
	if fast := w.step(ctx, lc); !fast {
		t.Fatal("fastPoll = false on expiry, want true")
	}
	if len(logs) != 1 || !strings.Contains(logs[0], "node key expired") {
		t.Fatalf("expiry logs = %v, want 'node key expired'", logs)
	}
	if lc.loginStarts != 1 {
		t.Fatalf("StartLoginInteractive calls = %d, want 1", lc.loginStarts)
	}

	// Another poll shortly after does not spam StartLoginInteractive or logs.
	now = now.Add(time.Second)
	w.step(ctx, lc)
	if lc.loginStarts != 1 || len(logs) != 1 {
		t.Fatalf("immediate retry: starts=%d logs=%v, want 1 and 1", lc.loginStarts, logs)
	}

	// After loginRetry with still no AuthURL, it asks control again.
	now = now.Add(loginRetry)
	w.step(ctx, lc)
	if lc.loginStarts != 2 {
		t.Fatalf("after loginRetry: starts=%d, want 2", lc.loginStarts)
	}

	// Control supplies an AuthURL: OnLogin is called once per distinct URL.
	lc.status.AuthURL = "https://login.tailscale.com/a/first"
	w.step(ctx, lc)
	w.step(ctx, lc)
	lc.status.AuthURL = "https://login.tailscale.com/a/second"
	w.step(ctx, lc)
	if len(logins) != 2 || logins[0] != "https://login.tailscale.com/a/first" || logins[1] != "https://login.tailscale.com/a/second" {
		t.Fatalf("OnLogin calls = %v, want first then second", logins)
	}

	// Re-authenticated: BackendState returns to Running with a fresh expiry.
	renewed := now.Add(180 * 24 * time.Hour)
	lc.status = &ipnstate.Status{
		BackendState: "Running",
		Self:         &ipnstate.PeerStatus{KeyExpiry: &renewed},
	}
	if fast := w.step(ctx, lc); fast {
		t.Fatal("fastPoll = true after recovery, want false")
	}
	if len(logs) != 2 || !strings.Contains(logs[1], "back on the tailnet") {
		t.Fatalf("recovery logs = %v, want 'back on the tailnet'", logs)
	}
}

func TestTailnetWatcherRunChecksImmediatelyAndStopsOnCancel(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	soon := now.Add(2 * time.Hour)
	lc := &fakeTailnetClient{
		status: &ipnstate.Status{
			BackendState: "Running",
			Self:         &ipnstate.PeerStatus{KeyExpiry: &soon},
		},
	}
	warned := make(chan string, 1)
	w := &tailnetWatcher{
		onLogin: func(string) {},
		logf: func(format string, args ...any) {
			select {
			case warned <- fmt.Sprintf(format, args...):
			default:
			}
		},
		now: func() time.Time { return now },
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.run(ctx, lc, time.Hour, time.Hour)
	}()

	select {
	case msg := <-warned:
		if !strings.Contains(msg, "expires in 2 hours") {
			t.Fatalf("immediate warning = %q, want 'expires in 2 hours'", msg)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for immediate expiry check")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("watcher did not stop on context cancel")
	}
}

func TestFormatExpiryRemaining(t *testing.T) {
	cases := []struct {
		d    time.Duration
		want string
	}{
		{3 * 24 * time.Hour, "3 days"},
		{24 * time.Hour, "1 day"},
		{5 * time.Hour, "5 hours"},
		{time.Hour, "1 hour"},
		{15 * time.Minute, "15 minutes"},
		{time.Minute, "1 minute"},
		{10 * time.Second, "1 minute"},
	}
	for _, c := range cases {
		if got := formatExpiryRemaining(c.d); got != c.want {
			t.Errorf("formatExpiryRemaining(%v) = %q, want %q", c.d, got, c.want)
		}
	}
}
