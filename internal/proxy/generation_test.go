package proxy

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yambrouter/yambrouter/internal/db"
	"github.com/yambrouter/yambrouter/internal/driver"
	"github.com/yambrouter/yambrouter/internal/gen"
	"github.com/yambrouter/yambrouter/internal/model"
	"github.com/yambrouter/yambrouter/internal/pricing"
	"github.com/yambrouter/yambrouter/internal/resilience"
	"github.com/yambrouter/yambrouter/internal/router"
	"github.com/yambrouter/yambrouter/internal/session"
)

// generationUpstream is a fake generation provider.
type generationUpstream struct {
	mu sync.Mutex

	submitCalls int
	pollCalls   int
	cancelCalls int

	submitBody []byte
	submitPath string
	pollPath   string

	imageResponse  string
	videoResponse  string
	pollResponses  []string
	artifactBytes  []byte
	artifactServed bool
}

// installGenerationPlugin registers a plugin that declares image and video
// capabilities, so the router can select the channel for generation requests.
func installGenerationPlugin(t *testing.T) {
	t.Helper()
	spec := driver.Spec{
		ID: "gen_test", DisplayName: "Gen Test", Category: driver.CategorySelfHosted,
		DefaultProtocol: "openai.chat", DefaultEndpoints: []string{"openai.chat"},
		Auth: driver.Auth{Scheme: driver.AuthBearer},
		Media: driver.MediaSpec{
			Kinds: []string{"image", "video"},
			Image: &driver.MediaImageSpec{
				Mode: "sync", Path: "/v1/images/generations", EditPath: "/v1/images/edits",
				Artifacts: "data[].url", Error: "error.message",
			},
			Video: &driver.MediaVideoSpec{
				Mode: "async", Path: "/v1/videos", TaskID: "data.task_id",
				Poll: &driver.MediaPollSpec{
					Path: "/v1/videos/{task_id}", Status: "data.status",
					StatusMap: map[string][]string{
						"running":   {"processing"},
						"succeeded": {"completed"},
						"failed":    {"failed"},
					},
					Artifacts: "data.videos[*].url",
				},
				Cancel: &driver.MediaCancelSpec{Method: "POST", Path: "/v1/videos/{task_id}/cancel"},
			},
		},
	}
	blob, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "gen_test.json"), blob, 0o644); err != nil {
		t.Fatal(err)
	}
	loaded, errs := driver.LoadManifests(dir)
	if len(errs) > 0 {
		t.Fatalf("plugin rejected: %v", errs)
	}
	if len(loaded) != 1 {
		t.Fatalf("plugin not loaded: %+v", loaded)
	}
	t.Cleanup(func() { driver.Reload("") })
}

// newGenerationHandler builds a handler with the generation plane installed.
func newGenerationHandler(t *testing.T, upstream *httptest.Server) (*Handler, *db.Store) {
	t.Helper()
	store, err := db.NewStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	sessions := session.NewStore(5 * time.Minute)
	cb := resilience.NewCircuitBreaker(3, time.Second)
	dispatcher := router.NewDispatcher(store, sessions, cb)
	h := NewHandler(dispatcher, sessions, cb, store, Options{})

	mediaDir := t.TempDir()
	executor := gen.NewExecutor(gen.Options{
		Store: store, Upstream: gen.NewHTTPUpstream(), MediaDir: mediaDir,
	})
	h.SetGenerationExecutor(executor)
	h.SetMediaPrices(pricing.NewMediaTable())
	h.SetMediaDir(mediaDir)

	p := &model.Provider{
		ID: "gen-p", Name: "Gen Channel", BaseURL: upstream.URL, APIKey: "k",
		Driver: "gen_test", Protocol: "openai", Priority: 1, Weight: 10,
		Status: "active", ModelsSupported: "*",
	}
	if err := store.UpsertProvider(p); err != nil {
		t.Fatal(err)
	}
	return h, store
}

// waitForLogs waits for the asynchronous audit writer to persist entries.
func waitForLogs(t *testing.T, store *db.Store, want int) []model.DecisionLog {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		logs, _, err := store.ListDecisionLogs(db.DecisionLogFilter{}, 10, 0)
		if err == nil && len(logs) >= want {
			return logs
		}
		time.Sleep(10 * time.Millisecond)
	}
	logs, _, err := store.ListDecisionLogs(db.DecisionLogFilter{}, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(logs) < want {
		t.Fatalf("want %d audit entries, got %d", want, len(logs))
	}
	return logs
}

