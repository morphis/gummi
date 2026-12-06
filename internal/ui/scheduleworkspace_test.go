package ui

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/morphis/gummi/internal/domain"
	"github.com/morphis/gummi/internal/engine"
)

// scheduleTestNotifier records every needs-you the workspace raises.
type scheduleTestNotifier struct {
	mu  sync.Mutex
	got []string
}

func (n *scheduleTestNotifier) NeedsYou(id domain.SessionID, text string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.got = append(n.got, string(id)+" "+text)
}

func (n *scheduleTestNotifier) taken() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]string(nil), n.got...)
}

func scheduleFire(id, name string, kind domain.ScheduleKind, st domain.ScheduleStatus, session, detail string) engine.ScheduleFire {
	return engine.ScheduleFire{
		ID: domain.ScheduleID(id), Name: name, Kind: kind,
		Outcome: domain.ScheduleOutcome{At: fixedTime, Status: st, Detail: detail, Session: domain.SessionID(session)},
	}
}

// TestScheduleTickAlertsByStatus: every outcome except skipped-busy
// raises an alert on the workspace's attention notifiers (bell, web push) —
// a five-minute heartbeat against a working session must not ring every
// five minutes.
func TestScheduleTickAlertsByStatus(t *testing.T) {
	m := populatedShell(120, 34)
	n := &scheduleTestNotifier{}
	m.AddAttentionNotifier(n)

	m.Update(scheduleTickMsg{fires: []engine.ScheduleFire{
		scheduleFire("hourly", "hourly", domain.ScheduleHeartbeat, domain.ScheduleOK, "FF-001", ""),
	}})
	if got := n.taken(); len(got) != 1 {
		t.Fatalf("an ok fire raised %v, want one alert", got)
	}
	n.mu.Lock()
	n.got = nil
	n.mu.Unlock()

	m.Update(scheduleTickMsg{fires: []engine.ScheduleFire{
		scheduleFire("nightly", "nightly triage", domain.ScheduleMint, domain.ScheduleFailed, "FF-002", "the kickoff was refused"),
		scheduleFire("hourly", "hourly", domain.ScheduleHeartbeat, domain.ScheduleSkippedBusy, "FF-001", "FF-001 is mid-turn; the fire is skipped, not queued"),
	}})
	got := n.taken()
	if len(got) != 1 {
		t.Fatalf("a failed and a skipped fire raised %v, want one alert (failed only)", got)
	}
	if !strings.Contains(got[0], "nightly") {
		t.Errorf("the alert is %q, want the failed schedule's", got[0])
	}

	// A pause is an alert too: the schedule stopped spending on its own.
	n.mu.Lock()
	n.got = nil
	n.mu.Unlock()
	m.Update(scheduleTickMsg{fires: []engine.ScheduleFire{
		scheduleFire("hourly", "hourly", domain.ScheduleHeartbeat, domain.SchedulePausedExhausted, "FF-001", "FF-001 has spent its envelope of 400 credits; raise it to carry on"),
	}})
	if got := n.taken(); len(got) != 1 {
		t.Fatalf("a paused fire raised %v, want one alert", got)
	}
}

// TestScheduleTickNoticeText: the notice a fire leaves names the
// schedule and says what happened, in the words the row's status uses.
func TestScheduleTickNoticeText(t *testing.T) {
	for _, tc := range []struct {
		fire engine.ScheduleFire
		want string
	}{
		{
			scheduleFire("nightly", "nightly triage", domain.ScheduleMint, domain.ScheduleOK, "FF-012", ""),
			"schedule nightly triage: minted FF-012",
		},
		{
			scheduleFire("hourly", "hourly", domain.ScheduleHeartbeat, domain.ScheduleOK, "FF-007", ""),
			"schedule hourly: sent its turn to FF-007",
		},
		{
			scheduleFire("hourly", "hourly", domain.ScheduleHeartbeat, domain.ScheduleSkippedBusy, "", "FF-007 is mid-turn; the fire is skipped, not queued"),
			"schedule hourly: skipped — FF-007 is mid-turn; the fire is skipped, not queued",
		},
		{
			scheduleFire("hourly", "hourly", domain.ScheduleHeartbeat, domain.SchedulePausedExhausted, "", "FF-007 has spent its envelope"),
			"schedule hourly paused: FF-007 has spent its envelope",
		},
		{
			scheduleFire("hourly", "hourly", domain.ScheduleHeartbeat, domain.ScheduleDisabledTargetClosed, "", "FF-007 is closed — the heartbeat has nothing to send to"),
			"schedule hourly turned off: FF-007 is closed — the heartbeat has nothing to send to",
		},
		{
			scheduleFire("nightly", "nightly triage", domain.ScheduleMint, domain.ScheduleFailed, "", "repository \"x\" is not configured"),
			"schedule nightly triage failed: repository \"x\" is not configured",
		},
	} {
		if got := scheduleFireNotice(tc.fire); got != tc.want {
			t.Errorf("notice = %q, want %q", got, tc.want)
		}
	}
}

// TestScheduleTickPollRearms: the poll's message answers with the next
// poll, so the clock keeps ticking while the engine is out (no engine:
// the tick itself is a no-op that still rearms). A tick WITH fires also
// rearms — the notice must never stop the clock — and so does a tick
// whose engine call failed: a transient store error must not end the
// poll chain and silently stop every schedule while the workspace runs on.
func TestScheduleTickPollRearms(t *testing.T) {
	m := populatedShell(120, 34)
	_, cmd := m.Update(schedulePollMsg{})
	if cmd == nil {
		t.Fatal("the poll did not rearm")
	}
	_, cmd = m.Update(scheduleTickMsg{fires: []engine.ScheduleFire{
		scheduleFire("hourly", "hourly", domain.ScheduleHeartbeat, domain.ScheduleOK, "FF-001", ""),
	}})
	if cmd == nil {
		t.Fatal("a tick with fires did not rearm the poll; the clock would stop")
	}
	_, cmd = m.Update(scheduleTickMsg{err: fmt.Errorf("store unavailable")})
	if cmd == nil {
		t.Fatal("a failed tick did not rearm the poll; the clock would stop")
	}
}

// TestACuratorErrorHidesNoFire: a curator that cannot run is said on its
// own, once, and every schedule's fire is still reported beside it.
func TestACuratorErrorHidesNoFire(t *testing.T) {
	m := populatedShell(120, 34)
	n := &scheduleTestNotifier{}
	m.AddAttentionNotifier(n)
	m.Update(scheduleTickMsg{
		fires:      []engine.ScheduleFire{scheduleFire("hourly", "hourly", domain.ScheduleHeartbeat, domain.ScheduleOK, "FF-001", "")},
		curatorErr: fmt.Errorf("the schedule does not compile"),
	})
	if got := n.taken(); len(got) != 1 {
		t.Fatalf("a fire beside a curator error raised %v, want its alert", got)
	}
	if m.curatorErr != "the schedule does not compile" {
		t.Fatalf("the curator error was not kept: %q", m.curatorErr)
	}
	m.Update(scheduleTickMsg{})
	if m.curatorErr != "" {
		t.Errorf("a clean tick did not clear the curator error: %q", m.curatorErr)
	}
}
