import { useEffect, useMemo, useState } from "react";
import { Link, useNavigate, useSearchParams } from "react-router-dom";
import * as PopoverPrimitive from "@radix-ui/react-popover";
import { Download, RefreshCw, Search, SlidersHorizontal, X } from "lucide-react";
import { api } from "../../lib/api";
import { queryKeys } from "../../lib/query";
import { useQuery } from "@tanstack/react-query";
import { formatAgo, formatDuration, formatMoney, formatTokens, isTimeRangeId, rangeStart } from "../../lib/format";
import type { TimeRangeId } from "../../lib/format";
import { httpStatus } from "../../lib/status";
import { PageHeader, FilterBar, ActiveFilters, TimeRangePicker } from "../../components/data/page";
import { DomainTabs, REQUESTS_TABS } from "../../components/data/section-tabs";
import { StatusBadge, FreshnessLabel } from "../../components/data/display";
import { DataTable, Pagination } from "../../components/data/table";
import type { Column, SortState } from "../../components/data/table";
import { Button } from "../../components/ui/button";
import { Combobox } from "../../components/ui/combobox";
import { Input, Select } from "../../components/ui/field";
import { DropdownMenu } from "../../components/ui/menu";
import { EmptyState, InlineAlert } from "../../components/ui/feedback";
import { useToast } from "../../components/ui/toast";
import { useDebouncedValue } from "../../hooks";
import type { DecisionLog } from "../../types";

const OUTCOME_OPTIONS = [
  { value: "all", label: "全部结果" },
  { value: "success", label: "成功" },
  { value: "client_error", label: "客户端错误" },
  { value: "upstream_error", label: "上游错误" },
  { value: "timeout", label: "超时" },
  { value: "gateway_rejected", label: "网关拒绝" },
];

const PROTOCOL_OPTIONS = [
  { value: "", label: "全部协议" },
  { value: "openai.chat", label: "OpenAI Chat" },
  { value: "openai.responses", label: "OpenAI Responses" },
  { value: "anthropic.messages", label: "Anthropic Messages" },
  { value: "gemini.contents", label: "Gemini Contents" },
];

const SORT_IDS = new Set(["created_at", "latency_ms", "cost_usd"]);

