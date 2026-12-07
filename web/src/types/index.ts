export interface ProviderMeta {
  group_tag?: string
  tags?: string[]
  custom_headers?: Record<string, string>
  model_redirects?: Record<string, string>
  proxy_id?: string
  proxy_url?: string
  disable_session_reuse?: boolean
  preserve_client_ip?: boolean
  cost_multiplier?: number
  rate_limit_rpm?: number
  test_model?: string
  /** How this channel's allowance behaves, when the plugin leaves the choice open. */
  quota_mode?: QuotaMode
  quota_window?: QuotaWindowConfig
  extra?: Record<string, unknown>
}

export interface QuotaWindowConfig {
  enabled: boolean
  kind: 'rolling_5h' | 'daily' | 'weekly' | 'monthly' | 'custom' | string
  period_seconds?: number
  metric: 'requests' | 'tokens' | 'cost_usd' | 'points' | string
  limit: number
  currency?: string
}

export type WireProtocol = 'openai' | 'anthropic' | 'gemini'

/**
 * ProviderDriver identifies a channel plugin.
 *
 * This is intentionally an open string rather than a union of known vendors: a
 * channel type is data (see the server-side plugin registry), so a new one can
 * be installed by dropping a manifest into the plugin directory. A closed union
 * here would make every such addition a frontend code change, which is exactly
 * what the plugin system exists to avoid.
 */
export type ProviderDriver = string

/** Category groups channel plugins in the console. */
export type DriverCategory =
  | 'official'
  | 'tokenplan'
  | 'aggregator'
  | 'selfhosted'
  | 'generic'

/** How a channel's allowance behaves. */
export type QuotaMode = 'payg' | 'plan' | 'unlimited'

/** How a plugin authenticates against its upstream. */
export interface DriverAuth {
  scheme: 'bearer' | 'x-api-key' | 'header' | 'query' | 'none'
  header?: string
  prefix?: string
  query_param?: string
  anthropic_version?: string
}

/** How a plugin's balance is read from the upstream API. */
export interface QuotaSpec {
  path: string
  method?: string
  strip_v1?: boolean
  base_version_prefix?: string
  auth?: DriverAuth
  type?: string
  currency?: string
  currency_path?: string
  scale?: number
  total?: string
  remaining?: string
  used?: string
  unlimited?: string
  available?: string
  expires_at?: string
  expires_at_ms?: string
  reset_at?: string
  success?: string
  message?: string
  derive?: string
}

/** How a plugin's health check is performed. */
export interface ProbeSpec {
  path?: string
  method?: string
  strip_v1?: boolean
}

/** How an upstream status word maps to a canonical account state. */
export interface StateMapSpec {
  path?: string
  states?: Record<string, string[]>
  bool?: Record<string, string>
}

/** One column of a management resource. */
export interface ResourceColumn {
  key: string
  label: string
  path?: string
  type?: string
}

/** One action the console can run against a management resource. */
export interface ResourceActionSpec {
  id: string
  label: string
  method?: string
  path: string
  body?: Record<string, unknown>
  confirm?: boolean
  tone?: string
}

/** A normalized upstream management resource. */
export interface ResourceSpec {
  id: string
  title: string
  type: string
  fetch: {
    path: string
    method?: string
    strip_v1?: boolean
    base_version_prefix?: string
    auth?: DriverAuth
    items_path?: string
  }
  mapping?: {
    id?: string
    name?: string
    provider?: string
    state?: StateMapSpec
    message?: string
    cooldown_until?: string
    next_available_at?: string
    next_available_seconds?: string
    success?: string
    failed?: string
    plan?: string
    email?: string
    title?: string
    level?: string
    starts_at?: string
    ends_at?: string
    content?: string
    start?: string
    end?: string
  }
  actions?: ResourceActionSpec[]
  interval?: number
}

