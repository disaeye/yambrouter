package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/yambrouter/yambrouter/internal/db"
	"github.com/yambrouter/yambrouter/internal/driver"
	"github.com/yambrouter/yambrouter/internal/model"
)

// TestFullRegressionAcrossPlanes is the acceptance test for the platform
// change: the three planes must work together on one channel.
//
// The data plane, the task plane and the management plane each have their own
// unit tests. This one proves they share one channel, one router and one
// plugin, which is what the workbench claims to show.
func TestFullRegressionAcrossPlanes(t *testing.T) {
	var mu sync.Mutex
	chatCalls, imageCalls, videoCalls, pollCalls, actionCalls, noticeCalls := 0, 0, 0, 0, 0, 0
	var origin string

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reply := func(payload any) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(payload)
		}
		switch {
		case r.URL.Path == "/v1/chat/completions":
			mu.Lock()
			chatCalls++
			mu.Unlock()
			reply(map[string]any{
				"id": "c1", "object": "chat.completion", "created": 1700000000, "model": "gpt-4o",
				"choices": []any{map[string]any{
					"index": 0, "message": map[string]any{"role": "assistant", "content": "ok"},
					"finish_reason": "stop",
				}},
				"usage": map[string]any{"prompt_tokens": 3, "completion_tokens": 1, "total_tokens": 4},
			})
		case r.URL.Path == "/v1/images/generations":
			mu.Lock()
			imageCalls++
			mu.Unlock()
			reply(map[string]any{"data": []any{map[string]any{"url": origin + "/a.png"}}})
		case r.URL.Path == "/v1/videos" && r.Method == http.MethodPost:
			mu.Lock()
			videoCalls++
			mu.Unlock()
			reply(map[string]any{"data": map[string]any{"task_id": "t1"}})
		case strings.HasPrefix(r.URL.Path, "/v1/videos/"):
			mu.Lock()
			pollCalls++
			count := pollCalls
			mu.Unlock()
			if count == 1 {
				reply(map[string]any{"data": map[string]any{"status": "processing", "progress": 20}})
				return
			}
			reply(map[string]any{"data": map[string]any{
				"status": "completed",
				"videos": []any{map[string]any{"url": origin + "/a.mp4"}},
			}})
		case r.URL.Path == "/v0/management/auth-files":
			reply(map[string]any{"files": []any{
				map[string]any{"auth_index": "a1", "name": "one", "status": "ready", "success": 3, "failed": 0},
				map[string]any{"auth_index": "a2", "name": "two", "status": "cooldown", "success": 1, "failed": 1},
				map[string]any{"auth_index": "a3", "name": "three", "status": "error", "success": 0, "failed": 9},
			}})
		case r.URL.Path == "/v0/management/notices":
			noticeCalls++
			reply(map[string]any{"items": []any{
				map[string]any{"id": "n1", "title": "维护", "severity": "warning"},
			}})
		case r.URL.Path == "/v0/management/reset-quota":
			mu.Lock()
			actionCalls++
			mu.Unlock()
			reply(map[string]any{"status": "ok"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()
	origin = upstream.URL

	dbPath := filepath.Join(t.TempDir(), "regression.db")
	pluginDir := t.TempDir()

	spec := driver.Spec{
		ID: "regression_test", DisplayName: "Regression", Category: driver.CategorySelfHosted,
		DefaultProtocol: "openai.chat", DefaultBaseURL: upstream.URL,
		DefaultEndpoints: []string{"openai.chat"}, Auth: driver.Auth{Scheme: driver.AuthBearer},
		ManagementKeyRequired: true,
		Resources: []driver.ResourceSpec{
			{
				ID: "accounts", Title: "账号池", Type: "accounts",
				Fetch: driver.ResourceFetch{Path: "/v0/management/auth-files", ItemsPath: "files"},
				Mapping: driver.ResourceMapping{
					ID: "auth_index", Name: "name",
					State: driver.StateMap{Path: "status", States: map[string][]string{
						"ready": {"ready"}, "cooldown": {"cooldown"}, "error": {"error"},
					}},
				},
				Actions: []driver.ResourceAction{{
					ID: "reset", Label: "清除冷却", Method: "POST",
					Path: "/v0/management/reset-quota", Body: []byte(`{"auth_index":"$id"}`),
				}},
			},
			{
				ID: "notices", Title: "维护公告", Type: "notices",
				Fetch: driver.ResourceFetch{Path: "/v0/management/notices", ItemsPath: "items"},
				Mapping: driver.ResourceMapping{
					ID: "id", Title: "title",
					Level: "severity",
				},
			},
		},
		Media: driver.MediaSpec{
			Kinds: []string{"image", "video"},
			Image: &driver.MediaImageSpec{
				Mode: "sync", Path: "/v1/images/generations", Artifacts: "data[].url",
			},
			Video: &driver.MediaVideoSpec{
				Mode: "async", Path: "/v1/videos", TaskID: "data.task_id",
				Poll: &driver.MediaPollSpec{
					Path: "/v1/videos/{task_id}", Status: "data.status",
					StatusMap: map[string][]string{"succeeded": {"completed"}},
					Artifacts: "data.videos[*].url",
				},
			},
		},
	}
	blob, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "regression_test.json"), blob, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, errs := driver.LoadManifests(pluginDir); len(errs) > 0 {
		t.Fatalf("plugin rejected: %v", errs)
	}
	t.Cleanup(func() { driver.Reload("") })

	seed, err := db.NewStore(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := seed.UpsertProvider(&model.Provider{
		ID: "ch", Name: "Regression Channel", BaseURL: upstream.URL,
		Driver: "regression_test", Protocol: "openai", APIKey: "sk",
		ManagementKey: "mgmt", Priority: 1, Weight: 10, Status: "active",
		ModelsSupported: "*",
	}); err != nil {
		t.Fatal(err)
	}
	if err := seed.Close(); err != nil {
		t.Fatal(err)
	}

	srv, err := NewServer(Config{
		Port: 0, DBPath: dbPath, PluginDir: pluginDir, DefaultModel: "gpt-4o",
	}, nil)
	if err != nil {
		t.Fatalf("server: %v", err)
	}
	defer srv.Shutdown(context.Background())

	store, err := db.NewStore(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	base := srv.Handler()

	// The data plane answers a chat request.
	chatRec := httptest.NewRecorder()
	chatReq := httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
		strings.NewReader(`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`))
	base.ServeHTTP(chatRec, chatReq)
	if chatRec.Code != http.StatusOK {
		t.Fatalf("chat status = %d: %s", chatRec.Code, chatRec.Body.String())
	}

	// The task plane accepts an image and a video.
	imageRec := httptest.NewRecorder()
	imageReq := httptest.NewRequest(http.MethodPost, "/v1/images/generations",
		strings.NewReader(`{"model":"seedream-4.0","prompt":"cat"}`))
	base.ServeHTTP(imageRec, imageReq)
	if imageRec.Code != http.StatusOK {
		t.Fatalf("image status = %d: %s", imageRec.Code, imageRec.Body.String())
	}

	videoRec := httptest.NewRecorder()
	videoReq := httptest.NewRequest(http.MethodPost, "/v1/videos",
		strings.NewReader(`{"model":"kling-v2","prompt":"cat"}`))
	base.ServeHTTP(videoRec, videoReq)
	if videoRec.Code != http.StatusAccepted {
		t.Fatalf("video status = %d: %s", videoRec.Code, videoRec.Body.String())
	}

	// The management plane reads both declared resources.
	accountsRec := httptest.NewRecorder()
	accountsReq := httptest.NewRequest(http.MethodGet, "/api/v1/providers/ch/resources/accounts", nil)
	base.ServeHTTP(accountsRec, accountsReq)
	if accountsRec.Code != http.StatusOK {
		t.Fatalf("accounts status = %d: %s", accountsRec.Code, accountsRec.Body.String())
	}
	var accounts struct {
		Accounts []struct {
			ID           string `json:"id"`
			Availability struct {
				State string `json:"state"`
			} `json:"availability"`
		} `json:"accounts"`
	}
	if err := json.Unmarshal(accountsRec.Body.Bytes(), &accounts); err != nil {
		t.Fatal(err)
	}
	if len(accounts.Accounts) != 3 {
		t.Fatalf("accounts = %d, want 3", len(accounts.Accounts))
	}
	states := map[string]int{}
	for _, account := range accounts.Accounts {
		states[account.Availability.State]++
	}
	if states["ready"] != 1 || states["cooldown"] != 1 || states["error"] != 1 {
		t.Errorf("states = %v", states)
	}

	noticesRec := httptest.NewRecorder()
	noticesReq := httptest.NewRequest(http.MethodGet, "/api/v1/providers/ch/resources/notices", nil)
	base.ServeHTTP(noticesRec, noticesReq)
	if noticesRec.Code != http.StatusOK {
		t.Fatalf("notices status = %d: %s", noticesRec.Code, noticesRec.Body.String())
	}
	var notices struct {
		Notices []struct {
			ID    string `json:"id"`
			Level string `json:"level"`
		} `json:"notices"`
	}
	if err := json.Unmarshal(noticesRec.Body.Bytes(), &notices); err != nil {
		t.Fatal(err)
	}
	if len(notices.Notices) != 1 || notices.Notices[0].Level != "warning" {
		t.Errorf("notices = %+v", notices.Notices)
	}

	// The management plane runs an action and audits it.
	actionRec := httptest.NewRecorder()
	actionReq := httptest.NewRequest(http.MethodPost, "/api/v1/providers/ch/actions/reset",
		strings.NewReader(`{"resource_id":"accounts","entity_id":"a2"}`))
	base.ServeHTTP(actionRec, actionReq)
	if actionRec.Code != http.StatusOK {
		t.Fatalf("action status = %d: %s", actionRec.Code, actionRec.Body.String())
	}
	mu.Lock()
	ran := actionCalls
	mu.Unlock()
	if ran != 1 {
		t.Errorf("upstream action calls = %d, want 1", ran)
	}
	audit, err := store.ListManagementActions("ch", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(audit) != 1 || audit[0].EntityID != "a2" {
		t.Errorf("audit = %+v", audit)
	}

	// The workbench aggregates all of it.
	wbRec := httptest.NewRecorder()
	wbReq := httptest.NewRequest(http.MethodGet, "/api/v1/workbench", nil)
	base.ServeHTTP(wbRec, wbReq)
	if wbRec.Code != http.StatusOK {
		t.Fatalf("workbench status = %d: %s", wbRec.Code, wbRec.Body.String())
	}
	var workbench struct {
		Channels []struct {
			Accounts *struct {
				Ready    int `json:"ready"`
				Cooldown int `json:"cooldown"`
				Error    int `json:"error"`
			} `json:"accounts"`
			MediaKinds []string `json:"media_kinds"`
		} `json:"channels"`
		TodayRequests int64   `json:"today_requests"`
		TodayCost     float64 `json:"today_cost"`
	}
	if err := json.Unmarshal(wbRec.Body.Bytes(), &workbench); err != nil {
		t.Fatal(err)
	}
	if len(workbench.Channels) != 1 {
		t.Fatalf("channels = %d", len(workbench.Channels))
	}
	counts := workbench.Channels[0].Accounts
	if counts == nil || counts.Ready != 1 || counts.Cooldown != 1 || counts.Error != 1 {
		t.Errorf("account counts = %+v", counts)
	}
	if len(workbench.Channels[0].MediaKinds) != 2 {
		t.Errorf("media kinds = %+v", workbench.Channels[0].MediaKinds)
	}
	if workbench.TodayRequests == 0 {
		t.Error("the workbench reports no traffic although requests were served")
	}

	// The task plane lists both generations and links them to the audit log.
	mediaRec := httptest.NewRecorder()
	mediaReq := httptest.NewRequest(http.MethodGet, "/api/v1/media", nil)
	base.ServeHTTP(mediaRec, mediaReq)
	if mediaRec.Code != http.StatusOK {
		t.Fatalf("media status = %d: %s", mediaRec.Code, mediaRec.Body.String())
	}
	var media struct {
		Items []struct {
			Kind  string `json:"kind"`
			State string `json:"state"`
		} `json:"items"`
		Total int `json:"total"`
	}
	if err := json.Unmarshal(mediaRec.Body.Bytes(), &media); err != nil {
		t.Fatal(err)
	}
	if media.Total != 2 {
		t.Fatalf("tasks = %d, want 2", media.Total)
	}

	logs, _, err := store.ListDecisionLogs(db.DecisionLogFilter{}, 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	linked := 0
	for _, log := range logs {
		if log.TaskID != "" {
			linked++
		}
	}
	if linked != 2 {
		t.Errorf("audit entries linking a task = %d, want 2", linked)
	}

	mu.Lock()
	defer mu.Unlock()
	if chatCalls != 1 || imageCalls != 1 || videoCalls != 1 || noticeCalls != 1 {
		t.Errorf("upstream calls: chat=%d image=%d video=%d notices=%d",
			chatCalls, imageCalls, videoCalls, noticeCalls)
	}
}
