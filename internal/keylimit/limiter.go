// Package keylimit enforces per-API-key usage limits.
//
// The gateway previously enforced only a lifetime token quota. Per-key rate,
// concurrency and windowed-budget limits live here so the request path can
// check them cheaply in memory, with the durable ledger remaining the source of
// truth for settled usage.
package keylimit

import (
	"sync"
	"time"
)

// Limits describes one key's limits. A zero value means "no limit" for that
// dimension.
type Limits struct {
	// RPM caps requests per rolling minute.
	RPM int
	// TPM caps tokens per rolling minute.
	TPM int
	// Concurrency caps simultaneous in-flight requests.
	Concurrency int
	// BudgetTokens caps usage within BudgetWindow.
	BudgetTokens int64
	// BudgetWindow is the rolling window for BudgetTokens. Zero defaults to
	// 24 hours when BudgetTokens is set.
	BudgetWindow time.Duration
}

// Decision is the outcome of a limit check.
type Decision struct {
	// Allowed reports whether the request may proceed.
	Allowed bool
	// Reason explains a refusal.
	Reason string
	// RetryAfter suggests how long to wait before retrying.
	RetryAfter time.Duration
	// Dimension names the limit that refused the request.
	Dimension string
}

// requestRecord is one accepted request for rate accounting.
type requestRecord struct {
	at     time.Time
	tokens int64
}

// keyState is the live accounting for one key.
type keyState struct {
	requests    []requestRecord
	inflight    int
	windowSpend []spendRecord
	// budgetWindow is the window the last Acquire saw for this key. Settlement
	// and the bulk observation need it to age out windowSpend, and neither
	// runs with the key's Limits in hand.
	budgetWindow time.Duration
}

// spendRecord is a settled usage entry for windowed budgeting.
type spendRecord struct {
	at     time.Time
	tokens int64
}

// Limiter enforces per-key limits in memory.
//
// In-memory accounting is what makes the checks cheap enough for the hot path.
// The durable ledger still records every settled token, so a restart loses only
// the rolling-window position, never the lifetime totals.
type Limiter struct {
	mu    sync.Mutex
	state map[string]*keyState

	// now allows tests to control time.
	now func() time.Time
}

// New builds a limiter.
func New() *Limiter {
	return &Limiter{state: map[string]*keyState{}, now: time.Now}
}

// SetClock replaces the time source, for tests.
func (l *Limiter) SetClock(fn func() time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.now = fn
}

