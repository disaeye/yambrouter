package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/yambrouter/yambrouter/internal/adminauth"
	"github.com/yambrouter/yambrouter/internal/config"
	"github.com/yambrouter/yambrouter/internal/db"
	"github.com/yambrouter/yambrouter/internal/driver"
	"github.com/yambrouter/yambrouter/internal/gen"
	"github.com/yambrouter/yambrouter/internal/importer"
	"github.com/yambrouter/yambrouter/internal/keylimit"
	"github.com/yambrouter/yambrouter/internal/llm/ir"
	"github.com/yambrouter/yambrouter/internal/llm/pipeline"
	"github.com/yambrouter/yambrouter/internal/metrics"
	"github.com/yambrouter/yambrouter/internal/mgmt"
	"github.com/yambrouter/yambrouter/internal/model"
	"github.com/yambrouter/yambrouter/internal/pricing"
	"github.com/yambrouter/yambrouter/internal/resilience"
	"github.com/yambrouter/yambrouter/internal/responsecache"
	"github.com/yambrouter/yambrouter/internal/router"
	"github.com/yambrouter/yambrouter/internal/session"
	"github.com/yambrouter/yambrouter/internal/timeseries"
	"github.com/yambrouter/yambrouter/internal/trace"
	"github.com/yambrouter/yambrouter/internal/transport"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type AdminHandler struct {
	store      *db.Store
	sessions   *session.Store
	cb         *resilience.CircuitBreaker
	dispatcher *router.Dispatcher
	startTime  time.Time

	// health exposes background probe results, when probing is enabled.
	health *resilience.HealthTracker
	// modelHealth exposes per-(provider, model) availability observations.
	modelHealth *resilience.ModelHealthTracker
	// modelProber runs a real minimal inference probe for one (provider, model).
	modelProber func(ctx context.Context, p model.Provider, requestedModel string) resilience.ModelHealthRecord
	// probeNow triggers an immediate probe round.
	probeNow func()
	// keyLimits exposes live per-key usage.
	keyLimits *keylimit.Limiter
	// onConfigChanged notifies the data plane that configuration was replaced.
	onConfigChanged func()
	// series supplies windowed metrics.
	series *timeseries.Ring
	// traces records per-request execution spans.
	traces *trace.Recorder
	// cache serves repeated identical requests.
	cache *responsecache.Cache
	// adminAuth manages control-plane tokens.
	adminAuth *adminauth.Store
	// pluginDirPath is where plugin manifests are read and written.
	pluginDirPath string
	// management serves the management plane: normalized upstream resources
	// and the actions the console can trigger.
	management *mgmt.Manager
	// generations runs and tracks generation tasks.
	generations *gen.Executor
	// retryPolicy is the retry budget the data plane runs with, reported to
	// the console so the resilience page shows real values.
	retryPolicy pipeline.RetryPolicy
	// prices is the model price table, exposed for cost reporting and editing.
	prices *pricing.Table
	// mediaPrices is the generation price table, exposed for the same reason.
	mediaPrices *pricing.MediaTable
	// transports manages per-provider HTTP clients and proxy resolution.
	transports *transport.Manager
	// actorFromContext reads the acting token's name from a request context.
	// Set by the server, which owns that context key.
	actorFromContext func(context.Context) string
	// scopeFromContext reads the acting token's scope.
	scopeFromContext func(context.Context) string
}

// SetSeries attaches the metric ring.
func (a *AdminHandler) SetSeries(r *timeseries.Ring) { a.series = r }

// SetKeyLimits attaches the per-key limiter for observability.
func (a *AdminHandler) SetKeyLimits(l *keylimit.Limiter) { a.keyLimits = l }

// SetConfigChangeHook registers a callback invoked after a restore.
func (a *AdminHandler) SetConfigChangeHook(fn func()) { a.onConfigChanged = fn }

// SetHealthSource attaches the health tracker.
func (a *AdminHandler) SetHealthSource(h *resilience.HealthTracker) { a.health = h }

// SetModelHealth attaches the per-(provider, model) availability tracker.
func (a *AdminHandler) SetModelHealth(m *resilience.ModelHealthTracker) { a.modelHealth = m }

// SetModelProber attaches the real inference model prober.
func (a *AdminHandler) SetModelProber(fn func(ctx context.Context, p model.Provider, requestedModel string) resilience.ModelHealthRecord) {
	a.modelProber = fn
}

// SetProbeTrigger attaches the on-demand probe trigger.
func (a *AdminHandler) SetProbeTrigger(fn func()) { a.probeNow = fn }

// SetRetryPolicy records the retry budget the data plane enforces, so the
// resilience page reports the values in force instead of an editable copy.
func (a *AdminHandler) SetRetryPolicy(p pipeline.RetryPolicy) { a.retryPolicy = p }

// SetTransports attaches the transport manager for proxy resolution and cache invalidation.
func (a *AdminHandler) SetTransports(t *transport.Manager) { a.transports = t }

func NewAdminHandler(store *db.Store, sessions *session.Store, cb *resilience.CircuitBreaker, dispatcher *router.Dispatcher) *AdminHandler {
	return &AdminHandler{
		store:      store,
		sessions:   sessions,
		cb:         cb,
		dispatcher: dispatcher,
		startTime:  time.Now(),
	}
}

// GetOverview returns summary metrics.
func (a *AdminHandler) GetOverview(w http.ResponseWriter, r *http.Request) {
	stats, err := a.store.GetStats()
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	stats.ActiveSessions = a.sessions.Count()
	stats.UptimeSeconds = int(time.Since(a.startTime).Seconds())
	stats.DroppedLogs = metrics.DroppedLogs()

	// Attach the live window so the console is not limited to lifetime totals,
	// which fall whenever old audit rows are pruned.
	if a.series != nil {
		w5 := a.series.Aggregate(5)
		stats.RequestsLast5m = w5.Requests
		stats.QPSLast5m = w5.QPS
		stats.P95Ms = w5.P95Ms
		stats.ErrorRate = w5.ErrorRate
	}
	jsonResponse(w, stats)
}

// maskAPIKey masks an api key, keeping only the last 4 characters.
func maskAPIKey(key string) string {
	if len(key) <= 4 {
		return "****"
	}
	return strings.Repeat("*", len(key)-4) + key[len(key)-4:]
}

