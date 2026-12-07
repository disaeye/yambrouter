package router

import (
	"math/rand/v2"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/yambrouter/yambrouter/internal/db"
	"github.com/yambrouter/yambrouter/internal/driver"
	"github.com/yambrouter/yambrouter/internal/model"
	"github.com/yambrouter/yambrouter/internal/resilience"
	"github.com/yambrouter/yambrouter/internal/session"
)

var regexCache sync.Map // pattern string -> *regexp.Regexp

// Dispatcher determines candidate providers for a request.
type Dispatcher struct {
	store    *db.Store
	sessions *session.Store
	cb       *resilience.CircuitBreaker
	// cost and latency feed the optional cost/latency routing strategies. Both
	// may be nil, in which case those strategies degrade to the weighted draw
	// rather than ordering on missing data.
	cost    CostFunc
	latency LatencyFunc
}

func NewDispatcher(store *db.Store, sessions *session.Store, cb *resilience.CircuitBreaker) *Dispatcher {
	return &Dispatcher{
		store:    store,
		sessions: sessions,
		cb:       cb,
	}
}

// SetRoutingSignals installs the cost and latency lookups used by the
// cost/latency routing strategies. Passing nil for either disables that
// strategy's effect (it falls back to the weighted draw).
func (d *Dispatcher) SetRoutingSignals(cost CostFunc, latency LatencyFunc) {
	d.cost = cost
	d.latency = latency
}

// Resolution describes how a request was routed.
type Resolution struct {
	MatchedRule         *model.RouteRule
	Candidates          []model.Provider
	FromSessionAffinity bool
	BoundProviderID     string
	ModelResolved       string
}

// providerSupportsModel checks if a provider can serve the requested model.
// If ModelsSupported is empty or contains "*", any model is supported.
func providerSupportsModel(p model.Provider, targetModel string) bool {
	if p.ModelsSupported == "" || p.ModelsSupported == "*" {
		return true
	}
	for _, m := range strings.Split(p.ModelsSupported, ",") {
		m = strings.TrimSpace(m)
		if m == "*" || strings.EqualFold(m, targetModel) {
			return true
		}
	}
	return false
}

// ResolveProviderModel applies a provider-specific alias after route-rule
// rewriting. Exact aliases are matched case-insensitively so imported
// provider configurations behave consistently with model support checks.
func ResolveProviderModel(p model.Provider, modelName string) string {
	if p.Meta == nil || len(p.Meta.ModelRedirects) == 0 {
		return modelName
	}
	for source, target := range p.Meta.ModelRedirects {
		if strings.EqualFold(strings.TrimSpace(source), strings.TrimSpace(modelName)) {
			target = strings.TrimSpace(target)
			if target != "" {
				return target
			}
		}
	}
	return modelName
}

// orderCandidatesByWeight sorts candidates by Priority ASC. For candidates with the same
// priority, it uses weighted lottery selection without replacement.
func orderCandidatesByWeight(candidates []model.Provider) []model.Provider {
	if len(candidates) <= 1 {
		return candidates
	}

	// Group by priority
	groups := make(map[int][]model.Provider)
	for _, c := range candidates {
		groups[c.Priority] = append(groups[c.Priority], c)
	}

	var priorities []int
	for prio := range groups {
		priorities = append(priorities, prio)
	}
	sort.Ints(priorities)

	var ordered []model.Provider
	for _, prio := range priorities {
		group := groups[prio]
		if len(group) == 1 {
			ordered = append(ordered, group[0])
			continue
		}

		// Weighted random selection without replacement
		remaining := make([]model.Provider, len(group))
		copy(remaining, group)

		for len(remaining) > 0 {
			totalWeight := 0
			for _, p := range remaining {
				w := p.Weight
				if w <= 0 {
					w = 1
				}
				totalWeight += w
			}

			pick := rand.IntN(totalWeight)
			cumulative := 0
			chosenIdx := 0
			for idx, p := range remaining {
				w := p.Weight
				if w <= 0 {
					w = 1
				}
				cumulative += w
				if pick < cumulative {
					chosenIdx = idx
					break
				}
			}

			ordered = append(ordered, remaining[chosenIdx])
			remaining = append(remaining[:chosenIdx], remaining[chosenIdx+1:]...)
		}
	}

	return ordered
}

