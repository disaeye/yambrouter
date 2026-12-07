package timeseries

import (
	"testing"
	"time"
)

func newTestRing() (*Ring, *time.Time) {
	now := time.Date(2025, 6, 1, 12, 0, 30, 0, time.UTC)
	r := New(60)
	r.SetClock(func() time.Time { return now })
	return r, &now
}

// TestAggregateCountsRequests covers the basic rollup.
func TestAggregateCountsRequests(t *testing.T) {
	r, now := newTestRing()

	for i := 0; i < 10; i++ {
		r.Record(Sample{
			At: *now, PromptTokens: 100, OutputTokens: 50, CachedTokens: 20,
			LatencyMs: 200, StatusCode: 200, Provider: "p1", Model: "m1",
		})
	}

	w := r.Aggregate(60)
	if w.Requests != 10 {
		t.Fatalf("requests: %d", w.Requests)
	}
	if w.PromptTokens != 1000 || w.OutputTokens != 500 {
		t.Fatalf("tokens: %+v", w)
	}
	if w.CachedTokens != 200 {
		t.Fatalf("cached: %d", w.CachedTokens)
	}
	if w.CacheHitRatio != 0.2 {
		t.Fatalf("cache ratio: %f", w.CacheHitRatio)
	}
	if w.PerProvider["p1"] != 10 || w.PerModel["m1"] != 10 {
		t.Fatalf("breakdown: %+v %+v", w.PerProvider, w.PerModel)
	}
}

// TestPercentilesAreComputed is the reason this package exists: the dashboard
// had no latency distribution because the overview only held running totals.
func TestPercentilesAreComputed(t *testing.T) {
	r, now := newTestRing()

	// Latencies 1..100 ms.
	for i := 1; i <= 100; i++ {
		r.Record(Sample{At: *now, LatencyMs: int64(i), StatusCode: 200})
	}

	w := r.Aggregate(60)
	if w.P50Ms != 50 {
		t.Errorf("p50: %d", w.P50Ms)
	}
	if w.P95Ms != 95 {
		t.Errorf("p95: %d", w.P95Ms)
	}
	if w.P99Ms != 99 {
		t.Errorf("p99: %d", w.P99Ms)
	}
	if w.MaxMs != 100 {
		t.Errorf("max: %d", w.MaxMs)
	}
	if w.AvgMs != 50 {
		t.Errorf("avg: %d", w.AvgMs)
	}
}

// TestWindowExcludesOldBuckets verifies the window boundary.
func TestWindowExcludesOldBuckets(t *testing.T) {
	r, now := newTestRing()

	// An old request ten minutes ago.
	r.Record(Sample{At: now.Add(-10 * time.Minute), LatencyMs: 100, StatusCode: 200})
	// And a recent one.
	r.Record(Sample{At: *now, LatencyMs: 100, StatusCode: 200})

	if w := r.Aggregate(5); w.Requests != 1 {
		t.Fatalf("a 5-minute window should see only the recent request, got %d", w.Requests)
	}
	if w := r.Aggregate(30); w.Requests != 2 {
		t.Fatalf("a 30-minute window should see both, got %d", w.Requests)
	}
}

// TestQPSAndThroughput covers the derived rates.
func TestQPSAndThroughput(t *testing.T) {
	r, now := newTestRing()

	// 600 requests in one minute is 10 per second.
	for i := 0; i < 600; i++ {
		r.Record(Sample{At: *now, PromptTokens: 10, OutputTokens: 10, LatencyMs: 50, StatusCode: 200})
	}

	w := r.Aggregate(1)
	if w.QPS < 9.9 || w.QPS > 10.1 {
		t.Fatalf("qps: %f", w.QPS)
	}
	// 12000 tokens over 60s = 200/s.
	if w.TokensPerSecond < 199 || w.TokensPerSecond > 201 {
		t.Fatalf("tokens/s: %f", w.TokensPerSecond)
	}
}

// TestErrorRate covers failure accounting.
func TestErrorRate(t *testing.T) {
	r, now := newTestRing()

	for i := 0; i < 8; i++ {
		r.Record(Sample{At: *now, StatusCode: 200, LatencyMs: 10})
	}
	for i := 0; i < 2; i++ {
		r.Record(Sample{At: *now, StatusCode: 502, LatencyMs: 10})
	}

	w := r.Aggregate(60)
	if w.Errors != 2 {
		t.Fatalf("errors: %d", w.Errors)
	}
	if w.ErrorRate < 0.19 || w.ErrorRate > 0.21 {
		t.Fatalf("error rate: %f", w.ErrorRate)
	}
}

