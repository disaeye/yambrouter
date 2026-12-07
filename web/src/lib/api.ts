// Centralized API client for YambRouter Admin API

const TOKEN_STORAGE_KEY = "yamb_admin_token"

let onUnauthorizedHandler: (() => void) | null = null

export function setUnauthorizedHandler(handler: (() => void) | null) {
  onUnauthorizedHandler = handler
}

/**
 * ApiError states which kind of failure happened, because the console has to
 * treat them differently: a network failure means the gateway is unreachable
 * and the console stays closed, while an HTTP failure means the gateway
 * answered and the request itself was rejected.
 */
export class ApiError extends Error {
  readonly kind: "network" | "http"
  readonly status?: number
  /** 稳定的机器可读错误码，用于区分权限、冲突、校验与连接问题。 */
  readonly code?: string
  /** 服务端返回的字段级校验错误。 */
  readonly fields?: Record<string, string>
  readonly requestId?: string

  constructor(
    message: string,
    kind: "network" | "http",
    status?: number,
    details: { code?: string; fields?: Record<string, string>; requestId?: string } = {},
  ) {
    super(message)
    this.name = "ApiError"
    this.kind = kind
    this.status = status
    this.code = details.code
    this.fields = details.fields
    this.requestId = details.requestId
  }
}

export function getAdminToken(): string {
  return localStorage.getItem(TOKEN_STORAGE_KEY) || ""
}

export function setAdminToken(token: string) {
  if (token.trim()) {
    localStorage.setItem(TOKEN_STORAGE_KEY, token.trim())
  } else {
    localStorage.removeItem(TOKEN_STORAGE_KEY)
  }
}

export function removeAdminToken() {
  localStorage.removeItem(TOKEN_STORAGE_KEY)
}

export interface RequestOptions extends RequestInit {
  params?: object
}

/** The path the console probes to learn whether the gateway can serve it. */
export const GATEWAY_PROBE_PATH = "/readyz";

export interface GatewayProbe {
  ok: boolean;
  status?: number;
  message: string;
}

/**
 * probeGateway asks the gateway whether it is able to serve the console.
 *
 * The readiness endpoint reports the storage layer, and every console page
 * reads from it, so a failed probe means the console has nothing to show and
 * must stay closed. The request carries its own timeout because the console
 * cannot afford to wait on a gateway that has stopped answering.
 */
export async function probeGateway(timeoutMs = 5000): Promise<GatewayProbe> {
  const controller = new AbortController()
  const timer = setTimeout(() => controller.abort(), timeoutMs)
  try {
    const response = await fetch(GATEWAY_PROBE_PATH, {
      signal: controller.signal,
      headers: { "Cache-Control": "no-cache" },
    })
    if (response.ok) {
      return { ok: true, status: response.status, message: "网关就绪" }
    }
    // 502 and 504 come from a reverse proxy that could not reach the
    // gateway itself; the other statuses come from the gateway refusing.
    let detail =
      response.status === 502 || response.status === 504
        ? `网关服务未响应 (HTTP ${response.status})`
        : `网关未就绪 (HTTP ${response.status})`
    try {
      const body = await response.json()
      if (body && body.error) {
        detail = String(body.error)
      }
    } catch {
      // 保留状态说明
    }
    return { ok: false, status: response.status, message: detail }
  } catch (err) {
    const detail = err instanceof Error && err.message ? err.message : "请求失败"
    return { ok: false, message: `网络不可达 · ${detail}` }
  } finally {
    clearTimeout(timer)
  }
}

