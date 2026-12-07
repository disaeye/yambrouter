// Package trace records per-request execution spans without external
// dependencies.
//
// The project deliberately ships a dependency-free Prometheus surface rather
// than the OpenTelemetry SDK: full OTLP export would pull a gRPC and protobuf
// tree larger than every other dependency combined, which contradicts the
// single static binary the gateway promises.
//
// This package therefore records the spans the gateway already knows how to
// produce — one per request, one per routing attempt, one per protocol
// conversion — and keeps them in memory plus the existing audit trail. That
// answers the operational questions OTLP would ("which provider was slow",
// "which conversion ran", "where did the retry go") without the dependency.
//
// Honest limitation: this does NOT emit the OTLP wire protocol, so it cannot
// feed Jaeger or Tempo directly. Exporting to those needs an additional
// exporter behind a build tag; the span model here is shaped so that exporter
// can be added without changing the recording sites.
package trace

import (
	"sort"
	"sync"
	"time"
)

// SpanKind classifies what a span measures.
type SpanKind string

const (
	// KindRequest is the root span covering the whole client request.
	KindRequest SpanKind = "request"
	// KindAttempt is one upstream attempt against one provider. A request that
	// fails over produces several of these, which is how a retry chain becomes
	// visible.
	KindAttempt SpanKind = "attempt"
	// KindConvert is one protocol conversion (in-format to out-format).
	KindConvert SpanKind = "convert"
)

// Span is one timed interval with its attributes.
type Span struct {
	// TraceID groups every span belonging to one client request.
	TraceID string `json:"trace_id"`
	// SpanID identifies this span within the trace.
	SpanID string `json:"span_id"`
	// ParentID is the enclosing span, empty for the root.
	ParentID string `json:"parent_id,omitempty"`
	// Kind classifies the span.
	Kind SpanKind `json:"kind"`
	// Name is a short human label ("dispatch", "anthropic.messages->openai.chat").
	Name string `json:"name"`
	// Start is when the span began.
	Start time.Time `json:"start"`
	// DurationMs is the span's length in milliseconds.
	DurationMs int64 `json:"duration_ms"`
	// Provider and Model attribute an attempt to its target.
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model,omitempty"`
	// InFormat and OutFormat attribute a conversion.
	InFormat  string `json:"in_format,omitempty"`
	OutFormat string `json:"out_format,omitempty"`
	// StatusCode is the upstream HTTP status when applicable.
	StatusCode int `json:"status_code,omitempty"`
	// Error records a failure message; empty means the span succeeded.
	Error string `json:"error,omitempty"`
	// Attempt is the 1-based attempt number within its request.
	Attempt int `json:"attempt,omitempty"`
	// Losses counts conversion fields that could not be carried, which is the
	// project's central correctness signal.
	Losses int `json:"losses,omitempty"`
}

// Failed reports whether the span recorded an error.
func (s Span) Failed() bool { return s.Error != "" || s.StatusCode >= 400 }

// Recorder keeps recent spans in a bounded ring.
//
// Bounded on purpose: tracing must never be the reason the gateway runs out of
// memory, and the value of a span is concentrated in the recent past (the
// request someone is complaining about right now).
type Recorder struct {
	mu    sync.RWMutex
	spans []Span
	next  int
	size  int
	// total counts spans ever recorded, so a caller can tell "empty because
	// nothing happened" from "empty because the ring wrapped".
	total uint64
	// enabled allows tracing to be switched off without changing call sites.
	enabled bool
}

// DefaultCapacity is how many spans are retained.
const DefaultCapacity = 4096

// New builds a recorder retaining cap spans.
func New(cap int) *Recorder {
	if cap <= 0 {
		cap = DefaultCapacity
	}
	return &Recorder{spans: make([]Span, cap), enabled: true}
}

// SetEnabled turns recording on or off.
func (r *Recorder) SetEnabled(on bool) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.enabled = on
}

// Enabled reports whether recording is on.
func (r *Recorder) Enabled() bool {
	if r == nil {
		return false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.enabled
}

// Record stores a span.
func (r *Recorder) Record(s Span) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.enabled {
		return
	}
	r.spans[r.next] = s
	r.next = (r.next + 1) % len(r.spans)
	if r.size < len(r.spans) {
		r.size++
	}
	r.total++
}

