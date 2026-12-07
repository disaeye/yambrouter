import { useMemo, useState } from "react";
import { Link, useNavigate } from "react-router-dom";
import { useQueryClient } from "@tanstack/react-query";
import {
  AlertTriangle,
  ArrowRight,
  CheckCircle2,
  Image as ImageIcon,
  MessageSquare,
  Plus,
  RefreshCw,
  Server,
  ShieldCheck,
  SlidersHorizontal,
} from "lucide-react";
import { api } from "../../lib/api";
import { queryKeys, useLiveQuery } from "../../lib/query";
import { formatAgo, formatMoney, formatPercent, formatTokens, formatDuration } from "../../lib/format";
import { healthState, httpStatus, providerStatus, TONE_CLASS } from "../../lib/status";
import { PageHeader } from "../../components/data/page";
import { Metric, StatusBadge, FreshnessLabel } from "../../components/data/display";
import { TrendChart, DistributionBars } from "../../components/data/charts";
import { DataTable } from "../../components/data/table";
import type { Column } from "../../components/data/table";
import { EmptyState, InlineAlert, PageError, SkeletonCards } from "../../components/ui/feedback";
import { Button } from "../../components/ui/button";
import { readonlyReason, usePermissions } from "../../hooks/permissions";
import { QuotaCalibrateDialog, formatQuotaAmount, formatQuotaResetCountdown } from "../channels/QuotaCalibrateDialog";
import type { AttentionItem, DecisionLog, GenerationTask, WorkbenchChannel } from "../../types";

function channelAttention(channel: WorkbenchChannel): AttentionItem | null {
  if (channel.status === "circuit_broken") {
    return {
      id: `channel-${channel.provider_id}`,
      level: "danger",
      title: channel.provider_name,
      message: channel.last_error || "连续失败后被熔断隔离",
      object_type: "channel",
      object_id: channel.provider_id,
      at: channel.last_probe_at,
      href: `/channels/${channel.provider_id}`,
    };
  }
  if (channel.health_state === "unhealthy") {
    return {
      id: `health-${channel.provider_id}`,
      level: "warn",
      title: channel.provider_name,
      message: channel.last_error || "探测连续失败",
      object_type: "channel",
      object_id: channel.provider_id,
      at: channel.last_probe_at,
      href: `/channels/${channel.provider_id}?tab=health`,
    };
  }
  if (channel.quota && channel.quota.is_depleted) {
    return {
      id: `quota-${channel.provider_id}`,
      level: "warn",
      title: channel.provider_name,
      message: `余额耗尽${channel.quota.error_message ? `：${channel.quota.error_message}` : ""}`,
      object_type: "channel",
      object_id: channel.provider_id,
      href: `/channels/${channel.provider_id}`,
    };
  }
  return null;
}

