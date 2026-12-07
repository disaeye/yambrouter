package router

import (
	"sort"
	"strings"
	"time"

	"github.com/yambrouter/yambrouter/internal/driver"
	"github.com/yambrouter/yambrouter/internal/model"
)

// Strategy selects how candidates at the same priority level are ordered.
//
// Priority is always the primary key — an operator's explicit ordering must not
// be overridden by a cost heuristic. The strategy decides only how to break
// ties within one priority band, where the previous behaviour was a weighted
// random draw.
type Strategy string

const (
	// StrategyWeight is the default: weighted random selection, which spreads
	// load across equivalent channels.
	StrategyWeight Strategy = "weight"
	// StrategyLatency prefers the channel that has been answering fastest.
	StrategyLatency Strategy = "latency"
	// StrategyCost prefers the cheapest channel for the model.
	StrategyCost Strategy = "cost"
	// StrategyPlanFirst prefers active subscription/windowed plan channels with
	// remaining allowance before falling back to unlimited or pay-as-you-go channels.
	StrategyPlanFirst Strategy = "plan_first"
)

// ValidStrategies lists the strategies accepted from configuration.
var ValidStrategies = []Strategy{StrategyWeight, StrategyLatency, StrategyCost, StrategyPlanFirst}

// ParseStrategy resolves a strategy name, tolerating case and whitespace.
// An unknown value falls back to the default rather than failing a request:
// a typo in a header must not take the gateway down.
func ParseStrategy(s string) Strategy {
	switch normalizeStrategy(s) {
	case "latency":
		return StrategyLatency
	case "cost":
		return StrategyCost
	case "planfirst", "plan":
		return StrategyPlanFirst
	default:
		return StrategyWeight
	}
}

// IsValidStrategy reports whether a name is a known strategy, so the admin API
// can reject a typo instead of silently defaulting.
func IsValidStrategy(s string) bool {
	switch normalizeStrategy(s) {
	case "weight", "latency", "cost", "planfirst", "plan":
		return true
	}
	return false
}

func normalizeStrategy(s string) string {
	out := make([]rune, 0, len(s))
	for _, r := range s {
		switch {
		case r >= 'A' && r <= 'Z':
			out = append(out, r+('a'-'A'))
		case r == ' ' || r == '\t' || r == '-' || r == '_':
			// Separators are insignificant: "cost-based" and "cost_based"
			// should mean the same thing as "cost".
		default:
			out = append(out, r)
		}
	}
	// A trailing "based" survives separator removal ("cost-based" becomes
	// "costbased"), and reads as the same intent.
	return strings.TrimSuffix(string(out), "based")
}

// CostFunc reports the estimated cost of serving a model on a provider, and
// whether a price is known. An unknown price is reported as such rather than
// as zero, so cost routing never prefers an unpriced channel on the assumption
// that it is free — that would silently route traffic to whatever channel
// happens to be missing a price entry.
type CostFunc func(p model.Provider, model string) (float64, bool)

// LatencyFunc reports a provider's observed latency in milliseconds. Zero or
// negative means unknown.
type LatencyFunc func(p model.Provider) int64

// orderCandidates applies a tie-break strategy within each priority band.
//
// Latency and cost are deliberately *not* blended with weight: a gateway
// operator choosing latency or cost wants that property to dominate, and
// mixing them produces an ordering nobody can predict. Weight remains the
// default so existing deployments are unaffected.
func orderCandidates(candidates []model.Provider, strategy Strategy, targetModel string, cost CostFunc, latency LatencyFunc) []model.Provider {
	if len(candidates) <= 1 || strategy == StrategyWeight || strategy == "" {
		return orderCandidatesByWeight(candidates)
	}

	groups := make(map[int][]model.Provider)
	for _, c := range candidates {
		groups[c.Priority] = append(groups[c.Priority], c)
	}

	priorities := make([]int, 0, len(groups))
	for prio := range groups {
		priorities = append(priorities, prio)
	}
	sort.Ints(priorities)

	ordered := make([]model.Provider, 0, len(candidates))
	for _, prio := range priorities {
		group := groups[prio]
		if len(group) <= 1 {
			ordered = append(ordered, group...)
			continue
		}
		switch strategy {
		case StrategyLatency:
			ordered = append(ordered, orderByLatency(group, latency)...)
		case StrategyCost:
			ordered = append(ordered, orderByCost(group, targetModel, cost)...)
		case StrategyPlanFirst:
			ordered = append(ordered, orderByPlanFirst(group)...)
		default:
			ordered = append(ordered, orderCandidatesByWeight(group)...)
		}
	}
	return ordered
}

