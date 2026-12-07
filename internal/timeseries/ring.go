// Package timeseries keeps short-horizon request metrics in memory so the
// dashboard can show real rates and percentiles.
//
// The overview previously summed the audit table, which meant the numbers were
// lifetime totals that dropped whenever old rows were pruned, and there was no
// way to ask "what is happening right now". A ring of one-minute buckets keeps
// the recent window cheap to compute and independent of log retention.
package timeseries

import (
	"sort"
	"sync"
	"time"
)

// BucketSeconds is the resolution of each ring slot.
const BucketSeconds = 60

// DefaultBuckets is the number of one-minute slots retained (24 hours).
const DefaultBuckets = 24 * 60

// Sample is one completed request.
type Sample struct {
	At           time.Time
	PromptTokens int
	OutputTokens int
	CachedTokens int
	LatencyMs    int64
	StatusCode   int
	Provider     string
	Model        string
	APIFormat    string
}

// bucket aggregates one minute of traffic.
type bucket struct {
	start        time.Time
	requests     int64
	errors       int64
	promptTokens int64
	outputTokens int64
	cachedTokens int64
	latencySumMs int64
	latencyCount int64
	// latencyMs holds the raw latencies for percentile computation. Bounded by
	// maxSamplesPerBucket; beyond that the percentile is estimated from the
	// retained sample.
	latencyMs []int64
	// byProvider and byModel count requests per dimension.
	byProvider map[string]int64
	byModel    map[string]int64
}

// maxSamplesPerBucket bounds the memory a single minute can hold. Streaming
// gateways can serve a very large number of small requests per minute.
const maxSamplesPerBucket = 4096

func (b *bucket) reset(start time.Time) {
	b.start = start
	b.requests = 0
	b.errors = 0
	b.promptTokens = 0
	b.outputTokens = 0
	b.cachedTokens = 0
	b.latencySumMs = 0
	b.latencyCount = 0
	if b.latencyMs != nil {
		b.latencyMs = b.latencyMs[:0]
	}
	b.byProvider = nil
	b.byModel = nil
}

func (b *bucket) isEmpty() bool { return b.requests == 0 }

// Ring keeps a rolling window of per-minute aggregates.
type Ring struct {
	mu      sync.Mutex
	buckets []bucket
	size    int
	now     func() time.Time

	// processStart anchors the uptime calculation.
	processStart time.Time
}

// New builds a ring retaining the given number of one-minute buckets.
func New(size int) *Ring {
	if size <= 0 {
		size = DefaultBuckets
	}
	now := time.Now()
	r := &Ring{
		buckets:      make([]bucket, size),
		size:         size,
		now:          time.Now,
		processStart: now,
	}
	for i := range r.buckets {
		r.buckets[i].reset(truncateToMinute(now))
	}
	return r
}

// SetClock replaces the time source, for tests.
func (r *Ring) SetClock(fn func() time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.now = fn
}

// truncateToMinute rounds a time down to its minute.
func truncateToMinute(t time.Time) time.Time {
	return t.Truncate(time.Duration(BucketSeconds) * time.Second)
}

// Record folds one completed request into the ring.
func (r *Ring) Record(s Sample) {
	r.mu.Lock()
	defer r.mu.Unlock()

	b := r.bucketFor(s.At)
	b.requests++
	if s.StatusCode >= 400 {
		b.errors++
	}
	b.promptTokens += int64(s.PromptTokens)
	b.outputTokens += int64(s.OutputTokens)
	b.cachedTokens += int64(s.CachedTokens)
	b.latencySumMs += s.LatencyMs
	b.latencyCount++
	if len(b.latencyMs) < maxSamplesPerBucket {
		b.latencyMs = append(b.latencyMs, s.LatencyMs)
	}
	if s.Provider != "" {
		if b.byProvider == nil {
			b.byProvider = map[string]int64{}
		}
		b.byProvider[s.Provider]++
	}
	if s.Model != "" {
		if b.byModel == nil {
			b.byModel = map[string]int64{}
		}
		b.byModel[s.Model]++
	}
}

// bucketFor returns the bucket for a timestamp, recycling it if it belongs to a
// different minute. The ring is indexed by minute so a stale slot is detected
// by comparing its start time.
func (r *Ring) bucketFor(at time.Time) *bucket {
	start := truncateToMinute(at)
	idx := int(start.Unix()/BucketSeconds) % r.size
	if idx < 0 {
		idx += r.size
	}
	b := &r.buckets[idx]
	if !b.start.Equal(start) {
		b.reset(start)
	}
	return b
}

