package model

import (
	"strings"
	"time"
)

// WireProtocol defines the transport wire protocol for upstream communication.
type WireProtocol = string

const (
	ProtoAnthropic WireProtocol = "anthropic" // Anthropic /v1/messages
	ProtoOpenAI    WireProtocol = "openai"    // OpenAI /v1/chat/completions
	ProtoGemini    WireProtocol = "gemini"    // Google Gemini REST (reserved)
)

// ProviderDriver represents the vendor/source management driver.
type ProviderDriver = string

const (
	DriverDeepSeek    ProviderDriver = "deepseek"    // DeepSeek official (/user/balance)
	DriverOpenRouter  ProviderDriver = "openrouter"  // OpenRouter (/api/v1/credits)
	DriverNewAPI      ProviderDriver = "new_api"     // New-API / One-API (/api/token/key_info)
	DriverAnyRouter   ProviderDriver = "anyrouter"   // AnyRouter Claude / Codex relay
	DriverGLM         ProviderDriver = "glm"         // Zhipu GLM TokenPlan
	DriverMiniMax     ProviderDriver = "minimax"     // MiniMax TokenPlan
	DriverAxonHub     ProviderDriver = "axonhub"     // AxonHub agent gateway
	DriverAntigravity ProviderDriver = "antigravity" // Antigravity manager
	DriverWorkBuddy   ProviderDriver = "workbuddy"   // WorkBuddy enterprise reverse proxy
	DriverCliProxy    ProviderDriver = "cliproxy"    // CliProxyAPI local tool
	DriverGrok2API    ProviderDriver = "grok2api"    // Grok2API bridge
	DriverOpenCodeGO  ProviderDriver = "opencodego"  // OpenCodeGO coding pool
	DriverGeneric     ProviderDriver = "generic"     // Generic OpenAI/Anthropic gateway
)

// QuotaType indicates the measurement unit of a provider's quota.
type QuotaType = string

const (
	QuotaTypeCurrency  QuotaType = "currency"  // Fiat balance (CNY/USD)
	QuotaTypeTokens    QuotaType = "tokens"    // Token count (TokenPlan package)
	QuotaTypePoints    QuotaType = "points"    // Platform points / credits
	QuotaTypeUnlimited QuotaType = "unlimited" // Unlimited / self-hosted proxy
)

// QuotaMode describes how a channel's allowance behaves.
//
// It is a separate dimension from the category: the same self-hosted relay can
// run on a pay-as-you-go balance, on a subscription package, or with no
// limit at all, and the gateway behaves differently in each case.
type QuotaMode = string

const (
	// QuotaModePayg is a pay-as-you-go balance: the allowance shrinks with use
	// and does not come back. An exhausted channel must stop being selected.
	QuotaModePayg QuotaMode = "payg"
	// QuotaModePlan is a subscription or package plan: the allowance is
	// restored on a period. An exhausted channel is skipped until the period
	// rolls over, then it becomes usable again on its own.
	QuotaModePlan QuotaMode = "plan"
	// QuotaModeUnlimited means the gateway cannot or must not judge the
	// allowance, so an upstream error never removes the channel from rotation.
	QuotaModeUnlimited QuotaMode = "unlimited"
)

// ValidQuotaModes is the set of allowance behaviours.
var ValidQuotaModes = []QuotaMode{QuotaModePayg, QuotaModePlan, QuotaModeUnlimited}

// IsValidQuotaMode reports whether a mode is known.
func IsValidQuotaMode(mode QuotaMode) bool {
	for _, m := range ValidQuotaModes {
		if m == mode {
			return true
		}
	}
	return false
}