export async function apiFetch<T = unknown>(endpoint: string, options: RequestOptions = {}): Promise<T> {
  const { params, headers = {}, ...rest } = options
  
  let url = endpoint.startsWith("/api/v1") ? endpoint : `/api/v1${endpoint.startsWith("/") ? endpoint : `/${endpoint}`}`
  
  if (params) {
    const searchParams = new URLSearchParams()
    for (const [k, v] of Object.entries(params)) {
      if (typeof v === "string" || typeof v === "number" || typeof v === "boolean") {
        if (v !== "") searchParams.append(k, String(v))
      }
    }
    const qs = searchParams.toString()
    if (qs) {
      url += (url.includes("?") ? "&" : "?") + qs
    }
  }

  const reqHeaders: Record<string, string> = {
    "Content-Type": "application/json",
    ...(headers as Record<string, string>),
  }

  const token = getAdminToken()
  if (token) {
    reqHeaders["X-Admin-Token"] = token
  }

  let response: Response
  try {
    response = await fetch(url, {
      ...rest,
      headers: reqHeaders,
    })
  } catch (err) {
    const detail = err instanceof Error && err.message ? err.message : ""
    throw new ApiError(
      detail ? `网关请求未送达: ${detail}` : "网关请求未送达",
      "network",
    )
  }

  if (response.status === 401) {
    if (onUnauthorizedHandler) {
      onUnauthorizedHandler()
    }
    let errorMsg = "未授权：请检查 Admin Token"
    try {
      const errJson = await response.json()
      if (errJson && errJson.error) {
        errorMsg = errJson.error
      }
    } catch {
      // ignore
    }
    throw new ApiError(errorMsg, "http", 401)
  }

  if (!response.ok) {
    let errorMsg = `请求失败 (${response.status})`
    let code: string | undefined
    let fields: Record<string, string> | undefined
    let requestId: string | undefined
    try {
      const errJson = await response.json()
      if (errJson && errJson.error) {
        errorMsg = errJson.error
      }
      if (errJson && typeof errJson.code === "string") code = errJson.code
      if (errJson && errJson.fields && typeof errJson.fields === "object") {
        fields = errJson.fields as Record<string, string>
      }
      if (errJson && typeof errJson.request_id === "string") requestId = errJson.request_id
    } catch {
      const text = await response.text().catch(() => "")
      if (text) errorMsg = text
    }
    throw new ApiError(errorMsg, "http", response.status, { code, fields, requestId })
  }

  if (response.status === 204) {
    return {} as T
  }

  try {
    return (await response.json()) as T
  } catch {
    return {} as T
  }
}

