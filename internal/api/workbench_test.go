package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/yambrouter/yambrouter/internal/model"
	"github.com/yambrouter/yambrouter/internal/resilience"
)

// workbenchPayload is the aggregated workbench response.
type workbenchPayload struct {
	Channels []struct {
		ProviderID   string `json:"provider_id"`
		ProviderName string `json:"provider_name"`
		Status       string `json:"status"`
		Resources    []struct {
			ID        string `json:"id"`
			Title     string `json:"title"`
			Type      string `json:"type"`
			Error     string `json:"error"`
			FetchedAt string `json:"fetched_at"`
		} `json:"resources"`
	} `json:"channels"`
	Alerts []struct {
		Level      string `json:"level"`
		Source     string `json:"source"`
		SourceName string `json:"source_name"`
		Message    string `json:"message"`
	} `json:"alerts"`
}

// TestWorkbenchCarriesChannelResources 验证每个渠道带上自己声明的资源。
//
// 控制台要按渠道动态渲染资源面板，标签的来源必须是服务端聚合，
// 而不是控制台自己去查插件注册表。
func TestWorkbenchCarriesChannelResources(t *testing.T) {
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
	var payload workbenchPayload
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Channels) != 1 {
		t.Fatalf("want 1 channel, got %d", len(payload.Channels))
	}
	resources := payload.Channels[0].Resources
	if len(resources) == 0 {
		t.Fatal("the channel carries no resources")
	}
	if resources[0].ID != "accounts" {
		t.Errorf("resource id = %q, want accounts", resources[0].ID)
	}
	if resources[0].Title != "账号池" {
		t.Errorf("resource title = %q, want 账号池", resources[0].Title)
	}
	if resources[0].Type != "accounts" {
		t.Errorf("resource type = %q, want accounts", resources[0].Type)
	}
}

// TestWorkbenchCarriesAlerts 验证需要关注的事件进入告警数组。
//
// 告警必须在服务端算好：控制台只负责显示，否则同一个渠道在不同页面
// 会给出不同的结论。
func TestWorkbenchCarriesAlerts(t *testing.T) {
	h, store := mgmtHandler(t)
	defer store.Close()
	installMgmtPlugin(t, h)
	p := &model.Provider{ID: "p1", Name: "CPA", BaseURL: "http://127.0.0.1:9999", Driver: "mgmt_test", Status: "active"}
	if err := store.UpsertProvider(p); err != nil {
		t.Fatal(err)
	}

	// A probe that keeps failing leaves the channel unhealthy.
	tracker := resilience.NewHealthTracker()
	for range 3 {
		tracker.RecordFailure("p1", "连接被拒绝", time.Now())
	}
	h.SetHealthSource(tracker)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/workbench", nil)
	h.GetWorkbench(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var payload workbenchPayload
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Alerts) == 0 {
		t.Fatal("an unhealthy channel produced no alert")
	}
	found := false
	for _, alert := range payload.Alerts {
		if alert.Source == "p1" && alert.SourceName == "CPA" {
			found = true
			if alert.Level != "danger" && alert.Level != "warn" {
				t.Errorf("alert level = %q", alert.Level)
			}
		}
	}
	if !found {
		t.Errorf("no alert for the failing channel: %+v", payload.Alerts)
	}
}

// TestWorkbenchAlertsAreEmptyWhenHealthy 验证健康渠道不产生告警。
func TestWorkbenchAlertsAreEmptyWhenHealthy(t *testing.T) {
	h, store := mgmtHandler(t)
	defer store.Close()
	installMgmtPlugin(t, h)
	p := &model.Provider{ID: "p1", Name: "CPA", BaseURL: "http://127.0.0.1:9999", Driver: "mgmt_test", Status: "active"}
	if err := store.UpsertProvider(p); err != nil {
		t.Fatal(err)
	}
	tracker := resilience.NewHealthTracker()
	tracker.RecordSuccess("p1", 12, time.Now())
	h.SetHealthSource(tracker)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/workbench", nil)
	h.GetWorkbench(rec, req)
	var payload workbenchPayload
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Alerts) != 0 {
		t.Errorf("a healthy channel produced alerts: %+v", payload.Alerts)
	}
}

// TestWorkbenchAlertsReportDepletedBalance 验证余额耗尽进入告警。
func TestWorkbenchAlertsReportDepletedBalance(t *testing.T) {
	h, store := mgmtHandler(t)
	defer store.Close()
	installMgmtPlugin(t, h)
	p := &model.Provider{
		ID: "p1", Name: "CPA", BaseURL: "http://127.0.0.1:9999", Driver: "mgmt_test", Status: "active",
		Quota: &model.ProviderQuota{IsDepleted: true, LastCheckedAt: time.Now()},
	}
	if err := store.UpsertProvider(p); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/workbench", nil)
	h.GetWorkbench(rec, req)
	var payload workbenchPayload
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, alert := range payload.Alerts {
		if alert.Message == "余额耗尽" {
			found = true
		}
	}
	if !found {
		t.Errorf("a depleted balance produced no alert: %+v", payload.Alerts)
	}
}