// ListProviders returns all configured providers with masked api_keys.
func (a *AdminHandler) ListProviders(w http.ResponseWriter, r *http.Request) {
	list, err := a.store.ListProviders()
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	res := make([]model.Provider, len(list))
	copy(res, list)
	for i := range res {
		res[i].APIKey = maskAPIKey(res[i].APIKey)
		res[i].ManagementKey = maskAPIKey(res[i].ManagementKey)
	}
	jsonResponse(w, map[string]interface{}{
		"items": res,
		"total": len(res),
	})
}

// SaveProvider creates or updates a provider.
func (a *AdminHandler) SaveProvider(w http.ResponseWriter, r *http.Request) {
	var p model.Provider
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	if p.Name == "" || p.BaseURL == "" {
		jsonError(w, "name and base_url are required", http.StatusBadRequest)
		return
	}

	// Reject a write against a version the operator did not see. Two console
	// sessions editing the same channel must not silently overwrite each other.
	if p.ID != "" && !p.ExpectedUpdatedAt.IsZero() {
		existing, err := a.store.GetProvider(p.ID)
		if err == nil && existing != nil && existing.UpdatedAt.After(p.ExpectedUpdatedAt.Add(time.Millisecond)) {
			jsonError(w, "配置已被其他操作修改，请重新加载后再保存", http.StatusConflict)
			return
		}
	}

	// If editing an existing provider, preserve server-owned fields the form may omit
	if p.ID != "" {
		existing, err := a.store.GetProvider(p.ID)
		if err == nil && existing != nil {
			if p.APIKey == "" || strings.HasPrefix(p.APIKey, "*") {
				p.APIKey = existing.APIKey // empty/masked key means "keep"
			}
			if p.ManagementKey == "" || strings.HasPrefix(p.ManagementKey, "*") {
				p.ManagementKey = existing.ManagementKey
			}
			if p.Status == "" {
				p.Status = existing.Status // omitted status must not silently disable the provider
			}
			if p.ModelsSupported == "" {
				p.ModelsSupported = existing.ModelsSupported
			}
			if p.Quota == nil {
				p.Quota = existing.Quota
			}
		}
	}
	if p.Status == "" {
		p.Status = "active" // new providers default to active
	}
	if p.Meta != nil && p.Meta.QuotaWindow != nil && p.Meta.QuotaWindow.Enabled {
		db.SyncWindowConfig(&p, time.Now())
	}

	// Validate the capability surface. A malformed protocol name would
	// otherwise silently remove the provider from every routing decision.
	if err := validateProviderSurface(&p); err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}

	if err := a.store.UpsertProvider(&p); err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	p.APIKey = maskAPIKey(p.APIKey)
	p.ManagementKey = maskAPIKey(p.ManagementKey)
	jsonResponse(w, p)
}

// validateProviderSurface checks the configured endpoints and per-model
// protocol overrides.
func validateProviderSurface(p *model.Provider) error {
	seen := map[string]bool{}
	for i, ep := range p.Endpoints {
		if ep.APIFormat == "" {
			return fmt.Errorf("endpoints[%d]: api_format is required", i)
		}
		if _, ok := ir.ParseAPIFormat(ep.APIFormat); !ok {
			return fmt.Errorf("endpoints[%d]: unsupported api_format %q", i, ep.APIFormat)
		}
		if seen[ep.APIFormat] {
			return fmt.Errorf("endpoints[%d]: duplicate api_format %q", i, ep.APIFormat)
		}
		seen[ep.APIFormat] = true
		if ep.Path != "" && !strings.HasPrefix(ep.Path, "/") {
			return fmt.Errorf("endpoints[%d]: path must start with '/'", i)
		}
		if strings.HasPrefix(ep.Path, "http://") || strings.HasPrefix(ep.Path, "https://") {
			return fmt.Errorf("endpoints[%d]: path must not be a full URL", i)
		}
	}

	modelSeen := map[string]bool{}
	for i, mp := range p.ModelProtocols {
		if mp.Model == "" {
			return fmt.Errorf("model_protocols[%d]: model is required", i)
		}
		if modelSeen[mp.Model] {
			return fmt.Errorf("model_protocols[%d]: duplicate model %q", i, mp.Model)
		}
		modelSeen[mp.Model] = true
		if !mp.IsEnabled() {
			continue
		}
		if len(mp.APIFormats) == 0 {
			return fmt.Errorf("model_protocols[%d] (%s): at least one api_format is required", i, mp.Model)
		}
		for _, raw := range mp.APIFormats {
			if _, ok := ir.ParseAPIFormat(raw); !ok {
				return fmt.Errorf("model_protocols[%d] (%s): unsupported api_format %q", i, mp.Model, raw)
			}
		}
	}
	return nil
}

// DeleteProvider deletes a provider by ID.
func (a *AdminHandler) DeleteProvider(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/v1/providers/")
	if id == "" {
		jsonError(w, "missing provider id", http.StatusBadRequest)
		return
	}
	if err := a.store.DeleteProvider(id); err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	jsonResponse(w, map[string]string{"status": "deleted"})
}

// BatchDeleteProviders deletes multiple providers by IDs.
// BatchDeleteProviders deletes several channels and reports each outcome.
func (a *AdminHandler) BatchDeleteProviders(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs []string `json:"ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	if len(req.IDs) == 0 {
		jsonResponse(w, map[string]interface{}{"deleted_count": 0, "results": []any{}})
		return
	}
	// Delete one by one so a partial failure names the channels that survive
	// instead of reporting one opaque error for the whole selection.
	results := make([]map[string]any, 0, len(req.IDs))
	deleted := 0
	for _, id := range req.IDs {
		if err := a.store.DeleteProvider(id); err != nil {
			results = append(results, map[string]any{"id": id, "ok": false, "error": err.Error()})
			continue
		}
		deleted++
		results = append(results, map[string]any{"id": id, "ok": true})
	}
	jsonResponse(w, map[string]interface{}{
		"status":        "success",
		"deleted_count": deleted,
		"results":       results,
	})
}

// BatchUpdateProviderStatus enables or disables several channels. Each
// channel is updated independently so the console can retry only failures.
func (a *AdminHandler) BatchUpdateProviderStatus(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs    []string `json:"ids"`
		Status string   `json:"status"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	if req.Status != "active" && req.Status != "disabled" {
		jsonError(w, "status must be active or disabled", http.StatusBadRequest)
		return
	}
	results := make([]map[string]any, 0, len(req.IDs))
	updated := 0
	for _, id := range req.IDs {
		p, err := a.store.GetProvider(id)
		if err != nil || p == nil {
			results = append(results, map[string]any{"id": id, "ok": false, "error": "渠道不存在"})
			continue
		}
		p.Status = req.Status
		if err := a.store.UpsertProvider(p); err != nil {
			results = append(results, map[string]any{"id": id, "ok": false, "error": err.Error()})
			continue
		}
		updated++
		results = append(results, map[string]any{"id": id, "ok": true})
	}
	jsonResponse(w, map[string]any{
		"status":        "success",
		"updated_count": updated,
		"results":       results,
	})
}