// TestEndToEndImageGeneration 验证文生图走完整数据面并返回产物。
func TestEndToEndImageGeneration(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"url":"https://cdn.example/a.png"}]}`))
	}))
	defer upstream.Close()
	installGenerationPlugin(t)

	h, store := newGenerationHandler(t, upstream)
	defer store.Close()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations",
		strings.NewReader(`{"model":"seedream-4.0","prompt":"一只猫","size":"1024x1024"}`))
	h.HandleImageGeneration(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Data []struct {
			URL string `json:"url"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Data) != 1 {
		t.Fatalf("data = %+v", payload.Data)
	}
	// The artifact is recorded with a fetchable address: a local path when the
	// download succeeded, the upstream address otherwise.
	if payload.Data[0].URL == "" {
		t.Error("no artifact address returned")
	}
	// The task is recorded.
	tasks, total, err := store.ListGenerationTasks(gen.TaskFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 {
		t.Fatalf("want 1 recorded task, got %d", total)
	}
	if tasks[0].State != gen.TaskSucceeded {
		t.Errorf("state = %q, want succeeded", tasks[0].State)
	}
	if tasks[0].Model != "seedream-4.0" {
		t.Errorf("model = %q", tasks[0].Model)
	}
}

// TestEndToEndImageGenerationIsRecordedInAudit 验证生成请求进入审计日志。
func TestEndToEndImageGenerationIsRecordedInAudit(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"url":"https://cdn.example/a.png"}]}`))
	}))
	defer upstream.Close()
	installGenerationPlugin(t)

	h, store := newGenerationHandler(t, upstream)
	defer store.Close()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations",
		strings.NewReader(`{"model":"seedream-4.0","prompt":"猫"}`))
	h.HandleImageGeneration(rec, req)
	// The audit writer is asynchronous, so the entry appears shortly after.
	logs := waitForLogs(t, store, 1)
	// The request kind and the task id are columns, not metadata: the cost
	// report and the task page both find them by value.
	if logs[0].RequestKind != "image" {
		t.Errorf("request kind = %q, want image", logs[0].RequestKind)
	}
	if logs[0].TaskID == "" {
		t.Error("audit entry does not link the task")
	}
	tasks, _, _ := store.ListGenerationTasks(gen.TaskFilter{})
	if len(tasks) != 1 {
		t.Fatalf("want 1 task, got %d", len(tasks))
	}
	if logs[0].TaskID != tasks[0].ID {
		t.Errorf("audit task id = %q, want %q", logs[0].TaskID, tasks[0].ID)
	}
}

// TestEndToEndAsyncVideoSubmission 验证异步视频返回网关任务号。
func TestEndToEndAsyncVideoSubmission(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/v1/videos" {
			_, _ = w.Write([]byte(`{"data":{"task_id":"up-1"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":{"status":"processing"}}`))
	}))
	defer upstream.Close()
	installGenerationPlugin(t)

	h, store := newGenerationHandler(t, upstream)
	defer store.Close()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/videos",
		strings.NewReader(`{"model":"kling-v2","prompt":"a cat"}`))
	h.HandleVideoGeneration(rec, req)

	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var payload struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.ID == "" {
		t.Fatal("no task id returned")
	}
	if payload.Status != string(gen.TaskRunning) {
		t.Errorf("status = %q, want running", payload.Status)
	}
	tasks, _, _ := store.ListGenerationTasks(gen.TaskFilter{})
	if len(tasks) != 1 {
		t.Fatalf("want 1 task, got %d", len(tasks))
	}
	if tasks[0].Upstream.TaskID != "up-1" {
		t.Errorf("upstream task id = %q", tasks[0].Upstream.TaskID)
	}
	if tasks[0].Upstream.PollPath != "/v1/videos/up-1" {
		t.Errorf("poll path = %q", tasks[0].Upstream.PollPath)
	}
}

