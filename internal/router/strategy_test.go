package router

import (
	"testing"
	"time"

	"github.com/yambrouter/yambrouter/internal/model"
)

func prov(id string, priority int) model.Provider {
	return model.Provider{ID: id, Name: id, Priority: priority, Weight: 10, Status: "active"}
}

// TestDefaultStrategyPreservesWeightedDraw keeps existing deployments unchanged.
// The whole point of making these strategies opt-in is that adding them must
// not silently reorder traffic for anyone who did not ask for it.
func TestDefaultStrategyPreservesWeightedDraw(t *testing.T) {
	group := []model.Provider{prov("a", 1), prov("b", 1), prov("c", 1)}
	cost := func(model.Provider, string) (float64, bool) { return 0, false }
	lat := func(model.Provider) int64 { return 0 }

	weighted := orderCandidatesByWeight(group)
	got := orderCandidates(group, StrategyWeight, "m", cost, lat)
	if len(got) != len(weighted) {
		t.Fatalf("length changed: %d vs %d", len(got), len(weighted))
	}
	// An unknown strategy must also fall through to the weighted draw.
	unknown := orderCandidates(group, Strategy("nonsense"), "m", cost, lat)
	if len(unknown) != len(group) {
		t.Fatalf("unknown strategy lost candidates")
	}
	// Same set, no duplication.
	seen := map[string]int{}
	for _, p := range got {
		seen[p.ID]++
	}
	for _, p := range group {
		if seen[p.ID] != 1 {
			t.Errorf("candidate %s appears %d times", p.ID, seen[p.ID])
		}
	}
}

// TestPriorityStillDominatesStrategies is the most important invariant: an
// operator's explicit priority ordering is never overridden by a cost or
// latency heuristic. Otherwise enabling cost routing could silently demote a
// preferred channel.
func TestPriorityStillDominatesStrategies(t *testing.T) {
	// The expensive-but-preferred channel has priority 1; the cheap one is 2.
	expensive := prov("expensive", 1)
	cheap := prov("cheap", 2)
	group := []model.Provider{expensive, cheap}

	cost := func(p model.Provider, _ string) (float64, bool) {
		if p.ID == "cheap" {
			return 1, true
		}
		return 1000, true
	}
	lat := func(p model.Provider) int64 {
		if p.ID == "cheap" {
			return 1
		}
		return 1000
	}

	for _, s := range []Strategy{StrategyCost, StrategyLatency} {
		got := orderCandidates(group, s, "m", cost, lat)
		if got[0].ID != "expensive" {
			t.Errorf("%s: priority 1 must stay first, got %s", s, got[0].ID)
		}
	}
}

// TestCostStrategyOrdersCheapestFirst covers the tie-break itself.
func TestCostStrategyOrdersCheapestFirst(t *testing.T) {
	group := []model.Provider{prov("pricey", 1), prov("mid", 1), prov("cheap", 1)}
	cost := func(p model.Provider, m string) (float64, bool) {
		switch p.ID {
		case "cheap":
			return 1, true
		case "mid":
			return 5, true
		default:
			return 50, true
		}
	}
	got := orderCandidates(group, StrategyCost, "m", cost, func(model.Provider) int64 { return 0 })
	want := []string{"cheap", "mid", "pricey"}
	for i := range want {
		if got[i].ID != want[i] {
			t.Fatalf("cost order: got %v want %v", ids(got), want)
		}
	}
}

// TestUnpricedChannelIsNotTreatedAsFree guards the most damaging failure mode of
// cost routing: a channel with no price entry must sort last, never first.
// Sorting it first would silently funnel all traffic to whichever provider
// happens to be missing from the price table.
func TestUnpricedChannelIsNotTreatedAsFree(t *testing.T) {
	group := []model.Provider{prov("unpriced", 1), prov("priced", 1)}
	cost := func(p model.Provider, _ string) (float64, bool) {
		if p.ID == "unpriced" {
			return 0, false // no price known
		}
		return 25, true
	}
	got := orderCandidates(group, StrategyCost, "m", cost, nil)
	if got[0].ID != "priced" {
		t.Fatalf("a known price must outrank an unknown one, got %v", ids(got))
	}
}

// TestLatencyStrategyOrdersFastestFirst covers latency ordering.
func TestLatencyStrategyOrdersFastestFirst(t *testing.T) {
	group := []model.Provider{prov("slow", 1), prov("fast", 1), prov("mid", 1)}
	lat := func(p model.Provider) int64 {
		switch p.ID {
		case "fast":
			return 50
		case "mid":
			return 200
		default:
			return 900
		}
	}
	got := orderCandidates(group, StrategyLatency, "m", nil, lat)
	want := []string{"fast", "mid", "slow"}
	for i := range want {
		if got[i].ID != want[i] {
			t.Fatalf("latency order: got %v want %v", ids(got), want)
		}
	}
}

