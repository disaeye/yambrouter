package resilience

import (
	"sync"
	"time"

	"github.com/yambrouter/yambrouter/internal/model"
)

// State represents circuit breaker state.
type State int

const (
	StateClosed State = iota
	StateHalfOpen
	StateOpen
)

// CircuitBreaker manages provider health, failure threshold, and cooldown.
type CircuitBreaker struct {
	mu          sync.RWMutex
	failures    map[string]int
	lastFailure map[string]time.Time
	cooldowns   map[string]time.Duration
	state       map[string]State
	// probing holds the providers whose half-open probe is already in flight.
	// Half-open exists to admit one request and learn from its outcome; without
	// this, every request waiting out the cooldown is let through at the same
	// instant, which is the burst the breaker was opened to stop.
	probing map[string]bool

	threshold int           // Consecutive failures before tripping (e.g. 3)
	cooldown  time.Duration // Default time before half-open probe (e.g. 30s)
}

// NewCircuitBreaker creates a circuit breaker instance.
func NewCircuitBreaker(threshold int, cooldown time.Duration) *CircuitBreaker {
	if threshold <= 0 {
		threshold = 3
	}
	if cooldown <= 0 {
		cooldown = 30 * time.Second
	}
	return &CircuitBreaker{
		failures:    make(map[string]int),
		lastFailure: make(map[string]time.Time),
		cooldowns:   make(map[string]time.Duration),
		state:       make(map[string]State),
		probing:     make(map[string]bool),
		threshold:   threshold,
		cooldown:    cooldown,
	}
}

func (s State) String() string {
	switch s {
	case StateClosed:
		return "closed"
	case StateHalfOpen:
		return "half_open"
	case StateOpen:
		return "open"
	default:
		return "closed"
	}
}

type CircuitBreakerSnapshotItem struct {
	ProviderID   string     `json:"provider_id"`
	ProviderName string     `json:"provider_name"`
	State        string     `json:"state"`
	Failures     int        `json:"failures"`
	LastFailure  *time.Time `json:"last_failure"`
	// Status mirrors the provider status ("active" | "disabled" | "circuit_broken"),
	// so the console can tell a suspended channel from a healthy one.
	Status string `json:"status"`
}

type CircuitBreakerSnapshot struct {
	Threshold       int                          `json:"threshold"`
	CooldownSeconds int                          `json:"cooldown_seconds"`
	Items           []CircuitBreakerSnapshotItem `json:"items"`
	// Retry is the retry budget the data plane runs with.
	Retry RetryPolicyView `json:"retry"`
}

// RetryPolicyView is the retry budget the data plane is actually running with,
// as seen by the console.
//
// The console used to offer an editable copy of this and report a successful
// save, but the values were never sent anywhere: the policy is fixed when the
// pipeline is built. Exposing the live values means the page can state what is
// really in force instead of a form that looks authoritative and is not.
type RetryPolicyView struct {
	// MaxAttempts is the total number of upstream attempts per request,
	// including the first.
	MaxAttempts int `json:"max_attempts"`
	// TotalTimeoutSeconds bounds the wall-clock time across all attempts.
	TotalTimeoutSeconds int `json:"total_timeout_seconds"`
	// BaseDelayMs is the initial backoff between attempts.
	BaseDelayMs int `json:"base_delay_ms"`
	// MaxDelayMs caps the backoff, including any Retry-After hint.
	MaxDelayMs int `json:"max_delay_ms"`
	// MaxRetryAfterSeconds caps how far an upstream Retry-After hint may
	// extend the wait.
	MaxRetryAfterSeconds int `json:"max_retry_after_seconds"`
	// RespectRetryAfter reports whether upstream backoff hints are honored.
	RespectRetryAfter bool `json:"respect_retry_after"`
}

func (cb *CircuitBreaker) Threshold() int {
	return cb.threshold
}

func (cb *CircuitBreaker) Cooldown() time.Duration {
	return cb.cooldown
}

func (cb *CircuitBreaker) Reset(providerID string) {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	delete(cb.failures, providerID)
	delete(cb.lastFailure, providerID)
	delete(cb.cooldowns, providerID)
	cb.state[providerID] = StateClosed
}

func (cb *CircuitBreaker) ResetAll() {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	cb.failures = make(map[string]int)
	cb.lastFailure = make(map[string]time.Time)
	cb.cooldowns = make(map[string]time.Duration)
	cb.state = make(map[string]State)
}