// TestEndToEndVideoPollCompletes 验证轮询把视频任务推进到成功。
func TestEndToEndVideoPollCompletes(t *testing.T) {
	var pollCount int
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/v1/videos" {
			_, _ = w.Write([]byte(`{"data":{"task_id":"up-2"}}`))
			return
		}
		pollCount++
		if pollCount == 1 {
			_, _ = w.Write([]byte(`{"data":{"status":"processing","progress":50}}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":{"status":"completed","videos":[{"url":"https://cdn.example/v.mp4"}]}}`))
	}))
	defer upstream.Close()
	installGenerationPlugin(t)

	h, store := newGenerationHandler(t, upstream)
	defer store.Close()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/videos",
		strings.NewReader(`{"model":"kling-v2","prompt":"a cat"}`))
	h.HandleVideoGeneration(rec, req)

	tasks, _, _ := store.ListGenerationTasks(gen.TaskFilter{})
	if len(tasks) != 1 {
		t.Fatalf("want 1 task, got %d", len(tasks))
	}
	task := tasks[0]

	// Poll directly through the executor, the way the scheduler does.
	executor := gen.NewExecutor(gen.Options{Store: store, Upstream: gen.NewHTTPUpstream()})
	provider, err := store.GetProvider("gen-p")
	if err != nil || provider == nil {
		t.Fatalf("provider not found: %v", err)
	}
	spec, _ := driver.SpecFor("gen_test")
	stored, _ := store.GetGenerationTask(task.ID)
	if err := executor.Poll(t.Context(), stored, *provider, spec.Media); err != nil {
		t.Fatalf("poll: %v", err)
	}
	after, _ := store.GetGenerationTask(task.ID)
	if after.State != gen.TaskRunning {
		t.Errorf("state = %q, want running", after.State)
	}
	if err := executor.Poll(t.Context(), after, *provider, spec.Media); err != nil {
		t.Fatalf("poll: %v", err)
	}
	final, _ := store.GetGenerationTask(task.ID)
	if final.State != gen.TaskSucceeded {
		t.Fatalf("state = %q, want succeeded", final.State)
	}
	if len(final.Artifacts) != 1 {
		t.Errorf("artifacts = %+v", final.Artifacts)
	}
}

// TestGenerationIsRejectedWhenNoChannelSupportsIt 验证没有渠道支持时明确报错。
func TestGenerationIsRejectedWhenNoChannelSupportsIt(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{}`))
	}))
	defer upstream.Close()
	installGenerationPlugin(t)

	h, store := newGenerationHandler(t, upstream)
	defer store.Close()
	// The channel declares no generation capability.
	if err := store.UpsertProvider(&model.Provider{
		ID: "plain", Name: "Plain", BaseURL: upstream.URL, Driver: "generic",
		Protocol: "openai", Status: "active", ModelsSupported: "*",
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteProvider("gen-p"); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations",
		strings.NewReader(`{"model":"seedream","prompt":"x"}`))
	h.HandleImageGeneration(rec, req)
	if rec.Code == http.StatusOK {
		t.Fatalf("expected a rejection, got 200: %s", rec.Body.String())
	}
}

// TestGenerationRejectsNonJSONBody 验证坏请求体被拒绝。
func TestGenerationRejectsNonJSONBody(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer upstream.Close()
	installGenerationPlugin(t)

	h, store := newGenerationHandler(t, upstream)
	defer store.Close()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations",
		bytes.NewReader([]byte("not json")))
	h.HandleImageGeneration(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", rec.Code)
	}
}

// TestGenerationRespectsIdempotencyKey 验证重复提交只产生一个任务。
func TestGenerationRespectsIdempotencyKey(t *testing.T) {
	var submitCount int
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		submitCount++
		_, _ = w.Write([]byte(`{"data":[{"url":"https://cdn.example/a.png"}]}`))
	}))
	defer upstream.Close()
	installGenerationPlugin(t)

	h, store := newGenerationHandler(t, upstream)
	defer store.Close()

	for i := 0; i < 2; i++ {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/images/generations",
			strings.NewReader(`{"model":"seedream","prompt":"x"}`))
		req.Header.Set("X-Idempotency-Key", "idem-42")
		h.HandleImageGeneration(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
		}
	}
	if submitCount != 1 {
		t.Errorf("upstream called %d times, want 1", submitCount)
	}
	tasks, total, _ := store.ListGenerationTasks(gen.TaskFilter{})
	if total != 1 {
		t.Errorf("recorded %d tasks, want 1", total)
	}
	if len(tasks) == 1 && tasks[0].IdempotencyKey != "idem-42" {
		t.Errorf("idempotency key = %q", tasks[0].IdempotencyKey)
	}
}

// TestGenerationPricingUsesTheMediaPriceTable 验证按次计价生效。
func TestGenerationPricingUsesTheMediaPriceTable(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"url":"https://cdn.example/a.png"}]}`))
	}))
	defer upstream.Close()
	installGenerationPlugin(t)

	h, store := newGenerationHandler(t, upstream)
	defer store.Close()

	prices := pricing.NewMediaTable()
	prices.Set("image", "seedream-4.0", pricing.MediaRates{PerItem: 0.04})
	h.SetMediaPrices(prices)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations",
		strings.NewReader(`{"model":"seedream-4.0","prompt":"x"}`))
	h.HandleImageGeneration(rec, req)

	tasks, _, _ := store.ListGenerationTasks(gen.TaskFilter{})
	if len(tasks) != 1 {
		t.Fatalf("want 1 task, got %d", len(tasks))
	}
	if !tasks[0].CostKnown {
		t.Error("a priced generation must report a known cost")
	}
	if tasks[0].CostUSD <= 0 {
		t.Errorf("cost = %v, want a positive amount", tasks[0].CostUSD)
	}
}