// Window aggregates the last n minutes.
type Window struct {
	// Minutes is the window length.
	Minutes int `json:"minutes"`
	// Requests, Errors and error rate.
	Requests  int64   `json:"requests"`
	Errors    int64   `json:"errors"`
	ErrorRate float64 `json:"error_rate"`
	// QPS is the average requests per second over the window.
	QPS float64 `json:"qps"`
	// PromptTokens, OutputTokens and CachedTokens over the window.
	PromptTokens int64 `json:"prompt_tokens"`
	OutputTokens int64 `json:"output_tokens"`
	CachedTokens int64 `json:"cached_tokens"`
	// TokensPerSecond is the average total token throughput.
	TokensPerSecond float64 `json:"tokens_per_second"`
	// CacheHitRatio is cached input tokens over prompt tokens.
	CacheHitRatio float64 `json:"cache_hit_ratio"`
	// Latency percentiles in milliseconds.
	P50Ms int64 `json:"p50_ms"`
	P95Ms int64 `json:"p95_ms"`
	P99Ms int64 `json:"p99_ms"`
	AvgMs int64 `json:"avg_ms"`
	MaxMs int64 `json:"max_ms"`
	// PerProvider and PerModel count requests in the window.
	PerProvider map[string]int64 `json:"per_provider,omitempty"`
	PerModel    map[string]int64 `json:"per_model,omitempty"`
}

// SeriesPoint is one minute of the trend series.
type SeriesPoint struct {
	At           time.Time `json:"at"`
	Requests     int64     `json:"requests"`
	Errors       int64     `json:"errors"`
	PromptTokens int64     `json:"prompt_tokens"`
	OutputTokens int64     `json:"output_tokens"`
	AvgMs        int64     `json:"avg_ms"`
}

// Aggregate summarizes the last n minutes.
func (r *Ring) Aggregate(minutes int) Window {
	if minutes <= 0 {
		minutes = 60
	}
	if minutes > r.size {
		minutes = r.size
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	now := r.now()
	cutoff := truncateToMinute(now).Add(-time.Duration(minutes-1) * time.Minute)

	w := Window{
		Minutes:     minutes,
		PerProvider: map[string]int64{},
		PerModel:    map[string]int64{},
	}
	var latencies []int64

	for i := range r.buckets {
		b := &r.buckets[i]
		if b.isEmpty() || b.start.Before(cutoff) {
			continue
		}
		w.Requests += b.requests
		w.Errors += b.errors
		w.PromptTokens += b.promptTokens
		w.OutputTokens += b.outputTokens
		w.CachedTokens += b.cachedTokens
		latencies = append(latencies, b.latencyMs...)
		for k, v := range b.byProvider {
			w.PerProvider[k] += v
		}
		for k, v := range b.byModel {
			w.PerModel[k] += v
		}
	}

	if w.Requests > 0 {
		w.ErrorRate = float64(w.Errors) / float64(w.Requests)
	}
	seconds := float64(minutes * BucketSeconds)
	if seconds > 0 {
		w.QPS = float64(w.Requests) / seconds
		w.TokensPerSecond = float64(w.PromptTokens+w.OutputTokens) / seconds
	}
	if w.PromptTokens > 0 {
		w.CacheHitRatio = float64(w.CachedTokens) / float64(w.PromptTokens)
	}
	if len(latencies) > 0 {
		sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
		w.P50Ms = percentile(latencies, 50)
		w.P95Ms = percentile(latencies, 95)
		w.P99Ms = percentile(latencies, 99)
		var sum int64
		for _, l := range latencies {
			sum += l
		}
		w.AvgMs = sum / int64(len(latencies))
		w.MaxMs = latencies[len(latencies)-1]
	}
	if len(w.PerProvider) == 0 {
		w.PerProvider = nil
	}
	if len(w.PerModel) == 0 {
		w.PerModel = nil
	}
	return w
}

// Series returns per-minute points for the last n minutes, oldest first.
func (r *Ring) Series(minutes int) []SeriesPoint {
	if minutes <= 0 {
		minutes = 60
	}
	if minutes > r.size {
		minutes = r.size
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	now := r.now()
	end := truncateToMinute(now)
	out := make([]SeriesPoint, 0, minutes)

	for i := minutes - 1; i >= 0; i-- {
		at := end.Add(-time.Duration(i) * time.Minute)
		point := SeriesPoint{At: at}

		idx := int(at.Unix()/BucketSeconds) % r.size
		if idx < 0 {
			idx += r.size
		}
		b := &r.buckets[idx]
		if b.start.Equal(at) && !b.isEmpty() {
			point.Requests = b.requests
			point.Errors = b.errors
			point.PromptTokens = b.promptTokens
			point.OutputTokens = b.outputTokens
			if b.latencyCount > 0 {
				point.AvgMs = b.latencySumMs / b.latencyCount
			}
		}
		out = append(out, point)
	}
	return out
}

// percentile returns the p-th percentile of a sorted slice using the
// nearest-rank definition: the smallest value whose rank covers p% of the
// samples. For 1..100 the p50 is 50, the p95 is 95 and the p99 is 99.
func percentile(sorted []int64, p int) int64 {
	n := len(sorted)
	if n == 0 {
		return 0
	}
	if p <= 0 {
		return sorted[0]
	}
	if p >= 100 {
		return sorted[n-1]
	}
	// ceil(p/100 * n) in integer arithmetic, clamped to a valid index.
	rank := (p*n + 99) / 100
	if rank < 1 {
		rank = 1
	}
	if rank > n {
		rank = n
	}
	return sorted[rank-1]
}

// Uptime returns how long the process has been running.
func (r *Ring) Uptime() time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.now().Sub(r.processStart)
}
