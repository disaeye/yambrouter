package resilience

import (
	"testing"
	"time"
)

func TestCircuitBreaker_StateTransitions(t *testing.T) {
	cb := NewCircuitBreaker(2, 50*time.Millisecond)

	if !cb.Allow("p1") {
		t.Fatal("expected closed circuit to allow requests")
	}

	cb.RecordFailure("p1")
	if cb.IsOpen("p1") {
		t.Fatal("expected circuit to stay closed before threshold")
	}

	cb.RecordFailure("p1")
	if !cb.IsOpen("p1") {
		t.Fatal("expected circuit to trip open after reaching threshold")
	}
	if cb.Allow("p1") {
		t.Fatal("expected open circuit to disallow requests during cooldown")
	}

	time.Sleep(60 * time.Millisecond)
	if !cb.Allow("p1") {
		t.Fatal("expected half-open probe to be allowed after cooldown")
	}

	cb.RecordSuccess("p1")
	if cb.IsOpen("p1") {
		t.Fatal("expected circuit to be closed after success")
	}
}

func TestCircuitBreaker_RetryAfterCooldown(t *testing.T) {
	cb := NewCircuitBreaker(3, 10*time.Second)

	cb.RecordFailureWithCooldown("p1", 50*time.Millisecond)
	if !cb.IsOpen("p1") {
		t.Fatal("expected custom cooldown to immediately trip circuit")
	}

	time.Sleep(60 * time.Millisecond)
	if !cb.Allow("p1") {
		t.Fatal("expected circuit to allow probe after custom Retry-After cooldown")
	}
}
