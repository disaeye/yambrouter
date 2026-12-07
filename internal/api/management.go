package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/yambrouter/yambrouter/internal/db"
	"github.com/yambrouter/yambrouter/internal/driver"
	"github.com/yambrouter/yambrouter/internal/gen"
	"github.com/yambrouter/yambrouter/internal/mgmt"
	"github.com/yambrouter/yambrouter/internal/model"
	"github.com/yambrouter/yambrouter/internal/proxy"
	"github.com/yambrouter/yambrouter/internal/resilience"
	"github.com/yambrouter/yambrouter/internal/router"
)

// SetManagement attaches the management-plane manager.
func (a *AdminHandler) SetManagement(m *mgmt.Manager) { a.management = m }

// SetGenerationExecutor attaches the generation task executor.
func (a *AdminHandler) SetGenerationExecutor(e *gen.Executor) { a.generations = e }

// providerResourcesPath extracts the provider id and resource id from a
// management resource path such as "/api/v1/providers/p1/resources/accounts".
func providerResourcesPath(path string) (providerID, resourceID string) {
	rest := strings.TrimPrefix(path, "/api/v1/providers/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) < 3 || parts[1] != "resources" {
		return "", ""
	}
	return parts[0], parts[2]
}

// providerActionPath extracts the provider id and action id from
// "/api/v1/providers/p1/actions/reset-cooldown".
func providerActionPath(path string) (providerID, actionID string) {
	rest := strings.TrimPrefix(path, "/api/v1/providers/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) < 3 || parts[1] != "actions" {
		return "", ""
	}
	return parts[0], parts[2]
}

// ListProviderResources returns the normalized entities of one resource set.
func (a *AdminHandler) ListProviderResources(w http.ResponseWriter, r *http.Request) {
	providerID, resourceID := providerResourcesPath(r.URL.Path)
	if providerID == "" || resourceID == "" {
		jsonError(w, "missing provider or resource id", http.StatusBadRequest)
		return
	}
	p, err := a.store.GetProvider(providerID)
	if err != nil || p == nil {
		jsonError(w, "provider not found", http.StatusNotFound)
		return
	}
	spec, ok := mgmt.ResourceSpecFor(p.Driver, resourceID)
	if !ok {
		jsonError(w, "resource not found", http.StatusNotFound)
		return
	}
	if a.management == nil {
		jsonError(w, "management plane is not enabled", http.StatusServiceUnavailable)
		return
	}
	snapshot, ok := a.management.Snapshot(providerID, resourceID)
	if !ok {
		// 没有快照时立即拉取一次，使页面首次打开即有数据。
		snapshot = a.management.Refresh(r.Context(), spec, p)
	}
	jsonResponse(w, map[string]any{
		"provider_id": snapshot.ProviderID,
		"resource_id": snapshot.ResourceID,
		"type":        snapshot.Type,
		"accounts":    snapshot.Accounts,
		"buckets":     snapshot.Buckets,
		"notices":     snapshot.Notices,
		"quota":       snapshot.Quota,
		"error":       snapshot.Error,
		"fetched_at":  snapshot.FetchedAt,
		"actions":     actionSummaries(spec),
	})
}

// actionSummaries renders the declared actions for the console.
func actionSummaries(spec driver.ResourceSpec) []map[string]any {
	out := make([]map[string]any, 0, len(spec.Actions))
	for _, action := range spec.Actions {
		out = append(out, map[string]any{
			"id":      action.ID,
			"label":   action.Label,
			"method":  action.Method,
			"confirm": action.Confirm,
			"tone":    action.Tone,
		})
	}
	return out
}

