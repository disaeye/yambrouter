package proxy

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yambrouter/yambrouter/internal/driver"
	"github.com/yambrouter/yambrouter/internal/gen"
	"github.com/yambrouter/yambrouter/internal/model"
)

// TestClientCanQueryItsOwnVideoTask 验证客户端能查询自己提交的任务。
//
// 客户端提交异步任务后拿到网关任务号，若无法查询，异步流程就是断的。
func TestClientCanQueryItsOwnVideoTask(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost && r.URL.Path == "/v1/videos" {
			_, _ = w.Write([]byte(`{"data":{"task_id":"up-9"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":{"status":"processing","progress":40}}`))
	}))
	defer upstream.Close()
	installGenerationPlugin(t)

	h, store := newGenerationHandler(t, upstream)
	defer store.Close()

	// 客户端提交任务。
	submitRec := httptest.NewRecorder()
	submitReq := httptest.NewRequest(http.MethodPost, "/v1/videos",
		strings.NewReader(`{"model":"kling-v2","prompt":"a cat"}`))
	h.HandleVideoGeneration(submitRec, submitReq)
	if submitRec.Code != http.StatusAccepted {
		t.Fatalf("status = %d: %s", submitRec.Code, submitRec.Body.String())
	}
	var submitted struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(submitRec.Body.Bytes(), &submitted); err != nil {
		t.Fatal(err)
	}
	if submitted.ID == "" {
		t.Fatal("no task id returned")
	}

	// 客户端用该任务号查询状态。
	statusRec := httptest.NewRecorder()
	statusReq := httptest.NewRequest(http.MethodGet, "/v1/videos/"+submitted.ID, nil)
	h.HandleVideoTaskStatus(statusRec, statusReq)
	if statusRec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", statusRec.Code, statusRec.Body.String())
	}
	var status struct {
		ID       string  `json:"id"`
		Status   string  `json:"status"`
		Progress float64 `json:"progress"`
	}
	if err := json.Unmarshal(statusRec.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if status.ID != submitted.ID {
		t.Errorf("id = %q, want %q", status.ID, submitted.ID)
	}
	if status.Status != string(gen.TaskRunning) {
		t.Errorf("status = %q, want running", status.Status)
	}
}

// TestClientCanCancelItsOwnVideoTask 验证客户端能取消自己提交的任务。
func TestClientCanCancelItsOwnVideoTask(t *testing.T) {
	var cancelCalled bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost && r.URL.Path == "/v1/videos" {
			_, _ = w.Write([]byte(`{"data":{"task_id":"up-10"}}`))
			return
		}
		if strings.HasSuffix(r.URL.Path, "/cancel") {
			cancelCalled = true
			_, _ = w.Write([]byte(`{"status":"ok"}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":{"status":"processing"}}`))
	}))
	defer upstream.Close()
	installGenerationPlugin(t)

	h, store := newGenerationHandler(t, upstream)
	defer store.Close()

	submitRec := httptest.NewRecorder()
	submitReq := httptest.NewRequest(http.MethodPost, "/v1/videos",
		strings.NewReader(`{"model":"kling-v2","prompt":"a cat"}`))
	h.HandleVideoGeneration(submitRec, submitReq)
	var submitted struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(submitRec.Body.Bytes(), &submitted); err != nil {
		t.Fatal(err)
	}

	cancelRec := httptest.NewRecorder()
	cancelReq := httptest.NewRequest(http.MethodPost, "/v1/videos/"+submitted.ID+"/cancel", nil)
	h.HandleVideoTaskCancel(cancelRec, cancelReq)
	if cancelRec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", cancelRec.Code, cancelRec.Body.String())
	}
	if !cancelCalled {
		t.Error("the upstream cancel was not called")
	}
	stored, _ := store.GetGenerationTask(submitted.ID)
	if stored == nil || stored.State != gen.TaskCancelled {
		t.Errorf("state = %v, want cancelled", stored)
	}
}

// TestVideoTaskQueryForUnknownTask 验证未知任务号返回 404。
func TestVideoTaskQueryForUnknownTask(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer upstream.Close()
	installGenerationPlugin(t)

	h, store := newGenerationHandler(t, upstream)
	defer store.Close()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/v1/videos/gen_missing", nil)
	h.HandleVideoTaskStatus(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404", rec.Code)
	}
}

// TestClientVideoQueryUsesTheGenerationShape 验证客户端查询返回生成任务的形状。
func TestClientVideoQueryUsesTheGenerationShape(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost && r.URL.Path == "/v1/videos" {
			_, _ = w.Write([]byte(`{"data":{"task_id":"up-11"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":{"status":"completed","videos":[{"url":"https://cdn/x.mp4"}]}}`))
	}))
	defer upstream.Close()
	installGenerationPlugin(t)

	h, store := newGenerationHandler(t, upstream)
	defer store.Close()

	submitRec := httptest.NewRecorder()
	submitReq := httptest.NewRequest(http.MethodPost, "/v1/videos",
		strings.NewReader(`{"model":"kling-v2","prompt":"a cat"}`))
	h.HandleVideoGeneration(submitRec, submitReq)
	var submitted struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(submitRec.Body.Bytes(), &submitted); err != nil {
		t.Fatal(err)
	}

	// 直接把任务置为成功，验证查询返回产物。
	task, _ := store.GetGenerationTask(submitted.ID)
	task.State = gen.TaskSucceeded
	task.Progress = 100
	task.Artifacts = []gen.Artifact{{Type: "video", URL: "https://cdn/x.mp4"}}
	if err := store.SaveGenerationTask(task); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/v1/videos/"+submitted.ID, nil)
	h.HandleVideoTaskStatus(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var payload struct {
		Object string `json:"object"`
		Status string `json:"status"`
		Data   []struct {
			URL string `json:"url"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Object != "video.generation" {
		t.Errorf("object = %q", payload.Object)
	}
	if payload.Status != "succeeded" {
		t.Errorf("status = %q", payload.Status)
	}
	if len(payload.Data) != 1 || payload.Data[0].URL != "https://cdn/x.mp4" {
		t.Errorf("data = %+v", payload.Data)
	}
}

// 确认插件安装辅助函数可用。
var _ = driver.MediaVideo
var _ = model.Provider{}
