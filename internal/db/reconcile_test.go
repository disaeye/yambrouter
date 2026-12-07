package db

import (
	"context"
	"testing"
	"time"

	"github.com/yambrouter/yambrouter/internal/model"
)

// TestReconcileReleasesLeakedReservations is the regression for the quota leak:
// a process killed mid-request left its reservation behind forever, and because
// admission tests committed+reserved against the quota, a key with almost no
// recorded usage would eventually be rejected on every request.
func TestReconcileReleasesLeakedReservations(t *testing.T) {
	store, err := NewStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	key := &model.ApiKey{
		ID: "k1", Name: "k1", Key: "sk-yamb-1", Role: "standard",
		TokenQuota: 1000, Status: "active", CreatedAt: time.Now(),
	}
	if err := store.CreateApiKey(key); err != nil {
		t.Fatal(err)
	}

	// Simulate a request that reserved tokens and then died.
	ok, err := store.ReserveApiKeyTokens(context.Background(), "k1", 900)
	if err != nil || !ok {
		t.Fatalf("reserve: ok=%v err=%v", ok, err)
	}

	// With 900 of 1000 tokens held, a new request cannot fit.
	ok, err = store.ReserveApiKeyTokens(context.Background(), "k1", 200)
	if err != nil {
		t.Fatal(err)
	}
	if ok {
		t.Fatal("the leaked reservation should block a large request")
	}

	// Reconciliation releases the leaked reservation.
	n, err := store.ReconcileReservations(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("expected 1 key reconciled, got %d", n)
	}

	committed, reserved, err := store.ApiKeyUsage(context.Background(), "k1")
	if err != nil {
		t.Fatal(err)
	}
	if reserved != 0 {
		t.Fatalf("reserved should be 0 after reconciliation, got %d", reserved)
	}
	if committed != 0 {
		t.Fatalf("committed usage must be preserved, got %d", committed)
	}

	// The key is usable again.
	ok, err = store.ReserveApiKeyTokens(context.Background(), "k1", 900)
	if err != nil || !ok {
		t.Fatalf("key should be usable after reconciliation: ok=%v err=%v", ok, err)
	}
}

// TestReconcilePreservesCommittedUsage verifies reconciliation never touches
// settled usage.
func TestReconcilePreservesCommittedUsage(t *testing.T) {
	store, err := NewStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	if err := store.CreateApiKey(&model.ApiKey{
		ID: "k2", Name: "k2", Key: "sk-yamb-2", Role: "standard",
		TokenQuota: 10000, Status: "active", CreatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}

	// Settle some real usage plus a leaked reservation.
	if err := store.SettleApiKeyTokens(context.Background(), "k2", 100, 250); err != nil {
		t.Fatal(err)
	}
	if ok, err := store.ReserveApiKeyTokens(context.Background(), "k2", 500); err != nil || !ok {
		t.Fatalf("reserve: %v %v", ok, err)
	}

	if _, err := store.ReconcileReservations(context.Background()); err != nil {
		t.Fatal(err)
	}

	committed, reserved, err := store.ApiKeyUsage(context.Background(), "k2")
	if err != nil {
		t.Fatal(err)
	}
	if committed != 250 {
		t.Fatalf("committed usage was disturbed: %d", committed)
	}
	if reserved != 0 {
		t.Fatalf("reserved not cleared: %d", reserved)
	}
}

// TestReleaseStaleReservationsOnlyIdle verifies the reaper leaves fresh
// reservations alone, so an in-flight long request is not robbed of its quota.
func TestReleaseStaleReservationsOnlyIdle(t *testing.T) {
	store, err := NewStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	if err := store.CreateApiKey(&model.ApiKey{
		ID: "fresh", Name: "fresh", Key: "sk-yamb-fresh", Role: "standard",
		TokenQuota: 10000, Status: "active", CreatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateApiKey(&model.ApiKey{
		ID: "stale", Name: "stale", Key: "sk-yamb-stale", Role: "standard",
		TokenQuota: 10000, Status: "active", CreatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}

	// Both reserve; only "stale" is backdated.
	if ok, _ := store.ReserveApiKeyTokens(context.Background(), "fresh", 100); !ok {
		t.Fatal("fresh reserve failed")
	}
	if ok, _ := store.ReserveApiKeyTokens(context.Background(), "stale", 100); !ok {
		t.Fatal("stale reserve failed")
	}
	if _, err := store.db.Exec(
		`UPDATE api_key_usage SET updated_at = ? WHERE api_key_id = ?`,
		time.Now().Add(-2*time.Hour), "stale"); err != nil {
		t.Fatal(err)
	}

	n, err := store.ReleaseStaleReservations(context.Background(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("expected only the stale reservation to be released, got %d", n)
	}

	_, freshReserved, _ := store.ApiKeyUsage(context.Background(), "fresh")
	if freshReserved != 100 {
		t.Fatalf("a fresh reservation must be preserved, got %d", freshReserved)
	}
	_, staleReserved, _ := store.ApiKeyUsage(context.Background(), "stale")
	if staleReserved != 0 {
		t.Fatalf("stale reservation not released: %d", staleReserved)
	}
}

// TestNewKeyLimitFieldsPersist covers the new columns.
func TestNewKeyLimitFieldsPersist(t *testing.T) {
	store, err := NewStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	expires := time.Now().Add(24 * time.Hour).UTC().Truncate(time.Second)
	key := &model.ApiKey{
		ID: "limited", Name: "limited", Key: "sk-yamb-limited", Role: "standard",
		TokenQuota: 5000, Status: "active", CreatedAt: time.Now(),
		RateLimitRPM: 60, RateLimitTPM: 100000, ConcurrencyLimit: 5,
		BudgetTokens: 1000000, BudgetWindowSeconds: 86400, ExpiresAt: &expires,
	}
	if err := store.CreateApiKey(key); err != nil {
		t.Fatal(err)
	}

	got, err := store.GetApiKey("limited")
	if err != nil {
		t.Fatal(err)
	}
	if got.RateLimitRPM != 60 || got.RateLimitTPM != 100000 || got.ConcurrencyLimit != 5 {
		t.Fatalf("rate/concurrency limits not persisted: %+v", got)
	}
	if got.BudgetTokens != 1000000 || got.BudgetWindowSeconds != 86400 {
		t.Fatalf("budget not persisted: %+v", got)
	}
	if got.ExpiresAt == nil || !got.ExpiresAt.Equal(expires) {
		t.Fatalf("expiry not persisted: %v", got.ExpiresAt)
	}

	// The by-token lookup must also carry them, since that is the request path.
	byToken, err := store.GetApiKeyByToken("sk-yamb-limited")
	if err != nil {
		t.Fatal(err)
	}
	if byToken.RateLimitRPM != 60 {
		t.Fatalf("by-token lookup lost limits: %+v", byToken)
	}
}