// RefreshProviderResource forces a refresh of one resource set.
func (a *AdminHandler) RefreshProviderResource(w http.ResponseWriter, r *http.Request) {
	providerID, resourceID := providerResourcesPath(r.URL.Path)
	if providerID == "" || resourceID == "" {
		jsonError(w, "missing provider or resource id", http.StatusBadRequest)
		return
	}
	p, err := a.store.GetProvider(providerID)
	if err != nil || p == nil {
		jsonError(w, "provider not found", http.StatusNotFound)
		return
	}
	spec, ok := mgmt.ResourceSpecFor(p.Driver, resourceID)
	if !ok {
		jsonError(w, "resource not found", http.StatusNotFound)
		return
	}
	if a.management == nil {
		jsonError(w, "management plane is not enabled", http.StatusServiceUnavailable)
		return
	}
	snapshot := a.management.Refresh(r.Context(), spec, p)
	jsonResponse(w, map[string]any{
		"provider_id": snapshot.ProviderID,
		"resource_id": snapshot.ResourceID,
		"type":        snapshot.Type,
		"accounts":    snapshot.Accounts,
		"buckets":     snapshot.Buckets,
		"notices":     snapshot.Notices,
		"error":       snapshot.Error,
		"fetched_at":  snapshot.FetchedAt,
	})
}

// providerActionRequest carries the normalized entity an action applies to.
type providerActionRequest struct {
	ResourceID string         `json:"resource_id"`
	EntityID   string         `json:"entity_id"`
	Entity     map[string]any `json:"entity"`
}

// RunProviderAction executes a management action against the upstream.
func (a *AdminHandler) RunProviderAction(w http.ResponseWriter, r *http.Request) {
	providerID, actionID := providerActionPath(r.URL.Path)
	if providerID == "" || actionID == "" {
		jsonError(w, "missing provider or action id", http.StatusBadRequest)
		return
	}
	p, err := a.store.GetProvider(providerID)
	if err != nil || p == nil {
		jsonError(w, "provider not found", http.StatusNotFound)
		return
	}
	var body providerActionRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	spec, action, ok := mgmt.ActionSpecFor(p.Driver, body.ResourceID, actionID)
	if !ok {
		jsonError(w, "action not found", http.StatusNotFound)
		return
	}
	if a.management == nil {
		jsonError(w, "management plane is not enabled", http.StatusServiceUnavailable)
		return
	}
	entity := body.Entity
	if entity == nil {
		entity = map[string]any{}
	}
	if body.EntityID != "" {
		entity["id"] = body.EntityID
	}
	status, detail, execErr := a.management.Execute(r.Context(), spec, action, p, entity)
	record := mgmt.ManagementAction{
		ID:    actionID + ":" + time.Now().UTC().Format("20060102150405.000000"),
		Actor: a.actorName(r), ProviderID: providerID,
		ResourceID: body.ResourceID, ActionID: actionID,
		EntityID: body.EntityID, EntityName: entityName(entity),
		StatusCode: status, Error: errorText(execErr), CreatedAt: time.Now().UTC(),
	}
	a.recordManagementAction(record)
	if execErr != nil {
		jsonResponse(w, map[string]any{
			"status": "error", "action_id": actionID,
			"status_code": status, "error": execErr.Error(), "detail": detail,
		})
		return
	}
	// 动作成功后立即刷新对应资源，让页面显示最新状态。
	if refreshed, ok := mgmt.ResourceSpecFor(p.Driver, body.ResourceID); ok {
		a.management.Refresh(r.Context(), refreshed, p)
	}
	jsonResponse(w, map[string]any{
		"status": "success", "action_id": actionID, "status_code": status, "detail": detail,
	})
}

// actorName resolves the acting token name for the audit record.
func (a *AdminHandler) actorName(r *http.Request) string {
	if a.actorFromContext == nil {
		return ""
	}
	return a.actorFromContext(r.Context())
}

func entityName(entity map[string]any) string {
	if value, ok := entity["name"]; ok {
		if text, ok := value.(string); ok {
			return text
		}
	}
	return ""
}

func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// recordManagementAction stores the audit trail of a management action.
func (a *AdminHandler) recordManagementAction(record mgmt.ManagementAction) {
	if a.store == nil {
		return
	}
	if err := a.store.SaveManagementAction(record); err != nil {
		return
	}
}

// GenerationRequest is the console's submission payload.
//
// The console creates a task the same way a client would: it picks a model
// and a prompt, and the gateway routes it.
type GenerationRequest struct {
	// Kind is "image" or "video".
	Kind string `json:"kind"`
	// Model is the model name.
	Model string `json:"model"`
	// Prompt is the generation prompt.
	Prompt string `json:"prompt"`
	// Count is how many items to produce. Zero means one.
	Count int `json:"count"`
	// Size is the requested output size, forwarded unchanged.
	Size string `json:"size,omitempty"`
	// DurationSeconds is the requested video length.
	DurationSeconds int `json:"duration_seconds,omitempty"`
}

