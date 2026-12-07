import { useMemo, useState } from "react";
import { Link, useNavigate, useParams } from "react-router-dom";
import { useMutation, useQuery } from "@tanstack/react-query";
import { ArrowLeft, GitCompare, RefreshCw } from "lucide-react";
import { api } from "../../lib/api";
import { queryKeys } from "../../lib/query";
import { formatDateTime, formatDuration, formatMoney, formatTokens } from "../../lib/format";
import { httpStatus } from "../../lib/status";
import { PageHeader } from "../../components/data/page";
import {
  CodeBlock,
  CopyValue,
  DescriptionList,
  StatusBadge,
  Timeline,
} from "../../components/data/display";
import type { TimelineItem } from "../../components/data/display";
import { TraceWaterfall } from "../../components/data/trace-waterfall";
import { Button } from "../../components/ui/button";
import { EmptyState, InlineAlert, PageError, Skeleton } from "../../components/ui/feedback";
import { Tabs, TabPanel } from "../../components/ui/tabs";
import type { DecisionLog } from "../../types";

export default function RequestDetailPage() {
  const { requestId = "" } = useParams();
  const navigate = useNavigate();
  const [tab, setTab] = useState("overview");
  const [replay, setReplay] = useState<Awaited<ReturnType<typeof api.replayDecision>> | null>(null);

  const logQuery = useQuery({
    queryKey: queryKeys.logs({ requestRef: requestId, limit: 1 }),
    queryFn: async () => {
      const byRequest = await api.getLogs({ request_id: requestId, limit: 1 });
      if (byRequest.items?.length > 0) return byRequest;
      // A request without a client-supplied correlation id still has an audit
      // row id. The detail route may carry either one.
      return api.getLogs({ id: requestId, limit: 1 });
    },
    enabled: Boolean(requestId),
  });

  const log: DecisionLog | undefined = logQuery.data?.items?.[0];

  const traceQuery = useQuery({
    queryKey: queryKeys.traces(log?.request_id || requestId),
    queryFn: () => api.getTraceById(log?.request_id || requestId),
    enabled: Boolean(log),
    retry: false,
  });

  // 当时没有把候选与排除原因写入审计，因此用当前规则重放一次，并明确标注
  // 这是“当前配置”的解释，而不是历史事实。
  const routesQuery = useQuery({
    queryKey: queryKeys.routes,
    queryFn: () => api.getRoutes(),
    enabled: Boolean(log),
  });
  const simulationQuery = useQuery({
    queryKey: ["request-simulation", log?.id, routesQuery.dataUpdatedAt],
    queryFn: () =>
      api.simulateDraft({
        model: log?.model_requested ?? "",
        kind: log?.request_kind || "chat",
        session_id: log?.session_id || undefined,
        rules: routesQuery.data ?? [],
      }),
    enabled: Boolean(log) && routesQuery.isSuccess,
    retry: false,
  });

  const replayMutation = useMutation({
    mutationFn: () => api.replayDecision(log?.id ?? ""),
    onSuccess: (result) => setReplay(result),
  });

  const chainItems = useMemo<TimelineItem[]>(
    () =>
      (log?.decision_chain ?? []).map((step, index) => ({
        id: `${step.step}-${step.provider_id}-${index}`,
        title: (
          <span className="flex flex-wrap items-center gap-2">
            <span>第 {step.step} 步</span>
            <span className="text-ink-3">·</span>
            <span>{step.provider_name || step.provider_id}</span>
            <StatusBadge status={httpStatus(step.status_code)} showDot={false} />
            {step.session_rebound && <span className="text-[11px] text-info">会话重新绑定</span>}
          </span>
        ),
        detail: (
          <div className="space-y-1">
            <p>
              动作 <span className="mono">{step.action}</span>
              {step.api_format && <span className="mono ml-2 text-ink-3">{step.api_format}</span>}
              <span className="mono ml-2">{formatDuration(step.latency_ms)}</span>
            </p>
            {step.error && <p className="text-danger">{step.error}</p>}
            {step.losses && step.losses.length > 0 && (
              <p className="text-warn">转换丢失字段：{step.losses.join("、")}</p>
            )}
          </div>
        ),
        time: step.latency_ms ? formatDuration(step.latency_ms) : undefined,
        tone:
          (step.status_code ?? 0) >= 500 ? "danger" : (step.status_code ?? 0) >= 400 ? "warn" : "ok",
      })),
    [log],
  );

  const totalLosses = (log?.decision_chain ?? []).reduce(
    (sum, step) => sum + (step.losses?.length ?? 0),
    0,
  );

  if (logQuery.isError) {
    return <PageError message={logQuery.error.message} onRetry={() => void logQuery.refetch()} />;
  }

  if (logQuery.isPending) {
    return (
      <div className="space-y-4">
        <Skeleton className="h-8 w-64" />
        <Skeleton className="h-40" />
        <Skeleton className="h-64" />
      </div>
    );
  }

  if (!log) {
    return (
      <EmptyState
        title="找不到这条请求"
        description={`请求 ${requestId} 可能超过了审计保留期，或还没有写入日志。`}
        action={
          <Button icon={<ArrowLeft className="h-3.5 w-3.5" />} onClick={() => navigate("/requests")}>
            返回请求中心
          </Button>
        }
      />
    );
  }

  const status = httpStatus(log.status_code);

  return (
    <div className="space-y-4">
      <PageHeader
        title={
          <span className="flex flex-wrap items-center gap-2.5">
            请求详情
            <StatusBadge status={status} />
          </span>
        }
        breadcrumbs={[
          { label: "请求中心", to: "/requests" },
          { label: log.request_id || log.id },
        ]}
        description={`${log.model_requested}${log.model_resolved && log.model_resolved !== log.model_requested ? ` → ${log.model_resolved}` : ""}`}
        meta={
          <>
            <CopyValue value={log.request_id || log.id} label="复制请求 ID" />
            <span>{formatDateTime(log.created_at)}</span>
            {log.request_kind && <span>类型 {log.request_kind}</span>}
          </>
        }
        actions={
          <>
            <Button
              size="sm"
              icon={<GitCompare className="h-3.5 w-3.5" />}
              loading={replayMutation.isPending}
              onClick={() => replayMutation.mutate()}
            >
              对比当前配置
            </Button>
            <Button
              size="sm"
              icon={<RefreshCw className={`h-3.5 w-3.5 ${logQuery.isFetching ? "animate-spin" : ""}`} />}
              onClick={() => void logQuery.refetch()}
            >
              刷新
            </Button>
          </>
        }
      />

      <Tabs
        value={tab}
        onValueChange={setTab}
        items={[
          { id: "overview", label: "结果与决策" },
          { id: "trace", label: "追踪瀑布图" },
          { id: "usage", label: "用量与费用" },
          { id: "raw", label: "原始数据" },
        ]}
      >
        <TabPanel value="overview">
          <div className="grid gap-4 lg:grid-cols-[minmax(0,1fr)_320px]">
            <section className="space-y-4 rounded-[var(--radius-panel)] border border-line bg-surface p-4">
              <h2 className="text-[16px] font-semibold text-ink">处理时间线</h2>
              {chainItems.length > 0 ? (
                <Timeline items={chainItems} />
              ) : (
                <p className="text-[12px] text-ink-3">这条记录没有决策链。</p>
              )}
            </section>

            <aside className="space-y-4">
              <section className="rounded-[var(--radius-panel)] border border-line bg-surface p-4">
                <h2 className="mb-3 text-[13px] font-medium text-ink">结果摘要</h2>
                <DescriptionList
                  columns={1}
                  items={[
                    { label: "状态码", value: <span className="mono">{log.status_code}</span> },
                    { label: "耗时", value: <span className="mono">{formatDuration(log.latency_ms)}</span> },
                    {
                      label: "最终渠道",
                      value: log.final_provider_id ? (
                        <Link to={`/channels/${log.final_provider_id}`} className="text-brand hover:underline">
                          {log.final_provider_name || log.final_provider_id}
                        </Link>
                      ) : (
                        "未选择"
                      ),
                    },
                    {
                      label: "费用",
                      value: log.cost_known ? formatMoney(log.cost_usd ?? 0) : <span className="text-warn">未定价</span>,
                      mono: Boolean(log.cost_known),
                    },
                  ]}
                />
              </section>

              <section className="rounded-[var(--radius-panel)] border border-line bg-surface p-4">
                <h2 className="mb-3 text-[13px] font-medium text-ink">路由解释</h2>
                <DescriptionList
                  columns={1}
                  items={[
                    { label: "命中规则", value: log.metadata?.matched_rule ? String(log.metadata.matched_rule) : "默认路由" },
                    { label: "尝试次数", value: log.decision_chain?.length ?? 0, mono: true },
                    { label: "转换损失", value: totalLosses > 0 ? `${totalLosses} 个字段` : "无", mono: true },
                    { label: "会话", value: <span className="mono">{log.session_id || "—"}</span> },
                    { label: "客户端", value: <span className="mono">{log.client_ip || "—"}</span> },
                  ]}
                />

                <div className="mt-4 border-t border-line pt-3">
                  <h3 className="text-[12px] font-medium text-ink">候选渠道与排除原因</h3>
                  <p className="mt-0.5 text-[11px] leading-relaxed text-ink-3">
                    按当前规则与渠道状态模拟；历史请求的实际选择以上方决策链为准。
                  </p>
                  {simulationQuery.isPending ? (
                    <p className="mt-2 text-[12px] text-ink-3">正在按当前配置模拟…</p>
                  ) : simulationQuery.isError ? (
                    <p className="mt-2 text-[12px] text-danger">{simulationQuery.error.message}</p>
                  ) : simulationQuery.data ? (
                    <div className="mt-2 space-y-2">
                      <ul className="space-y-1">
                        {simulationQuery.data.candidates.map((candidate) => (
                          <li
                            key={candidate.id}
                            className={`rounded-[5px] border px-2 py-1 text-[12px] ${
                              candidate.selected ? "border-ok/35 bg-ok/5" : "border-line"
                            }`}
                          >
                            <div className="flex items-center justify-between gap-2">
                              <span className="truncate text-ink">{candidate.name}</span>
                              <span className="mono shrink-0 text-[11px] text-ink-3">P{candidate.priority} · W{candidate.weight}</span>
                            </div>
                            {candidate.excluded_reason && (
                              <p className="text-[11px] text-warn">排除：{candidate.excluded_reason}</p>
                            )}
                            {candidate.selected && <p className="text-[11px] text-ok">当前配置会选择它</p>}
                          </li>
                        ))}
                      </ul>
                      {simulationQuery.data.exclusions.length > 0 && (
                        <p className="text-[11px] text-ink-3">
                          共 {simulationQuery.data.exclusions.length} 个渠道被排除。
                        </p>
                      )}
                      <p className="text-[11px] text-ink-2">
                        当时最终渠道：
                        <span className="text-ink">{log.final_provider_name || log.final_provider_id || "未选择"}</span>
                        {simulationQuery.data.selected_provider_id ? (
                          <span className="ml-2 text-ink-3">
                            模拟选择：{simulationQuery.data.selected_provider_id === log.final_provider_id ? "与当时一致" : "与当时不同"}
                          </span>
                        ) : null}
                      </p>
                    </div>
                  ) : null}
                </div>
              </section>

              {log.task_id && (
                <InlineAlert tone="info" title="这是一次生成请求">
                  <Link to={`/generations/${log.task_id}`} className="text-brand hover:underline">
                    打开生成任务 {log.task_id}
                  </Link>
                </InlineAlert>
              )}
            </aside>
          </div>

          {replay && (
            <section className="mt-4 rounded-[var(--radius-panel)] border border-line bg-surface p-4">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <h2 className="text-[16px] font-semibold text-ink">实际决策与当前配置</h2>
                <StatusBadge
                  status={{
                    label: replay.changed ? "决策会改变" : "决策一致",
                    tone: replay.changed ? "warn" : "ok",
                  }}
                />
              </div>
              <div className="mt-3 grid gap-3 sm:grid-cols-2">
                <div className="rounded-[var(--radius-panel)] border border-line bg-surface-2/50 p-3">
                  <p className="text-[12px] text-ink-3">实际执行</p>
                  <p className="mt-1 text-[13px] text-ink">
                    {replay.original.provider_names.join(" → ") || "无候选渠道"}
                  </p>
                  <p className="mono mt-1 text-[11px] text-ink-3">
                    {replay.original.status_code} · {formatDuration(replay.original.latency_ms ?? 0)} ·{" "}
                    {replay.original.candidate_count} 个候选
                  </p>
                </div>
                <div className="rounded-[var(--radius-panel)] border border-line bg-surface-2/50 p-3">
                  <p className="text-[12px] text-ink-3">当前配置会选择</p>
                  <p className="mt-1 text-[13px] text-ink">
                    {replay.current.provider_names.join(" → ") || "无候选渠道"}
                  </p>
                  <p className="mono mt-1 text-[11px] text-ink-3">
                    {replay.current.candidate_count} 个候选
                  </p>
                </div>
              </div>
              {replay.notes && replay.notes.length > 0 && (
                <ul className="mt-3 space-y-1 text-[12px] text-ink-2">
                  {replay.notes.map((note) => (
                    <li key={note}>· {note}</li>
                  ))}
                </ul>
              )}
            </section>
          )}
        </TabPanel>

        <TabPanel value="trace">
          <section className="rounded-[var(--radius-panel)] border border-line bg-surface p-4">
            {traceQuery.isError ? (
              <PageError
                title="追踪数据加载失败"
                message={traceQuery.error.message}
                onRetry={() => void traceQuery.refetch()}
              />
            ) : traceQuery.isPending ? (
              <Skeleton className="h-48" />
            ) : (
              <>
                {!traceQuery.data?.enabled && (
                  <InlineAlert tone="info" className="mb-3">
                    请求追踪当前关闭。开启后新请求才会记录 span；开关位于
                    <Link to="/tracing" className="ml-1 text-brand hover:underline">
                      请求中心 / 请求追踪
                    </Link>
                    。
                  </InlineAlert>
                )}
                <TraceWaterfall spans={traceQuery.data?.items ?? []} />
              </>
            )}
          </section>
        </TabPanel>

        <TabPanel value="usage">
          <div className="grid gap-4 sm:grid-cols-2">
            <section className="rounded-[var(--radius-panel)] border border-line bg-surface p-4">
              <h2 className="mb-3 text-[13px] font-medium text-ink">Token 用量</h2>
              <DescriptionList
                items={[
                  { label: "输入", value: formatTokens(log.prompt_tokens), mono: true },
                  { label: "输出", value: formatTokens(log.completion_tokens), mono: true },
                  { label: "缓存读取", value: formatTokens(log.cached_tokens), mono: true },
                  {
                    label: "合计",
                    value: formatTokens(log.prompt_tokens + log.completion_tokens),
                    mono: true,
                  },
                ]}
              />
            </section>
            <section className="rounded-[var(--radius-panel)] border border-line bg-surface p-4">
              <h2 className="mb-3 text-[13px] font-medium text-ink">费用分项</h2>
              {log.cost_known && log.cost_breakdown ? (
                <DescriptionList
                  items={[
                    { label: "输入", value: formatMoney(log.cost_breakdown.input), mono: true },
                    { label: "输出", value: formatMoney(log.cost_breakdown.output), mono: true },
                    { label: "缓存读取", value: formatMoney(log.cost_breakdown.cache_read), mono: true },
                    { label: "缓存写入", value: formatMoney(log.cost_breakdown.cache_write), mono: true },
                    { label: "推理", value: formatMoney(log.cost_breakdown.reasoning), mono: true },
                    {
                      label: "计价模型",
                      value: log.cost_breakdown.priced_as ?? "—",
                      mono: true,
                    },
                  ]}
                />
              ) : (
                <InlineAlert tone="warn">
                  这次请求的模型没有价格，金额未计入统计。
                  <Link to="/cost/prices" className="ml-1 text-brand hover:underline">
                    补充价格
                  </Link>
                </InlineAlert>
              )}
            </section>
          </div>
        </TabPanel>

        <TabPanel value="raw">
          <CodeBlock code={JSON.stringify(log, null, 2)} label="审计记录 JSON" maxHeight={560} />
        </TabPanel>
      </Tabs>
    </div>
  );
}
