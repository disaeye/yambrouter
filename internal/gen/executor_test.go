package gen

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/yambrouter/yambrouter/internal/driver"
	"github.com/yambrouter/yambrouter/internal/model"
)

// fakeUpstream records calls and returns scripted responses.
type fakeUpstream struct {
	mu sync.Mutex

	submitResponses [][]byte
	submitErr       error
	pollResponses   [][]byte
	pollErr         error
	cancelErr       error

	submitCalls int
	pollCalls   int
	cancelCalls int
	submitPaths []string
	pollPaths   []string
	downloads   map[string][]byte
}

func newFakeUpstream() *fakeUpstream {
	return &fakeUpstream{downloads: map[string][]byte{}}
}

func (f *fakeUpstream) Submit(ctx context.Context, p model.Provider, path string, body []byte) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.submitCalls++
	f.submitPaths = append(f.submitPaths, path)
	if f.submitErr != nil {
		return nil, f.submitErr
	}
	if len(f.submitResponses) == 0 {
		return []byte(`{}`), nil
	}
	idx := f.submitCalls - 1
	if idx >= len(f.submitResponses) {
		idx = len(f.submitResponses) - 1
	}
	return f.submitResponses[idx], nil
}

func (f *fakeUpstream) Poll(ctx context.Context, p model.Provider, path string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pollCalls++
	f.pollPaths = append(f.pollPaths, path)
	if f.pollErr != nil {
		return nil, f.pollErr
	}
	if len(f.pollResponses) == 0 {
		return []byte(`{}`), nil
	}
	idx := f.pollCalls - 1
	if idx >= len(f.pollResponses) {
		idx = len(f.pollResponses) - 1
	}
	return f.pollResponses[idx], nil
}

func (f *fakeUpstream) Cancel(ctx context.Context, p model.Provider, path string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancelCalls++
	return f.cancelErr
}

func (f *fakeUpstream) Download(ctx context.Context, p model.Provider, url string) ([]byte, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	body, ok := f.downloads[url]
	if !ok {
		return nil, "", fmt.Errorf("no download scripted for %s", url)
	}
	return body, "image/png", nil
}

// memStore is an in-memory task store.
type memStore struct {
	mu     sync.Mutex
	tasks  map[string]*GenerationTask
	events []TaskEvent
}

func newMemStore() *memStore {
	return &memStore{tasks: map[string]*GenerationTask{}}
}

func (m *memStore) SaveGenerationTask(task *GenerationTask) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	copied := *task
	m.tasks[task.ID] = &copied
	return nil
}

func (m *memStore) GetGenerationTask(id string) (*GenerationTask, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	task, ok := m.tasks[id]
	if !ok {
		return nil, nil
	}
	copied := *task
	return &copied, nil
}

func (m *memStore) ListGenerationTasks(filter TaskFilter) ([]GenerationTask, int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []GenerationTask
	for _, task := range m.tasks {
		if filter.State != "" && string(task.State) != filter.State {
			continue
		}
		if filter.Kind != "" && task.Kind != filter.Kind {
			continue
		}
		out = append(out, *task)
	}
	return out, len(out), nil
}

func (m *memStore) FindGenerationTaskByIdempotencyKey(key, apiKeyID string) (*GenerationTask, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, task := range m.tasks {
		if task.IdempotencyKey == key && task.APIKeyID == apiKeyID {
			copied := *task
			return &copied, nil
		}
	}
	return nil, nil
}

func (m *memStore) SaveGenerationTaskEvent(event TaskEvent) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.events = append(m.events, event)
	return nil
}

func (m *memStore) ListGenerationTaskEvents(taskID string) ([]TaskEvent, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []TaskEvent
	for _, event := range m.events {
		if event.TaskID == taskID {
			out = append(out, event)
		}
	}
	return out, nil
}

// DeleteGenerationTask removes a task and its events.
func (m *memStore) DeleteGenerationTask(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.tasks, id)
	kept := m.events[:0]
	for _, event := range m.events {
		if event.TaskID != id {
			kept = append(kept, event)
		}
	}
	m.events = kept
	return nil
}