// TestSeriesReturnsTrend is what the dashboard chart consumes.
func TestSeriesReturnsTrend(t *testing.T) {
	r, now := newTestRing()

	// Spread requests across three minutes.
	r.Record(Sample{At: now.Add(-2 * time.Minute), LatencyMs: 100, StatusCode: 200})
	r.Record(Sample{At: now.Add(-2 * time.Minute), LatencyMs: 100, StatusCode: 200})
	r.Record(Sample{At: now.Add(-1 * time.Minute), LatencyMs: 200, StatusCode: 200})
	r.Record(Sample{At: *now, LatencyMs: 300, StatusCode: 500})

	series := r.Series(5)
	if len(series) != 5 {
		t.Fatalf("expected 5 points, got %d", len(series))
	}
	// Oldest first, so the last point is the current minute.
	if series[len(series)-1].Requests != 1 {
		t.Fatalf("current minute: %+v", series[len(series)-1])
	}
	if series[len(series)-1].Errors != 1 {
		t.Fatalf("current minute errors: %+v", series[len(series)-1])
	}
	// The minute two back has two requests.
	var found bool
	for _, p := range series {
		if p.Requests == 2 {
			found = true
		}
	}
	if !found {
		t.Fatalf("earlier bucket missing from the series: %+v", series)
	}

	// Ordered oldest to newest.
	for i := 1; i < len(series); i++ {
		if !series[i].At.After(series[i-1].At) {
			t.Fatal("series is not chronological")
		}
	}
}

// TestBucketRecycling verifies the ring reuses slots without mixing minutes.
func TestBucketRecycling(t *testing.T) {
	// A tiny ring so recycling happens quickly.
	r := New(3)
	now := time.Date(2025, 6, 1, 12, 0, 0, 0, time.UTC)
	r.SetClock(func() time.Time { return now })

	r.Record(Sample{At: now, StatusCode: 200, LatencyMs: 10})
	r.Record(Sample{At: now, StatusCode: 200, LatencyMs: 10})

	// Advance past the whole ring.
	now = now.Add(5 * time.Minute)
	r.Record(Sample{At: now, StatusCode: 200, LatencyMs: 10})

	w := r.Aggregate(3)
	if w.Requests != 1 {
		t.Fatalf("stale buckets leaked into the window: %d requests", w.Requests)
	}
}

// TestEmptyRingIsSafe avoids nil dereferences before any traffic.
func TestEmptyRingIsSafe(t *testing.T) {
	r, _ := newTestRing()
	w := r.Aggregate(60)
	if w.Requests != 0 || w.QPS != 0 {
		t.Fatalf("empty window: %+v", w)
	}
	if w.PerProvider != nil || w.PerModel != nil {
		t.Fatal("empty window should not carry empty maps")
	}
	series := r.Series(5)
	if len(series) != 5 {
		t.Fatalf("series length: %d", len(series))
	}
}

// TestWindowBoundedByRingSize avoids reading beyond the ring.
func TestWindowBoundedByRingSize(t *testing.T) {
	r := New(5)
	if w := r.Aggregate(1000); w.Minutes != 5 {
		t.Fatalf("window should be clamped to the ring size, got %d", w.Minutes)
	}
	if s := r.Series(1000); len(s) != 5 {
		t.Fatalf("series should be clamped, got %d", len(s))
	}
}

// TestUptimeAdvances covers the uptime accessor.
func TestUptimeAdvances(t *testing.T) {
	r, now := newTestRing()
	before := r.Uptime()
	*now = now.Add(time.Hour)
	after := r.Uptime()
	if after <= before {
		t.Fatalf("uptime did not advance: %v -> %v", before, after)
	}
}

// TestSampleCapBoundsMemory keeps a hot minute from growing without limit.
func TestSampleCapBoundsMemory(t *testing.T) {
	r, now := newTestRing()
	for i := 0; i < maxSamplesPerBucket+1000; i++ {
		r.Record(Sample{At: *now, LatencyMs: int64(i % 100), StatusCode: 200})
	}
	// Counters must still be exact even though the percentile sample is capped.
	w := r.Aggregate(1)
	if w.Requests != int64(maxSamplesPerBucket+1000) {
		t.Fatalf("request count must stay exact: %d", w.Requests)
	}
}
