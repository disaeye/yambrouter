// Package config loads YambRouter configuration from a JSON file with
// environment-variable overrides and supports SIGHUP reload for hot values.
package config

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/signal"
	"runtime/debug"
	"sync/atomic"
	"syscall"

	"github.com/yambrouter/yambrouter/internal/adminauth"
	"github.com/yambrouter/yambrouter/internal/guardrail"
	"github.com/yambrouter/yambrouter/internal/prompt"
	"github.com/yambrouter/yambrouter/internal/responsecache"
)

// Config is the full runtime configuration.
type Config struct {
	Port       int    `json:"port"`
	DBPath     string `json:"db_path"`
	AdminToken string `json:"admin_token"`

	// MemoryLimitMB caps Go runtime memory (GOMEMLIMIT) when > 0.
	MemoryLimitMB int `json:"memory_limit_mb"`

	// LogRetentionHours prunes decision_logs older than this (0 = default 7d).
	LogRetentionHours int `json:"log_retention_hours"`

	// DefaultModel is used when a request omits the model field. It must name a
	// model one of the configured providers actually serves.
	DefaultModel string `json:"default_model"`

	// PluginDir is the directory scanned for channel-plugin manifests. Each
	// *.json file adds (or overrides) a channel type without recompiling the
	// binary. Empty disables directory loading.
	PluginDir string `json:"plugin_dir"`

	// PriceTablePath optionally overrides the built-in model price table.
	// Prices change often and vary by channel, so correcting one must not
	// require a rebuild. Empty means "use the built-ins".
	PriceTablePath string `json:"price_table_path"`

	// MediaPriceTablePath optionally overrides the generation price table.
	// Generation is billed per produced item rather than per token, so it
	// carries its own table. Empty means "no generation price is known".
	MediaPriceTablePath string `json:"media_price_table_path"`

	// MediaDir is where generated artifacts are stored. Empty means "beside
	// the database".
	MediaDir string `json:"media_dir"`

	// MediaMaxBytes caps the total size of the stored artifacts. Zero means
	// the built-in default of 2 GiB.
	MediaMaxBytes int64 `json:"media_max_bytes"`

	// GenerationTaskTTL bounds how long a generation task stays unfinished
	// before it is expired. Zero means the built-in default of 30 minutes.
	GenerationTaskTTL string `json:"generation_task_ttl"`

	// PromptRules are gateway-side prompt policies (system-prompt injection,
	// variable substitution) applied to matching requests before dispatch.
	PromptRules []prompt.Rule `json:"prompt_rules,omitempty"`

	// GuardrailRules are content policies inspected on requests and responses.
	// Empty means no filtering, which is the correct default.
	GuardrailRules []guardrail.Rule `json:"guardrail_rules,omitempty"`

	// CacheConfig enables the exact-match response cache. Disabled by default,
	// because a cache changes what a caller receives.
	CacheConfig responsecache.Config `json:"response_cache,omitempty"`
	// CacheSimilarity, when set, selects an opt-in approximate matching mode.
	// "exact" (default) never matches anything the operator did not ask for.
	CacheSimilarity string `json:"response_cache_similarity,omitempty"`

	// AdminTokens are named control-plane credentials with optional scopes and
	// TOTP second factors. When empty, AdminToken remains the single credential,
	// so existing deployments are unaffected.
	//
	// Each entry carries a pre-computed "hash" (SHA-256 of the secret) rather
	// than the secret itself, so a leaked config file does not hand over a
	// working credential. Mint one through POST /api/v1/admin/tokens.
	AdminTokens []adminauth.Token `json:"admin_tokens,omitempty"`
	// RequireAdminTOTP forces every admin token to carry a second factor,
	// refusing to start if one does not. A deployment under a compliance
	// requirement must not be able to run without it by accident.
	RequireAdminTOTP bool `json:"require_admin_totp,omitempty"`
}

// BuiltinDefaultModel is the fallback when configuration names none.
const BuiltinDefaultModel = "claude-3-7-sonnet-20250219"

// Default returns the built-in defaults.
func Default() Config {
	return Config{
		Port:              8899,
		DBPath:            "yambrouter.db",
		AdminToken:        "",
		MemoryLimitMB:     0,
		LogRetentionHours: 7 * 24,
		DefaultModel:      BuiltinDefaultModel,
		PluginDir:         "plugins",
		PriceTablePath:    "",
	}
}