// ProviderQuota encapsulates real-time or cached quota information.
type ProviderQuota struct {
	Type             QuotaType  `json:"type"`                         // "currency" | "tokens" | "points" | "unlimited"
	Currency         string     `json:"currency,omitempty"`           // "CNY", "USD", etc.
	Total            float64    `json:"total"`                        // Total quota / monthly allowance
	Remaining        float64    `json:"remaining"`                    // Remaining balance / tokens
	Used             float64    `json:"used"`                         // Used amount
	UsagePercent     float64    `json:"usage_percent"`                // 0.0 - 100.0%
	IsDepleted       bool       `json:"is_depleted"`                  // Whether depleted/arrears
	ResetAt          *time.Time `json:"reset_at,omitempty"`           // Package renewal / reset date
	ExpiresAt        *time.Time `json:"expires_at,omitempty"`         // Expiration date
	LastCheckedAt    time.Time  `json:"last_checked_at"`              // Last query timestamp
	ErrorMessage     string     `json:"error_message,omitempty"`      // Last query error if any
	WindowUsed       float64    `json:"window_used,omitempty"`        // Usage accumulated in the active local window
	WindowLimit      float64    `json:"window_limit,omitempty"`       // Window allowance limit
	WindowMetric     string     `json:"window_metric,omitempty"`      // "requests" | "tokens" | "cost_usd" | "points"
	WindowKind       string     `json:"window_kind,omitempty"`        // "rolling_5h" | "daily" | "weekly" | "monthly" | "custom"
	WindowStartedAt  *time.Time `json:"window_started_at,omitempty"`  // Active window start timestamp
	CalibratedAt     *time.Time `json:"calibrated_at,omitempty"`      // Last manual/upstream calibration time
	CalibratedSource string     `json:"calibrated_source,omitempty"`  // "upstream" | "manual" | "local"
}

// QuotaWindowConfig configures a periodic usage window tracked by the gateway
// for plans or relays that lack a public balance endpoint or reset cyclically.
type QuotaWindowConfig struct {
	Enabled       bool    `json:"enabled"`
	Kind          string  `json:"kind"`                     // "rolling_5h" | "daily" | "weekly" | "monthly" | "custom"
	PeriodSeconds int64   `json:"period_seconds,omitempty"` // used when Kind == "custom"
	Metric        string  `json:"metric"`                   // "requests" | "tokens" | "cost_usd" | "points"
	Limit         float64 `json:"limit"`                    // window limit (0 = observe only)
	Currency      string  `json:"currency,omitempty"`       // optional currency label when Metric == "cost_usd"
}

// ProviderMeta defines strongly-typed, structured metadata for upstream providers.
type ProviderMeta struct {
	GroupTag            string            `json:"group_tag,omitempty"`             // e.g. "fast", "cheap", "backup"
	Tags                []string          `json:"tags,omitempty"`                  // tags/labels for categorization
	CustomHeaders       map[string]string `json:"custom_headers,omitempty"`        // extra headers sent to upstream
	ModelRedirects      map[string]string `json:"model_redirects,omitempty"`       // model alias rewriting map
	ProxyID             string            `json:"proxy_id,omitempty"`              // reference to a managed ProxyNode in the proxy pool
	ProxyURL            string            `json:"proxy_url,omitempty"`             // dedicated HTTP/SOCKS5 proxy
	DisableSessionReuse bool              `json:"disable_session_reuse,omitempty"` // disable session sticky affinity
	PreserveClientIP    bool              `json:"preserve_client_ip,omitempty"`    // forward X-Forwarded-For / X-Real-IP
	CostMultiplier      float64           `json:"cost_multiplier,omitempty"`       // billing cost multiplier (default 1.0)
	Protocols           []string          `json:"protocols,omitempty"`             // additional wire protocols this provider serves
	RateLimitRPM        int               `json:"rate_limit_rpm,omitempty"`        // rate limit requests per minute
	TestModel           string            `json:"test_model,omitempty"`            // dedicated health check model
	// QuotaMode overrides how this channel's allowance behaves.
	//
	// A plugin may pin the mode when the vendor's terms leave no choice. When
	// it does not, the operator picks per channel: one self-hosted relay can
	// be pay-as-you-go on one deployment and a subscription on another.
	QuotaMode   string             `json:"quota_mode,omitempty"`
	QuotaWindow *QuotaWindowConfig `json:"quota_window,omitempty"`
	Extra       map[string]any     `json:"extra,omitempty"` // unmapped / arbitrary extension fields
}

