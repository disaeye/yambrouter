package resilience

import (
	"sync"
	"testing"
	"time"
)

// TestHalfOpenAdmitsOneProbe guards the half-open burst.
//
// The breaker is opened because a provider is failing, and the cooldown is how
// long the gateway waits before deciding whether it recovered. The point of
// the probe is to find out from a single request. When every request that had
// queued behind the cooldown was let through together, the moment the provider
// was still down, the gateway re-sent the entire backlog at once — the same
// burst that opening the breaker was meant to prevent, aimed at the same
// upstream that had just failed.
func TestHalfOpenAdmitsOneProbe(t *testing.T) {
	cb := NewCircuitBreaker(1, 10*time.Millisecond)
	const p = "upstream"

	if !cb.Allow(p) {
		t.Fatal("a fresh provider must be allowed")
	}
	cb.RecordFailure(p)
	if cb.Allow(p) {
		t.Fatal("an open circuit must refuse before the cooldown elapses")
	}

	time.Sleep(20 * time.Millisecond)

	// The cooldown has elapsed. Every one of these callers is arriving at the
	// same instant, which is exactly the situation the probe has to survive.
	const callers = 50
	var wg sync.WaitGroup
	results := make([]bool, callers)
	start := make(chan struct{})
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			results[idx] = cb.Allow(p)
		}(i)
	}
	close(start)
	wg.Wait()

	admitted := 0
	for _, ok := range results {
		if ok {
			admitted++
		}
	}
	if admitted != 1 {
		t.Errorf("half-open admitted %d probes, want exactly 1", admitted)
	}
}

// TestProbeOutcomeOpensOrClosesCircuit checks that the probe's verdict is what
// decides the next state, and that the probe slot is released either way.
func TestProbeOutcomeOpensOrClosesCircuit(t *testing.T) {
	cb := NewCircuitBreaker(1, 5*time.Millisecond)
	const p = "upstream"

	cb.RecordFailure(p)
	time.Sleep(10 * time.Millisecond)
	if !cb.Allow(p) {
		t.Fatal("the first request after the cooldown must be the probe")
	}
	if cb.Allow(p) {
		t.Fatal("a second request must not pass while the probe is in flight")
	}
	cb.RecordFailure(p)
	if cb.Allow(p) {
		t.Fatal("a failed probe must re-open the circuit for a fresh cooldown")
	}

	time.Sleep(10 * time.Millisecond)
	if !cb.Allow(p) {
		t.Fatal("a new probe must be admitted after the fresh cooldown")
	}
	cb.RecordSuccess(p)
	if !cb.Allow(p) {
		t.Fatal("a successful probe must close the circuit")
	}
	if !cb.Allow(p) {
		t.Fatal("a closed circuit must admit everything")
	}
}

// TestProbeSlotIsReleasedByAFailedProbe checks the provider is not stranded in
// half-open when the probe itself could not be sent.
func TestProbeSlotIsReleasedByAFailedProbe(t *testing.T) {
	cb := NewCircuitBreaker(1, 5*time.Millisecond)
	const p = "upstream"

	cb.RecordFailure(p)
	time.Sleep(10 * time.Millisecond)
	if !cb.Allow(p) {
		t.Fatal("probe should be admitted")
	}
	cb.RecordFailure(p)
	time.Sleep(10 * time.Millisecond)
	if !cb.Allow(p) {
		t.Fatal("a new probe must be admitted after the previous one reported")
	}
}
