package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/yambrouter/yambrouter/internal/db"
	"github.com/yambrouter/yambrouter/internal/driver"
	"github.com/yambrouter/yambrouter/internal/model"
	"github.com/yambrouter/yambrouter/internal/router"
)

// GetOverviewSeries returns bucketed traffic with success rate, P95 and the
// number of latency samples behind each figure.
func (a *AdminHandler) GetOverviewSeries(w http.ResponseWriter, r *http.Request) {
	hours, _ := strconv.Atoi(r.URL.Query().Get("hours"))
	if hours <= 0 {
		hours = 24
	}
	if hours > 720 {
		hours = 720
	}

	bucketMinutes := 60
	switch {
	case hours <= 6:
		bucketMinutes = 5
	case hours <= 48:
		bucketMinutes = 60
	default:
		bucketMinutes = 240
	}

	since := time.Now().Add(-time.Duration(hours) * time.Hour)
	points, window, err := a.store.OverviewSeries(since, bucketMinutes)
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	jsonResponse(w, map[string]any{
		"window_hours":   hours,
		"bucket_minutes": bucketMinutes,
		"points":         points,
		"window":         window,
	})
}

// GetChannelDetail aggregates what the channel detail page needs: the
// provider record, its probe record, its circuit state, quota, declared
// resources and recent traffic. Each part is optional so a partially
// configured channel still renders.
func (a *AdminHandler) GetChannelDetail(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/v1/providers/")
	id := strings.TrimSuffix(rest, "/detail")
	if id == "" {
		jsonError(w, "missing provider id", http.StatusBadRequest)
		return
	}

	provider, err := a.store.GetProvider(id)
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if provider == nil {
		jsonError(w, "provider not found", http.StatusNotFound)
		return
	}

	masked := *provider
	masked.APIKey = maskAPIKey(masked.APIKey)
	masked.ManagementKey = maskAPIKey(masked.ManagementKey)
	if masked.Meta != nil && masked.Meta.QuotaWindow != nil && masked.Meta.QuotaWindow.Enabled {
		db.SyncWindowConfig(&masked, time.Now())
	}

	resources := make([]map[string]any, 0)
	if plugin, ok := driver.Lookup(provider.Driver); ok {
		for _, resource := range plugin.Spec().Resources {
			resources = append(resources, map[string]any{
				"id":    resource.ID,
				"title": resource.Title,
				"type":  resource.Type,
			})
		}
	}

	resp := map[string]any{
		"provider":     masked,
		"resources":    resources,
		"updated_at":   provider.UpdatedAt,
		"quota":        masked.Quota,
		"recent":       nil,
		"notices":      []any{},
		"probe_history": []any{},
	}

	if a.management != nil {
		notices := make([]any, 0)
		for _, snapshot := range a.management.SnapshotsForProvider(id) {
			for _, notice := range snapshot.Notices {
				notices = append(notices, notice)
			}
		}
		resp["notices"] = notices
	}

	if a.health != nil {
		for _, record := range a.health.Snapshot() {
			if record.ProviderID == id {
				resp["health"] = record
				break
			}
		}
		history := a.health.History(id)
		items := make([]any, len(history))
		for i := range history {
			items[i] = history[i]
		}
		resp["probe_history"] = items
	}

	if a.cb != nil {
		snapshot := a.cb.Snapshot([]model.Provider{*provider})
		if len(snapshot.Items) > 0 {
			resp["circuit"] = snapshot.Items[0]
		}
	}

	since := time.Now().Add(-24 * time.Hour)
	requests, failures, p95Ms, samples, statsErr := a.store.ProviderWindowStats(id, since)
	if statsErr == nil {
		successRate := 0.0
		if requests > 0 {
			successRate = float64(requests-failures) / float64(requests) * 100
		}
		resp["recent"] = map[string]any{
			"requests":     requests,
			"success_rate": successRate,
			"p95_ms":       p95Ms,
			"samples":      samples,
		}
	}

	jsonResponse(w, resp)
}

// GetMediaModels lists the generation models available through active
// channels, derived from the plugin capability declaration plus the provider's
// model list. The console uses it for filters and the create-task form.
func (a *AdminHandler) GetMediaModels(w http.ResponseWriter, r *http.Request) {
	providers, err := a.store.ListProviders()
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}

	items := make([]map[string]any, 0)
	seen := map[string]bool{}
	for _, provider := range providers {
		if provider.Status == "disabled" {
			continue
		}
		plugin, ok := driver.Lookup(provider.Driver)
		if !ok {
			continue
		}
		spec := plugin.Spec()
		kinds := spec.Media.KindList()
		if len(kinds) == 0 {
			continue
		}
		models := splitModels(provider.ModelsSupported)
		for _, kind := range kinds {
			for _, modelName := range models {
				key := string(kind) + "|" + modelName + "|" + provider.ID
				if seen[key] {
					continue
				}
				seen[key] = true
				items = append(items, map[string]any{
					"model":         modelName,
					"kind":          string(kind),
					"provider_id":   provider.ID,
					"provider_name": provider.Name,
				})
			}
		}
	}

	jsonResponse(w, map[string]any{"items": items})
}

func splitModels(raw string) []string {
	out := make([]string, 0)
	for _, part := range strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\n' || r == '\t'
	}) {
		name := strings.TrimSpace(part)
		if name == "" || name == "*" {
			continue
		}
		out = append(out, name)
	}
	return out
}

func providerSupportsModel(provider model.Provider, modelName string) bool {
	raw := strings.TrimSpace(provider.ModelsSupported)
	if raw == "" || raw == "*" {
		return true
	}
	for _, candidate := range splitModels(raw) {
		if router.MatchPattern(candidate, modelName) {
			return true
		}
	}
	return false
}

