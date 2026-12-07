package db

import (
	"context"
	"testing"
	"time"

	"github.com/yambrouter/yambrouter/internal/model"
)

// seedFullState populates a store with every entity kind.
func seedFullState(t *testing.T, s *Store) {
	t.Helper()

	p := &model.Provider{
		ID: "p1", Name: "primary", BaseURL: "https://api.example.com", APIKey: "sk-provider-secret",
		Driver: "generic", Protocol: "openai", Priority: 1, Weight: 10, Status: "active",
		ModelsSupported: "gpt-4o", LastLatencyMs: 123,
		Endpoints: []model.Endpoint{{APIFormat: "openai.chat"}, {APIFormat: "anthropic.messages"}},
		ModelProtocols: []model.ModelProtocol{
			{Model: "gpt-4o", APIFormats: []string{"openai.chat"}},
		},
		Meta:      &model.ProviderMeta{GroupTag: "fast"},
		CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	if err := s.UpsertProvider(p); err != nil {
		t.Fatal(err)
	}

	r := &model.RouteRule{
		ID: "r1", Name: "main", Pattern: "gpt-*", TargetModel: "gpt-4o",
		TargetProviderIDs: []string{"p1"}, SessionSticky: true, CreatedAt: time.Now(),
	}
	if err := s.UpsertRouteRule(r); err != nil {
		t.Fatal(err)
	}

	k := &model.ApiKey{
		ID: "k1", Name: "production", Key: "sk-yamb-client-secret", Role: "admin",
		Models: "gpt-4o", TokenQuota: 100000, Status: "active",
		RateLimitRPM: 60, RateLimitTPM: 50000, ConcurrencyLimit: 4,
		BudgetTokens: 1000000, BudgetWindowSeconds: 86400,
		CreatedAt: time.Now(),
	}
	if err := s.CreateApiKey(k); err != nil {
		t.Fatal(err)
	}

	// Some settled usage in the ledger.
	if err := s.SettleApiKeyTokens(context.Background(), "k1", 100, 4321); err != nil {
		t.Fatal(err)
	}
}

// TestBackupRestoreRoundTrip is the core regression: routes and keys used to be
// impossible to back up, so migrating an installation silently lost them and
// reset every key's usage.
func TestBackupRestoreRoundTrip(t *testing.T) {
	src, err := NewStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	seedFullState(t, src)

	backup, err := src.Export(context.Background(), BackupOptions{
		IncludeSecrets: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	if backup.Format != BackupFormat || backup.Version != BackupVersion {
		t.Fatalf("backup metadata: %+v", backup)
	}
	if len(backup.Providers) != 1 || len(backup.RouteRules) != 1 || len(backup.ApiKeys) != 1 {
		t.Fatalf("backup contents: providers=%d rules=%d keys=%d",
			len(backup.Providers), len(backup.RouteRules), len(backup.ApiKeys))
	}
	if len(backup.Usage) != 1 || backup.Usage[0].CommittedTokens != 4321 {
		t.Fatalf("usage ledger missing: %+v", backup.Usage)
	}

	// Restore into a fresh store.
	dst, err := NewStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer dst.Close()

	res, err := dst.Restore(context.Background(), backup, RestoreOptions{
		Replace: true, RestoreUsage: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.ProvidersRestored != 1 || res.RouteRulesRestored != 1 || res.ApiKeysRestored != 1 {
		t.Fatalf("restore result: %+v", res)
	}
	if res.UsageRestored != 1 {
		t.Fatalf("usage not restored: %+v", res)
	}

	// Providers, including the capability surface.
	gotP, err := dst.GetProvider("p1")
	if err != nil || gotP == nil {
		t.Fatalf("provider missing after restore: %v", err)
	}
	if gotP.APIKey != "sk-provider-secret" {
		t.Errorf("provider credential lost: %q", gotP.APIKey)
	}
	if len(gotP.Endpoints) != 2 {
		t.Errorf("endpoints lost: %+v", gotP.Endpoints)
	}
	if len(gotP.ModelProtocols) != 1 {
		t.Errorf("model protocols lost: %+v", gotP.ModelProtocols)
	}

	// Route rules, which previously had no export path at all.
	rules, err := dst.ListRouteRules()
	if err != nil || len(rules) != 1 {
		t.Fatalf("route rules missing after restore: %v %d", err, len(rules))
	}
	if rules[0].Pattern != "gpt-*" || !rules[0].SessionSticky {
		t.Errorf("route rule content lost: %+v", rules[0])
	}
	if len(rules[0].TargetProviderIDs) != 1 || rules[0].TargetProviderIDs[0] != "p1" {
		t.Errorf("route targets lost: %+v", rules[0].TargetProviderIDs)
	}

	// API keys with every limit dimension.
	gotK, err := dst.GetApiKey("k1")
	if err != nil || gotK == nil {
		t.Fatalf("api key missing after restore: %v", err)
	}
	if gotK.Role != "admin" || gotK.TokenQuota != 100000 {
		t.Errorf("key content lost: %+v", gotK)
	}
	if gotK.RateLimitRPM != 60 || gotK.RateLimitTPM != 50000 || gotK.ConcurrencyLimit != 4 {
		t.Errorf("key limits lost: %+v", gotK)
	}
	if gotK.BudgetTokens != 1000000 || gotK.BudgetWindowSeconds != 86400 {
		t.Errorf("key budget lost: %+v", gotK)
	}

	// The usage ledger, which keeps lifetime accounting intact across a move.
	committed, _, err := dst.ApiKeyUsage(context.Background(), "k1")
	if err != nil {
		t.Fatal(err)
	}
	if committed != 4321 {
		t.Fatalf("usage ledger lost: committed=%d", committed)
	}
}

// TestBackupWithoutSecrets verifies a shareable backup omits credentials.
func TestBackupWithoutSecrets(t *testing.T) {
	s, err := NewStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	seedFullState(t, s)

	backup, err := s.Export(context.Background(), BackupOptions{IncludeSecrets: false})
	if err != nil {
		t.Fatal(err)
	}
	if backup.Providers[0].APIKey != "" {
		t.Error("provider credential must be omitted from a secret-free backup")
	}
	if backup.ApiKeys[0].Key != "" {
		t.Error("client key must be omitted from a secret-free backup")
	}

	// The ledger is still present so usage accounting survives.
	if len(backup.Usage) != 1 {
		t.Errorf("usage should still be included: %+v", backup.Usage)
	}
}

// TestRestoreSkipsKeysWithoutSecrets verifies a key that cannot be recreated is
// reported rather than written with an empty secret.
func TestRestoreSkipsKeysWithoutSecrets(t *testing.T) {
	s, err := NewStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	backup := &Backup{
		Format:  BackupFormat,
		Version: BackupVersion,
		ApiKeys: []model.ApiKey{
			{ID: "nokey", Name: "nokey", Role: "standard"},
			{ID: "withkey", Name: "withkey", Key: "sk-yamb-real", Role: "standard"},
		},
	}

	res, err := s.Restore(context.Background(), backup, RestoreOptions{Replace: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.ApiKeysRestored != 1 {
		t.Errorf("only the key with a secret can be restored: %+v", res)
	}
	if res.SkippedMissingKeys != 1 {
		t.Errorf("the key without a secret must be reported: %+v", res)
	}
	if _, err := s.GetApiKey("nokey"); err != nil {
		t.Fatal(err)
	}
	got, _ := s.GetApiKey("nokey")
	if got != nil {
		t.Error("a key without a secret must not be created")
	}
}

// TestRestoreReplaceClearsExisting verifies replace mode produces exactly the
// backed-up state.
func TestRestoreReplaceClearsExisting(t *testing.T) {
	s, err := NewStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	// Pre-existing state that must be gone after a replace.
	if err := s.UpsertProvider(&model.Provider{
		ID: "old", Name: "old", BaseURL: "https://old", APIKey: "k",
		Protocol: "openai", Status: "active", CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateApiKey(&model.ApiKey{
		ID: "oldkey", Name: "oldkey", Key: "sk-yamb-old", Role: "standard",
		Status: "active", CreatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.SettleApiKeyTokens(context.Background(), "oldkey", 10, 99); err != nil {
		t.Fatal(err)
	}

	backup := &Backup{
		Format:  BackupFormat,
		Version: BackupVersion,
		Providers: []model.Provider{
			{ID: "new", Name: "new", BaseURL: "https://new", APIKey: "k2", Protocol: "openai"},
		},
	}
	if _, err := s.Restore(context.Background(), backup, RestoreOptions{Replace: true}); err != nil {
		t.Fatal(err)
	}

	providers, _ := s.ListProviders()
	if len(providers) != 1 || providers[0].ID != "new" {
		t.Fatalf("replace did not clear existing providers: %+v", providers)
	}
	keys, _ := s.ListApiKeys()
	if len(keys) != 0 {
		t.Fatalf("replace did not clear existing keys: %+v", keys)
	}
	// The orphaned ledger row must be gone too.
	committed, _, _ := s.ApiKeyUsage(context.Background(), "oldkey")
	if committed != 0 {
		t.Fatalf("orphaned usage ledger survived a replace: %d", committed)
	}
}

// TestRestoreMergeKeepsExisting verifies merge mode is additive.
func TestRestoreMergeKeepsExisting(t *testing.T) {
	s, err := NewStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	if err := s.UpsertProvider(&model.Provider{
		ID: "keep", Name: "keep", BaseURL: "https://keep", APIKey: "k",
		Protocol: "openai", Status: "active", CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}

	backup := &Backup{
		Format:  BackupFormat,
		Version: BackupVersion,
		Providers: []model.Provider{
			{ID: "added", Name: "added", BaseURL: "https://added", APIKey: "k2", Protocol: "openai"},
		},
	}
	if _, err := s.Restore(context.Background(), backup, RestoreOptions{Replace: false}); err != nil {
		t.Fatal(err)
	}

	providers, _ := s.ListProviders()
	if len(providers) != 2 {
		t.Fatalf("merge should keep existing providers, got %d", len(providers))
	}
}

// TestRestoreRejectsBadInput verifies malformed backups fail cleanly instead of
// leaving partial state.
func TestRestoreRejectsBadInput(t *testing.T) {
	s, err := NewStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	if _, err := s.Restore(context.Background(), nil, RestoreOptions{}); err == nil {
		t.Error("nil backup should be rejected")
	}
	if _, err := s.Restore(context.Background(), &Backup{Format: "wrong"}, RestoreOptions{}); err == nil {
		t.Error("an unrecognized format should be rejected")
	}
	if _, err := s.Restore(context.Background(), &Backup{
		Format: BackupFormat, Version: BackupVersion + 1,
	}, RestoreOptions{}); err == nil {
		t.Error("a newer backup version should be rejected rather than misread")
	}
}

// TestExportIsIndependentOfRuntimeState verifies probe results are not treated
// as configuration.
func TestExportIsIndependentOfRuntimeState(t *testing.T) {
	s, err := NewStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	seedFullState(t, s)

	backup, err := s.Export(context.Background(), BackupOptions{IncludeSecrets: true})
	if err != nil {
		t.Fatal(err)
	}
	if backup.Providers[0].LastLatencyMs != 0 {
		t.Errorf("probe latency is runtime state and should not be exported: %d",
			backup.Providers[0].LastLatencyMs)
	}
}
