package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/yambrouter/yambrouter/internal/adminauth"
	"github.com/yambrouter/yambrouter/internal/api"
	"github.com/yambrouter/yambrouter/internal/config"
	"github.com/yambrouter/yambrouter/internal/db"
	"github.com/yambrouter/yambrouter/internal/driver"
	"github.com/yambrouter/yambrouter/internal/gen"
	"github.com/yambrouter/yambrouter/internal/guardrail"
	"github.com/yambrouter/yambrouter/internal/llm/pipeline"
	"github.com/yambrouter/yambrouter/internal/metrics"
	"github.com/yambrouter/yambrouter/internal/mgmt"
	"github.com/yambrouter/yambrouter/internal/model"
	"github.com/yambrouter/yambrouter/internal/pricing"
	"github.com/yambrouter/yambrouter/internal/prompt"
	"github.com/yambrouter/yambrouter/internal/proxy"
	"github.com/yambrouter/yambrouter/internal/resilience"
	"github.com/yambrouter/yambrouter/internal/responsecache"
	"github.com/yambrouter/yambrouter/internal/router"
	"github.com/yambrouter/yambrouter/internal/session"
)

type Config struct {
	Port       int
	DBPath     string
	AdminToken string
	// AdminAuth holds named control-plane tokens with optional scopes and second
	// factors. When nil or empty, AdminToken (if set) is used as a single
	// legacy credential.
	AdminAuth         *adminauth.Store
	LogRetentionHours int
	// DefaultModel is used when a request omits the model field.
	DefaultModel string
	// ProbeInterval is the background health-probe period. Zero uses the
	// default; a negative value disables probing.
	ProbeInterval time.Duration
	// ProbeTimeout bounds a single health probe.
	ProbeTimeout time.Duration
	// PluginDir is scanned for channel-plugin manifests at startup. Empty
	// disables directory loading. Tests leave it empty so a stray manifest in
	// the working directory cannot change what a test observes.
	PluginDir string
	// PriceTablePath optionally overrides the built-in model price table.
	PriceTablePath string
	// MediaPriceTablePath optionally overrides the generation price table.
	MediaPriceTablePath string
	// MediaDir is where generated artifacts are written. Empty means "beside
	// the database".
	MediaDir string
	// MediaMaxBytes caps the total size of the stored artifacts. Zero means
	// the built-in default of 2 GiB.
	MediaMaxBytes int64
	// GenerationTaskTTL bounds how long a generation task stays unfinished
	// before it is expired. Zero means the built-in default of 30 minutes.
	GenerationTaskTTL time.Duration
	// PromptRules are gateway-side prompt policies applied to every matching
	// request before dispatch.
	PromptRules []prompt.Rule
	// GuardrailRules are content policies inspected on requests and responses.
	GuardrailRules []guardrail.Rule
	// CacheConfig enables the exact-match response cache.
	CacheConfig responsecache.Config
}

const (
	// DefaultProbeInterval is how often providers are health-probed.
	DefaultProbeInterval = 30 * time.Second
	// DefaultProbeTimeout bounds a single probe.
	DefaultProbeTimeout = 10 * time.Second
)

type Server struct {
	httpServer          *http.Server
	store               *db.Store
	proxyHandler        *proxy.Handler
	sessions            *session.Store
	retentionCancel     context.CancelFunc
	management          *mgmt.Manager
	generationScheduler *gen.Scheduler
}

