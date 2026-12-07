package proxy

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/yambrouter/yambrouter/internal/driver"
	"github.com/yambrouter/yambrouter/internal/gen"
	"github.com/yambrouter/yambrouter/internal/llm/ir"
	"github.com/yambrouter/yambrouter/internal/metrics"
	"github.com/yambrouter/yambrouter/internal/model"
	"github.com/yambrouter/yambrouter/internal/pricing"
	"github.com/yambrouter/yambrouter/internal/router"
)

// generationRequest is the parsed body of a generation request.
//
// Only the fields the gateway itself needs are decoded; the raw body is kept
// and forwarded unchanged, because generation fields have no cross-vendor
// meaning and translating them would only lose information.
type generationRequest struct {
	Model  string `json:"model"`
	Prompt string `json:"prompt"`
	N      int    `json:"n"`
}

// SetGenerationExecutor attaches the generation task executor.
func (h *Handler) SetGenerationExecutor(e *gen.Executor) { h.generations = e }

// SetMediaPrices attaches the per-generation price table.
func (h *Handler) SetMediaPrices(t *pricing.MediaTable) { h.mediaPrices = t }

// HandleImageGeneration handles POST /v1/images/generations.
//
// The request is routed like any other call, submitted to the selected
// channel, and recorded as a generation task so the artifact is visible in
// the console.
func (h *Handler) HandleImageGeneration(w http.ResponseWriter, r *http.Request) {
	h.handleGeneration(w, r, gen.KindImage, "sync")
}

// HandleImageEdit handles POST /v1/images/edits.
func (h *Handler) HandleImageEdit(w http.ResponseWriter, r *http.Request) {
	h.handleGeneration(w, r, gen.KindImage, "edit")
}

// HandleVideoGeneration handles POST /v1/videos.
//
// A video job is asynchronous: the response carries the gateway task id, and
// the client polls the gateway for the artifact.
func (h *Handler) HandleVideoGeneration(w http.ResponseWriter, r *http.Request) {
	h.handleGeneration(w, r, gen.KindVideo, "async")
}

// handleGeneration is the shared generation entry point.
func (h *Handler) handleGeneration(w http.ResponseWriter, r *http.Request, kind, mode string) {
	start := time.Now()
	requestID := ExtractOrGenerateRequestID(r)
	w.Header().Set("X-Request-ID", requestID)

	if h.generations == nil {
		h.writeError(w, ir.FormatOpenAIChat, &ir.Error{
			Type: ir.ErrServer, Message: "生成功能未启用",
		})
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 32<<20))
	if err != nil {
		h.writeError(w, ir.FormatOpenAIChat, &ir.Error{Type: ir.ErrInvalidRequest, Message: "读取请求体失败"})
		return
	}
	var parsed generationRequest
	if err := json.Unmarshal(body, &parsed); err != nil {
		h.writeError(w, ir.FormatOpenAIChat, &ir.Error{Type: ir.ErrInvalidRequest, Message: "请求体不是 JSON"})
		return
	}
	if parsed.Model == "" {
		parsed.Model = h.defaultModel
	}
	apiKeyID, authErr := h.authenticate(r, parsed.Model)
	if authErr != nil {
		h.writeError(w, ir.FormatOpenAIChat, authErr)
		return
	}
	// A repeated submission with the same idempotency key must not pay twice.
	idempotencyKey := r.Header.Get("X-Idempotency-Key")
	if idempotencyKey != "" {
		existing, err := h.store.FindGenerationTaskByIdempotencyKey(idempotencyKey, apiKeyID)
		if err != nil {
			h.writeError(w, ir.FormatOpenAIChat, &ir.Error{Type: ir.ErrServer, Message: err.Error()})
			return
		}
		if existing != nil {
			h.writeGenerationResponse(w, existing)
			return
		}
	}

	requestKind := router.RequestKindChat
	if kind == gen.KindImage {
		requestKind = router.RequestKindImage
	} else if kind == gen.KindVideo {
		requestKind = router.RequestKindVideo
	}
	sessionID := extractSessionIDWithKey(r, apiKeyID)
	resolution, err := h.dispatcher.ResolveForKind(sessionID, parsed.Model, router.StrategyWeight, requestKind)
	if err != nil || len(resolution.Candidates) == 0 {
		h.writeError(w, ir.FormatOpenAIChat, &ir.Error{
			Type: ir.ErrOverloaded, Message: "没有可用的渠道支持该生成类型",
		})
		return
	}
	// The submission is tried on each candidate in turn. A channel that fails
	// before it accepts the job costs nothing, so moving on is safe: once an
	// upstream task id exists the job is bound to that channel.
	var task *gen.GenerationTask
	var submitErr error
	for _, provider := range resolution.Candidates {
		spec, ok := driver.SpecFor(provider.Driver)
		if !ok {
			continue
		}
		task, submitErr = h.generations.Submit(r.Context(), gen.SubmitRequest{
			Kind: kind, Mode: mode, Model: parsed.Model, Prompt: parsed.Prompt,
			Body: body, Provider: provider, MediaSpec: spec.Media,
			RequestID: requestID, APIKeyID: apiKeyID, IdempotencyKey: idempotencyKey,
		})
		if submitErr == nil {
			break
		}
	}
	if task != nil {
		task.LatencyMs = time.Since(start).Milliseconds()
		h.priceGeneration(task, parsed)
		h.recordGenerationLog(requestID, apiKeyID, task, resolution.ModelResolved)
	}
	if submitErr != nil {
		h.writeError(w, ir.FormatOpenAIChat, &ir.Error{Type: ir.ErrServer, Message: submitErr.Error()})
		return
	}
	h.writeGenerationResponse(w, task)
}

