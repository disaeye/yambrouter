package db

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/yambrouter/yambrouter/internal/driver"
	"github.com/yambrouter/yambrouter/internal/model"
)

func TestQuotaWindowLifecycleAndCalibration(t *testing.T) {
	store, err := NewStore(filepath.Join(t.TempDir(), "window.db"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	defer store.Close()

	p := &model.Provider{
		ID:              "plan_p1",
		Name:            "Claude 5h Plan",
		BaseURL:         "https://api.example.com",
		APIKey:          "sk-1",
		Protocol:        model.ProtoAnthropic,
		ModelsSupported: "*",
		Priority:        1,
		Weight:          1,
		Status:          "active",
		Meta: &model.ProviderMeta{
			QuotaMode: model.QuotaModePlan,
			QuotaWindow: &model.QuotaWindowConfig{
				Enabled: true,
				Kind:    "rolling_5h",
				Metric:  "requests",
				Limit:   2,
			},
		},
	}
	SyncWindowConfig(p, time.Now())
	if err := store.UpsertProvider(p); err != nil {
		t.Fatalf("UpsertProvider: %v", err)
	}

	// 1st request -> used=1, remaining=1, not depleted
	q1, err := store.RecordProviderWindowUsage(p.ID, 1, 100, 0.01)
	if err != nil {
		t.Fatalf("Record 1: %v", err)
	}
	if q1.WindowUsed != 1 || q1.Remaining != 1 || q1.IsDepleted {
		t.Fatalf("unexpected q1: %+v", q1)
	}

	// 2nd request -> used=2, remaining=0, depleted=true
	q2, err := store.RecordProviderWindowUsage(p.ID, 1, 100, 0.01)
	if err != nil {
		t.Fatalf("Record 2: %v", err)
	}
	if !q2.IsDepleted || q2.Remaining != 0 || q2.UsagePercent != 100 {
		t.Fatalf("expected depleted after 2 requests, got %+v", q2)
	}
	if !driver.BlocksNow(q2, model.QuotaModePlan, time.Now()) {
		t.Fatal("expected BlocksNow to block exhausted plan before ResetAt")
	}

	// Once ResetAt passes, BlocksNow automatically unblocks and next usage rolls over
	past := time.Now().Add(-1 * time.Minute)
	q2.ResetAt = &past
	if err := store.UpdateProviderQuota(p.ID, q2); err != nil {
		t.Fatalf("UpdateProviderQuota: %v", err)
	}
	if driver.BlocksNow(q2, model.QuotaModePlan, time.Now()) {
		t.Fatal("expected BlocksNow to unblock after ResetAt")
	}

	q3, err := store.RecordProviderWindowUsage(p.ID, 1, 50, 0.005)
	if err != nil {
		t.Fatalf("Record 3 after rollover: %v", err)
	}
	if q3.WindowUsed != 1 || q3.Remaining != 1 || q3.IsDepleted {
		t.Fatalf("expected rolled-over window with used=1, got %+v", q3)
	}

	// Manual calibration
	rem := 5.0
	tot := 10.0
	next := time.Now().Add(3 * time.Hour)
	cal, err := store.CalibrateProviderQuota(p.ID, CalibrateQuotaInput{
		Remaining: &rem,
		Total:     &tot,
		ResetAt:   &next,
	})
	if err != nil {
		t.Fatalf("Calibrate: %v", err)
	}
	if cal.Remaining != 5 || cal.Used != 5 || cal.CalibratedSource != "manual" || cal.IsDepleted {
		t.Fatalf("unexpected calibrated quota: %+v", cal)
	}
}
