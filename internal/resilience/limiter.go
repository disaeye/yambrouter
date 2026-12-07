package resilience

import (
	"sync"
)

// ConcurrencyLimiter tracks and limits in-flight requests per provider.
type ConcurrencyLimiter struct {
	mu     sync.Mutex
	active map[string]int
}

// NewConcurrencyLimiter creates a concurrency limiter instance.
func NewConcurrencyLimiter() *ConcurrencyLimiter {
	return &ConcurrencyLimiter{
		active: make(map[string]int),
	}
}

// Acquire attempts to increment active in-flight count for a provider.
// If limit <= 0, no limit is enforced and it always succeeds.
func (cl *ConcurrencyLimiter) Acquire(providerID string, limit int) bool {
	if limit <= 0 {
		return true
	}
	cl.mu.Lock()
	defer cl.mu.Unlock()
	current := cl.active[providerID]
	if current >= limit {
		return false
	}
	cl.active[providerID] = current + 1
	return true
}

// Release decrements active in-flight count for a provider.
func (cl *ConcurrencyLimiter) Release(providerID string, limit int) {
	if limit <= 0 {
		return
	}
	cl.mu.Lock()
	defer cl.mu.Unlock()
	current := cl.active[providerID]
	if current <= 1 {
		delete(cl.active, providerID)
	} else {
		cl.active[providerID] = current - 1
	}
}