export default function OverviewPage() {
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const permissions = usePermissions();
  const writeBlocked = readonlyReason(permissions);
  const [calibrateChannel, setCalibrateChannel] = useState<WorkbenchChannel | null>(null);

  const overviewQuery = useLiveQuery(
    { queryKey: queryKeys.overview, queryFn: () => api.getOverview() },
    15_000,
  );
  const workbenchQuery = useLiveQuery(
    { queryKey: queryKeys.workbench, queryFn: () => api.getWorkbench() },
    15_000,
  );
  const seriesQuery = useLiveQuery(
    {
      queryKey: ["overview-series", 24],
      queryFn: () => api.getOverviewSeries(24),
    },
    60_000,
  );
  const failedLogsQuery = useLiveQuery(
    {
      queryKey: queryKeys.logs({ limit: 5, status_class: 5 }),
      queryFn: () => api.getLogs({ limit: 5, status_class: 5 }),
    },
    30_000,
  );
  const runningTasksQuery = useLiveQuery(
    {
      queryKey: queryKeys.generations({ state: "running" }),
      queryFn: () => api.getGenerationTasks({ state: "running" }),
    },
    30_000,
  );
  const costQuery = useLiveQuery(
    {
      queryKey: queryKeys.cost(24),
      queryFn: () => api.getCostReport(24),
    },
    60_000,
  );
  const projectsQuery = useLiveQuery(
    { queryKey: queryKeys.projects, queryFn: () => api.getProjects() },
    60_000,
  );
  const successLogsQuery = useLiveQuery(
    {
      queryKey: queryKeys.logs({ limit: 1, status_class: 2 }),
      queryFn: () => api.getLogs({ limit: 1, status_class: 2 }),
    },
    60_000,
  );

  const overview = overviewQuery.data;
  const workbench = workbenchQuery.data;
  const channels = useMemo(() => workbench?.channels ?? [], [workbench?.channels]);
  const loading = overviewQuery.isPending || workbenchQuery.isPending;
  const refreshing = overviewQuery.isFetching || workbenchQuery.isFetching;

  const attention = useMemo<AttentionItem[]>(() => {
    const items: AttentionItem[] = [];
    for (const alert of workbench?.alerts ?? []) {
      items.push({
        id: alert.id ?? `alert-${alert.source}-${alert.source_name}-${alert.message}`,
        level: alert.level,
        title: alert.source_name,
        message: alert.message,
        object_type: alert.object_type ?? alert.source,
        at: alert.at,
        href: alert.href ?? (alert.source ? `/channels/${alert.source}` : "/requests?status_class=5"),
      });
    }
    for (const channel of channels) {
      const item = channelAttention(channel);
      if (item) items.push(item);
    }
    if ((costQuery.data?.report.unpriced_requests ?? 0) > 0) {
      items.push({
        id: "unpriced",
        level: "warn",
        title: "未定价请求",
        message: `${costQuery.data?.report.unpriced_requests} 个请求没有价格，合计金额未包含它们`,
        object_type: "pricing",
        href: "/cost/prices",
      });
    }
    for (const project of projectsQuery.data ?? []) {
      if (project.is_depleted) {
        items.push({
          id: `project-depleted-${project.project_id}`,
          level: "danger",
          title: `项目额度耗尽 · ${project.project_name}`,
          message: "成员密钥的请求会被拒绝，直到提高预算或重置用量",
          object_type: "project",
          object_id: project.project_id,
          href: `/quotas/projects/${project.project_id}`,
        });
      }
    }
    const seen = new Set<string>();
    return items
      .filter((item) => {
        if (seen.has(item.id)) return false;
        seen.add(item.id);
        return true;
      })
      .sort((a, b) => (a.level === "danger" ? -1 : b.level === "danger" ? 1 : 0))
      .slice(0, 8);
  }, [channels, costQuery.data?.report.unpriced_requests, projectsQuery.data, workbench?.alerts]);

  const seriesPoints = useMemo(
    () =>
      (seriesQuery.data?.points ?? []).map((point) => ({
        label: new Date(point.bucket).toLocaleTimeString("zh-CN", { hour: "2-digit", minute: "2-digit" }),
        value: point.requests,
        secondary: point.errors,
        at: point.bucket,
      })),
    [seriesQuery.data?.points],
  );

  const windowMetric = seriesQuery.data?.window;

  const metricDelta = (current?: number, previous?: number, lowerIsBetter = false) => {
    if (current === undefined || previous === undefined || previous === 0) return undefined;
    const change = ((current - previous) / previous) * 100;
    return {
      direction: change >= 0 ? ("up" as const) : ("down" as const),
      label: `${Math.abs(change).toFixed(1)}%`,
      good: lowerIsBetter ? change <= 0 : change >= 0,
    };
  };

  const successRate =
    overview?.error_rate !== undefined ? Math.max(0, 100 - overview.error_rate * 100) : undefined;
  const unpricedCount = costQuery.data?.report.unpriced_requests ?? 0;
  const runningTasks = runningTasksQuery.data?.items ?? [];

  const channelColumns: Column<WorkbenchChannel>[] = [
    {
      id: "name",
      header: "渠道",
      cell: (channel) => (
        <div className="min-w-0">
          <Link to={`/channels/${channel.provider_id}`} className="font-medium text-ink hover:text-brand">
            {channel.provider_name}
          </Link>
          <p className="mono text-[12px] text-ink-3">
            {channel.driver} · P{channel.priority}
          </p>
        </div>
      ),
    },
    {
      id: "status",
      header: "状态",
      cell: (channel) => <StatusBadge status={providerStatus(channel.status as never)} />,
    },
    {
      id: "health",
      header: "健康",
      cell: (channel) => <StatusBadge status={healthState(channel.health_state as never)} />,
    },
    {
      id: "success",
      header: "成功率",
      align: "right",
      cell: (channel) =>
        channel.samples ? (
          <span className="mono">{formatPercent(channel.success_rate ?? 0)}</span>
        ) : (
          <span className="text-ink-3">—</span>
        ),
    },
    {
      id: "accounts",
      header: "账号 / 冷却",
      align: "right",
      cell: (channel) =>
        channel.accounts ? (
          <span className="mono">
            {channel.accounts.ready}/{channel.accounts.ready + channel.accounts.cooldown + channel.accounts.disabled}
            {channel.cooldown_accounts ? <span className="ml-1 text-warn">· 冷却 {channel.cooldown_accounts}</span> : null}
          </span>
        ) : (
          <span className="text-ink-3">—</span>
        ),
    },
    {
      id: "latency",
      header: "P95",
      align: "right",
      cell: (channel) =>
        channel.samples ? (
          <span className="mono">{formatDuration(channel.p95_ms ?? 0)}</span>
        ) : (
          <span className="mono text-ink-3">{channel.latency_ms ? formatDuration(channel.latency_ms) : "—"}</span>
        ),
    },
    {
      id: "quota",
      header: "余额 / 窗口",
      align: "right",
      cell: (channel) => {
        if (!channel.quota) return <span className="text-ink-3">—</span>;
        const countdown = formatQuotaResetCountdown(channel.quota.reset_at);
        return (
          <div className="text-right">
            <span className={channel.quota.is_depleted ? "font-medium text-danger" : "mono text-ink"}>
              {formatQuotaAmount(channel.quota)}
            </span>
            {countdown && <p className="mono text-[12px] text-ink-3">{countdown}</p>}
          </div>
        );
      },
    },
    {
      id: "actions",
      header: <span className="sr-only">操作</span>,
      align: "right",
      cell: (channel) => (
        <div className="flex items-center justify-end gap-2" onClick={(event) => event.stopPropagation()}>
          <button
            type="button"
            disabled={!permissions.canWrite}
            title={writeBlocked}
            onClick={() => setCalibrateChannel(channel)}
            className="inline-flex items-center gap-1 text-[12px] text-ink-2 hover:text-brand disabled:cursor-not-allowed disabled:opacity-45"
          >
            <SlidersHorizontal className="h-3.5 w-3.5" />
            校准
          </button>
          <Link
            to={`/models?provider=${encodeURIComponent(channel.provider_id)}`}
            className="text-[12px] text-ink-2 hover:text-brand"
          >
            拨测
          </Link>
        </div>
      ),
    },
  ];

  return (
    <div className="space-y-5">
      <PageHeader
        title="运行总览"
        description="先看需要处理的事项，再看服务质量与成本；每个异常都可以进入具体请求或渠道。"
        meta={
          <>
            <FreshnessLabel updatedAt={overviewQuery.dataUpdatedAt} refreshing={refreshing} />
            {overview && <span>运行 {formatDuration(overview.uptime_seconds * 1000)}</span>}
            {overview?.active_sessions !== undefined && <span>活跃会话 {overview.active_sessions}</span>}
          </>
        }
        actions={
          <>
            <Button
              size="sm"
              onClick={() => {
                void queryClient.invalidateQueries({ queryKey: queryKeys.overview });
                void queryClient.invalidateQueries({ queryKey: queryKeys.workbench });
                void seriesQuery.refetch();
              }}
              icon={<RefreshCw className={refreshing ? "h-3.5 w-3.5 animate-spin" : "h-3.5 w-3.5"} />}
            >
              刷新
            </Button>
            <Link
              to="/playground"
              className="inline-flex h-8 items-center gap-1.5 rounded-[var(--radius-control)] border border-line bg-surface px-3 text-[12px] font-medium text-ink transition-colors hover:border-line-2 hover:bg-surface-2"
            >
              <MessageSquare className="h-3.5 w-3.5" />
              对话调试
            </Link>
            <Link
              to="/channels/new/edit"
              aria-disabled={!permissions.canWrite}
              title={writeBlocked}
              onClick={(event) => {
                if (!permissions.canWrite) event.preventDefault();
              }}
              className={`inline-flex h-8 items-center gap-1.5 rounded-[var(--radius-control)] border border-brand bg-brand px-3 text-[12px] font-medium text-on-brand hover:bg-brand/90 ${
                permissions.canWrite ? "" : "pointer-events-none opacity-50"
              }`}
            >
              <Plus className="h-3.5 w-3.5" />
              接入渠道
            </Link>
          </>
        }
      />

      {!loading && !successLogsQuery.isPending && (successLogsQuery.data?.total ?? 0) === 0 && (
        <section className="rounded-[var(--radius-panel)] border border-brand/30 bg-brand/5 p-5">
          <div className="flex flex-wrap items-start justify-between gap-3">
            <div>
              <h2 className="text-[16px] font-semibold text-ink">完成首次成功调用</h2>
              <p className="mt-1 max-w-2xl text-[13px] leading-relaxed text-ink-2">
                {channels.length === 0
                  ? "还没有上游渠道。按下面三步完成后，总览才会显示真实流量、余额与成本。"
                  : "渠道已接入，但还没有成功请求。检查协议与密钥后，在调试台发出第一次调用。"}
              </p>
            </div>
            <Link
              to="/getting-started"
              className="inline-flex h-8 items-center gap-1.5 rounded-[var(--radius-control)] border border-brand bg-brand px-3 text-[12px] font-medium text-on-brand"
            >
              打开接入指南
              <ArrowRight className="h-3.5 w-3.5" />
            </Link>
          </div>
          <ol className="mt-4 grid divide-y divide-line overflow-hidden rounded-[var(--radius-panel)] border border-line bg-surface md:grid-cols-3 md:divide-x md:divide-y-0">
            {[
              { step: "1", title: "接入上游渠道", desc: "填写地址与凭据，获取模型并保存。", to: "/channels/new/edit" },
              { step: "2", title: "创建客户端密钥", desc: "客户端用这把密钥访问网关。", to: "/access/api-keys?create=1" },
              { step: "3", title: "发出首次调用", desc: "在调试台或客户端完成一次成功请求。", to: "/getting-started" },
            ].map((item) => (
              <li key={item.step}>
                <Link
                  to={item.to}
                  className="flex h-full items-start gap-3 p-3.5 transition-colors hover:bg-surface-2/60"
                >
                  <span className="mono flex h-6 w-6 shrink-0 items-center justify-center rounded-full bg-brand text-[12px] font-semibold text-on-brand">
                    {item.step}
                  </span>
                  <span className="min-w-0">
                    <span className="block text-[13px] font-medium text-ink">{item.title}</span>
                    <span className="mt-0.5 block text-[12px] leading-relaxed text-ink-2">{item.desc}</span>
                  </span>
                </Link>
              </li>
            ))}
          </ol>
        </section>
      )}

      {workbenchQuery.isError && (
        <InlineAlert
          tone="danger"
          title="渠道与告警加载失败"
          action={<Button size="sm" onClick={() => void workbenchQuery.refetch()}>重试</Button>}
        >
          {workbenchQuery.error.message}
        </InlineAlert>
      )}

      <section aria-labelledby="attention-title" className="space-y-2">
        <div className="flex items-center justify-between">
          <h2 id="attention-title" className="text-[16px] font-semibold text-ink">
            待处理事项
          </h2>
          <span className="text-[12px] text-ink-3">{attention.length} 项需要关注</span>
        </div>
        {loading ? (
          <SkeletonCards count={3} />
        ) : attention.length === 0 ? (
          <div className="flex items-center gap-3 rounded-[var(--radius-panel)] border border-ok/25 bg-ok/5 px-4 py-3">
            <CheckCircle2 className="h-4 w-4 text-ok" />
            <p className="text-[13px] text-ink-2">当前没有需要处理的异常。数据每 15 秒刷新。</p>
          </div>
        ) : (
          <ul className="divide-y divide-line overflow-hidden rounded-[var(--radius-panel)] border border-line bg-surface">
            {attention.map((item) => {
              const tone = TONE_CLASS[item.level === "danger" ? "danger" : item.level === "warn" ? "warn" : "info"];
              return (
                <li key={item.id}>
                  <Link
                    to={item.href ?? "/requests"}
                    className="flex items-center gap-3 px-4 py-2.5 transition-colors hover:bg-surface-2/60"
                  >
                    <span className={`h-2 w-2 shrink-0 rounded-full ${tone.dot}`} aria-hidden />
                    <div className="min-w-0 flex-1">
                      <p className="truncate text-[13px] font-medium text-ink">{item.title}</p>
                      <p className="truncate text-[12px] text-ink-2">{item.message}</p>
                    </div>
                    {item.at && <span className="mono shrink-0 text-[12px] text-ink-3">{formatAgo(item.at)}</span>}
                    <ArrowRight className="h-3.5 w-3.5 shrink-0 text-ink-3" />
                  </Link>
                </li>
              );
            })}
          </ul>
        )}
      </section>

      <section className="grid gap-4 sm:grid-cols-2 xl:grid-cols-4" aria-label="核心指标">
        <Metric
          label="24 小时请求"
          value={(windowMetric?.requests ?? overview?.requests_last_5m ?? 0).toLocaleString("zh-CN")}
          hint={<span className="mono">QPS {overview?.qps_last_5m?.toFixed(2) ?? "—"}</span>}
          trend={metricDelta(windowMetric?.requests, windowMetric?.previous_requests)}
        />
        <Metric
          label="成功率"
          value={windowMetric ? formatPercent(windowMetric.success_rate) : successRate === undefined ? "—" : formatPercent(successRate)}
          tone={windowMetric && windowMetric.success_rate < 95 ? "warn" : "ok"}
          hint={<span>{windowMetric ? `${windowMetric.samples} 个延迟样本` : "基于网关窗口统计"}</span>}
          trend={
            windowMetric
              ? {
                  direction: windowMetric.success_rate >= windowMetric.previous_success_rate ? "up" : "down",
                  label: `${Math.abs(windowMetric.success_rate - windowMetric.previous_success_rate).toFixed(1)}pt`,
                  good: windowMetric.success_rate >= windowMetric.previous_success_rate,
                }
              : undefined
          }
        />
        <Metric
          label="P95 延迟"
          value={windowMetric ? formatDuration(windowMetric.p95_ms) : overview?.p95_ms ? formatDuration(overview.p95_ms) : "—"}
          hint={<span>{windowMetric ? `上一窗口 ${formatDuration(windowMetric.previous_p95_ms)}` : "最近 5 分钟"}</span>}
          trend={metricDelta(windowMetric?.p95_ms, windowMetric?.previous_p95_ms, true)}
        />
        <Metric
          label="今日费用"
          value={workbench ? formatMoney(workbench.today_cost, workbench.today_currency) : "—"}
          tone={unpricedCount > 0 ? "warn" : undefined}
          hint={
            unpricedCount > 0 ? (
              <Link to="/cost/prices" className="text-warn hover:underline">
                {workbench?.today_requests ?? 0} 次请求 · 含 {unpricedCount} 个未定价
              </Link>
            ) : (
              <span>{workbench?.today_requests ?? 0} 次请求 · 价格覆盖完整</span>
            )
          }
        />
      </section>

      {overviewQuery.isError && (
        <InlineAlert
          tone="danger"
          title="核心指标加载失败"
          action={<Button size="sm" onClick={() => void overviewQuery.refetch()}>重试</Button>}
        >
          {overviewQuery.error.message}
        </InlineAlert>
      )}

      <div className="grid gap-4 xl:grid-cols-[minmax(0,2fr)_minmax(0,1fr)]">
        <section className="rounded-[var(--radius-panel)] border border-line bg-surface p-4">
          {seriesQuery.isError ? (
            <PageError
              embedded
              title="趋势数据加载失败"
              message={seriesQuery.error.message}
              onRetry={() => void seriesQuery.refetch()}
            />
          ) : (
            <TrendChart
              title="24 小时请求量与错误数（点击时间段查看请求）"
              points={seriesPoints}
              valueLabel="请求"
              secondaryLabel="错误"
              formatValue={(value) => formatTokens(value)}
              tone="brand"
              onSelect={(point) => {
                if (!point.at) return;
                const start = point.at;
                const end = new Date(new Date(start).getTime() + 60 * 60 * 1000).toISOString();
                navigate(`/requests?from=${encodeURIComponent(start)}&to=${encodeURIComponent(end)}`);
              }}
            />
          )}
        </section>

        <section className="rounded-[var(--radius-panel)] border border-line bg-surface p-4">
          <h2 className="mb-3 text-[13px] font-medium text-ink">延迟分布</h2>
          {windowMetric && windowMetric.latency_buckets.length > 0 ? (
            <DistributionBars
              rows={windowMetric.latency_buckets.map((bucket) => ({
                id: bucket.label,
                label: bucket.label,
                value: bucket.count,
                tone: bucket.label === "≥3s" ? "warn" : "brand",
              }))}
              totalLabel="延迟样本"
              formatValue={(value) => value.toLocaleString("zh-CN")}
              emptyText="还没有延迟样本"
            />
          ) : (
            <p className="text-[12px] text-ink-3">还没有延迟样本。</p>
          )}
        </section>
      </div>

      <section className="overflow-hidden rounded-[var(--radius-panel)] border border-line bg-surface">
        <div className="flex flex-wrap items-center justify-between gap-2 border-b border-line px-4 py-3">
          <h2 className="text-[14px] font-semibold text-ink">渠道状态</h2>
          <div className="flex items-center gap-3 text-[12px]">
            <Link to="/models" className="text-ink-2 hover:text-brand">模型拨测</Link>
            <Link to="/channels" className="text-brand hover:underline">全部渠道</Link>
          </div>
        </div>
        <DataTable
          columns={channelColumns}
          rows={channels.slice(0, 8)}
          rowKey={(channel) => channel.provider_id}
          onRowClick={(channel) => navigate(`/channels/${channel.provider_id}`)}
          empty={<EmptyState title="还没有渠道" description="创建渠道后这里会显示健康与余额。" />}
          loading={workbenchQuery.isPending}
          error={workbenchQuery.error}
          onRetry={() => void workbenchQuery.refetch()}
          renderMobileRow={(channel) => (
            <div className="flex items-center justify-between gap-3">
              <div className="min-w-0">
                <p className="truncate text-[13px] font-medium text-ink">{channel.provider_name}</p>
                <p className="mono text-[12px] text-ink-3">{channel.latency_ms ? formatDuration(channel.latency_ms) : "无延迟数据"}</p>
              </div>
              <StatusBadge status={healthState(channel.health_state as never)} />
            </div>
          )}
        />
      </section>

      <div className={runningTasks.length > 0 ? "grid gap-4 lg:grid-cols-2" : ""}>
        <section className="rounded-[var(--radius-panel)] border border-line bg-surface">
          <div className="flex items-center justify-between border-b border-line px-4 py-3">
            <h2 className="flex items-center gap-2 text-[14px] font-semibold text-ink">
              <AlertTriangle className="h-4 w-4 text-warn" />
              最近失败请求
            </h2>
            <Link to="/requests?outcome=upstream_error" className="text-[12px] text-brand hover:underline">
              查看全部
            </Link>
          </div>
          <RecentFailures items={failedLogsQuery.data?.items ?? []} loading={failedLogsQuery.isPending} />
        </section>

        {runningTasks.length > 0 && (
          <section className="rounded-[var(--radius-panel)] border border-line bg-surface">
            <div className="flex items-center justify-between border-b border-line px-4 py-3">
              <h2 className="flex items-center gap-2 text-[14px] font-semibold text-ink">
                <ImageIcon className="h-4 w-4 text-info" />
                运行中的生成任务
              </h2>
              <Link to="/generations" className="text-[12px] text-brand hover:underline">
                任务面板
              </Link>
            </div>
            <RecentTasks items={runningTasks} loading={runningTasksQuery.isPending} />
          </section>
        )}
      </div>

      {overview?.dropped_logs ? (
        <InlineAlert tone="warn" title="部分审计日志被丢弃">
          写入队列在压力下丢弃了 {overview.dropped_logs} 条记录，请求指标可能低于实际流量。
        </InlineAlert>
      ) : null}

      <QuotaCalibrateDialog
        open={Boolean(calibrateChannel)}
        onOpenChange={(open) => !open && setCalibrateChannel(null)}
        providerId={calibrateChannel?.provider_id ?? ""}
        providerName={calibrateChannel?.provider_name ?? ""}
        quota={calibrateChannel?.quota}
      />
    </div>
  );
}

