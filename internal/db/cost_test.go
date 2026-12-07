package db

import (
	"context"
	"testing"
	"time"

	"github.com/yambrouter/yambrouter/internal/model"
)

func costLog(id, modelName string, cost float64, known bool, pt, ct int, at time.Time) *model.DecisionLog {
	return &model.DecisionLog{
		ID: id, ModelRequested: modelName, FinalProviderID: "p1", FinalProviderName: "chan-a",
		APIKeyID: "k1", PromptTokens: pt, CompletionTokens: ct,
		CostUSD: cost, CostKnown: known, StatusCode: 200, CreatedAt: at,
	}
}

// TestCostReportAggregatesAndBreaksDown: a single total is not actionable, so
// the report must always carry its dimension breakdowns.
func TestCostReportAggregatesAndBreaksDown(t *testing.T) {
	s, _ := NewStore(":memory:")
	defer s.Close()
	now := time.Now()

	for i, l := range []*model.DecisionLog{
		costLog("l1", "gpt-4o", 7.50, true, 1000, 500, now.Add(-2*time.Hour)),
		costLog("l2", "gpt-4o", 2.50, true, 500, 100, now.Add(-time.Hour)),
		costLog("l3", "claude-3-opus", 90.0, true, 2000, 1000, now.Add(-30*time.Minute)),
	} {
		l.FinalProviderName = []string{"chan-a", "chan-a", "chan-b"}[i]
		if err := s.SaveDecisionLog(l); err != nil {
			t.Fatal(err)
		}
	}

	rep, err := s.CostReport(context.Background(), CostQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Total != 100.0 {
		t.Errorf("total: got %v want 100", rep.Total)
	}
	if rep.Requests != 3 {
		t.Errorf("requests: got %d", rep.Requests)
	}
	if rep.PromptTokens != 3500 || rep.CompletionTokens != 1600 {
		t.Errorf("tokens: got %d/%d", rep.PromptTokens, rep.CompletionTokens)
	}

	// Breakdown by model, largest first.
	if len(rep.ByModel) != 2 {
		t.Fatalf("by_model: %+v", rep.ByModel)
	}
	if rep.ByModel[0].Name != "claude-3-opus" || rep.ByModel[0].Cost != 90 {
		t.Errorf("breakdown should be largest-first: %+v", rep.ByModel)
	}
	if rep.ByModel[1].Name != "gpt-4o" || rep.ByModel[1].Cost != 10 {
		t.Errorf("gpt-4o should aggregate to 10: %+v", rep.ByModel[1])
	}
	// Breakdown by provider.
	if len(rep.ByProvider) != 2 {
		t.Fatalf("by_provider: %+v", rep.ByProvider)
	}
	if rep.ByProvider[0].Name != "chan-b" || rep.ByProvider[0].Cost != 90 {
		t.Errorf("provider breakdown wrong: %+v", rep.ByProvider)
	}
	// Breakdown by key.
	if len(rep.ByKey) != 1 || rep.ByKey[0].Cost != 100 {
		t.Errorf("key breakdown wrong: %+v", rep.ByKey)
	}
}

// TestUnpricedIsReportedNotHidden is the honesty property: an unpriced request
// contributes zero to the total, so the count must be reported or the total
// silently understates real spend.
func TestUnpricedIsReportedNotHidden(t *testing.T) {
	s, _ := NewStore(":memory:")
	defer s.Close()
	now := time.Now()

	_ = s.SaveDecisionLog(costLog("a", "gpt-4o", 5, true, 100, 50, now))
	_ = s.SaveDecisionLog(costLog("b", "mystery-model", 0, false, 100, 50, now))
	_ = s.SaveDecisionLog(costLog("c", "mystery-model", 0, false, 100, 50, now))

	rep, err := s.CostReport(context.Background(), CostQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Total != 5 {
		t.Errorf("total counts only priced requests: got %v", rep.Total)
	}
	if rep.Unpriced != 2 {
		t.Errorf("unpriced requests must be counted, got %d", rep.Unpriced)
	}
	if len(rep.UnpricedModels) != 1 || rep.UnpricedModels[0] != "mystery-model" {
		t.Errorf("the offending model must be named so it can be priced: %+v", rep.UnpricedModels)
	}
	// The bucket for that model must show the gap too.
	for _, b := range rep.ByModel {
		if b.Name == "mystery-model" && b.Unpriced != 2 {
			t.Errorf("bucket should record its unpriced count: %+v", b)
		}
	}
}

// TestCostReportWindow filters by time, so "this month" is answerable.
func TestCostReportWindow(t *testing.T) {
	s, _ := NewStore(":memory:")
	defer s.Close()
	now := time.Now()

	_ = s.SaveDecisionLog(costLog("old", "m", 100, true, 1, 1, now.Add(-48*time.Hour)))
	_ = s.SaveDecisionLog(costLog("recent", "m", 3, true, 1, 1, now.Add(-2*time.Hour)))

	rep, err := s.CostReport(context.Background(), CostQuery{Since: now.Add(-24 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Total != 3 {
		t.Errorf("window should exclude old spend, got %v", rep.Total)
	}
	if rep.Requests != 1 {
		t.Errorf("window requests: %d", rep.Requests)
	}
	if rep.Window.Hours <= 0 {
		t.Error("window length should be reported for display")
	}
}

// TestCostReportEmptyIsZero: an empty database must report zero, not fail.
func TestCostReportEmptyIsZero(t *testing.T) {
	s, _ := NewStore(":memory:")
	defer s.Close()
	rep, err := s.CostReport(context.Background(), CostQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Total != 0 || rep.Requests != 0 {
		t.Errorf("empty report: %+v", rep)
	}
	// Empty slices, not nil, so the console can render without a null check.
	if rep.ByModel == nil || rep.ByProvider == nil || rep.ByKey == nil {
		t.Error("breakdowns should be empty slices rather than nil")
	}
}

// TestCostBucketsRespectLimit keeps a report readable when many models exist.
func TestCostBucketsRespectLimit(t *testing.T) {
	s, _ := NewStore(":memory:")
	defer s.Close()
	now := time.Now()
	for i := 0; i < 10; i++ {
		_ = s.SaveDecisionLog(costLog(
			"l"+string(rune('a'+i)), "model-"+string(rune('a'+i)), float64(i+1), true, 1, 1, now))
	}
	rep, err := s.CostReport(context.Background(), CostQuery{Limit: 3})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.ByModel) != 3 {
		t.Errorf("limit should cap the breakdown, got %d", len(rep.ByModel))
	}
	// The cap keeps the LARGEST, which is what an operator cares about.
	if rep.ByModel[0].Cost < rep.ByModel[2].Cost {
		t.Errorf("buckets should stay sorted when capped: %+v", rep.ByModel)
	}
}

// TestCostReportDoesNotReprice: history must not be rewritten when prices change.
// The report reads stored amounts, so an already-recorded request keeps the cost
// it was charged at the time.
func TestCostReportDoesNotReprice(t *testing.T) {
	s, _ := NewStore(":memory:")
	defer s.Close()
	now := time.Now()
	_ = s.SaveDecisionLog(costLog("x", "m", 42.5, true, 100, 100, now))

	rep, _ := s.CostReport(context.Background(), CostQuery{})
	if rep.Total != 42.5 {
		t.Errorf("the stored amount must be reported verbatim, got %v", rep.Total)
	}
}

// TestCacheSavingsAreSeparateFromSpend: money avoided is not money spent, so the
// two must never be added into one figure.
func TestCacheSavingsAreSeparateFromSpend(t *testing.T) {
	s, _ := NewStore(":memory:")
	defer s.Close()
	now := time.Now()
	l := costLog("c", "m", 10, true, 1000, 1000, now)
	l.CachedTokens = 500
	if err := s.SaveDecisionLog(l); err != nil {
		t.Fatal(err)
	}

	rep, _ := s.CostReport(context.Background(), CostQuery{})
	if rep.Total != 10 {
		t.Errorf("spend should exclude avoided cost, got %v", rep.Total)
	}
	if rep.TotalSavedTokens != 500 {
		t.Errorf("saved tokens should be reported separately, got %d", rep.TotalSavedTokens)
	}
	if rep.SavedUSD <= 0 {
		t.Error("saved tokens should be valued so the saving is visible")
	}
}

func TestListUnpricedModels(t *testing.T) {
	s, _ := NewStore(":memory:")
	defer s.Close()
	now := time.Now()
	_ = s.SaveDecisionLog(costLog("1", "cheap-unknown", 0, false, 1, 1, now))
	_ = s.SaveDecisionLog(costLog("2", "cheap-unknown", 0, false, 1, 1, now))
	_ = s.SaveDecisionLog(costLog("3", "other-unknown", 0, false, 1, 1, now))
	_ = s.SaveDecisionLog(costLog("4", "priced", 1, true, 1, 1, now))

	got, err := s.ListUnpricedModels(context.Background(), 10)
	if err != nil {
		t.Fatal(err)
	}
	if got["cheap-unknown"] != 2 || got["other-unknown"] != 1 {
		t.Errorf("unpriced models: %+v", got)
	}
	if _, ok := got["priced"]; ok {
		t.Error("a priced model must not appear in the unpriced list")
	}
}

func TestHasCostData(t *testing.T) {
	s, _ := NewStore(":memory:")
	defer s.Close()
	if !s.HasCostData(context.Background()) {
		t.Error("a freshly migrated database should have cost columns")
	}
}
