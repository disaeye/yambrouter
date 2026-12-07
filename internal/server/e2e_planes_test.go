package server

import (
	"context"
	"encoding/json"
	"io"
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

// e2eState records what the fake upstream was asked to do.
type e2eState struct {
	mu sync.Mutex

	chatCalls   int
	imageCalls  int
	videoCalls  int
	pollCalls   int
	actionCalls int
}

// writeJSON renders a JSON response.
func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

// installE2EPlugin registers a channel plugin with management resources and
// generation capabilities.
func installE2EPlugin(t *testing.T, dir string) {
	t.Helper()
	spec := driver.Spec{
		ID: "e2e_test", DisplayName: "E2E", Category: driver.CategorySelfHosted,
		DefaultProtocol: "openai.chat", DefaultBaseURL: "http://127.0.0.1:9999",
		DefaultEndpoints: []string{"openai.chat"}, Auth: driver.Auth{Scheme: driver.AuthBearer},
		ManagementKeyRequired: true,
		Resources: []driver.ResourceSpec{{
			ID: "accounts", Title: "账号池", Type: "accounts",
			Fetch: driver.ResourceFetch{Path: "/v0/management/auth-files", ItemsPath: "files"},
			Mapping: driver.ResourceMapping{
				ID: "auth_index", Name: "name",
				State: driver.StateMap{Path: "status", States: map[string][]string{
					"ready":    {"ready"},
					"cooldown": {"cooldown"},
					"error":    {"error"},
				}},
				CooldownUntil: "quota_cooldown_until",
			},
			Actions: []driver.ResourceAction{{
				ID: "reset-cooldown", Label: "清除冷却", Method: "POST",
				Path: "/v0/management/reset-quota", Body: []byte(`{"auth_index":"$id"}`),
			}},
		}},
		Media: driver.MediaSpec{
			Kinds: []string{"image", "video"},
			Image: &driver.MediaImageSpec{
				Mode: "sync", Path: "/v1/images/generations",
				Artifacts: "data[].url", Error: "error.message",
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
	if err := os.WriteFile(filepath.Join(dir, "e2e_test.json"), blob, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, errs := driver.LoadManifests(dir); len(errs) > 0 {
		t.Fatalf("plugin rejected: %v", errs)
	}
	t.Cleanup(func() { driver.Reload("") })
}

// TestEndToEndAcrossAllThreePlanes exercises the whole system through the
// real HTTP server: a chat request, a synchronous image, an asynchronous
// video, a management query and a management action.
//
// Every plane is driven through the same router and the same channel, so a
// regression in any of them shows up here.
func TestEndToEndAcrossAllThreePlanes(t *testing.T) {
	state := &e2eState{}
	var origin string

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/chat/completions":
			state.mu.Lock()
			state.chatCalls++
			state.mu.Unlock()
			writeJSON(w, http.StatusOK, map[string]any{
				"id": "chatcmpl-1", "object": "chat.completion", "created": 1700000000,
				"model": "gpt-4o",
				"choices": []any{map[string]any{
					"index": 0, "message": map[string]any{"role": "assistant", "content": "pong"},
					"finish_reason": "stop",
				}},
				"usage": map[string]any{"prompt_tokens": 5, "completion_tokens": 2, "total_tokens": 7},
			})
		case r.URL.Path == "/v1/images/generations":
			state.mu.Lock()
			state.imageCalls++
			state.mu.Unlock()
			writeJSON(w, http.StatusOK, map[string]any{
				"data": []any{map[string]any{"url": origin + "/artifact.png"}},
			})
		case r.URL.Path == "/v1/videos" && r.Method == http.MethodPost:
			state.mu.Lock()
			state.videoCalls++
			state.mu.Unlock()
			writeJSON(w, http.StatusOK, map[string]any{"data": map[string]any{"task_id": "task-1"}})
		case strings.HasPrefix(r.URL.Path, "/v1/videos/"):
			state.mu.Lock()
			state.pollCalls++
			count := state.pollCalls
			state.mu.Unlock()
			if count == 1 {
				writeJSON(w, http.StatusOK, map[string]any{
					"data": map[string]any{"status": "processing", "progress": 30},
				})
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"data": map[string]any{
					"status": "completed",
					"videos": []any{map[string]any{"url": origin + "/artifact.mp4"}},
				},
			})
		case r.URL.Path == "/v0/management/auth-files":
			writeJSON(w, http.StatusOK, map[string]any{
				"files": []any{
					map[string]any{
						"auth_index": "a1", "name": "alice@example.com", "status": "ready",
						"success": 10, "failed": 0,
					},
					map[string]any{
						"auth_index": "a2", "name": "bob@example.com", "status": "cooldown",
						"quota_cooldown_until": "2026-11-09T14:32:00Z",
						"success":              5, "failed": 2,
					},
				},
			})
		case r.URL.Path == "/v0/management/reset-quota":
			state.mu.Lock()
			state.actionCalls++
			state.mu.Unlock()
			writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
		case r.URL.Path == "/artifact.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte("png"))
		case r.URL.Path == "/artifact.mp4":
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write([]byte("mp4"))
		default:
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
		}
	}))
	defer upstream.Close()
	origin = upstream.URL

	// The server runs against a real database and the real plugin directory.
	dbPath := filepath.Join(t.TempDir(), "e2e.db")
	pluginDir := t.TempDir()
	installE2EPlugin(t, pluginDir)

	// The channel is written before the server starts. The server caches its
	// provider snapshot at startup, so a channel added afterwards would not be
	// visible to it.
	seed, err := db.NewStore(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := seed.UpsertProvider(&model.Provider{
		ID: "e2e", Name: "E2E Channel", BaseURL: upstream.URL,
		Driver: "e2e_test", Protocol: "openai", APIKey: "sk-test",
		ManagementKey: "mgmt-test", Priority: 1, Weight: 10,
		Status: "active", ModelsSupported: "*",
	}); err != nil {
		t.Fatal(err)
	}
	if err := seed.Close(); err != nil {
		t.Fatal(err)
	}

	srv, err := NewServer(Config{
		Port:         0,
		DBPath:       dbPath,
		PluginDir:    pluginDir,
		DefaultModel: "gpt-4o",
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

	t.Run("chat", func(t *testing.T) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
			strings.NewReader(`{"model":"gpt-4o","messages":[{"role":"user","content":"ping"}]}`))
		base.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
		}
		body, _ := io.ReadAll(rec.Body)
		if !strings.Contains(string(body), "pong") {
			t.Errorf("body = %s", string(body))
		}
		state.mu.Lock()
		calls := state.chatCalls
		state.mu.Unlock()
		if calls != 1 {
			t.Errorf("upstream chat calls = %d, want 1", calls)
		}
	})

	t.Run("image", func(t *testing.T) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/images/generations",
			strings.NewReader(`{"model":"seedream-4.0","prompt":"a cat"}`))
		base.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
		}
		state.mu.Lock()
		calls := state.imageCalls
		state.mu.Unlock()
		if calls != 1 {
			t.Errorf("upstream image calls = %d, want 1", calls)
		}
	})

	t.Run("video", func(t *testing.T) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/videos",
			strings.NewReader(`{"model":"kling-v2","prompt":"a cat"}`))
		base.ServeHTTP(rec, req)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
		}
		state.mu.Lock()
		calls := state.videoCalls
		state.mu.Unlock()
		if calls != 1 {
			t.Errorf("upstream video calls = %d, want 1", calls)
		}
	})

	t.Run("management query", func(t *testing.T) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/providers/e2e/resources/accounts", nil)
		base.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
		}
		var payload struct {
			Type     string `json:"type"`
			Accounts []struct {
				ID           string `json:"id"`
				Availability struct {
					State           string `json:"state"`
					NextAvailableAt string `json:"next_available_at"`
				} `json:"availability"`
			} `json:"accounts"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatal(err)
		}
		if payload.Type != "accounts" {
			t.Errorf("type = %q", payload.Type)
		}
		if len(payload.Accounts) != 2 {
			t.Fatalf("accounts = %d, want 2", len(payload.Accounts))
		}
		if payload.Accounts[0].Availability.State != "ready" {
			t.Errorf("state = %q, want ready", payload.Accounts[0].Availability.State)
		}
		if payload.Accounts[1].Availability.State != "cooldown" {
			t.Errorf("state = %q, want cooldown", payload.Accounts[1].Availability.State)
		}
		if payload.Accounts[1].Availability.NextAvailableAt == "" {
			t.Error("the cooldown deadline was not normalized")
		}
	})

	t.Run("management action", func(t *testing.T) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/providers/e2e/actions/reset-cooldown",
			strings.NewReader(`{"resource_id":"accounts","entity_id":"a2","entity":{"name":"bob@example.com"}}`))
		base.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
		}
		var payload struct {
			Status string `json:"status"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatal(err)
		}
		if payload.Status != "success" {
			t.Errorf("status = %q", payload.Status)
		}
		state.mu.Lock()
		calls := state.actionCalls
		state.mu.Unlock()
		if calls != 1 {
			t.Errorf("upstream action calls = %d, want 1", calls)
		}
		// The action is recorded for auditing.
		actions, err := store.ListManagementActions("e2e", 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(actions) != 1 {
			t.Fatalf("recorded actions = %d, want 1", len(actions))
		}
		if actions[0].EntityID != "a2" {
			t.Errorf("entity id = %q", actions[0].EntityID)
		}
	})

	t.Run("workbench", func(t *testing.T) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/workbench", nil)
		base.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
		}
		var payload struct {
			Channels []struct {
				ProviderID string `json:"provider_id"`
				Accounts   *struct {
					Ready    int `json:"ready"`
					Cooldown int `json:"cooldown"`
				} `json:"accounts"`
				MediaKinds []string `json:"media_kinds"`
			} `json:"channels"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatal(err)
		}
		if len(payload.Channels) != 1 {
			t.Fatalf("channels = %d, want 1", len(payload.Channels))
		}
		channel := payload.Channels[0]
		if channel.Accounts == nil {
			t.Fatal("the workbench does not report the account counts")
		}
		if channel.Accounts.Ready != 1 || channel.Accounts.Cooldown != 1 {
			t.Errorf("account counts = %+v", channel.Accounts)
		}
		if len(channel.MediaKinds) != 2 {
			t.Errorf("media kinds = %+v", channel.MediaKinds)
		}
	})

	t.Run("media records", func(t *testing.T) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/media", nil)
		base.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
		}
		var payload struct {
			Items []struct {
				Kind  string `json:"kind"`
				State string `json:"state"`
			} `json:"items"`
			Total int `json:"total"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatal(err)
		}
		if payload.Total != 2 {
			t.Fatalf("tasks = %d, want 2", payload.Total)
		}
		var sawImage, sawVideo bool
		for _, item := range payload.Items {
			if item.Kind == "image" && item.State == "succeeded" {
				sawImage = true
			}
			if item.Kind == "video" {
				sawVideo = true
			}
		}
		if !sawImage {
			t.Error("the image task is missing")
		}
		if !sawVideo {
			t.Error("the video task is missing")
		}
	})

	t.Run("audit links the task", func(t *testing.T) {
		logs, _, err := store.ListDecisionLogs(db.DecisionLogFilter{}, 50, 0)
		if err != nil {
			t.Fatal(err)
		}
		var linked int
		for _, log := range logs {
			if log.TaskID != "" {
				linked++
				if log.RequestKind == "" {
					t.Errorf("the audit entry %s has no request kind", log.ID)
				}
			}
		}
		if linked != 2 {
			t.Errorf("audit entries linking a task = %d, want 2", linked)
		}
	})
}
