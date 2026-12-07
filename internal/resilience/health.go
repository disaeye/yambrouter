package resilience

import (
	"context"
	"sync"
	"time"
)

// HealthState is a provider's observed health.
type HealthState string

const (
	// HealthUnknown means the provider has not been probed yet.
	HealthUnknown HealthState = "unknown"
	// HealthHealthy means the last probe succeeded.
	HealthHealthy HealthState = "healthy"
	// HealthDegraded means probes are succeeding intermittently.
	HealthDegraded HealthState = "degraded"
	// HealthUnhealthy means consecutive probes failed.
	HealthUnhealthy HealthState = "unhealthy"
)

// HealthRecord is the probe history for one provider.
type HealthRecord struct {
	ProviderID string      `json:"provider_id"`
	State      HealthState `json:"state"`
	// LastProbeAt is when the provider was last probed.
	LastProbeAt *time.Time `json:"last_probe_at,omitempty"`
	// LastSuccessAt is the last successful probe.
	LastSuccessAt *time.Time `json:"last_success_at,omitempty"`
	// LastLatencyMs is the most recent successful probe latency.
	LastLatencyMs int64 `json:"last_latency_ms"`
	// ConsecutiveFailures counts failures since the last success.
	ConsecutiveFailures int `json:"consecutive_failures"`
	// ConsecutiveSuccesses counts successes since the last failure.
	ConsecutiveSuccesses int `json:"consecutive_successes"`
	// TotalProbes and TotalFailures give a coarse reliability signal.
	TotalProbes   int64 `json:"total_probes"`
	TotalFailures int64 `json:"total_failures"`
	// LastError is the most recent probe error.
	LastError string `json:"last_error,omitempty"`
}

// HealthTracker records probe outcomes per provider.
//
// It exists so the gateway can answer "is this channel actually working?"
// without waiting for a user request to fail, and so a provider that recovers
// on its own is returned to the candidate pool automatically.
type HealthTracker struct {
	mu      sync.RWMutex
	records map[string]*HealthRecord
	// history keeps the last probes per provider so the channel detail page
	// can show what happened rather than only the latest state.
	history map[string][]HealthRecord

	// DegradedAfterFailures is the consecutive-failure count that marks a
	// provider degraded.
	DegradedAfterFailures int
	// UnhealthyAfterFailures is the count that marks it unhealthy.
	UnhealthyAfterFailures int
	// HealthyAfterSuccesses is the success streak that clears a failure state.
	HealthyAfterSuccesses int
}

// NewHealthTracker builds a tracker with the default thresholds.
func NewHealthTracker() *HealthTracker {
	return &HealthTracker{
		records:                map[string]*HealthRecord{},
		history:                map[string][]HealthRecord{},
		DegradedAfterFailures:  1,
		UnhealthyAfterFailures: 3,
		HealthyAfterSuccesses:  2,
	}
}

// RecordSuccess folds a successful probe into the provider's history.
func (h *HealthTracker) RecordSuccess(providerID string, latencyMs int64, at time.Time) {
	if providerID == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()

	r := h.record(providerID)
	r.TotalProbes++
	r.ConsecutiveFailures = 0
	r.ConsecutiveSuccesses++
	r.LastProbeAt = timePtr(at)
	r.LastSuccessAt = timePtr(at)
	r.LastLatencyMs = latencyMs
	r.LastError = ""

	switch {
	case r.ConsecutiveSuccesses >= h.HealthyAfterSuccesses:
		r.State = HealthHealthy
	default:
		// A single success after failures is progress but not yet health.
		if r.State == HealthUnknown {
			r.State = HealthHealthy
		} else {
			r.State = HealthDegraded
		}
	}
	h.recordHistoryLocked(providerID, r)
}

// RecordFailure folds a failed probe into the provider's history.
func (h *HealthTracker) RecordFailure(providerID, errMsg string, at time.Time) {
	if providerID == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()

	r := h.record(providerID)
	r.TotalProbes++
	r.TotalFailures++
	r.ConsecutiveSuccesses = 0
	r.ConsecutiveFailures++
	r.LastProbeAt = timePtr(at)
	r.LastError = errMsg

	switch {
	case r.ConsecutiveFailures >= h.UnhealthyAfterFailures:
		r.State = HealthUnhealthy
	case r.ConsecutiveFailures >= h.DegradedAfterFailures:
		r.State = HealthDegraded
	default:
		r.State = HealthUnknown
	}
	h.recordHistoryLocked(providerID, r)
}

// recordHistoryLocked appends a bounded snapshot. The caller holds the lock.
func (h *HealthTracker) recordHistoryLocked(providerID string, record *HealthRecord) {
	snap := *record
	h.history[providerID] = append(h.history[providerID], snap)
	if len(h.history[providerID]) > 20 {
		h.history[providerID] = h.history[providerID][len(h.history[providerID])-20:]
	}
}