/** The generation capabilities a channel declares. */
export interface MediaSpec {
  kinds?: string[]
  image?: {
    mode?: string
    path?: string
    edit_path?: string
    artifacts?: string
    artifacts_b64?: string
    error?: string
  }
  video?: {
    mode?: string
    path?: string
    task_id?: string
    poll?: {
      path: string
      status: string
      status_map?: Record<string, string[]>
      artifacts?: string
      progress?: string
      error?: string
    }
    cancel?: { method?: string; path: string }
    error?: string
  }
}

/**
 * PluginDetail is a channel plugin plus its provenance.
 *
 * `overrides_builtin` and `file` answer the two questions an operator actually
 * has ("is this the version I wrote?" and "where does it live?") that the raw
 * plugin definition cannot.
 */
export interface PluginDetail extends DriverSpec {
  /** Manifest path for an external plugin; absent for a builtin. */
  file?: string
  /** True when a local manifest shadows a plugin compiled into the binary. */
  overrides_builtin?: boolean
  /** True when the console may rewrite this plugin. */
  editable: boolean
  /** Where the manifest is read from and written to. */
  probe?: ProbeSpec
  /** Declarative balance mapping. */
  quota?: QuotaSpec
  /** Normalized upstream management resources. */
  resources?: ResourceSpec[]
  /** Generation capabilities. */
  media?: MediaSpec
  /** True when the channel needs a separate management credential. */
  management_key_required?: boolean
}

export interface ProviderQuota {
  type: 'currency' | 'tokens' | 'points' | 'unlimited'
  currency?: string
  total: number
  remaining: number
  used: number
  usage_percent: number
  is_depleted: boolean
  reset_at?: string
  expires_at?: string
  last_checked_at: string
  error_message?: string
  window_used?: number
  window_limit?: number
  window_metric?: string
  window_kind?: string
  window_started_at?: string
  calibrated_at?: string
  calibrated_source?: 'upstream' | 'manual' | 'local' | string
}

// DriverSpec mirrors the server's channel-plugin registry. The console renders
// the driver picker, default base URL, capability surface and quota badge from
// this list rather than a local copy, so the two cannot drift apart.
export interface DriverSpec {
  driver: ProviderDriver
  display_name: string
  category: DriverCategory | string
  /**
   * The plugin's default wire protocol as an api_format name ("openai.chat",
   * "anthropic.messages"), matching what the server sends and what
   * defaultEndpoints contains. It is deliberately not WireProtocol, which is the
   * legacy single-word form ("openai") still used by the provider record.
   */
  default_protocol: string
  default_base_url: string
  default_endpoints?: string[]
  default_models?: string
  description?: string
  auth?: DriverAuth
  supports_quota: boolean
  quota_description?: string
  /**
   * How this channel type's allowance behaves, when the plugin pins it.
   *
   * Empty means the plugin leaves the choice to the operator, which is what
   * a self-hosted relay needs: the same relay can be pay-as-you-go on one
   * deployment and a subscription on another.
   */
  quota_mode?: QuotaMode
  brand_color?: string
  /** True for plugins compiled into the binary. */
  builtin?: boolean
  /** Where a non-builtin plugin was loaded from. */
  source?: string
  /** Normalized upstream management resources. */
  resources?: ResourceSpec[]
  /** Generation capabilities. */
  media?: MediaSpec
  /** True when the channel needs a separate management credential. */
  management_key_required?: boolean
}

// ProviderEndpoint declares one wire protocol a provider accepts.
export interface ProviderEndpoint {
  api_format: string
  path?: string
  transport?: string
}

// ModelProtocol pins a model to a protocol preference order.
export interface ModelProtocol {
  model: string
  api_formats: string[]
  enabled?: boolean
}

