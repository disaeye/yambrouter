package config

import (
	"os"
	"path/filepath"
	"testing"
)

// TestDefaultsIncludeAModel verifies the gateway always has a usable default
// model rather than an empty string that would fail every request.
func TestDefaultsIncludeAModel(t *testing.T) {
	cfg := Default()
	if cfg.DefaultModel == "" {
		t.Fatal("default config must name a default model")
	}
	if cfg.Port != 8899 {
		t.Errorf("port: %d", cfg.Port)
	}
	if cfg.LogRetentionHours <= 0 {
		t.Errorf("retention: %d", cfg.LogRetentionHours)
	}
}

// TestDefaultModelComesFromFile verifies the default model is configurable,
// since three copies of the literal used to live in different packages.
func TestDefaultModelComesFromFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(`{"default_model":"my-model","port":9999}`), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DefaultModel != "my-model" {
		t.Fatalf("default_model not read from config: %q", cfg.DefaultModel)
	}
	if cfg.Port != 9999 {
		t.Fatalf("port not read from config: %d", cfg.Port)
	}
}

// TestEnvironmentOverrides covers the env precedence.
func TestEnvironmentOverrides(t *testing.T) {
	t.Setenv("YAMBROUTER_DEFAULT_MODEL", "env-model")
	t.Setenv("YAMBROUTER_PORT", "7777")

	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DefaultModel != "env-model" {
		t.Fatalf("default_model from env: %q", cfg.DefaultModel)
	}
	if cfg.Port != 7777 {
		t.Fatalf("port from env: %d", cfg.Port)
	}
}

// TestGenerationLimitsAreConfigurable 验证产物容量与任务时限可配。
//
// 产物目录会无界增长，任务会永远轮询；这两个上限必须由操作者决定，
// 而不是只能改代码。
func TestGenerationLimitsAreConfigurable(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	blob := `{"media_dir":"/var/yamb/media","media_max_bytes":1048576,"generation_task_ttl":"45m"}`
	if err := os.WriteFile(path, []byte(blob), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MediaDir != "/var/yamb/media" {
		t.Errorf("media_dir = %q", cfg.MediaDir)
	}
	if cfg.MediaMaxBytes != 1048576 {
		t.Errorf("media_max_bytes = %d", cfg.MediaMaxBytes)
	}
	if cfg.GenerationTaskTTL != "45m" {
		t.Errorf("generation_task_ttl = %q", cfg.GenerationTaskTTL)
	}
}

// TestGenerationLimitsComeFromEnv 验证环境变量也能配这两个上限。
func TestGenerationLimitsComeFromEnv(t *testing.T) {
	t.Setenv("YAMBROUTER_MEDIA_DIR", "/tmp/yamb-media")
	t.Setenv("YAMBROUTER_MEDIA_MAX_BYTES", "2048")
	t.Setenv("YAMBROUTER_GENERATION_TASK_TTL", "10m")

	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MediaDir != "/tmp/yamb-media" {
		t.Errorf("media_dir = %q", cfg.MediaDir)
	}
	if cfg.MediaMaxBytes != 2048 {
		t.Errorf("media_max_bytes = %d", cfg.MediaMaxBytes)
	}
	if cfg.GenerationTaskTTL != "10m" {
		t.Errorf("generation_task_ttl = %q", cfg.GenerationTaskTTL)
	}
}

// TestMissingDefaultModelFallsBack keeps a config that omits the field usable.
func TestMissingDefaultModelFallsBack(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(`{"port":8080}`), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DefaultModel != BuiltinDefaultModel {
		t.Fatalf("expected the built-in fallback, got %q", cfg.DefaultModel)
	}
}

// TestActiveReturnsLatest covers the reload accessor.
func TestActiveReturnsLatest(t *testing.T) {
	SetActive(Config{Port: 1111, DefaultModel: "a"})
	if got := Active(); got.Port != 1111 || got.DefaultModel != "a" {
		t.Fatalf("Active: %+v", got)
	}
	SetActive(Config{Port: 2222, DefaultModel: "b"})
	if got := Active(); got.Port != 2222 || got.DefaultModel != "b" {
		t.Fatalf("Active after update: %+v", got)
	}
}

// TestInvalidConfigFileIsReported avoids silently starting with defaults when
// the operator's file is malformed.
func TestInvalidConfigFileIsReported(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(`{not json`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("a malformed config file must be reported")
	}
}
