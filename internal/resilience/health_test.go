package resilience

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

// TestHealthTrackerTransitions verifies the state machine.
func TestHealthTrackerTransitions(t *testing.T) {
	h := NewHealthTracker()
	now := time.Now()

	if h.State("p") != HealthUnknown {
		t.Fatalf("a provider with no probes must be unknown, got %s", h.State("p"))
	}

	// First failure: degraded.
	h.RecordFailure("p", "boom", now)
	if got := h.State("p"); got != HealthDegraded {
		t.Fatalf("after 1 failure: %s", got)
	}

	// Third consecutive failure: unhealthy.
	h.RecordFailure("p", "boom", now)
	h.RecordFailure("p", "boom", now)
	if got := h.State("p"); got != HealthUnhealthy {
		t.Fatalf("after 3 failures: %s", got)
	}

	// One success is progress but not yet health.
	h.RecordSuccess("p", 12, now)
	if got := h.State("p"); got != HealthDegraded {
		t.Fatalf("after 1 success: %s", got)
	}

	// Two consecutive successes restore health.
	h.RecordSuccess("p", 10, now)
	if got := h.State("p"); got != HealthHealthy {
		t.Fatalf("after 2 successes: %s", got)
	}

	rec, ok := h.Get("p")
	if !ok {
		t.Fatal("record missing")
	}
	if rec.ConsecutiveFailures != 0 {
		t.Errorf("failure streak not cleared: %d", rec.ConsecutiveFailures)
	}
	if rec.LastLatencyMs != 10 {
		t.Errorf("latency not recorded: %d", rec.LastLatencyMs)
	}
	if rec.TotalProbes != 5 || rec.TotalFailures != 3 {
		t.Errorf("counters: probes=%d failures=%d", rec.TotalProbes, rec.TotalFailures)
	}
}

// TestProberRecoversProvider is the core self-healing test: a provider that
// starts broken and later recovers must return to healthy without any manual
// intervention.
func TestProberRecoversProvider(t *testing.T) {
	var healthy atomic.Bool
	health := NewHealthTracker()

	prober := NewProber(
		health,
		func(string) (int64, error) {
			if healthy.Load() {
				return 5, nil
			}
			return 0, errors.New("connection refused")
		},
		func() []ProbeTarget { return []ProbeTarget{{ID: "p"}} },
		ProberConfig{Interval: time.Millisecond, Timeout: time.Second, Workers: 1},
	)

	// Probe while broken.
	prober.ProbeOnce(context.Background())
	if health.State("p") == HealthHealthy {
		t.Fatal("a broken provider must not be healthy")
	}

	// The provider recovers upstream.
	healthy.Store(true)

	// Enough rounds to clear the success threshold.
	for i := 0; i < 3; i++ {
		prober.ProbeOnce(context.Background())
	}
	if got := health.State("p"); got != HealthHealthy {
		t.Fatalf("provider did not recover automatically, state=%s", got)
	}
}

// TestProberReportsStateChange verifies transitions are observable so the
// circuit breaker can be reconciled.
func TestProberReportsStateChange(t *testing.T) {
	health := NewHealthTracker()
	var transitions atomic.Int64

	prober := NewProber(
		health,
		func(string) (int64, error) { return 0, errors.New("down") },
		func() []ProbeTarget { return []ProbeTarget{{ID: "p"}} },
		ProberConfig{
			Timeout: time.Second, Workers: 1,
			OnStateChange: func(string, HealthState) { transitions.Add(1) },
		},
	)

	prober.ProbeOnce(context.Background()) // unknown -> degraded
	prober.ProbeOnce(context.Background()) // still degraded
	prober.ProbeOnce(context.Background()) // degraded -> unhealthy

	if transitions.Load() < 2 {
		t.Fatalf("expected state transitions to be reported, got %d", transitions.Load())
	}
}

// TestProberHonorsTimeout verifies a hanging probe does not stall the round.
func TestProberHonorsTimeout(t *testing.T) {
	health := NewHealthTracker()
	release := make(chan struct{})
	defer close(release)

	prober := NewProber(
		health,
		func(string) (int64, error) {
			<-release
			return 0, nil
		},
		func() []ProbeTarget { return []ProbeTarget{{ID: "p"}} },
		ProberConfig{Timeout: 20 * time.Millisecond, Workers: 1},
	)

	done := make(chan struct{})
	go func() {
		prober.ProbeOnce(context.Background())
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("ProbeOnce did not honor the probe timeout")
	}

	if health.State("p") == HealthHealthy {
		t.Error("a timed-out probe must not be recorded as healthy")
	}
}