// OrderCandidatesFlat orders a slice of candidates directly by strategy without
// re-grouping by provider Priority (used for rule-specific target pools).
func OrderCandidatesFlat(candidates []model.Provider, strategy Strategy, targetModel string, cost CostFunc, latency LatencyFunc) []model.Provider {
	if len(candidates) <= 1 || strategy == StrategyWeight || strategy == "" {
		out := make([]model.Provider, len(candidates))
		copy(out, candidates)
		return out
	}
	switch strategy {
	case StrategyLatency:
		return orderByLatency(candidates, latency)
	case StrategyCost:
		return orderByCost(candidates, targetModel, cost)
	case StrategyPlanFirst:
		return orderByPlanFirst(candidates)
	default:
		out := make([]model.Provider, len(candidates))
		copy(out, candidates)
		return out
	}
}

func planTier(p model.Provider, now time.Time) int {
	mode := driver.QuotaModeForProvider(&p)
	hasWindow := p.Meta != nil && p.Meta.QuotaWindow != nil && p.Meta.QuotaWindow.Enabled
	if driver.BlocksNow(p.Quota, mode, now) {
		return 3
	}
	if mode == model.QuotaModePlan || hasWindow {
		return 0
	}
	if mode == model.QuotaModeUnlimited {
		return 1
	}
	return 2
}

// orderByPlanFirst prefers non-depleted subscription/windowed plan channels,
// breaking ties by earliest reset time (use expiring credits first), then
// highest remaining percentage, then unlimited, then pay-as-you-go.
func orderByPlanFirst(group []model.Provider) []model.Provider {
	out := make([]model.Provider, len(group))
	copy(out, group)
	now := time.Now()
	sort.SliceStable(out, func(i, j int) bool {
		ti, tj := planTier(out[i], now), planTier(out[j], now)
		if ti != tj {
			return ti < tj
		}
		if ti == 0 && out[i].Quota != nil && out[j].Quota != nil {
			ri, rj := out[i].Quota.ResetAt, out[j].Quota.ResetAt
			if ri != nil && rj != nil && !ri.Equal(*rj) {
				return ri.Before(*rj)
			}
			if out[i].Quota.UsagePercent != out[j].Quota.UsagePercent {
				return out[i].Quota.UsagePercent < out[j].Quota.UsagePercent
			}
		}
		return false
	})
	return out
}

// orderByLatency sorts a priority band fastest-first.
//
// Channels with no measurement sort last rather than first: a provider that has
// never been probed has no evidence of being fast, and treating "unknown" as
// "zero latency" would pin traffic to whichever channel was added most
// recently.
func orderByLatency(group []model.Provider, latency LatencyFunc) []model.Provider {
	out := make([]model.Provider, len(group))
	copy(out, group)
	sort.SliceStable(out, func(i, j int) bool {
		li, lj := int64(0), int64(0)
		if latency != nil {
			li = latency(out[i])
			lj = latency(out[j])
		}
		ki, kj := li > 0, lj > 0
		if ki != kj {
			return ki // known latencies first
		}
		if !ki && !kj {
			// Both unknown: keep the configured weight order, which is the
			// operator's stated preference.
			return false
		}
		if li != lj {
			return li < lj
		}
		return false
	})
	return out
}

// orderByCost sorts a priority band cheapest-first for the given model.
//
// A provider whose price is unknown sorts last, for the same reason as
// latency: assuming an unpriced channel is free would route all traffic to it.
func orderByCost(group []model.Provider, targetModel string, cost CostFunc) []model.Provider {
	out := make([]model.Provider, len(group))
	copy(out, group)
	if cost == nil {
		return out
	}
	type priced struct {
		p     model.Provider
		value float64
		known bool
	}
	scored := make([]priced, len(out))
	for i, p := range out {
		v, ok := cost(p, targetModel)
		scored[i] = priced{p: p, value: v, known: ok}
	}
	sort.SliceStable(scored, func(i, j int) bool {
		if scored[i].known != scored[j].known {
			return scored[i].known // priced channels first
		}
		if !scored[i].known {
			return false // both unknown: preserve input order
		}
		return scored[i].value < scored[j].value
	})
	for i := range scored {
		out[i] = scored[i].p
	}
	return out
}
