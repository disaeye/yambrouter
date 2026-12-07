package resilience

import "testing"

func TestConcurrencyLimiter(t *testing.T) {
	cl := NewConcurrencyLimiter()

	// 0 or negative limit means unlimited
	if !cl.Acquire("p1", 0) {
		t.Fatal("expected acquire to succeed with 0 limit")
	}
	if !cl.Acquire("p1", 0) {
		t.Fatal("expected acquire to succeed with 0 limit again")
	}
	cl.Release("p1", 0)
	cl.Release("p1", 0)

	// Limit of 2
	if !cl.Acquire("p2", 2) {
		t.Fatal("expected acquire 1 to succeed with limit 2")
	}
	if !cl.Acquire("p2", 2) {
		t.Fatal("expected acquire 2 to succeed with limit 2")
	}
	if cl.Acquire("p2", 2) {
		t.Fatal("expected acquire 3 to fail with limit 2")
	}

	cl.Release("p2", 2)
	if !cl.Acquire("p2", 2) {
		t.Fatal("expected acquire to succeed after release")
	}
	cl.Release("p2", 2)
	cl.Release("p2", 2)
}
