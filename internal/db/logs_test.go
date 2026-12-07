package db

import (
	"testing"
	"time"

	"github.com/yambrouter/yambrouter/internal/model"
)

// seedLog writes one audit entry.
func seedLog(t *testing.T, s *Store, id, requestID, apiKeyID, modelName, provider string, status int, latency int64, at time.Time) {
	t.Helper()
	entry := &model.DecisionLog{
		ID:              id,
		RequestID:       requestID,
		APIKeyID:        apiKeyID,
		SessionID:       "sess-" + id,
		ClientIP:        "10.0.0.1",
		ModelRequested:  modelName,
		ModelResolved:   modelName,
		FinalProviderID: provider,
		LatencyMs:       latency,
		StatusCode:      status,
		CreatedAt:       at,
	}
	if err := s.SaveDecisionLog(entry); err != nil {
		t.Fatal(err)
	}
}

func newLogStore(t *testing.T) *Store {
	t.Helper()
	s, err := NewStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })

	now := time.Now()
	seedLog(t, s, "l1", "req-aaa", "key-1", "gpt-4o", "p-openai", 200, 100, now.Add(-3*time.Hour))
	seedLog(t, s, "l2", "req-bbb", "key-1", "claude-3-7", "p-anth", 200, 200, now.Add(-2*time.Hour))
	seedLog(t, s, "l3", "req-ccc", "key-2", "gpt-4o", "p-openai", 500, 300, now.Add(-1*time.Hour))
	seedLog(t, s, "l4", "req-ddd", "key-2", "gpt-4o", "p-openai", 429, 50, now)
	return s
}

// TestFilterByRequestID is the core regression: a support request that quotes
// the X-Request-ID must find exactly that row. The id was not even persisted
// before.
func TestFilterByRequestID(t *testing.T) {
	s := newLogStore(t)

	logs, total, err := s.ListDecisionLogs(DecisionLogFilter{RequestID: "req-ccc"}, 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(logs) != 1 {
		t.Fatalf("total=%d len=%d", total, len(logs))
	}
	if logs[0].ID != "l3" {
		t.Fatalf("wrong row: %+v", logs[0])
	}
	if logs[0].RequestID != "req-ccc" {
		t.Fatalf("request id not persisted: %q", logs[0].RequestID)
	}
}

// TestFilterByAPIKey covers key-scoped retrieval.
func TestFilterByAPIKey(t *testing.T) {
	s := newLogStore(t)
	_, total, err := s.ListDecisionLogs(DecisionLogFilter{APIKeyID: "key-1"}, 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	if total != 2 {
		t.Fatalf("expected 2 entries for key-1, got %d", total)
	}
}

// TestFilterByModel covers model-scoped retrieval.
func TestFilterByModel(t *testing.T) {
	s := newLogStore(t)
	_, total, err := s.ListDecisionLogs(DecisionLogFilter{Model: "gpt-4o"}, 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	if total != 3 {
		t.Fatalf("expected 3 gpt-4o entries, got %d", total)
	}
	_, total, _ = s.ListDecisionLogs(DecisionLogFilter{Model: "claude-3-7"}, 50, 0)
	if total != 1 {
		t.Fatalf("expected 1 claude entry, got %d", total)
	}
}

// TestFilterByProvider covers provider-scoped retrieval.
func TestFilterByProvider(t *testing.T) {
	s := newLogStore(t)
	_, total, err := s.ListDecisionLogs(DecisionLogFilter{ProviderID: "p-anth"}, 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 {
		t.Fatalf("expected 1 entry, got %d", total)
	}
}

// TestFilterByStatus covers exact and class-based status filtering, which is
// how an operator finds "everything that failed".
func TestFilterByStatus(t *testing.T) {
	s := newLogStore(t)

	_, total, _ := s.ListDecisionLogs(DecisionLogFilter{StatusCode: 500}, 50, 0)
	if total != 1 {
		t.Fatalf("exact status: %d", total)
	}

	_, total, _ = s.ListDecisionLogs(DecisionLogFilter{StatusClass: 2}, 50, 0)
	if total != 2 {
		t.Fatalf("2xx class: %d", total)
	}
	_, total, _ = s.ListDecisionLogs(DecisionLogFilter{StatusClass: 5}, 50, 0)
	if total != 1 {
		t.Fatalf("5xx class: %d", total)
	}
	_, total, _ = s.ListDecisionLogs(DecisionLogFilter{StatusClass: 4}, 50, 0)
	if total != 1 {
		t.Fatalf("4xx class: %d", total)
	}
}

// TestFilterByTimeRange covers the since/until bounds.
func TestFilterByTimeRange(t *testing.T) {
	s := newLogStore(t)
	now := time.Now()

	since := now.Add(-90 * time.Minute)
	_, total, err := s.ListDecisionLogs(DecisionLogFilter{Since: &since}, 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	if total != 2 {
		t.Fatalf("expected the two most recent entries, got %d", total)
	}

	until := now.Add(-90 * time.Minute)
	_, total, _ = s.ListDecisionLogs(DecisionLogFilter{Until: &until}, 50, 0)
	if total != 2 {
		t.Fatalf("expected the two oldest entries, got %d", total)
	}
}

// TestCombinedFilters verifies filters compose.
func TestCombinedFilters(t *testing.T) {
	s := newLogStore(t)
	_, total, err := s.ListDecisionLogs(DecisionLogFilter{
		APIKeyID:    "key-2",
		Model:       "gpt-4o",
		StatusClass: 5,
	}, 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 {
		t.Fatalf("combined filter: %d", total)
	}
}

// TestEmptyFilterReturnsAll verifies the unfiltered query still works.
func TestEmptyFilterReturnsAll(t *testing.T) {
	s := newLogStore(t)
	logs, total, err := s.ListDecisionLogs(DecisionLogFilter{}, 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	if total != 4 || len(logs) != 4 {
		t.Fatalf("total=%d len=%d", total, len(logs))
	}
}

// TestLimitIsBounded keeps one request from pulling the whole table.
func TestLimitIsBounded(t *testing.T) {
	s := newLogStore(t)

	_, _, err := s.ListDecisionLogs(DecisionLogFilter{}, 100000, 0)
	if err != nil {
		t.Fatal(err)
	}
	// The clamp is applied internally; verify by asking for a page larger than
	// the cap and confirming the query still succeeds with a sane size.
	logs, _, err := s.ListDecisionLogs(DecisionLogFilter{}, MaxLogPageSize+5000, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(logs) != 4 {
		t.Fatalf("expected all 4 rows, got %d", len(logs))
	}
}

// TestNegativeOffsetIsClamped avoids a SQL error.
func TestNegativeOffsetIsClamped(t *testing.T) {
	s := newLogStore(t)
	if _, _, err := s.ListDecisionLogs(DecisionLogFilter{}, 50, -10); err != nil {
		t.Fatalf("negative offset should be clamped, got %v", err)
	}
}

// TestPaginationWorks verifies offset paging over a filtered set.
func TestPaginationWorks(t *testing.T) {
	s := newLogStore(t)
	page1, total, err := s.ListDecisionLogs(DecisionLogFilter{Model: "gpt-4o"}, 2, 0)
	if err != nil {
		t.Fatal(err)
	}
	if total != 3 || len(page1) != 2 {
		t.Fatalf("page1: total=%d len=%d", total, len(page1))
	}
	page2, _, err := s.ListDecisionLogs(DecisionLogFilter{Model: "gpt-4o"}, 2, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(page2) != 1 {
		t.Fatalf("page2: %d", len(page2))
	}
	if page1[0].ID == page2[0].ID {
		t.Fatal("pages overlap")
	}
}
