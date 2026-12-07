package gen

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yambrouter/yambrouter/internal/driver"
	"github.com/yambrouter/yambrouter/internal/model"
)

// TestTaskOutlivesItsWindowBecomesExpired 验证超时的任务进入终态。
//
// 没有这条，一个上游永不响应的任务会永远被轮询，控制台的「超时」筛选
// 永远匹配不到任何东西。
func TestTaskOutlivesItsWindowBecomesExpired(t *testing.T) {
	upstream := newFakeUpstream()
	upstream.submitResponses = [][]byte{[]byte(`{"data":{"task_id":"t-old"}}`)}
	upstream.pollResponses = [][]byte{[]byte(`{"data":{"status":"processing"}}`)}
	store := newMemStore()
	executor := NewExecutor(Options{Store: store, Upstream: upstream, TaskTTL: time.Minute})

	task, err := executor.Submit(context.Background(), SubmitRequest{
		Kind: "video", Mode: "async", Model: "kling-v2", Body: []byte(`{}`),
		Provider: testProvider(), MediaSpec: videoSpec,
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	if task.State != TaskRunning {
		t.Fatalf("state = %q, want running", task.State)
	}

	// 把任务年龄改成超过窗口，调度器随后应把它标为超时。
	aged := *task
	aged.CreatedAt = time.Now().Add(-2 * time.Minute)
	if err := store.SaveGenerationTask(&aged); err != nil {
		t.Fatal(err)
	}

	scheduler := NewScheduler(executor, func() ([]model.Provider, error) {
		return []model.Provider{testProvider()}, nil
	})
	scheduler.tick(context.Background())

	stored, err := store.GetGenerationTask(task.ID)
	if err != nil || stored == nil {
		t.Fatalf("task not found: %v", err)
	}
	if stored.State != TaskExpired {
		t.Fatalf("state = %q, want expired", stored.State)
	}
	if stored.NextPollAt != nil {
		t.Error("an expired task must not be polled again")
	}
	events, _ := store.ListGenerationTaskEvents(task.ID)
	var sawExpired bool
	for _, event := range events {
		if event.To == TaskExpired {
			sawExpired = true
		}
	}
	if !sawExpired {
		t.Errorf("the expiration was not recorded: %+v", events)
	}
}

// TestFreshTaskIsNotExpired 验证新任务不会被误判超时。
func TestFreshTaskIsNotExpired(t *testing.T) {
	executor := NewExecutor(Options{Store: newMemStore(), Upstream: newFakeUpstream(), TaskTTL: time.Minute})
	task := &GenerationTask{CreatedAt: time.Now()}
	if executor.expired(task, time.Now()) {
		t.Error("a fresh task must not be expired")
	}
}

// TestMediaBudgetReclaimsOldArtifacts 验证产物目录超限时回收最旧的文件。
//
// 上游产物地址会过期，因此文件不能无限增长；回收时保留任务记录，
// 只删磁盘上的文件。
func TestMediaBudgetReclaimsOldArtifacts(t *testing.T) {
	dir := t.TempDir()
	upstream := newFakeUpstream()
	upstream.submitResponses = [][]byte{[]byte(`{"data":[{"url":"https://cdn.example/a.png"}]}`)}
	upstream.downloads["https://cdn.example/a.png"] = []byte("0123456789")

	store := newMemStore()
	executor := NewExecutor(Options{
		Store: store, Upstream: upstream, MediaDir: dir,
		MaxMediaBytes: 1, // 每个文件都超预算，因此每次写入都要回收
	})

	// 第一个任务留下文件。
	first, err := executor.Submit(context.Background(), SubmitRequest{
		Kind: "image", Mode: "sync", Model: "seedream", Body: []byte(`{}`),
		Provider: testProvider(), MediaSpec: imageSpec,
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	firstPath := first.Artifacts[0].LocalPath
	if firstPath == "" {
		t.Fatal("the artifact was not stored")
	}

	// 第二个任务触发回收，最旧的产物文件应当被删除。
	second, err := executor.Submit(context.Background(), SubmitRequest{
		Kind: "image", Mode: "sync", Model: "seedream", Body: []byte(`{}`),
		Provider: testProvider(), MediaSpec: imageSpec,
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	if _, statErr := os.Stat(firstPath); statErr == nil {
		t.Error("the oldest artifact was not reclaimed")
	}
	// 任务记录仍然保留，上游地址还在。
	stored, _ := store.GetGenerationTask(first.ID)
	if stored == nil {
		t.Fatal("the reclaimed task was deleted from the store")
	}
	if len(stored.Artifacts) == 0 {
		t.Error("the reclaimed task lost its artifact record")
	}
	// 新任务的产物仍在。
	if _, statErr := os.Stat(second.Artifacts[0].LocalPath); statErr != nil {
		t.Errorf("the newest artifact was removed: %v", statErr)
	}
}

// TestMediaDirSizeCountsNestedFiles 验证容量统计覆盖子目录。
func TestMediaDirSizeCountsNestedFiles(t *testing.T) {
	dir := t.TempDir()
	nested := filepath.Join(dir, "gen_1")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nested, "0.png"), []byte("0123456789"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := mediaDirSize(dir); got != 10 {
		t.Errorf("size = %d, want 10", got)
	}
}

// TestUpstreamConsumptionIsRecorded 验证上游回报的消耗被记录。
//
// 上游回报与网关计价是两本账，分开记录才能发现计费偏差。
func TestUpstreamConsumptionIsRecorded(t *testing.T) {
	upstream := newFakeUpstream()
	upstream.submitResponses = [][]byte{
		[]byte(`{"data":[{"url":"https://cdn.example/a.png"}],"usage":{"points":12}}`),
	}
	spec := imageSpec
	spec.Consumed = &driver.MediaConsumedSpec{Amount: "usage.points", Unit: "points"}

	store := newMemStore()
	executor := NewExecutor(Options{Store: store, Upstream: upstream})

	task, err := executor.Submit(context.Background(), SubmitRequest{
		Kind: "image", Mode: "sync", Model: "seedream", Body: []byte(`{}`),
		Provider: testProvider(), MediaSpec: spec,
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	if task.Consumed == nil {
		t.Fatal("the upstream consumption was not recorded")
	}
	if task.Consumed.Amount != 12 || task.Consumed.Unit != "points" {
		t.Errorf("consumed = %+v", task.Consumed)
	}
}

// TestConsumptionIsAbsentWithoutDeclaration 验证未声明时不猜测消耗。
func TestConsumptionIsAbsentWithoutDeclaration(t *testing.T) {
	upstream := newFakeUpstream()
	upstream.submitResponses = [][]byte{
		[]byte(`{"data":[{"url":"https://cdn.example/a.png"}],"usage":{"points":12}}`),
	}
	executor := NewExecutor(Options{Store: newMemStore(), Upstream: upstream})

	task, err := executor.Submit(context.Background(), SubmitRequest{
		Kind: "image", Mode: "sync", Model: "seedream", Body: []byte(`{}`),
		Provider: testProvider(), MediaSpec: imageSpec,
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	if task.Consumed != nil {
		t.Errorf("consumed = %+v, want none without a declaration", task.Consumed)
	}
}
