package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/yambrouter/yambrouter/internal/adminauth"
	"github.com/yambrouter/yambrouter/internal/config"
	"github.com/yambrouter/yambrouter/internal/server"
	"github.com/yambrouter/yambrouter/web"
)

func main() {
	cfgPath := flag.String("config", "", "Config file path (JSON); SIGHUP reloads it")
	port := flag.Int("port", 0, "Port to listen on (overrides config/env)")
	dbPath := flag.String("db", "", "SQLite database path (overrides config/env)")
	adminToken := flag.String("admin-token", "", "Admin API authentication token (or set YAMBROUTER_ADMIN_TOKEN)")
	memLimit := flag.Int("mem-limit", 0, "Soft Go memory limit in MB (sets GOMEMLIMIT; 0 = unlimited)")
	flag.Parse()

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		log.Fatalf("Failed to load config: %v", err)
	}

	// CLI flags take precedence over config file / env
	if *port != 0 {
		cfg.Port = *port
	}
	if *dbPath != "" {
		cfg.DBPath = *dbPath
	}
	if *adminToken != "" {
		cfg.AdminToken = *adminToken
	}
	if *memLimit != 0 {
		cfg.MemoryLimitMB = *memLimit
	}

	cfg.ApplyMemoryLimit()
	config.SetActive(cfg)

	log.Printf("Starting YambRouter on :%d (db: %s)...", cfg.Port, cfg.DBPath)

	// Assemble control-plane authentication. The legacy single token is used as
	// a fallback so a deployment that has not migrated keeps working untouched.
	adminAuth := adminauth.NewStore(cfg.AdminToken)
	for i := range cfg.AdminTokens {
		tok := cfg.AdminTokens[i]
		if cfg.RequireAdminTOTP && tok.TOTPSecret == "" && !tok.Disabled {
			log.Fatalf("admin token %q has no second factor but require_admin_totp is set", tok.Name)
		}
		if err := adminAuth.AddToken(tok); err != nil {
			log.Fatalf("invalid admin token %q: %v", tok.Name, err)
		}
	}
	if n := len(adminAuth.Tokens()); n > 0 {
		log.Printf("[auth] control plane: %d named admin token(s) configured", n)
	}

	// The task lifetime is a duration string such as "45m"; an unparsable
	// value is a configuration mistake worth stopping for.
	var taskTTL time.Duration
	if cfg.GenerationTaskTTL != "" {
		parsed, err := time.ParseDuration(cfg.GenerationTaskTTL)
		if err != nil {
			log.Fatalf("invalid generation_task_ttl %q: %v", cfg.GenerationTaskTTL, err)
		}
		taskTTL = parsed
	}

	srvCfg := server.Config{
		Port:                cfg.Port,
		DBPath:              cfg.DBPath,
		AdminToken:          cfg.AdminToken,
		AdminAuth:           adminAuth,
		LogRetentionHours:   cfg.LogRetentionHours,
		DefaultModel:        cfg.DefaultModel,
		PluginDir:           cfg.PluginDir,
		PriceTablePath:      cfg.PriceTablePath,
		MediaPriceTablePath: cfg.MediaPriceTablePath,
		MediaDir:            cfg.MediaDir,
		MediaMaxBytes:       cfg.MediaMaxBytes,
		GenerationTaskTTL:   taskTTL,
		PromptRules:         cfg.PromptRules,
		GuardrailRules:      cfg.GuardrailRules,
		CacheConfig:         cfg.CacheConfig,
	}

	srv, err := server.NewServer(srvCfg, web.FS())
	if err != nil {
		log.Fatalf("Failed to initialize server: %v", err)
	}

	go func() {
		if err := srv.Start(); err != nil {
			log.Printf("Server stopped: %v", err)
		}
	}()

	fmt.Printf("\n🚀 YambRouter is running!\n")
	fmt.Printf("👉 Web Dashboard: http://localhost:%d\n", cfg.Port)
	fmt.Printf("👉 Claude Code Endpoint: http://localhost:%d/v1/messages\n", cfg.Port)
	fmt.Printf("👉 OpenAI Endpoint: http://localhost:%d/v1/chat/completions\n", cfg.Port)
	fmt.Printf("👉 Metrics: http://localhost:%d/metrics\n\n", cfg.Port)

	// SIGHUP reloads the config file (admin token refreshes live; port/db need restart)
	stopReload := config.StartReloadLoop(*cfgPath, func(newCfg config.Config) {
		if newCfg.AdminToken != cfg.AdminToken {
			log.Printf("[config] admin token updated live")
		}
		if newCfg.Port != cfg.Port || newCfg.DBPath != cfg.DBPath {
			log.Printf("[config] port/db_path changes require a restart to take effect")
		}
	})
	defer stopReload()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
}
