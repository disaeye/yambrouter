package mgmt

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/yambrouter/yambrouter/internal/driver"
	"github.com/yambrouter/yambrouter/internal/model"
)

// quotaResource declares a balance resource.
var quotaResource = driver.ResourceSpec{
	ID: "balance", Title: "余额", Type: "quota",
	Fetch: driver.ResourceFetch{Path: "/balance"},
	Mapping: driver.ResourceMapping{
		QuotaKind: "currency", QuotaCurrency: "USD",
		QuotaTotal: "data.limit", QuotaUsed: "data.spent", QuotaRemaining: "data.left",
		QuotaResetAt:    "data.reset_at",
		ResetPolicyKind: "fixed_window", ResetPolicyPeriodSeconds: 3600,
	},
}

// TestQuotaResourceIsNormalized 验证余额被归一为规范 Quota 实体。
//
// 余额与账号池是两类实体：余额回答「还剩多少」，账号池回答「哪个凭据能用」。
func TestQuotaResourceIsNormalized(t *testing.T) {
	body := `{"data":{"limit":100,"spent":30,"left":70,"reset_at":"2026-11-10T00:00:00Z"}}`
	snapshot, err := DecodeResponse([]byte(body), quotaResource, "p1", time.Now())
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if snapshot.Quota == nil {
		t.Fatal("the quota was not normalized")
	}
	quota := snapshot.Quota
	if quota.Kind != "currency" || quota.Currency != "USD" {
		t.Errorf("quota = %+v", quota)
	}
	if quota.Total != 100 || quota.Used != 30 || quota.Remaining != 70 {
		t.Errorf("amounts = %+v", quota)
	}
	if quota.ResetAt == nil {
		t.Error("the reset time is missing")
	}
	if quota.Policy == nil || quota.Policy.Kind != "fixed_window" || quota.Policy.PeriodSeconds != 3600 {
		t.Errorf("policy = %+v", quota.Policy)
	}
}

// TestQuotaResourceRejectsAnEmptyBalance 验证取不到金额时报错。
//
// 记成零余额会让一个渠道看起来已耗尽，因此宁可报错。
func TestQuotaResourceRejectsAnEmptyBalance(t *testing.T) {
	spec := quotaResource
	spec.Mapping.QuotaTotal = "data.missing"
	spec.Mapping.QuotaUsed = "data.missing"
	spec.Mapping.QuotaRemaining = "data.missing"
	if _, err := DecodeResponse([]byte(`{"data":{}}`), spec, "p1", time.Now()); err == nil {
		t.Fatal("want an error when no amount resolves")
	}
}

// TestQuotaUnlimited 验证无限额度被归一。
func TestQuotaUnlimited(t *testing.T) {
	spec := quotaResource
	spec.Mapping.QuotaUnlimited = "data.unlimited"
	body := `{"data":{"unlimited":true}}`
	snapshot, err := DecodeResponse([]byte(body), spec, "p1", time.Now())
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if snapshot.Quota == nil || snapshot.Quota.Kind != "unlimited" {
		t.Errorf("quota = %+v", snapshot.Quota)
	}
}

// TestAccountAvailabilityCarriesItsOwnReset 验证账号的额度重置与可用时间分开记录。
//
// 一个账号可能已经可用而额度仍未恢复，因此两者是独立的事实。
func TestAccountAvailabilityCarriesItsOwnReset(t *testing.T) {
	spec := driver.ResourceSpec{
		ID: "accounts", Title: "账号池", Type: "accounts",
		Fetch: driver.ResourceFetch{Path: "/accounts", ItemsPath: "files"},
		Mapping: driver.ResourceMapping{
			ID: "auth_index", Name: "name",
			State:           driver.StateMap{Path: "status", States: map[string][]string{"ready": {"ready"}}},
			NextAvailableAt: "available_at",
			QuotaResetAt:    "quota_reset_at",
			ResetPolicyKind: "rolling_window", ResetPolicyPeriodSeconds: 86400,
		},
	}
	body := `{"files":[{"auth_index":"a1","name":"one","status":"ready",
		"available_at":"2026-11-09T15:00:00Z","quota_reset_at":"2026-11-20T00:00:00Z"}]}`
	snapshot, err := DecodeResponse([]byte(body), spec, "p1", time.Now())
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	account := snapshot.Accounts[0]
	if account.Availability.NextAvailableAt == nil {
		t.Fatal("the availability time is missing")
	}
	if account.Availability.ResetAt == nil {
		t.Fatal("the quota reset time is missing")
	}
	if account.Availability.NextAvailableAt.Equal(*account.Availability.ResetAt) {
		t.Error("the availability time and the quota reset must be separate facts")
	}
	if account.Availability.Policy == nil || account.Availability.Policy.Kind != "rolling_window" {
		t.Errorf("policy = %+v", account.Availability.Policy)
	}
}

// TestResourceIntervalIsHonored 验证每个资源按自己声明的间隔刷新。
//
// 账号池可能每 30 秒要看一次，用量桶一分钟一次；用一个全局间隔会强迫
// 所有资源跑在最快的节奏上，或者让快的资源变慢。
func TestResourceIntervalIsHonored(t *testing.T) {
	calls := make(chan string, 8)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls <- r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"files":[]}`))
	}))
	defer server.Close()

	fast := driver.ResourceSpec{
		ID: "fast", Title: "快", Type: "accounts",
		Fetch:    driver.ResourceFetch{Path: "/fast", ItemsPath: "files"},
		Interval: 1,
	}
	slow := driver.ResourceSpec{
		ID: "slow", Title: "慢", Type: "accounts",
		Fetch:    driver.ResourceFetch{Path: "/slow", ItemsPath: "files"},
		Interval: 3600,
	}
	plugin := driver.Spec{
		ID: "interval_test", DisplayName: "间隔测试",
		Resources: []driver.ResourceSpec{fast, slow},
	}
	registered, err := driver.NewManifestDriver(plugin)
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	driver.Register(registered)

	provider := model.Provider{ID: "p1", Name: "P", BaseURL: server.URL, Driver: "interval_test"}
	manager := NewManager(NewFetcher(), func() ([]model.Provider, error) {
		return []model.Provider{provider}, nil
	})

	// The first round fetches both resources: neither has a due time yet.
	manager.refreshAll(context.Background())
	assertPaths(t, calls, []string{"/fast", "/slow"})

	// The fast resource is due after one second, the slow one after an hour.
	time.Sleep(1100 * time.Millisecond)
	manager.refreshAll(context.Background())
	assertPaths(t, calls, []string{"/fast"})
}

// assertPaths checks the requested paths in order.
func assertPaths(t *testing.T, calls chan string, want []string) {
	t.Helper()
	got := make([]string, 0, len(want))
	for range want {
		select {
		case path := <-calls:
			got = append(got, path)
		case <-time.After(2 * time.Second):
			t.Fatalf("upstream calls = %v, want %v", got, want)
		}
	}
	select {
	case path := <-calls:
		t.Fatalf("unexpected extra upstream call %s", path)
	case <-time.After(100 * time.Millisecond):
	}
}