// Provider represents an upstream AI model provider (e.g. Anthropic, DeepSeek, OpenAI).
type Provider struct {
	ID               string         `json:"id"`
	Name             string         `json:"name"`
	BaseURL          string         `json:"base_url"`
	APIKey           string         `json:"api_key"`
	ManagementKey    string         `json:"management_key,omitempty"`
	Driver           ProviderDriver `json:"driver"`   // vendor management driver ("deepseek", "new_api", etc.)
	Protocol         WireProtocol   `json:"protocol"` // primary/legacy wire protocol ("anthropic", "openai", "gemini")
	Priority         int            `json:"priority"` // 1 = highest
	Weight           int            `json:"weight"`
	Status           string         `json:"status"` // "active" | "disabled" | "circuit_broken"
	ConcurrencyLimit int            `json:"concurrency_limit"`
	ModelsSupported  string         `json:"models_supported"` // comma-separated or wildcard "*"

	// Endpoints is the provider's capability surface: every wire protocol it
	// will accept. When empty the surface is derived from Protocol, which keeps
	// providers saved before this field existed working unchanged. Declaring
	// more than one protocol lets the router choose between them per request
	// based on how faithfully each can express the request.
	Endpoints []Endpoint `json:"endpoints,omitempty"`

	// ModelProtocols overrides the protocol preference for specific models,
	// e.g. "this model must go out as anthropic even though openai is listed
	// first". The first entry is the most preferred.
	ModelProtocols []ModelProtocol `json:"model_protocols,omitempty"`

	Meta          *ProviderMeta  `json:"meta,omitempty"`  // structured metadata
	Quota         *ProviderQuota `json:"quota,omitempty"` // cached quota / balance info
	LastLatencyMs int64          `json:"last_latency_ms"` // latest health check latency in ms
	CreatedAt     time.Time      `json:"created_at"`
	UpdatedAt     time.Time      `json:"updated_at"`

	// ExpectedUpdatedAt is the version the client edited. It is accepted on
	// writes and never persisted; a mismatch returns 409 so two console
	// sessions cannot silently overwrite each other.
	ExpectedUpdatedAt time.Time `json:"expected_updated_at,omitempty"`
}