// Resolve identifies candidate providers ordered by preference.
// Resolve routes a request. strategy selects the tie-break within a priority
// band; an empty or unknown value keeps the historical weighted draw.
func (d *Dispatcher) Resolve(sessionID string, requestedModel string) (*Resolution, error) {
	return d.ResolveWithStrategy(sessionID, requestedModel, StrategyWeight)
}

// RequestKind identifies the semantic type of a routed request.
//
// The router uses it to exclude channels that cannot serve the request at
// all: a channel without a video capability must never receive a video job.
type RequestKind string

const (
	RequestKindChat      RequestKind = "chat"
	RequestKindEmbedding RequestKind = "embedding"
	RequestKindImage     RequestKind = "image"
	RequestKindVideo     RequestKind = "video"
)

// MediaKindOf maps a request kind to the generation capability it needs.
func MediaKindOf(kind RequestKind) (string, bool) {
	switch kind {
	case RequestKindImage:
		return "image", true
	case RequestKindVideo:
		return "video", true
	}
	return "", false
}

// Resolve routes a request using the given candidate strategy.
func (d *Dispatcher) ResolveWithStrategy(sessionID string, requestedModel string, strategy Strategy) (*Resolution, error) {
	return d.ResolveForKind(sessionID, requestedModel, strategy, RequestKindChat)
}

// ResolveWithHeaderStrategy routes a request, honoring an explicit request-header
// strategy if provided, or falling back to the matched rule's strategy when empty.
func (d *Dispatcher) ResolveWithHeaderStrategy(sessionID string, requestedModel string, headerStrategy string) (*Resolution, error) {
	hasExplicit := strings.TrimSpace(headerStrategy) != ""
	return d.resolveForKind(sessionID, requestedModel, ParseStrategy(headerStrategy), hasExplicit, RequestKindChat)
}

// ResolveForKind routes a request, filtering candidates by request kind.
//
// A generation request must only reach a channel that declares the matching
// capability, so the filter is applied before any candidate is offered.
func (d *Dispatcher) ResolveForKind(sessionID string, requestedModel string, strategy Strategy, kind RequestKind) (*Resolution, error) {
	return d.resolveForKind(sessionID, requestedModel, strategy, strategy != "" && strategy != StrategyWeight, kind)
}

func (d *Dispatcher) resolveForKind(sessionID string, requestedModel string, strategy Strategy, explicitStrategy bool, kind RequestKind) (*Resolution, error) {
	allProviders, err := d.store.ListProviders()
	if err != nil {
		return nil, err
	}

	providerMap := make(map[string]model.Provider, len(allProviders))
	for _, p := range allProviders {
		if p.Status == "active" && supportsRequestKind(p, kind) {
			providerMap[p.ID] = p
		}
	}

	rules, _ := d.store.ListRouteRules()

	var matchedRule *model.RouteRule
	for _, r := range rules {
		// A rule limited to other request types does not apply here. Without
		// this check a text rewrite would also rewrite a generation request
		// for the same model name.
		if !r.AppliesToKind(string(kind)) {
			continue
		}
		if matchPattern(r.Pattern, requestedModel) {
			matchedRule = &r
			break
		}
	}

	res := &Resolution{
		MatchedRule:   matchedRule,
		ModelResolved: requestedModel,
	}

	targetModel := requestedModel
	if matchedRule != nil && matchedRule.TargetModel != "" {
		targetModel = matchedRule.TargetModel
		res.ModelResolved = targetModel
	}

	added := make(map[string]bool)

	// 1. Check Session Affinity (only if no matched rule OR matched rule has SessionSticky == true)
	useSessionSticky := true
	if matchedRule != nil {
		useSessionSticky = matchedRule.SessionSticky
	}
	if useSessionSticky && sessionID != "" {
		if boundID, ok := d.sessions.Get(sessionID); ok {
			if p, exists := providerMap[boundID]; exists && !d.cb.IsOpen(boundID) {
				switch {
				case p.Meta != nil && p.Meta.DisableSessionReuse:
					d.sessions.Unbind(sessionID)
				case !providerSupportsModel(p, targetModel):
					// The conversation moved to a model this provider cannot
					// serve. Skipping it here avoids sending a request that is
					// certain to fail just to discover that.
					d.sessions.Unbind(sessionID)
				default:
					res.FromSessionAffinity = true
					res.BoundProviderID = boundID
					res.Candidates = append(res.Candidates, p)
					added[p.ID] = true
				}
			}
		}
	}

	// 2. Add candidates from matched rule
	effectiveStrategy := strategy
	if !explicitStrategy && matchedRule != nil && strings.TrimSpace(matchedRule.Strategy) != "" {
		effectiveStrategy = ParseStrategy(matchedRule.Strategy)
	}

	var ruleCandidates []model.Provider
	if matchedRule != nil {
		for _, pid := range matchedRule.TargetProviderIDs {
			if p, exists := providerMap[pid]; exists && !added[p.ID] && !d.cb.IsOpen(p.ID) {
				ruleCandidates = append(ruleCandidates, p)
				added[p.ID] = true
			}
		}
		if len(ruleCandidates) > 1 && effectiveStrategy != "" && effectiveStrategy != StrategyWeight {
			ruleCandidates = OrderCandidatesFlat(ruleCandidates, effectiveStrategy, targetModel, d.cost, d.latency)
		}
	}
	res.Candidates = append(res.Candidates, ruleCandidates...)

	// 3. Append remaining active healthy providers, preferring those that support targetModel
	var supportedOthers []model.Provider
	var generalOthers []model.Provider
	for _, p := range allProviders {
		if p.Status == "active" && !added[p.ID] && !d.cb.IsOpen(p.ID) && supportsRequestKind(p, kind) {
			if providerSupportsModel(p, targetModel) {
				supportedOthers = append(supportedOthers, p)
			} else {
				generalOthers = append(generalOthers, p)
			}
			added[p.ID] = true
		}
	}

	// Order same-priority providers by the selected strategy. Priority remains
	// the primary key: an operator's explicit ordering is never overridden by a
	// cost or latency heuristic.
	res.Candidates = append(res.Candidates, orderCandidates(supportedOthers, effectiveStrategy, targetModel, d.cost, d.latency)...)
	res.Candidates = append(res.Candidates, orderCandidates(generalOthers, effectiveStrategy, targetModel, d.cost, d.latency)...)

	return res, nil
}

