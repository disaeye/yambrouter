import { useMemo, useState } from "react";
import { Link, useSearchParams } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Activity, RefreshCw } from "lucide-react";
import { api } from "../../lib/api";
import { queryKeys } from "../../lib/query";
import { formatDateTime, formatDuration, formatPercent } from "../../lib/format";
import { PageHeader } from "../../components/data/page";
import { DomainTabs, REQUESTS_TABS } from "../../components/data/section-tabs";
import { Metric, StatusBadge, FreshnessLabel } from "../../components/data/display";
import { DataTable } from "../../components/data/table";
import type { Column } from "../../components/data/table";
import { TraceWaterfall } from "../../components/data/trace-waterfall";
import { Button } from "../../components/ui/button";
import { Drawer } from "../../components/ui/dialog";
import { Switch } from "../../components/ui/field";
import { EmptyState, InlineAlert, PageError, SkeletonCards } from "../../components/ui/feedback";
import { useToast } from "../../components/ui/toast";
import { readonlyReason, usePermissions } from "../../hooks/permissions";
import type { TraceSpan } from "../../types";

export default function TracingPage() {
  const [params] = useSearchParams();
  const queryClient = useQueryClient();
  const { toast } = useToast();
  const permissions = usePermissions();
  const writeBlocked = readonlyReason(permissions);
  const [selectedTrace, setSelectedTrace] = useState<string | null>(null);
  const windowParam = Number(params.get("window") ?? 1000);

  const summaryQuery = useQuery({
    queryKey: queryKeys.traceSummary(windowParam),
    queryFn: () => api.getTraceSummary(windowParam),
  });
  const tracesQuery = useQuery({
    queryKey: queryKeys.traces("recent"),
    queryFn: () => api.getTraces(200),
  });
  const traceQuery = useQuery({
    queryKey: queryKeys.traces(selectedTrace ?? ""),
    queryFn: () => api.getTraceById(selectedTrace ?? ""),
    enabled: Boolean(selectedTrace),
  });

  const enabled = summaryQuery.data?.enabled ?? tracesQuery.data?.enabled ?? false;
  const summary = summaryQuery.data?.summary;

  const toggle = useMutation({
    mutationFn: (next: boolean) => api.setTraceEnabled(next),
    onSuccess: async (_result, next) => {
      toast({ tone: "success", title: next ? "请求追踪已开启" : "请求追踪已关闭" });
      await queryClient.invalidateQueries({ queryKey: ["traces"] });
      await queryClient.invalidateQueries({ queryKey: ["trace-summary"] });
    },
    onError: (error) =>
      toast({ tone: "error", title: "切换失败", description: error instanceof Error ? error.message : "未知错误" }),
  });

  const grouped = useMemo(() => {
    const byTrace = new Map<string, TraceSpan[]>();
    for (const span of tracesQuery.data?.items ?? []) {
      const list = byTrace.get(span.trace_id) ?? [];
      list.push(span);
      byTrace.set(span.trace_id, list);
    }
    return [...byTrace.entries()]
      .map(([traceId, spans]) => {
        const root = spans.find((span) => span.kind === "request");
        const failed = spans.some((span) => (span.status_code ?? 0) >= 400 || span.error);
        return {
          traceId,
          startedAt: spans[0]?.start ?? "",
          duration: root?.duration_ms ?? Math.max(...spans.map((span) => span.duration_ms)),
          spans: spans.length,
          losses: root?.losses ?? 0,
          failed,
          model: root?.model ?? "",
          provider: root?.provider ?? "",
        };
      })
      .sort((a, b) => new Date(b.startedAt).getTime() - new Date(a.startedAt).getTime());
  }, [tracesQuery.data?.items]);

  const columns: Column<(typeof grouped)[number]>[] = [
    {
      id: "trace",
      header: "追踪",
      cell: (row) => (
        <button type="button" className="mono text-[12px] text-brand hover:underline" onClick={() => setSelectedTrace(row.traceId)}>
          {row.traceId.slice(0, 16)}…
        </button>
      ),
    },
    { id: "model", header: "模型", cell: (row) => <span className="mono text-[12px]">{row.model || "—"}</span> },
    { id: "provider", header: "渠道", cell: (row) => row.provider || "—" },
    { id: "spans", header: "Span", align: "right", cell: (row) => <span className="mono">{row.spans}</span> },
    { id: "duration", header: "总耗时", align: "right", cell: (row) => <span className="mono">{formatDuration(row.duration)}</span> },
    {
      id: "status",
      header: "状态",
      cell: (row) => <StatusBadge status={row.failed ? { label: "失败", tone: "danger" } : { label: "成功", tone: "ok" }} />,
    },
    {
      id: "time",
      header: "开始时间",
      cell: (row) => <span className="mono text-[11px] text-ink-3">{formatDateTime(row.startedAt)}</span>,
    },
  ];

  if (summaryQuery.isError || tracesQuery.isError) {
    return <PageError message={(summaryQuery.error ?? tracesQuery.error)?.message ?? "追踪数据加载失败"} onRetry={() => {
      void summaryQuery.refetch();
      void tracesQuery.refetch();
    }} />;
  }

  return (
    <div className="space-y-4">
      <DomainTabs items={REQUESTS_TABS} ariaLabel="请求视图切换" />
      <PageHeader
        title="请求追踪"
        description="每条追踪包含客户端请求、每次上游尝试与协议转换。追踪只对开启后的新请求生效。"
        breadcrumbs={[{ label: "请求中心", to: "/requests" }, { label: "请求追踪" }]}
        meta={
          <>
            <FreshnessLabel updatedAt={tracesQuery.dataUpdatedAt} refreshing={tracesQuery.isFetching} />
            <span>保留最近 {windowParam} 条 span</span>
          </>
        }
        actions={
          <Button
            size="sm"
            icon={<RefreshCw className={`h-3.5 w-3.5 ${tracesQuery.isFetching ? "animate-spin" : ""}`} />}
            onClick={() => {
              void tracesQuery.refetch();
              void summaryQuery.refetch();
            }}
          >
            刷新
          </Button>
        }
      />

      {!permissions.canWrite && (
        <InlineAlert tone="warn" title="只读令牌">
          {writeBlocked}。可以查看追踪记录与瀑布图，但不能开关追踪。
        </InlineAlert>
      )}

      <section className="rounded-[var(--radius-panel)] border border-line bg-surface p-4">
        <Switch
          checked={enabled}
          onCheckedChange={(next) => toggle.mutate(next)}
          disabled={!permissions.canWrite}
          label="开启请求追踪"
          description={
            permissions.canWrite
              ? "记录 span、重试链与协议转换损失。关闭后不再产生新追踪，已有记录按保留期清理。"
              : `${writeBlocked}。`
          }
        />
      </section>

      {!enabled && (
        <InlineAlert tone="info" title="追踪当前关闭">
          请求详情里的瀑布图只会显示历史记录。开启后，新请求会自动生成追踪。
        </InlineAlert>
      )}

      {summaryQuery.isPending ? (
        <SkeletonCards count={4} />
      ) : (
        <div className="grid gap-4 sm:grid-cols-2 xl:grid-cols-4">
          <Metric label="追踪请求" value={summary?.requests ?? 0} hint={<span>窗口内样本</span>} />
          <Metric label="失败" value={summary?.failures ?? 0} tone={summary?.failures ? "danger" : "ok"} hint={<span>状态码 ≥ 400 或记录错误</span>} />
          <Metric label="P95 耗时" value={summary ? formatDuration(summary.p95_ms) : "—"} hint={<span>平均 {summary ? formatDuration(summary.avg_ms) : "—"}</span>} />
          <Metric
            label="失败率"
            value={summary && summary.requests > 0 ? formatPercent((summary.failures / summary.requests) * 100) : "—"}
            hint={<span>转换损失 {summary?.total_losses ?? 0} 个字段</span>}
          />
        </div>
      )}

      <section className="overflow-hidden rounded-[var(--radius-panel)] border border-line bg-surface">
        <div className="flex items-center gap-2 border-b border-line px-4 py-3">
          <Activity className="h-4 w-4 text-brand" />
          <h2 className="text-[13px] font-medium text-ink">最近的追踪</h2>
        </div>
        <DataTable
          columns={columns}
          rows={grouped}
          rowKey={(row) => row.traceId}
          loading={tracesQuery.isPending}
          onRowClick={(row) => setSelectedTrace(row.traceId)}
          empty={<EmptyState title="还没有追踪记录" description="开启追踪后，新请求会自动记录 span 瀑布图。" />}
        />
      </section>

      <Drawer
        open={Boolean(selectedTrace)}
        onOpenChange={(open) => !open && setSelectedTrace(null)}
        title="瀑布图"
        description={selectedTrace ?? undefined}
        width="lg"
      >
        {traceQuery.isPending ? (
          <div className="h-48 animate-pulse rounded bg-surface-2" />
        ) : traceQuery.isError ? (
          <PageError message={traceQuery.error.message} onRetry={() => void traceQuery.refetch()} />
        ) : (
          <div className="space-y-3">
            <TraceWaterfall spans={traceQuery.data?.items ?? []} />
            {selectedTrace && (
              <Link to={`/requests/${selectedTrace}`} className="text-[12px] text-brand hover:underline">
                打开关联请求审计
              </Link>
            )}
          </div>
        )}
      </Drawer>
    </div>
  );
}
