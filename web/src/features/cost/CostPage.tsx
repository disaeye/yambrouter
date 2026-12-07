import { useMemo } from "react";
import { Link, useSearchParams } from "react-router-dom";
import { useQuery } from "@tanstack/react-query";
import { Coins, Download, RefreshCw, SlidersHorizontal } from "lucide-react";
import { api } from "../../lib/api";
import { formatDateTime, formatMoney, formatTokens, formatPercent } from "../../lib/format";
import { PageHeader } from "../../components/data/page";
import { COST_TABS, DomainTabs } from "../../components/data/section-tabs";
import { DistributionBars, TrendChart } from "../../components/data/charts";
import { Metric, FreshnessLabel } from "../../components/data/display";
import { DataTable } from "../../components/data/table";
import type { Column } from "../../components/data/table";
import { Button } from "../../components/ui/button";
import { DropdownMenu } from "../../components/ui/menu";
import { EmptyState, InlineAlert, PageError, SkeletonCards } from "../../components/ui/feedback";
import { Tabs } from "../../components/ui/tabs";
import type { CostBucket } from "../../types";

const WINDOWS = [
  { hours: 24, label: "24 小时" },
  { hours: 168, label: "7 天" },
  { hours: 720, label: "30 天" },
  { hours: 2160, label: "90 天" },
];

