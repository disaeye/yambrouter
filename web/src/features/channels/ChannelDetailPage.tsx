import { useMemo, useState } from "react";
import { Link, useNavigate, useParams, useSearchParams } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  ArrowLeft,
  Pencil,
  RefreshCw,
  RotateCw,
  Trash2,
  Zap,
} from "lucide-react";
import { api } from "../../lib/api";
import { queryKeys, useLiveQuery } from "../../lib/query";
import { formatAgo, formatDuration, formatMoney, formatPercent } from "../../lib/format";
import { circuitState, healthState, providerStatus } from "../../lib/status";
import { PageHeader } from "../../components/data/page";
import { DescriptionList, ProgressMeter, StatusBadge, FreshnessLabel, Timeline } from "../../components/data/display";
import { Tabs, TabPanel } from "../../components/ui/tabs";
import { Button } from "../../components/ui/button";
import { ConfirmDialog } from "../../components/ui/dialog";
import { EmptyState, InlineAlert, PageError, Skeleton } from "../../components/ui/feedback";
import { useToast } from "../../components/ui/toast";
import { readonlyReason, usePermissions } from "../../hooks/permissions";
import { ResourceTable } from "./ResourceTable";
import { QuotaCalibrateDialog, formatQuotaAmount, formatQuotaResetCountdown } from "./QuotaCalibrateDialog";

const TABS = ["overview", "accounts", "models", "health", "settings"] as const;
type TabId = (typeof TABS)[number];