// History returns the last probes for a provider, oldest first.
func (h *HealthTracker) History(providerID string) []HealthRecord {
	h.mu.RLock()
	defer h.mu.RUnlock()
	items := h.history[providerID]
	out := make([]HealthRecord, len(items))
	copy(out, items)
	return out
}

// Get returns a copy of a provider's health record.
func (h *HealthTracker) Get(providerID string) (HealthRecord, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	r, ok := h.records[providerID]
	if !ok {
		return HealthRecord{}, false
	}
	return *r, true
}

// State returns a provider's health state, defaulting to unknown.
func (h *HealthTracker) State(providerID string) HealthState {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if r, ok := h.records[providerID]; ok {
		return r.State
	}
	return HealthUnknown
}

// Snapshot returns every record, for the admin API.
func (h *HealthTracker) Snapshot() []HealthRecord {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make([]HealthRecord, 0, len(h.records))
	for _, r := range h.records {
		out = append(out, *r)
	}
	return out
}

// Forget drops a provider's history, used when it is deleted.
func (h *HealthTracker) Forget(providerID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.records, providerID)
}

func (h *HealthTracker) record(providerID string) *HealthRecord {
	r, ok := h.records[providerID]
	if !ok {
		r = &HealthRecord{ProviderID: providerID, State: HealthUnknown}
		h.records[providerID] = r
	}
	return r
}

func timePtr(t time.Time) *time.Time { return &t }

// ProbeFunc performs one health probe for a provider and returns its latency.
type ProbeFunc func(providerID string) (latencyMs int64, err error)

// ProbeTarget is one provider to probe.
type ProbeTarget struct {
	ID string
}

// Prober periodically probes providers and records the outcomes.
//
// This is what turns the documented "self-healing" behavior into reality: the
// circuit breaker's half-open recovery only happens if something actually
// probes, and without a prober a failed provider stays failed until a user
// request happens to hit it.
type Prober struct {
	health   *HealthTracker
	probe    ProbeFunc
	targets  func() []ProbeTarget
	interval time.Duration
	timeout  time.Duration
	workers  int

	// onStateChange is called when a provider's health state transitions, so
	// the circuit breaker can be reconciled with the probe result.
	onStateChange func(providerID string, state HealthState)
}

// ProberConfig configures the prober.
type ProberConfig struct {
	// Interval is the delay between probe rounds.
	Interval time.Duration
	// Timeout bounds a single probe.
	Timeout time.Duration
	// Workers is the probe concurrency.
	Workers int
	// OnStateChange observes health transitions.
	OnStateChange func(providerID string, state HealthState)
}

// NewProber builds a prober. The caller owns the loop lifetime via Run's
// context.
func NewProber(
	health *HealthTracker,
	probe ProbeFunc,
	targets func() []ProbeTarget,
	cfg ProberConfig,
) *Prober {
	if cfg.Interval <= 0 {
		cfg.Interval = 30 * time.Second
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 10 * time.Second
	}
	if cfg.Workers <= 0 {
		cfg.Workers = 4
	}
	return &Prober{
		health:        health,
		probe:         probe,
		targets:       targets,
		interval:      cfg.Interval,
		timeout:       cfg.Timeout,
		workers:       cfg.Workers,
		onStateChange: cfg.OnStateChange,
	}
}

// Run probes until the context is cancelled. It performs one round immediately
// so a restart does not leave providers unprobed for a full interval.
func (p *Prober) Run(ctx context.Context) {
	p.ProbeOnce(ctx)

	ticker := time.NewTicker(p.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			p.ProbeOnce(ctx)
		}
	}
}

// ProbeOnce runs one probe round.
func (p *Prober) ProbeOnce(ctx context.Context) {
	if p.targets == nil || p.probe == nil {
		return
	}
	targets := p.targets()
	if len(targets) == 0 {
		return
	}

	sem := make(chan struct{}, p.workers)
	var wg sync.WaitGroup
	for _, t := range targets {
		select {
		case <-ctx.Done():
			wg.Wait()
			return
		default:
		}

		wg.Add(1)
		sem <- struct{}{}
		go func(target ProbeTarget) {
			defer wg.Done()
			defer func() { <-sem }()
			p.probeOne(ctx, target)
		}(t)
	}
	wg.Wait()
}

// probeOne probes a single provider and records the outcome.
func (p *Prober) probeOne(ctx context.Context, target ProbeTarget) {
	probeCtx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()

	before := p.health.State(target.ID)

	type result struct {
		latency int64
		err     error
	}
	done := make(chan result, 1)
	go func() {
		latency, err := p.probe(target.ID)
		done <- result{latency: latency, err: err}
	}()

	var res result
	select {
	case res = <-done:
	case <-probeCtx.Done():
		res = result{err: probeCtx.Err()}
	}

	if res.err != nil {
		p.health.RecordFailure(target.ID, res.err.Error(), time.Now())
	} else {
		p.health.RecordSuccess(target.ID, res.latency, time.Now())
	}

	after := p.health.State(target.ID)
	if before != after && p.onStateChange != nil {
		p.onStateChange(target.ID, after)
	}
}
