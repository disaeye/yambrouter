package keylimit

import (
	"testing"
	"time"
)

// newTestLimiter returns a limiter with a controllable clock.
func newTestLimiter() (*Limiter, *time.Time) {
	now := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	l := New()
	l.SetClock(func() time.Time { return now })
	return l, &now
}

// TestNoLimitsAllowsEverything covers the default: a key with no limits set is
// unrestricted, so existing keys keep working.
func TestNoLimitsAllowsEverything(t *testing.T) {
	l, _ := newTestLimiter()
	for i := 0; i < 100; i++ {
		if d := l.Acquire("k", Limits{}, 1000); !d.Allowed {
			t.Fatalf("unlimited key was refused: %s", d.Reason)
		}
	}
}

// TestRPMEnforced covers the request-rate dimension.
func TestRPMEnforced(t *testing.T) {
	l, now := newTestLimiter()
	lim := Limits{RPM: 2}

	if d := l.Acquire("k", lim, 0); !d.Allowed {
		t.Fatal("first request should pass")
	}
	if d := l.Acquire("k", lim, 0); !d.Allowed {
		t.Fatal("second request should pass")
	}
	d := l.Acquire("k", lim, 0)
	if d.Allowed {
		t.Fatal("third request should be refused")
	}
	if d.Dimension != "rpm" {
		t.Fatalf("dimension: %s", d.Dimension)
	}

	// After the window slides, requests are allowed again.
	*now = now.Add(61 * time.Second)
	if d := l.Acquire("k", lim, 0); !d.Allowed {
		t.Fatalf("request after the window should pass: %s", d.Reason)
	}
}

// TestTPMEnforced covers the token-rate dimension.
func TestTPMEnforced(t *testing.T) {
	l, now := newTestLimiter()
	lim := Limits{TPM: 1000}

	if d := l.Acquire("k", lim, 600); !d.Allowed {
		t.Fatal("first request should pass")
	}
	// 600 + 600 > 1000
	d := l.Acquire("k", lim, 600)
	if d.Allowed {
		t.Fatal("exceeding the token rate should be refused")
	}
	if d.Dimension != "tpm" {
		t.Fatalf("dimension: %s", d.Dimension)
	}

	// A smaller request within the remaining budget passes.
	if d := l.Acquire("k", lim, 300); !d.Allowed {
		t.Fatalf("request within budget should pass: %s", d.Reason)
	}

	*now = now.Add(61 * time.Second)
	if d := l.Acquire("k", lim, 900); !d.Allowed {
		t.Fatalf("after the window the budget resets: %s", d.Reason)
	}
}

// TestConcurrencyEnforced covers simultaneous requests.
func TestConcurrencyEnforced(t *testing.T) {
	l, _ := newTestLimiter()
	lim := Limits{Concurrency: 2}

	if d := l.Acquire("k", lim, 0); !d.Allowed {
		t.Fatal("first should pass")
	}
	if d := l.Acquire("k", lim, 0); !d.Allowed {
		t.Fatal("second should pass")
	}
	d := l.Acquire("k", lim, 0)
	if d.Allowed {
		t.Fatal("third concurrent request should be refused")
	}
	if d.Dimension != "concurrency" {
		t.Fatalf("dimension: %s", d.Dimension)
	}

	// A slot is released when the request finishes.
	l.Release("k")
	if d := l.Acquire("k", lim, 0); !d.Allowed {
		t.Fatalf("after release a slot is free: %s", d.Reason)
	}
}

// TestWindowedBudgetEnforced covers the daily/monthly budget dimension.
func TestWindowedBudgetEnforced(t *testing.T) {
	l, now := newTestLimiter()
	lim := Limits{BudgetTokens: 1000, BudgetWindow: time.Hour}

	l.Acquire("k", lim, 0)
	l.Settle("k", 900)

	d := l.Acquire("k", lim, 200)
	if d.Allowed {
		t.Fatal("exceeding the windowed budget should be refused")
	}
	if d.Dimension != "budget" {
		t.Fatalf("dimension: %s", d.Dimension)
	}

	// A single Acquire is not enough to trip a budget; settle the accepted
	// request and confirm the window resets.
	*now = now.Add(61 * time.Minute)
	if d := l.Acquire("k", lim, 200); !d.Allowed {
		t.Fatalf("budget should reset after the window: %s", d.Reason)
	}
}

// TestBudgetIsIndependentPerKey verifies one key cannot exhaust another's
// budget.
func TestBudgetIsIndependentPerKey(t *testing.T) {
	l, _ := newTestLimiter()
	lim := Limits{BudgetTokens: 100, BudgetWindow: time.Hour}

	l.Acquire("a", lim, 0)
	l.Settle("a", 100)
	if d := l.Acquire("a", lim, 1); d.Allowed {
		t.Fatal("key a should be exhausted")
	}
	if d := l.Acquire("b", lim, 50); !d.Allowed {
		t.Fatalf("key b must be unaffected: %s", d.Reason)
	}
}

// TestObserveReportsLiveUsage covers the observability surface.
func TestObserveReportsLiveUsage(t *testing.T) {
	l, _ := newTestLimiter()
	lim := Limits{RPM: 10, BudgetWindow: time.Hour}

	l.Acquire("k", lim, 50)
	l.Acquire("k", lim, 70)
	l.Settle("k", 120)

	snap := l.Observe("k", lim)
	if snap.RequestsUsed != 2 {
		t.Errorf("requests: %d", snap.RequestsUsed)
	}
	if snap.TokensUsed != 120 {
		t.Errorf("minute tokens: %d", snap.TokensUsed)
	}
	if snap.WindowTokens != 120 {
		t.Errorf("window tokens: %d", snap.WindowTokens)
	}
	if snap.Inflight != 2 {
		t.Errorf("inflight: %d", snap.Inflight)
	}
}

// TestObserveAllIteratesEveryKey covers the aggregate view.
func TestObserveAllIteratesEveryKey(t *testing.T) {
	l, _ := newTestLimiter()
	l.Acquire("a", Limits{}, 1)
	l.Acquire("b", Limits{}, 1)

	snaps := l.ObserveAll()
	if len(snaps) != 2 {
		t.Fatalf("expected 2 keys, got %d", len(snaps))
	}
}

// TestForgetDropsState covers key deletion.
func TestForgetDropsState(t *testing.T) {
	l, _ := newTestLimiter()
	lim := Limits{RPM: 1}
	l.Acquire("k", lim, 0)
	l.Forget("k")
	if d := l.Acquire("k", lim, 0); !d.Allowed {
		t.Fatalf("state should have been dropped: %s", d.Reason)
	}
}

// TestEmptyKeyIDIsUnrestricted covers unauthenticated deployments.
func TestEmptyKeyIDIsUnrestricted(t *testing.T) {
	l, _ := newTestLimiter()
	lim := Limits{RPM: 1}
	for i := 0; i < 5; i++ {
		if d := l.Acquire("", lim, 0); !d.Allowed {
			t.Fatal("an empty key id must not be rate limited")
		}
	}
}

// TestInflightReportsCount covers the accessor.
func TestInflightReportsCount(t *testing.T) {
	l, _ := newTestLimiter()
	l.Acquire("k", Limits{}, 0)
	l.Acquire("k", Limits{}, 0)
	if got := l.Inflight("k"); got != 2 {
		t.Fatalf("inflight: %d", got)
	}
	l.Release("k")
	if got := l.Inflight("k"); got != 1 {
		t.Fatalf("inflight after release: %d", got)
	}
	if got := l.Inflight("unknown"); got != 0 {
		t.Fatalf("unknown key should report 0, got %d", got)
	}
}