// ProxyNode represents a managed outbound HTTP/HTTPS/SOCKS5 proxy in the proxy pool.
type ProxyNode struct {
	ID            string     `json:"id"`
	Name          string     `json:"name"`
	URL           string     `json:"url"`
	NoProxy       string     `json:"no_proxy,omitempty"`
	Remark        string     `json:"remark,omitempty"`
	Status        string     `json:"status"` // "active" | "disabled"
	LastLatencyMs int64      `json:"last_latency_ms"`
	LastCheckAt   *time.Time `json:"last_check_at,omitempty"`
	LastError     string     `json:"last_error,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

// Endpoint is one wire protocol a provider will accept.
type Endpoint struct {
	// APIFormat is the wire protocol, using the IR's format names
	// ("anthropic.messages", "openai.chat", "gemini.contents",
	// "openai.responses").
	APIFormat string `json:"api_format"`
	// Path overrides the default endpoint path when non-empty.
	Path string `json:"path,omitempty"`
	// Transport selects the wire transport; empty means plain HTTP.
	Transport string `json:"transport,omitempty"`
}

// ModelProtocol pins a model to a protocol preference order.
type ModelProtocol struct {
	// Model is the model name this entry applies to.
	Model string `json:"model"`
	// APIFormats is the preference order for that model.
	APIFormats []string `json:"api_formats"`
	// Enabled allows keeping an entry in configuration while inactive.
	Enabled *bool `json:"enabled,omitempty"`
}

// IsEnabled reports whether the override is active. Absent means enabled.
func (m ModelProtocol) IsEnabled() bool {
	return m.Enabled == nil || *m.Enabled
}

// ApiKey represents an authorized API client key.
type ApiKey struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	Key        string    `json:"key"`
	Role       string    `json:"role"`   // "admin" | "standard" | "readonly"
	Models     string    `json:"models"` // comma-separated allowed model patterns or empty/wildcard for all
	TokenQuota int64     `json:"token_quota"`
	TokensUsed int64     `json:"tokens_used"`
	Status     string    `json:"status"` // "active" | "disabled"
	CreatedAt  time.Time `json:"created_at"`

	// Additional limit dimensions. Zero means "no limit" for each, so keys
	// created before these fields existed keep working unchanged.
	//
	// RateLimitRPM caps requests per minute.
	RateLimitRPM int `json:"rate_limit_rpm,omitempty"`
	// RateLimitTPM caps tokens per minute.
	RateLimitTPM int `json:"rate_limit_tpm,omitempty"`
	// ConcurrencyLimit caps in-flight requests.
	ConcurrencyLimit int `json:"concurrency_limit,omitempty"`
	// BudgetTokens caps usage within BudgetWindowSeconds.
	BudgetTokens int64 `json:"budget_tokens,omitempty"`
	// BudgetWindowSeconds is the rolling window for BudgetTokens.
	BudgetWindowSeconds int `json:"budget_window_seconds,omitempty"`
	// ExpiresAt disables the key automatically once passed.
	ExpiresAt *time.Time `json:"expires_at,omitempty"`

	// ProjectID groups this key under a shared budget. Empty means the key
	// stands alone, so keys created before projects existed keep their exact
	// current behaviour.
	ProjectID string `json:"project_id,omitempty"`

	// LastUsedAt is the newest audit row for this key, filled by the list
	// endpoint so an operator can tell an active key from an abandoned one.
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
}

// RouteRule defines model routing, rewriting, and fallback priority list.
type RouteRule struct {
	ID                string   `json:"id"`
	Name              string   `json:"name"`
	Pattern           string   `json:"pattern"`             // e.g. "claude-3-7-*", "deepseek-*"
	TargetModel       string   `json:"target_model"`        // rewritten upstream model name
	TargetProviderIDs []string `json:"target_provider_ids"` // ordered fallback list
	SessionSticky     bool     `json:"session_sticky"`      // true to keep session affinity
	Strategy          string   `json:"strategy,omitempty"`  // "" | "weight" | "latency" | "cost" | "plan_first"
	// RequestKinds limits the rule to specific request types.
	//
	// A rule that rewrites "gpt-4o" to "deepseek-chat" must not apply to a
	// generation request for the same model name: the rewrite would send the
	// generation to a text model. An empty list means the rule applies to
	// every request type, which keeps existing rules working unchanged.
	RequestKinds []string  `json:"request_kinds,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`

	// ExpectedUpdatedAt is the version the client edited, accepted on writes
	// only. A mismatch returns 409 instead of overwriting another edit.
	ExpectedUpdatedAt time.Time `json:"expected_updated_at,omitempty"`
}

// AppliesToKind reports whether the rule covers a request type.
func (r RouteRule) AppliesToKind(kind string) bool {
	if len(r.RequestKinds) == 0 {
		return true
	}
	for _, candidate := range r.RequestKinds {
		if strings.EqualFold(strings.TrimSpace(candidate), kind) {
			return true
		}
	}
	return false
}

// DecisionStep represents a single step in the decision chain.
type DecisionStep struct {
	Step           int    `json:"step"`
	ProviderID     string `json:"provider_id"`
	ProviderName   string `json:"provider_name"`
	Action         string `json:"action"` // "priority_dispatch" | "fallback_retry" | "passthrough" | ...
	StatusCode     int    `json:"status_code"`
	LatencyMs      int64  `json:"latency_ms"`
	Error          string `json:"error,omitempty"`
	SessionRebound bool   `json:"session_rebound,omitempty"`
	// APIFormat is the wire protocol actually used for this attempt. Mixed
	// routing means different attempts may use different protocols.
	APIFormat string `json:"api_format,omitempty"`
	// Losses records what the conversion to APIFormat could not carry.
	Losses []string `json:"losses,omitempty"`
}