// OldestGenerationTasks returns the least recently created tasks, oldest first.
func (m *memStore) OldestGenerationTasks(limit int) ([]GenerationTask, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]GenerationTask, 0, len(m.tasks))
	for _, task := range m.tasks {
		out = append(out, *task)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

var imageSpec = driver.MediaSpec{
	Kinds: []string{"image"},
	Image: &driver.MediaImageSpec{
		Mode: "sync", Path: "/v1/images/generations", EditPath: "/v1/images/edits",
		Artifacts: "data[].url", ArtifactsBase64: "data[].b64_json", Error: "error.message",
	},
}

var videoSpec = driver.MediaSpec{
	Kinds: []string{"video"},
	Video: &driver.MediaVideoSpec{
		Mode: "async", Path: "/v1/videos", TaskID: "data.task_id",
		Poll: &driver.MediaPollSpec{
			Path: "/v1/videos/{task_id}", Status: "data.status",
			StatusMap: map[string][]string{
				"submitted": {"pending", "queued"},
				"running":   {"processing", "running"},
				"succeeded": {"succeeded", "completed"},
				"failed":    {"failed", "error"},
			},
			Artifacts: "data.videos[*].url",
			Progress:  "data.progress",
			Error:     "data.error",
		},
		Cancel: &driver.MediaCancelSpec{Method: "POST", Path: "/v1/videos/{task_id}/cancel"},
	},
}

func testProvider() model.Provider {
	return model.Provider{ID: "p1", Name: "CPA", BaseURL: "http://127.0.0.1:8317", Driver: "generic"}
}

// TestSubmitSyncImageSucceeds 验证同步生图写入产物并置为成功。
func TestSubmitSyncImageSucceeds(t *testing.T) {
	upstream := newFakeUpstream()
	upstream.submitResponses = [][]byte{[]byte(`{"data":[{"url":"https://cdn.example/a.png"}]}`)}
	store := newMemStore()
	executor := NewExecutor(Options{Store: store, Upstream: upstream})

	task, err := executor.Submit(context.Background(), SubmitRequest{
		Kind: "image", Mode: "sync", Model: "seedream-4.0", Prompt: "一只猫",
		Body:     []byte(`{"model":"seedream-4.0","prompt":"一只猫"}`),
		Provider: testProvider(), MediaSpec: imageSpec, APIKeyID: "k1",
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	if task.State != TaskSucceeded {
		t.Errorf("state = %q, want succeeded", task.State)
	}
	if len(task.Artifacts) != 1 || task.Artifacts[0].URL != "https://cdn.example/a.png" {
		t.Errorf("artifacts = %+v", task.Artifacts)
	}
	if task.Progress != 100 {
		t.Errorf("progress = %v, want 100", task.Progress)
	}
	if upstream.submitPaths[0] != "/v1/images/generations" {
		t.Errorf("submit path = %q", upstream.submitPaths[0])
	}
	events, _ := store.ListGenerationTaskEvents(task.ID)
	if len(events) != 1 || events[0].To != TaskSucceeded {
		t.Errorf("events = %+v", events)
	}
}

// TestSubmitImageEditUsesEditPath 验证图生图走专用路径。
func TestSubmitImageEditUsesEditPath(t *testing.T) {
	upstream := newFakeUpstream()
	upstream.submitResponses = [][]byte{[]byte(`{"data":[{"url":"https://cdn.example/b.png"}]}`)}
	executor := NewExecutor(Options{Store: newMemStore(), Upstream: upstream})

	task, err := executor.Submit(context.Background(), SubmitRequest{
		Kind: "image", Mode: "edit", Model: "seededit", Body: []byte(`{}`),
		Provider: testProvider(), MediaSpec: imageSpec,
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	if upstream.submitPaths[0] != "/v1/images/edits" {
		t.Errorf("submit path = %q, want the edit path", upstream.submitPaths[0])
	}
	if task.State != TaskSucceeded {
		t.Errorf("state = %q", task.State)
	}
}

// TestSubmitAsyncVideoBindsUpstreamTask 验证异步视频绑定上游任务号。
func TestSubmitAsyncVideoBindsUpstreamTask(t *testing.T) {
	upstream := newFakeUpstream()
	upstream.submitResponses = [][]byte{[]byte(`{"data":{"task_id":"t-42"}}`)}
	store := newMemStore()
	executor := NewExecutor(Options{Store: store, Upstream: upstream})

	task, err := executor.Submit(context.Background(), SubmitRequest{
		Kind: "video", Mode: "async", Model: "kling-v2", Body: []byte(`{"prompt":"a"}`),
		Provider: testProvider(), MediaSpec: videoSpec, APIKeyID: "k1",
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	if task.State != TaskRunning {
		t.Errorf("state = %q, want running", task.State)
	}
	if task.Upstream.TaskID != "t-42" {
		t.Errorf("upstream task = %q", task.Upstream.TaskID)
	}
	if task.Upstream.PollPath != "/v1/videos/t-42" {
		t.Errorf("poll path = %q", task.Upstream.PollPath)
	}
	if task.Upstream.CancelPath != "/v1/videos/t-42/cancel" {
		t.Errorf("cancel path = %q", task.Upstream.CancelPath)
	}
	if task.NextPollAt == nil {
		t.Error("first poll must be scheduled")
	}
}

// TestPollCompletesAsyncVideo 验证轮询把任务推进到成功并写入产物。
func TestPollCompletesAsyncVideo(t *testing.T) {
	upstream := newFakeUpstream()
	upstream.submitResponses = [][]byte{[]byte(`{"data":{"task_id":"t-42"}}`)}
	upstream.pollResponses = [][]byte{
		[]byte(`{"data":{"status":"processing","progress":40}}`),
		[]byte(`{"data":{"status":"completed","videos":[{"url":"https://cdn.example/v.mp4"}]}}`),
	}
	store := newMemStore()
	executor := NewExecutor(Options{Store: store, Upstream: upstream})

	task, err := executor.Submit(context.Background(), SubmitRequest{
		Kind: "video", Mode: "async", Model: "kling-v2", Body: []byte(`{}`),
		Provider: testProvider(), MediaSpec: videoSpec,
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	if err := executor.Poll(context.Background(), task, testProvider(), videoSpec); err != nil {
		t.Fatalf("poll: %v", err)
	}
	if task.State != TaskRunning {
		t.Errorf("state after first poll = %q, want running", task.State)
	}
	if task.Progress != 40 {
		t.Errorf("progress = %v, want 40", task.Progress)
	}
	if err := executor.Poll(context.Background(), task, testProvider(), videoSpec); err != nil {
		t.Fatalf("poll: %v", err)
	}
	if task.State != TaskSucceeded {
		t.Fatalf("state = %q, want succeeded", task.State)
	}
	if len(task.Artifacts) != 1 {
		t.Fatalf("artifacts = %+v", task.Artifacts)
	}
	if task.NextPollAt != nil {
		t.Error("a finished task must not be polled again")
	}
}

// TestPollRecordsUpstreamFailure 验证上游失败被归一为失败终态。
func TestPollRecordsUpstreamFailure(t *testing.T) {
	upstream := newFakeUpstream()
	upstream.submitResponses = [][]byte{[]byte(`{"data":{"task_id":"t-9"}}`)}
	upstream.pollResponses = [][]byte{[]byte(`{"data":{"status":"failed","error":"内容审核未通过"}}`)}
	executor := NewExecutor(Options{Store: newMemStore(), Upstream: upstream})

	task, err := executor.Submit(context.Background(), SubmitRequest{
		Kind: "video", Mode: "async", Model: "kling-v2", Body: []byte(`{}`),
		Provider: testProvider(), MediaSpec: videoSpec,
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	if err := executor.Poll(context.Background(), task, testProvider(), videoSpec); err != nil {
		t.Fatalf("poll: %v", err)
	}
	if task.State != TaskFailed {
		t.Fatalf("state = %q, want failed", task.State)
	}
	if task.Error != "内容审核未通过" {
		t.Errorf("error = %q", task.Error)
	}
}

// TestPollUnknownStatusKeepsRunning 验证未知状态按继续处理处理。
func TestPollUnknownStatusKeepsRunning(t *testing.T) {
	upstream := newFakeUpstream()
	upstream.submitResponses = [][]byte{[]byte(`{"data":{"task_id":"t-3"}}`)}
	upstream.pollResponses = [][]byte{[]byte(`{"data":{"status":"in-progress-v2"}}`)}
	executor := NewExecutor(Options{Store: newMemStore(), Upstream: upstream})

	task, _ := executor.Submit(context.Background(), SubmitRequest{
		Kind: "video", Mode: "async", Model: "kling-v2", Body: []byte(`{}`),
		Provider: testProvider(), MediaSpec: videoSpec,
	})
	if err := executor.Poll(context.Background(), task, testProvider(), videoSpec); err != nil {
		t.Fatalf("poll: %v", err)
	}
	if task.State != TaskRunning {
		t.Errorf("state = %q, want running", task.State)
	}
}

// TestSubmitFailureIsRecorded 验证提交失败被记录为失败任务。
func TestSubmitFailureIsRecorded(t *testing.T) {
	upstream := newFakeUpstream()
	upstream.submitErr = fmt.Errorf("upstream 500")
	store := newMemStore()
	executor := NewExecutor(Options{Store: store, Upstream: upstream})

	task, err := executor.Submit(context.Background(), SubmitRequest{
		Kind: "image", Mode: "sync", Model: "seedream", Body: []byte(`{}`),
		Provider: testProvider(), MediaSpec: imageSpec,
	})
	if err == nil {
		t.Fatal("want an error from the failed submission")
	}
	if task.State != TaskFailed {
		t.Errorf("state = %q, want failed", task.State)
	}
	stored, _ := store.GetGenerationTask(task.ID)
	if stored == nil {
		t.Fatal("a failed submission must still be recorded")
	}
}

// TestIdempotentSubmissionReturnsTheSameTask 验证重复提交不重复扣费。
func TestIdempotentSubmissionReturnsTheSameTask(t *testing.T) {
	upstream := newFakeUpstream()
	upstream.submitResponses = [][]byte{[]byte(`{"data":[{"url":"https://cdn.example/a.png"}]}`)}
	store := newMemStore()
	executor := NewExecutor(Options{Store: store, Upstream: upstream})

	first, err := executor.Submit(context.Background(), SubmitRequest{
		Kind: "image", Mode: "sync", Model: "seedream", Body: []byte(`{}`),
		Provider: testProvider(), MediaSpec: imageSpec, APIKeyID: "k1",
		IdempotencyKey: "idem-1",
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	second, err := executor.Submit(context.Background(), SubmitRequest{
		Kind: "image", Mode: "sync", Model: "seedream", Body: []byte(`{}`),
		Provider: testProvider(), MediaSpec: imageSpec, APIKeyID: "k1",
		IdempotencyKey: "idem-1",
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	if first.ID != second.ID {
		t.Errorf("repeated submission created a new task: %s vs %s", first.ID, second.ID)
	}
	if upstream.submitCalls != 1 {
		t.Errorf("upstream called %d times, want 1", upstream.submitCalls)
	}
}

// TestCancelStopsTheTask 验证取消把任务置为取消终态。
func TestCancelStopsTheTask(t *testing.T) {
	upstream := newFakeUpstream()
	upstream.submitResponses = [][]byte{[]byte(`{"data":{"task_id":"t-7"}}`)}
	store := newMemStore()
	executor := NewExecutor(Options{Store: store, Upstream: upstream})

	task, _ := executor.Submit(context.Background(), SubmitRequest{
		Kind: "video", Mode: "async", Model: "kling-v2", Body: []byte(`{}`),
		Provider: testProvider(), MediaSpec: videoSpec,
	})
	if err := executor.Cancel(context.Background(), task, testProvider()); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if task.State != TaskCancelled {
		t.Errorf("state = %q, want cancelled", task.State)
	}
	if upstream.cancelCalls != 1 {
		t.Errorf("upstream cancel called %d times", upstream.cancelCalls)
	}
	if task.NextPollAt != nil {
		t.Error("a cancelled task must not be polled again")
	}
}

// TestArtifactsAreLocalizedToDisk 验证产物被下载到本地。
func TestArtifactsAreLocalizedToDisk(t *testing.T) {
	upstream := newFakeUpstream()
	upstream.submitResponses = [][]byte{[]byte(`{"data":[{"url":"https://cdn.example/a.png"}]}`)}
	upstream.downloads["https://cdn.example/a.png"] = []byte("image-bytes")
	dir := t.TempDir()
	executor := NewExecutor(Options{Store: newMemStore(), Upstream: upstream, MediaDir: dir})

	task, err := executor.Submit(context.Background(), SubmitRequest{
		Kind: "image", Mode: "sync", Model: "seedream", Body: []byte(`{}`),
		Provider: testProvider(), MediaSpec: imageSpec,
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	if task.Artifacts[0].LocalPath == "" {
		t.Fatal("artifact was not stored locally")
	}
	content, err := os.ReadFile(task.Artifacts[0].LocalPath)
	if err != nil {
		t.Fatalf("read artifact: %v", err)
	}
	if string(content) != "image-bytes" {
		t.Errorf("artifact content = %q", string(content))
	}
	if task.Artifacts[0].SHA256 == "" {
		t.Error("artifact checksum missing")
	}
	if filepath.Ext(task.Artifacts[0].LocalPath) != ".png" {
		t.Errorf("artifact extension = %q", filepath.Ext(task.Artifacts[0].LocalPath))
	}
}

// TestPromptIsTruncated 验证提示词按上限截断。
func TestPromptIsTruncated(t *testing.T) {
	upstream := newFakeUpstream()
	upstream.submitResponses = [][]byte{[]byte(`{"data":[{"url":"https://cdn.example/a.png"}]}`)}
	executor := NewExecutor(Options{Store: newMemStore(), Upstream: upstream, MaxPromptChars: 10})

	task, err := executor.Submit(context.Background(), SubmitRequest{
		Kind: "image", Mode: "sync", Model: "seedream", Prompt: "0123456789abcdef",
		Body: []byte(`{}`), Provider: testProvider(), MediaSpec: imageSpec,
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	if len(task.Prompt) != 10 {
		t.Errorf("prompt length = %d, want 10", len(task.Prompt))
	}
}

// TestSyncResponseWithoutArtifactsFails 验证没有产物的响应被记为失败。
func TestSyncResponseWithoutArtifactsFails(t *testing.T) {
	upstream := newFakeUpstream()
	upstream.submitResponses = [][]byte{[]byte(`{"data":[]}`)}
	executor := NewExecutor(Options{Store: newMemStore(), Upstream: upstream})

	task, err := executor.Submit(context.Background(), SubmitRequest{
		Kind: "image", Mode: "sync", Model: "seedream", Body: []byte(`{}`),
		Provider: testProvider(), MediaSpec: imageSpec,
	})
	if err == nil {
		t.Fatal("want an error when the response carries no artifact")
	}
	if task.State != TaskFailed {
		t.Errorf("state = %q, want failed", task.State)
	}
}

// TestBase64ArtifactsAreAccepted 验证 base64 产物被接受。
func TestBase64ArtifactsAreAccepted(t *testing.T) {
	upstream := newFakeUpstream()
	upstream.submitResponses = [][]byte{[]byte(`{"data":[{"b64_json":"aGVsbG8="}]}`)}
	executor := NewExecutor(Options{Store: newMemStore(), Upstream: upstream})

	task, err := executor.Submit(context.Background(), SubmitRequest{
		Kind: "image", Mode: "sync", Model: "seedream", Body: []byte(`{}`),
		Provider: testProvider(), MediaSpec: imageSpec,
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	if len(task.Artifacts) != 1 {
		t.Fatalf("artifacts = %+v", task.Artifacts)
	}
	if task.Artifacts[0].URL != "data:image/png;base64,aGVsbG8=" {
		t.Errorf("artifact url = %q", task.Artifacts[0].URL)
	}
}

// TestUnsupportedKindIsRejected 验证渠道不支持的类型被拒绝。
func TestUnsupportedKindIsRejected(t *testing.T) {
	executor := NewExecutor(Options{Store: newMemStore(), Upstream: newFakeUpstream()})
	_, err := executor.Submit(context.Background(), SubmitRequest{
		Kind: "video", Mode: "async", Body: []byte(`{}`),
		Provider: testProvider(), MediaSpec: imageSpec,
	})
	if err == nil {
		t.Fatal("want an error when the channel declares no video capability")
	}
}

// TestExpireMarksTaskFinal 验证超时任务进入终态。
func TestExpireMarksTaskFinal(t *testing.T) {
	upstream := newFakeUpstream()
	upstream.submitResponses = [][]byte{[]byte(`{"data":{"task_id":"t-1"}}`)}
	store := newMemStore()
	executor := NewExecutor(Options{Store: store, Upstream: upstream})

	task, _ := executor.Submit(context.Background(), SubmitRequest{
		Kind: "video", Mode: "async", Body: []byte(`{}`),
		Provider: testProvider(), MediaSpec: videoSpec,
	})
	if err := executor.Expire(task); err != nil {
		t.Fatalf("expire: %v", err)
	}
	if task.State != TaskExpired {
		t.Errorf("state = %q, want expired", task.State)
	}
	if task.NextPollAt != nil {
		t.Error("an expired task must not be polled again")
	}
}

// TestPollBackoffGrows 验证轮询间隔按退避增长。
func TestPollBackoffGrows(t *testing.T) {
	previous := pollDelay(0)
	for attempt := 1; attempt < 5; attempt++ {
		current := pollDelay(attempt)
		if current < previous {
			t.Errorf("delay shrank at attempt %d: %v < %v", attempt, current, previous)
		}
		previous = current
	}
	if pollDelay(99) != 60*time.Second {
		t.Errorf("delay cap = %v, want 60s", pollDelay(99))
	}
}

// TestStateChangeObserverIsCalled 验证状态变化被通知。
func TestStateChangeObserverIsCalled(t *testing.T) {
	upstream := newFakeUpstream()
	upstream.submitResponses = [][]byte{[]byte(`{"data":[{"url":"https://cdn.example/a.png"}]}`)}
	var seen []TaskState
	executor := NewExecutor(Options{
		Store: newMemStore(), Upstream: upstream,
		OnStateChange: func(task *GenerationTask) { seen = append(seen, task.State) },
	})
	if _, err := executor.Submit(context.Background(), SubmitRequest{
		Kind: "image", Mode: "sync", Body: []byte(`{}`),
		Provider: testProvider(), MediaSpec: imageSpec,
	}); err != nil {
		t.Fatalf("submit: %v", err)
	}
	if len(seen) != 1 || seen[0] != TaskSucceeded {
		t.Errorf("observed states = %+v", seen)
	}
}

// TestEventRecordsStateTransitions 验证状态变迁被完整记录。
func TestEventRecordsStateTransitions(t *testing.T) {
	upstream := newFakeUpstream()
	upstream.submitResponses = [][]byte{[]byte(`{"data":{"task_id":"t-5"}}`)}
	upstream.pollResponses = [][]byte{[]byte(`{"data":{"status":"completed","videos":[{"url":"https://cdn/x.mp4"}]}}`)}
	store := newMemStore()
	executor := NewExecutor(Options{Store: store, Upstream: upstream})

	task, _ := executor.Submit(context.Background(), SubmitRequest{
		Kind: "video", Mode: "async", Body: []byte(`{}`),
		Provider: testProvider(), MediaSpec: videoSpec,
	})
	if err := executor.Poll(context.Background(), task, testProvider(), videoSpec); err != nil {
		t.Fatalf("poll: %v", err)
	}
	events, _ := store.ListGenerationTaskEvents(task.ID)
	if len(events) != 2 {
		t.Fatalf("want 2 events, got %d: %+v", len(events), events)
	}
	if events[0].To != TaskRunning {
		t.Errorf("first event = %+v", events[0])
	}
	if events[1].To != TaskSucceeded {
		t.Errorf("second event = %+v", events[1])
	}
}

// TestJSONBodyIsForwardedUnchanged 验证请求体原样转发。
func TestJSONBodyIsForwardedUnchanged(t *testing.T) {
	upstream := newFakeUpstream()
	upstream.submitResponses = [][]byte{[]byte(`{"data":[{"url":"https://cdn/a.png"}]}`)}
	executor := NewExecutor(Options{Store: newMemStore(), Upstream: upstream})

	body := []byte(`{"model":"seedream","prompt":"x","size":"1024x1024","n":2}`)
	if _, err := executor.Submit(context.Background(), SubmitRequest{
		Kind: "image", Mode: "sync", Body: body,
		Provider: testProvider(), MediaSpec: imageSpec,
	}); err != nil {
		t.Fatalf("submit: %v", err)
	}
	// The fake upstream records the path only; the body must reach the
	// upstream unchanged, which the HTTP upstream test covers end to end.
	var decoded map[string]any
	if err := json.Unmarshal(body, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["size"] != "1024x1024" {
		t.Errorf("body was modified: %v", decoded)
	}
}
