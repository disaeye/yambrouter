import { useMemo, useState } from "react";
import { Link, useNavigate, useSearchParams } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Cpu, MessageSquare, Play, RefreshCw, Search, Zap } from "lucide-react";
import { api } from "../../lib/api";
import { queryKeys, useLiveQuery } from "../../lib/query";
import { formatAgo, formatDuration } from "../../lib/format";
import { TONE_CLASS } from "../../lib/status";
import { PageHeader, FilterBar } from "../../components/data/page";
import { CHANNELS_TABS, DomainTabs } from "../../components/data/section-tabs";
import { DataTable } from "../../components/data/table";
import type { Column } from "../../components/data/table";
import { DescriptionList, Metric, StatusBadge, FreshnessLabel } from "../../components/data/display";
import { Button } from "../../components/ui/button";
import { Dialog } from "../../components/ui/dialog";
import { Input, Select } from "../../components/ui/field";
import { EmptyState } from "../../components/ui/feedback";
import { useToast } from "../../components/ui/toast";
import { useDebouncedValue } from "../../hooks";
import type { ModelAvailabilityState, ModelHealthRecord, Provider } from "../../types";

interface ModelCell {
  provider: Provider;
  redirectedTo?: string;
  health?: ModelHealthRecord;
}

interface ModelRow {
  model: string;
  providers: ModelCell[];
}

function modelStateMeta(state?: ModelAvailabilityState): {
  label: string;
  tone: "ok" | "warn" | "danger" | "info" | "neutral";
} {
  switch (state) {
    case "available":
      return { label: "可用", tone: "ok" };
    case "rate_limited":
      return { label: "限流", tone: "warn" };
    case "quota_exhausted":
      return { label: "欠费", tone: "danger" };
    case "auth_error":
      return { label: "鉴权失败", tone: "danger" };
    case "model_not_found":
      return { label: "模型不存在", tone: "danger" };
    case "unavailable":
      return { label: "不可用", tone: "danger" };
    default:
      return { label: "未拨测", tone: "neutral" };
  }
}