func NewServer(cfg Config, webFS fs.FS) (*Server, error) {
	defaultModel := cfg.DefaultModel
	if defaultModel == "" {
		defaultModel = config.BuiltinDefaultModel
	}
	store, err := db.NewStore(cfg.DBPath)
	if err != nil {
		return nil, fmt.Errorf("failed to init database: %w", err)
	}

	// Install channel plugins before anything reads the registry. Manifests
	// let an operator add or retarget a channel type without rebuilding the
	// binary; a bad file is reported and skipped so one typo cannot take the
	// gateway down.
	if loaded, errs := driver.LoadManifests(cfg.PluginDir); len(loaded) > 0 || len(errs) > 0 {
		for _, spec := range loaded {
			log.Printf("[server] channel plugin %q loaded from %s", spec.ID, spec.Source)
		}
		for _, err := range errs {
			log.Printf("[server] channel plugin rejected: %v", err)
		}
	}

	// Release token reservations left by a process that died mid-request.
	// Without this, leaked reservations accumulate and eventually make a key
	// unusable even though its recorded usage is near zero.
	if _, err := store.ReconcileReservations(context.Background()); err != nil {
		log.Printf("[server] failed to reconcile token reservations: %v", err)
	}
	// A team budget is reserved the same way, and a leaked reservation there is
	// worse for the team: the project keeps rejecting its keys while every
	// member key shows almost no usage of its own.
	if _, err := store.ReconcileProjectReservations(context.Background()); err != nil {
		log.Printf("[server] failed to reconcile project reservations: %v", err)
	}
	sessions := session.NewStore(5 * time.Minute)
	cb := resilience.NewCircuitBreaker(3, 30*time.Second)
	dispatcher := router.NewDispatcher(store, sessions, cb)
	probeInterval := cfg.ProbeInterval
	if probeInterval == 0 {
		probeInterval = DefaultProbeInterval
	}
	probeTimeout := cfg.ProbeTimeout
	if probeTimeout == 0 {
		probeTimeout = DefaultProbeTimeout
	}

	// Build the price table before the handler so a malformed override file
	// fails startup loudly instead of silently reporting every request as
	// unpriced. A missing file is not an error: it means "use built-ins".
	prices, err := pricing.NewTableWithOverrides(cfg.PriceTablePath)
	if err != nil {
		return nil, fmt.Errorf("price table: %w", err)
	}
	if prices.Len() > 0 {
		log.Printf("[server] price table: %d entries (%s, as of %s)",
			prices.Len(), prices.Currency(), prices.AsOf())
	}

	// Feed the cost and latency routing strategies. Cost comes from the price
	// table and latency from the value the background prober stores on each
	// provider, so the "cost"/"latency" request strategies order on real
	// measurements rather than guesses. Both may legitimately be unavailable
	// (unpriced model, never-probed channel); the strategies then defer to the
	// weighted draw instead of treating missing data as zero.
	dispatcher.SetRoutingSignals(
		func(p model.Provider, m string) (float64, bool) {
			// Ranking channels by cost needs only a comparable scalar, and no
			// request-specific token counts exist at routing time. The sum of
			// the input and output rates ranks channels identically to the full
			// cost for any fixed token mix, and avoids inventing a mix.
			rates, ok := prices.Rates(m)
			if !ok {
				return 0, false
			}
			return rates.InputPerM + rates.OutputPerM, true
		},
		func(p model.Provider) int64 { return p.LastLatencyMs },
	)

	// Build the prompt-policy engine before the handler so a malformed rule
	// fails startup instead of silently shaping no request.
	promptRules := cfg.PromptRules
	promptEngine, promptErrs := prompt.New(promptRules)
	for _, e := range promptErrs {
		log.Printf("[server] prompt rule rejected: %v", e)
	}
	if n := len(promptEngine.Rules()); n > 0 {
		log.Printf("[server] prompt policy: %d rule(s) active", n)
	}

	// Content policy. Rules that fail validation are logged and skipped rather
	// than aborting startup: a bad regex must not take the gateway down, and the
	// log makes the omission visible.
	guardrailEngine, guardrailErrs := guardrail.New(cfg.GuardrailRules)
	for _, e := range guardrailErrs {
		log.Printf("[server] guardrail rule rejected: %v", e)
	}
	if n := len(guardrailEngine.Rules()); n > 0 {
		log.Printf("[server] content policy: %d rule(s) active", n)
	}

	// Response cache. Constructed unconditionally but inert unless enabled, so
	// wiring it costs nothing when the operator has not opted in.
	respCache := responsecache.New(cfg.CacheConfig)
	if respCache.Enabled() {
		st := respCache.Stats()
		log.Printf("[server] response cache: enabled (ttl=%s, max_entries=%d)",
			cfg.CacheConfig.TTL, st.MaxEntries)
	}

	proxyHandler := proxy.NewHandler(dispatcher, sessions, cb, store, proxy.Options{
		DefaultModel: defaultModel,
		Retry:        pipeline.DefaultRetryPolicy(),
		Prices:       prices,
		Prompts:      promptEngine,
		Guardrails:   guardrailEngine,
		Cache:        respCache,
	})
	proxyHandler.Transports().SetProxyResolver(store.ResolveProxyURL)
	driver.SetHTTPClientResolver(proxyHandler.Transports().ProbeClient)

	// Generation plane: image and video jobs are tracked as tasks so an
	// asynchronous job survives a restart and its artifact stays visible.
	//
	// The built-in table gives a fresh install real numbers instead of
	// 「未定价」; a media price file overrides any of its entries.
	mediaPrices := pricing.DefaultMediaTable()
	if cfg.MediaPriceTablePath != "" {
		if err := mediaPrices.LoadFile(cfg.MediaPriceTablePath); err != nil {
			return nil, fmt.Errorf("media price table: %w", err)
		}
	}
	mediaDir := cfg.MediaDir
	if mediaDir == "" {
		mediaDir = filepath.Join(filepath.Dir(cfg.DBPath), "media")
	}
	generationExecutor := gen.NewExecutor(gen.Options{
		Store:         store,
		Upstream:      gen.NewHTTPUpstream(),
		MediaDir:      mediaDir,
		MaxMediaBytes: cfg.MediaMaxBytes,
		TaskTTL:       cfg.GenerationTaskTTL,
	})
	proxyHandler.SetGenerationExecutor(generationExecutor)
	proxyHandler.SetMediaPrices(mediaPrices)
	proxyHandler.SetMediaDir(mediaDir)
	generationScheduler := gen.NewScheduler(generationExecutor, store.ListProviders)
	if probeInterval > 0 {
		// Probe in the background so a channel that fails between requests is
		// detected and, once it recovers, returned to the pool automatically.
		proxyHandler.StartProbing(context.Background(), probeInterval, probeTimeout)
	}
	adminHandler := api.NewAdminHandler(store, sessions, cb, dispatcher)
	adminHandler.SetHealthSource(proxyHandler.Health())
	adminHandler.SetModelHealth(proxyHandler.ModelHealth())
	adminHandler.SetModelProber(proxyHandler.ProbeModel)
	adminHandler.SetKeyLimits(proxyHandler.KeyLimits())
	adminHandler.SetSeries(proxyHandler.Series())
	adminHandler.SetTraces(proxyHandler.Traces())
	adminHandler.SetCache(proxyHandler.Cache())
	adminHandler.SetPrices(prices)
	adminHandler.SetMediaPrices(mediaPrices)
	adminHandler.SetActorResolver(AdminActor)
	adminHandler.SetScopeResolver(AdminScope)
	adminHandler.SetProbeTrigger(proxyHandler.ProbeNow)
	adminHandler.SetRetryPolicy(proxyHandler.RetryPolicy())
	adminHandler.SetTransports(proxyHandler.Transports())

	// Management plane: normalized upstream resources and the actions the
	// console triggers against them.
	management := mgmt.NewManager(mgmt.NewFetcher(), store.ListProviders)
	adminHandler.SetManagement(management)
	adminHandler.SetGenerationExecutor(generationExecutor)

	// An explicit AdminAuth wins; otherwise the legacy single AdminToken is
	// wrapped so every existing caller keeps working without knowing about
	// named tokens, scopes or second factors.
	adminAuth := cfg.AdminAuth
	if adminAuth == nil {
		adminAuth = adminauth.NewStore(cfg.AdminToken)
	}
	adminHandler.SetAdminAuth(adminAuth)
	// Record the plugin directory so the console can read, write and reload
	// manifests without a restart.
	driver.SetDir(cfg.PluginDir)
	adminHandler.SetPluginDir(cfg.PluginDir)

	mux := http.NewServeMux()

	// 0. Process health and readiness endpoints. These intentionally stay
	// outside the admin-authenticated /api/v1 namespace so orchestrators can
	// probe the process without receiving credentials.
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := store.Ping(ctx); err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "not_ready", "error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ready"})
	})

	// 1. Data Plane APIs. Every protocol family the gateway speaks has an
	// entry point, and each is independent of the protocol used upstream.
	mux.HandleFunc("POST /v1/messages", proxyHandler.HandleMessages)
	mux.HandleFunc("POST /v1/messages/count_tokens", proxyHandler.HandleCountTokens)
	mux.HandleFunc("POST /v1/chat/completions", proxyHandler.HandleChatCompletions)
	mux.HandleFunc("POST /v1/responses", proxyHandler.HandleResponses)
	// The WebSocket form of the Responses protocol. It is a separate route
	// rather than a transport swap because the pipeline's Transport interface
	// returns an *http.Response, which cannot represent a duplex connection.
	mux.HandleFunc("GET /v1/responses/ws", proxyHandler.HandleResponsesWS)
	mux.HandleFunc("POST /v1/embeddings", proxyHandler.HandleEmbeddings)
	mux.HandleFunc("POST /v1/images/generations", proxyHandler.HandleImageGeneration)
	mux.HandleFunc("POST /v1/images/edits", proxyHandler.HandleImageEdit)
	mux.HandleFunc("POST /v1/videos", proxyHandler.HandleVideoGeneration)
	mux.HandleFunc("POST /v1/videos/{id}/cancel", proxyHandler.HandleVideoTaskCancel)
	mux.HandleFunc("GET /v1/videos/{id}", proxyHandler.HandleVideoTaskStatus)
	mux.HandleFunc("GET /media/{dir}/{name}", proxyHandler.ServeMedia)
	mux.HandleFunc("POST /v1beta/models/{model}", proxyHandler.HandleGeminiGenerateContent)
	mux.HandleFunc("POST /v1/models/{model}", proxyHandler.HandleGeminiGenerateContent)
	mux.HandleFunc("GET /v1/models", adminHandler.AggregatedModels)
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		_, _ = w.Write([]byte(metrics.Render()))
	})

	// 2. Control Plane APIs (Admin REST)
	mux.HandleFunc("GET /api/v1/overview", adminHandler.GetOverview)
	mux.HandleFunc("GET /api/v1/overview/series", adminHandler.GetOverviewSeries)
	mux.HandleFunc("GET /api/v1/logs", adminHandler.ListDecisionLogs)
	mux.HandleFunc("GET /api/v1/logs/export", adminHandler.ExportDecisionLogs)
	mux.HandleFunc("GET /api/v1/drivers", adminHandler.ListDriverSpecs)
	// Channel plugin management. Reads are open to any admin token; writes are
	// rejected for a read-only token by the scope check in the middleware.
	mux.HandleFunc("GET /api/v1/plugins", adminHandler.ListPlugins)
	mux.HandleFunc("GET /api/v1/plugins/", adminHandler.GetPlugin)
	mux.HandleFunc("POST /api/v1/plugins", adminHandler.SavePlugin)
	mux.HandleFunc("POST /api/v1/plugins/validate", adminHandler.ValidatePlugin)
	mux.HandleFunc("POST /api/v1/plugins/reload", adminHandler.ReloadPlugins)
	mux.HandleFunc("DELETE /api/v1/plugins/", adminHandler.DeletePlugin)
	mux.HandleFunc("GET /api/v1/providers/{id}/detail", adminHandler.GetChannelDetail)
	mux.HandleFunc("GET /api/v1/providers", adminHandler.ListProviders)
	mux.HandleFunc("POST /api/v1/providers", adminHandler.SaveProvider)
	mux.HandleFunc("POST /api/v1/providers/import", adminHandler.ImportProviders)
	mux.HandleFunc("POST /api/v1/providers/live-fetch", adminHandler.LiveFetchProviders)
	mux.HandleFunc("POST /api/v1/providers/bulk-save", adminHandler.BulkSaveProviders)
	mux.HandleFunc("POST /api/v1/providers/batch-delete", adminHandler.BatchDeleteProviders)
	mux.HandleFunc("POST /api/v1/providers/batch-status", adminHandler.BatchUpdateProviderStatus)
	mux.HandleFunc("POST /api/v1/providers/ping-all", adminHandler.PingAllProviders)
	mux.HandleFunc("POST /api/v1/providers/quota/refresh-all", adminHandler.RefreshAllQuotas)
	mux.HandleFunc("POST /api/v1/providers/{id}/quota/calibrate", adminHandler.CalibrateProviderQuota)
	mux.HandleFunc("DELETE /api/v1/providers/", adminHandler.DeleteProvider)
	mux.HandleFunc("POST /api/v1/providers/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/ping") || strings.HasSuffix(r.URL.Path, "/test") {
			adminHandler.PingProvider(w, r)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/quota") {
			adminHandler.FetchProviderQuota(w, r)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/models") {
			adminHandler.FetchProviderModels(w, r)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/fetch-models") {
			adminHandler.FetchProviderModels(w, r)
			return
		}
		adminHandler.TestProvider(w, r)
	})
	mux.HandleFunc("GET /api/v1/providers/export", adminHandler.ExportProviders)
	mux.HandleFunc("GET /api/v1/proxies", adminHandler.ListProxies)
	mux.HandleFunc("POST /api/v1/proxies", adminHandler.SaveProxy)
	mux.HandleFunc("POST /api/v1/proxies/test", adminHandler.TestProxyURL)
	mux.HandleFunc("POST /api/v1/proxies/{id}/test", adminHandler.TestProxy)
	mux.HandleFunc("POST /api/v1/proxies/{id}/bind", adminHandler.BindProxyProviders)
	mux.HandleFunc("DELETE /api/v1/proxies/{id}", adminHandler.DeleteProxy)
	mux.HandleFunc("GET /api/v1/routes", adminHandler.ListRouteRules)
	mux.HandleFunc("POST /api/v1/routes", adminHandler.SaveRouteRule)
	mux.HandleFunc("DELETE /api/v1/routes/", adminHandler.DeleteRouteRule)

	mux.HandleFunc("GET /api/v1/keys", adminHandler.ListApiKeys)
	mux.HandleFunc("POST /api/v1/keys", adminHandler.CreateApiKey)
	// The chat playground runs on a well-known gateway key; the console asks
	// for it here instead of making the operator create and paste one.
	mux.HandleFunc("POST /api/v1/playground/key", adminHandler.EnsurePlaygroundKey)
	mux.HandleFunc("PUT /api/v1/keys/", adminHandler.UpdateApiKey)
	mux.HandleFunc("DELETE /api/v1/keys/", adminHandler.DeleteApiKey)

	mux.HandleFunc("POST /api/v1/simulate", adminHandler.SimulateRoute)
	mux.HandleFunc("POST /api/v1/routes/simulate", adminHandler.SimulateRoute)
	// Replay compares a logged decision against the current configuration.
	mux.HandleFunc("POST /api/v1/logs/replay", adminHandler.ReplayDecision)
	mux.HandleFunc("GET /api/v1/backup", adminHandler.ExportBackup)
	mux.HandleFunc("POST /api/v1/restore", adminHandler.ImportBackup)
	mux.HandleFunc("GET /api/v1/metrics", adminHandler.GetMetrics)
	mux.HandleFunc("GET /api/v1/key-limits", adminHandler.GetKeyLimits)
	// Tracing: recent spans, per-trace waterfall, aggregate summary, and a
	// runtime switch so tracing can be turned off without a restart.
	mux.HandleFunc("GET /api/v1/traces", adminHandler.GetTraces)
	mux.HandleFunc("GET /api/v1/traces/summary", adminHandler.GetTraceSummary)
	// Admin access management (tokens, second factors).
	mux.HandleFunc("GET /api/v1/admin/tokens", adminHandler.ListAdminTokens)
	mux.HandleFunc("POST /api/v1/admin/tokens", adminHandler.CreateAdminToken)
	mux.HandleFunc("DELETE /api/v1/admin/tokens/", adminHandler.RevokeAdminToken)
	mux.HandleFunc("GET /api/v1/admin/actor", adminHandler.WhoAmI)
	// Response cache control and statistics.
	// Cost reporting and price-table management.
	mux.HandleFunc("GET /api/v1/cost", adminHandler.GetCostReport)
	mux.HandleFunc("POST /api/v1/prices", adminHandler.UpsertPrice)
	mux.HandleFunc("DELETE /api/v1/prices/", adminHandler.DeletePrice)
	mux.HandleFunc("GET /api/v1/media-prices", adminHandler.GetMediaPrices)
	mux.HandleFunc("POST /api/v1/media-prices", adminHandler.UpsertMediaPrice)
	mux.HandleFunc("DELETE /api/v1/media-prices/", adminHandler.DeleteMediaPrice)

	mux.HandleFunc("GET /api/v1/response-cache", adminHandler.GetCacheStats)
	mux.HandleFunc("POST /api/v1/response-cache/enabled", adminHandler.SetCacheEnabled)
	mux.HandleFunc("POST /api/v1/response-cache/purge", adminHandler.PurgeCache)
	mux.HandleFunc("POST /api/v1/response-cache/reset", adminHandler.ResetCache)
	mux.HandleFunc("POST /api/v1/traces/enabled", adminHandler.SetTraceEnabled)
	// Projects group keys under a shared budget.
	mux.HandleFunc("GET /api/v1/projects", adminHandler.ListProjects)
	mux.HandleFunc("GET /api/v1/projects/{id}/series", adminHandler.GetProjectSeries)
	mux.HandleFunc("GET /api/v1/projects/", adminHandler.GetProject)
	mux.HandleFunc("POST /api/v1/projects", adminHandler.SaveProject)
	mux.HandleFunc("POST /api/v1/projects/assign-keys", adminHandler.AssignProjectKeys)
	mux.HandleFunc("PUT /api/v1/projects", adminHandler.SaveProject)
	mux.HandleFunc("PUT /api/v1/projects/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(strings.TrimRight(r.URL.Path, "/"), "/reset-usage") {
			adminHandler.ResetProjectUsage(w, r)
			return
		}
		adminHandler.SaveProject(w, r)
	})
	mux.HandleFunc("DELETE /api/v1/projects/", adminHandler.DeleteProject)
	mux.HandleFunc("GET /api/v1/health/providers", adminHandler.GetProviderHealth)
	mux.HandleFunc("POST /api/v1/health/probe", adminHandler.ProbeProvidersNow)
	mux.HandleFunc("GET /api/v1/health/models", adminHandler.GetModelHealth)
	mux.HandleFunc("POST /api/v1/health/probe-models", adminHandler.ProbeModels)
	mux.HandleFunc("GET /api/v1/workbench", adminHandler.GetWorkbench)
	mux.HandleFunc("GET /api/v1/media/models", adminHandler.GetMediaModels)
	mux.HandleFunc("GET /api/v1/media", proxyHandler.ListGenerationTasks)
	mux.HandleFunc("POST /api/v1/media", adminHandler.SubmitGenerationTask)
	mux.HandleFunc("GET /api/v1/media/stats", proxyHandler.GenerationStats)
	mux.HandleFunc("GET /api/v1/media/{id}", proxyHandler.GetGenerationTask)
	mux.HandleFunc("POST /api/v1/media/{id}/cancel", proxyHandler.CancelGenerationTask)
	mux.HandleFunc("POST /api/v1/media/{id}/retry", proxyHandler.RetryGenerationTask)
	mux.HandleFunc("POST /api/v1/media/{id}/refresh", proxyHandler.RefreshGenerationTask)
	mux.HandleFunc("GET /api/v1/management/actions", adminHandler.ListManagementActions)
	mux.HandleFunc("GET /api/v1/providers/{id}/resources/{rid}", adminHandler.ListProviderResources)
	mux.HandleFunc("POST /api/v1/providers/{id}/resources/{rid}/refresh", adminHandler.RefreshProviderResource)
	mux.HandleFunc("POST /api/v1/providers/{id}/actions/{aid}", adminHandler.RunProviderAction)
	mux.HandleFunc("GET /api/v1/circuit-breakers", adminHandler.GetCircuitBreakers)
	mux.HandleFunc("POST /api/v1/circuit-breakers/reset", adminHandler.ResetCircuitBreakers)
	mux.HandleFunc("POST /api/v1/circuit-breakers/", adminHandler.ResetSingleCircuitBreaker)
	// 3. Web UI Static Files
	if webFS != nil {
		fileServer := http.FileServer(http.FS(webFS))
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			// API and metrics paths must never fall through to the SPA. An
			// unmatched API route used to return a bare 200 OK with an empty
			// body here, so a client calling a wrong method or path saw success
			// while nothing happened. Answering 404 makes the mistake visible.
			if isReservedPath(r.URL.Path) {
				http.NotFound(w, r)
				return
			}
			// Single Page Application Fallback
			path := strings.TrimPrefix(r.URL.Path, "/")
			if path == "" {
				path = "index.html"
			}
			f, err := webFS.Open(path)
			if err != nil {
				// Fallback to index.html for SPA client-side routing
				r.URL.Path = "/"
			} else {
				_ = f.Close()
			}
			fileServer.ServeHTTP(w, r)
		})
	}

	// Global CORS and Admin Auth Middleware
	handler := corsMiddleware(adminAuthMiddleware(adminAuth, mux))
	retentionCtx, retentionCancel := context.WithCancel(context.Background())
	srv := &Server{
		httpServer: &http.Server{
			Addr:              fmt.Sprintf(":%d", cfg.Port),
			Handler:           handler,
			ReadTimeout:       30 * time.Second,
			ReadHeaderTimeout: 15 * time.Second,
			WriteTimeout:      6 * time.Minute,
			IdleTimeout:       60 * time.Second,
			MaxHeaderBytes:    1 << 20,
		},
		store:               store,
		proxyHandler:        proxyHandler,
		management:          management,
		generationScheduler: generationScheduler,
		sessions:            sessions,
		retentionCancel:     retentionCancel,
	}
	store.StartRetentionLoop(retentionCtx, time.Duration(cfg.LogRetentionHours)*time.Hour, time.Hour)
	// Safety net for requests that outlive any plausible upstream timeout.
	store.StartReservationReaper(retentionCtx, 30*time.Minute, 5*time.Minute)
	// The same safety net for shared team budgets, which are reserved
	// independently of the per-key quota.
	store.StartProjectReservationReaper(retentionCtx, 30*time.Minute, 5*time.Minute)
	// The management plane refreshes upstream resources in the background.
	management.Start(retentionCtx)
	// The generation scheduler resumes unfinished asynchronous jobs.
	generationScheduler.Start(retentionCtx)
	return srv, nil
}

