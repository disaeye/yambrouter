package driver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/yambrouter/yambrouter/internal/model"
)

func TestDriverRegistry(t *testing.T) {
	specs := ListSpecs()
	if len(specs) < 12 {
		t.Fatalf("expected at least 12 drivers, got %d", len(specs))
	}

	dsDriver := Get(model.DriverDeepSeek)
	if dsDriver.Spec().ID != model.DriverDeepSeek {
		t.Fatalf("expected DeepSeek driver, got %s", dsDriver.Spec().ID)
	}

	genDriver := Get("unknown_driver")
	if genDriver.Spec().ID != model.DriverGeneric {
		t.Fatalf("expected generic fallback, got %s", genDriver.Spec().ID)
	}
}

func TestDeepSeekQuotaParse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/user/balance" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer test-key" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{
			"is_available": true,
			"balance_infos": [
				{
					"currency": "CNY",
					"total_balance": "88.50",
					"granted_balance": "10.00",
					"topped_up_balance": "78.50"
				}
			]
		}`))
	}))
	defer server.Close()

	d := Get(model.DriverDeepSeek)
	p := &model.Provider{
		BaseURL: server.URL,
		APIKey:  "test-key",
	}

	quota, err := d.FetchQuota(context.Background(), p)
	if err != nil {
		t.Fatalf("FetchQuota failed: %v", err)
	}

	if quota.Currency != "CNY" {
		t.Errorf("expected currency CNY, got %s", quota.Currency)
	}
	if quota.Remaining != 88.50 {
		t.Errorf("expected remaining 88.50, got %f", quota.Remaining)
	}
	if quota.Total != 88.50 {
		t.Errorf("expected total 88.50, got %f", quota.Total)
	}
	if quota.IsDepleted {
		t.Errorf("expected IsDepleted false")
	}
}

func TestOpenRouterQuotaParse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/credits" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{
			"data": {
				"total_credits": 100.0,
				"total_usage": 40.0
			}
		}`))
	}))
	defer server.Close()

	d := Get(model.DriverOpenRouter)
	p := &model.Provider{
		BaseURL: server.URL,
		APIKey:  "sk-or-test",
	}

	quota, err := d.FetchQuota(context.Background(), p)
	if err != nil {
		t.Fatalf("FetchQuota failed: %v", err)
	}

	if quota.Currency != "USD" {
		t.Errorf("expected currency USD, got %s", quota.Currency)
	}
	if quota.Remaining != 60.0 {
		t.Errorf("expected remaining 60.0, got %f", quota.Remaining)
	}
	if quota.Used != 40.0 {
		t.Errorf("expected used 40.0, got %f", quota.Used)
	}
	if quota.UsagePercent != 40.0 {
		t.Errorf("expected usage 40.0%%, got %f", quota.UsagePercent)
	}
}

func TestNewAPIQuotaParse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/token/key_info" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{
			"success": true,
			"data": {
				"id": 1,
				"name": "test-key",
				"remain_quota": 2500000.0,
				"used_quota": 2500000.0,
				"unlimited_quota": false,
				"expired_time": 0,
				"status": 1
			}
		}`))
	}))
	defer server.Close()

	d := Get(model.DriverNewAPI)
	p := &model.Provider{
		BaseURL: server.URL,
		APIKey:  "sk-newapi",
	}

	quota, err := d.FetchQuota(context.Background(), p)
	if err != nil {
		t.Fatalf("FetchQuota failed: %v", err)
	}

	// 2,500,000 / 500,000 = $5.00
	if quota.Remaining != 5.0 {
		t.Errorf("expected remaining $5.0, got %f", quota.Remaining)
	}
	if quota.Used != 5.0 {
		t.Errorf("expected used $5.0, got %f", quota.Used)
	}
	if quota.Total != 10.0 {
		t.Errorf("expected total $10.0, got %f", quota.Total)
	}
	if quota.UsagePercent != 50.0 {
		t.Errorf("expected usage 50%%, got %f", quota.UsagePercent)
	}
}
