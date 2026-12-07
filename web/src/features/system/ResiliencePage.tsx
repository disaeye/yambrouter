import { useMemo, useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { RotateCw, ShieldCheck, Zap } from "lucide-react";
import { api } from "../../lib/api";
import { queryKeys, useLiveQuery } from "../../lib/query";
import { formatDateTime, formatDuration } from "../../lib/format";
import { circuitState, healthState } from "../../lib/status";
import { PageHeader } from "../../components/data/page";
import { DomainTabs, SYSTEM_TABS } from "../../components/data/section-tabs";
import { DescriptionList, Metric, StatusBadge, FreshnessLabel } from "../../components/data/display";
import { DataTable } from "../../components/data/table";
import type { Column } from "../../components/data/table";
import { Button } from "../../components/ui/button";
import { EmptyState, InlineAlert, PageError, SkeletonCards } from "../../components/ui/feedback";
import { useToast } from "../../components/ui/toast";
import { readonlyReason, usePermissions } from "../../hooks/permissions";
import type { CircuitBreakerItem, ProviderHealthRecord } from "../../types";

interface Row {
  id: string;
  name: string;
  circuit?: CircuitBreakerItem;
  health?: ProviderHealthRecord;
}

export default function ResiliencePage() {
  const queryClient = useQueryClient();
  const { toast } = useToast();
  const permissions = usePermissions();
  const writeBlocked = readonlyReason(permissions);
  const [resetting, setResetting] = useState<string | null>(null);

  const circuitQuery = useLiveQuery(
    { queryKey: queryKeys.circuit, queryFn: () => api.getCircuitBreakers() },
    15_000,
  );
  const healthQuery = useLiveQuery(
    { queryKey: queryKeys.health, queryFn: () => api.getProviderHealth() },
    15_000,
  );

  const rows = useMemo<Row[]>(() => {
    const map = new Map<string, Row>();
    for (const item of circuitQuery.data?.items ?? []) {
      map.set(item.provider_id, {
        id: item.provider_id,
        name: item.provider_name || item.provider_id,
        circuit: item,
      });
    }
    for (const record of healthQuery.data?.items ?? []) {
      const existing = map.get(record.provider_id);
      if (existing) existing.health = record;
      else
        map.set(record.provider_id, {
          id: record.provider_id,
          name: record.provider_name || record.provider_id,
          health: record,
        });
    }
    return [...map.values()].sort((a, b) => {
      const score = (row: Row) =>
        row.circuit?.state === "open" || row.health?.state === "unhealthy" ? 0 : row.circuit?.state === "half_open" ? 1 : 2;
      return score(a) - score(b);
    });
  }, [circuitQuery.data?.items, healthQuery.data?.items]);

  const retry = circuitQuery.data?.retry;

  const reset = useMutation({
    mutationFn: (id: string) => api.resetCircuit(id),
    onSuccess: async () => {
      toast({ tone: "success", title: "熔断计数已重置" });
      setResetting(null);
      await queryClient.invalidateQueries({ queryKey: queryKeys.circuit });
      await queryClient.invalidateQueries({ queryKey: queryKeys.health });
    },
    onError: (error) => {
      setResetting(null);
      toast({ tone: "error", title: "重置失败", description: error instanceof Error ? error.message : "未知错误" });
    },
  });

  const probeNow = useMutation({
    mutationFn: () => api.probeProvidersNow(),
    onSuccess: async () => {
      toast({ tone: "success", title: "已触发全部渠道探测" });
      await queryClient.invalidateQueries({ queryKey: queryKeys.health });
      await queryClient.invalidateQueries({ queryKey: queryKeys.circuit });
    },
    onError: (error) =>
      toast({ tone: "error", title: "探测失败", description: error instanceof Error ? error.message : "未知错误" }),
  });

  const columns: Column<Row>[] = [
    { id: "name", header: "渠道", cell: (row) => <span className="font-medium text-ink">{row.name}</span> },
    {
      id: "circuit",
      header: "熔断",
      cell: (row) => <StatusBadge status={circuitState(row.circuit?.state)} />,
    },
    {
      id: "health",
      header: "探测",
      cell: (row) => <StatusBadge status={healthState(row.health?.state)} />,
    },
    {
      id: "failures",
      header: "连续失败",
      align: "right",
      cell: (row) => <span className="mono">{row.health?.consecutive_failures ?? row.circuit?.failures ?? 0}</span>,
    },
    {
      id: "latency",
      header: "最近延迟",
      align: "right",
      cell: (row) => <span className="mono">{row.health?.last_latency_ms ? formatDuration(row.health.last_latency_ms) : "—"}</span>,
    },
    {
      id: "last",
      header: "最近探测",
      cell: (row) => <span className="mono text-[12px] text-ink-3">{row.health?.last_probe_at ? formatDateTime(row.health.last_probe_at) : "—"}</span>,
    },
    {
      id: "actions",
      header: <span className="sr-only">操作</span>,
      align: "right",
      cell: (row) => (
        <div className="flex justify-end gap-2">
          {row.circuit?.state === "open" && (
            <Button
              size="sm"
              variant="warn"
              loading={resetting === row.id && reset.isPending}
              disabled={!permissions.canWrite}
              title={writeBlocked}
              onClick={() => {
                setResetting(row.id);
                reset.mutate(row.id);
              }}
              icon={<RotateCw className="h-3.5 w-3.5" />}
            >
              重置熔断
            </Button>
          )}
        </div>
      ),
    },
  ];

  if (circuitQuery.isError || healthQuery.isError) {
    return (
      <PageError
        message={(circuitQuery.error ?? healthQuery.error)?.message ?? "容灾数据加载失败"}
        onRetry={() => {
          void circuitQuery.refetch();
          void healthQuery.refetch();
        }}
      />
    );
  }

  const openCount = rows.filter((row) => row.circuit?.state === "open").length;
  const unhealthy = rows.filter((row) => row.health?.state === "unhealthy").length;

  return (
    <div className="space-y-4">
      <DomainTabs items={SYSTEM_TABS} ariaLabel="系统管理视图切换" />
      <PageHeader
        title="容灾与重试"
        description="熔断器按连续失败隔离渠道，探测成功后自动恢复。重试预算决定一次请求最多尝试多久。"
        breadcrumbs={[{ label: "系统管理", to: "/cache" }, { label: "容灾与重试" }]}
        meta={<FreshnessLabel updatedAt={circuitQuery.dataUpdatedAt} refreshing={circuitQuery.isFetching} />}
        actions={
          <Button
            size="sm"
            loading={probeNow.isPending}
            icon={<Zap className="h-3.5 w-3.5" />}
            onClick={() => probeNow.mutate()}
          >
            立即探测全部
          </Button>
        }
      />

      {!permissions.canWrite && (
        <InlineAlert tone="warn" title="只读令牌">
          {writeBlocked}。可以查看健康状态与发起探活，但不能重置熔断状态。
        </InlineAlert>
      )}

      {openCount > 0 && (
        <InlineAlert tone="danger" title={`${openCount} 个渠道处于熔断开路`}>
          这些渠道不会收到新请求。确认上游恢复后可以在表格中重置熔断，或等待冷却结束后的半开探测。
        </InlineAlert>
      )}

      {circuitQuery.isPending ? (
        <SkeletonCards count={4} />
      ) : (
        <div className="grid gap-4 sm:grid-cols-2 xl:grid-cols-4">
          <Metric label="熔断阈值" value={circuitQuery.data?.threshold ?? "—"} unit="次失败" hint={<span>连续失败达到后隔离</span>} />
          <Metric label="冷却时间" value={circuitQuery.data?.cooldown_seconds ?? "—"} unit="秒" hint={<span>冷却后进入半开试探</span>} />
          <Metric label="探测不健康" value={unhealthy} tone={unhealthy ? "warn" : "ok"} hint={<span>需要检查上游</span>} />
          <Metric label="最大尝试次数" value={retry?.max_attempts ?? "—"} hint={<span>总超时 {retry?.total_timeout_seconds ?? "—"} 秒</span>} />
        </div>
      )}

      <div className="grid gap-4 lg:grid-cols-2">
        <section className="rounded-[var(--radius-panel)] border border-line bg-surface p-4">
          <h2 className="mb-3 flex items-center gap-2 text-[16px] font-semibold text-ink">
            <ShieldCheck className="h-4 w-4 text-brand" />
            重试预算
          </h2>
          {retry ? (
            <DescriptionList
              items={[
                { label: "最大尝试", value: retry.max_attempts, mono: true },
                { label: "总超时", value: `${retry.total_timeout_seconds}s`, mono: true },
                { label: "基础退避", value: `${retry.base_delay_ms}ms`, mono: true },
                { label: "最大退避", value: `${retry.max_delay_ms}ms`, mono: true },
                { label: "Retry-After 上限", value: `${retry.max_retry_after_seconds}s`, mono: true },
                { label: "尊重 Retry-After", value: retry.respect_retry_after ? "是" : "否" },
              ]}
            />
          ) : (
            <p className="text-[12px] text-ink-3">没有读取到重试配置。</p>
          )}
          <p className="mt-3 text-[12px] leading-relaxed text-ink-3">
            这些参数来自网关启动配置，修改后需要重启。页面展示的是数据面正在执行的值。
          </p>
        </section>

        <section className="rounded-[var(--radius-panel)] border border-line bg-surface p-4">
          <h2 className="mb-3 text-[16px] font-semibold text-ink">探测说明</h2>
          <ul className="space-y-1.5 text-[12px] leading-relaxed text-ink-2">
            <li>· 连续失败达到阈值时进入熔断开路，渠道停止接收新请求。</li>
            <li>· 冷却结束后进入半开试探，成功一次即恢复闭合。</li>
            <li>· 手动重置会立即清除失败计数，不改变上游状态。</li>
            <li>· 探测结果写入渠道健康记录，可在渠道详情中查看历史。</li>
          </ul>
        </section>
      </div>

      <section className="overflow-hidden rounded-[var(--radius-panel)] border border-line bg-surface">
        <div className="flex items-center gap-2 border-b border-line px-4 py-3">
          <h2 className="text-[13px] font-medium text-ink">渠道状态</h2>
        </div>
        <DataTable
          columns={columns}
          rows={rows}
          rowKey={(row) => row.id}
          loading={circuitQuery.isPending}
          empty={<EmptyState title="没有渠道状态记录" description="接入上游渠道后，这里会展示熔断计数与探活健康状态。" />}
          renderMobileRow={(row) => (
            <div className="flex items-start justify-between gap-3">
              <div className="min-w-0">
                <p className="truncate text-[13px] font-medium text-ink">{row.name}</p>
                <p className="text-[12px] text-ink-3">
                  连续失败 {row.health?.consecutive_failures ?? 0} · {row.health?.last_latency_ms ? formatDuration(row.health.last_latency_ms) : "无延迟"}
                </p>
              </div>
              <div className="flex flex-col items-end gap-1">
                <StatusBadge status={circuitState(row.circuit?.state)} />
                <StatusBadge status={healthState(row.health?.state)} />
              </div>
            </div>
          )}
        />
      </section>
    </div>
  );
}
