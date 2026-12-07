package keylimit

import (
	"testing"
	"time"
)

// trackedRecords reports how many request and spend records the limiter is
// holding for a key.
func trackedRecords(l *Limiter, keyID string) (requests, spend int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	st := l.state[keyID]
	if st == nil {
		return 0, 0
	}
	return len(st.requests), len(st.windowSpend)
}

// TestUnlimitedKeyDoesNotAccumulateForever guards the memory growth of a key
// with no limits configured.
//
// Every accepted request appends a rate record and every settlement appends a
// spend record, but the checks that aged them out only ran when a rate limit
// or a budget was set. A key with no limits — the default for every key that
// has only a lifetime quota — therefore kept every record it ever made, for
// the entire lifetime of the process.
func TestUnlimitedKeyDoesNotAccumulateForever(t *testing.T) {
	l, now := newTestLimiter()

	// Ten hours of traffic at one request a second, in bursts across the
	// minute boundary, with no limit of any kind configured.
	const seconds = 36000
	for i := 0; i < seconds; i++ {
		*now = now.Add(time.Second)
		if d := l.Acquire("unlimited", Limits{}, 500); !d.Allowed {
			t.Fatalf("unlimited key refused at %d: %s", i, d.Reason)
		}
		l.Release("unlimited")
		l.Settle("unlimited", 500)
	}

	requests, spend := trackedRecords(l, "unlimited")
	// The rate records are a rolling minute, so a handful is expected.
	if requests > 120 {
		t.Errorf("rate records kept for an unlimited key: %d after %d requests", requests, seconds)
	}

	// Past the window, everything must be released. Before the fix both sets
	// still held all %d entries at this point.
	*now = now.Add(25 * time.Hour)
	if d := l.Acquire("unlimited", Limits{}, 500); !d.Allowed {
		t.Fatalf("unlimited key refused after window rolled: %s", d.Reason)
	}
	l.Release("unlimited")
	l.Settle("unlimited", 500)

	requests, spend = trackedRecords(l, "unlimited")
	if requests > 2 {
		t.Errorf("rate records survived the window: %d", requests)
	}
	if spend > 1 {
		t.Errorf("spend records survived the window: %d", spend)
	}
}

// TestSettleAgesSpendWithoutBudget covers the same leak on the settlement
// path: a key that never sets a budget still records every settlement, and
// nothing used to trim them.
func TestSettleAgesSpendWithoutBudget(t *testing.T) {
	l, now := newTestLimiter()

	// A short window is set without a budget, which is the configuration that
	// shows whether the window is honoured on the settlement path.
	lim := Limits{BudgetWindow: time.Minute}
	for i := 0; i < 600; i++ {
		*now = now.Add(time.Second)
		l.Acquire("k", lim, 100)
		l.Release("k")
		l.Settle("k", 100)
	}

	_, spend := trackedRecords(l, "k")
	if spend > 120 {
		t.Errorf("spend records kept past the configured window: %d", spend)
	}
}

// TestBudgetWindowIsHonoredWithoutABudget checks that a configured window
// actually ages the spend records even when BudgetTokens is zero, so the
// record count follows the window rather than the traffic volume.
func TestBudgetWindowIsHonoredWithoutABudget(t *testing.T) {
	l, now := newTestLimiter()
	lim := Limits{BudgetWindow: 5 * time.Minute}

	// Half an hour of one-second traffic: five windows' worth must be kept,
	// not half an hour's worth.
	for i := 0; i < 1800; i++ {
		*now = now.Add(time.Second)
		l.Acquire("k", lim, 100)
		l.Release("k")
		l.Settle("k", 100)
	}

	_, spend := trackedRecords(l, "k")
	if spend > 5*60+2 {
		t.Errorf("spend records exceed the five-minute window: %d", spend)
	}
}