// TestUnknownLatencySortsLast: a never-probed channel has no evidence of being
// fast, so treating a missing latency as zero would pin traffic to whichever
// provider was added most recently.
func TestUnknownLatencySortsLast(t *testing.T) {
	group := []model.Provider{prov("unprobed", 1), prov("probed", 1)}
	lat := func(p model.Provider) int64 {
		if p.ID == "unprobed" {
			return 0 // never measured
		}
		return 500
	}
	got := orderCandidates(group, StrategyLatency, "m", nil, lat)
	if got[0].ID != "probed" {
		t.Fatalf("a measured latency must outrank an unknown one, got %v", ids(got))
	}
}

// TestStrategiesPreserveCandidateSet: a strategy may reorder but must never
// drop or duplicate a candidate, or failover would silently lose options.
func TestStrategiesPreserveCandidateSet(t *testing.T) {
	group := []model.Provider{prov("a", 1), prov("b", 1), prov("c", 2), prov("d", 2)}
	cost := func(p model.Provider, _ string) (float64, bool) { return float64(len(p.ID)), true }
	lat := func(p model.Provider) int64 { return int64(len(p.ID)) }

	for _, s := range []Strategy{StrategyWeight, StrategyCost, StrategyLatency} {
		got := orderCandidates(group, s, "m", cost, lat)
		if len(got) != len(group) {
			t.Fatalf("%s: got %d candidates, want %d", s, len(got), len(group))
		}
		seen := map[string]int{}
		for _, p := range got {
			seen[p.ID]++
		}
		for _, p := range group {
			if seen[p.ID] != 1 {
				t.Errorf("%s: candidate %s appears %d times", s, p.ID, seen[p.ID])
			}
		}
	}
}

// TestNilSignalsDegradeGracefully: a deployment without a price table must not
// panic or reorder on garbage.
func TestNilSignalsDegradeGracefully(t *testing.T) {
	group := []model.Provider{prov("a", 1), prov("b", 1)}
	for _, s := range []Strategy{StrategyCost, StrategyLatency} {
		got := orderCandidates(group, s, "m", nil, nil)
		if len(got) != 2 {
			t.Fatalf("%s with nil signals: got %d", s, len(got))
		}
	}
}

func TestParseStrategy(t *testing.T) {
	cases := map[string]Strategy{
		"":              StrategyWeight,
		"weight":        StrategyWeight,
		"WEIGHT":        StrategyWeight,
		"latency":       StrategyLatency,
		" Latency ":     StrategyLatency,
		"cost":          StrategyCost,
		"COST":          StrategyCost,
		"nonsense":      StrategyWeight,
		"cost-based":    StrategyCost,
		"latency_based": StrategyLatency,
		"plan_first":    StrategyPlanFirst,
		"plan-first":    StrategyPlanFirst,
	}
	for in, want := range cases {
		if got := ParseStrategy(in); got != want {
			t.Errorf("ParseStrategy(%q)=%q want %q", in, got, want)
		}
	}
	if !IsValidStrategy("cost") || !IsValidStrategy("LATENCY") || !IsValidStrategy("plan_first") {
		t.Error("valid strategies must be recognised")
	}
	if IsValidStrategy("nonsense") {
		t.Error("an unknown strategy must be reported invalid so the API can reject it")
	}
}

func TestPlanFirstStrategy(t *testing.T) {
	soon := time.Now().Add(1 * time.Hour)
	later := time.Now().Add(20 * time.Hour)

	payg := model.Provider{
		ID:       "payg",
		Priority: 1,
		Meta:     &model.ProviderMeta{QuotaMode: model.QuotaModePayg},
	}
	planLater := model.Provider{
		ID:       "plan-later",
		Priority: 1,
		Meta:     &model.ProviderMeta{QuotaMode: model.QuotaModePlan},
		Quota:    &model.ProviderQuota{ResetAt: &later, UsagePercent: 10},
	}
	planSoon := model.Provider{
		ID:       "plan-soon",
		Priority: 1,
		Meta:     &model.ProviderMeta{QuotaMode: model.QuotaModePlan},
		Quota:    &model.ProviderQuota{ResetAt: &soon, UsagePercent: 50},
	}
	planExhausted := model.Provider{
		ID:       "plan-exhausted",
		Priority: 1,
		Meta:     &model.ProviderMeta{QuotaMode: model.QuotaModePlan},
		Quota:    &model.ProviderQuota{ResetAt: &later, IsDepleted: true, UsagePercent: 100},
	}

	got := ids(orderCandidates([]model.Provider{payg, planExhausted, planLater, planSoon}, StrategyPlanFirst, "m", nil, nil))
	want := []string{"plan-soon", "plan-later", "payg", "plan-exhausted"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

func ids(ps []model.Provider) []string {
	out := make([]string, len(ps))
	for i, p := range ps {
		out[i] = p.ID
	}
	return out
}
