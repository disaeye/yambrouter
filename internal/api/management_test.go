package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/yambrouter/yambrouter/internal/db"
	"github.com/yambrouter/yambrouter/internal/driver"
	"github.com/yambrouter/yambrouter/internal/mgmt"
	"github.com/yambrouter/yambrouter/internal/model"
	"github.com/yambrouter/yambrouter/internal/resilience"
	"github.com/yambrouter/yambrouter/internal/router"
	"github.com/yambrouter/yambrouter/internal/session"
)

const mgmtSpecJSON = `{
	"driver":"mgmt_test","display_name":"Mgmt","category":"proxy",
	"default_protocol":"openai.chat","default_base_url":"http://127.0.0.1:9999",
	"default_endpoints":["openai.chat"],"auth":{"scheme":"none"}
}`

// mgmtHandler builds an admin handler with a management plane attached.
func mgmtHandler(t *testing.T) (*AdminHandler, *db.Store) {
	t.Helper()
	store, err := db.NewStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	ss := session.NewStore(time.Minute)
	cb := resilience.NewCircuitBreaker(3, time.Second)
	d := router.NewDispatcher(store, ss, cb)
	h := NewAdminHandler(store, ss, cb, d)
	h.SetManagement(mgmt.NewManager(mgmt.NewFetcher(), store.ListProviders))
	return h, store
}

// installMgmtPlugin registers a plugin that declares an accounts resource.
func installMgmtPlugin(t *testing.T, h *AdminHandler) {
	t.Helper()
	dir := t.TempDir()
	h.SetPluginDir(dir)
	spec := driver.Spec{
		ID: "mgmt_test", DisplayName: "Mgmt", Category: driver.CategorySelfHosted,
		DefaultProtocol: "openai.chat", DefaultBaseURL: "http://127.0.0.1:9999",
		DefaultEndpoints: []string{"openai.chat"}, Auth: driver.Auth{Scheme: driver.AuthNone},
		Resources: []driver.ResourceSpec{{
			ID: "accounts", Title: "账号池", Type: "accounts",
			Fetch: driver.ResourceFetch{Path: "/accounts", ItemsPath: "files"},
			Mapping: driver.ResourceMapping{
				ID: "id", Name: "name",
				State: driver.StateMap{Path: "status", States: map[string][]string{"ready": {"ready"}}},
			},
			Actions: []driver.ResourceAction{{ID: "reset", Label: "清除冷却", Method: "POST", Path: "/reset", Body: []byte(`{"id":"$id"}`)}},
		}},
	}
	blob, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/plugins",
		bytes.NewReader([]byte(`{"spec":`+string(blob)+`}`)))
	h.SavePlugin(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("plugin install failed: %s", rec.Body.String())
	}
	t.Cleanup(func() { driver.Reload("") })
}

// TestListProviderResourcesReturnsNormalizedEntities 验证接口返回归一化实体。
func TestListProviderResourcesReturnsNormalizedEntities(t *testing.T) {
	h, store := mgmtHandler(t)
	defer store.Close()
	installMgmtPlugin(t, h)

	p := &model.Provider{ID: "p1", Name: "CPA", BaseURL: "http://127.0.0.1:9999", Driver: "mgmt_test", Status: "active"}
	if err := store.UpsertProvider(p); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/providers/p1/resources/accounts", nil)
	h.ListProviderResources(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Type     string `json:"type"`
		Accounts []struct {
			ID    string `json:"id"`
			State string `json:"state"`
		} `json:"accounts"`
		Actions []struct {
			ID    string `json:"id"`
			Label string `json:"label"`
		} `json:"actions"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Type != "accounts" {
		t.Errorf("type = %q", payload.Type)
	}
	if len(payload.Actions) != 1 || payload.Actions[0].ID != "reset" {
		t.Errorf("actions = %+v", payload.Actions)
	}
}

// TestListProviderResourcesRejectsUnknownResource 验证未知资源返回 404。
func TestListProviderResourcesRejectsUnknownResource(t *testing.T) {
	h, store := mgmtHandler(t)
	defer store.Close()
	installMgmtPlugin(t, h)
	p := &model.Provider{ID: "p1", Name: "CPA", BaseURL: "http://127.0.0.1:9999", Driver: "mgmt_test"}
	if err := store.UpsertProvider(p); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/providers/p1/resources/missing", nil)
	h.ListProviderResources(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404", rec.Code)
	}
}

// TestRunProviderActionRejectsUnknownAction 验证未知动作返回 404。
func TestRunProviderActionRejectsUnknownAction(t *testing.T) {
	h, store := mgmtHandler(t)
	defer store.Close()
	installMgmtPlugin(t, h)
	p := &model.Provider{ID: "p1", Name: "CPA", BaseURL: "http://127.0.0.1:9999", Driver: "mgmt_test"}
	if err := store.UpsertProvider(p); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/providers/p1/actions/missing",
		bytes.NewReader([]byte(`{"resource_id":"accounts","entity_id":"a1"}`)))
	h.RunProviderAction(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404", rec.Code)
	}
}

// TestManagementActionIsAudited 验证管理动作被记入审计。
func TestManagementActionIsAudited(t *testing.T) {
	h, store := mgmtHandler(t)
	defer store.Close()
	installMgmtPlugin(t, h)
	p := &model.Provider{ID: "p1", Name: "CPA", BaseURL: "http://127.0.0.1:9999", Driver: "mgmt_test"}
	if err := store.UpsertProvider(p); err != nil {
		t.Fatal(err)
	}
	// The upstream is unreachable, so the action fails — the audit record must
	// still exist, otherwise a failed attempt leaves no trace.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/providers/p1/actions/reset",
		bytes.NewReader([]byte(`{"resource_id":"accounts","entity_id":"a1","entity":{"name":"alice"}}`)))
	h.RunProviderAction(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	actions, err := store.ListManagementActions("p1", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(actions) != 1 {
		t.Fatalf("want 1 recorded action, got %d", len(actions))
	}
	if actions[0].ActionID != "reset" || actions[0].EntityID != "a1" {
		t.Errorf("action record = %+v", actions[0])
	}
	if actions[0].Error == "" {
		t.Error("a failed action must record the error")
	}
}

// TestWorkbenchAggregatesChannels 验证工作台聚合返回渠道与账号摘要。
func TestWorkbenchAggregatesChannels(t *testing.T) {
	h, store := mgmtHandler(t)
	defer store.Close()
	installMgmtPlugin(t, h)
	p := &model.Provider{ID: "p1", Name: "CPA", BaseURL: "http://127.0.0.1:9999", Driver: "mgmt_test", Status: "active"}
	if err := store.UpsertProvider(p); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/workbench", nil)
	h.GetWorkbench(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Channels []struct {
			ProviderID string `json:"provider_id"`
			Driver     string `json:"driver"`
			Status     string `json:"status"`
		} `json:"channels"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Channels) != 1 {
		t.Fatalf("want 1 channel, got %d", len(payload.Channels))
	}
	if payload.Channels[0].Driver != "mgmt_test" {
		t.Errorf("driver = %q", payload.Channels[0].Driver)
	}
}