// API Methods
import type {
  AdminToken,
  CacheStats,
  CostReport,
  TraceSpan,
  TraceSummary,
  Project,
  ProjectUsage,
  ReplayDiff,
  PluginDetail,
  PriceRates,
  PriceTableInfo,
  MediaRates,
  MediaPriceTableInfo,
  Provider,
  ProviderQuota,
  DriverSpec,
  RouteRule,
  OverviewStats,
  OverviewSeries,
  DecisionLog,
  CircuitBreakerSnapshot,
  ProviderHealthRecord,
  ApiKey,
  SimulateRequest,
  SimulateResult,
  PaginatedResult,
  ResourceSnapshot,
  WorkbenchSnapshot,
  GenerationTask,
  TaskEvent,
  GenerationStats,
  LogQuery,
  DraftSimulateRequest,
  DraftSimulateResult,
  ChannelDetail,
  MediaModel,
  ManagementAction,
  ProxyNode,
  ProxyTestResult,
  ModelHealthRecord,
} from "../types"
export const api = {
  // Overview
  getOverview: () => apiFetch<OverviewStats>("/overview"),
  getOverviewSeries: (hours = 24) =>
    apiFetch<OverviewSeries>(`/overview/series?hours=${hours}`),

  // Drivers
  getDrivers: () =>
    apiFetch<{ items: DriverSpec[] } | DriverSpec[]>("/drivers").then((res) => {
      if (Array.isArray(res)) return res
      return res.items || []
    }),

  /** Compares a logged decision against the current configuration. */
  replayDecision: (logId: string, model?: string) =>
    apiFetch<ReplayDiff>("/logs/replay", {
      method: "POST",
      body: JSON.stringify({ log_id: logId, model: model || undefined }),
    }),

  // Tracing
  getTraces: (limit = 100) =>
    apiFetch<{
      enabled: boolean
      items: TraceSpan[]
      total: number
      summary?: TraceSummary
      stats?: Record<string, number>
    }>(`/traces?limit=${limit}`),
  getTraceById: (traceId: string) =>
    apiFetch<{
      enabled: boolean
      trace_id: string
      items: TraceSpan[]
      total: number
    }>(`/traces?trace=${encodeURIComponent(traceId)}`),
  /** Aggregate view over the retained spans: rate, failures, latency, losses. */
  getTraceSummary: (window = 1000) =>
    apiFetch<{
      enabled: boolean
      summary?: TraceSummary
      stats?: Record<string, number>
    }>(`/traces/summary?window=${window}`),
  setTraceEnabled: (enabled: boolean) =>
    apiFetch<{ enabled: boolean }>(`/traces/enabled?enabled=${enabled}`, { method: "POST" }),

  // Response cache
  getCacheStats: () => apiFetch<CacheStats>("/response-cache"),
  purgeCache: () =>
    apiFetch<{ status: string; purged: number }>("/response-cache/purge", { method: "POST" }),
  resetCache: () => apiFetch<{ status: string; purged?: number }>("/response-cache/reset", { method: "POST" }),
  setCacheEnabled: (enabled: boolean) =>
    apiFetch<{ enabled: boolean }>(`/response-cache/enabled?enabled=${enabled}`, { method: "POST" }),

  // Control-plane tokens
  getAdminTokens: () => apiFetch<{ enabled: boolean; items: AdminToken[] }>("/admin/tokens"),
  createAdminToken: (name: string, scope: string, requireTotp: boolean) =>
    apiFetch<{
      name: string
      scope: string
      secret: string
      totp_uri?: string
      recovery_codes?: string[]
    }>("/admin/tokens", {
      method: "POST",
      body: JSON.stringify({ name, scope, require_totp: requireTotp }),
    }),
  revokeAdminToken: (name: string) =>
    apiFetch<{ status: string }>(`/admin/tokens/${encodeURIComponent(name)}`, { method: "DELETE" }),

  // Projects (shared team budgets)
  getProjects: () =>
    apiFetch<{ items: ProjectUsage[]; total: number } | ProjectUsage[]>("/projects").then((res) =>
      Array.isArray(res) ? res : res.items || [],
    ),
  getProject: (id: string) => apiFetch<Project>(`/projects/${id}`),
  getProjectSeries: (id: string, hours = 24) =>
    apiFetch<{ points: { bucket: string; requests: number; errors: number }[]; window_hours: number }>(
      `/projects/${encodeURIComponent(id)}/series?hours=${hours}`,
    ),
  saveProject: (p: Project) =>
    apiFetch<Project>("/projects", { method: "POST", body: JSON.stringify(p) }),
  deleteProject: (id: string) =>
    apiFetch<{ status: string }>(`/projects/${id}`, { method: "DELETE" }),
  /** Moves keys into a project, or out of one when projectId is empty. */
  assignProjectKeys: (projectId: string, keyIds: string[]) =>
    apiFetch<{ status: string; moved: number }>("/projects/assign-keys", {
      method: "POST",
      body: JSON.stringify({ project_id: projectId, key_ids: keyIds }),
    }),
  /** Clears a project's accumulated usage, starting a new billing period. */
  resetProjectUsage: (id: string) =>
    apiFetch<{ status: string; project_id: string }>(`/projects/${id}/reset-usage`, { method: "PUT" }),

  // Cost reporting and price table
  getCostReport: (hours = 24, limit = 20, since?: string, until?: string) => {
    const params = new URLSearchParams({ hours: String(hours), limit: String(limit) });
    if (since) params.set("since", since);
    if (until) params.set("until", until);
    return apiFetch<{ report: CostReport; price_table: PriceTableInfo }>(`/cost?${params.toString()}`);
  },
  upsertPrice: (model: string, rates: PriceRates) =>
    apiFetch<{ status: string; model: string; entries: number; notice: string }>("/prices", {
      method: "POST",
      body: JSON.stringify({ model, rates }),
    }),
  deletePrice: (model: string) =>
    apiFetch<{ status: string; model: string; notice: string }>(`/prices/${encodeURIComponent(model)}`, {
      method: "DELETE",
    }),

  // The generation price table, for the same reason as the token one.
  getMediaPrices: () => apiFetch<MediaPriceTableInfo>("/media-prices"),
  upsertMediaPrice: (kind: string, model: string, rates: MediaRates) =>
    apiFetch<{ status: string; kind: string; model: string; entries: number }>("/media-prices", {
      method: "POST",
      body: JSON.stringify({ kind, model, rates }),
    }),
  deleteMediaPrice: (kind: string, model: string) =>
    apiFetch<{ status: string; kind: string; model: string }>(
      `/media-prices/${encodeURIComponent(kind)}/${encodeURIComponent(model)}`,
      { method: "DELETE" },
    ),

  // Channel plugins (create/edit without shell access)
  getPlugins: () =>
    apiFetch<{
      items: PluginDetail[]
      total: number
      dir: string
      errors: string[] | null
      counts: { builtin: number; external: number }
    }>("/plugins"),
  getPlugin: (id: string) => apiFetch<PluginDetail>(`/plugins/${id}`),
  savePlugin: (spec: PluginDetail, previousId?: string, dryRun?: boolean) =>
    apiFetch<{ status?: string; id: string; path: string; errors?: string[]; valid?: boolean; manifest?: string }>(
      "/plugins",
      { method: "POST", body: JSON.stringify({ spec, previous_id: previousId || undefined, dry_run: dryRun || undefined }) },
    ),
  validatePlugin: (spec: Partial<PluginDetail>) =>
    apiFetch<{ valid: boolean; error?: string; would_override?: boolean; ends_in_file?: string; effective_protocol?: string; normalized?: PluginDetail }>(
      "/plugins/validate",
      { method: "POST", body: JSON.stringify(spec) },
    ),
  deletePlugin: (id: string) =>
    apiFetch<{ status: string; affected_channels?: number; warning?: string }>(`/plugins/${id}`, { method: "DELETE" }),
  reloadPlugins: () =>
    apiFetch<{ status: string; dir: string; loaded: number; errors: string[] | null }>("/plugins/reload", {
      method: "POST",
    }),

  // Providers
  getProviders: () => apiFetch<PaginatedResult<Provider> | Provider[]>("/providers").then(res => {
    if (Array.isArray(res)) return { items: res, total: res.length }
    return res
  }),
  saveProvider: (data: Partial<Provider> & { expected_updated_at?: string }) => apiFetch<Provider>("/providers", {
    method: "POST",
    body: JSON.stringify(data),
  }),
  deleteProvider: (id: string) => apiFetch<{ status: string }>(`/providers/${id}`, {
    method: "DELETE",
  }),
  batchDeleteProviders: (ids: string[]) =>
    apiFetch<{
      deleted_count: number
      results: { id: string; ok: boolean; error?: string }[]
    }>("/providers/batch-delete", {
      method: "POST",
      body: JSON.stringify({ ids }),
    }),
  batchUpdateProviderStatus: (ids: string[], status: "active" | "disabled") =>
    apiFetch<{
      updated_count: number
      results: { id: string; ok: boolean; error?: string }[]
    }>("/providers/batch-status", {
      method: "POST",
      body: JSON.stringify({ ids, status }),
    }),
  pingProvider: (id: string) => apiFetch<{ status: string; latency_ms: number; error?: string }>(`/providers/${id}/ping`, {
    method: "POST",
  }),
  /** Queries the model list an upstream currently serves.
   *
   * provider_id reuses the stored credential when editing; a new channel
   * passes its form fields directly (api_key is sent only then, because the
   * edit form holds a masked value).
   */
  fetchProviderModels: (payload: {
    provider_id?: string;
    base_url?: string;
    api_key?: string;
    driver?: string;
    protocol?: string;
    endpoints?: { api_format: string; path?: string }[];
    proxy_id?: string;
    proxy_url?: string;
  }) =>
    apiFetch<{ count: number; items: string[] }>("/providers/fetch-models", {
      method: "POST",
      body: JSON.stringify(payload),
    }),
  fetchProviderQuota: (id: string) => apiFetch<{ status: string; quota: ProviderQuota }>(`/providers/${id}/quota`, {
    method: "POST",
  }),
  calibrateProviderQuota: (
    id: string,
    payload: {
      remaining?: number;
      used?: number;
      total?: number;
      reset_at?: string;
      reset_window?: boolean;
      is_depleted?: boolean;
    },
  ) =>
    apiFetch<{ provider_id: string; quota: ProviderQuota }>(
      `/providers/${encodeURIComponent(id)}/quota/calibrate`,
      {
        method: "POST",
        body: JSON.stringify(payload),
      },
    ),
  pingAllProviders: () => apiFetch<{ status: string; total: number; results: Record<string, { latency_ms: number; error?: string }> }>("/providers/ping-all", {
    method: "POST",
  }),
  refreshAllQuotas: () => apiFetch<{ status: string; total: number; results: Record<string, { quota?: ProviderQuota; error?: string }> }>("/providers/quota/refresh-all", {
    method: "POST",
  }),

  // Workbench (aggregated management plane)
  getWorkbench: () => apiFetch<WorkbenchSnapshot>("/workbench"),
  /** 渠道详情聚合：基础配置、健康、熔断与资源摘要。 */
  getChannelDetail: (id: string) =>
    apiFetch<ChannelDetail>(`/providers/${encodeURIComponent(id)}/detail`),
  getManagementActions: (providerId?: string) =>
    apiFetch<{ items: ManagementAction[]; total: number }>(
      `/management/actions${providerId ? `?provider_id=${encodeURIComponent(providerId)}` : ""}`,
    ),
  /** 可用的生成模型能力。 */
  getMediaModels: () => apiFetch<{ items: MediaModel[] }>("/media/models"),
  getProviderResources: (providerId: string, resourceId: string) =>
    apiFetch<ResourceSnapshot>(`/providers/${encodeURIComponent(providerId)}/resources/${encodeURIComponent(resourceId)}`),
  refreshProviderResource: (providerId: string, resourceId: string) =>
    apiFetch<ResourceSnapshot>(`/providers/${encodeURIComponent(providerId)}/resources/${encodeURIComponent(resourceId)}/refresh`, {
      method: "POST",
    }),
  runProviderAction: (
    providerId: string,
    actionId: string,
    payload: { resource_id: string; entity_id?: string; entity?: Record<string, unknown> },
  ) =>
    apiFetch<{ status: string; action_id: string; status_code: number; error?: string; detail?: string }>(
      `/providers/${encodeURIComponent(providerId)}/actions/${encodeURIComponent(actionId)}`,
      { method: "POST", body: JSON.stringify(payload) },
    ),

  // Generation tasks
  getGenerationTasks: (filter: { kind?: string; state?: string; model?: string; provider_id?: string; range?: string; limit?: number; offset?: number } = {}) => {
    const query = new URLSearchParams()
    for (const [key, value] of Object.entries(filter)) {
      if (value) query.set(key, String(value))
    }
    const suffix = query.toString()
    return apiFetch<{ items: GenerationTask[]; total: number; limit?: number; offset?: number }>(`/media${suffix ? `?${suffix}` : ""}`)
  },
  getGenerationTask: (id: string) =>
    apiFetch<{ task: GenerationTask; events: TaskEvent[] }>(`/media/${encodeURIComponent(id)}`),
  getGenerationStats: (range?: string) =>
    apiFetch<GenerationStats>(`/media/stats${range ? `?range=${encodeURIComponent(range)}` : ""}`),
  cancelGenerationTask: (id: string) =>
    apiFetch<{ status: string; id: string }>(`/media/${encodeURIComponent(id)}/cancel`, { method: "POST" }),
  refreshGenerationTask: (id: string) =>
    apiFetch<{ task: GenerationTask; events: TaskEvent[] }>(`/media/${encodeURIComponent(id)}/refresh`, { method: "POST" }),
  retryGenerationTask: (id: string, payload: { model?: string; prompt?: string } = {}) =>
    apiFetch<{ status: string; task: GenerationTask }>(`/media/${encodeURIComponent(id)}/retry`, {
      method: "POST",
      body: JSON.stringify(payload),
    }),
  /** Creates a generation task from the console, the same way a client would. */
  submitGenerationTask: (payload: {
    kind: "image" | "video";
    model: string;
    prompt: string;
    count?: number;
    size?: string;
    duration_seconds?: number;
  }) =>
    apiFetch<{ status: string; task: GenerationTask }>("/media", {
      method: "POST",
      body: JSON.stringify(payload),
    }),
  importProviders: (data: { source?: string; providers?: Provider[]; raw_config?: string }) =>
    apiFetch<{ imported: number; message?: string }>("/providers/import", {
      method: "POST",
      body: JSON.stringify(data),
    }),

  // Proxy pool
  getProxies: () =>
    apiFetch<{ items: ProxyNode[]; total: number; legacy_provider_count: number }>("/proxies"),
  saveProxy: (payload: {
    id?: string;
    name: string;
    url: string;
    no_proxy?: string;
    remark?: string;
    status: "active" | "disabled";
  }) =>
    apiFetch<ProxyNode>("/proxies", {
      method: "POST",
      body: JSON.stringify(payload),
    }),
  deleteProxy: (id: string) =>
    apiFetch<{ status: string; unbound_count: number }>(`/proxies/${encodeURIComponent(id)}`, {
      method: "DELETE",
    }),
  testProxy: (id: string, targetUrl?: string) =>
    apiFetch<ProxyTestResult>(`/proxies/${encodeURIComponent(id)}/test`, {
      method: "POST",
      body: JSON.stringify({ target_url: targetUrl || undefined }),
    }),
  testProxyUrl: (payload: { id?: string; url: string; target_url?: string }) =>
    apiFetch<ProxyTestResult>("/proxies/test", {
      method: "POST",
      body: JSON.stringify(payload),
    }),
  bindProxyProviders: (id: string, providerIds: string[]) =>
    apiFetch<{ status: string; proxy_id: string; bound_provider_ids: string[] }>(
      `/proxies/${encodeURIComponent(id)}/bind`,
      {
        method: "POST",
        body: JSON.stringify({ provider_ids: providerIds }),
      },
    ),

  // Model availability probing
  getModelHealth: () =>
    apiFetch<{
      items: ModelHealthRecord[];
      summary: { total: number; available: number; failed: number };
    }>("/health/models"),
  probeModels: (payload: {
    provider_id?: string;
    model?: string;
    pairs?: { provider_id: string; model: string }[];
  } = {}) =>
    apiFetch<{
      items: ModelHealthRecord[];
      summary: { total: number; available: number; failed: number };
    }>("/health/probe-models", {
      method: "POST",
      body: JSON.stringify(payload),
    }),
  exportProviders: async (): Promise<Blob> => {
    const token = getAdminToken()
    const response = await fetch("/api/v1/providers/export", {
      headers: token ? { "X-Admin-Token": token } : {},
    })
    if (!response.ok) {
      throw new Error(`Export failed: ${response.status}`)
    }
    return response.blob()
  },

  // Routes
  getRoutes: () => apiFetch<RouteRule[]>("/routes"),
  saveRoute: (data: Partial<RouteRule> & { expected_updated_at?: string }) => apiFetch<RouteRule>("/routes", {
    method: "POST",
    body: JSON.stringify(data),
  }),
  deleteRoute: (id: string) => apiFetch<{ status: string }>(`/routes/${id}`, {
    method: "DELETE",
  }),

  // Logs. 服务端执行搜索、组合筛选、排序与分页；request_id 用于调试台回查单条请求。
  getLogs: (params: LogQuery = {}) =>
    apiFetch<PaginatedResult<DecisionLog>>("/logs", { params }),
  exportLogs: async (params: LogQuery, format: "csv" | "json") => {
    const query = new URLSearchParams()
    for (const [key, value] of Object.entries(params)) {
      if (value !== undefined && value !== "" && value !== null) {
        query.set(key, String(value))
      }
    }
    query.set("format", format)
    const token = getAdminToken()
    const response = await fetch(`/api/v1/logs/export?${query.toString()}`, {
      headers: token ? { "X-Admin-Token": token } : {},
    })
    if (!response.ok) {
      throw new ApiError(`导出失败 (${response.status})`, "http", response.status)
    }
    return response.blob()
  },

  // Circuit Breakers
  getCircuitBreakers: () => apiFetch<CircuitBreakerSnapshot>("/circuit-breakers"),
  getCircuit: () => apiFetch<CircuitBreakerSnapshot>("/circuit-breakers"),
  resetCircuit: (id: string) =>
    apiFetch<{ status: string }>(`/circuit-breakers/${id}/reset`, {
      method: "POST",
    }),

  // Background health probes
  getProviderHealth: () =>
    apiFetch<{ items: ProviderHealthRecord[]; enabled: boolean; message?: string }>(
      "/health/providers",
    ),
  probeProvidersNow: () =>
    apiFetch<{ status: string }>("/health/probe", {
      method: "POST",
    }),
  // Simulation
  simulate: (data: SimulateRequest) =>
    apiFetch<SimulateResult>("/simulate", {
      method: "POST",
      body: JSON.stringify(data),
    }),
  /** 使用草稿规则模拟，不写入配置。 */
  simulateDraft: (data: DraftSimulateRequest) =>
    apiFetch<DraftSimulateResult>("/routes/simulate", {
      method: "POST",
      body: JSON.stringify({ ...data, draft: true }),
    }),

  // API Keys
  getKeys: () => apiFetch<PaginatedResult<ApiKey>>("/keys"),
  /** Ensures the chat playground's well-known gateway key exists and returns it. */
  ensurePlaygroundKey: () =>
    apiFetch<{ id: string; name: string; key: string; status: string; created: boolean }>("/playground/key", {
      method: "POST",
    }),
  // Live per-key in-flight, RPM-window and token-window usage.
  getKeyLimits: () =>
    apiFetch<{ items: { api_key_id: string; inflight: number; requests_used: number; tokens_used: number; window_tokens: number }[] }>(
      "/key-limits",
    ),
  createKey: (data: {
    name: string
    role: "admin" | "standard" | "readonly"
    models?: string
    project_id?: string
    token_quota?: number
    rate_limit_rpm?: number
    rate_limit_tpm?: number
    concurrency_limit?: number
    budget_tokens?: number
    budget_window_seconds?: number
    expires_at?: string | null
  }) =>
    apiFetch<ApiKey>("/keys", {
      method: "POST",
      body: JSON.stringify(data),
    }),
  // The backend registers this as PUT; a wrong method here would fall through
  // to the SPA handler and used to come back as an empty 200 OK, so the
  // failure looked like success.
  updateKeyStatus: (id: string, status: "active" | "disabled") =>
    apiFetch<ApiKey>(`/keys/${id}`, {
      method: "PUT",
      body: JSON.stringify({ status }),
    }),
  // Partial update: omitted fields keep their stored value, so a form that only
  // edits the limits cannot accidentally clear the name or the model scope.
  updateKey: (id: string, patch: Partial<{
    name: string
    role: "admin" | "standard" | "readonly"
    models: string
    token_quota: number
    status: "active" | "disabled"
    rate_limit_rpm: number
    rate_limit_tpm: number
    concurrency_limit: number
    budget_tokens: number
    budget_window_seconds: number
    expires_at: string | null
  }>) =>
    apiFetch<ApiKey>(`/keys/${id}`, {
      method: "PUT",
      body: JSON.stringify(patch),
    }),
  deleteKey: (id: string) =>
    apiFetch<{ status: string }>(`/keys/${id}`, {
      method: "DELETE",
    }),
  /** 当前控制面令牌的身份与作用域，用于禁用只读用户的操作。 */
  getActor: () => apiFetch<{ actor: string; scope: string }>("/admin/actor"),
}