// TestUnpricedGenerationIsNotReportedAsFree 验证未定价生成不会被当作免费。
func TestUnpricedGenerationIsNotReportedAsFree(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"url":"https://cdn.example/a.png"}]}`))
	}))
	defer upstream.Close()
	installGenerationPlugin(t)

	h, store := newGenerationHandler(t, upstream)
	defer store.Close()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations",
		strings.NewReader(`{"model":"unknown-model","prompt":"x"}`))
	h.HandleImageGeneration(rec, req)

	tasks, _, _ := store.ListGenerationTasks(gen.TaskFilter{})
	if len(tasks) != 1 {
		t.Fatalf("want 1 task, got %d", len(tasks))
	}
	if tasks[0].CostKnown {
		t.Error("an unpriced generation must not report a known cost")
	}
}

// TestCancelGenerationTaskCallsUpstream 验证取消会通知上游。
func TestCancelGenerationTaskCallsUpstream(t *testing.T) {
	var cancelPath string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/cancel") {
			cancelPath = r.URL.Path
			_, _ = w.Write([]byte(`{"status":"ok"}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":{"task_id":"up-3"}}`))
	}))
	defer upstream.Close()
	installGenerationPlugin(t)

	h, store := newGenerationHandler(t, upstream)
	defer store.Close()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/videos",
		strings.NewReader(`{"model":"kling-v2","prompt":"x"}`))
	h.HandleVideoGeneration(rec, req)

	tasks, _, _ := store.ListGenerationTasks(gen.TaskFilter{})
	if len(tasks) != 1 {
		t.Fatalf("want 1 task, got %d", len(tasks))
	}
	cancelRec := httptest.NewRecorder()
	cancelReq := httptest.NewRequest(http.MethodPost, "/api/v1/media/"+tasks[0].ID+"/cancel", nil)
	h.CancelGenerationTask(cancelRec, cancelReq)
	if cancelRec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", cancelRec.Code, cancelRec.Body.String())
	}
	if cancelPath != "/v1/videos/up-3/cancel" {
		t.Errorf("upstream cancel path = %q", cancelPath)
	}
	stored, _ := store.GetGenerationTask(tasks[0].ID)
	if stored.State != gen.TaskCancelled {
		t.Errorf("state = %q, want cancelled", stored.State)
	}
}