// priceGeneration prices a generation task.
func (h *Handler) priceGeneration(task *gen.GenerationTask, parsed generationRequest) {
	if h.mediaPrices == nil {
		return
	}
	items := len(task.Artifacts)
	if items == 0 {
		items = parsed.N
	}
	if items <= 0 {
		items = 1
	}
	seconds := 0.0
	for _, artifact := range task.Artifacts {
		if artifact.Duration > seconds {
			seconds = artifact.Duration
		}
	}
	cost := h.mediaPrices.Compute(task.Kind, task.Model, items, seconds, 0)
	task.CostUSD = cost.Total
	task.CostKnown = cost.Known
	// The price is part of the record, so it is written back: a task read
	// later must carry the amount it was billed.
	_ = h.store.SaveGenerationTask(task)
}

// writeGenerationResponse renders the gateway's response to the client.
//
// A synchronous generation returns the artifacts; an asynchronous one returns
// the task id the client polls.
func (h *Handler) writeGenerationResponse(w http.ResponseWriter, task *gen.GenerationTask) {
	w.Header().Set("Content-Type", "application/json")
	switch task.State {
	case gen.TaskSucceeded:
		if task.Kind == gen.KindVideo {
			writeJSON(w, http.StatusOK, map[string]any{
				"id": task.ID, "object": "video.generation", "status": "succeeded",
				"data": task.Artifacts,
			})
			return
		}
		data := make([]map[string]any, 0, len(task.Artifacts))
		for _, artifact := range task.Artifacts {
			entry := map[string]any{"url": h.artifactURL(artifact)}
			if strings.HasPrefix(artifact.URL, "data:") {
				entry["b64_json"] = strings.TrimPrefix(artifact.URL, "data:image/png;base64,")
			}
			data = append(data, entry)
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"created": task.CreatedAt.Unix(),
			"data":    data,
		})
	case gen.TaskFailed:
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"error": map[string]any{"message": task.Error, "type": "upstream_error"},
		})
	default:
		writeJSON(w, http.StatusAccepted, map[string]any{
			"id": task.ID, "object": task.Kind + ".generation", "status": string(task.State),
			"progress": task.Progress,
		})
	}
}

// artifactURL returns the address the client should fetch the artifact from.
func (h *Handler) artifactURL(artifact gen.Artifact) string {
	if artifact.LocalPath != "" {
		return "/media/" + filepath.Base(filepath.Dir(artifact.LocalPath)) + "/" + filepath.Base(artifact.LocalPath)
	}
	return artifact.URL
}

// writeJSON renders a JSON response.
func writeJSON(w http.ResponseWriter, status int, payload any) {
	blob, err := json.Marshal(payload)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.WriteHeader(status)
	_, _ = w.Write(blob)
}

// recordGenerationLog writes an audit entry for a generation task.
func (h *Handler) recordGenerationLog(requestID, apiKeyID string, task *gen.GenerationTask, resolvedModel string) {
	metadata := map[string]any{
		"task_state": string(task.State),
	}
	if task.Upstream.TaskID != "" {
		metadata["upstream_task_id"] = task.Upstream.TaskID
	}
	h.recordLogKind(requestID, apiKeyID, "", "", resolvedModel, resolvedModel,
		task.ProviderID, task.ProviderName, nil, 0, 0, 0,
		task.LatencyMs, http.StatusOK, metadata, task.CostUSD, task.CostKnown, nil,
		task.Kind, task.ID)
}

