package db

import (
	"testing"
	"time"

	"github.com/yambrouter/yambrouter/internal/model"
)

// TestQueryAndSortLogs covers the server-side search, sort and id lookup the
// requests table depends on.
func TestQueryAndSortLogs(t *testing.T) {
	s := newLogStore(t)

	logs, total, err := s.ListDecisionLogs(DecisionLogFilter{Query: "gpt-4o"}, 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	if total != 3 || len(logs) != 3 {
		t.Fatalf("query total=%d len=%d, want 3", total, len(logs))
	}

	ascending, _, err := s.ListDecisionLogs(DecisionLogFilter{Sort: "latency_ms", Order: "asc"}, 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(ascending) != 4 {
		t.Fatalf("len=%d", len(ascending))
	}
	for i := 1; i < len(ascending); i++ {
		if ascending[i-1].LatencyMs > ascending[i].LatencyMs {
			t.Fatalf("latency order broken at %d: %d > %d", i, ascending[i-1].LatencyMs, ascending[i].LatencyMs)
		}
	}

	byID, total, err := s.ListDecisionLogs(DecisionLogFilter{ID: "l3"}, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || byID[0].RequestID != "req-ccc" {
		t.Fatalf("id lookup failed: total=%d rows=%+v", total, byID)
	}
}

// TestLogFiltersProtocolLossesOutcome covers the diagnosis filters added for
// the request center: protocol, conversion loss and result class.
func TestLogFiltersProtocolLossesOutcome(t *testing.T) {
	s, err := NewStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	now := time.Now()
	entries := []*model.DecisionLog{
		{
			ID: "a", ModelRequested: "gpt-4o", StatusCode: 504, CreatedAt: now.Add(-time.Minute),
			DecisionChain: []model.DecisionStep{{Step: 1, ProviderID: "p1", APIFormat: "openai.chat", Losses: []string{"temperature"}}},
		},
		{
			ID: "b", ModelRequested: "claude", StatusCode: 200, CreatedAt: now.Add(-2 * time.Minute),
			DecisionChain: []model.DecisionStep{{Step: 1, ProviderID: "p2", APIFormat: "anthropic.messages"}},
		},
	}
	for _, entry := range entries {
		if err := s.SaveDecisionLog(entry); err != nil {
			t.Fatal(err)
		}
	}

	cases := []struct {
		name   string
		filter DecisionLogFilter
		want   int
	}{
		{"protocol", DecisionLogFilter{Protocol: "openai.chat"}, 1},
		{"losses", DecisionLogFilter{HasLosses: true}, 1},
		{"timeout", DecisionLogFilter{Outcome: "timeout"}, 1},
		{"success", DecisionLogFilter{Outcome: "success"}, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, total, err := s.ListDecisionLogs(tc.filter, 10, 0)
			if err != nil {
				t.Fatal(err)
			}
			if total != tc.want {
				t.Fatalf("total=%d, want %d", total, tc.want)
			}
		})
	}
}

func TestOverviewSeriesReportsSamples(t *testing.T) {
	s := newLogStore(t)

	buckets, window, err := s.OverviewSeries(time.Now().Add(-24*time.Hour), 60)
	if err != nil {
		t.Fatal(err)
	}
	if len(buckets) == 0 {
		t.Fatal("expected buckets")
	}
	if window.Requests != 4 || window.Samples != 4 {
		t.Fatalf("window requests=%d samples=%d, want 4/4", window.Requests, window.Samples)
	}
	// 2 of 4 rows failed (500 and 429), so success rate is 50%.
	if window.SuccessRate < 49.9 || window.SuccessRate > 50.1 {
		t.Fatalf("success rate=%v", window.SuccessRate)
	}
	if window.P95Ms <= 0 {
		t.Fatalf("p95=%d", window.P95Ms)
	}

	var total int
	for _, bucket := range buckets {
		total += bucket.Requests
	}
	if total != 4 {
		t.Fatalf("bucket total=%d", total)
	}
}