// TestRetryCreatesANewTask 验证重试创建新任务而非复活旧任务。
func TestRetryCreatesANewTask(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"url":"https://cdn.example/a.png"}]}`))
	}))
	defer upstream.Close()
	installGenerationPlugin(t)

	h, store := newGenerationHandler(t, upstream)
	defer store.Close()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations",
		strings.NewReader(`{"model":"seedream-4.0","prompt":"x"}`))
	h.HandleImageGeneration(rec, req)

	tasks, _, _ := store.ListGenerationTasks(gen.TaskFilter{})
	if len(tasks) != 1 {
		t.Fatalf("want 1 task, got %d", len(tasks))
	}
	retryRec := httptest.NewRecorder()
	retryReq := httptest.NewRequest(http.MethodPost, "/api/v1/media/"+tasks[0].ID+"/retry",
		strings.NewReader(`{"model":"seedream-4.0","prompt":"x"}`))
	h.RetryGenerationTask(retryRec, retryReq)
	if retryRec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", retryRec.Code, retryRec.Body.String())
	}
	after, total, _ := store.ListGenerationTasks(gen.TaskFilter{})
	if total != 2 {
		t.Fatalf("want 2 tasks after the retry, got %d", total)
	}
	ids := map[string]bool{}
	for _, task := range after {
		ids[task.ID] = true
	}
	if !ids[tasks[0].ID] {
		t.Error("the original task disappeared")
	}
}

// TestMediaArtifactIsServedLocally 验证本地产物可被读取。
func TestMediaArtifactIsServedLocally(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/artifact.png" {
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte("png-bytes"))
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"url":"` + "http://" + r.Host + `/artifact.png"}]}`))
	}))
	defer upstream.Close()
	installGenerationPlugin(t)

	h, store := newGenerationHandler(t, upstream)
	defer store.Close()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations",
		strings.NewReader(`{"model":"seedream-4.0","prompt":"x"}`))
	h.HandleImageGeneration(rec, req)

	tasks, _, _ := store.ListGenerationTasks(gen.TaskFilter{})
	if len(tasks) != 1 {
		t.Fatalf("want 1 task, got %d", len(tasks))
	}
	artifact := tasks[0].Artifacts[0]
	if artifact.LocalPath == "" {
		t.Fatal("artifact was not stored locally")
	}
	dir := filepath.Base(filepath.Dir(artifact.LocalPath))
	name := filepath.Base(artifact.LocalPath)

	serveRec := httptest.NewRecorder()
	serveReq := httptest.NewRequest(http.MethodGet, "/media/"+dir+"/"+name, nil)
	h.ServeMedia(serveRec, serveReq)
	if serveRec.Code != http.StatusOK {
		t.Fatalf("status = %d", serveRec.Code)
	}
	if serveRec.Body.String() != "png-bytes" {
		t.Errorf("body = %q", serveRec.Body.String())
	}
}

// TestMediaPathTraversalIsRefused 验证产物路径穿越被拒绝。
func TestMediaPathTraversalIsRefused(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer upstream.Close()
	installGenerationPlugin(t)

	h, store := newGenerationHandler(t, upstream)
	defer store.Close()

	for _, path := range []string{"/media/../../etc/passwd", "/media/a/../../secret"} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		h.ServeMedia(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Errorf("path %q status = %d, want 404", path, rec.Code)
		}
	}
}

// TestGenerationStatsCountsTasks 验证统计接口聚合任务。
func TestGenerationStatsCountsTasks(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"url":"https://cdn.example/a.png"}]}`))
	}))
	defer upstream.Close()
	installGenerationPlugin(t)

	h, store := newGenerationHandler(t, upstream)
	defer store.Close()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations",
		strings.NewReader(`{"model":"seedream-4.0","prompt":"x"}`))
	h.HandleImageGeneration(rec, req)

	statsRec := httptest.NewRecorder()
	statsReq := httptest.NewRequest(http.MethodGet, "/api/v1/media/stats", nil)
	h.GenerationStats(statsRec, statsReq)
	if statsRec.Code != http.StatusOK {
		t.Fatalf("status = %d", statsRec.Code)
	}
	var payload struct {
		Images    int     `json:"images"`
		Succeeded int     `json:"succeeded"`
		Rate      float64 `json:"success_rate"`
	}
	if err := json.Unmarshal(statsRec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Images != 1 || payload.Succeeded != 1 {
		t.Errorf("stats = %+v", payload)
	}
	if payload.Rate != 100 {
		t.Errorf("success rate = %v, want 100", payload.Rate)
	}
}

// TestGenerationRequiresModelWhitelist 验证模型白名单对生成请求同样生效。
func TestGenerationRequiresModelWhitelist(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"url":"https://cdn.example/a.png"}]}`))
	}))
	defer upstream.Close()
	installGenerationPlugin(t)

	h, store := newGenerationHandler(t, upstream)
	defer store.Close()

	key := &model.ApiKey{ID: "k1", Name: "k", Key: "sk-limited", Role: "standard", Status: "active", Models: "gpt-4o"}
	if err := store.CreateApiKey(key); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations",
		strings.NewReader(`{"model":"seedream-4.0","prompt":"x"}`))
	req.Header.Set("Authorization", "Bearer sk-limited")
	h.HandleImageGeneration(rec, req)
	if rec.Code != http.StatusUnauthorized && rec.Code != http.StatusForbidden {
		t.Errorf("status = %d, want a rejection for a model outside the whitelist", rec.Code)
	}
}