export default function ChannelDetailPage() {
  const { channelId = "" } = useParams();
  const [params, setParams] = useSearchParams();
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const { toast } = useToast();
  const permissions = usePermissions();
  const writeBlocked = readonlyReason(permissions);
  const [deleteOpen, setDeleteOpen] = useState(false);
  const [calibrateOpen, setCalibrateOpen] = useState(false);

  const tabParam = params.get("tab");
  const tab: TabId = TABS.includes(tabParam as TabId) ? (tabParam as TabId) : "overview";

  const detailQuery = useQuery({
    queryKey: queryKeys.channel(channelId),
    queryFn: () => api.getChannelDetail(channelId),
    enabled: Boolean(channelId),
  });
  const actionsQuery = useQuery({
    queryKey: ["management-actions", channelId],
    queryFn: () => api.getManagementActions(channelId),
    enabled: Boolean(channelId),
  });
  const workbenchQuery = useLiveQuery(
    { queryKey: queryKeys.workbench, queryFn: () => api.getWorkbench() },
    15_000,
  );
  const proxiesQuery = useQuery({
    queryKey: queryKeys.proxies,
    queryFn: () => api.getProxies(),
    staleTime: 60_000,
  });

  const detail = detailQuery.data;
  const provider = detail?.provider;
  const channel = workbenchQuery.data?.channels.find((item) => item.provider_id === channelId);
  const accounts = channel?.accounts;

  const action = useMutation({
    mutationFn: (kind: "ping" | "quota" | "toggle" | "reset") => {
      if (!provider) throw new Error("渠道尚未加载");
      if (kind === "ping") return api.pingProvider(provider.id);
      if (kind === "quota") return api.fetchProviderQuota(provider.id);
      if (kind === "reset") return api.resetCircuit(provider.id);
      return api.saveProvider({
        ...provider,
        status: provider.status === "disabled" ? "active" : "disabled",
        expected_updated_at: provider.updated_at,
      });
    },
    onSuccess: async () => {
      toast({ tone: "success", title: "渠道动作已完成" });
      await queryClient.invalidateQueries({ queryKey: queryKeys.channel(channelId) });
      await queryClient.invalidateQueries({ queryKey: queryKeys.workbench });
      await queryClient.invalidateQueries({ queryKey: queryKeys.providers });
    },
    onError: (error) =>
      toast({ tone: "error", title: "动作失败", description: error instanceof Error ? error.message : "未知错误" }),
  });

  const deleteMutation = useMutation({
    mutationFn: () => api.deleteProvider(channelId),
    onSuccess: async () => {
      toast({ tone: "success", title: "渠道已删除" });
      await queryClient.invalidateQueries({ queryKey: queryKeys.providers });
      navigate("/channels");
    },
    onError: (error) =>
      toast({ tone: "error", title: "删除失败", description: error instanceof Error ? error.message : "未知错误" }),
  });

  const models = useMemo(
    () =>
      (provider?.models_supported ?? "")
        .split(/[,\s]+/)
        .map((model) => model.trim())
        .filter(Boolean),
    [provider?.models_supported],
  );

  const setTab = (next: string) => {
    const updated = new URLSearchParams(params);
    if (next === "overview") updated.delete("tab");
    else updated.set("tab", next);
    setParams(updated, { replace: true });
  };

  if (detailQuery.isPending) {
    return (
      <div className="space-y-4">
        <Skeleton className="h-8 w-72" />
        <Skeleton className="h-28" />
        <Skeleton className="h-64" />
      </div>
    );
  }

  if (detailQuery.isError) {
    return <PageError message={detailQuery.error.message} onRetry={() => void detailQuery.refetch()} />;
  }

  if (!detail || !provider) {
    return <EmptyState title="渠道不存在" description="该渠道可能已经被删除。" action={<Button onClick={() => navigate("/channels")}>返回渠道列表</Button>} />;
  }

  const quota = detail.quota ?? channel?.quota ?? provider.quota;
  const health = detail.health;
  const circuit = detail.circuit;

  return (
    <div className="space-y-4">
      <PageHeader
        title={
          <span className="flex flex-wrap items-center gap-2.5">
            {provider.name}
            <StatusBadge status={providerStatus(provider.status)} />
            <StatusBadge status={healthState(health?.state)} />
          </span>
        }
        breadcrumbs={[{ label: "渠道管理", to: "/channels" }, { label: provider.name }]}
        description={`${provider.driver} · ${provider.base_url}`}
        meta={
          <>
            <FreshnessLabel updatedAt={detailQuery.dataUpdatedAt} refreshing={detailQuery.isFetching} />
            <span>优先级 P{provider.priority} · 权重 {provider.weight}</span>
            {accounts && <span>可用账号 {accounts.ready}/{accounts.ready + accounts.cooldown + accounts.disabled}</span>}
          </>
        }
        actions={
          <>
            <Button size="sm" icon={<Zap className="h-3.5 w-3.5" />} loading={action.isPending} onClick={() => action.mutate("ping")}>
              探活
            </Button>
            <Button size="sm" icon={<RefreshCw className="h-3.5 w-3.5" />} onClick={() => action.mutate("quota")}>
              同步余额
            </Button>
            <Link
              to={`/channels/${provider.id}/edit`}
              aria-disabled={!permissions.canWrite}
              title={writeBlocked}
              onClick={(event) => {
                if (!permissions.canWrite) event.preventDefault();
              }}
              className={`inline-flex h-8 items-center gap-1.5 rounded-[var(--radius-control)] border border-brand bg-brand px-3 text-[12px] font-medium text-on-brand ${
                permissions.canWrite ? "" : "pointer-events-none opacity-50"
              }`}
            >
              <Pencil className="h-3.5 w-3.5" />
              编辑配置
            </Link>
          </>
        }
      />

      {!permissions.canWrite && (
        <InlineAlert tone="warn" title="只读令牌">
          {writeBlocked}。可以查看渠道信息与探活，但不能修改配置或执行操作。
        </InlineAlert>
      )}

      {provider.status === "circuit_broken" && (
        <InlineAlert
          tone="danger"
          title="渠道已被熔断隔离"
          action={
            <Button
              size="sm"
              variant="danger"
              icon={<RotateCw className="h-3.5 w-3.5" />}
              disabled={!permissions.canWrite}
              title={writeBlocked}
              onClick={() => action.mutate("reset")}
            >
              重置熔断
            </Button>
          }
        >
          连续失败达到阈值后网关停止向该渠道调度。确认上游恢复后可以手动重置。
        </InlineAlert>
      )}

      <Tabs
        value={tab}
        onValueChange={setTab}
        items={[
          { id: "overview", label: "概览" },
          { id: "accounts", label: "账号与资源" },
          { id: "models", label: "模型与协议", count: models.length },
          { id: "health", label: "健康与容灾" },
          { id: "settings", label: "设置" },
        ]}
      >
        <TabPanel value="overview">
          <div className="grid gap-4 lg:grid-cols-[minmax(0,1fr)_360px]">
            <section className="space-y-4 rounded-[var(--radius-panel)] border border-line bg-surface p-4">
              <h2 className="text-[16px] font-semibold text-ink">连接信息</h2>
              <DescriptionList
                items={[
                  { label: "渠道类型", value: provider.driver, mono: true },
                  { label: "出口协议", value: provider.protocol, mono: true },
                  { label: "Base URL", value: provider.base_url, mono: true, fullWidth: true },
                  { label: "并发上限", value: provider.concurrency_limit || "不限", mono: true },
                  { label: "创建时间", value: provider.created_at ?? "—" },
                ]}
              />
              <div>
                <h3 className="mb-2 text-[13px] font-medium text-ink">最近错误</h3>
                {health?.last_error ? (
                  <InlineAlert tone="warn">{health.last_error}</InlineAlert>
                ) : (
                  <p className="text-[12px] text-ink-3">没有记录到失败。</p>
                )}
              </div>
            </section>

            <aside className="space-y-4">
              <section className="rounded-[var(--radius-panel)] border border-line bg-surface p-4">
                <div className="mb-3 flex items-center justify-between gap-2">
                  <h2 className="text-[13px] font-medium text-ink">余额与用量窗口</h2>
                  <Button
                    size="sm"
                    variant="ghost"
                    disabled={!permissions.canWrite}
                    title={writeBlocked}
                    onClick={() => setCalibrateOpen(true)}
                  >
                    校准窗口
                  </Button>
                </div>
                {quota ? (
                  <>
                    <p className="mono text-[24px] font-semibold text-ink">
                      {formatQuotaAmount(quota)}
                    </p>
                    <p className="text-[12px] text-ink-3">
                      总额 {quota.window_metric === "requests" ? `${Math.round(quota.total)} 次` : quota.window_metric === "tokens" || quota.type === "tokens" ? `${Math.round(quota.total)} tok` : formatMoney(quota.total, quota.currency)}
                      {quota.reset_at ? ` · ${formatQuotaResetCountdown(quota.reset_at)}` : ""}
                      {quota.expires_at ? ` · 到期 ${quota.expires_at}` : ""}
                    </p>
                    <ProgressMeter
                      className="mt-3"
                      value={quota.usage_percent}
                      tone={quota.is_depleted ? "danger" : quota.usage_percent > 80 ? "warn" : "ok"}
                      label={quota.calibrated_source === "manual" ? "已用（手动校准）" : quota.window_kind ? `窗口已用 (${quota.window_kind})` : "已用"}
                    />
                  </>
                ) : (
                  <p className="text-[12px] text-ink-3">暂无余额数据，可点击「同步余额」或「校准窗口」。</p>
                )}
              </section>

              <section className="rounded-[var(--radius-panel)] border border-line bg-surface p-4">
                <h2 className="mb-3 text-[13px] font-medium text-ink">健康摘要</h2>
                <DescriptionList
                  columns={1}
                  items={[
                    { label: "探测状态", value: <StatusBadge status={healthState(health?.state)} /> },
                    { label: "熔断状态", value: <StatusBadge status={circuitState(circuit?.state)} /> },
                    { label: "最近延迟", value: health?.last_latency_ms ? formatDuration(health.last_latency_ms) : "—", mono: true },
                    { label: "连续失败", value: health?.consecutive_failures ?? 0, mono: true },
                  ]}
                />
                {circuit && (
                  <Button
                    className="mt-3"
                    size="sm"
                    variant="warn"
                    disabled={!permissions.canWrite}
                    title={writeBlocked}
                    onClick={() => action.mutate("reset")}
                    icon={<RotateCw className="h-3.5 w-3.5" />}
                  >
                    重置熔断计数
                  </Button>
                )}
              </section>

              <section className="rounded-[var(--radius-panel)] border border-line bg-surface p-4">
                <h2 className="mb-3 text-[13px] font-medium text-ink">最近 24 小时</h2>
                <DescriptionList
                  columns={1}
                  items={[
                    {
                      label: "成功率",
                      value: detail.recent?.samples ? formatPercent(detail.recent.success_rate ?? 0) : "暂无样本",
                      mono: Boolean(detail.recent?.samples),
                    },
                    {
                      label: "P95 延迟",
                      value: detail.recent?.samples ? formatDuration(detail.recent.p95_ms ?? 0) : "—",
                      mono: true,
                    },
                    { label: "请求量", value: detail.recent?.requests ?? 0, mono: true },
                    { label: "延迟样本", value: detail.recent?.samples ?? 0, mono: true },
                  ]}
                />
              </section>

              {(detail.notices ?? []).length > 0 && (
                <section className="rounded-[var(--radius-panel)] border border-line bg-surface p-4">
                  <h2 className="mb-3 text-[13px] font-medium text-ink">维护公告</h2>
                  <ul className="space-y-2">
                    {detail.notices?.map((notice) => (
                      <li key={notice.id} className="rounded-[5px] border border-line px-2.5 py-2 text-[12px]">
                        <p className="font-medium text-ink">{notice.title}</p>
                        {notice.content && <p className="text-ink-2">{notice.content}</p>}
                      </li>
                    ))}
                  </ul>
                </section>
              )}

              <section className="rounded-[var(--radius-panel)] border border-line bg-surface p-4">
                <div className="flex items-center justify-between">
                  <h2 className="text-[13px] font-medium text-ink">管理动作</h2>
                  <Link to={`/access/actions?provider_id=${provider.id}`} className="text-[12px] text-brand hover:underline">
                    全部
                  </Link>
                </div>
                {(actionsQuery.data?.items ?? []).length === 0 ? (
                  <p className="mt-2 text-[12px] text-ink-3">还没有管理动作。</p>
                ) : (
                  <ul className="mt-2 divide-y divide-line">
                    {(actionsQuery.data?.items ?? []).slice(0, 5).map((item) => (
                      <li key={item.id} className="flex items-center justify-between gap-2 py-1.5 text-[12px]">
                        <span className="min-w-0 truncate text-ink">
                          {item.action_id} · {item.actor || "unknown"}
                        </span>
                        <span className={item.status_code >= 400 ? "text-danger" : "text-ok"}>
                          {item.status_code}
                        </span>
                        <span className="mono shrink-0 text-[11px] text-ink-3">{formatAgo(item.created_at)}</span>
                      </li>
                    ))}
                  </ul>
                )}
              </section>
            </aside>
          </div>
        </TabPanel>

        <TabPanel value="accounts">
          {detail.resources.length === 0 ? (
            <EmptyState
              title="这个渠道没有声明管理资源"
              description="插件没有提供账号池或余额资源；余额仍可以在概览中查看。"
            />
          ) : (
            <div className="space-y-6">
              {detail.resources.map((resource) => (
                <ResourceTable
                  key={resource.id}
                  providerId={provider.id}
                  resourceId={resource.id}
                  title={resource.title}
                />
              ))}
            </div>
          )}
        </TabPanel>

        <TabPanel value="models">
          <div className="grid gap-4 lg:grid-cols-2">
            <section className="rounded-[var(--radius-panel)] border border-line bg-surface p-4">
              <h2 className="text-[16px] font-semibold text-ink">支持的模型</h2>
              <p className="mt-1 text-[12px] text-ink-3">通配符按规则匹配。</p>
              <div className="mt-3 flex flex-wrap gap-1.5">
                {models.length === 0 ? (
                  <span className="text-[12px] text-ink-3">未配置模型</span>
                ) : (
                  models.map((model) => (
                    <span key={model} className="mono rounded-full border border-line bg-surface-2 px-2 py-0.5 text-[12px] text-ink-2">
                      {model}
                    </span>
                  ))
                )}
              </div>
              {Object.keys(provider.meta?.model_redirects ?? {}).length > 0 && (
                <div className="mt-4 border-t border-line pt-3">
                  <h3 className="mb-2 text-[13px] font-medium text-ink">模型别名重定向</h3>
                  <div className="space-y-1.5">
                    {Object.entries(provider.meta?.model_redirects ?? {}).map(([src, dst]) => (
                      <div key={src} className="flex items-center justify-between gap-2 text-[12px]">
                        <span className="mono text-ink-2">{src}</span>
                        <span className="mono text-ink-3">→ {dst}</span>
                      </div>
                    ))}
                  </div>
                </div>
              )}
            </section>

            <section className="rounded-[var(--radius-panel)] border border-line bg-surface p-4">
              <h2 className="text-[16px] font-semibold text-ink">能力面</h2>
              <div className="mt-3 space-y-2 text-[13px]">
                {(provider.endpoints ?? []).length === 0 ? (
                  <p className="text-[12px] text-ink-3">由主协议 {provider.protocol} 推导。</p>
                ) : (
                  provider.endpoints?.map((endpoint) => (
                    <div key={endpoint.api_format} className="flex items-center justify-between border-b border-line pb-1.5 last:border-0">
                      <span className="mono text-ink-2">{endpoint.api_format}</span>
                      <span className="mono text-[12px] text-ink-3">{endpoint.path || "默认路径"}</span>
                    </div>
                  ))
                )}
              </div>
              {(provider.model_protocols ?? []).length > 0 && (
                <div className="mt-4">
                  <h3 className="mb-2 text-[13px] font-medium text-ink">模型级协议覆盖</h3>
                  <div className="space-y-1.5">
                    {provider.model_protocols?.map((entry) => (
                      <div key={entry.model} className="flex items-center justify-between gap-2 text-[12px]">
                        <span className="mono truncate text-ink-2">{entry.model}</span>
                        <span className="mono text-ink-3">{entry.api_formats.join(" → ")}</span>
                      </div>
                    ))}
                  </div>
                </div>
              )}
            </section>
          </div>
        </TabPanel>

        <TabPanel value="health">
          <div className="grid gap-4 lg:grid-cols-2">
            <section className="rounded-[var(--radius-panel)] border border-line bg-surface p-4">
              <h2 className="mb-3 text-[16px] font-semibold text-ink">探测记录</h2>
              {health ? (
                <DescriptionList
                  items={[
                    { label: "状态", value: <StatusBadge status={healthState(health.state)} /> },
                    { label: "最近探测", value: health.last_probe_at ?? "—" },
                    { label: "最近成功", value: health.last_success_at ?? "—" },
                    { label: "最近延迟", value: health.last_latency_ms ? formatDuration(health.last_latency_ms) : "—", mono: true },
                    { label: "连续失败", value: health.consecutive_failures, mono: true },
                    { label: "连续成功", value: health.consecutive_successes, mono: true },
                    { label: "探测次数", value: health.total_probes, mono: true },
                    { label: "失败次数", value: health.total_failures, mono: true },
                  ]}
                />
              ) : (
                <p className="text-[12px] text-ink-3">还没有探测记录。点击“探活”会立即执行一次。</p>
              )}
            </section>

            <section className="rounded-[var(--radius-panel)] border border-line bg-surface p-4">
              <h2 className="mb-3 text-[16px] font-semibold text-ink">熔断状态</h2>
              {circuit ? (
                <>
                  <DescriptionList
                    items={[
                      { label: "状态", value: <StatusBadge status={circuitState(circuit.state)} /> },
                      { label: "失败计数", value: circuit.failures, mono: true },
                      { label: "最近失败", value: circuit.last_failure ?? "—" },
                    ]}
                  />
                  <Button
                    className="mt-3"
                    size="sm"
                    variant="warn"
                    disabled={!permissions.canWrite}
                    title={writeBlocked}
                    icon={<RotateCw className="h-3.5 w-3.5" />}
                    onClick={() => action.mutate("reset")}
                  >
                    重置熔断
                  </Button>
                </>
              ) : (
                <p className="text-[12px] text-ink-3">没有熔断记录。渠道可能从未失败，或熔断器未启用。</p>
              )}
            </section>
          </div>

          <section className="mt-4 rounded-[var(--radius-panel)] border border-line bg-surface p-4">
            <h2 className="mb-3 text-[16px] font-semibold text-ink">探测历史</h2>
            {(detail.probe_history ?? []).length === 0 ? (
              <p className="text-[12px] text-ink-3">还没有探测历史。探活后这里会出现最近 20 次记录。</p>
            ) : (
              <Timeline
                items={[...(detail.probe_history ?? [])]
                  .reverse()
                  .map((record, index) => ({
                    id: `${record.last_probe_at ?? "unknown"}-${index}`,
                    title: (
                      <span className="flex items-center gap-2">
                        <StatusBadge status={healthState(record.state)} />
                        <span className="mono text-[11px] text-ink-3">
                          {record.last_latency_ms ? formatDuration(record.last_latency_ms) : "—"}
                        </span>
                      </span>
                    ),
                    detail: record.last_error ? <span className="text-danger">{record.last_error}</span> : undefined,
                    time: record.last_probe_at ? formatAgo(record.last_probe_at) : "—",
                    tone: record.state === "unhealthy" ? "danger" : record.state === "degraded" ? "warn" : "ok",
                  }))}
              />
            )}
          </section>
        </TabPanel>

        <TabPanel value="settings">
          <div className="space-y-4">
            <section className="rounded-[var(--radius-panel)] border border-line bg-surface p-4">
              <h2 className="text-[16px] font-semibold text-ink">配置</h2>
              <DescriptionList
                className="mt-3"
                items={[
                  { label: "渠道 ID", value: <span className="mono">{provider.id}</span> },
                  { label: "驱动", value: <span className="mono">{provider.driver}</span> },
                  { label: "状态", value: <StatusBadge status={providerStatus(provider.status)} /> },
                  { label: "会话粘性", value: provider.session_sticky ? "开启" : "关闭" },
                  {
                    label: "出站代理",
                    value: provider.meta?.proxy_id
                      ? `代理池: ${proxiesQuery.data?.items.find((n) => n.id === provider.meta?.proxy_id)?.name ?? provider.meta.proxy_id}`
                      : provider.meta?.proxy_url || "直连（未配置）",
                    mono: true,
                    fullWidth: true,
                  },
                  { label: "透传客户端 IP", value: provider.meta?.preserve_client_ip ? "开启" : "关闭" },
                  { label: "限频 RPM", value: provider.meta?.rate_limit_rpm ?? "不限", mono: true },
                  { label: "测试模型", value: provider.meta?.test_model ?? "未设置", mono: true },
                ]}
              />
            </section>

            <section className="rounded-[var(--radius-panel)] border border-line bg-surface p-4">
              <h2 className="text-[16px] font-semibold text-ink">状态与删除</h2>
              <p className="mt-1 text-[12px] text-ink-3">
                停用会立即把渠道从调度中移除；删除同时移除账号资源缓存。
              </p>
              <div className="mt-3 flex flex-wrap gap-2">
                <Button
                  variant="warn"
                  disabled={!permissions.canWrite}
                  title={writeBlocked}
                  onClick={() => action.mutate("toggle")}
                  loading={action.isPending}
                >
                  {provider.status === "disabled" ? "启用渠道" : "停用渠道"}
                </Button>
                <Button
                  variant="danger"
                  disabled={!permissions.canWrite}
                  title={writeBlocked}
                  icon={<Trash2 className="h-3.5 w-3.5" />}
                  onClick={() => setDeleteOpen(true)}
                >
                  删除渠道
                </Button>
              </div>
            </section>
          </div>
        </TabPanel>
      </Tabs>

      <Link to="/channels" className="inline-flex items-center gap-1 text-[12px] text-ink-3 hover:text-ink">
        <ArrowLeft className="h-3.5 w-3.5" />
        返回渠道列表
      </Link>

      <ConfirmDialog
        open={deleteOpen}
        onOpenChange={setDeleteOpen}
        title="删除渠道"
        message={`确定删除渠道「${provider.name}」吗？`}
        impact={["引用它的路由规则会失去这个目标", "历史请求与审计记录保留", "账号资源缓存会一起删除"]}
        confirmLabel="确认删除"
        loading={deleteMutation.isPending}
        onConfirm={() => deleteMutation.mutate()}
      />

      <QuotaCalibrateDialog
        open={calibrateOpen}
        onOpenChange={setCalibrateOpen}
        providerId={provider.id}
        providerName={provider.name}
        quota={quota}
      />
    </div>
  );
}
