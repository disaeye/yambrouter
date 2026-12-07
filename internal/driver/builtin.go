package driver

import (
	"sort"

	"github.com/yambrouter/yambrouter/internal/llm/ir"
	"github.com/yambrouter/yambrouter/internal/model"
)

// defaultGenericSpec is the fallback plugin used when a provider references an
// unknown or removed driver. It declares a conventional OpenAI-compatible
// surface so such a provider stays routable instead of disappearing.
func defaultGenericSpec() Spec {
	return Spec{
		ID:               model.DriverGeneric,
		DisplayName:      "通用兼容渠道",
		Category:         CategoryGeneric,
		DefaultProtocol:  string(ir.FormatOpenAIChat),
		DefaultEndpoints: []string{string(ir.FormatOpenAIChat)},
		DefaultModels:    "*",
		Description:      "标准 OpenAI / Anthropic 兼容端点，由用户自行配置地址与出口协议",
		Auth:             Auth{Scheme: AuthBearer},
		Probe:            Probe{Path: "/v1/models"},
		BrandColor:       "#64748b",
	}
}

// genericSpec is the installed default plugin.
//
// It deliberately declares no base URL: an OpenAI-compatible endpoint has no
// canonical address, so the operator must supply one.
func genericSpec() Spec {
	return defaultGenericSpec()
}