export default function RequestsPage() {
  const [params, setParams] = useSearchParams();
  const navigate = useNavigate();
  const { toast } = useToast();

  const q = params.get("q") ?? "";
  const outcome = params.get("outcome") ?? "";
  const providerId = params.get("provider_id") ?? "";
  const model = params.get("model") ?? "";
  const projectId = params.get("project_id") ?? "";
  const apiKeyId = params.get("api_key_id") ?? "";
  const protocol = params.get("protocol") ?? "";
  const lossesOnly = params.get("losses") === "1";
  const rangeParam = params.get("range") ?? "24h";
  const range: TimeRangeId = isTimeRangeId(rangeParam) ? rangeParam : "24h";
  const from = params.get("from");
  const to = params.get("to");
  const page = Math.max(1, Number(params.get("page") ?? 1));
  const pageSize = Math.max(10, Math.min(200, Number(params.get("page_size") ?? 50)));
  const sortId = params.get("sort") ?? "created_at";
  const sort: SortState = {
    id: SORT_IDS.has(sortId) ? sortId : "created_at",
    direction: params.get("order") === "asc" ? "asc" : "desc",
  };

  const [searchInput, setSearchInput] = useState(q);
  const debouncedSearch = useDebouncedValue(searchInput, 350);
  const [modelInput, setModelInput] = useState(model);
  const debouncedModel = useDebouncedValue(modelInput, 350);

  useEffect(() => {
    setSearchInput(q);
  }, [q]);

  useEffect(() => {
    setModelInput(model);
  }, [model]);

  useEffect(() => {
    if (debouncedModel === model) return;
    update({ model: debouncedModel || null, page: "1" });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [debouncedModel]);

  useEffect(() => {
    if (debouncedSearch === q) return;
    update({ q: debouncedSearch || null, page: "1" });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [debouncedSearch]);

  function update(patch: Record<string, string | null>) {
    const next = new URLSearchParams(params);
    for (const [key, value] of Object.entries(patch)) {
      if (value === null || value === "") next.delete(key);
      else next.set(key, value);
    }
    setParams(next, { replace: true });
  }

  const queryParams = useMemo(() => {
    const since = from ?? rangeStart(range).toISOString();
    return {
      q: q || undefined,
      outcome: outcome || undefined,
      provider_id: providerId || undefined,
      model: model || undefined,
      project_id: projectId || undefined,
      api_key_id: apiKeyId || undefined,
      protocol: protocol || undefined,
      losses: lossesOnly ? 1 : undefined,
      since,
      until: to || undefined,
      limit: pageSize,
      offset: (page - 1) * pageSize,
      sort: sort.id as "created_at" | "latency_ms" | "cost_usd",
      order: sort.direction,
    };
  }, [apiKeyId, from, lossesOnly, model, outcome, page, pageSize, projectId, protocol, providerId, q, range, sort.direction, sort.id, to]);

  const logsQuery = useQuery({
    queryKey: queryKeys.logs(queryParams),
    queryFn: () => api.getLogs(queryParams),
    placeholderData: (previous) => previous,
  });

  const workbenchQuery = useQuery({
    queryKey: queryKeys.workbench,
    queryFn: () => api.getWorkbench(),
    staleTime: 60_000,
  });
  const projectsQuery = useQuery({ queryKey: queryKeys.projects, queryFn: () => api.getProjects() });
  const keysQuery = useQuery({ queryKey: queryKeys.keys, queryFn: () => api.getKeys() });

  const projects = projectsQuery.data ?? [];
  const keys = keysQuery.data?.items ?? [];

  const channels = workbenchQuery.data?.channels ?? [];
  const rows = logsQuery.data?.items ?? [];
  const total = logsQuery.data?.total ?? 0;
  const secondaryFilterCount =
    (model ? 1 : 0) + (projectId ? 1 : 0) + (apiKeyId ? 1 : 0) + (protocol ? 1 : 0) + (lossesOnly ? 1 : 0);

  const activeFilters = [
    q ? { id: "q", label: `搜索：${q}`, onRemove: () => update({ q: null, page: "1" }) } : null,
    outcome
      ? {
          id: "outcome",
          label: OUTCOME_OPTIONS.find((option) => option.value === outcome)?.label ?? outcome,
          onRemove: () => update({ outcome: null, page: "1" }),
        }
      : null,
    providerId
      ? {
          id: "provider",
          label: `渠道：${channels.find((channel) => channel.provider_id === providerId)?.provider_name ?? providerId}`,
          onRemove: () => update({ provider_id: null, page: "1" }),
        }
      : null,
    model ? { id: "model", label: `模型：${model}`, onRemove: () => update({ model: null, page: "1" }) } : null,
    projectId
      ? {
          id: "project",
          label: `项目：${projects.find((project) => project.project_id === projectId)?.project_name ?? projectId}`,
          onRemove: () => update({ project_id: null, page: "1" }),
        }
      : null,
    apiKeyId
      ? {
          id: "key",
          label: `密钥：${keys.find((key) => key.id === apiKeyId)?.name ?? apiKeyId}`,
          onRemove: () => update({ api_key_id: null, page: "1" }),
        }
      : null,
    protocol
      ? {
          id: "protocol",
          label: `协议：${PROTOCOL_OPTIONS.find((option) => option.value === protocol)?.label ?? protocol}`,
          onRemove: () => update({ protocol: null, page: "1" }),
        }
      : null,
    lossesOnly ? { id: "losses", label: "仅看转换损失", onRemove: () => update({ losses: null, page: "1" }) } : null,
    from
      ? {
          id: "window",
          label: `时间：${new Date(from).toLocaleString("zh-CN")}${to ? ` – ${new Date(to).toLocaleTimeString("zh-CN")}` : " 起"}`,
          onRemove: () => update({ from: null, to: null, page: "1" }),
        }
      : null,
  ].filter((item): item is NonNullable<typeof item> => item !== null);

  const exportLogs = async (format: "csv" | "json") => {
    try {
      const blob = await api.exportLogs(queryParams, format);
      const url = URL.createObjectURL(blob);
      const anchor = document.createElement("a");
      anchor.href = url;
      anchor.download = `requests-${new Date().toISOString().slice(0, 19).replace(/[:T]/g, "-")}.${format}`;
      anchor.click();
      URL.revokeObjectURL(url);
      toast({ tone: "success", title: "导出完成", description: `已按当前筛选条件导出 ${format.toUpperCase()} 文件。` });
    } catch (error) {
      toast({
        tone: "error",
        title: "导出失败",
        description: error instanceof Error ? error.message : "未知错误",
      });
    }
  };

  const columns: Column<DecisionLog>[] = [
    {
      id: "created_at",
      header: "时间",
      sortable: true,
      cell: (log) => (
        <span className="mono whitespace-nowrap text-[12px] text-ink-2" title={new Date(log.created_at).toLocaleString("zh-CN")}>
          {formatAgo(log.created_at)}
        </span>
      ),
    },
    {
      id: "status",
      header: "状态",
      cell: (log) => <StatusBadge status={httpStatus(log.status_code)} />,
    },
    {
      id: "model",
      header: "模型",
      cell: (log) => (
        <div className="min-w-0">
          <p className="max-w-[220px] truncate font-medium text-ink" title={log.model_requested}>
            {log.model_requested}
          </p>
          {log.model_resolved && log.model_resolved !== log.model_requested && (
            <p className="mono max-w-[220px] truncate text-[11px] text-ink-3">→ {log.model_resolved}</p>
          )}
        </div>
      ),
    },
    {
      id: "provider",
      header: "最终渠道",
      cell: (log) =>
        log.final_provider_id ? (
          <Link
            to={`/channels/${log.final_provider_id}`}
            onClick={(event) => event.stopPropagation()}
            className="max-w-[180px] truncate text-brand hover:underline"
          >
            {log.final_provider_name || log.final_provider_id}
          </Link>
        ) : (
          <span className="text-ink-3">未选择</span>
        ),
    },
    {
      id: "latency_ms",
      header: "耗时",
      sortable: true,
      align: "right",
      cell: (log) => <span className="mono">{formatDuration(log.latency_ms)}</span>,
    },
    {
      id: "tokens",
      header: "Token",
      align: "right",
      cell: (log) => (
        <span className="mono" title={`输入 ${log.prompt_tokens} · 输出 ${log.completion_tokens}`}>
          {formatTokens(log.prompt_tokens + log.completion_tokens)}
        </span>
      ),
    },
    {
      id: "cost_usd",
      header: "费用",
      sortable: true,
      align: "right",
      cell: (log) =>
        log.cost_known ? (
          <span className="mono">{formatMoney(log.cost_usd ?? 0)}</span>
        ) : (
          <span className="text-[12px] text-warn">未定价</span>
        ),
    },
    {
      id: "flags",
      header: "标记",
      align: "right",
      cell: (log) => {
        const attempts = log.decision_chain?.length ?? 0;
        const losses = (log.decision_chain ?? []).reduce((sum, step) => sum + (step.losses?.length ?? 0), 0);
        return (
          <div className="flex items-center justify-end gap-1">
            {attempts > 1 && (
              <span className="rounded-full border border-warn/30 bg-warn/10 px-1.5 text-[11px] text-warn">
                重试 {attempts - 1}
              </span>
            )}
            {losses > 0 && (
              <span className="rounded-full border border-warn/30 bg-warn/10 px-1.5 text-[11px] text-warn">
                丢 {losses}
              </span>
            )}
            {log.task_id && (
              <Link
                to={`/generations/${log.task_id}`}
                onClick={(event) => event.stopPropagation()}
                className="text-[11px] text-info hover:underline"
              >
                任务
              </Link>
            )}
          </div>
        );
      },
    },
  ];

  return (
    <div className="space-y-4">
      <DomainTabs items={REQUESTS_TABS} ariaLabel="请求视图切换" />
      <PageHeader
        title="请求中心"
        description="查询、筛选与导出全部请求审计；打开一条记录可以看到重试链、协议转换损失和路由决策。"
        meta={
          <>
            <FreshnessLabel updatedAt={logsQuery.dataUpdatedAt} refreshing={logsQuery.isFetching} />
            <span>共 {total} 条记录</span>
          </>
        }
        actions={
          <>
            <DropdownMenu
              label="导出"
              trigger={
                <Button size="sm" icon={<Download className="h-3.5 w-3.5" />}>
                  导出
                </Button>
              }
              items={[
                { id: "csv", label: "导出当前筛选 CSV", onSelect: () => void exportLogs("csv") },
                { id: "json", label: "导出当前筛选 JSON", onSelect: () => void exportLogs("json") },
              ]}
            />
            <Button
              size="sm"
              onClick={() => void logsQuery.refetch()}
              icon={<RefreshCw className={`h-3.5 w-3.5 ${logsQuery.isFetching ? "animate-spin" : ""}`} />}
            >
              刷新
            </Button>
          </>
        }
      />

      <FilterBar
        actions={
          <Button
            size="sm"
            variant="ghost"
            onClick={() => setParams(new URLSearchParams(), { replace: true })}
            disabled={activeFilters.length === 0 && range === "24h"}
          >
            清除筛选
          </Button>
        }
      >
        <div className="relative min-w-[200px] flex-1">
          <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-ink-3" />
          <Input
            value={searchInput}
            onChange={(event) => setSearchInput(event.target.value)}
            placeholder="搜索请求 ID、会话、模型、渠道或客户端地址"
            aria-label="搜索请求"
            data-search-input
            className="pl-8"
          />
          {searchInput && (
            <button
              type="button"
              aria-label="清除搜索"
              onClick={() => {
                setSearchInput("");
                update({ q: null, page: "1" });
              }}
              className="absolute right-2 top-1/2 -translate-y-1/2 text-ink-3 hover:text-ink"
            >
              <X className="h-3.5 w-3.5" />
            </button>
          )}
        </div>

        <Combobox
          label="渠道筛选"
          value={providerId}
          onChange={(next) => update({ provider_id: next || null, page: "1" })}
          options={[
            { value: "", label: "全部渠道" },
            ...channels.map((channel) => ({ value: channel.provider_id, label: channel.provider_name })),
          ]}
        />

        <TimeRangePicker
          value={range}
          onChange={(value) => update({ range: value, from: null, to: null, page: "1" })}
        />

        <PopoverPrimitive.Root>
          <PopoverPrimitive.Trigger asChild>
            <Button size="sm" variant={secondaryFilterCount > 0 ? "primary" : "secondary"} icon={<SlidersHorizontal className="h-3.5 w-3.5" />}>
              更多筛选{secondaryFilterCount > 0 ? ` (${secondaryFilterCount})` : ""}
            </Button>
          </PopoverPrimitive.Trigger>
          <PopoverPrimitive.Portal>
            <PopoverPrimitive.Content
              align="end"
              sideOffset={6}
              className="menu-surface z-50 w-[min(92vw,340px)] space-y-3 rounded-[var(--radius-panel)] border border-line bg-surface p-4 shadow-[var(--shadow-menu)]"
            >
              <div className="flex items-center justify-between">
                <span className="text-[13px] font-semibold text-ink">更多筛选条件</span>
                {secondaryFilterCount > 0 && (
                  <button
                    type="button"
                    className="text-[12px] text-brand hover:underline"
                    onClick={() => {
                      setModelInput("");
                      update({ model: null, project_id: null, api_key_id: null, protocol: null, losses: null, page: "1" });
                    }}
                  >
                    重置
                  </button>
                )}
              </div>
              <div className="space-y-2.5">
                <div>
                  <label className="mb-1 block text-[12px] font-medium text-ink-2">模型</label>
                  <Input
                    value={modelInput}
                    onChange={(event) => setModelInput(event.target.value)}
                    placeholder="按模型筛选"
                    aria-label="按模型筛选"
                  />
                </div>
                <div>
                  <label className="mb-1 block text-[12px] font-medium text-ink-2">项目</label>
                  <Combobox
                    label="项目筛选"
                    value={projectId}
                    onChange={(next) => update({ project_id: next || null, page: "1" })}
                    options={[
                      { value: "", label: "全部项目" },
                      ...projects.map((project) => ({ value: project.project_id, label: project.project_name })),
                    ]}
                    className="w-full"
                  />
                </div>
                <div>
                  <label className="mb-1 block text-[12px] font-medium text-ink-2">客户端密钥</label>
                  <Combobox
                    label="密钥筛选"
                    value={apiKeyId}
                    onChange={(next) => update({ api_key_id: next || null, page: "1" })}
                    options={[
                      { value: "", label: "全部密钥" },
                      ...keys.map((key) => ({ value: key.id, label: key.name, hint: key.id })),
                    ]}
                    className="w-full"
                  />
                </div>
                <div>
                  <label className="mb-1 block text-[12px] font-medium text-ink-2">入口协议</label>
                  <Select
                    aria-label="协议筛选"
                    value={protocol}
                    onChange={(event) => update({ protocol: event.target.value || null, page: "1" })}
                  >
                    {PROTOCOL_OPTIONS.map((option) => (
                      <option key={option.value} value={option.value}>
                        {option.label}
                      </option>
                    ))}
                  </Select>
                </div>
                <div className="pt-1">
                  <Button
                    size="sm"
                    variant={lossesOnly ? "primary" : "secondary"}
                    aria-pressed={lossesOnly}
                    onClick={() => update({ losses: lossesOnly ? null : "1", page: "1" })}
                    className="w-full justify-center"
                  >
                    仅看转换损失
                  </Button>
                </div>
              </div>
            </PopoverPrimitive.Content>
          </PopoverPrimitive.Portal>
        </PopoverPrimitive.Root>
      </FilterBar>

      <ActiveFilters
        items={activeFilters}
        onClear={() => setParams(new URLSearchParams({ range }), { replace: true })}
      />

      {logsQuery.isError ? (
        <InlineAlert
          tone="danger"
          title="请求日志加载失败"
          action={<Button size="sm" onClick={() => void logsQuery.refetch()}>重试</Button>}
        >
          {logsQuery.error.message}
        </InlineAlert>
      ) : (
        <section className="overflow-hidden rounded-[var(--radius-panel)] border border-line bg-surface">
          <DataTable
            columns={columns}
            rows={rows}
            rowKey={(log) => log.id}
            loading={logsQuery.isPending}
            onRowClick={(log) => navigate(`/requests/${log.request_id || log.id}`)}
            sort={sort}
            onSortChange={(next) => update({ sort: next.id, order: next.direction, page: "1" })}
            empty={
              <EmptyState
                title="没有匹配的请求"
                description="检查时间范围或筛选条件；审计记录只保留配置的保留期。"
                filtered={activeFilters.length > 0}
                action={
                  activeFilters.length > 0 ? (
                    <Button size="sm" onClick={() => setParams(new URLSearchParams(), { replace: true })}>
                      清除筛选
                    </Button>
                  ) : undefined
                }
              />
            }
            renderMobileRow={(log) => (
              <div className="flex items-start justify-between gap-3">
                <div className="min-w-0">
                  <p className="truncate text-[13px] font-medium text-ink">{log.model_requested}</p>
                  <p className="truncate text-[12px] text-ink-2">{log.final_provider_name || "未选择渠道"}</p>
                  <p className="mono mt-0.5 text-[11px] text-ink-3">
                    {formatDuration(log.latency_ms)} · {formatAgo(log.created_at)}
                  </p>
                </div>
                <div className="flex shrink-0 flex-col items-end gap-1">
                  <StatusBadge status={httpStatus(log.status_code)} />
                  {log.cost_known ? (
                    <span className="mono text-[12px] text-ink-2">{formatMoney(log.cost_usd ?? 0)}</span>
                  ) : (
                    <span className="text-[11px] text-warn">未定价</span>
                  )}
                </div>
              </div>
            )}
          />
          <Pagination
            page={page}
            pageSize={pageSize}
            total={total}
            onPageChange={(next) => update({ page: String(next) })}
            onPageSizeChange={(next) => update({ page_size: String(next), page: "1" })}
          />
        </section>
      )}
    </div>
  );
}