func (s *Server) Start() error {
	log.Printf("[YambRouter] Running on http://localhost%s (Data Plane + Web Dashboard)", s.httpServer.Addr)
	return s.httpServer.ListenAndServe()
}

func (s *Server) Shutdown(ctx context.Context) error {
	// Drain in-flight HTTP requests before closing the asynchronous audit-log
	// worker and database. The handler close is idempotent and also protects
	// against late requests attempting to enqueue after shutdown starts.
	httpErr := s.httpServer.Shutdown(ctx)
	if s.retentionCancel != nil {
		s.retentionCancel()
	}
	logErr := error(nil)
	if s.proxyHandler != nil {
		logErr = s.proxyHandler.Close(ctx)
	}
	if s.sessions != nil {
		s.sessions.Close()
	}
	if s.management != nil {
		s.management.Stop()
	}
	if s.generationScheduler != nil {
		s.generationScheduler.Stop()
	}
	storeErr := s.store.Close()
	return errors.Join(httpErr, logErr, storeErr)
}
func (s *Server) Handler() http.Handler {
	return s.httpServer.Handler
}

// isReservedPath reports whether a path belongs to the API surface rather than
// the single-page app. Such paths must never be served index.html: a client
// that mistypes a route would otherwise receive HTML with status 200 and fail
// while parsing the response instead of seeing a clear 404.
func isReservedPath(p string) bool {
	switch p {
	case "/healthz", "/readyz", "/metrics":
		return true
	}
	return strings.HasPrefix(p, "/v1/") ||
		strings.HasPrefix(p, "/v1beta/") ||
		strings.HasPrefix(p, "/api/")
}