// Acquire checks the limits and, on success, records the request and takes a
// concurrency slot. A successful call must be paired with Release.
//
// estimatedTokens participates in the TPM and budget checks before the request
// runs, so a burst cannot overshoot the limit by a full request's worth.
func (l *Limiter) Acquire(keyID string, lim Limits, estimatedTokens int64) Decision {
	if keyID == "" {
		return Decision{Allowed: true}
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()
	st := l.state[keyID]
	if st == nil {
		st = &keyState{}
		l.state[keyID] = st
	}
	// Both record sets are aged unconditionally. They grow on every request and
	// every settlement, while the checks that used to trim them only ran when a
	// rate limit or a budget was configured — so the keys with no limits at
	// all, which are the common case, kept two slices for the whole lifetime
	// of the process.
	st.requests = pruneRequests(st.requests, now.Add(-time.Minute))
	st.budgetWindow = budgetWindow(lim)
	st.windowSpend = pruneSpend(st.windowSpend, now.Add(-st.budgetWindow))

	// Concurrency: refuse rather than queue, so the caller can decide.
	if lim.Concurrency > 0 && st.inflight >= lim.Concurrency {
		return Decision{
			Allowed:    false,
			Dimension:  "concurrency",
			Reason:     "key concurrency limit reached",
			RetryAfter: time.Second,
		}
	}

	// Requests per minute.
	if lim.RPM > 0 {
		if len(st.requests) >= lim.RPM {
			oldest := st.requests[0].at
			return Decision{
				Allowed:    false,
				Dimension:  "rpm",
				Reason:     "key request rate limit reached",
				RetryAfter: time.Until(oldest.Add(time.Minute)),
			}
		}
	}

	// Tokens per minute.
	if lim.TPM > 0 {
		var used int64
		for _, r := range st.requests {
			used += r.tokens
		}
		if used+estimatedTokens > int64(lim.TPM) {
			return Decision{
				Allowed:    false,
				Dimension:  "tpm",
				Reason:     "key token rate limit reached",
				RetryAfter: time.Minute,
			}
		}
	}

	// Windowed budget.
	window := st.budgetWindow
	if lim.BudgetTokens > 0 {
		var spent int64
		for _, s := range st.windowSpend {
			spent += s.tokens
		}
		if spent+estimatedTokens > lim.BudgetTokens {
			return Decision{
				Allowed:    false,
				Dimension:  "budget",
				Reason:     "key budget exhausted for the current window",
				RetryAfter: time.Until(st.windowSpend[0].at.Add(window)),
			}
		}
	}

	// Accepted: record the request and hold a concurrency slot.
	st.inflight++
	st.requests = append(st.requests, requestRecord{at: now, tokens: estimatedTokens})
	return Decision{Allowed: true}
}

// Release frees a concurrency slot taken by Acquire.
func (l *Limiter) Release(keyID string) {
	if keyID == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	st := l.state[keyID]
	if st == nil {
		return
	}
	if st.inflight > 0 {
		st.inflight--
	}
}

// Settle records actual token usage against the key's windows, replacing the
// estimate used at Acquire time.
func (l *Limiter) Settle(keyID string, actualTokens int64) {
	if keyID == "" || actualTokens <= 0 {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	st := l.state[keyID]
	if st == nil {
		st = &keyState{}
		l.state[keyID] = st
	}
	now := l.now()
	// A settled request appends here for every key, so the window has to be
	// enforced on the way in as well: the budget check only prunes for keys
	// that actually have a budget, and a key without one would otherwise
	// accumulate its whole lifetime of spend.
	window := st.budgetWindow
	if window <= 0 {
		window = 24 * time.Hour
	}
	st.windowSpend = pruneSpend(st.windowSpend, now.Add(-window))
	st.windowSpend = append(st.windowSpend, spendRecord{at: now, tokens: actualTokens})
}

// Inflight returns the current in-flight count for a key.
func (l *Limiter) Inflight(keyID string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	if st := l.state[keyID]; st != nil {
		return st.inflight
	}
	return 0
}

// Snapshot reports live usage for observability.
type Snapshot struct {
	KeyID        string `json:"key_id"`
	Inflight     int    `json:"inflight"`
	RequestsUsed int    `json:"requests_used"`
	TokensUsed   int64  `json:"tokens_used"`
	WindowTokens int64  `json:"window_tokens"`
}

// Observe returns the live usage for a key.
func (l *Limiter) Observe(keyID string, lim Limits) Snapshot {
	l.mu.Lock()
	defer l.mu.Unlock()

	snap := Snapshot{KeyID: keyID}
	st := l.state[keyID]
	if st == nil {
		return snap
	}
	now := l.now()
	st.requests = pruneRequests(st.requests, now.Add(-time.Minute))
	st.windowSpend = pruneSpend(st.windowSpend, now.Add(-budgetWindow(lim)))
	snap.Inflight = st.inflight
	snap.RequestsUsed = len(st.requests)
	for _, r := range st.requests {
		snap.TokensUsed += r.tokens
	}

	for _, s := range st.windowSpend {
		snap.WindowTokens += s.tokens
	}
	return snap
}

// ObserveAll returns the live usage of every tracked key.
func (l *Limiter) ObserveAll() []Snapshot {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()
	out := make([]Snapshot, 0, len(l.state))
	for id, st := range l.state {
		snap := Snapshot{KeyID: id, Inflight: st.inflight}
		st.requests = pruneRequests(st.requests, now.Add(-time.Minute))
		st.windowSpend = pruneSpend(st.windowSpend, now.Add(-st.budgetWindow))
		snap.RequestsUsed = len(st.requests)
		for _, r := range st.requests {
			snap.TokensUsed += r.tokens
		}
		for _, s := range st.windowSpend {
			snap.WindowTokens += s.tokens
		}
		out = append(out, snap)
	}
	return out
}

// Reset drops all live accounting, used when configuration is replaced
// wholesale and the in-memory state no longer corresponds to stored keys.
func (l *Limiter) Reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.state = map[string]*keyState{}
}

// Forget drops a key's accounting, used when the key is deleted.
func (l *Limiter) Forget(keyID string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.state, keyID)
}

// budgetWindow resolves the rolling window for BudgetTokens, defaulting to a
// day when a key sets no window.
func budgetWindow(lim Limits) time.Duration {
	if lim.BudgetWindow <= 0 {
		return 24 * time.Hour
	}
	return lim.BudgetWindow
}

// pruneRequests drops records at or before the cutoff.
func pruneRequests(in []requestRecord, cutoff time.Time) []requestRecord {
	i := 0
	for i < len(in) && in[i].at.Before(cutoff) {
		i++
	}
	if i == 0 {
		return in
	}
	// Re-slice in place to avoid reallocating on every request.
	return append(in[:0:0], in[i:]...)
}

// pruneSpend drops entries at or before the cutoff.
func pruneSpend(in []spendRecord, cutoff time.Time) []spendRecord {
	i := 0
	for i < len(in) && in[i].at.Before(cutoff) {
		i++
	}
	if i == 0 {
		return in
	}
	return append(in[:0:0], in[i:]...)
}