// DecisionLog records the audit trail of a request dispatch.
type DecisionLog struct {
	ID string `json:"id"`
	// RequestID is the client-facing correlation id (X-Request-ID). Without it
	// a support request quoting the header cannot be traced to a row.
	RequestID         string         `json:"request_id"`
	APIKeyID          string         `json:"api_key_id"`
	SessionID         string         `json:"session_id"`
	ClientIP          string         `json:"client_ip"`
	ModelRequested    string         `json:"model_requested"`
	ModelResolved     string         `json:"model_resolved"`
	FinalProviderID   string         `json:"final_provider_id"`
	FinalProviderName string         `json:"final_provider_name"`
	DecisionChain     []DecisionStep `json:"decision_chain"`
	PromptTokens      int            `json:"prompt_tokens"`
	CompletionTokens  int            `json:"completion_tokens"`
	CachedTokens      int            `json:"cached_tokens"`
	LatencyMs         int64          `json:"latency_ms"`
	StatusCode        int            `json:"status_code"`
	// CostUSD is the estimated charge for this request, derived from the price
	// table. CostKnown distinguishes a genuinely free request from one whose
	// model has no price entry: without that flag an unpriced model would be
	// reported as "$0.00", which reads as free and silently understates spend.
	CostUSD   float64 `json:"cost_usd,omitempty"`
	CostKnown bool    `json:"cost_known"`
	// CostBreakdown records the per-component amounts so a surprising bill can
	// be traced to input, output or cache rather than only a total.
	CostBreakdown *CostBreakdown `json:"cost_breakdown,omitempty"`
	// RequestKind identifies what kind of request this was: chat, embedding,
	// image or video. It separates generation spend from inference spend in
	// the cost report, since the two are billed by different units.
	RequestKind string `json:"request_kind,omitempty"`
	// TaskID links the entry to a generation task, so an operator can open
	// the task from the audit log and reach its artifacts.
	TaskID    string         `json:"task_id,omitempty"`
	Metadata  map[string]any `json:"metadata,omitempty"` // request/response audit metadata (e.g. client user_id, group_tag)
	CreatedAt time.Time      `json:"created_at"`
	// UsageAccounted marks logs whose token usage was settled by the request
	// path before the asynchronous audit writer persisted them.
	UsageAccounted bool `json:"-"`
}

// CostBreakdown is the per-component cost of one request, in USD.
type CostBreakdown struct {
	Input      float64 `json:"input"`
	Output     float64 `json:"output"`
	CacheRead  float64 `json:"cache_read"`
	CacheWrite float64 `json:"cache_write"`
	Reasoning  float64 `json:"reasoning"`
	// PricedAs names the price-table entry that matched, which may be a
	// wildcard. It is kept so an unexpected bill can be traced to its rule.
	PricedAs string `json:"priced_as,omitempty"`
}

// OverviewStats summarizes realtime runtime metrics.
type OverviewStats struct {
	ActiveSessions    int     `json:"active_sessions"`
	TotalRequests     int64   `json:"total_requests"`
	TotalPromptTokens int64   `json:"total_prompt_tokens"`
	TotalCachedTokens int64   `json:"total_cached_tokens"`
	CacheHitRatio     float64 `json:"cache_hit_ratio"`
	ActiveProviders   int     `json:"active_providers"`
	UptimeSeconds     int     `json:"uptime_seconds"`
	DroppedLogs       int64   `json:"dropped_logs"`

	// TotalCostUSD is lifetime estimated spend. It is zero when no request could
	// be priced; UnpricedRequests distinguishes that from genuinely free traffic,
	// so a reader never mistakes "unknown" for "nothing".
	TotalCostUSD     float64 `json:"total_cost_usd"`
	UnpricedRequests int64   `json:"unpriced_requests"`

	// Live window, populated from the in-memory metric ring. These reflect
	// recent traffic rather than lifetime totals.
	RequestsLast5m int64   `json:"requests_last_5m"`
	QPSLast5m      float64 `json:"qps_last_5m"`
	P95Ms          int64   `json:"p95_ms"`
	ErrorRate      float64 `json:"error_rate"`
}