// ServeMedia serves a locally stored artifact.
func (h *Handler) ServeMedia(w http.ResponseWriter, r *http.Request) {
	dir := h.mediaDir()
	if dir == "" {
		h.writeError(w, ir.FormatOpenAIChat, &ir.Error{Type: ir.ErrServer, Message: "本地产物未启用"})
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/media/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) != 2 {
		http.NotFound(w, r)
		return
	}
	for _, part := range parts {
		if part == "" || strings.Contains(part, "..") || strings.ContainsAny(part, `/\`) {
			http.NotFound(w, r)
			return
		}
	}
	path := filepath.Join(dir, parts[0], parts[1])
	if _, err := os.Stat(path); err != nil {
		http.NotFound(w, r)
		return
	}
	http.ServeFile(w, r, path)
}

// lookupProvider finds a channel by id.
//
// The registered candidates are only the ones the data plane has seen, so a
// channel that exists in the configuration but has not served a request yet
// would be invisible. The store is the source of truth.
func (h *Handler) lookupProvider(id string) (model.Provider, bool) {
	if provider, ok := h.registeredProvider(id); ok {
		return provider, true
	}
	provider, err := h.store.GetProvider(id)
	if err != nil || provider == nil {
		return model.Provider{}, false
	}
	return *provider, true
}

// mediaDir returns the directory artifacts are stored in.
func (h *Handler) mediaDir() string { return h.mediaDirPath }

// SetMediaDir sets the directory artifacts are stored in.
func (h *Handler) SetMediaDir(dir string) { h.mediaDirPath = dir }

// ListGenerationTasks returns the recorded generation tasks.
func (h *Handler) ListGenerationTasks(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	if offset < 0 {
		offset = 0
	}
	filter := gen.TaskFilter{
		Kind:       r.URL.Query().Get("kind"),
		State:      r.URL.Query().Get("state"),
		Model:      r.URL.Query().Get("model"),
		ProviderID: r.URL.Query().Get("provider_id"),
		Limit:      limit,
		Offset:     offset,
	}
	filter.Since = generationSince(r)
	tasks, total, err := h.store.ListGenerationTasks(filter)
	if err != nil {
		h.writeError(w, ir.FormatOpenAIChat, &ir.Error{Type: ir.ErrServer, Message: err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": tasks, "total": total, "limit": limit, "offset": offset})
}

// generationSince resolves the list/stats window from range or an explicit
// since timestamp. A nil result means all time.
func generationSince(r *http.Request) *time.Time {
	switch r.URL.Query().Get("range") {
	case "today":
		now := time.Now()
		year, month, day := now.Date()
		since := time.Date(year, month, day, 0, 0, 0, 0, now.Location())
		return &since
	case "24h":
		since := time.Now().Add(-24 * time.Hour)
		return &since
	case "7d":
		since := time.Now().Add(-7 * 24 * time.Hour)
		return &since
	case "30d":
		since := time.Now().Add(-30 * 24 * time.Hour)
		return &since
	}
	if raw := r.URL.Query().Get("since"); raw != "" {
		if parsed, err := time.Parse(time.RFC3339, raw); err == nil {
			return &parsed
		}
	}
	return nil
}

// HandleVideoTaskStatus answers a client polling a video task.
//
// The client receives a gateway task id when it submits a video job, so it
// must be able to query that id. The control plane's task endpoint serves the
// console; this one serves API clients and uses the generation response shape.
func (h *Handler) HandleVideoTaskStatus(w http.ResponseWriter, r *http.Request) {
	id := strings.Trim(strings.TrimPrefix(r.URL.Path, "/v1/videos/"), "/")
	id = strings.TrimSuffix(id, "/cancel")
	if id == "" {
		h.writeError(w, ir.FormatOpenAIChat, &ir.Error{Type: ir.ErrInvalidRequest, Message: "缺少任务号"})
		return
	}
	task, err := h.store.GetGenerationTask(id)
	if err != nil || task == nil {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id":       task.ID,
		"object":   "video.generation",
		"status":   string(task.State),
		"progress": task.Progress,
		"data":     task.Artifacts,
		"error":    task.Error,
		"created":  task.CreatedAt.Unix(),
	})
}

// HandleVideoTaskCancel cancels a video task for an API client.
func (h *Handler) HandleVideoTaskCancel(w http.ResponseWriter, r *http.Request) {
	id := strings.Trim(strings.TrimPrefix(r.URL.Path, "/v1/videos/"), "/")
	id = strings.TrimSuffix(id, "/cancel")
	if id == "" {
		h.writeError(w, ir.FormatOpenAIChat, &ir.Error{Type: ir.ErrInvalidRequest, Message: "缺少任务号"})
		return
	}
	task, err := h.store.GetGenerationTask(id)
	if err != nil || task == nil {
		http.NotFound(w, r)
		return
	}
	if h.generations == nil {
		h.writeError(w, ir.FormatOpenAIChat, &ir.Error{Type: ir.ErrServer, Message: "生成功能未启用"})
		return
	}
	provider, ok := h.lookupProvider(task.ProviderID)
	if !ok {
		h.writeError(w, ir.FormatOpenAIChat, &ir.Error{Type: ir.ErrServer, Message: "渠道不存在"})
		return
	}
	if err := h.generations.Cancel(r.Context(), task, provider); err != nil {
		h.writeError(w, ir.FormatOpenAIChat, &ir.Error{Type: ir.ErrInvalidRequest, Message: err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": task.ID, "status": string(task.State)})
}

// GetGenerationTask returns one task with its transition history.
func (h *Handler) GetGenerationTask(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/v1/media/")
	id = strings.TrimSuffix(id, "/")
	if id == "" {
		h.writeError(w, ir.FormatOpenAIChat, &ir.Error{Type: ir.ErrInvalidRequest, Message: "缺少任务号"})
		return
	}
	task, err := h.store.GetGenerationTask(id)
	if err != nil || task == nil {
		http.NotFound(w, r)
		return
	}
	events, _ := h.store.ListGenerationTaskEvents(id)
	writeJSON(w, http.StatusOK, map[string]any{"task": task, "events": events})
}

// RefreshGenerationTask asks the upstream once more, for a task that stopped
// being tracked after its expiry window. It never resubmits the task.
func (h *Handler) RefreshGenerationTask(w http.ResponseWriter, r *http.Request) {
	id := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/media/"), "/")
	id = strings.TrimSuffix(id, "/refresh")
	task, err := h.store.GetGenerationTask(id)
	if err != nil || task == nil {
		http.NotFound(w, r)
		return
	}
	if h.generations == nil {
		h.writeError(w, ir.FormatOpenAIChat, &ir.Error{Type: ir.ErrServer, Message: "生成功能未启用"})
		return
	}
	provider, ok := h.lookupProvider(task.ProviderID)
	if !ok {
		h.writeError(w, ir.FormatOpenAIChat, &ir.Error{Type: ir.ErrServer, Message: "渠道不存在"})
		return
	}
	spec, ok := driver.SpecFor(provider.Driver)
	if !ok || len(spec.Media.KindList()) == 0 {
		h.writeError(w, ir.FormatOpenAIChat, &ir.Error{Type: ir.ErrInvalidRequest, Message: "渠道没有轮询声明"})
		return
	}
	if err := h.generations.Poll(r.Context(), task, provider, spec.Media); err != nil {
		h.writeError(w, ir.FormatOpenAIChat, &ir.Error{Type: ir.ErrInvalidRequest, Message: err.Error()})
		return
	}
	updated, _ := h.store.GetGenerationTask(id)
	events, _ := h.store.ListGenerationTaskEvents(id)
	writeJSON(w, http.StatusOK, map[string]any{"task": updated, "events": events})
}

// CancelGenerationTask stops a running generation task.
func (h *Handler) CancelGenerationTask(w http.ResponseWriter, r *http.Request) {
	id := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/media/"), "/")
	id = strings.TrimSuffix(id, "/cancel")
	task, err := h.store.GetGenerationTask(id)
	if err != nil || task == nil {
		http.NotFound(w, r)
		return
	}
	if h.generations == nil {
		h.writeError(w, ir.FormatOpenAIChat, &ir.Error{Type: ir.ErrServer, Message: "生成功能未启用"})
		return
	}
	provider, ok := h.lookupProvider(task.ProviderID)
	if !ok {
		h.writeError(w, ir.FormatOpenAIChat, &ir.Error{Type: ir.ErrServer, Message: "渠道不存在"})
		return
	}
	if err := h.generations.Cancel(r.Context(), task, provider); err != nil {
		h.writeError(w, ir.FormatOpenAIChat, &ir.Error{Type: ir.ErrInvalidRequest, Message: err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "id": task.ID})
}

// generationRetryRequest carries the body of a manual retry.
type generationRetryRequest struct {
	Model  string `json:"model"`
	Prompt string `json:"prompt"`
}

// RetryGenerationTask resubmits a failed generation as a new task.
//
// A retry is a deliberate act: generation is billed per item, so a failed task
// is never resubmitted automatically.
func (h *Handler) RetryGenerationTask(w http.ResponseWriter, r *http.Request) {
	id := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/media/"), "/")
	id = strings.TrimSuffix(id, "/retry")
	task, err := h.store.GetGenerationTask(id)
	if err != nil || task == nil {
		http.NotFound(w, r)
		return
	}
	if !task.State.Terminal() {
		h.writeError(w, ir.FormatOpenAIChat, &ir.Error{
			Type: ir.ErrInvalidRequest, Message: "任务尚未结束，无需重试",
		})
		return
	}
	if h.generations == nil {
		h.writeError(w, ir.FormatOpenAIChat, &ir.Error{Type: ir.ErrServer, Message: "生成功能未启用"})
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		h.writeError(w, ir.FormatOpenAIChat, &ir.Error{Type: ir.ErrInvalidRequest, Message: "读取请求体失败"})
		return
	}
	var payload generationRetryRequest
	if len(body) > 0 {
		if err := json.Unmarshal(body, &payload); err != nil {
			h.writeError(w, ir.FormatOpenAIChat, &ir.Error{Type: ir.ErrInvalidRequest, Message: "请求体不是 JSON"})
			return
		}
	}
	if payload.Model == "" {
		payload.Model = task.Model
	}
	if payload.Prompt == "" {
		payload.Prompt = task.Prompt
	}
	requestBody, _ := json.Marshal(map[string]any{
		"model": payload.Model, "prompt": payload.Prompt,
	})
	requestKind := router.RequestKindImage
	if task.Kind == gen.KindVideo {
		requestKind = router.RequestKindVideo
	}
	resolution, err := h.dispatcher.ResolveForKind("", payload.Model, router.StrategyWeight, requestKind)
	if err != nil || len(resolution.Candidates) == 0 {
		h.writeError(w, ir.FormatOpenAIChat, &ir.Error{
			Type: ir.ErrOverloaded, Message: "没有可用的渠道支持该生成类型",
		})
		return
	}
	provider := resolution.Candidates[0]
	spec, ok := driver.SpecFor(provider.Driver)
	if !ok {
		h.writeError(w, ir.FormatOpenAIChat, &ir.Error{Type: ir.ErrServer, Message: "渠道插件未安装"})
		return
	}
	retry, submitErr := h.generations.Submit(r.Context(), gen.SubmitRequest{
		Kind: task.Kind, Mode: task.Mode, Model: payload.Model, Prompt: payload.Prompt,
		Body: requestBody, Provider: provider, MediaSpec: spec.Media,
		RequestID: ExtractOrGenerateRequestID(r), APIKeyID: task.APIKeyID,
	})
	if retry == nil && submitErr != nil {
		h.writeError(w, ir.FormatOpenAIChat, &ir.Error{Type: ir.ErrServer, Message: submitErr.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "task": retry})
}

// GenerationStats reports the counters the console header shows.
func (h *Handler) GenerationStats(w http.ResponseWriter, r *http.Request) {
	h.generationStats(w, r)
}

// generationStats reports the counters the console header shows.
//
// generationStats reports the counters for the selected window.
func (h *Handler) generationStats(w http.ResponseWriter, r *http.Request) {
	since := generationSince(r)
	if since == nil {
		now := time.Now()
		year, month, day := now.Date()
		start := time.Date(year, month, day, 0, 0, 0, 0, now.Location())
		since = &start
	}
	tasks, _, err := h.store.ListGenerationTasks(gen.TaskFilter{Since: since, Limit: 500})
	if err != nil {
		h.writeError(w, ir.FormatOpenAIChat, &ir.Error{Type: ir.ErrServer, Message: err.Error()})
		return
	}
	var images, videos, running, succeeded, failed int
	var cost float64
	for _, task := range tasks {
		switch task.Kind {
		case gen.KindImage:
			images++
		case gen.KindVideo:
			videos++
		}
		switch task.State {
		case gen.TaskSucceeded:
			succeeded++
		case gen.TaskFailed, gen.TaskExpired:
			failed++
		default:
			running++
		}
		if task.CostKnown {
			cost += task.CostUSD
		}
	}
	total := succeeded + failed
	successRate := 0.0
	if total > 0 {
		successRate = float64(succeeded) / float64(total) * 100
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"images": images, "videos": videos, "running": running,
		"succeeded": succeeded, "failed": failed,
		"success_rate": successRate, "cost_usd": cost,
	})
}

// metricsActiveGuard keeps the metrics import meaningful when generation
// handling is compiled without metrics calls.
var _ = metrics.IncActive

// generationKindForTask maps a task kind to the router request kind.
func generationKindForTask(kind string) router.RequestKind {
	if kind == gen.KindVideo {
		return router.RequestKindVideo
	}
	return router.RequestKindImage
}
