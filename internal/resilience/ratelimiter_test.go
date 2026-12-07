package resilience

import (
	"testing"
)

func TestRateLimiter(t *testing.T) {
	rl := NewRateLimiter()

	// Limit <= 0 should always pass
	if !rl.Allow("test", 0) {
		t.Fatal("expected limit <= 0 to allow")
	}

	// Limit = 2
	if !rl.Allow("p1", 2) {
		t.Fatal("expected 1st request to allow")
	}
	if !rl.Allow("p1", 2) {
		t.Fatal("expected 2nd request to allow")
	}
	if rl.Allow("p1", 2) {
		t.Fatal("expected 3rd request to be rejected by RPM")
	}

	// Different key should not be affected
	if !rl.Allow("p2", 2) {
		t.Fatal("expected p2 to allow independently")
	}

	// Reset key
	rl.Reset("p1")
	if !rl.Allow("p1", 2) {
		t.Fatal("expected allow after reset")
	}
}
