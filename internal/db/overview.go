package db

import (
	"sort"
	"time"
)

// OverviewBucket is one time bucket of the overview trend.
type OverviewBucket struct {
	Bucket   time.Time `json:"bucket"`
	Requests int       `json:"requests"`
	Errors   int       `json:"errors"`
	P95Ms    int       `json:"p95_ms"`
	Samples  int       `json:"samples"`
}

// LatencyBucket counts observations in a latency range.
type LatencyBucket struct {
	Label string `json:"label"`
	Count int    `json:"count"`
}

// OverviewWindowMetric is the aggregate over the whole requested window.
//
// Samples states how many latency observations the percentile is based on, so
// a P95 computed from three requests is not read as a stable figure. The
// Previous fields cover the equally long window immediately before it, which
// is what lets the console show a change instead of a bare number.
type OverviewWindowMetric struct {
	Requests                   int             `json:"requests"`
	SuccessRate                float64         `json:"success_rate"`
	P95Ms                      int             `json:"p95_ms"`
	Samples                    int             `json:"samples"`
	Since                      time.Time       `json:"since"`
	PreviousRequests           int             `json:"previous_requests"`
	PreviousSuccessRate        float64         `json:"previous_success_rate"`
	PreviousP95Ms              int             `json:"previous_p95_ms"`
	PreviousSamples            int             `json:"previous_samples"`
	LatencyBuckets             []LatencyBucket `json:"latency_buckets"`
}

func p95(values []int) int {
	if len(values) == 0 {
		return 0
	}
	sort.Ints(values)
	idx := int(float64(len(values)-1) * 0.95)
	return values[idx]
}

// OverviewSeries aggregates decision logs into fixed buckets.
//
// The query streams rows and keeps only latency samples, capped per bucket and
// overall, so a busy gateway cannot make the console query grow without bound.
func (s *Store) OverviewSeries(since time.Time, bucketMinutes int) ([]OverviewBucket, OverviewWindowMetric, error) {
	if bucketMinutes <= 0 {
		bucketMinutes = 60
	}
	bucketDur := time.Duration(bucketMinutes) * time.Minute
	bucketCount := int(time.Since(since)/bucketDur) + 1
	if bucketCount < 1 {
		bucketCount = 1
	}
	if bucketCount > 720 {
		bucketCount = 720
	}

	buckets := make([]OverviewBucket, bucketCount)
	latencies := make([][]int, bucketCount)
	for i := range buckets {
		buckets[i].Bucket = since.Add(time.Duration(i) * bucketDur)
	}

	const perBucketCap = 2000
	const overallCap = 20000
	overall := make([]int, 0, 256)
	total, failures := 0, 0

	previousSince := since.Add(-time.Since(since))
	previousLatencies := make([]int, 0, 256)
	previousTotal, previousFailures := 0, 0

	rows, err := s.db.Query(`
		SELECT created_at, status_code, latency_ms
		FROM decision_logs
		WHERE created_at >= ?
		ORDER BY created_at ASC`, previousSince)
	if err != nil {
		return nil, OverviewWindowMetric{}, err
	}
	defer rows.Close()

	for rows.Next() {
		var at time.Time
		var status, latency int
		if err := rows.Scan(&at, &status, &latency); err != nil {
			return nil, OverviewWindowMetric{}, err
		}
		if at.Before(since) {
			previousTotal++
			if status >= 400 {
				previousFailures++
			}
			if len(previousLatencies) < overallCap {
				previousLatencies = append(previousLatencies, latency)
			}
			continue
		}
		idx := int(at.Sub(since) / bucketDur)
		if idx < 0 {
			idx = 0
		}
		if idx >= bucketCount {
			idx = bucketCount - 1
		}
		buckets[idx].Requests++
		total++
		if status >= 400 {
			buckets[idx].Errors++
			failures++
		}
		if len(latencies[idx]) < perBucketCap {
			latencies[idx] = append(latencies[idx], latency)
			buckets[idx].Samples++
		}
		if len(overall) < overallCap {
			overall = append(overall, latency)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, OverviewWindowMetric{}, err
	}

	for i := range buckets {
		buckets[i].P95Ms = p95(latencies[i])
	}

	successRate := 0.0
	if total > 0 {
		successRate = float64(total-failures) / float64(total) * 100
	}
	previousSuccessRate := 0.0
	if previousTotal > 0 {
		previousSuccessRate = float64(previousTotal-previousFailures) / float64(previousTotal) * 100
	}

	latencyBuckets := []LatencyBucket{
		{Label: "<100ms"},
		{Label: "100–300ms"},
		{Label: "300ms–1s"},
		{Label: "1–3s"},
		{Label: "≥3s"},
	}
	for _, latency := range overall {
		switch {
		case latency < 100:
			latencyBuckets[0].Count++
		case latency < 300:
			latencyBuckets[1].Count++
		case latency < 1000:
			latencyBuckets[2].Count++
		case latency < 3000:
			latencyBuckets[3].Count++
		default:
			latencyBuckets[4].Count++
		}
	}

	return buckets, OverviewWindowMetric{
		Requests:            total,
		SuccessRate:         successRate,
		P95Ms:               p95(overall),
		Samples:             len(overall),
		Since:               since,
		PreviousRequests:    previousTotal,
		PreviousSuccessRate: previousSuccessRate,
		PreviousP95Ms:       p95(previousLatencies),
		PreviousSamples:     len(previousLatencies),
		LatencyBuckets:      latencyBuckets,
	}, nil
}

// ProviderWindowStats reports one provider's recent traffic and latency.
//
// The result is used by the channel detail page; samples is reported alongside
// the percentile so a successful channel with two requests is not mistaken for
// a measured one.
func (s *Store) ProviderWindowStats(providerID string, since time.Time) (requests int, failures int, p95Ms int, samples int, err error) {
	rows, err := s.db.Query(`
		SELECT status_code, latency_ms
		FROM decision_logs
		WHERE final_provider_id = ? AND created_at >= ?`, providerID, since)
	if err != nil {
		return 0, 0, 0, 0, err
	}
	defer rows.Close()

	latencies := make([]int, 0, 256)
	for rows.Next() {
		var status, latency int
		if err := rows.Scan(&status, &latency); err != nil {
			return 0, 0, 0, 0, err
		}
		requests++
		if status >= 400 {
			failures++
		}
		if len(latencies) < 20000 {
			latencies = append(latencies, latency)
		}
	}
	if err := rows.Err(); err != nil {
		return 0, 0, 0, 0, err
	}
	return requests, failures, p95(latencies), len(latencies), nil
}
