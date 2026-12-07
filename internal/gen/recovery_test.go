package gen

import (
	"context"
	"testing"
	"time"

	"github.com/yambrouter/yambrouter/internal/driver"
	"github.com/yambrouter/yambrouter/internal/model"
)

// TestUnfinishedTaskResumesAfterRestart 验证重启后未完成任务继续被跟踪。
//
// 这是异步任务面的核心保证：进程重启不能丢任务，也不能让任务永远停在
// running 状态。
func TestUnfinishedTaskResumesAfterRestart(t *testing.T) {
	upstream := newFakeUpstream()
	upstream.submitResponses = [][]byte{[]byte(`{"data":{"task_id":"t-restart"}}`)}
	upstream.pollResponses = [][]byte{
		[]byte(`{"data":{"status":"processing","progress":30}}`),
		[]byte(`{"data":{"status":"completed","videos":[{"url":"https://cdn/x.mp4"}]}}`),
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
	if task.State != TaskRunning {
		t.Fatalf("state = %q, want running", task.State)
	}
	// The task is unfinished: the process now goes away.
	if task.State.Terminal() {
		t.Fatal("the task must still be unfinished")
	}

	// A fresh executor stands in for the restarted process. It reads the task
	// back from the store and keeps tracking it.
	restarted := NewExecutor(Options{Store: store, Upstream: upstream})
	restored, err := restarted.opts.Store.GetGenerationTask(task.ID)
	if err != nil || restored == nil {
		t.Fatalf("task did not survive the restart: %v", err)
	}
	if restored.State != TaskRunning {
		t.Errorf("restored state = %q, want running", restored.State)
	}
	if restored.Upstream.TaskID != "t-restart" {
		t.Errorf("upstream binding lost: %+v", restored.Upstream)
	}
	// The poll continues from where it left off.
	if err := restarted.Poll(context.Background(), restored, testProvider(), videoSpec); err != nil {
		t.Fatalf("poll after restart: %v", err)
	}
	if restored.State != TaskRunning {
		t.Errorf("state = %q, want running after the first poll", restored.State)
	}
	if err := restarted.Poll(context.Background(), restored, testProvider(), videoSpec); err != nil {
		t.Fatalf("poll after restart: %v", err)
	}
	if restored.State != TaskSucceeded {
		t.Errorf("state = %q, want succeeded", restored.State)
	}
}

// TestSchedulerPollsDueTasks 验证调度器只轮询到期的任务。
func TestSchedulerPollsDueTasks(t *testing.T) {
	upstream := newFakeUpstream()
	upstream.submitResponses = [][]byte{[]byte(`{"data":{"task_id":"t-sched"}}`)}
	upstream.pollResponses = [][]byte{[]byte(`{"data":{"status":"completed","videos":[{"url":"https://cdn/x.mp4"}]}}`)}
	store := newMemStore()
	executor := NewExecutor(Options{Store: store, Upstream: upstream})

	task, err := executor.Submit(context.Background(), SubmitRequest{
		Kind: "video", Mode: "async", Model: "kling-v2", Body: []byte(`{}`),
		Provider: testProvider(), MediaSpec: videoSpec,
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	// The task is not due yet.
	future := time.Now().Add(time.Hour)
	task.NextPollAt = &future
	if err := store.SaveGenerationTask(task); err != nil {
		t.Fatal(err)
	}
	scheduler := NewScheduler(executor, func() ([]model.Provider, error) {
		return []model.Provider{testProvider()}, nil
	})
	scheduler.tick(context.Background())
	if upstream.pollCalls != 0 {
		t.Errorf("a task that is not due was polled %d times", upstream.pollCalls)
	}
	// Now it is due.
	past := time.Now().Add(-time.Minute)
	task.NextPollAt = &past
	if err := store.SaveGenerationTask(task); err != nil {
		t.Fatal(err)
	}
	scheduler.tick(context.Background())
	if upstream.pollCalls != 1 {
		t.Errorf("a due task was polled %d times, want 1", upstream.pollCalls)
	}
	// The scheduler works on its own copy, so the state is read back from the
	// store: that is what the console will see.
	stored, err := store.GetGenerationTask(task.ID)
	if err != nil || stored == nil {
		t.Fatalf("task not stored: %v", err)
	}
	if stored.State != TaskSucceeded {
		t.Errorf("state = %q, want succeeded", stored.State)
	}
}

// TestSchedulerSkipsTaskWithoutChannel 验证渠道消失时任务不被误判为成功。
func TestSchedulerSkipsTaskWithoutChannel(t *testing.T) {
	upstream := newFakeUpstream()
	upstream.submitResponses = [][]byte{[]byte(`{"data":{"task_id":"t-gone"}}`)}
	store := newMemStore()
	executor := NewExecutor(Options{Store: store, Upstream: upstream})

	task, _ := executor.Submit(context.Background(), SubmitRequest{
		Kind: "video", Mode: "async", Model: "kling-v2", Body: []byte(`{}`),
		Provider: testProvider(), MediaSpec: videoSpec,
	})
	past := time.Now().Add(-time.Minute)
	task.NextPollAt = &past
	if err := store.SaveGenerationTask(task); err != nil {
		t.Fatal(err)
	}
	scheduler := NewScheduler(executor, func() ([]model.Provider, error) {
		return nil, nil
	})
	scheduler.tick(context.Background())
	stored, _ := store.GetGenerationTask(task.ID)
	if stored == nil || stored.State != TaskRunning {
		t.Errorf("state = %v, want running: a missing channel must not end the task", stored)
	}
	if upstream.pollCalls != 0 {
		t.Errorf("polled %d times without a channel", upstream.pollCalls)
	}
}

// TestMediaSpecValidation 验证生成能力声明的校验。
func TestMediaSpecValidation(t *testing.T) {
	cases := map[string]driver.MediaSpec{
		"unknown kind":    {Kinds: []string{"audio"}},
		"image no path":   {Kinds: []string{"image"}, Image: &driver.MediaImageSpec{Mode: "sync"}},
		"image bad mode":  {Kinds: []string{"image"}, Image: &driver.MediaImageSpec{Mode: "later", Path: "/x"}},
		"video no path":   {Kinds: []string{"video"}, Video: &driver.MediaVideoSpec{Mode: "sync"}},
		"async no poll":   {Kinds: []string{"video"}, Video: &driver.MediaVideoSpec{Mode: "async", Path: "/v", TaskID: "data.id"}},
		"async no taskid": {Kinds: []string{"video"}, Video: &driver.MediaVideoSpec{Mode: "async", Path: "/v", Poll: &driver.MediaPollSpec{Path: "/p", Status: "s"}}},
	}
	for name, spec := range cases {
		t.Run(name, func(t *testing.T) {
			if err := spec.Validate("test"); err == nil {
				t.Fatal("want the declaration to be rejected")
			}
		})
	}
	valid := driver.MediaSpec{
		Kinds: []string{"image", "video"},
		Image: &driver.MediaImageSpec{Mode: "sync", Path: "/v1/images/generations"},
		Video: &driver.MediaVideoSpec{Mode: "async", Path: "/v1/videos", TaskID: "data.task_id",
			Poll: &driver.MediaPollSpec{Path: "/v1/videos/{task_id}", Status: "data.status"}},
	}
	if err := valid.Validate("test"); err != nil {
		t.Fatalf("valid declaration rejected: %v", err)
	}
	if !valid.SupportsKind(driver.MediaImage) || !valid.SupportsKind(driver.MediaVideo) {
		t.Error("declared kinds not reported")
	}
	if valid.SupportsKind("audio") {
		t.Error("undeclared kind reported as supported")
	}
}