export default function ModelsPage() {
  const [params, setParams] = useSearchParams();
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const { toast } = useToast();

  const [search, setSearch] = useState(params.get("q") ?? "");
  const debounced = useDebouncedValue(search, 250);
  const providerFilter = params.get("provider") ?? "all";
  const [customModel, setCustomModel] = useState("");
  const [customProviderId, setCustomProviderId] = useState("");
  const [probingModel, setProbingModel] = useState<string | null>(null);
  const [inspecting, setInspecting] = useState<{ model: string; cell: ModelCell } | null>(null);

  const providersQuery = useQuery({
    queryKey: queryKeys.providers,
    queryFn: () => api.getProviders(),
  });
  const healthQuery = useLiveQuery(
    { queryKey: queryKeys.modelHealth, queryFn: () => api.getModelHealth() },
    20_000,
  );

  const providers = useMemo<Provider[]>(() => {
    const raw = providersQuery.data;
    return Array.isArray(raw) ? raw : (raw?.items ?? []);
  }, [providersQuery.data]);

  const providerById = useMemo(() => {
    const map = new Map<string, Provider>();
    for (const p of providers) map.set(p.id, p);
    return map;
  }, [providers]);

  const healthByKey = useMemo(() => {
    const map = new Map<string, ModelHealthRecord>();
    for (const rec of healthQuery.data?.items ?? []) {
      map.set(`${rec.provider_id}|${rec.model.toLowerCase()}`, rec);
    }
    return map;
  }, [healthQuery.data?.items]);

  const probeMutation = useMutation({
    mutationFn: (payload: { provider_id?: string; model?: string; pairs?: { provider_id: string; model: string }[] }) =>
      api.probeModels(payload),
    onSuccess: async (res) => {
      setProbingModel(null);
      await queryClient.invalidateQueries({ queryKey: queryKeys.modelHealth });
      toast({
        tone: res.summary.failed > 0 ? "info" : "success",
        title: `拨测完成：${res.summary.available}/${res.summary.total} 可用`,
        description: res.summary.failed > 0 ? `${res.summary.failed} 项不可用，点击节点可查看详细错误` : undefined,
      });
    },
    onError: (err) => {
      setProbingModel(null);
      toast({
        tone: "error",
        title: "拨测失败",
        description: err instanceof Error ? err.message : "未知错误",
      });
    },
  });

  const { rows, wildcardCount, multiChannelCount, availableCount, failedCount } = useMemo(() => {
    const map = new Map<string, ModelRow>();
    let wildcardProviders = 0;

    const ensureCell = (modelName: string, provider: Provider, redirectedTo?: string) => {
      if (providerFilter !== "all" && provider.id !== providerFilter) return;
      const entry = map.get(modelName) ?? { model: modelName, providers: [] };
      if (!entry.providers.some((cell) => cell.provider.id === provider.id)) {
        entry.providers.push({
          provider,
          redirectedTo,
          health: healthByKey.get(`${provider.id}|${modelName.toLowerCase()}`),
        });
      }
      map.set(modelName, entry);
    };

    for (const provider of providers) {
      const modelRedirects = provider.meta?.model_redirects ?? {};
      const tokens = (provider.models_supported ?? "")
        .split(/[,\s]+/)
        .map((s) => s.trim())
        .filter(Boolean);
      if (tokens.includes("*")) wildcardProviders += 1;

      for (const modelName of tokens) {
        if (modelName === "*") continue;
        const redirectedTo = Object.entries(modelRedirects).find(
          ([src]) => src.trim().toLowerCase() === modelName.toLowerCase(),
        )?.[1];
        ensureCell(modelName, provider, redirectedTo);
      }

      for (const [src, target] of Object.entries(modelRedirects)) {
        const clean = src.trim();
        if (!clean || clean === "*") continue;
        ensureCell(clean, provider, target);
      }
    }

    // Include any dynamically probed models (e.g. on wildcard providers)
    for (const rec of healthQuery.data?.items ?? []) {
      const p = providerById.get(rec.provider_id);
      if (p) {
        ensureCell(rec.model, p);
      }
    }

    const needle = debounced.trim().toLowerCase();
    const list = [...map.values()]
      .filter((item) => {
        if (!needle) return true;
        return (
          item.model.toLowerCase().includes(needle) ||
          item.providers.some((cell) => cell.provider.name.toLowerCase().includes(needle))
        );
      })
      .sort((a, b) => b.providers.length - a.providers.length || a.model.localeCompare(b.model));

    return {
      rows: list,
      wildcardCount: wildcardProviders,
      multiChannelCount: [...map.values()].filter((item) => item.providers.length > 1).length,
      availableCount: healthQuery.data?.summary.available ?? 0,
      failedCount: healthQuery.data?.summary.failed ?? 0,
    };
  }, [debounced, healthByKey, healthQuery.data?.items, healthQuery.data?.summary, providerById, providerFilter, providers]);

  const columns: Column<ModelRow>[] = [
    {
      id: "model",
      header: "模型标识",
      cell: (row) => (
        <div className="flex items-center gap-2">
          <Cpu className="h-3.5 w-3.5 shrink-0 text-ink-3" />
          <span className="mono font-medium text-ink">{row.model}</span>
        </div>
      ),
    },
    {
      id: "supply",
      header: "渠道可用性矩阵（点击查看详情 / 重新拨测）",
      cell: (row) => (
        <div className="flex flex-wrap gap-1.5">
          {row.providers.map((cell) => {
            const meta = modelStateMeta(cell.health?.state);
            const dotClass = TONE_CLASS[meta.tone].dot;
            return (
              <button
                key={cell.provider.id}
                type="button"
                onClick={(e) => {
                  e.stopPropagation();
                  setInspecting({ model: row.model, cell });
                }}
                className="inline-flex items-center gap-1.5 rounded-[5px] border border-line bg-surface-2 px-2 py-1 text-[11px] transition-colors hover:border-brand/50 hover:bg-surface"
              >
                <span className={`h-2 w-2 shrink-0 rounded-full ${dotClass}`} aria-hidden />
                <span className="font-medium text-ink">{cell.provider.name}</span>
                {cell.redirectedTo && <span className="mono text-ink-3">→ {cell.redirectedTo}</span>}
                {cell.health ? (
                  <span className={`mono ${meta.tone === "ok" ? "text-ok" : meta.tone === "danger" ? "text-danger" : "text-warn"}`}>
                    {cell.health.state === "available" ? formatDuration(cell.health.latency_ms) : meta.label}
                  </span>
                ) : (
                  <span className="text-ink-3">未测</span>
                )}
              </button>
            );
          })}
        </div>
      ),
    },
    {
      id: "count",
      header: "渠道数",
      align: "right",
      cell: (row) => <span className="mono">{row.providers.length}</span>,
    },
    {
      id: "actions",
      header: <span className="sr-only">操作</span>,
      align: "right",
      cell: (row) => (
        <div className="flex justify-end gap-1">
          <Button
            size="sm"
            variant="ghost"
            loading={probingModel === row.model && probeMutation.isPending}
            icon={<Zap className="h-3.5 w-3.5" />}
            onClick={(e) => {
              e.stopPropagation();
              setProbingModel(row.model);
              probeMutation.mutate({ model: row.model });
            }}
          >
            拨测
          </Button>
          <Button
            size="sm"
            variant="ghost"
            icon={<MessageSquare className="h-3.5 w-3.5" />}
            onClick={(e) => {
              e.stopPropagation();
              navigate(`/playground?model=${encodeURIComponent(row.model)}`);
            }}
          >
            调试
          </Button>
        </div>
      ),
    },
  ];

  return (
    <div className="space-y-4">
      <DomainTabs items={CHANNELS_TABS} ariaLabel="渠道视图切换" />
      <PageHeader
        title="模型可用性拨测"
        description="按「模型 × 渠道」发起真实最小推理请求，识别假活渠道、测试真实延迟与重命名映射。"
        breadcrumbs={[{ label: "渠道管理", to: "/channels" }, { label: "模型拨测" }]}
        meta={
          <>
            <FreshnessLabel updatedAt={healthQuery.dataUpdatedAt} refreshing={healthQuery.isFetching} />
            <span>{rows.length} 个模型</span>
          </>
        }
        actions={
          <>
            <Button
              size="sm"
              icon={<RefreshCw className={`h-3.5 w-3.5 ${healthQuery.isFetching ? "animate-spin" : ""}`} />}
              onClick={() => void healthQuery.refetch()}
            >
              刷新
            </Button>
            <Button
              size="sm"
              variant="primary"
              loading={probingModel === "__all__" && probeMutation.isPending}
              icon={<Zap className="h-3.5 w-3.5" />}
              onClick={() => {
                setProbingModel("__all__");
                probeMutation.mutate({});
              }}
            >
              拨测全部显式模型
            </Button>
          </>
        }
      />

      <div className="grid gap-4 sm:grid-cols-2 xl:grid-cols-4">
        <Metric label="模型数 / 多活" value={`${rows.length} / ${multiChannelCount}`} hint={<span>{wildcardCount} 个通配渠道 (*)</span>} />
        <Metric label="最近拨测可用" value={availableCount} tone={availableCount > 0 ? "ok" : undefined} hint={<span>真实推理返回 2xx</span>} />
        <Metric label="拨测异常项" value={failedCount} tone={failedCount > 0 ? "danger" : "ok"} hint={<span>含模型缺失 / 鉴权 / 限流</span>} />
        <Metric label="累计已测对数" value={healthQuery.data?.summary.total ?? 0} hint={<span>渠道 × 模型实时状态</span>} />
      </div>

      <section className="rounded-[var(--radius-panel)] border border-line bg-surface p-3.5">
        <div className="flex flex-wrap items-end gap-2">
          <div className="min-w-[220px] flex-1">
            <label className="mb-1 block text-[11px] font-medium text-ink-3">按模型名发起真实推理拨测（支持通配符 * 渠道）</label>
            <Input
              value={customModel}
              onChange={(e) => setCustomModel(e.target.value)}
              placeholder="输入任意模型名，如 claude-sonnet-4 或 gpt-4o"
              className="mono"
            />
          </div>
          <div className="min-w-[180px]">
            <label className="mb-1 block text-[11px] font-medium text-ink-3">目标渠道</label>
            <Select value={customProviderId} onChange={(e) => setCustomProviderId(e.target.value)}>
              <option value="">全部支持该模型的渠道</option>
              {providers.map((p) => (
                <option key={p.id} value={p.id}>
                  {p.name}
                </option>
              ))}
            </Select>
          </div>
          <Button
            variant="primary"
            disabled={!customModel.trim()}
            loading={probingModel === "__custom__" && probeMutation.isPending}
            icon={<Play className="h-3.5 w-3.5" />}
            onClick={() => {
              setProbingModel("__custom__");
              probeMutation.mutate({
                model: customModel.trim(),
                provider_id: customProviderId || undefined,
              });
            }}
          >
            真实推理拨测
          </Button>
        </div>
      </section>

      <FilterBar
        actions={
          <Button
            size="sm"
            variant="ghost"
            onClick={() => {
              setSearch("");
              setParams(new URLSearchParams(), { replace: true });
            }}
          >
            清除筛选
          </Button>
        }
      >
        <div className="relative min-w-[220px] flex-1">
          <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-ink-3" />
          <Input
            value={search}
            onChange={(e) => {
              setSearch(e.target.value);
              const next = new URLSearchParams(params);
              if (e.target.value) next.set("q", e.target.value);
              else next.delete("q");
              setParams(next, { replace: true });
            }}
            placeholder="搜索模型名称或渠道名"
            aria-label="搜索模型"
            data-search-input
            className="pl-8"
          />
        </div>
        <Select
          aria-label="按渠道筛选"
          value={providerFilter}
          onChange={(e) => {
            const next = new URLSearchParams(params);
            if (e.target.value === "all") next.delete("provider");
            else next.set("provider", e.target.value);
            setParams(next, { replace: true });
          }}
          className="w-auto min-w-[180px]"
        >
          <option value="all">全部渠道</option>
          {providers.map((p) => (
            <option key={p.id} value={p.id}>
              {p.name}
            </option>
          ))}
        </Select>
      </FilterBar>

      <section className="overflow-hidden rounded-[var(--radius-panel)] border border-line bg-surface">
        <DataTable
          columns={columns}
          rows={rows}
          rowKey={(row) => row.model}
          loading={providersQuery.isPending}
          error={providersQuery.error}
          onRetry={() => void providersQuery.refetch()}
          onRowClick={(row) => navigate(`/playground?model=${encodeURIComponent(row.model)}`)}
          empty={
            <EmptyState
              title="没有匹配的模型"
              description={wildcardCount > 0 ? "当前渠道使用通配符 *，请在上方输入模型名直接发起真实推理拨测。" : "接入渠道并拉取模型后，这里会汇总所有可用模型。"}
              filtered={Boolean(debounced || providerFilter !== "all")}
            />
          }
          renderMobileRow={(row) => (
            <div className="space-y-1.5">
              <div className="flex items-center justify-between gap-2">
                <span className="mono text-[13px] font-medium text-ink">{row.model}</span>
                <span className="mono text-[11px] text-ink-3">{row.providers.length} 渠道</span>
              </div>
              <div className="flex flex-wrap gap-1">
                {row.providers.map((cell) => (
                  <span key={cell.provider.id} className="rounded border border-line bg-surface-2 px-1.5 py-0.5 text-[11px] text-ink-2">
                    {cell.provider.name}
                  </span>
                ))}
              </div>
            </div>
          )}
        />
      </section>

      <Dialog
        open={Boolean(inspecting)}
        onOpenChange={(open) => !open && setInspecting(null)}
        title={`模型拨测详情 · ${inspecting?.model ?? ""}`}
        description={inspecting ? `渠道：${inspecting.cell.provider.name}` : undefined}
        footer={
          inspecting && (
            <>
              <Button
                variant="primary"
                loading={probeMutation.isPending}
                icon={<Zap className="h-3.5 w-3.5" />}
                onClick={async () => {
                  const res = await probeMutation.mutateAsync({
                    provider_id: inspecting.cell.provider.id,
                    model: inspecting.model,
                  });
                  if (res.items[0]) {
                    setInspecting({
                      model: inspecting.model,
                      cell: { ...inspecting.cell, health: res.items[0] },
                    });
                  }
                }}
              >
                立即真实拨测
              </Button>
              <Link
                to={`/channels/${inspecting.cell.provider.id}`}
                className="inline-flex h-8 items-center rounded-[var(--radius-control)] border border-line bg-surface px-3 text-[12px] text-ink-2 hover:text-ink"
              >
                查看渠道详情
              </Link>
              <Link
                to={`/playground?model=${encodeURIComponent(inspecting.model)}`}
                className="inline-flex h-8 items-center rounded-[var(--radius-control)] border border-line bg-surface px-3 text-[12px] text-ink-2 hover:text-ink"
              >
                去调试台验证
              </Link>
            </>
          )
        }
      >
        {inspecting && (
          <div className="space-y-3">
            <DescriptionList
              columns={2}
              items={[
                {
                  label: "当前状态",
                  value: <StatusBadge status={modelStateMeta(inspecting.cell.health?.state)} />,
                },
                {
                  label: "探测延迟",
                  value: inspecting.cell.health ? formatDuration(inspecting.cell.health.latency_ms) : "—",
                  mono: true,
                },
                {
                  label: "上游实际模型",
                  value: inspecting.cell.health?.target_model || inspecting.cell.redirectedTo || inspecting.model,
                  mono: true,
                },
                {
                  label: "出口协议",
                  value: inspecting.cell.health?.api_format || inspecting.cell.provider.protocol,
                  mono: true,
                },
                {
                  label: "HTTP 状态码",
                  value: inspecting.cell.health?.status_code || "—",
                  mono: true,
                },
                {
                  label: "最后检测",
                  value: inspecting.cell.health?.probed_at ? formatAgo(inspecting.cell.health.probed_at) : "未检测",
                },
              ]}
            />
            {inspecting.cell.health?.error && (
              <div className="rounded-[var(--radius-panel)] border border-danger/30 bg-danger/5 p-3">
                <p className="mb-1 text-[11px] font-medium text-danger">上游返回错误</p>
                <pre className="mono whitespace-pre-wrap break-all text-[12px] text-ink-2">
                  {inspecting.cell.health.error}
                </pre>
              </div>
            )}
          </div>
        )}
      </Dialog>
    </div>
  );
}