export interface Provider {
  id: string
  name: string
  base_url: string
  api_key: string
  /** Separate credential for the upstream management interface. */
  management_key?: string
  driver: ProviderDriver
  protocol: WireProtocol
  // Capability surface: every wire protocol this provider accepts. Empty means
  // "derive from protocol".
  endpoints?: ProviderEndpoint[]
  // Per-model protocol preference overrides.
  model_protocols?: ModelProtocol[]
  priority: number
  weight: number
  status: 'active' | 'disabled' | 'circuit_broken'
  concurrency_limit: number
  models_supported: string
  meta?: ProviderMeta
  quota?: ProviderQuota
  last_latency_ms?: number
  target_provider_ids: string[]
  session_sticky: boolean
  created_at?: string
  updated_at?: string
}

/** One row of a cost breakdown. */
export interface CostBucket {
  name: string
  cost: number
  requests: number
  tokens: number
  unpriced?: number
}

/** The canonical state of an upstream account. */
export type AccountState =
  | "ready"
  | "cooldown"
  | "disabled"
  | "error"
  | "unknown"

/** The canonical availability of an upstream account. */
export interface Availability {
  state: AccountState
  reason?: string
  scope?: string
  /** Absolute time the account becomes usable again. */
  next_available_at?: string
  /** Absolute time the quota resets. */
  reset_at?: string
  policy?: {
    kind: string
    period_seconds?: number
    backoff_level?: number
  }
}

/** A normalized upstream account. */
export interface Account {
  id: string
  name: string
  provider: string
  availability: Availability
  message?: string
  success: number
  failed: number
  plan?: string
  email?: string
  extra?: Record<string, unknown>
}

/** The account count per canonical state. */
export interface AccountCounts {
  ready: number
  cooldown: number
  disabled: number
  error: number
  unknown: number
}

/** A normalized usage bucket. */
export interface UsageBucket {
  start: string
  end: string
  success: number
  failed: number
}

/** A normalized maintenance notice. */
export interface Notice {
  id: string
  title: string
  level: string
  starts_at?: string
  ends_at?: string
  content?: string
}

/** One management resource of a channel, with its normalized rows. */
export interface ResourceSnapshot {
  provider_id: string
  resource_id: string
  type: string
  accounts?: Account[]
  buckets?: UsageBucket[]
  notices?: Notice[]
  /** The normalized balance, present when the resource type is quota. */
  quota?: ResourceQuota
  error?: string
  fetched_at: string
  actions?: ResourceActionSummary[]
}

/** How a balance resets. */
export interface ResetPolicy {
  kind: string
  period_seconds?: number
  backoff_level?: number
}

/** One upstream balance, normalized. */
export interface ResourceQuota {
  /** currency / tokens / points / unlimited */
  kind: string
  total: number
  remaining: number
  used: number
  currency?: string
  reset_at?: string
  policy?: ResetPolicy
}

/** One action the console can run against a resource. */
export interface ResourceActionSummary {
  id: string
  label: string
  method?: string
  confirm?: boolean
  tone?: string
}

/** One channel on the workbench. */
export interface WorkbenchChannel {
  provider_id: string
  provider_name: string
  driver: string
  status: string
  latency_ms: number
  priority: number
  quota?: ProviderQuota
  accounts?: AccountCounts
  accounts_fetched_at?: string
  accounts_error?: string
  media_kinds?: string[]
  /** Probe outcome: healthy / degraded / unhealthy / unknown. */
  health_state?: string
  consecutive_failures?: number
  last_error?: string
  last_probe_at?: string
  /** Traffic over the last 24 hours, sampled independently of the chart. */
  success_rate?: number
  p95_ms?: number
  samples?: number
  requests_24h?: number
  cooldown_accounts?: number
  /** The resources the channel declares, so the console builds its tabs from
   *  the aggregate rather than from the plugin registry. */
  resources?: WorkbenchResource[]
}

/** One management resource of a channel, as reported by the workbench. */
export interface WorkbenchResource {
  id: string
  title: string
  type: string
  error?: string
  fetched_at?: string
}