// corsMiddleware restricts cross-origin access to the control plane.
//
// The console is served from the same origin as the API, so it never needs
// CORS. A wildcard origin would let any page the operator visits issue
// authenticated requests against a gateway that runs on their machine, so
// additional origins must be listed explicitly.
func corsMiddleware(next http.Handler) http.Handler {
	allowed := corsOrigins()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if origin := r.Header.Get("Origin"); origin != "" && originAllowed(origin, allowed) {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "*")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusOK)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// corsOrigins reads the explicitly allowed origins from the environment.
//
// An empty list means the API answers same-origin requests only.
func corsOrigins() []string {
	raw := os.Getenv("YAMBROUTER_CORS_ORIGINS")
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// originAllowed reports whether an origin may call the control plane.
func originAllowed(origin string, allowed []string) bool {
	for _, candidate := range allowed {
		if candidate == "*" || strings.EqualFold(candidate, origin) {
			return true
		}
	}
	return false
}

// adminAuthMiddleware authenticates the control plane.
//
// It replaces a single-token comparison with named tokens, optional scopes and an
// optional TOTP second factor. The scope check is what makes a read-only token
// meaningful: without it a monitoring integration would hold full control.
func adminAuthMiddleware(auth *adminauth.Store, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/v1/") {
			next.ServeHTTP(w, r)
			return
		}
		if auth == nil || !auth.HasTokens() {
			// Documented default: with no credential configured the control
			// plane is open. That is only safe on a trusted network, so it is
			// said plainly in the docs rather than left implicit.
			next.ServeHTTP(w, r)
			return
		}

		// Accepted from a header or a query parameter, matching the previous
		// behaviour so existing clients keep working.
		secret := r.Header.Get("X-Admin-Token")
		if secret == "" {
			secret = r.URL.Query().Get("token")
		}
		if secret == "" {
			auth := r.Header.Get("Authorization")
			if strings.HasPrefix(auth, "Bearer ") {
				secret = strings.TrimPrefix(auth, "Bearer ")
			} else {
				secret = auth
			}
		}
		code := r.Header.Get("X-Admin-TOTP")
		if code == "" {
			code = r.URL.Query().Get("totp")
		}

		res := auth.Authenticate(secret, code)
		if !res.OK {
			w.Header().Set("Content-Type", "application/json")
			if res.NeedsSecondFactor {
				// 401 with a distinct code so a UI can prompt for the code
				// rather than reporting bad credentials.
				w.WriteHeader(http.StatusUnauthorized)
				log.Printf("[auth] second factor required for admin token %q", res.Name)
				fmt.Fprint(w, `{"error":"second factor required","code":"totp_required"}`)
				return
			}
			w.WriteHeader(http.StatusUnauthorized)
			// The reason is logged, not returned: it would help an attacker.
			log.Printf("[auth] control-plane request rejected: %s", res.Reason)
			fmt.Fprint(w, `{"error":"unauthorized"}`)
			return
		}

		// A read-only token may read but not change anything.
		mutating := r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions
		if !adminauth.Allows(res.Scope, mutating) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			log.Printf("[auth] token %q (scope %s) attempted %s %s", res.Name, res.Scope, r.Method, r.URL.Path)
			fmt.Fprint(w, `{"error":"insufficient scope","code":"readonly"}`)
			return
		}

		// Surface the actor and its scope so handlers can attribute changes and
		// report which credential a tool is actually using.
		ctx := WithAdminActor(r.Context(), res.Name)
		ctx = WithAdminScope(ctx, string(res.Scope))
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}
