package mgmt

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/yambrouter/yambrouter/internal/driver"
	"github.com/yambrouter/yambrouter/internal/model"
)

func testProvider(baseURL string) *model.Provider {
	return &model.Provider{
		ID: "p1", Name: "CPA", BaseURL: baseURL, Driver: "cliproxy",
		APIKey: "sk-inference", ManagementKey: "mgmt-secret",
	}
}

// TestFetchUsesManagementKey 验证管理请求使用独立的管理密钥。
func TestFetchUsesManagementKey(t *testing.T) {
	var gotAuth, gotAccept string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("X-Management-Key")
		gotAccept = r.Header.Get("Accept")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"files":[{"auth_index":"a1","status":"ready"}]}`))
	}))
	defer srv.Close()

	spec := accountsResource
	spec.Fetch.Auth = &driver.Auth{Scheme: driver.AuthHeader, Header: "X-Management-Key"}
	fetcher := NewFetcher()
	snapshot, err := fetcher.Fetch(context.Background(), spec, testProvider(srv.URL))
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if gotAuth != "mgmt-secret" {
		t.Errorf("management key = %q, want mgmt-secret", gotAuth)
	}
	if gotAccept != "application/json" {
		t.Errorf("accept = %q", gotAccept)
	}
	if len(snapshot.Accounts) != 1 {
		t.Errorf("want 1 account, got %d", len(snapshot.Accounts))
	}
}

// TestFetchFallsBackToInferenceKey 验证未配置管理密钥时回退到推理密钥。
func TestFetchFallsBackToInferenceKey(t *testing.T) {
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"files":[]}`))
	}))
	defer srv.Close()

	spec := accountsResource
	spec.Fetch.Auth = &driver.Auth{Scheme: driver.AuthBearer}
	p := testProvider(srv.URL)
	p.ManagementKey = ""
	if _, err := NewFetcher().Fetch(context.Background(), spec, p); err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if gotAuth != "Bearer sk-inference" {
		t.Errorf("authorization = %q, want inference key", gotAuth)
	}
}

// TestFetchReportsUpstreamError 验证上游错误被上报而不是伪装成空数据。
func TestFetchReportsUpstreamError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":"invalid management key"}`))
	}))
	defer srv.Close()

	spec := accountsResource
	if _, err := NewFetcher().Fetch(context.Background(), spec, testProvider(srv.URL)); err == nil {
		t.Fatal("want error for a rejected management request")
	}
}

// TestExecuteActionRendersEntityReferences 验证动作体引用规范实体字段。
func TestExecuteActionRendersEntityReferences(t *testing.T) {
	var gotBody string
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		buf := make([]byte, 512)
		n, _ := r.Body.Read(buf)
		gotBody = string(buf[:n])
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer srv.Close()

	spec := accountsResource
	spec.Actions = []driver.ResourceAction{{
		ID: "reset-cooldown", Label: "清除冷却", Method: "POST",
		Path: "/v0/management/reset-quota",
		Body: []byte(`{"auth_index":"$id"}`),
	}}
	action := spec.Actions[0]
	status, _, err := NewFetcher().ExecuteAction(context.Background(), spec, action,
		testProvider(srv.URL), map[string]any{"id": "a1b2", "name": "alice"})
	if err != nil {
		t.Fatalf("action: %v", err)
	}
	if status != http.StatusOK {
		t.Errorf("status = %d", status)
	}
	if gotPath != "/v0/management/reset-quota" {
		t.Errorf("path = %q", gotPath)
	}
	if gotBody != `{"auth_index":"a1b2"}` {
		t.Errorf("body = %q, want the entity id substituted", gotBody)
	}
}

// TestExecuteActionRejectsUnresolvablePlaceholder 验证无法解析的占位符直接失败。
func TestExecuteActionRejectsUnresolvablePlaceholder(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("upstream must not be called when the placeholder cannot be resolved")
	}))
	defer srv.Close()

	spec := accountsResource
	action := driver.ResourceAction{ID: "x", Label: "x", Path: "/x", Body: []byte(`{"id":"$missing"}`)}
	if _, _, err := NewFetcher().ExecuteAction(context.Background(), spec, action,
		testProvider(srv.URL), map[string]any{"id": "a1"}); err == nil {
		t.Fatal("want error when a referenced field is missing")
	}
}

// TestManagerRefreshKeepsPreviousDataOnFailure 验证拉取失败时保留上次数据。
func TestManagerRefreshKeepsPreviousDataOnFailure(t *testing.T) {
	fail := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(`{"files":[{"auth_index":"a1","status":"ready"}]}`))
	}))
	defer srv.Close()

	manager := NewManager(NewFetcher(), nil)
	p := testProvider(srv.URL)
	first := manager.Refresh(context.Background(), accountsResource, p)
	if len(first.Accounts) != 1 {
		t.Fatalf("want 1 account, got %d", len(first.Accounts))
	}
	fail = true
	second := manager.Refresh(context.Background(), accountsResource, p)
	if len(second.Accounts) != 1 {
		t.Errorf("previous data must survive a failed refresh, got %d accounts", len(second.Accounts))
	}
	if second.Error == "" {
		t.Error("failed refresh must record the error")
	}
}

// TestManagerSnapshotLookup 验证快照按渠道与资源读取。
func TestManagerSnapshotLookup(t *testing.T) {
	manager := NewManager(NewFetcher(), nil)
	manager.Store(ResourceSnapshot{ProviderID: "p1", ResourceID: "accounts", Type: "accounts"})
	snapshot, ok := manager.Snapshot("p1", "accounts")
	if !ok || snapshot.Type != "accounts" {
		t.Fatalf("snapshot lookup failed: %+v ok=%v", snapshot, ok)
	}
	if _, ok := manager.Snapshot("p1", "missing"); ok {
		t.Error("unknown resource must not resolve")
	}
	if got := manager.SnapshotsForProvider("p1"); len(got) != 1 {
		t.Errorf("provider snapshots = %d, want 1", len(got))
	}
}