/** One event that needs the operator's attention. */
export interface WorkbenchAlert {
  /** Stable identity from the server, used to deduplicate refreshes. */
  id?: string
  level: "danger" | "warn" | "info"
  source: string
  source_name: string
  message: string
  at: string
  object_type?: string
  object_id?: string
  /** Console route that resolves the problem. */
  href?: string
}

/** The aggregated workbench snapshot. */
export interface WorkbenchSnapshot {
  channels: WorkbenchChannel[]
  total: number
  /** Requests served since local midnight. */
  today_requests: number
  /** Spend since local midnight. */
  today_cost: number
  today_currency: string
  /** Events that need attention, newest first. */
  alerts: WorkbenchAlert[]
}

/** One produced file of a generation task. */
export interface GenerationArtifact {
  type: string
  url: string
  local_path?: string
  mime?: string
  duration?: number
  bytes?: number
  sha256?: string
}

/** A generation task tracked by the gateway. */
export interface GenerationTask {
  id: string
  request_id: string
  kind: string
  mode: string
  model: string
  prompt: string
  state: "submitted" | "running" | "succeeded" | "failed" | "expired" | "cancelled"
  progress: number
  artifacts: GenerationArtifact[]
  error?: string
  upstream: {
    provider_id: string
    task_id: string
    poll_path: string
    cancel_path?: string
  }
  provider_id: string
  provider_name: string
  api_key_id: string
  cost_usd: number
  cost_known: boolean
  latency_ms: number
  poll_count: number
  next_poll_at?: string
  extra?: Record<string, unknown>
  created_at: string
  updated_at: string
  finished_at?: string
}

/** One state transition of a generation task. */
export interface TaskEvent {
  task_id: string
  from: string
  to: string
  progress: number
  message?: string
  created_at: string
}

/** The counters of the generation page header. */
export interface GenerationStats {
  images: number
  videos: number
  running: number
  succeeded: number
  failed: number
  success_rate: number
  cost_usd: number
}

/** Spending aggregated over a window, with its breakdowns. */
export interface CostReport {
  window: { since: string; until: string; hours: number }
  currency: string
  total: number
  by_model: CostBucket[]
  by_provider: CostBucket[]
  by_key: CostBucket[]
  // 生成价格表，字段同样只读展示。
  by_project?: CostBucket[]
  series?: { bucket: string; cost: number; requests: number }[]
  bucket_minutes?: number
  unpriced_requests: number
  unpriced_models?: string[]
  requests: number
  prompt_tokens: number
  completion_tokens: number
  total_saved_tokens: number
  saved_usd: number
}

/** A model's price, in USD per million tokens. */
export interface PriceRates {
  input_per_m: number
  output_per_m: number
  cache_read_per_m?: number
  cache_write_per_m?: number
  reasoning_per_m?: number
  /** 显示用币种；计算仍使用价格表币种。 */
  currency?: string
  /** 操作者认为该价格开始生效的时间。 */
  effective_from?: string
}

export interface PriceTableInfo {
  loaded: boolean
  entries?: number
  currency?: string
  as_of?: string
  models?: Record<string, PriceRates>
}

/** The price of one generation: per item, per second, or per prompt tokens. */
export interface MediaRates {
  per_item?: number
  per_second?: number
  per_kilo_token?: number
}

/** The generation price table, keyed by "kind:model". */
export interface MediaPriceTableInfo {
  loaded: boolean
  entries?: number
  currency?: string
  as_of?: string
  models?: Record<string, MediaRates>
}

export interface OverviewStats {
  active_sessions: number
  total_requests: number
  total_prompt_tokens: number
  total_cached_tokens: number
  total_cost_usd?: number
  unpriced_requests?: number
  cache_hit_ratio: number
  active_providers: number
  uptime_seconds: number
  dropped_logs?: number
  requests_last_5m?: number
  qps_last_5m?: number
  p95_ms?: number
  error_rate?: number
}

/** 总览趋势的一个时间桶。 */
export interface OverviewSeriesPoint {
  bucket: string
  requests: number
  errors: number
  p95_ms: number
  samples: number
}

