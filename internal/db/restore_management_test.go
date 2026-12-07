package db

import (
	"testing"

	"github.com/yambrouter/yambrouter/internal/model"
)

// TestRestoreKeepsTheManagementKey 验证恢复后管理密钥仍在。
//
// 这条断言从存储层回读：恢复接口的响应可能回显请求而未真正写入。
func TestRestoreKeepsTheManagementKey(t *testing.T) {
	source, err := NewStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()

	provider := &model.Provider{
		ID: "p1", Name: "CPA", BaseURL: "http://127.0.0.1:8317",
		Driver: "cliproxy", APIKey: "sk-inference", ManagementKey: "mgmt-secret",
		Status: "active", Priority: 1,
	}
	if err := source.UpsertProvider(provider); err != nil {
		t.Fatal(err)
	}
	backup, err := source.Export(t.Context(), BackupOptions{IncludeSecrets: true})
	if err != nil {
		t.Fatal(err)
	}

	target, err := NewStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	if _, err := target.Restore(t.Context(), backup, RestoreOptions{Replace: true}); err != nil {
		t.Fatal(err)
	}
	restored, err := target.GetProvider("p1")
	if err != nil || restored == nil {
		t.Fatalf("provider not restored: %v", err)
	}
	if restored.ManagementKey != "mgmt-secret" {
		t.Errorf("management key = %q, want mgmt-secret", restored.ManagementKey)
	}
	if restored.APIKey != "sk-inference" {
		t.Errorf("api key = %q", restored.APIKey)
	}
}

// TestRestoreWithoutSecretsKeepsTheChannelUsable 验证脱敏备份恢复后渠道仍可用。
func TestRestoreWithoutSecretsKeepsTheChannelUsable(t *testing.T) {
	source, err := NewStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	if err := source.UpsertProvider(&model.Provider{
		ID: "p1", Name: "CPA", BaseURL: "http://127.0.0.1:8317",
		Driver: "cliproxy", APIKey: "sk-inference", ManagementKey: "mgmt-secret",
		Status: "active",
	}); err != nil {
		t.Fatal(err)
	}
	backup, err := source.Export(t.Context(), BackupOptions{})
	if err != nil {
		t.Fatal(err)
	}
	target, err := NewStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	if _, err := target.Restore(t.Context(), backup, RestoreOptions{Replace: true}); err != nil {
		t.Fatal(err)
	}
	restored, err := target.GetProvider("p1")
	if err != nil || restored == nil {
		t.Fatalf("provider not restored: %v", err)
	}
	if restored.ManagementKey != "" {
		t.Errorf("a secret-free backup must not restore a management key: %q", restored.ManagementKey)
	}
	// The channel itself is restored, so only the credential is missing.
	if restored.Name != "CPA" || restored.BaseURL != "http://127.0.0.1:8317" {
		t.Errorf("channel not restored: %+v", restored)
	}
}

// TestBackupCarriesTheChannelConfiguration 验证备份包含渠道配置。
func TestBackupCarriesTheChannelConfiguration(t *testing.T) {
	source, err := NewStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	if err := source.UpsertProvider(&model.Provider{
		ID: "p1", Name: "CPA", BaseURL: "http://127.0.0.1:8317",
		Driver: "cliproxy", Status: "active",
	}); err != nil {
		t.Fatal(err)
	}
	backup, err := source.Export(t.Context(), BackupOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(backup.Providers) != 1 {
		t.Fatalf("want 1 provider in the backup, got %d", len(backup.Providers))
	}
	if backup.Providers[0].Driver != "cliproxy" {
		t.Errorf("driver = %q", backup.Providers[0].Driver)
	}
}