// SubmitGenerationTask creates a generation task from the control plane.
//
// The task goes through the same router and the same executor as a client
// request, so the console produces exactly what an API call would.
func (a *AdminHandler) SubmitGenerationTask(w http.ResponseWriter, r *http.Request) {
	var body GenerationRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	if body.Kind == "" {
		body.Kind = "image"
	}
	if body.Kind != "image" && body.Kind != "video" {
		jsonError(w, "unsupported generation kind", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(body.Model) == "" {
		jsonError(w, "model is required", http.StatusBadRequest)
		return
	}
	if a.generations == nil {
		jsonError(w, "generation plane is not enabled", http.StatusServiceUnavailable)
		return
	}
	requestKind := router.RequestKindImage
	if body.Kind == "video" {
		requestKind = router.RequestKindVideo
	}
	resolution, err := a.dispatcher.ResolveForKind("", body.Model, router.StrategyWeight, requestKind)
	if err != nil || len(resolution.Candidates) == 0 {
		jsonError(w, "no channel supports this generation kind", http.StatusServiceUnavailable)
		return
	}
	payload := map[string]any{"model": body.Model, "prompt": body.Prompt}
	if body.Count > 0 {
		payload["n"] = body.Count
	}
	if body.Size != "" {
		payload["size"] = body.Size
	}
	if body.DurationSeconds > 0 {
		payload["duration"] = body.DurationSeconds
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	mode := "sync"
	if body.Kind == "video" {
		mode = "async"
	}
	for _, provider := range resolution.Candidates {
		spec, ok := driver.SpecFor(provider.Driver)
		if !ok {
			continue
		}
		task, submitErr := a.generations.Submit(r.Context(), gen.SubmitRequest{
			Kind: body.Kind, Mode: mode, Model: body.Model, Prompt: body.Prompt,
			Body: raw, Provider: provider, MediaSpec: spec.Media,
			RequestID: proxy.ExtractOrGenerateRequestID(r),
		})
		if submitErr == nil {
			jsonResponse(w, map[string]any{"status": "ok", "task": task})
			return
		}
	}
	jsonError(w, "every candidate channel refused the request", http.StatusBadGateway)
}

// ListManagementActions returns recent management actions.
func (a *AdminHandler) ListManagementActions(w http.ResponseWriter, r *http.Request) {
	providerID := r.URL.Query().Get("provider_id")
	limit := 50
	actions, err := a.store.ListManagementActions(providerID, limit)
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	jsonResponse(w, map[string]any{"items": actions, "total": len(actions)})
}

// GetWorkbench returns the aggregated snapshot the console home page renders.
func (a *AdminHandler) GetWorkbench(w http.ResponseWriter, r *http.Request) {
	providers, err := a.store.ListProviders()
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	channels := make([]map[string]any, 0, len(providers))
	alerts := make([]mgmt.Alert, 0)
	// The probe history gives the anomaly list a cause and a time, which a
	// channel status alone cannot provide.
	health := map[string]resilience.HealthRecord{}
	if a.health != nil {
		for _, record := range a.health.Snapshot() {
			health[record.ProviderID] = record
		}
	}
	for i := range providers {
		p := providers[i]
		if p.Meta != nil && p.Meta.QuotaWindow != nil && p.Meta.QuotaWindow.Enabled {
			db.SyncWindowConfig(&p, time.Now())
		}
		spec, _ := driver.SpecFor(p.Driver)
		channel := map[string]any{
			"provider_id":   p.ID,
			"provider_name": p.Name,
			"driver":        p.Driver,
			"status":        p.Status,
			"latency_ms":    p.LastLatencyMs,
			"priority":      p.Priority,
			"quota":         p.Quota,
			"media_kinds":   spec.Media.KindList(),
		}
		if requests, failures, p95, samples, statsErr := a.store.ProviderWindowStats(p.ID, time.Now().Add(-24*time.Hour)); statsErr == nil && samples > 0 {
			successRate := 0.0
			if requests > 0 {
				successRate = float64(requests-failures) / float64(requests) * 100
			}
			channel["success_rate"] = successRate
			channel["p95_ms"] = p95
			channel["samples"] = samples
			channel["requests_24h"] = requests
		}
		if record, ok := health[p.ID]; ok {
			channel["health_state"] = string(record.State)
			channel["consecutive_failures"] = record.ConsecutiveFailures
			channel["last_error"] = record.LastError
			if record.LastProbeAt != nil {
				channel["last_probe_at"] = record.LastProbeAt
			}
			switch record.State {
			case resilience.HealthUnhealthy:
				alerts = append(alerts, channelAlert("danger", p, "探活失败", probeTime(record)))
			case resilience.HealthDegraded:
				alerts = append(alerts, channelAlert("warn", p, "延迟升高", probeTime(record)))
			}
		}
		if p.Status == "circuit_broken" {
			alerts = append(alerts, channelAlert("danger", p, "熔断隔离", probeTime(health[p.ID])))
		}
		if p.Quota != nil && p.Quota.IsDepleted {
			alerts = append(alerts, channelAlert("danger", p, "余额耗尽", p.Quota.LastCheckedAt))
		}
		if a.management != nil {
			var accounts []mgmt.Account
			// The tab list comes from the plugin declaration, so the console
			// shows the resources the channel has even before the first fetch.
			// The snapshot contributes only the fetch outcome.
			snapshots := map[string]mgmt.ResourceSnapshot{}
			for _, snapshot := range a.management.SnapshotsForProvider(p.ID) {
				accounts = append(accounts, snapshot.Accounts...)
				snapshots[snapshot.ResourceID] = snapshot
			}
			resources := make([]map[string]any, 0, len(spec.Resources))
			for _, resource := range spec.Resources {
				entry := map[string]any{
					"id":    resource.ID,
					"title": resource.Title,
					"type":  resource.Type,
				}
				if snapshot, ok := snapshots[resource.ID]; ok {
					if snapshot.Error != "" {
						entry["error"] = snapshot.Error
						alerts = append(alerts, channelAlert("warn", p, resource.Title+" 拉取失败", snapshot.FetchedAt))
					}
					if !snapshot.FetchedAt.IsZero() {
						entry["fetched_at"] = snapshot.FetchedAt
					}
					if snapshot.ResourceID == "accounts" {
						channel["accounts_fetched_at"] = snapshot.FetchedAt
						channel["accounts_error"] = snapshot.Error
					}
				}
				resources = append(resources, entry)
			}
			if len(resources) > 0 {
				channel["resources"] = resources
			}
			if len(accounts) > 0 {
				channel["accounts"] = mgmt.CountAccounts(accounts)
				cooldown := 0
				for _, account := range accounts {
					if string(account.Availability.State) == "cooldown" {
						cooldown++
					}
				}
				channel["cooldown_accounts"] = cooldown
			}
		}
		channels = append(channels, channel)
	}
	// The traffic counters come from the same cost report the cost page uses,
	// so the workbench and the report cannot disagree.
	report, err := a.store.CostReport(r.Context(), db.CostQuery{Since: startOfDay(time.Now())})
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	jsonResponse(w, map[string]any{
		"channels":       channels,
		"total":          len(channels),
		"today_requests": report.Requests,
		"today_cost":     report.Total,
		"today_currency": report.Currency,
		"alerts":         alerts,
	})
}

// probeTime returns the time of the last probe, or the zero time.
func probeTime(record resilience.HealthRecord) time.Time {
	if record.LastProbeAt == nil {
		return time.Time{}
	}
	return *record.LastProbeAt
}

// channelAlert builds an alert with a stable identity and a direct link, so the
// overview can deduplicate it across refreshes and open the exact channel.
func channelAlert(level string, p model.Provider, message string, at time.Time) mgmt.Alert {
	return mgmt.Alert{
		ID:         "channel:" + p.ID + ":" + message,
		Level:      level,
		Source:     p.ID,
		SourceName: p.Name,
		Message:    message,
		At:         at,
		ObjectType: "channel",
		ObjectID:   p.ID,
		Href:       "/channels/" + p.ID,
	}
}

// startOfDay returns the local midnight that starts the current day.
func startOfDay(now time.Time) time.Time {
	year, month, day := now.Date()
	return time.Date(year, month, day, 0, 0, 0, 0, now.Location())
}