export interface OverviewSeriesWindow {
  requests: number
  /** Percentage in 0..100. */
  success_rate: number
  p95_ms: number
  samples: number
  since: string
  /** The equally long window immediately before this one. */
  previous_requests: number
  previous_success_rate: number
  previous_p95_ms: number
  previous_samples: number
  latency_buckets: { label: string; count: number }[]
}

export interface OverviewSeries {
  window_hours: number
  bucket_minutes: number
  points: OverviewSeriesPoint[]
  window?: OverviewSeriesWindow
}
export interface DecisionStep {
  step: number
  provider_id: string
  provider_name: string
  action: string
  status_code: number
  latency_ms: number
  error?: string
  session_rebound?: boolean
  api_format?: string
  losses?: string[]
}

export interface CostBreakdown {
  input: number
  output: number
  cache_read: number
  cache_write: number
  reasoning: number
  priced_as?: string
}

export interface DecisionLog {
  id: string
  request_id?: string
  session_id: string
  client_ip: string
  model_requested: string
  model_resolved: string
  final_provider_id: string
  final_provider_name: string
  decision_chain: DecisionStep[]
  prompt_tokens: number
  completion_tokens: number
  cached_tokens: number
  latency_ms: number
  status_code: number
  api_key_id?: string
  cost_usd?: number
  cost_known?: boolean
  cost_breakdown?: CostBreakdown
  request_kind?: string
  task_id?: string
  metadata?: Record<string, unknown>
  created_at: string
}

export interface CircuitBreakerItem {
  provider_id: string
  provider_name: string
  state: 'closed' | 'half_open' | 'open'
  failures: number
  last_failure?: string
  /** Provider status: active | disabled | circuit_broken. */
  status?: string
}

export interface CircuitBreakerSnapshot {
  threshold: number
  cooldown_seconds: number
  items: CircuitBreakerItem[]
  /** The retry budget the data plane is actually enforcing. */
  retry: {
    max_attempts: number
    total_timeout_seconds: number
    base_delay_ms: number
    max_delay_ms: number
    max_retry_after_seconds: number
    respect_retry_after: boolean
  }
}

/** One probe record for a provider, produced by the background health prober. */
export interface ProviderHealthRecord {
  provider_id: string
  provider_name?: string
  state: 'unknown' | 'healthy' | 'degraded' | 'unhealthy'
  last_probe_at?: string
  last_success_at?: string
  last_latency_ms: number
  consecutive_failures: number
  consecutive_successes: number
  total_probes: number
  total_failures: number
  last_error?: string
}

/** One side of a decision comparison. */
export interface ReplayChain {
  provider_ids: string[]
  provider_names: string[]
  status_code?: number
  latency_ms?: number
  candidate_count: number
}

/**
 * ReplayDiff compares a logged routing decision against what the current
 * configuration would choose. It is a decision diff, not a request replay: the
 * audit log stores no prompt content by design.
 */
export interface ReplayDiff {
  log_id: string
  model: string
  original: ReplayChain
  current: ReplayChain
  changed: boolean
  same_provider: boolean
  notes?: string[]
}

/** One execution span recorded for a request. */
export interface TraceSpan {
  trace_id: string
  span_id: string
  parent_id?: string
  /** "request" | "attempt" | "convert" */
  kind: string
  name: string
  start: string
  duration_ms: number
  provider?: string
  model?: string
  in_format?: string
  out_format?: string
  status_code?: number
  error?: string
  /** 1-based attempt number within its request. */
  attempt?: number
  /** Conversion fields that could not be carried. */
  losses?: number
}

/** Aggregate view over the retained spans. */
export interface TraceSummary {
  requests: number
  failures: number
  avg_ms: number
  p95_ms: number
  slowest_ms: number
  total_losses: number
}