// TestGenerationUpstreamErrorIsReported 验证上游错误被如实上报。
func TestGenerationUpstreamErrorIsReported(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"upstream exploded"}`))
	}))
	defer upstream.Close()
	installGenerationPlugin(t)

	h, store := newGenerationHandler(t, upstream)
	defer store.Close()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations",
		strings.NewReader(`{"model":"seedream-4.0","prompt":"x"}`))
	h.HandleImageGeneration(rec, req)
	if rec.Code == http.StatusOK {
		t.Fatalf("expected an error, got 200: %s", rec.Body.String())
	}
	tasks, _, _ := store.ListGenerationTasks(gen.TaskFilter{})
	if len(tasks) != 1 {
		t.Fatalf("want 1 recorded task, got %d", len(tasks))
	}
	if tasks[0].State != gen.TaskFailed {
		t.Errorf("state = %q, want failed", tasks[0].State)
	}
	if tasks[0].Error == "" {
		t.Error("a failed generation must record the reason")
	}
}

// TestGenerationDoesNotTouchTokenQuota 验证生成不消耗 token 配额。
//
// 生成按件计费，不消耗 token 额度，因此请求不应被 token 配额拦截，
// 也不应产生 token 结算。
func TestGenerationDoesNotTouchTokenQuota(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"url":"https://cdn.example/a.png"}]}`))
	}))
	defer upstream.Close()
	installGenerationPlugin(t)

	h, store := newGenerationHandler(t, upstream)
	defer store.Close()

	key := &model.ApiKey{ID: "k2", Name: "k", Key: "sk-quota", Role: "standard", Status: "active", TokenQuota: 10}
	if err := store.CreateApiKey(key); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations",
		strings.NewReader(`{"model":"seedream-4.0","prompt":"x"}`))
	req.Header.Set("Authorization", "Bearer sk-quota")
	h.HandleImageGeneration(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	stored, err := store.GetApiKey("k2")
	if err != nil || stored == nil {
		t.Fatalf("key not found: %v", err)
	}
	if stored.TokensUsed != 0 {
		t.Errorf("tokens used = %d, want 0", stored.TokensUsed)
	}
}

// TestGenerationRecordsProviderBinding 验证任务绑定渠道。
func TestGenerationRecordsProviderBinding(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"url":"https://cdn.example/a.png"}]}`))
	}))
	defer upstream.Close()
	installGenerationPlugin(t)

	h, store := newGenerationHandler(t, upstream)
	defer store.Close()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations",
		strings.NewReader(`{"model":"seedream-4.0","prompt":"x"}`))
	h.HandleImageGeneration(rec, req)

	tasks, _, _ := store.ListGenerationTasks(gen.TaskFilter{})
	if len(tasks) != 1 {
		t.Fatalf("want 1 task, got %d", len(tasks))
	}
	if tasks[0].ProviderID != "gen-p" {
		t.Errorf("provider = %q, want gen-p", tasks[0].ProviderID)
	}
	if tasks[0].ProviderName == "" {
		t.Error("provider name missing")
	}
	if tasks[0].RequestID == "" {
		t.Error("request id missing")
	}
}

// TestTaskListFilterByKind 验证任务列表按类型过滤。
func TestTaskListFilterByKind(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/v1/videos" {
			_, _ = w.Write([]byte(`{"data":{"task_id":"up-9"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"url":"https://cdn.example/a.png"}]}`))
	}))
	defer upstream.Close()
	installGenerationPlugin(t)

	h, store := newGenerationHandler(t, upstream)
	defer store.Close()

	imageRec := httptest.NewRecorder()
	imageReq := httptest.NewRequest(http.MethodPost, "/v1/images/generations",
		strings.NewReader(`{"model":"seedream-4.0","prompt":"x"}`))
	h.HandleImageGeneration(imageRec, imageReq)

	videoRec := httptest.NewRecorder()
	videoReq := httptest.NewRequest(http.MethodPost, "/v1/videos",
		strings.NewReader(`{"model":"kling-v2","prompt":"x"}`))
	h.HandleVideoGeneration(videoRec, videoReq)

	listRec := httptest.NewRecorder()
	listReq := httptest.NewRequest(http.MethodGet, "/api/v1/media?kind=video", nil)
	h.ListGenerationTasks(listRec, listReq)
	var payload struct {
		Items []struct {
			Kind string `json:"kind"`
		} `json:"items"`
		Total int `json:"total"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Total != 1 {
		t.Fatalf("total = %d, want 1", payload.Total)
	}
	if payload.Items[0].Kind != "video" {
		t.Errorf("kind = %q", payload.Items[0].Kind)
	}
}