export default function CostPage() {
  const [params, setParams] = useSearchParams();
  const hours = Number(params.get("hours") ?? 24);
  const dimension = params.get("dimension") ?? "model";
  const metric = params.get("metric") === "requests" ? "requests" : "cost";
  const from = params.get("from");
  const to = params.get("to");

  const reportQuery = useQuery({
    queryKey: ["cost", hours, dimension, from, to],
    queryFn: () => api.getCostReport(hours, 50, from ?? undefined, to ?? undefined),
  });

  const report = reportQuery.data?.report;
  const priceTable = reportQuery.data?.price_table;

  const buckets = useMemo(() => {
    if (!report) return [];
    if (dimension === "provider") return report.by_provider;
    if (dimension === "key") return report.by_key;
    if (dimension === "project") return report.by_project ?? [];
    return report.by_model;
  }, [dimension, report]);

  const totalCost = report?.total ?? 0;
  const averageCost = report && report.requests > 0 ? report.total / report.requests : 0;
  const seriesPoints = (report?.series ?? []).map((point) => ({
    label: new Date(point.bucket).toLocaleTimeString("zh-CN", { hour: "2-digit", minute: "2-digit" }),
    value: metric === "cost" ? point.cost : point.requests,
    at: point.bucket,
  }));
  const bucketMinutes = report?.bucket_minutes ?? 60;

  const columns: Column<CostBucket>[] = [
    {
      id: "name",
      header:
        dimension === "provider"
          ? "渠道"
          : dimension === "key"
            ? "客户端密钥"
            : dimension === "project"
              ? "项目"
              : "模型",
      cell: (bucket) => <span className="font-medium text-ink">{bucket.name || "未标注"}</span>,
    },
    {
      id: "cost",
      header: "费用",
      align: "right",
      cell: (bucket) => <span className="mono">{formatMoney(bucket.cost, report?.currency)}</span>,
    },
    {
      id: "share",
      header: "占比",
      align: "right",
      cell: (bucket) => (
        <span className="mono">{totalCost > 0 ? formatPercent((bucket.cost / totalCost) * 100) : "—"}</span>
      ),
    },
    {
      id: "requests",
      header: "请求",
      align: "right",
      cell: (bucket) => <span className="mono">{bucket.requests.toLocaleString("zh-CN")}</span>,
    },
    {
      id: "tokens",
      header: "Token",
      align: "right",
      cell: (bucket) => <span className="mono">{formatTokens(bucket.tokens)}</span>,
    },
    {
      id: "unpriced",
      header: "未定价",
      align: "right",
      cell: (bucket) =>
        bucket.unpriced ? (
          <Link to={`/cost/prices?model=${encodeURIComponent(bucket.name)}`} className="text-warn hover:underline">
            {bucket.unpriced} 个请求
          </Link>
        ) : (
          <span className="text-ink-3">—</span>
        ),
    },
  ];

  if (reportQuery.isError) {
    return <PageError message={reportQuery.error.message} onRetry={() => void reportQuery.refetch()} />;
  }

  const exportDetail = (format: "csv" | "json") => {
    const rows = buckets;
    const stamp = new Date().toISOString().slice(0, 19).replace(/[:T]/g, "-");
    const blob =
      format === "json"
        ? new Blob([JSON.stringify(rows, null, 2)], { type: "application/json" })
        : new Blob(
            [
              [
                "name,cost,requests,tokens,unpriced",
                ...rows.map((bucket) =>
                  [bucket.name, bucket.cost, bucket.requests, bucket.tokens, bucket.unpriced ?? 0].join(","),
                ),
              ].join("\n"),
            ],
            { type: "text/csv;charset=utf-8" },
          );
    const url = URL.createObjectURL(blob);
    const anchor = document.createElement("a");
    anchor.href = url;
    anchor.download = `cost-${dimension}-${stamp}.${format}`;
    anchor.click();
    URL.revokeObjectURL(url);
  };

  return (
    <div className="space-y-4">
      <DomainTabs items={COST_TABS} ariaLabel="成本与配额视图切换" />
      <PageHeader
        title="成本分析"
        description="费用按模型、渠道与密钥分解。没有价格的请求单独计数，合计金额不包含它们。"
        meta={
          <>
            <FreshnessLabel updatedAt={reportQuery.dataUpdatedAt} refreshing={reportQuery.isFetching} />
            {report && <span>统计区间 {formatDateTime(report.window.since)} 至 {formatDateTime(report.window.until)}</span>}
            <span>币种 {report?.currency ?? "USD"}</span>
          </>
        }
        actions={
          <>
            <Link
              to="/cost/prices"
              className="inline-flex h-8 items-center gap-1.5 rounded-[var(--radius-control)] border border-line bg-surface px-3 text-[12px] text-ink-2 hover:text-ink"
            >
              <SlidersHorizontal className="h-3.5 w-3.5" />
              价格表
            </Link>
            <DropdownMenu
              label="导出成本明细"
              trigger={
                <Button size="sm" icon={<Download className="h-3.5 w-3.5" />}>
                  导出
                </Button>
              }
              items={[
                { id: "csv", label: "导出当前维度 CSV", onSelect: () => exportDetail("csv") },
                { id: "json", label: "导出当前维度 JSON", onSelect: () => exportDetail("json") },
              ]}
            />
            <Button
              size="sm"
              icon={<RefreshCw className={`h-3.5 w-3.5 ${reportQuery.isFetching ? "animate-spin" : ""}`} />}
              onClick={() => void reportQuery.refetch()}
            >
              刷新
            </Button>
          </>
        }
      />

      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="inline-flex items-center rounded-[var(--radius-control)] border border-line bg-surface p-0.5">
          {WINDOWS.map((window) => (
            <button
              key={window.hours}
              type="button"
              onClick={() => {
                const next = new URLSearchParams(params);
                next.set("hours", String(window.hours));
                setParams(next, { replace: true });
              }}
              aria-pressed={hours === window.hours}
              className={`h-7 rounded-[5px] px-2.5 text-[12px] font-medium ${
                hours === window.hours ? "bg-brand text-on-brand" : "text-ink-2 hover:bg-surface-2"
              }`}
            >
              {window.label}
            </button>
          ))}
        </div>
        {priceTable && (
          <p className="text-[12px] text-ink-3">
            价格表 {priceTable.entries ?? 0} 条 · 更新于 {priceTable.as_of ? formatDateTime(priceTable.as_of) : "—"}
          </p>
        )}
      </div>

      {reportQuery.isPending ? (
        <SkeletonCards count={4} />
      ) : (
        <>
          {report && report.unpriced_requests > 0 && (
            <InlineAlert
              tone="warn"
              title={`未定价 ${report.unpriced_requests} 个请求`}
              action={
                <Link
                  to={`/cost/prices?hours=${hours}&dimension=${dimension}${report.unpriced_models?.[0] ? `&model=${encodeURIComponent(report.unpriced_models[0])}` : ""}`}
                  className="inline-flex h-8 items-center gap-1 rounded-[var(--radius-control)] border border-warn/40 bg-warn/10 px-3 text-[12px] text-warn"
                >
                  补充价格
                </Link>
              }
            >
              合计金额 {formatMoney(report.total, report.currency)} 仅包含已计价请求
              {report.unpriced_models && report.unpriced_models.length > 0
                ? `；未定价模型：${report.unpriced_models.join("、")}`
                : ""}
              。
            </InlineAlert>
          )}

          <div className="grid gap-4 sm:grid-cols-2 xl:grid-cols-5">
            <Metric label="总费用" value={formatMoney(report?.total ?? 0, report?.currency)} tone="warn" hint={<span>已计价部分</span>} />
            <Metric label="请求量" value={(report?.requests ?? 0).toLocaleString("zh-CN")} hint={<span>{report?.unpriced_requests ?? 0} 个未定价</span>} />
            <Metric label="单请求均价" value={formatMoney(averageCost, report?.currency)} hint={<span>已计价请求的平均值</span>} />
            <Metric
              label="Token 用量"
              value={formatTokens((report?.prompt_tokens ?? 0) + (report?.completion_tokens ?? 0))}
              hint={<span>输入 {formatTokens(report?.prompt_tokens ?? 0)} · 输出 {formatTokens(report?.completion_tokens ?? 0)}</span>}
            />
            <Metric
              label="缓存节省"
              value={formatMoney(report?.saved_usd ?? 0, report?.currency)}
              tone="ok"
              hint={<span>{formatTokens(report?.total_saved_tokens ?? 0)} tokens 命中</span>}
            />
          </div>

          <section className="rounded-[var(--radius-panel)] border border-line bg-surface p-4">
            <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
              <h2 className="text-[13px] font-medium text-ink">成本趋势（点击时间段过滤明细）</h2>
              <Tabs
                value={metric}
                onValueChange={(value) => {
                  const next = new URLSearchParams(params);
                  next.set("metric", value);
                  setParams(next, { replace: true });
                }}
                items={[
                  { id: "cost", label: "费用" },
                  { id: "requests", label: "请求量" },
                ]}
                hidePanels
              />
            </div>
            <TrendChart
              title={metric === "cost" ? "费用随时间变化" : "请求量随时间变化"}
              points={seriesPoints}
              valueLabel={metric === "cost" ? "费用" : "请求"}
              formatValue={(value) => (metric === "cost" ? formatMoney(value, report?.currency) : formatTokens(value))}
              tone={metric === "cost" ? "warn" : "brand"}
              onSelect={(point) => {
                if (!point.at) return;
                const start = point.at;
                const end = new Date(new Date(start).getTime() + bucketMinutes * 60 * 1000).toISOString();
                const next = new URLSearchParams(params);
                next.set("from", start);
                next.set("to", end);
                setParams(next, { replace: true });
              }}
            />
            {from && (
              <p className="mt-2 flex items-center gap-2 text-[12px] text-ink-3">
                当前区间：{formatDateTime(from)}{to ? ` 至 ${formatDateTime(to)}` : ""}
                <button
                  type="button"
                  className="text-brand hover:underline"
                  onClick={() => {
                    const next = new URLSearchParams(params);
                    next.delete("from");
                    next.delete("to");
                    setParams(next, { replace: true });
                  }}
                >
                  清除区间
                </button>
              </p>
            )}
          </section>

          <div className="grid gap-4 xl:grid-cols-[minmax(0,360px)_minmax(0,1fr)]">
            <section className="rounded-[var(--radius-panel)] border border-line bg-surface p-4">
              <div className="mb-3 flex items-center justify-between">
                <h2 className="text-[13px] font-medium text-ink">费用分布</h2>
                <Tabs
                  value={dimension}
                  onValueChange={(value) => {
                    const next = new URLSearchParams(params);
                    next.set("dimension", value);
                    setParams(next, { replace: true });
                  }}
                  items={[
                    { id: "model", label: "模型" },
                    { id: "provider", label: "渠道" },
                    { id: "key", label: "密钥" },
                    { id: "project", label: "项目" },
                  ]}
                  hidePanels
                />
              </div>
              <DistributionBars
                rows={buckets.map((bucket) => ({
                  id: bucket.name,
                  label: bucket.name || "未标注",
                  value: bucket.cost,
                  secondary: `${bucket.requests} 次请求 · ${formatTokens(bucket.tokens)} tokens`,
                  tone: bucket.unpriced ? "warn" : "brand",
                }))}
                formatValue={(value) => formatMoney(value, report?.currency)}
                totalLabel="已计价合计"
              />
            </section>

            <section className="overflow-hidden rounded-[var(--radius-panel)] border border-line bg-surface">
              <div className="flex items-center gap-2 border-b border-line px-4 py-3">
                <Coins className="h-4 w-4 text-warn" />
                <h2 className="text-[13px] font-medium text-ink">明细</h2>
              </div>
              <DataTable
                columns={columns}
                rows={buckets}
                rowKey={(bucket) => bucket.name || "unknown"}
                loading={reportQuery.isPending}
                empty={<EmptyState title="暂无费用记录" description="这个统计区间没有请求。" />}
              />
            </section>
          </div>
        </>
      )}
    </div>
  );
}