export interface CacheStats {
  enabled: boolean
  mode?: string
  ttl?: string
  ttl_seconds?: number
  hit_rate?: number
  /** Estimated money avoided by cache hits over the last 30 days. */
  saved_usd?: number
  stats?: {
    entries: number
    max_entries: number
    hits: number
    misses: number
    evictions: number
    expired: number
    saved_prompt_tokens: number
    saved_completion_tokens: number
    bytes: number
  }
}

export interface AdminToken {
  name: string
  scope: string
  /** Present (as a flag) when a second factor is configured. */
  totp_secret?: string
  disabled?: boolean
  created_at?: string
  expires_at?: string
}

/** A project groups API keys under a shared budget. */
export interface Project {
  id: string
  name: string
  description?: string
  /** Caps the total tokens all member keys may consume. 0 = unlimited. */
  token_quota: number
  tokens_used?: number
  /** Caps spend in currency units when a price table is configured. */
  cost_quota_usd?: number
  cost_used_usd?: number
  /** Caps requests per minute across the whole project. */
  rate_limit_rpm?: number
  /** Caps simultaneous in-flight requests across the project. */
  concurrency_limit?: number
  status?: 'active' | 'disabled' | string
  expires_at?: string
  created_at?: string
}

/** A project's consumption against its limits, as the console renders it. */
export interface ProjectUsage {
  project_id: string
  project_name: string
  key_count: number
  tokens_used: number
  token_quota: number
  cost_used_usd: number
  cost_quota_usd: number
  usage_percent: number
  is_depleted: boolean
  status?: string
  expires_at?: string
  rate_limit_rpm?: number
  concurrency_limit?: number
  token_remaining?: number
  cost_remaining?: number
  is_unlimited?: boolean
}

export interface ApiKey {
  id: string
  name: string
  key: string
  role: 'admin' | 'standard' | 'readonly'
  models?: string
  token_quota: number
  tokens_used: number
  status: 'active' | 'disabled'
  created_at: string
  /** Newest audit row for this key; absent means it has never been used. */
  last_used_at?: string

  // Optional limit dimensions. The server omits these when they are zero, so
  // "absent" means unlimited rather than "not loaded" — read them through a
  // `?? 0` default. Zero means no limit for each dimension.
  rate_limit_rpm?: number
  rate_limit_tpm?: number
  concurrency_limit?: number
  budget_tokens?: number
  budget_window_seconds?: number
  /** ISO timestamp; past this instant the key is rejected automatically. */
  expires_at?: string
  /** The project this key belongs to, if any. Empty means it stands alone. */
  project_id?: string
}

export interface RouteRule {
  id: string
  name: string
  pattern: string
  target_model?: string
  target_provider_ids: string[]
  session_sticky: boolean
  strategy?: 'weight' | 'latency' | 'cost' | 'plan_first' | string
  /**
   * Request types the rule applies to. Empty means every type.
   *
   * A text rewrite must not also rewrite a generation request for the same
   * model name, so the scope is explicit.
   */
  request_kinds?: string[]
  created_at?: string
  updated_at?: string
}

export interface CandidateProvider {
  id: string
  name: string
  priority: number
  weight: number
}

export interface SimulateRequest {
  model: string
  session_id?: string
}

export interface SimulateResult {
  matched_rule: { id: string; name: string } | null
  model_resolved: string
  from_session_affinity: boolean
  bound_provider_id?: string
  candidates: CandidateProvider[]
}

export interface PaginatedResult<T> {
  items: T[]
  total: number
  limit?: number
  offset?: number
}

/** 请求日志的服务端查询参数。 */
export interface LogQuery {
  limit?: number
  offset?: number
  /** 审计行 ID；与 request_id 不同，用于按行定位。 */
  id?: string
  request_id?: string
  session_id?: string
  model?: string
  provider_id?: string
  api_key_id?: string
  /** 按项目筛选：匹配属于该项目的密钥产生的请求。 */
  project_id?: string
  status?: number
  status_class?: number
  since?: string
  until?: string
  /** 通用搜索：请求 ID、会话、模型、渠道、客户端地址。 */
  q?: string
  sort?: "created_at" | "latency_ms" | "cost_usd"
  order?: "asc" | "desc"
}