// Recent returns up to limit spans, newest first.
func (r *Recorder) Recent(limit int) []Span {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.recentLocked(limit, "")
}

// ByTrace returns every retained span for one trace, oldest first, which is the
// order a waterfall view needs.
func (r *Recorder) ByTrace(traceID string) []Span {
	if r == nil || traceID == "" {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Span, 0, 4)
	for i := 0; i < r.size; i++ {
		idx := (r.next - r.size + i + len(r.spans)) % len(r.spans)
		if r.spans[idx].TraceID == traceID {
			out = append(out, r.spans[idx])
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Start.Before(out[j].Start) })
	return out
}

// recentLocked collects the newest spans, optionally filtered by kind.
func (r *Recorder) recentLocked(limit int, kind SpanKind) []Span {
	if limit <= 0 || limit > r.size {
		limit = r.size
	}
	out := make([]Span, 0, limit)
	for i := 0; i < r.size && len(out) < limit; i++ {
		idx := (r.next - 1 - i + len(r.spans)*2) % len(r.spans)
		s := r.spans[idx]
		if kind != "" && s.Kind != kind {
			continue
		}
		out = append(out, s)
	}
	return out
}

// Stats summarizes recorded spans for a status view.
type Stats struct {
	// Retained is how many spans the ring currently holds.
	Retained int `json:"retained"`
	// Capacity is the ring size.
	Capacity int `json:"capacity"`
	// Total is every span ever recorded.
	Total uint64 `json:"total"`
	// Attempts and Conversions count spans by kind.
	Attempts    int `json:"attempts"`
	Conversions int `json:"conversions"`
	// FailedAttempts counts attempts that errored, which is the retry signal.
	FailedAttempts int `json:"failed_attempts"`
	// SlowestAttemptMs is the worst observed attempt latency.
	SlowestAttemptMs int64 `json:"slowest_attempt_ms"`
}

// Stats computes a summary of retained spans.
func (r *Recorder) Stats() Stats {
	if r == nil {
		return Stats{}
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	st := Stats{Retained: r.size, Capacity: len(r.spans), Total: r.total}
	for i := 0; i < r.size; i++ {
		s := r.spans[i]
		switch s.Kind {
		case KindAttempt:
			st.Attempts++
			if s.Failed() {
				st.FailedAttempts++
			}
			if s.DurationMs > st.SlowestAttemptMs {
				st.SlowestAttemptMs = s.DurationMs
			}
		case KindConvert:
			st.Conversions++
		}
	}
	return st
}

// Summary is the recent-window aggregate the admin API serves.
type Summary struct {
	Requests    int     `json:"requests"`
	Failures    int     `json:"failures"`
	AvgMs       float64 `json:"avg_ms"`
	P95Ms       int64   `json:"p95_ms"`
	SlowestMs   int64   `json:"slowest_ms"`
	TotalLosses int     `json:"total_losses"`
}

// Summarize aggregates the most recent limit request spans.
func (r *Recorder) Summarize(limit int) Summary {
	spans := r.recentLocked(limit, KindRequest)
	if len(spans) == 0 {
		return Summary{}
	}
	var sum int64
	var durs []int64
	var s Summary
	for _, sp := range spans {
		s.Requests++
		if sp.Failed() {
			s.Failures++
		}
		sum += sp.DurationMs
		durs = append(durs, sp.DurationMs)
		s.TotalLosses += sp.Losses
		if sp.DurationMs > s.SlowestMs {
			s.SlowestMs = sp.DurationMs
		}
	}
	s.AvgMs = float64(sum) / float64(len(spans))
	sort.Slice(durs, func(i, j int) bool { return durs[i] < durs[j] })
	// Nearest-rank percentile: the smallest value at or above the 95th.
	idx := (95*len(durs) + 99) / 100
	if idx > 0 {
		idx--
	}
	if idx >= len(durs) {
		idx = len(durs) - 1
	}
	s.P95Ms = durs[idx]
	return s
}

// Reset clears all retained spans. Used by tests and by an operator who wants a
// clean observation window.
func (r *Recorder) Reset() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range r.spans {
		r.spans[i] = Span{}
	}
	r.next = 0
	r.size = 0
}
