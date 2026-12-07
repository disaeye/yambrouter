package db

import (
	"testing"

	"github.com/yambrouter/yambrouter/internal/model"
)

// TestManagementKeySurvivesTheRoundTrip 验证管理密钥真正落库。
//
// 这条断言从存储层回读，而不是信任接口响应：响应可以回显请求而未真正写入。
func TestManagementKeySurvivesTheRoundTrip(t *testing.T) {
	store, err := NewStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	p := &model.Provider{
		ID: "p1", Name: "CPA", BaseURL: "http://127.0.0.1:8317",
		Driver: "cliproxy", APIKey: "sk-inference", ManagementKey: "mgmt-secret",
	}
	if err := store.UpsertProvider(p); err != nil {
		t.Fatal(err)
	}
	stored, err := store.GetProvider("p1")
	if err != nil || stored == nil {
		t.Fatalf("provider not found: %v", err)
	}
	if stored.ManagementKey != "mgmt-secret" {
		t.Errorf("management key = %q, want mgmt-secret", stored.ManagementKey)
	}
	if stored.APIKey != "sk-inference" {
		t.Errorf("api key = %q", stored.APIKey)
	}
}

// TestBackupOmitsManagementKeyByDefault 验证默认备份不包含管理密钥。
func TestBackupOmitsManagementKeyByDefault(t *testing.T) {
	store, err := NewStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	p := &model.Provider{
		ID: "p1", Name: "CPA", BaseURL: "http://127.0.0.1:8317",
		Driver: "cliproxy", APIKey: "sk-inference", ManagementKey: "mgmt-secret",
	}
	if err := store.UpsertProvider(p); err != nil {
		t.Fatal(err)
	}
	backup, err := store.Export(t.Context(), BackupOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(backup.Providers) != 1 {
		t.Fatalf("want 1 provider, got %d", len(backup.Providers))
	}
	if backup.Providers[0].ManagementKey != "" {
		t.Errorf("management key leaked into the backup: %q", backup.Providers[0].ManagementKey)
	}
	if backup.Providers[0].APIKey != "" {
		t.Errorf("api key leaked into the backup: %q", backup.Providers[0].APIKey)
	}

	// With secrets the management key is preserved, so a migration does not
	// silently strip every management credential.
	full, err := store.Export(t.Context(), BackupOptions{IncludeSecrets: true})
	if err != nil {
		t.Fatal(err)
	}
	if full.Providers[0].ManagementKey != "mgmt-secret" {
		t.Errorf("management key missing from the full backup: %q", full.Providers[0].ManagementKey)
	}
}