// TestProberRunsImmediately verifies a restart does not leave providers
// unprobed for a full interval.
func TestProberRunsImmediately(t *testing.T) {
	health := NewHealthTracker()
	var calls atomic.Int64

	prober := NewProber(
		health,
		func(string) (int64, error) { calls.Add(1); return 1, nil },
		func() []ProbeTarget { return []ProbeTarget{{ID: "p"}} },
		ProberConfig{Interval: time.Hour, Timeout: time.Second, Workers: 1},
	)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go prober.Run(ctx)

	deadline := time.After(2 * time.Second)
	for calls.Load() == 0 {
		select {
		case <-deadline:
			t.Fatal("prober did not probe on startup")
		case <-time.After(5 * time.Millisecond):
		}
	}
}

// TestProberHandlesManyProviders verifies the worker pool covers all targets.
func TestProberHandlesManyProviders(t *testing.T) {
	health := NewHealthTracker()
	var calls atomic.Int64

	targets := make([]ProbeTarget, 20)
	for i := range targets {
		targets[i] = ProbeTarget{ID: string(rune('a' + i))}
	}

	prober := NewProber(
		health,
		func(string) (int64, error) { calls.Add(1); return 1, nil },
		func() []ProbeTarget { return targets },
		ProberConfig{Timeout: time.Second, Workers: 4},
	)
	prober.ProbeOnce(context.Background())

	if calls.Load() != int64(len(targets)) {
		t.Fatalf("probed %d of %d providers", calls.Load(), len(targets))
	}
	if len(health.Snapshot()) != len(targets) {
		t.Fatalf("records: %d", len(health.Snapshot()))
	}
}

// TestProberSkipsWhenNoTargets avoids pointless work.
func TestProberSkipsWhenNoTargets(t *testing.T) {
	health := NewHealthTracker()
	prober := NewProber(
		health,
		func(string) (int64, error) { t.Fatal("probe must not be called"); return 0, nil },
		func() []ProbeTarget { return nil },
		ProberConfig{},
	)
	prober.ProbeOnce(context.Background())
}

// TestForgetDropsRecord covers provider deletion.
func TestForgetDropsRecord(t *testing.T) {
	h := NewHealthTracker()
	h.RecordFailure("p", "x", time.Now())
	h.Forget("p")
	if _, ok := h.Get("p"); ok {
		t.Fatal("record should be gone")
	}
}

// TestCircuitRecoversThroughProbing is the end-to-end self-healing test across
// both subsystems: a provider trips the breaker, stays excluded during
// cooldown, and returns to service once probes succeed after cooldown.
func TestCircuitRecoversThroughProbing(t *testing.T) {
	// A short cooldown so the test does not sleep for the production default.
	cb := NewCircuitBreaker(2, 30*time.Millisecond)
	health := NewHealthTracker()

	// Trip the breaker with real failures.
	cb.RecordFailure("p")
	cb.RecordFailure("p")
	if !cb.IsOpen("p") {
		t.Fatal("breaker should be open after hitting the threshold")
	}

	// While open, the provider is refused without calling upstream. This is
	// the behavior that used to be missing: Allow() was never consulted.
	if cb.Allow("p") {
		t.Fatal("an open breaker must refuse the request during cooldown")
	}

	// Wait out the cooldown, then a probe succeeds.
	time.Sleep(40 * time.Millisecond)
	if !cb.Allow("p") {
		t.Fatal("after cooldown the breaker should allow a probe")
	}
	// Allow() moved it to half-open; a success closes it.
	cb.RecordSuccess("p")
	if cb.IsOpen("p") {
		t.Fatal("a successful probe must close the breaker")
	}

	// The health tracker reflects the same recovery.
	health.RecordSuccess("p", 3, time.Now())
	health.RecordSuccess("p", 3, time.Now())
	if health.State("p") != HealthHealthy {
		t.Fatalf("health state: %s", health.State("p"))
	}
}

// TestCircuitHalfOpenRefusesAfterFailure verifies a failed probe re-opens the
// breaker rather than letting traffic through.
func TestCircuitHalfOpenRefusesAfterFailure(t *testing.T) {
	cb := NewCircuitBreaker(1, 20*time.Millisecond)
	cb.RecordFailure("p")
	if !cb.IsOpen("p") {
		t.Fatal("breaker should be open")
	}

	time.Sleep(30 * time.Millisecond)
	if !cb.Allow("p") {
		t.Fatal("half-open should permit a probe")
	}
	// The probe fails, so the provider is unhealthy again.
	cb.RecordFailure("p")
	if !cb.IsOpen("p") {
		t.Fatal("a failed probe must re-open the breaker")
	}
}
