package db_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/yambrouter/yambrouter/internal/db"
	"github.com/yambrouter/yambrouter/internal/model"
	_ "modernc.org/sqlite"
)

func TestStore_OldDatabaseMigration(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "test_legacy.db")

	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("failed to open raw sqlite: %v", err)
	}

	oldSchema := `
	CREATE TABLE providers (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		base_url TEXT NOT NULL,
		api_key TEXT NOT NULL,
		protocol TEXT NOT NULL,
		priority INTEGER NOT NULL DEFAULT 1,
		weight INTEGER NOT NULL DEFAULT 1,
		status TEXT NOT NULL DEFAULT 'active',
		concurrency_limit INTEGER NOT NULL DEFAULT 0,
		models_supported TEXT NOT NULL DEFAULT '*',
		created_at DATETIME NOT NULL,
		updated_at DATETIME NOT NULL
	);
	CREATE TABLE route_rules (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		pattern TEXT NOT NULL,
		target_model TEXT NOT NULL,
		target_provider_ids TEXT NOT NULL,
		session_sticky BOOLEAN NOT NULL DEFAULT 1,
		priority INTEGER NOT NULL DEFAULT 1,
		status TEXT NOT NULL DEFAULT 'active',
		created_at DATETIME NOT NULL,
		updated_at DATETIME NOT NULL
	);
	CREATE TABLE decision_logs (
		id TEXT PRIMARY KEY,
		session_id TEXT NOT NULL,
		client_ip TEXT NOT NULL,
		model_requested TEXT NOT NULL,
		model_resolved TEXT NOT NULL,
		final_provider_id TEXT NOT NULL,
		final_provider_name TEXT NOT NULL,
		decision_chain TEXT NOT NULL,
		prompt_tokens INTEGER DEFAULT 0,
		completion_tokens INTEGER DEFAULT 0,
		cached_tokens INTEGER DEFAULT 0,
		latency_ms INTEGER NOT NULL,
		status_code INTEGER NOT NULL,
		created_at DATETIME NOT NULL
	);
	`
	if _, err := rawDB.Exec(oldSchema); err != nil {
		t.Fatalf("failed to init old schema: %v", err)
	}
	_ = rawDB.Close()

	// Now open using db.NewStore on the same DB file
	store, err := db.NewStore(dbPath)
	if err != nil {
		t.Fatalf("failed to init db.Store: %v", err)
	}
	defer store.Close()
	log1 := model.DecisionLog{
		APIKeyID:          "key-123",
		SessionID:         "sess-1",
		ClientIP:          "127.0.0.1",
		ModelRequested:    "claude-3-7-sonnet",
		ModelResolved:     "claude-3-7-sonnet",
		FinalProviderID:   "p1",
		FinalProviderName: "Provider 1",
		PromptTokens:      100,
		CompletionTokens:  50,
		CachedTokens:      0,
		LatencyMs:         120,
		StatusCode:        200,
		CreatedAt:         time.Now(),
	}
	if err := store.SaveDecisionLog(&log1); err != nil {
		t.Fatalf("failed to insert decision log after migration: %v", err)
	}

	logs, total, err := store.ListDecisionLogs(db.DecisionLogFilter{}, 10, 0)
	if err != nil {
		t.Fatalf("failed to list decision logs: %v", err)
	}
	if total != 1 || len(logs) != 1 {
		t.Fatalf("expected 1 log, got total=%d, len=%d", total, len(logs))
	}
	if logs[0].APIKeyID != "key-123" {
		t.Fatalf("expected APIKeyID 'key-123', got '%s'", logs[0].APIKeyID)
	}
}