function RecentFailures({ items, loading }: { items: DecisionLog[]; loading: boolean }) {
  if (loading) return <div className="h-32 animate-pulse bg-surface-2/40" aria-label="正在加载" />;
  if (items.length === 0) {
    return (
      <div className="flex items-center gap-2 px-4 py-8 text-[12px] text-ink-3">
        <ShieldCheck className="h-4 w-4 text-ok" />
        最近没有失败请求。
      </div>
    );
  }
  return (
    <ul className="divide-y divide-line">
      {items.map((log) => {
        const status = httpStatus(log.status_code);
        return (
          <li key={log.id}>
            <Link
              to={`/requests/${log.request_id || log.id}`}
              className="flex items-center gap-3 px-4 py-2.5 hover:bg-surface-2/60"
            >
              <StatusBadge status={status} />
              <div className="min-w-0 flex-1">
                <p className="truncate text-[13px] text-ink">{log.model_requested}</p>
                <p className="truncate text-[12px] text-ink-3">
                  {log.final_provider_name || "未选择渠道"} · {log.request_id || log.id}
                </p>
              </div>
              <span className="mono shrink-0 text-[12px] text-ink-3">{formatAgo(log.created_at)}</span>
            </Link>
          </li>
        );
      })}
    </ul>
  );
}

function RecentTasks({ items, loading }: { items: GenerationTask[]; loading: boolean }) {
  if (loading) return <div className="h-32 animate-pulse bg-surface-2/40" aria-label="正在加载" />;
  if (items.length === 0) {
    return <p className="px-4 py-8 text-[12px] text-ink-3">当前没有运行中的生成任务。</p>;
  }
  return (
    <ul className="divide-y divide-line">
      {items.map((task) => (
        <li key={task.id}>
          <Link to={`/generations/${task.id}`} className="flex items-center gap-3 px-4 py-2.5 hover:bg-surface-2/60">
            <Server className="h-4 w-4 shrink-0 text-ink-3" />
            <div className="min-w-0 flex-1">
              <p className="truncate text-[13px] text-ink">{task.model}</p>
              <p className="truncate text-[12px] text-ink-3">
                {task.provider_name} · {task.kind} · 已轮询 {task.poll_count} 次
              </p>
            </div>
            <span className="mono shrink-0 text-[12px] text-ink-3">{Math.round(task.progress)}%</span>
          </Link>
        </li>
      ))}
    </ul>
  );
}