// Load reads the config file (if given) over defaults, then applies
// environment overrides: YAMBROUTER_PORT, YAMBROUTER_DB,
// YAMBROUTER_ADMIN_TOKEN, YAMBROUTER_MEMORY_LIMIT_MB.
func Load(path string) (Config, error) {
	cfg := Default()

	if path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return cfg, fmt.Errorf("read config: %w", err)
		}
		if err := json.Unmarshal(data, &cfg); err != nil {
			return cfg, fmt.Errorf("parse config %s: %w", path, err)
		}
	}

	if v := os.Getenv("YAMBROUTER_PORT"); v != "" {
		var p int
		if _, err := fmt.Sscanf(v, "%d", &p); err == nil {
			cfg.Port = p
		}
	}
	if v := os.Getenv("YAMBROUTER_DB"); v != "" {
		cfg.DBPath = v
	}
	if v := os.Getenv("YAMBROUTER_ADMIN_TOKEN"); v != "" {
		cfg.AdminToken = v
	}
	if v := os.Getenv("YAMBROUTER_MEMORY_LIMIT_MB"); v != "" {
		var m int
		if _, err := fmt.Sscanf(v, "%d", &m); err == nil {
			cfg.MemoryLimitMB = m
		}
	}

	if cfg.Port <= 0 {
		cfg.Port = 8899
	}
	if cfg.DBPath == "" {
		cfg.DBPath = "yambrouter.db"
	}
	if cfg.DefaultModel == "" {
		cfg.DefaultModel = BuiltinDefaultModel
	}
	if v := os.Getenv("YAMBROUTER_DEFAULT_MODEL"); v != "" {
		cfg.DefaultModel = v
	}
	if v := os.Getenv("YAMBROUTER_PLUGIN_DIR"); v != "" {
		cfg.PluginDir = v
	}
	if v := os.Getenv("YAMBROUTER_PRICE_TABLE"); v != "" {
		cfg.PriceTablePath = v
	}
	if v := os.Getenv("YAMBROUTER_MEDIA_PRICE_TABLE"); v != "" {
		cfg.MediaPriceTablePath = v
	}
	if v := os.Getenv("YAMBROUTER_MEDIA_DIR"); v != "" {
		cfg.MediaDir = v
	}
	if v := os.Getenv("YAMBROUTER_MEDIA_MAX_BYTES"); v != "" {
		var n int64
		if _, err := fmt.Sscanf(v, "%d", &n); err == nil {
			cfg.MediaMaxBytes = n
		}
	}
	if v := os.Getenv("YAMBROUTER_GENERATION_TASK_TTL"); v != "" {
		cfg.GenerationTaskTTL = v
	}
	return cfg, nil
}

// ApplyMemoryLimit sets GOMEMLIMIT when configured. Must run before heavy
// allocations to be effective; safe to call at startup only.
func (c Config) ApplyMemoryLimit() {
	if c.MemoryLimitMB > 0 {
		limit := int64(c.MemoryLimitMB) << 20
		prev := debug.SetMemoryLimit(limit)
		log.Printf("[config] GOMEMLIMIT set to %d MB (was soft=%d)", c.MemoryLimitMB, prev>>20)
	}
}

var active atomic.Pointer[Config]

// SetActive installs the current config for reloadable reads.
func SetActive(c Config) {
	active.Store(&c)
}

// Active returns the latest config (post-SIGHUP values included).
func Active() Config {
	if c := active.Load(); c != nil {
		return *c
	}
	return Default()
}

// Reloadable values are applied immediately on SIGHUP.
type reloader struct {
	path     string
	onChange func(Config)
}

// StartReloadLoop handles SIGHUP by re-reading the config file and invoking
// onChange with the fresh values. Port/db path changes require a restart and
// are only logged. Runs until stop is closed.
func StartReloadLoop(path string, onChange func(Config)) (stop func()) {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGHUP)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-ch:
				cfg, err := Load(path)
				if err != nil {
					log.Printf("[config] reload failed: %v", err)
					continue
				}
				SetActive(cfg)
				log.Printf("[config] reloaded from %s", displayPath(path))
				if onChange != nil {
					onChange(cfg)
				}
			}
		}
	}()
	return func() {
		signal.Stop(ch)
		select {
		case ch <- syscall.SIGHUP: // unblock a pending receive if any
		default:
		}
		close(done)
		<-done
	}
}

func displayPath(p string) string {
	if p == "" {
		return "<defaults>"
	}
	return p
}