func TestStore_ApiKeyLifecycleAndUsage(t *testing.T) {
	store, err := db.NewStore(":memory:")
	if err != nil {
		t.Fatalf("failed to create store: %v", err)
	}
	defer store.Close()

	// 1. Create ApiKey
	k := model.ApiKey{
		Name:       "Test Key",
		Key:        "sk-yamb-test-123456",
		Role:       "standard",
		TokenQuota: 5000,
		Status:     "active",
		CreatedAt:  time.Now(),
	}
	if err := store.CreateApiKey(&k); err != nil {
		t.Fatalf("CreateApiKey failed: %v", err)
	}
	if k.ID == "" {
		t.Fatalf("expected generated ID on k")
	}

	// 2. GetByToken
	fetched, err := store.GetApiKeyByToken("sk-yamb-test-123456")
	if err != nil {
		t.Fatalf("GetApiKeyByToken failed: %v", err)
	}
	if fetched.ID != k.ID || fetched.Name != "Test Key" {
		t.Fatalf("mismatched fetched key: %+v", fetched)
	}

	// 3. Log decision with this key
	log1 := model.DecisionLog{
		APIKeyID:          k.ID,
		SessionID:         "sess-legacy",
		ClientIP:          "127.0.0.1",
		ModelRequested:    "gpt-4",
		ModelResolved:     "gpt-4",
		FinalProviderID:   "p-openai",
		FinalProviderName: "OpenAI",
		PromptTokens:      200,
		CompletionTokens:  100,
		LatencyMs:         300,
		StatusCode:        200,
		CreatedAt:         time.Now(),
	}
	log2 := model.DecisionLog{
		APIKeyID:          k.ID,
		SessionID:         "sess-2",
		ClientIP:          "127.0.0.1",
		ModelRequested:    "claude-3-7-sonnet",
		ModelResolved:     "claude-3-7-sonnet",
		FinalProviderID:   "prov-1",
		FinalProviderName: "Provider 1",
		PromptTokens:      300,
		CompletionTokens:  400,
		LatencyMs:         150,
		StatusCode:        200,
		CreatedAt:         time.Now(),
	}
	if err := store.SaveDecisionLog(&log1); err != nil {
		t.Fatalf("log1 failed: %v", err)
	}
	if err := store.SaveDecisionLog(&log2); err != nil {
		t.Fatalf("log2 failed: %v", err)
	}
	// 4. ListApiKeys with aggregated token usage
	keys, err := store.ListApiKeys()
	if err != nil {
		t.Fatalf("ListApiKeys failed: %v", err)
	}
	if len(keys) != 1 {
		t.Fatalf("expected 1 key, got %d", len(keys))
	}
	// Total tokens used = (100+200) + (300+400) = 1000
	if keys[0].TokensUsed != 1000 {
		t.Fatalf("expected 1000 tokens used, got %d", keys[0].TokensUsed)
	}

	// 5. Delete ApiKey
	if err := store.DeleteApiKey(k.ID); err != nil {
		t.Fatalf("DeleteApiKey failed: %v", err)
	}
	keysAfterDelete, _ := store.ListApiKeys()
	if len(keysAfterDelete) != 0 {
		t.Fatalf("expected 0 keys after delete, got %d", len(keysAfterDelete))
	}
}

func TestStore_ApiKeyUsageLedgerSurvivesLogRetention(t *testing.T) {
	store, err := db.NewStore(":memory:")
	if err != nil {
		t.Fatalf("failed to create store: %v", err)
	}
	defer store.Close()

	k := model.ApiKey{Name: "Ledger Key", Key: "sk-yamb-ledger", TokenQuota: 1000, Status: "active"}
	if err := store.CreateApiKey(&k); err != nil {
		t.Fatalf("CreateApiKey failed: %v", err)
	}
	ok, err := store.ReserveApiKeyTokens(context.Background(), k.ID, 200)
	if err != nil || !ok {
		t.Fatalf("reserve failed: ok=%v err=%v", ok, err)
	}
	if err := store.SettleApiKeyTokens(context.Background(), k.ID, 200, 150); err != nil {
		t.Fatalf("settle failed: %v", err)
	}

	logEntry := model.DecisionLog{APIKeyID: k.ID, SessionID: "s", ModelRequested: "m", ModelResolved: "m", StatusCode: 200, CreatedAt: time.Now().Add(-48 * time.Hour)}
	if err := store.SaveDecisionLog(&logEntry); err != nil {
		t.Fatalf("SaveDecisionLog failed: %v", err)
	}
	keys, err := store.ListApiKeys()
	if err != nil || len(keys) != 1 || keys[0].TokensUsed != 150 {
		t.Fatalf("unexpected ledger usage: keys=%+v err=%v", keys, err)
	}
}

func TestStore_ApiKeyQuotaReservationIsAtomic(t *testing.T) {
	store, err := db.NewStore(":memory:")
	if err != nil {
		t.Fatalf("failed to create store: %v", err)
	}
	defer store.Close()

	k := model.ApiKey{Name: "Concurrent Key", Key: "sk-yamb-concurrent", TokenQuota: 100, Status: "active"}
	if err := store.CreateApiKey(&k); err != nil {
		t.Fatalf("CreateApiKey failed: %v", err)
	}

	results := make(chan bool, 2)
	for range 2 {
		go func() {
			ok, reserveErr := store.ReserveApiKeyTokens(context.Background(), k.ID, 80)
			if reserveErr != nil {
				t.Errorf("reserve failed: %v", reserveErr)
			}
			results <- ok
		}()
	}
	accepted := 0
	for range 2 {
		if <-results {
			accepted++
		}
	}
	if accepted != 1 {
		t.Fatalf("expected exactly one reservation, got %d", accepted)
	}
	_, reserved, err := store.ApiKeyUsage(context.Background(), k.ID)
	if err != nil || reserved != 80 {
		t.Fatalf("unexpected reserved usage: reserved=%d err=%v", reserved, err)
	}
}