// ListDriverSpecs returns all installed channel plugins and their metadata.
//
// The console builds its picker from this list, so a plugin added by dropping
// a manifest into the plugin directory appears in the UI with no code change
// on either side.
func (a *AdminHandler) ListDriverSpecs(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("raw") == "manifest" {
		// Export installed plugins as manifests, so an operator can copy one
		// into the plugin directory as the starting point for a customisation.
		jsonResponse(w, map[string]interface{}{
			"items": driver.ExportedManifests(r.URL.Query().Get("builtin") == "true"),
		})
		return
	}
	jsonResponse(w, map[string]interface{}{
		"items": driver.ListSpecs(),
	})
}

// PingProvider tests connectivity and measures latency using the provider's driver.
func (a *AdminHandler) PingProvider(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1/providers/"), "/ping")
	id = strings.TrimSuffix(id, "/test")
	p, err := a.store.GetProvider(id)
	if err != nil || p == nil {
		jsonError(w, "provider not found", http.StatusNotFound)
		return
	}

	d := driver.Get(p.Driver)
	latency, pingErr := d.Ping(r.Context(), p)

	_ = a.store.UpdateProviderLatency(p.ID, latency)

	res := map[string]interface{}{
		"provider_id": p.ID,
		"latency_ms":  latency,
		"healthy":     pingErr == nil,
	}
	if pingErr != nil {
		res["error"] = pingErr.Error()
	}
	jsonResponse(w, res)
}

// FetchProviderQuota queries the balance/quota for a single provider.
func (a *AdminHandler) FetchProviderQuota(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1/providers/"), "/quota")
	p, err := a.store.GetProvider(id)
	if err != nil || p == nil {
		jsonError(w, "provider not found", http.StatusNotFound)
		return
	}

	d := driver.Get(p.Driver)
	quota, qErr := d.FetchQuota(r.Context(), p)
	if qErr != nil {
		jsonResponse(w, map[string]interface{}{
			"provider_id": p.ID,
			"error":       qErr.Error(),
			"quota":       p.Quota,
		})
		return
	}

	now := time.Now()
	quota.CalibratedAt = &now
	quota.CalibratedSource = "upstream"
	if p.Meta != nil && p.Meta.QuotaWindow != nil && p.Meta.QuotaWindow.Enabled {
		quota.WindowKind = p.Meta.QuotaWindow.Kind
		quota.WindowMetric = p.Meta.QuotaWindow.Metric
		quota.WindowLimit = quota.Total
		quota.WindowUsed = quota.Used
		if quota.ResetAt == nil {
			next := db.NextWindowReset(p.Meta.QuotaWindow, now)
			quota.ResetAt = &next
		}
		if quota.WindowStartedAt == nil {
			quota.WindowStartedAt = &now
		}
	}

	_ = a.store.UpdateProviderQuota(p.ID, quota)
	jsonResponse(w, map[string]interface{}{
		"provider_id": p.ID,
		"quota":       quota,
	})
}

// CalibrateProviderQuota manually calibrates or resets a provider's quota window.
func (a *AdminHandler) CalibrateProviderQuota(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		jsonError(w, "missing provider id", http.StatusBadRequest)
		return
	}
	var req db.CalibrateQuotaInput
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	quota, err := a.store.CalibrateProviderQuota(id, req)
	if err != nil {
		status := http.StatusInternalServerError
		if strings.Contains(err.Error(), "not found") {
			status = http.StatusNotFound
		}
		jsonError(w, err.Error(), status)
		return
	}
	jsonResponse(w, map[string]any{
		"provider_id": id,
		"quota":       quota,
	})
}