/** 草稿路由模拟请求：规则直接随请求提交，不写入配置。 */
export interface DraftSimulateRequest {
  model: string
  session_id?: string
  kind?: string
  rules?: RouteRule[]
}

export interface DraftSimulateExclusion {
  provider_id: string
  provider_name: string
  reason: string
}

export interface DraftSimulateCandidate {
  id: string
  name: string
  priority: number
  weight: number
  status?: string
  models_supported?: string
  protocol?: string
  /** 仅看存在协议转换损失的请求。 */
  losses?: number
  /** success / client_error / upstream_error / timeout / gateway_rejected */
  outcome?: string
  selected: boolean
  excluded_reason?: string
}

export interface DraftSimulateResult {
  model_requested: string
  model_resolved: string
  matched_rule: { id: string; name: string } | null
  from_session_affinity: boolean
  bound_provider_id?: string
  candidates: DraftSimulateCandidate[]
  exclusions: DraftSimulateExclusion[]
  selected_provider_id?: string
  selected_protocol?: string
  notes?: string[]
}

/** 渠道详情聚合。 */
export interface ChannelResourceSummary {
  id: string
  title: string
  kind?: string
}

export interface ChannelDetail {
  provider: Provider
  health?: ProviderHealthRecord
  circuit?: CircuitBreakerItem
  quota?: ProviderQuota
  resources: ChannelResourceSummary[]
  updated_at?: string
  notices?: { id: string; title: string; level: string; content?: string; starts_at?: string; ends_at?: string }[]
  probe_history?: ProviderHealthRecord[]
  recent?: {
    success_rate?: number
    p95_ms?: number
    requests?: number
    samples?: number
  }
}

/** One recorded management action, from the audit table. */
export interface ManagementAction {
  id: string
  actor?: string
  provider_id?: string
  resource_id?: string
  action_id?: string
  entity_id?: string
  entity_name?: string
  status_code: number
  error?: string
  request?: Record<string, unknown>
  created_at: string
}

/** 可用于生成任务的模型能力。 */
export interface MediaModel {
  model: string
  kind: "image" | "video"
  provider_id: string
  provider_name: string
  modes?: string[]
}

/** 总览待处理事项。 */
export interface AttentionItem {
  id: string
  level: "danger" | "warn" | "info"
  title: string
  message: string
  object_type: string
  object_id?: string
  at?: string
  href?: string
}

/** 总览近期活动。 */
export interface ActivityItem {
  id: string
  kind: string
  title: string
  detail?: string
  at: string
  href?: string
  tone?: "ok" | "warn" | "danger" | "info"
}

/** 带统计窗口与样本数的服务质量指标。 */
export interface WindowMetric {
  window_seconds: number
  requests: number
  success_rate: number
  p95_ms: number
  samples: number
  since: string
}

/** 代理池节点。 */
export interface ProxyNode {
  id: string
  name: string
  url: string
  no_proxy?: string
  remark?: string
  status: "active" | "disabled"
  last_latency_ms: number
  last_check_at?: string
  last_error?: string
  created_at?: string
  updated_at?: string
  bound_provider_ids: string[]
  bound_count: number
}

export interface ProxyTestResult {
  id?: string
  ok: boolean
  latency_ms: number
  status_code: number
  error?: string
}

export type ModelAvailabilityState =
  | 'available'
  | 'rate_limited'
  | 'quota_exhausted'
  | 'auth_error'
  | 'model_not_found'
  | 'unavailable'
  | 'unknown'

export interface ModelHealthRecord {
  provider_id: string
  provider_name?: string
  model: string
  target_model?: string
  api_format?: string
  state: ModelAvailabilityState
  latency_ms: number
  status_code?: number
  error?: string
  probed_at: string
  mode: 'inference' | 'passive' | string
}