// builtinSpecs returns every compiled-in channel plugin.
//
// This is the single source of truth for what ships in the binary. Each entry
// carries identity, capability surface, auth placement and probe path together,
// so adding a vendor is a single self-contained addition here rather than an
// edit spread across a spec switch, a driver struct and a console table.
func builtinSpecs() []Spec {
	return []Spec{
		{
			ID:               model.DriverDeepSeek,
			DisplayName:      "DeepSeek",
			Category:         CategoryOfficial,
			DefaultProtocol:  string(ir.FormatOpenAIChat),
			DefaultBaseURL:   "https://api.deepseek.com",
			DefaultEndpoints: []string{string(ir.FormatOpenAIChat)},
			DefaultModels:    "deepseek-chat, deepseek-reasoner",
			Description:      "官方按量 API，可自动读取人民币余额与赠送金",
			Auth:             Auth{Scheme: AuthBearer},
			Probe:            Probe{Path: "/models"},
			QuotaDescription: "查询人民币账户余额与赠送金 (/user/balance)",
			BrandColor:       "#1e40af",
			// 官方按量结算，余额耗尽即停。
			QuotaMode: model.QuotaModePayg,
			Quota: &QuotaSpec{
				Path:         "/user/balance",
				Type:         model.QuotaTypeCurrency,
				Currency:     "CNY",
				Total:        "balance_infos[0].total_balance",
				Remaining:    "balance_infos[0].total_balance",
				Available:    "is_available",
				CurrencyPath: "balance_infos[0].currency",
				Derive:       "used=total-remaining",
			},
		},
		{
			ID:               model.DriverOpenRouter,
			DisplayName:      "OpenRouter",
			Category:         CategoryAggregator,
			DefaultProtocol:  string(ir.FormatOpenAIChat),
			DefaultBaseURL:   "https://openrouter.ai/api/v1",
			DefaultEndpoints: []string{string(ir.FormatOpenAIChat)},
			DefaultModels:    "anthropic/claude-3.7-sonnet, deepseek/deepseek-r1",
			Description:      "海外主流模型聚合路由，可读取美元 Credits 余额与消耗",
			Auth:             Auth{Scheme: AuthBearer},
			Probe:            Probe{Path: "/auth/key"},
			QuotaDescription: "查询总 Credits 与今日消耗 (/api/v1/credits)",
			BrandColor:       "#0f172a",
			// 充值 Credits 按量消耗，耗尽即停。
			QuotaMode: model.QuotaModePayg,
			Quota: &QuotaSpec{
				Path:              "/credits",
				BaseVersionPrefix: "/api/v1",
				Type:              model.QuotaTypeCurrency,
				Currency:          "USD",
				Total:             "data.total_credits",
				Used:              "data.total_usage",
				// OpenRouter caps usage against credits; remaining is derived
				// rather than read, since the API has no remaining field.
				Derive: "remaining=total-used",
			},
		},
		{
			ID:               model.DriverNewAPI,
			DisplayName:      "New-API",
			Category:         CategorySelfHosted,
			DefaultProtocol:  string(ir.FormatOpenAIChat),
			DefaultBaseURL:   "",
			DefaultEndpoints: []string{string(ir.FormatOpenAIChat), string(ir.FormatAnthropicMessages)},
			DefaultModels:    "*",
			Description:      "经典开源分发中转，通过 API Key 自查额度与已用量",
			Auth:             Auth{Scheme: AuthBearer},
			Probe:            Probe{Path: "/api/token/key_info", StripV1: true},
			QuotaDescription: "根据 API Key 自查剩余额度 (/api/token/key_info)",
			BrandColor:       "#ea580c",
			Quota: &QuotaSpec{
				Path:    "/api/token/key_info",
				StripV1: true,
				// New-API reports points where 500,000 points = 1 USD.
				Type:      model.QuotaTypePoints,
				Currency:  "USD",
				Scale:     500000,
				Success:   "success",
				Message:   "message",
				Remaining: "data.remain_quota",
				Used:      "data.used_quota",
				Unlimited: "data.unlimited_quota",
				ExpiresAt: "data.expired_time",
				Derive:    "total=remaining+used",
			},
		},
		{
			ID:               model.DriverAnyRouter,
			DisplayName:      "AnyRouter",
			Category:         CategoryAggregator,
			DefaultProtocol:  string(ir.FormatAnthropicMessages),
			DefaultBaseURL:   "https://anyrouter.top",
			DefaultEndpoints: []string{string(ir.FormatAnthropicMessages), string(ir.FormatOpenAIChat), string(ir.FormatOpenAIResponses)},
			DefaultModels:    "*",
			Description:      "Claude Code 与 Codex 共用同一密钥的中转平台，Anthropic 与 OpenAI 原生路由并存",
			Auth:             Auth{Scheme: AuthBearer},
			Probe:            Probe{Path: "/v1/models"},
			// 余额只对登录后的控制台可见：/api/* 挂在人机校验后面，推理密钥读不到。
			QuotaDescription: "余额需登录控制台查看，站点对管理接口启用人机校验，推理密钥无法读取",
			BrandColor:       "#0891b2",
		},
		{
			ID:               model.DriverGLM,
			DisplayName:      "智谱 GLM",
			Category:         CategoryTokenPlan,
			DefaultProtocol:  string(ir.FormatOpenAIChat),
			DefaultBaseURL:   "https://open.bigmodel.cn/api/paas/v4",
			DefaultEndpoints: []string{string(ir.FormatOpenAIChat)},
			DefaultModels:    "glm-4-plus, glm-4-air, glm-4-flash",
			Description:      "智谱官方大模型平台，支持包月 / 包年 TokenPlan 额度计划",
			Auth:             Auth{Scheme: AuthBearer},
			Probe:            Probe{Path: "/models"},
			QuotaDescription: "官方包月 TokenPlan 套餐，暂无公开余额接口",
			BrandColor:       "#059669",
			// 官方套餐按周期恢复额度，周期到达后自动重新可用。
			QuotaMode: model.QuotaModePlan,
		},
		{
			ID:               model.DriverMiniMax,
			DisplayName:      "MiniMax",
			Category:         CategoryTokenPlan,
			DefaultProtocol:  string(ir.FormatAnthropicMessages),
			DefaultBaseURL:   "https://api.minimaxi.com/v1",
			DefaultEndpoints: []string{string(ir.FormatAnthropicMessages)},
			DefaultModels:    "MiniMax-Text-01, abab6.5s-chat",
			Description:      "MiniMax 官方开放平台，高性价比 TokenPlan 预付费包",
			Auth:             Auth{Scheme: AuthBearer},
			Probe:            Probe{Path: "/models"},
			QuotaDescription: "官方 TokenPlan 包月计划，暂无公开余额接口",
			BrandColor:       "#9333ea",
			// 官方套餐按周期恢复额度。
			QuotaMode: model.QuotaModePlan,
		},
		{
			ID:               model.DriverAxonHub,
			DisplayName:      "AxonHub",
			Category:         CategorySelfHosted,
			DefaultProtocol:  string(ir.FormatAnthropicMessages),
			DefaultBaseURL:   "",
			DefaultEndpoints: []string{string(ir.FormatAnthropicMessages)},
			DefaultModels:    "claude-3-7-sonnet-*, claude-3-5-sonnet-*",
			Description:      "专为 Claude Code 优化的开源编程 Agent 中枢路由",
			Auth:             Auth{Scheme: AuthXAPIKey},
			Probe:            Probe{Path: "/health"},
			QuotaDescription: "自托管中转，余额由上游账号池自行调度",
			BrandColor:       "#4f46e5",
		},
		{
			ID:               model.DriverAntigravity,
			DisplayName:      "Antigravity Manager",
			Category:         CategorySelfHosted,
			DefaultProtocol:  string(ir.FormatAnthropicMessages),
			DefaultBaseURL:   "",
			DefaultEndpoints: []string{string(ir.FormatAnthropicMessages)},
			DefaultModels:    "claude-*",
			Description:      "Claude 多账号中继池与账号调度器",
			Auth:             Auth{Scheme: AuthXAPIKey},
			Probe:            Probe{Path: "/health"},
			QuotaDescription: "账号池中枢，额度由上游账号自行调度",
			BrandColor:       "#6366f1",
		},
		{
			ID:               model.DriverWorkBuddy,
			DisplayName:      "WorkBuddy",
			Category:         CategorySelfHosted,
			DefaultProtocol:  string(ir.FormatAnthropicMessages),
			DefaultBaseURL:   "",
			DefaultEndpoints: []string{string(ir.FormatAnthropicMessages)},
			DefaultModels:    "*",
			Description:      "企业内网 / 工作区反向代理通道",
			Auth:             Auth{Scheme: AuthBearer},
			QuotaDescription: "内网反代通道，无独立计费接口",
			BrandColor:       "#475569",
		},
		{
			ID:               model.DriverCliProxy,
			DisplayName:      "CliProxyAPI",
			Category:         CategorySelfHosted,
			DefaultProtocol:  string(ir.FormatOpenAIChat),
			DefaultBaseURL:   "http://127.0.0.1:8080/v1",
			DefaultEndpoints: []string{string(ir.FormatOpenAIChat)},
			DefaultModels:    "gpt-4o, claude-3-5-sonnet",
			Description:      "本地 CLI 逆向 / 桥接代理进程，无需鉴权",
			Auth:             Auth{Scheme: AuthNone},
			Probe:            Probe{Path: "/models"},
			QuotaDescription: "本地进程代理，无独立计费接口",
			BrandColor:       "#334155",
			// CliProxyAPI keeps a pool of upstream credentials and exposes it
			// through a management API. Declaring it here lets the console show
			// account availability, cooldowns and counters without opening a
			// second web UI.
			ManagementKeyRequired: true,
			Resources: []ResourceSpec{
				{
					ID:    "accounts",
					Title: "账号池",
					Type:  "accounts",
					Fetch: ResourceFetch{
						Path:      "/v0/management/auth-files",
						StripV1:   true,
						Auth:      &Auth{Scheme: AuthHeader, Header: "X-Management-Key"},
						ItemsPath: "files",
					},
					Mapping: ResourceMapping{
						ID:       "auth_index",
						Name:     "name",
						Provider: "provider",
						State: StateMap{
							Path: "status",
							States: map[string][]string{
								"ready":    {"ready", "active"},
								"cooldown": {"cooldown", "cooling"},
								"disabled": {"disabled"},
								"error":    {"error", "expired", "invalid"},
							},
						},
						Message:       "status_message",
						CooldownUntil: "quota_cooldown_until",
						Success:       "success",
						Failed:        "failed",
						Plan:          "account_type",
						Email:         "email",
					},
					Actions: []ResourceAction{
						{
							ID: "reset-cooldown", Label: "清除冷却", Method: "POST",
							Path: "/v0/management/reset-quota",
							Body: []byte(`{"auth_index":"$id"}`), Confirm: true,
						},
						{
							ID: "toggle", Label: "禁用", Method: "PATCH",
							Path:    "/v0/management/auth-files/status",
							Body:    []byte(`{"name":"$name","disabled":true}`),
							Tone:    "danger",
							Confirm: true,
						},
					},
					Interval: 30,
				},
				{
					ID:    "usage",
					Title: "近期用量",
					Type:  "usage",
					Fetch: ResourceFetch{
						Path: "/v0/management/api-key-usage",
						Auth: &Auth{Scheme: AuthHeader, Header: "X-Management-Key"},
					},
				},
			},
		},
		{
			ID:               model.DriverGrok2API,
			DisplayName:      "Grok2API",
			Category:         CategorySelfHosted,
			DefaultProtocol:  string(ir.FormatOpenAIChat),
			DefaultBaseURL:   "",
			DefaultEndpoints: []string{string(ir.FormatOpenAIChat)},
			DefaultModels:    "grok-2, grok-beta",
			Description:      "Grok 逆向转 OpenAI 格式中继服务",
			Auth:             Auth{Scheme: AuthBearer},
			Probe:            Probe{Path: "/v1/models"},
			QuotaDescription: "逆向中继，无独立计费接口",
			BrandColor:       "#0284c7",
		},
		{
			ID:               model.DriverOpenCodeGO,
			DisplayName:      "OpenCodeGO",
			Category:         CategoryAggregator,
			DefaultProtocol:  string(ir.FormatOpenAIChat),
			DefaultBaseURL:   "https://api.opencodego.com/v1",
			DefaultEndpoints: []string{string(ir.FormatOpenAIChat)},
			DefaultModels:    "claude-3-7-sonnet, deepseek-v3",
			Description:      "专业编程模型聚合加速平台，支持平台点数配额",
			Auth:             Auth{Scheme: AuthBearer},
			Probe:            Probe{Path: "/models"},
			QuotaDescription: "平台点数配额，需在控制台查看",
			BrandColor:       "#d97706",
		},
		genericSpec(),
	}
}