// FetchProviderModels queries the model list an upstream currently serves.
//
// The request may name a stored provider (its saved credential is reused) or
// carry a base URL and key directly, which is what the create form needs
// before the channel exists. Form fields win over the stored provider, so an
// operator can retarget the fetch without saving first. Nothing is persisted
// here — the operator reviews and saves through the normal provider form.
func (a *AdminHandler) FetchProviderModels(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ProviderID string           `json:"provider_id"`
		BaseURL    string           `json:"base_url"`
		APIKey     string           `json:"api_key"`
		Driver     string           `json:"driver"`
		Protocol   string           `json:"protocol"`
		Endpoints  []model.Endpoint `json:"endpoints"`
		ProxyID    string           `json:"proxy_id"`
		ProxyURL   string           `json:"proxy_url"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && err.Error() != "EOF" {
		jsonError(w, "invalid payload: "+err.Error(), http.StatusBadRequest)
		return
	}

	p := &model.Provider{}
	if req.ProviderID != "" {
		stored, err := a.store.GetProvider(req.ProviderID)
		if err != nil || stored == nil {
			jsonError(w, "provider not found", http.StatusNotFound)
			return
		}
		p = stored
	}
	if req.BaseURL != "" {
		p.BaseURL = req.BaseURL
	}
	if req.APIKey != "" {
		p.APIKey = req.APIKey
	}
	if req.Driver != "" {
		p.Driver = req.Driver
	}
	if req.Protocol != "" {
		p.Protocol = req.Protocol
	}
	if len(req.Endpoints) > 0 {
		p.Endpoints = req.Endpoints
	}
	if req.ProxyID != "" || req.ProxyURL != "" {
		var metaCopy model.ProviderMeta
		if p.Meta != nil {
			metaCopy = *p.Meta
		}
		if req.ProxyID != "" {
			metaCopy.ProxyID = req.ProxyID
		}
		if req.ProxyURL != "" {
			metaCopy.ProxyURL = req.ProxyURL
		}
		p.Meta = &metaCopy
	}
	if strings.TrimSpace(p.BaseURL) == "" {
		jsonError(w, "base_url is required", http.StatusBadRequest)
		return
	}

	d := driver.Get(p.Driver)
	items, mErr := d.FetchModels(r.Context(), p)
	if mErr != nil {
		jsonError(w, mErr.Error(), http.StatusBadGateway)
		return
	}
	jsonResponse(w, map[string]interface{}{
		"count": len(items),
		"items": items,
	})
}

// RefreshAllQuotas queries quota for all providers concurrently.
func (a *AdminHandler) RefreshAllQuotas(w http.ResponseWriter, r *http.Request) {
	list, err := a.store.ListProviders()
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}

	type result struct {
		ID    string               `json:"id"`
		Quota *model.ProviderQuota `json:"quota,omitempty"`
		Error string               `json:"error,omitempty"`
	}
	results := make([]result, len(list))

	var wg sync.WaitGroup
	for i := range list {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			prov := &list[idx]
			d := driver.Get(prov.Driver)
			q, qErr := d.FetchQuota(r.Context(), prov)
			if qErr != nil {
				results[idx] = result{ID: prov.ID, Error: qErr.Error()}
			} else {
				_ = a.store.UpdateProviderQuota(prov.ID, q)
				results[idx] = result{ID: prov.ID, Quota: q}
			}
		}(i)
	}
	wg.Wait()

	jsonResponse(w, map[string]interface{}{
		"results": results,
		"total":   len(results),
	})
}

// PingAllProviders tests connectivity for all active providers concurrently.
func (a *AdminHandler) PingAllProviders(w http.ResponseWriter, r *http.Request) {
	list, err := a.store.ListProviders()
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}

	type pingResult struct {
		ID        string `json:"id"`
		LatencyMs int64  `json:"latency_ms"`
		Healthy   bool   `json:"healthy"`
		Error     string `json:"error,omitempty"`
	}
	results := make([]pingResult, len(list))

	var wg sync.WaitGroup
	for i := range list {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			prov := &list[idx]
			d := driver.Get(prov.Driver)
			lat, pErr := d.Ping(r.Context(), prov)
			if pErr != nil {
				results[idx] = pingResult{ID: prov.ID, LatencyMs: lat, Healthy: false, Error: pErr.Error()}
			} else {
				_ = a.store.UpdateProviderLatency(prov.ID, lat)
				results[idx] = pingResult{ID: prov.ID, LatencyMs: lat, Healthy: true}
			}
		}(i)
	}
	wg.Wait()

	jsonResponse(w, map[string]interface{}{
		"results": results,
		"total":   len(results),
	})
}

// TestProvider tests provider connectivity (backward compatibility).
func (a *AdminHandler) TestProvider(w http.ResponseWriter, r *http.Request) {
	a.PingProvider(w, r)
}

// ListRouteRules returns all routing rules.
// ListRouteRules returns all routing rules ordered by created_at ASC.
func (a *AdminHandler) ListRouteRules(w http.ResponseWriter, r *http.Request) {
	rules, err := a.store.ListRouteRules()
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if rules == nil {
		rules = []model.RouteRule{}
	}
	jsonResponse(w, rules)
}

// SaveRouteRule creates or updates a route rule.
func (a *AdminHandler) SaveRouteRule(w http.ResponseWriter, r *http.Request) {
	var rule model.RouteRule
	if err := json.NewDecoder(r.Body).Decode(&rule); err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	if rule.Pattern != "" && rule.Pattern != "*" {
		if _, err := regexp.Compile(rule.Pattern); err != nil {
			jsonError(w, "invalid pattern: "+err.Error(), http.StatusBadRequest)
			return
		}
	}
	if rule.ID != "" && !rule.ExpectedUpdatedAt.IsZero() {
		existing, err := a.store.GetRouteRule(rule.ID)
		if err == nil && existing != nil && existing.UpdatedAt.After(rule.ExpectedUpdatedAt.Add(time.Millisecond)) {
			jsonError(w, "规则已被其他操作修改，请重新加载后再保存", http.StatusConflict)
			return
		}
	}
	if err := a.store.UpsertRouteRule(&rule); err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	jsonResponse(w, rule)
}

// DeleteRouteRule deletes a route rule.
func (a *AdminHandler) DeleteRouteRule(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/v1/routes/")
	if id == "" {
		jsonError(w, "missing route id", http.StatusBadRequest)
		return
	}
	if err := a.store.DeleteRouteRule(id); err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	jsonResponse(w, map[string]string{"status": "deleted"})
}

// ListDecisionLogs returns paginated audit logs.
func (a *AdminHandler) ListDecisionLogs(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	if limit <= 0 {
		limit = 50
	}
	if limit > db.MaxLogPageSize {
		limit = db.MaxLogPageSize
	}
	if offset < 0 {
		offset = 0
	}

	filter, err := parseLogFilter(r)
	if err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}

	logs, total, err := a.store.ListDecisionLogs(filter, limit, offset)
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if logs == nil {
		logs = []model.DecisionLog{}
	}
	jsonResponse(w, map[string]interface{}{
		"items":  logs,
		"total":  total,
		"limit":  limit,
		"offset": offset,
	})
}

// parseLogFilter reads the audit-log query parameters.
func parseLogFilter(r *http.Request) (db.DecisionLogFilter, error) {
	q := r.URL.Query()
	f := db.DecisionLogFilter{
		ID:         strings.TrimSpace(q.Get("id")),
		RequestID:  strings.TrimSpace(q.Get("request_id")),
		ProjectID:  strings.TrimSpace(q.Get("project_id")),
		Protocol:   strings.TrimSpace(q.Get("protocol")),
		HasLosses:  q.Get("losses") == "1" || q.Get("losses") == "true",
		Outcome:    strings.TrimSpace(q.Get("outcome")),
		APIKeyID:   strings.TrimSpace(q.Get("api_key_id")),
		SessionID:  strings.TrimSpace(q.Get("session_id")),
		Model:      strings.TrimSpace(q.Get("model")),
		ProviderID: strings.TrimSpace(q.Get("provider_id")),
	}

	if v := q.Get("status"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return f, fmt.Errorf("status must be a number")
		}
		f.StatusCode = n
	}
	if v := q.Get("status_class"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 5 {
			return f, fmt.Errorf("status_class must be between 1 and 5")
		}
		f.StatusClass = n
	}
	if v := q.Get("since"); v != "" {
		t, err := parseTimeParam(v)
		if err != nil {
			return f, fmt.Errorf("since: %w", err)
		}
		f.Since = &t
	}
	if v := q.Get("until"); v != "" {
		t, err := parseTimeParam(v)
		if err != nil {
			return f, fmt.Errorf("until: %w", err)
		}
		f.Until = &t
	}
	f.Query = strings.TrimSpace(q.Get("q"))
	f.Sort = strings.TrimSpace(q.Get("sort"))
	f.Order = strings.TrimSpace(q.Get("order"))
	switch f.Sort {
	case "", "created_at", "latency_ms", "cost_usd":
	default:
		return f, fmt.Errorf("sort must be created_at, latency_ms or cost_usd")
	}
	switch f.Outcome {
	case "", "success", "client_error", "upstream_error", "timeout", "gateway_rejected":
	default:
		return f, fmt.Errorf("outcome must be success, client_error, upstream_error, timeout or gateway_rejected")
	}
	switch f.Protocol {
	case "", "openai.chat", "openai.responses", "anthropic.messages", "gemini.contents":
	default:
		return f, fmt.Errorf("unsupported protocol %q", f.Protocol)
	}
	switch strings.ToLower(f.Order) {
	case "", "asc", "desc":
	default:
		return f, fmt.Errorf("order must be asc or desc")
	}
	return f, nil
}

// parseTimeParam accepts RFC3339 and a plain unix-seconds value.
func parseTimeParam(v string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t, nil
	}
	if secs, err := strconv.ParseInt(v, 10, 64); err == nil {
		return time.Unix(secs, 0), nil
	}
	return time.Time{}, fmt.Errorf("expected RFC3339 or unix seconds, got %q", v)
}

// ExportDecisionLogs exports decision logs in CSV or JSON format.
func (a *AdminHandler) ExportDecisionLogs(w http.ResponseWriter, r *http.Request) {
	format := r.URL.Query().Get("format")
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 10000 {
		limit = 1000
	}

	filter, err := parseLogFilter(r)
	if err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	logs, _, err := a.store.ListDecisionLogs(filter, limit, 0)
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}

	if format == "csv" {
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"yambrouter-logs-%s.csv\"", time.Now().Format("20060102-150405")))
		writer := csv.NewWriter(w)
		_ = writer.Write([]string{
			"ID", "API_Key_ID", "Session_ID", "Client_IP",
			"Model_Requested", "Model_Resolved",
			"Final_Provider", "Status_Code", "Latency_MS",
			"Prompt_Tokens", "Completion_Tokens", "Cached_Tokens",
			"Cost_USD", "Cost_Known", "Request_Kind", "Task_ID", "Created_At",
		})
		for _, l := range logs {
			_ = writer.Write([]string{
				l.ID, l.APIKeyID, l.SessionID, l.ClientIP,
				l.ModelRequested, l.ModelResolved,
				l.FinalProviderName, strconv.Itoa(l.StatusCode), strconv.FormatInt(l.LatencyMs, 10),
				strconv.Itoa(l.PromptTokens), strconv.Itoa(l.CompletionTokens), strconv.Itoa(l.CachedTokens),
				strconv.FormatFloat(l.CostUSD, 'f', 6, 64), strconv.FormatBool(l.CostKnown), l.RequestKind, l.TaskID,
				l.CreatedAt.Format(time.RFC3339),
			})
		}
		writer.Flush()
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"yambrouter-logs-%s.json\"", time.Now().Format("20060102-150405")))
	_ = json.NewEncoder(w).Encode(logs)
}

// ListApiKeys returns all API keys with tokens_used calculated from decision_logs.
func (a *AdminHandler) ListApiKeys(w http.ResponseWriter, r *http.Request) {
	keys, err := a.store.ListApiKeys()
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if keys == nil {
		keys = []model.ApiKey{}
	}
	if usage, uerr := a.store.ApiKeyLastUsed(); uerr == nil {
		for i := range keys {
			keys[i].LastUsedAt = usage[keys[i].ID]
		}
	}
	for i := range keys {
		keys[i].Key = maskAPIKey(keys[i].Key)
	}
	jsonResponse(w, map[string]interface{}{
		"items": keys,
		"total": len(keys),
	})
}

// apiKeyLimits are the optional rate/quota dimensions a key may carry.
//
// They were previously accepted by the store but not by these HTTP structs, so
// a client that sent them received 200 and a key with no limits at all — the
// request looked successful while the guardrails silently did not exist. Every
// field is a pointer so "absent" stays distinguishable from "explicitly zero"
// (zero means unlimited).
type apiKeyLimits struct {
	RateLimitRPM        *int   `json:"rate_limit_rpm"`
	RateLimitTPM        *int   `json:"rate_limit_tpm"`
	ConcurrencyLimit    *int   `json:"concurrency_limit"`
	BudgetTokens        *int64 `json:"budget_tokens"`
	BudgetWindowSeconds *int   `json:"budget_window_seconds"`
	// ExpiresAt is kept raw so an explicit JSON null (remove the expiry) stays
	// distinguishable from an absent field (leave it alone). Decoding straight
	// into *time.Time collapses both to nil, which silently made expiry removal
	// impossible.
	ExpiresAt json.RawMessage `json:"expires_at"`
}

// expiry interprets the raw expires_at value.
//
// It returns (nil, false) when the field is absent, and (nil, true) when the
// client explicitly sent null, meaning "remove the expiry".
func (l apiKeyLimits) expiry() (*time.Time, bool, error) {
	if len(l.ExpiresAt) == 0 {
		return nil, false, nil
	}
	if string(bytes.TrimSpace(l.ExpiresAt)) == "null" {
		return nil, true, nil
	}
	var t time.Time
	if err := json.Unmarshal(l.ExpiresAt, &t); err != nil {
		return nil, false, fmt.Errorf("expires_at must be an RFC3339 timestamp or null")
	}
	if t.IsZero() {
		return nil, true, nil
	}
	utc := t.UTC()
	return &utc, true, nil
}

// validate rejects combinations the runtime cannot honour, rather than
// silently accepting a limit that will never be enforced.
func (l apiKeyLimits) validate() error {
	if l.RateLimitRPM != nil && *l.RateLimitRPM < 0 {
		return fmt.Errorf("rate_limit_rpm must not be negative")
	}
	if l.RateLimitTPM != nil && *l.RateLimitTPM < 0 {
		return fmt.Errorf("rate_limit_tpm must not be negative")
	}
	if l.ConcurrencyLimit != nil && *l.ConcurrencyLimit < 0 {
		return fmt.Errorf("concurrency_limit must not be negative")
	}
	if l.BudgetTokens != nil && *l.BudgetTokens < 0 {
		return fmt.Errorf("budget_tokens must not be negative")
	}
	if l.BudgetWindowSeconds != nil && *l.BudgetWindowSeconds < 0 {
		return fmt.Errorf("budget_window_seconds must not be negative")
	}
	// A token budget without a window would never reset, which reads as a
	// lifetime cap. Reject it so the caller states the window explicitly.
	if l.BudgetTokens != nil && *l.BudgetTokens > 0 {
		if l.BudgetWindowSeconds == nil || *l.BudgetWindowSeconds <= 0 {
			return fmt.Errorf("budget_window_seconds is required when budget_tokens is set")
		}
	}
	return nil
}

// applyLimits copies the optional limit dimensions onto a key. Absent fields
// keep the key's existing value so a partial update cannot silently clear a
// limit the operator set earlier.
func applyLimits(k *model.ApiKey, l apiKeyLimits) error {
	if l.RateLimitRPM != nil {
		k.RateLimitRPM = *l.RateLimitRPM
	}
	if l.RateLimitTPM != nil {
		k.RateLimitTPM = *l.RateLimitTPM
	}
	if l.ConcurrencyLimit != nil {
		k.ConcurrencyLimit = *l.ConcurrencyLimit
	}
	if l.BudgetTokens != nil {
		k.BudgetTokens = *l.BudgetTokens
	}
	if l.BudgetWindowSeconds != nil {
		k.BudgetWindowSeconds = *l.BudgetWindowSeconds
	}
	exp, set, err := l.expiry()
	if err != nil {
		return err
	}
	if set {
		k.ExpiresAt = exp
	}
	return nil
}

// CreateApiKey creates a new API key and returns the full key only once.
func (a *AdminHandler) CreateApiKey(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name       string `json:"name"`
		Role       string `json:"role"`
		Models     string `json:"models"`
		TokenQuota int64  `json:"token_quota"`
		// ProjectID places the key under a shared budget at creation time. It
		// must be declared here: a field the request struct omits is silently
		// dropped, and a key the caller believes is in a project would then
		// spend without limit — the same failure mode as the rate-limit fields.
		ProjectID string `json:"project_id"`
		apiKeyLimits
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	if req.Name == "" {
		jsonError(w, "name is required", http.StatusBadRequest)
		return
	}
	if req.Role == "" {
		req.Role = "standard"
	}
	if req.ProjectID != "" {
		proj, perr := a.store.GetProject(req.ProjectID)
		if perr != nil {
			jsonError(w, perr.Error(), http.StatusInternalServerError)
			return
		}
		if proj == nil {
			// Refusing is the safe choice: accepting an unknown project would
			// create a key whose intended budget silently does not exist.
			jsonError(w, "project not found", http.StatusBadRequest)
			return
		}
	}
	if err := req.apiKeyLimits.validate(); err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}

	rawKey := "sk-yamb-" + generateRandomString(32)
	apiKey := model.ApiKey{
		Name:       req.Name,
		Key:        rawKey,
		Role:       req.Role,
		Models:     req.Models,
		TokenQuota: req.TokenQuota,
		Status:     "active",
		ProjectID:  req.ProjectID,
		CreatedAt:  time.Now(),
	}

	if err := applyLimits(&apiKey, req.apiKeyLimits); err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := a.store.CreateApiKey(&apiKey); err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}

	jsonResponse(w, map[string]interface{}{
		"id":          apiKey.ID,
		"name":        apiKey.Name,
		"key":         rawKey,
		"role":        apiKey.Role,
		"models":      apiKey.Models,
		"token_quota": apiKey.TokenQuota,
		"tokens_used": 0,
		"status":      apiKey.Status,
		"project_id":  apiKey.ProjectID,
		"created_at":  apiKey.CreatedAt,
	})
}

// UpdateApiKey updates an existing API key's name, role, token_quota, or status.
func (a *AdminHandler) UpdateApiKey(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/v1/keys/")
	if id == "" {
		jsonError(w, "missing key id", http.StatusBadRequest)
		return
	}

	// Decode into pointers so "field absent" is distinguishable from "field set
	// to its zero value". A full-struct decode would treat an omitted quota as
	// zero, which means unlimited, and an omitted model list as unrestricted.
	var body struct {
		Name       *string `json:"name"`
		Role       *string `json:"role"`
		Models     *string `json:"models"`
		TokenQuota *int64  `json:"token_quota"`
		Status     *string `json:"status"`
		// ProjectID moves the key between projects; "" detaches it.
		ProjectID *string `json:"project_id"`
		apiKeyLimits
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}

	if body.Status != nil && *body.Status != "active" && *body.Status != "disabled" {
		jsonError(w, `status must be "active" or "disabled"`, http.StatusBadRequest)
		return
	}
	if body.Role != nil {
		switch *body.Role {
		case "admin", "standard", "readonly":
		default:
			jsonError(w, `role must be "admin", "standard" or "readonly"`, http.StatusBadRequest)
			return
		}
	}
	if err := body.apiKeyLimits.validate(); err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}

	expiry, clearExpiry, expErr := body.apiKeyLimits.expiry()
	if expErr != nil {
		jsonError(w, expErr.Error(), http.StatusBadRequest)
		return
	}

	updated, err := a.store.UpdateApiKey(id, db.ApiKeyPatch{
		Name:                body.Name,
		Role:                body.Role,
		Models:              body.Models,
		TokenQuota:          body.TokenQuota,
		Status:              body.Status,
		ProjectID:           body.ProjectID,
		RateLimitRPM:        body.RateLimitRPM,
		RateLimitTPM:        body.RateLimitTPM,
		ConcurrencyLimit:    body.ConcurrencyLimit,
		BudgetTokens:        body.BudgetTokens,
		BudgetWindowSeconds: body.BudgetWindowSeconds,
		ExpiresAt:           expiry,
		ClearExpiresAt:      clearExpiry && expiry == nil,
	})
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}

	// Never echo the secret; the list endpoint masks it too.
	updated.Key = ""
	jsonResponse(w, updated)
}

// DeleteApiKey deletes an API key.
func (a *AdminHandler) DeleteApiKey(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/v1/keys/")
	if id == "" {
		jsonError(w, "missing key id", http.StatusBadRequest)
		return
	}
	if err := a.store.DeleteApiKey(id); err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	jsonResponse(w, map[string]string{"status": "deleted"})
}

// SimulateRoute simulates routing decision for a request.
func (a *AdminHandler) SimulateRoute(w http.ResponseWriter, r *http.Request) {
	req, err := decodeDraftSimulation(r)
	if err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	if req.Draft || len(req.Rules) > 0 {
		result, err := a.simulateDraft(req)
		if err != nil {
			jsonError(w, err.Error(), http.StatusInternalServerError)
			return
		}
		jsonResponse(w, result)
		return
	}
	if req.Model == "" {
		req.Model = config.BuiltinDefaultModel
	}

	resolution, err := a.dispatcher.Resolve(req.SessionID, req.Model)
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}

	var candidates []map[string]interface{}
	var candidateNames []string
	for _, c := range resolution.Candidates {
		candidateNames = append(candidateNames, c.Name)
		candidates = append(candidates, map[string]interface{}{
			"id":               c.ID,
			"name":             c.Name,
			"priority":         c.Priority,
			"weight":           c.Weight,
			"status":           c.Status,
			"models_supported": c.ModelsSupported,
		})
	}

	res := map[string]interface{}{
		"model_requested":       req.Model,
		"model_resolved":        resolution.ModelResolved,
		"candidates":            candidates,
		"candidate_names":       candidateNames,
		"from_session_affinity": resolution.FromSessionAffinity,
		"bound_provider_id":     resolution.BoundProviderID,
		"matched_rule":          resolution.MatchedRule,
	}
	jsonResponse(w, res)
}

// GetProviderHealth reports probe results per provider.
func (a *AdminHandler) GetProviderHealth(w http.ResponseWriter, r *http.Request) {
	if a.health == nil {
		jsonResponse(w, map[string]interface{}{
			"items":   []resilience.HealthRecord{},
			"enabled": false,
			"message": "background probing is disabled",
		})
		return
	}
	records := a.health.Snapshot()
	if records == nil {
		records = []resilience.HealthRecord{}
	}

	// Enrich with the provider name so the console does not have to join.
	providers, _ := a.store.ListProviders()
	names := make(map[string]string, len(providers))
	for _, p := range providers {
		names[p.ID] = p.Name
	}

	type item struct {
		resilience.HealthRecord
		ProviderName string `json:"provider_name,omitempty"`
	}
	items := make([]item, 0, len(records))
	for _, rec := range records {
		items = append(items, item{HealthRecord: rec, ProviderName: names[rec.ProviderID]})
	}
	jsonResponse(w, map[string]interface{}{"items": items, "enabled": true})
}

// ProbeProvidersNow triggers an immediate probe round.
func (a *AdminHandler) ProbeProvidersNow(w http.ResponseWriter, r *http.Request) {
	if a.probeNow == nil {
		jsonError(w, "background probing is disabled", http.StatusServiceUnavailable)
		return
	}
	a.probeNow()
	jsonResponse(w, map[string]string{"status": "probe triggered"})
}

// ExportBackup returns a complete snapshot of configuration and ledger.
func (a *AdminHandler) ExportBackup(w http.ResponseWriter, r *http.Request) {
	includeSecrets := r.URL.Query().Get("secrets") == "true"

	backup, err := a.store.Export(r.Context(), db.BackupOptions{
		IncludeSecrets: includeSecrets,
		ExcludeUsage:   r.URL.Query().Get("usage") == "false",
	})
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	metrics.RecordBackup(true)

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set(
		"Content-Disposition",
		fmt.Sprintf("attachment; filename=\"yambrouter-backup-%s.json\"", time.Now().Format("20060102-150405")),
	)
	_ = json.NewEncoder(w).Encode(backup)
}

// ImportBackup restores a previously exported snapshot.
func (a *AdminHandler) ImportBackup(w http.ResponseWriter, r *http.Request) {
	// Restore is destructive in replace mode, so it is opt-in explicitly.
	replace := r.URL.Query().Get("mode") == "replace"

	var backup db.Backup
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<20)).Decode(&backup); err != nil {
		jsonError(w, "invalid backup payload: "+err.Error(), http.StatusBadRequest)
		return
	}

	result, err := a.store.Restore(r.Context(), &backup, db.RestoreOptions{
		Replace:      replace,
		RestoreUsage: true,
	})
	if err != nil {
		metrics.RecordRestore(false)
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	metrics.RecordRestore(true)

	// The in-memory snapshots and limiters may reference rows that no longer
	// exist, so they are dropped rather than left stale.
	if a.keyLimits != nil {
		a.keyLimits.Reset()
	}
	if a.onConfigChanged != nil {
		a.onConfigChanged()
	}

	jsonResponse(w, result)
}

// GetMetrics returns windowed throughput and latency statistics.
//
// The overview endpoint reports lifetime totals; this one answers "how is the
// gateway doing right now", which is what a dashboard needs and what the
// previous implementation could not answer at all.
func (a *AdminHandler) GetMetrics(w http.ResponseWriter, r *http.Request) {
	if a.series == nil {
		jsonResponse(w, map[string]any{"enabled": false})
		return
	}
	minutes := 60
	if v := r.URL.Query().Get("minutes"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			minutes = n
		}
	}
	if minutes > 1440 {
		minutes = 1440
	}

	jsonResponse(w, map[string]any{
		"enabled":        true,
		"window":         a.series.Aggregate(minutes),
		"series":         a.series.Series(minutes),
		"uptime_seconds": int(a.series.Uptime().Seconds()),
	})
}

// GetKeyLimits reports live per-key usage: in-flight requests, the current
// minute's request and token counts, and the windowed spend. Without this the
// console can show a configured limit but not how close a key is to it.
func (a *AdminHandler) GetKeyLimits(w http.ResponseWriter, r *http.Request) {
	if a.keyLimits == nil {
		jsonResponse(w, map[string]interface{}{"items": []any{}})
		return
	}
	type item struct {
		APIKeyID     string `json:"api_key_id"`
		KeyName      string `json:"key_name,omitempty"`
		Inflight     int    `json:"inflight"`
		RequestsUsed int    `json:"requests_used"`
		TokensUsed   int64  `json:"tokens_used"`
		WindowTokens int64  `json:"window_tokens"`
		LimitRPM     int    `json:"limit_rpm,omitempty"`
		LimitTPM     int    `json:"limit_tpm,omitempty"`
		LimitConc    int    `json:"limit_concurrency,omitempty"`
		LimitBudget  int64  `json:"limit_budget_tokens,omitempty"`
	}

	keys, _ := a.store.ListApiKeys()
	byID := make(map[string]model.ApiKey, len(keys))
	for _, k := range keys {
		byID[k.ID] = k
	}

	snaps := a.keyLimits.ObserveAll()
	items := make([]item, 0, len(snaps))
	for _, sn := range snaps {
		it := item{
			APIKeyID:     sn.KeyID,
			Inflight:     sn.Inflight,
			RequestsUsed: sn.RequestsUsed,
			TokensUsed:   sn.TokensUsed,
			WindowTokens: sn.WindowTokens,
		}
		if k, ok := byID[sn.KeyID]; ok {
			it.KeyName = k.Name
			it.LimitRPM = k.RateLimitRPM
			it.LimitTPM = k.RateLimitTPM
			it.LimitConc = k.ConcurrencyLimit
			it.LimitBudget = k.BudgetTokens
		}
		items = append(items, it)
	}
	jsonResponse(w, map[string]interface{}{"items": items})
}

// GetCircuitBreakers returns all circuit breaker states.
func (a *AdminHandler) GetCircuitBreakers(w http.ResponseWriter, r *http.Request) {
	providers, err := a.store.ListProviders()
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if a.cb == nil {
		jsonResponse(w, resilience.CircuitBreakerSnapshot{Items: []resilience.CircuitBreakerSnapshotItem{}})
		return
	}
	snap := a.cb.Snapshot(providers)
	rp := a.retryPolicy
	snap.Retry = resilience.RetryPolicyView{
		MaxAttempts:          rp.MaxAttempts,
		TotalTimeoutSeconds:  int(rp.TotalTimeout.Seconds()),
		BaseDelayMs:          int(rp.BaseDelay.Milliseconds()),
		MaxDelayMs:           int(rp.MaxDelay.Milliseconds()),
		MaxRetryAfterSeconds: int(rp.MaxRetryAfter.Seconds()),
		RespectRetryAfter:    rp.RespectRetryAfter,
	}
	jsonResponse(w, snap)
}

// ResetCircuitBreakers resets all circuit breakers.
func (a *AdminHandler) ResetCircuitBreakers(w http.ResponseWriter, r *http.Request) {
	if a.cb != nil {
		a.cb.ResetAll()
	}
	jsonResponse(w, map[string]string{"status": "reset"})
}

// ResetSingleCircuitBreaker resets a single provider's circuit breaker.
func (a *AdminHandler) ResetSingleCircuitBreaker(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1/circuit-breakers/"), "/reset")
	if a.cb != nil && id != "" {
		a.cb.Reset(id)
	}
	jsonResponse(w, map[string]string{"status": "reset", "provider_id": id})
}

// AggregatedModels returns union of models supported across all active providers.
func (a *AdminHandler) AggregatedModels(w http.ResponseWriter, r *http.Request) {
	providers, err := a.store.ListProviders()
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}

	modelSet := make(map[string]bool)
	for _, p := range providers {
		if p.Status != "active" {
			continue
		}
		for _, modelName := range strings.Split(p.ModelsSupported, ",") {
			m := strings.TrimSpace(modelName)
			if m != "" {
				modelSet[m] = true
			}
		}
	}

	type modelObj struct {
		ID      string `json:"id"`
		Object  string `json:"object"`
		Created int64  `json:"created"`
		OwnedBy string `json:"owned_by"`
	}

	// ownedBy records which providers serve each model (first is highest priority)
	ownerSet := make(map[string]map[string]bool)
	for _, p := range providers {
		if p.Status != "active" {
			continue
		}
		for _, modelName := range strings.Split(p.ModelsSupported, ",") {
			m := strings.TrimSpace(modelName)
			if m == "" {
				continue
			}
			if ownerSet[m] == nil {
				ownerSet[m] = make(map[string]bool)
			}
			ownerSet[m][p.Name] = true
		}
	}

	var data []modelObj
	for m, owners := range ownerSet {
		names := make([]string, 0, len(owners))
		for n := range owners {
			names = append(names, n)
		}
		sort.Strings(names)
		data = append(data, modelObj{
			ID:      m,
			Object:  "model",
			Created: 1677610602,
			OwnedBy: strings.Join(names, ","),
		})
	}
	if data == nil {
		data = []modelObj{}
	}
	jsonResponse(w, map[string]interface{}{
		"object": "list",
		"data":   data,
	})
}

// ImportProviders handles bulk import from CC-Switch, New-API, LiteLLM or YambRouter JSON.
func (a *AdminHandler) ImportProviders(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		jsonError(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 5*1024*1024)) // 5MB max
	if err != nil {
		jsonError(w, "Failed to read body", http.StatusBadRequest)
		return
	}

	result, err := importer.ParseAndImport(body)
	if err != nil {
		jsonError(w, "Failed to parse import data: "+err.Error(), http.StatusBadRequest)
		return
	}

	// Save parsed providers to SQLite
	for i := range result.Providers {
		if err := a.store.UpsertProvider(&result.Providers[i]); err != nil {
			jsonError(w, "Failed to save provider: "+err.Error(), http.StatusInternalServerError)
			return
		}
	}

	jsonResponse(w, result)
}

// ExportProviders returns all providers (with full API keys) in the YambRouter
// backup format, ready for re-import.
func (a *AdminHandler) ExportProviders(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		jsonError(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	providers, err := a.store.ListProviders()
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if providers == nil {
		providers = []model.Provider{}
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", "attachment; filename=yambrouter-providers-backup.json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"format":      "yambrouter-backup",
		"version":     1,
		"exported_at": time.Now(),
		"providers":   providers,
	})
}

// LiveFetchProviders handles online discovery and probe from a remote instance API.
func (a *AdminHandler) LiveFetchProviders(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		jsonError(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req importer.LiveFetchRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "Invalid request payload: "+err.Error(), http.StatusBadRequest)
		return
	}

	res, err := importer.FetchRemoteProviders(req)
	if err != nil {
		jsonError(w, "Live fetch failed: "+err.Error(), http.StatusBadGateway)
		return
	}

	jsonResponse(w, res)
}

// BulkSaveProviders saves selected providers chosen by the user in the interactive table.
func (a *AdminHandler) BulkSaveProviders(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		jsonError(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var providers []model.Provider
	if err := json.NewDecoder(r.Body).Decode(&providers); err != nil {
		jsonError(w, "Invalid providers payload: "+err.Error(), http.StatusBadRequest)
		return
	}

	saved := 0
	for i := range providers {
		if err := a.store.UpsertProvider(&providers[i]); err == nil {
			saved++
		}
	}

	jsonResponse(w, map[string]interface{}{
		"saved_count": saved,
		"total_count": len(providers),
	})
}

func generateRandomString(n int) string {
	b := make([]byte, n/2)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func jsonResponse(w http.ResponseWriter, data interface{}) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(data)
}

func jsonError(w http.ResponseWriter, message string, code int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": message})
}
