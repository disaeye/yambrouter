package session

import (
	"runtime"
	"testing"
	"time"
)

// TestStoreCleanupGoroutineStops checks that a closed store no longer holds a
// goroutine and a ticker alive.
//
// The store's sweep ran on a bare ticker range with no exit, so every store
// that was ever built kept a goroutine ticking once a minute for the rest of
// the process. That is invisible in production, where exactly one store lives
// for the server's lifetime, and expensive in anything that builds stores
// repeatedly: a test suite constructing a handler per case, or a reload that
// replaces the store.
func TestStoreCleanupGoroutineStops(t *testing.T) {
	// Settle first, so the baseline does not include goroutines still starting
	// up from other tests in this package.
	for i := 0; i < 20; i++ {
		runtime.GC()
		time.Sleep(10 * time.Millisecond)
	}
	before := runtime.NumGoroutine()

	const stores = 50
	opened := make([]*Store, 0, stores)
	for i := 0; i < stores; i++ {
		opened = append(opened, NewStore(time.Minute))
	}
	for _, s := range opened {
		s.Close()
	}

	var after int
	for i := 0; i < 100; i++ {
		runtime.GC()
		time.Sleep(20 * time.Millisecond)
		after = runtime.NumGoroutine()
		if after <= before+2 {
			return
		}
	}
	t.Errorf("cleanup goroutines still running after Close: before=%d after=%d for %d stores",
		before, after, stores)
}

// TestStoreCloseIsIdempotent guards the shutdown path against a double close,
// which would panic on an already-closed channel.
func TestStoreCloseIsIdempotent(t *testing.T) {
	s := NewStore(time.Minute)
	s.Close()
	s.Close()

	// The store must still be usable for reads and writes.
	s.Bind("a", "provider", "model")
	if _, ok := s.Get("a"); !ok {
		t.Error("store unusable after Close")
	}
}