// installBuiltins (re)installs the compiled-in channel plugins, discarding any
// manifest overrides. Tests use it to restore a clean registry.
func installBuiltins() {
	for _, spec := range builtinSpecs() {
		// Every spec in this table ships inside the binary. Stamping the flag
		// here rather than on each literal keeps a newly added channel from
		// silently reporting itself as an external plugin.
		spec.Builtin = true
		Register(&manifestDriver{spec: spec})
	}
}

func init() {
	installBuiltins()
}

// builtinIDSet returns the ids of every plugin compiled into the binary,
// regardless of what a manifest currently overrides.
//
// This is deliberately separate from BuiltinSpecs(), which reports what is
// currently installed: once a manifest overrides a builtin, that plugin is no
// longer "builtin", so a set derived from the installed list cannot tell an
// override apart from a plugin that was always external. Answering "does this
// shadow a builtin?" requires the compiled-in list, not the live one.
func builtinIDSet() map[string]bool {
	out := map[string]bool{}
	for _, spec := range builtinSpecs() {
		out[spec.ID] = true
	}
	return out
}

// OverridesBuiltin reports whether id belongs to the compiled-in set.
func OverridesBuiltin(id string) bool { return builtinIDSet()[id] }

// BuiltinIDs returns every compiled-in plugin id, sorted.
func BuiltinIDs() []string {
	out := make([]string, 0, len(builtinSpecs()))
	for _, spec := range builtinSpecs() {
		out = append(out, spec.ID)
	}
	sort.Strings(out)
	return out
}
