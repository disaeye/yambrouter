package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/yambrouter/yambrouter/internal/driver"
	"github.com/yambrouter/yambrouter/internal/model"
)

// installQuotaPlugin registers a plugin that declares a balance resource.
//
// 余额与账号池是两类实体：账号池回答「哪个凭据能用」，余额回答「还剩多少」。
func installQuotaPlugin(t *testing.T, h *AdminHandler) {
	t.Helper()
	dir := t.TempDir()
	h.SetPluginDir(dir)
	spec := driver.Spec{
		ID: "quota_test", DisplayName: "Quota", Category: driver.CategorySelfHosted,
		DefaultProtocol: "openai.chat", DefaultBaseURL: "http://127.0.0.1:9999",
		DefaultEndpoints: []string{"openai.chat"}, Auth: driver.Auth{Scheme: driver.AuthNone},
		Resources: []driver.ResourceSpec{{
			ID: "balance", Title: "余额", Type: "quota",
			Fetch: driver.ResourceFetch{Path: "/balance"},
			Mapping: driver.ResourceMapping{
				QuotaKind: "currency", QuotaCurrency: "USD",
				QuotaTotal: "data.limit", QuotaUsed: "data.spent", QuotaRemaining: "data.left",
				QuotaResetAt:    "data.reset_at",
				ResetPolicyKind: "fixed_window", ResetPolicyPeriodSeconds: 3600,
			},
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

// TestQuotaResourceReachesTheClient 验证归一化后的余额到达客户端。
//
// 归一化只发生在服务端内存里而没下发，界面上的余额面板就是一个空盒子。
func TestQuotaResourceReachesTheClient(t *testing.T) {
	h, store := mgmtHandler(t)
	defer store.Close()
	installQuotaPlugin(t, h)
	p := &model.Provider{ID: "p1", Name: "CPA", BaseURL: "http://127.0.0.1:9999", Driver: "quota_test", Status: "active"}
	if err := store.UpsertProvider(p); err != nil {
		t.Fatal(err)
	}

	// 上游返回一个余额响应。
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":{"limit":100,"spent":30,"left":70,"reset_at":"2026-11-10T00:00:00Z"}}`))
	}))
	defer upstream.Close()
	p.BaseURL = upstream.URL
	if err := store.UpsertProvider(p); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/providers/p1/resources/balance", nil)
	h.ListProviderResources(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Type  string `json:"type"`
		Quota *struct {
			Kind      string     `json:"kind"`
			Total     float64    `json:"total"`
			Remaining float64    `json:"remaining"`
			Used      float64    `json:"used"`
			Currency  string     `json:"currency"`
			ResetAt   *time.Time `json:"reset_at"`
			Policy    *struct {
				Kind          string `json:"kind"`
				PeriodSeconds int64  `json:"period_seconds"`
			} `json:"policy"`
		} `json:"quota"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Quota == nil {
		t.Fatalf("the balance did not reach the client: %s", rec.Body.String())
	}
	if payload.Quota.Kind != "currency" || payload.Quota.Currency != "USD" {
		t.Errorf("quota = %+v", payload.Quota)
	}
	if payload.Quota.Total != 100 || payload.Quota.Remaining != 70 || payload.Quota.Used != 30 {
		t.Errorf("amounts = %+v", payload.Quota)
	}
	if payload.Quota.ResetAt == nil {
		t.Error("the reset time did not reach the client")
	}
	if payload.Quota.Policy == nil || payload.Quota.Policy.Kind != "fixed_window" {
		t.Errorf("policy = %+v", payload.Quota.Policy)
	}
}

// TestQuotaResourceWithoutBalanceReportsTheError 验证取不到金额时报错。
//
// 记成零余额会让一个可用渠道看起来已耗尽，因此必须让操作者看到错误。
func TestQuotaResourceWithoutBalanceReportsTheError(t *testing.T) {
	h, store := mgmtHandler(t)
	defer store.Close()
	installQuotaPlugin(t, h)
	p := &model.Provider{ID: "p1", Name: "CPA", BaseURL: "http://127.0.0.1:9999", Driver: "quota_test", Status: "active"}
	if err := store.UpsertProvider(p); err != nil {
		t.Fatal(err)
	}

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":{}}`))
	}))
	defer upstream.Close()
	p.BaseURL = upstream.URL
	if err := store.UpsertProvider(p); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/providers/p1/resources/balance", nil)
	h.ListProviderResources(rec, req)
	var payload struct {
		Quota *struct {
			Remaining float64 `json:"remaining"`
		} `json:"quota"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Quota != nil {
		t.Errorf("a missing balance must not be reported as a quota: %+v", payload.Quota)
	}
	if payload.Error == "" {
		t.Error("the failure did not reach the client")
	}
}