// TestGenerationTaskDetailIncludesEvents 验证任务详情包含状态变迁。
func TestGenerationTaskDetailIncludesEvents(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"url":"https://cdn.example/a.png"}]}`))
	}))
	defer upstream.Close()
	installGenerationPlugin(t)

	h, store := newGenerationHandler(t, upstream)
	defer store.Close()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations",
		strings.NewReader(`{"model":"seedream-4.0","prompt":"x"}`))
	h.HandleImageGeneration(rec, req)

	tasks, _, _ := store.ListGenerationTasks(gen.TaskFilter{})
	if len(tasks) != 1 {
		t.Fatalf("want 1 task, got %d", len(tasks))
	}
	detailRec := httptest.NewRecorder()
	detailReq := httptest.NewRequest(http.MethodGet, "/api/v1/media/"+tasks[0].ID, nil)
	h.GetGenerationTask(detailRec, detailReq)
	if detailRec.Code != http.StatusOK {
		t.Fatalf("status = %d", detailRec.Code)
	}
	var payload struct {
		Task   map[string]any   `json:"task"`
		Events []map[string]any `json:"events"`
	}
	if err := json.Unmarshal(detailRec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Events) == 0 {
		t.Error("the task detail must include its transitions")
	}
}

// TestGenerationPromptIsStored 验证提示词入库供画廊展示。
func TestGenerationPromptIsStored(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"url":"https://cdn.example/a.png"}]}`))
	}))
	defer upstream.Close()
	installGenerationPlugin(t)

	h, store := newGenerationHandler(t, upstream)
	defer store.Close()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations",
		strings.NewReader(`{"model":"seedream-4.0","prompt":"一只在雨中的橘猫"}`))
	h.HandleImageGeneration(rec, req)

	tasks, _, _ := store.ListGenerationTasks(gen.TaskFilter{})
	if len(tasks) != 1 {
		t.Fatalf("want 1 task, got %d", len(tasks))
	}
	if tasks[0].Prompt != "一只在雨中的橘猫" {
		t.Errorf("prompt = %q", tasks[0].Prompt)
	}
}

// TestGenerationUsesTheRoutedProvider 验证请求走路由选出的渠道。
func TestGenerationUsesTheRoutedProvider(t *testing.T) {
	var hitSecond bool
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer first.Close()
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitSecond = true
		_, _ = w.Write([]byte(`{"data":[{"url":"https://cdn.example/a.png"}]}`))
	}))
	defer second.Close()
	installGenerationPlugin(t)

	h, store := newGenerationHandler(t, second)
	defer store.Close()
	// A higher-priority channel that cannot serve the request.
	if err := store.UpsertProvider(&model.Provider{
		ID: "gen-p2", Name: "Broken", BaseURL: first.URL, Driver: "gen_test",
		Protocol: "openai", Priority: 1, Weight: 10, Status: "active", ModelsSupported: "*",
	}); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations",
		strings.NewReader(`{"model":"seedream-4.0","prompt":"x"}`))
	h.HandleImageGeneration(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if !hitSecond {
		t.Error("the working channel was not used")
	}
	fmt.Fprint(io.Discard, "")
}