func (cb *CircuitBreaker) GetState(providerID string) (State, int, *time.Time) {
	cb.mu.RLock()
	defer cb.mu.RUnlock()
	st := cb.state[providerID]
	fails := cb.failures[providerID]
	var lf *time.Time
	if t, ok := cb.lastFailure[providerID]; ok && !t.IsZero() {
		lf = &t
	}
	if st == StateOpen && lf != nil && time.Since(*lf) > cb.cooldown {
		st = StateHalfOpen
	}
	return st, fails, lf
}

func (cb *CircuitBreaker) Snapshot(providers []model.Provider) CircuitBreakerSnapshot {
	cb.mu.RLock()
	defer cb.mu.RUnlock()

	items := make([]CircuitBreakerSnapshotItem, 0, len(providers))
	for _, p := range providers {
		st := cb.state[p.ID]
		fails := cb.failures[p.ID]
		var lf *time.Time
		if t, ok := cb.lastFailure[p.ID]; ok && !t.IsZero() {
			tCopy := t
			lf = &tCopy
		}
		if st == StateOpen && lf != nil && time.Since(*lf) > cb.cooldown {
			st = StateHalfOpen
		}
		items = append(items, CircuitBreakerSnapshotItem{
			ProviderID:   p.ID,
			ProviderName: p.Name,
			State:        st.String(),
			Failures:     fails,
			LastFailure:  lf,
			Status:       p.Status,
		})
	}
	return CircuitBreakerSnapshot{
		Threshold:       cb.threshold,
		CooldownSeconds: int(cb.cooldown.Seconds()),
		Items:           items,
	}
}

// getCooldown returns the effective cooldown duration for a provider.
func (cb *CircuitBreaker) getCooldown(providerID string) time.Duration {
	if cd, ok := cb.cooldowns[providerID]; ok && cd > 0 {
		return cd
	}
	return cb.cooldown
}

// Allow checks whether a request is permitted to target provider.
func (cb *CircuitBreaker) Allow(providerID string) bool {
	cb.mu.Lock()
	defer cb.mu.Unlock()

	st, ok := cb.state[providerID]
	if !ok || st == StateClosed {
		return true
	}

	if st == StateOpen {
		if time.Since(cb.lastFailure[providerID]) <= cb.getCooldown(providerID) {
			return false
		}
		// The cooldown has elapsed. Exactly one caller may become the probe;
		// the rest keep seeing an open circuit.
		if cb.probing[providerID] {
			return false
		}
		cb.probing[providerID] = true
		cb.state[providerID] = StateHalfOpen
		return true
	}

	// Half-open: the probe is already in flight, so the provider is not yet
	// known to be healthy.
	if cb.probing[providerID] {
		return false
	}
	cb.probing[providerID] = true
	return true
}

// RecordSuccess marks a successful execution, resetting failure counters.
func (cb *CircuitBreaker) RecordSuccess(providerID string) {
	cb.mu.Lock()
	defer cb.mu.Unlock()

	delete(cb.failures, providerID)
	delete(cb.cooldowns, providerID)
	delete(cb.probing, providerID)
	cb.state[providerID] = StateClosed
}

// RecordFailure records a failed execution (429/5xx/timeout) and trips if threshold reached.
func (cb *CircuitBreaker) RecordFailure(providerID string) {
	cb.RecordFailureWithCooldown(providerID, 0)
}

// RecordFailureWithCooldown records failure and optionally sets a custom cooldown (e.g. from Retry-After).
func (cb *CircuitBreaker) RecordFailureWithCooldown(providerID string, customCooldown time.Duration) {
	cb.mu.Lock()
	defer cb.mu.Unlock()

	cb.failures[providerID]++
	cb.lastFailure[providerID] = time.Now()
	// The probe has reported back, so its slot is free and the next cooldown
	// expiry can try again.
	delete(cb.probing, providerID)
	if customCooldown > 0 {
		cb.cooldowns[providerID] = customCooldown
	}

	if cb.failures[providerID] >= cb.threshold || customCooldown > 0 {
		cb.state[providerID] = StateOpen
	}
}

// IsOpen returns if the provider is currently tripped open.
func (cb *CircuitBreaker) IsOpen(providerID string) bool {
	cb.mu.RLock()
	defer cb.mu.RUnlock()
	cd := cb.getCooldown(providerID)
	return cb.state[providerID] == StateOpen && time.Since(cb.lastFailure[providerID]) <= cd
}
