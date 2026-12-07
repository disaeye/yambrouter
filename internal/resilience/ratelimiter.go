package resilience

import (
	"sync"
	"time"
)

// RateLimiter enforces a sliding-window rate limit (e.g. RPM - Requests Per Minute).
type RateLimiter struct {
	mu      sync.Mutex
	history map[string][]time.Time
}

// NewRateLimiter creates a sliding window rate limiter.
func NewRateLimiter() *RateLimiter {
	return &RateLimiter{
		history: make(map[string][]time.Time),
	}
}

// Allow checks if a request is allowed for the key under the given RPM limit.
// If limit <= 0, rate limiting is disabled and it always returns true.
func (rl *RateLimiter) Allow(key string, limitRPM int) bool {
	if limitRPM <= 0 {
		return true
	}

	rl.mu.Lock()
	defer rl.mu.Unlock()

	now := time.Now()
	windowStart := now.Add(-1 * time.Minute)

	times := rl.history[key]
	// Filter out expired timestamps
	validIdx := 0
	for i, t := range times {
		if t.After(windowStart) {
			validIdx = i
			break
		}
		if i == len(times)-1 {
			validIdx = len(times)
		}
	}
	times = times[validIdx:]

	if len(times) >= limitRPM {
		rl.history[key] = times
		return false
	}

	times = append(times, now)
	rl.history[key] = times
	return true
}

// Reset clears the history for a given key.
func (rl *RateLimiter) Reset(key string) {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	delete(rl.history, key)
}