func providerSupportsKind(provider model.Provider, kind string) bool {
	// Media declarations constrain generation requests only. A channel that can
	// generate images still serves ordinary chat and embedding requests.
	if kind != "image" && kind != "video" {
		return true
	}
	plugin, ok := driver.Lookup(provider.Driver)
	if !ok {
		return true
	}
	spec := plugin.Spec()
	if len(spec.Media.KindList()) == 0 {
		return true
	}
	for _, supported := range spec.Media.KindList() {
		if string(supported) == kind {
			return true
		}
	}
	return false
}

func protocolForProvider(provider model.Provider) string {
	for _, endpoint := range provider.Endpoints {
		if endpoint.APIFormat != "" {
			return endpoint.APIFormat
		}
	}
	return string(provider.Protocol)
}

// draftSimulation is the body of a draft simulate request.
type draftSimulation struct {
	Model     string            `json:"model"`
	SessionID string            `json:"session_id"`
	Kind      string            `json:"kind"`
	Draft     bool              `json:"draft"`
	Rules     []model.RouteRule `json:"rules,omitempty"`
}

// simulateDraft resolves a request against the supplied rule list without
// writing anything, and explains every candidate that was excluded.
func (a *AdminHandler) simulateDraft(req draftSimulation) (map[string]any, error) {
	providers, err := a.store.ListProviders()
	if err != nil {
		return nil, err
	}

	rules := req.Rules
	if len(rules) == 0 {
		rules, err = a.store.ListRouteRules()
		if err != nil {
			return nil, err
		}
	}

	kind := req.Kind
	if kind == "" {
		kind = "chat"
	}
	modelRequested := req.Model
	if modelRequested == "" {
		modelRequested = "claude-3-7-sonnet"
	}

	var matched *model.RouteRule
	modelResolved := modelRequested
	for i := range rules {
		rule := &rules[i]
		if !rule.AppliesToKind(kind) {
			continue
		}
		if router.MatchPattern(rule.Pattern, modelRequested) {
			matched = rule
			if rule.TargetModel != "" {
				modelResolved = rule.TargetModel
			}
			break
		}
	}

	ordered := make([]model.Provider, 0, len(providers))
	if matched != nil && len(matched.TargetProviderIDs) > 0 {
		byID := make(map[string]model.Provider, len(providers))
		for _, provider := range providers {
			byID[provider.ID] = provider
		}
		for _, id := range matched.TargetProviderIDs {
			if provider, ok := byID[id]; ok {
				ordered = append(ordered, provider)
			}
		}
		if matched.Strategy != "" && matched.Strategy != "weight" {
			ordered = router.OrderCandidatesFlat(ordered, router.ParseStrategy(matched.Strategy), modelResolved, nil, func(p model.Provider) int64 { return p.LastLatencyMs })
		}
	} else {
		ordered = append(ordered, providers...)
		if matched != nil && matched.Strategy != "" && matched.Strategy != "weight" {
			ordered = router.OrderCandidatesFlat(ordered, router.ParseStrategy(matched.Strategy), modelResolved, nil, func(p model.Provider) int64 { return p.LastLatencyMs })
		}
	}

	candidates := make([]map[string]any, 0, len(ordered))
	exclusions := make([]map[string]any, 0)
	selectedID := ""
	selectedProtocol := ""
	now := time.Now()
	for _, provider := range ordered {
		excludedReason := ""
		switch {
		case provider.Status == "disabled":
			excludedReason = "渠道已停用"
		case provider.Status == "circuit_broken":
			excludedReason = "渠道处于熔断隔离"
		case driver.BlocksNow(provider.Quota, driver.QuotaModeForProvider(&provider), now):
			excludedReason = "渠道额度或当前周期窗口已耗尽"
		case !providerSupportsModel(provider, modelResolved):
			excludedReason = "模型不在该渠道支持范围内"
		case !providerSupportsKind(provider, kind):
			excludedReason = "渠道不支持该请求类型"
		}

		selected := excludedReason == "" && selectedID == ""
		if selected {
			selectedID = provider.ID
			selectedProtocol = protocolForProvider(provider)
		}
		candidate := map[string]any{
			"id":               provider.ID,
			"name":             provider.Name,
			"priority":         provider.Priority,
			"weight":           provider.Weight,
			"status":           provider.Status,
			"models_supported": provider.ModelsSupported,
			"protocol":         protocolForProvider(provider),
			"selected":         selected,
		}
		if excludedReason != "" {
			candidate["excluded_reason"] = excludedReason
			exclusions = append(exclusions, map[string]any{
				"provider_id":   provider.ID,
				"provider_name": provider.Name,
				"reason":        excludedReason,
			})
		}
		candidates = append(candidates, candidate)
	}

	notes := make([]string, 0)
	if selectedID == "" {
		notes = append(notes, "没有可用候选渠道；保存后请求会失败或被拒绝。")
	}
	if req.SessionID != "" {
		notes = append(notes, "草稿模拟不读取会话亲和绑定，实际请求可能优先复用已绑定的渠道。")
	}

	var matchedRule any
	if matched != nil {
		matchedRule = map[string]any{"id": matched.ID, "name": matched.Name}
	}

	return map[string]any{
		"model_requested":       modelRequested,
		"model_resolved":        modelResolved,
		"matched_rule":          matchedRule,
		"from_session_affinity": false,
		"candidates":            candidates,
		"exclusions":            exclusions,
		"selected_provider_id":  selectedID,
		"selected_protocol":     selectedProtocol,
		"notes":                 notes,
	}, nil
}

// decodeDraftSimulation reads a draft simulation body.
func decodeDraftSimulation(r *http.Request) (draftSimulation, error) {
	var req draftSimulation
	err := json.NewDecoder(r.Body).Decode(&req)
	return req, err
}