// supportsRequestKind reports whether a channel can serve the request type.
//
// Generation channels declare their capabilities in the plugin manifest; a
// channel without a matching declaration cannot take the job.
func supportsRequestKind(p model.Provider, kind RequestKind) bool {
	mediaKind, isMedia := MediaKindOf(kind)
	if !isMedia {
		return true
	}
	spec, ok := driver.SpecFor(p.Driver)
	if !ok {
		return false
	}
	return spec.Media.SupportsKind(driver.MediaKind(mediaKind))
}

// MatchPattern matches a model name against a pattern.
// Syntax rules:
// - "glob:<pattern>" or contains glob metachars (*, ?) without regex prefix -> filepath.Match
// - "regex:<pattern>" or "^..." -> regexp.Match
// - "" or "*" matches everything.
func MatchPattern(pattern, modelName string) bool {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" || pattern == "*" {
		return true
	}

	// Explicit glob prefix
	if strings.HasPrefix(pattern, "glob:") {
		pat := strings.TrimPrefix(pattern, "glob:")
		matched, err := filepath.Match(pat, modelName)
		return err == nil && matched
	}

	// Explicit regex prefix
	if strings.HasPrefix(pattern, "regex:") {
		pat := strings.TrimPrefix(pattern, "regex:")
		return matchRegex(pat, modelName)
	}

	// Anchor regex pattern
	if strings.HasPrefix(pattern, "^") || strings.HasSuffix(pattern, "$") {
		return matchRegex(pattern, modelName)
	}

	// Contains glob wildcard?
	if strings.ContainsAny(pattern, "*?[") {
		if matched, err := filepath.Match(pattern, modelName); err == nil {
			return matched
		}
	}

	// Fallback to exact match or regex
	if strings.EqualFold(pattern, modelName) {
		return true
	}
	return matchRegex(pattern, modelName)
}

func matchRegex(pattern, modelName string) bool {
	if val, ok := regexCache.Load(pattern); ok {
		if re, isRe := val.(*regexp.Regexp); isRe {
			return re.MatchString(modelName)
		}
	} else if re, err := regexp.Compile(pattern); err == nil {
		regexCache.Store(pattern, re)
		return re.MatchString(modelName)
	}
	return false
}

func matchPattern(pattern, modelName string) bool {
	return MatchPattern(pattern, modelName)
}
