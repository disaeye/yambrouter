import { useEffect, useMemo, useState } from "react";
import { Link, useNavigate, useSearchParams } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  Download,
  Plus,
  RefreshCw,
  Search,
  Upload,
  Zap,
} from "lucide-react";
import { api } from "../../lib/api";
import { queryKeys, useLiveQuery } from "../../lib/query";
import { formatAgo, formatDuration, formatPercent } from "../../lib/format";
import { QuotaCalibrateDialog, formatQuotaAmount, formatQuotaResetCountdown } from "./QuotaCalibrateDialog";
import { healthState, providerStatus } from "../../lib/status";
import { PageHeader, FilterBar, ActiveFilters } from "../../components/data/page";
import { CHANNELS_TABS, DomainTabs } from "../../components/data/section-tabs";
import { StatusBadge, FreshnessLabel } from "../../components/data/display";
import { DataTable } from "../../components/data/table";
import type { Column } from "../../components/data/table";
import { Button } from "../../components/ui/button";
import { Input, Select, Textarea } from "../../components/ui/field";
import { DropdownMenu } from "../../components/ui/menu";
import { Dialog, ConfirmDialog } from "../../components/ui/dialog";
import { EmptyState, InlineAlert } from "../../components/ui/feedback";
import { useToast } from "../../components/ui/toast";
import { useDebouncedValue } from "../../hooks";
import { readonlyReason, usePermissions } from "../../hooks/permissions";
import type { Provider, WorkbenchChannel } from "../../types";

export default function ChannelsPage() {
  const [params, setParams] = useSearchParams();
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const { toast } = useToast();
  const permissions = usePermissions();
  const writeBlocked = readonlyReason(permissions);

  const [search, setSearch] = useState(params.get("q") ?? "");
  const debounced = useDebouncedValue(search, 300);
  const status = params.get("status") ?? "all";
  const health = params.get("health") ?? "all";
  const [importOpen, setImportOpen] = useState(false);
  const [importText, setImportText] = useState("");
  const [deleteTarget, setDeleteTarget] = useState<Provider | null>(null);
  const [calibrateTarget, setCalibrateTarget] = useState<Provider | null>(null);
  const [bulk, setBulk] = useState<{ running: boolean; done: number; total: number; failures: string[] }>({
    running: false,
    done: 0,
    total: 0,
    failures: [],
  });
  const [quotaFailures, setQuotaFailures] = useState<string[]>([]);
  const [selectedKeys, setSelectedKeys] = useState<Set<string>>(new Set());
  const [batchConfirm, setBatchConfirm] = useState(false);
  const [batchResult, setBatchResult] = useState<{ id: string; ok: boolean; error?: string }[] | null>(null);
  const [statusProgress, setStatusProgress] = useState<{ running: boolean; total: number; done: number } | null>(null);
  const [statusResult, setStatusResult] = useState<{ id: string; ok: boolean; error?: string }[] | null>(null);

  useEffect(() => {
    const next = new URLSearchParams(params);
    if (debounced) next.set("q", debounced);
    else next.delete("q");
    setParams(next, { replace: true });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [debounced]);

  const providersQuery = useQuery({
    queryKey: queryKeys.providers,
    queryFn: () => api.getProviders(),
  });
  const workbenchQuery = useLiveQuery(
    { queryKey: queryKeys.workbench, queryFn: () => api.getWorkbench() },
    15_000,
  );
  const driversQuery = useQuery({
    queryKey: queryKeys.drivers,
    queryFn: () => api.getDrivers(),
    staleTime: 120_000,
  });

  const providers = useMemo(() => {
    const raw = providersQuery.data;
    return Array.isArray(raw) ? raw : (raw?.items ?? []);
  }, [providersQuery.data]);

  const channelsById = useMemo(() => {
    const map = new Map<string, WorkbenchChannel>();
    for (const channel of workbenchQuery.data?.channels ?? []) map.set(channel.provider_id, channel);
    return map;
  }, [workbenchQuery.data?.channels]);

  const attentionFirst = params.get("attention") === "1";

  const rows = useMemo(() => {
    const needle = debounced.trim().toLowerCase();
    const filtered = providers.filter((provider) => {
      if (needle) {
        const haystack = `${provider.name} ${provider.driver} ${provider.models_supported}`.toLowerCase();
        if (!haystack.includes(needle)) return false;
      }
      if (status !== "all" && provider.status !== status) return false;
      const healthStateValue = channelsById.get(provider.id)?.health_state;
      if (health !== "all" && healthStateValue !== health) return false;
      return true;
    });
    if (!attentionFirst) return filtered;
    const severity = (provider: Provider) => {
      const channel = channelsById.get(provider.id);
      if (provider.status === "circuit_broken") return 0;
      if (channel?.health_state === "unhealthy") return 1;
      if (channel?.quota?.is_depleted) return 2;
      if (provider.status === "disabled") return 3;
      return 4;
    };
    return [...filtered].sort((a, b) => severity(a) - severity(b));
  }, [attentionFirst, channelsById, debounced, health, providers, status]);

  const pingAll = async () => {
    setBulk({ running: true, done: 0, total: rows.length, failures: [] });
    try {
      const result = await api.pingAllProviders();
      const entries = Object.entries(result.results ?? {});
      const failures = entries.flatMap(([id, entry]) =>
        entry.error ? [`${channelsById.get(id)?.provider_name ?? id}: ${entry.error}`] : [],
      );
      setBulk({ running: false, done: entries.length, total: entries.length, failures });
      toast({
        tone: failures.length > 0 ? "info" : "success",
        title: "批量探活完成",
        description: `${entries.length - failures.length}/${entries.length} 个渠道在线`,
      });
      await queryClient.invalidateQueries({ queryKey: queryKeys.workbench });
      await queryClient.invalidateQueries({ queryKey: queryKeys.health });
    } catch (error) {
      setBulk((current) => ({ ...current, running: false }));
      toast({ tone: "error", title: "批量探活失败", description: error instanceof Error ? error.message : "未知错误" });
    }
  };

  const syncQuotas = async () => {
    try {
      const result = await api.refreshAllQuotas();
      const failures = Object.entries(result.results ?? {}).flatMap(([id, entry]) =>
        entry.error ? [`${channelsById.get(id)?.provider_name ?? id}: ${entry.error}`] : [],
      );
      setQuotaFailures(failures);
      await queryClient.invalidateQueries({ queryKey: queryKeys.workbench });
      await queryClient.invalidateQueries({ queryKey: queryKeys.providers });
      toast({
        tone: failures.length > 0 ? "info" : "success",
        title: "余额同步完成",
        description: failures.length > 0 ? `${failures.length} 个渠道同步失败` : undefined,
      });
    } catch (error) {
      toast({ tone: "error", title: "余额同步失败", description: error instanceof Error ? error.message : "未知错误" });
    }
  };

  const exportMutation = useMutation({
    mutationFn: () => api.exportProviders(),
    onSuccess: (blob) => {
      const url = URL.createObjectURL(blob);
      const anchor = document.createElement("a");
      anchor.href = url;
      anchor.download = `providers-${Date.now()}.json`;
      anchor.click();
      URL.revokeObjectURL(url);
    },
    onError: (error) =>
      toast({ tone: "error", title: "导出失败", description: error instanceof Error ? error.message : "未知错误" }),
  });

  const deleteMutation = useMutation({
    mutationFn: (id: string) => api.deleteProvider(id),
    onSuccess: async () => {
      toast({ tone: "success", title: "渠道已删除" });
      setDeleteTarget(null);
      await queryClient.invalidateQueries({ queryKey: queryKeys.providers });
      await queryClient.invalidateQueries({ queryKey: queryKeys.workbench });
    },
    onError: (error) =>
      toast({ tone: "error", title: "删除失败", description: error instanceof Error ? error.message : "未知错误" }),
  });

  const batchDeleteMutation = useMutation({
    mutationFn: (ids: string[]) => api.batchDeleteProviders(ids),
    onSuccess: async (result) => {
      setBatchResult(result.results);
      setBatchConfirm(false);
      setSelectedKeys(new Set());
      await queryClient.invalidateQueries({ queryKey: queryKeys.providers });
      await queryClient.invalidateQueries({ queryKey: queryKeys.workbench });
      const failed = result.results.filter((item) => !item.ok).length;
      toast({
        tone: failed > 0 ? "info" : "success",
        title: `已删除 ${result.deleted_count} 个渠道`,
        description: failed > 0 ? `${failed} 个删除失败，可在结果中重试` : undefined,
      });
    },
    onError: (error) =>
      toast({ tone: "error", title: "批量删除失败", description: error instanceof Error ? error.message : "未知错误" }),
  });

  const batchStatusMutation = useMutation({
    mutationFn: async ({ ids, status }: { ids: string[]; status: "active" | "disabled" }) => {
      const results: { id: string; ok: boolean; error?: string }[] = [];
      setStatusResult(null);
      setStatusProgress({ running: true, total: ids.length, done: 0 });
      // One channel per request so the operator sees progress and a failure
      // names the channel instead of aborting the whole selection.
      for (const id of ids) {
        try {
          const response = await api.batchUpdateProviderStatus([id], status);
          results.push(response.results[0] ?? { id, ok: false, error: "没有返回结果" });
        } catch (error) {
          results.push({ id, ok: false, error: error instanceof Error ? error.message : "未知错误" });
        }
        setStatusProgress((current) =>
          current ? { ...current, done: current.done + 1 } : current,
        );
      }
      return results;
    },
    onSuccess: async (results) => {
      setStatusResult(results);
      setStatusProgress(null);
      setSelectedKeys(new Set());
      await queryClient.invalidateQueries({ queryKey: queryKeys.providers });
      await queryClient.invalidateQueries({ queryKey: queryKeys.workbench });
      const failed = results.filter((item) => !item.ok).length;
      toast({
        tone: failed > 0 ? "info" : "success",
        title: `已更新 ${results.length - failed} 个渠道`,
        description: failed > 0 ? `${failed} 个失败，可在结果中重试` : undefined,
      });
    },
    onError: (error) => {
      setStatusProgress(null);
      toast({ tone: "error", title: "批量更新失败", description: error instanceof Error ? error.message : "未知错误" });
    },
  });

  const toggleMutation = useMutation({
    mutationFn: (provider: Provider) =>
      api.saveProvider({
        ...provider,
        status: provider.status === "disabled" ? "active" : "disabled",
        expected_updated_at: provider.updated_at,
      }),
    onSuccess: async () => {
      toast({ tone: "success", title: "渠道状态已更新" });
      await queryClient.invalidateQueries({ queryKey: queryKeys.providers });
      await queryClient.invalidateQueries({ queryKey: queryKeys.workbench });
    },
    onError: (error) =>
      toast({ tone: "error", title: "状态更新失败", description: error instanceof Error ? error.message : "未知错误" }),
  });

  const activeFilters = [
    debounced ? { id: "q", label: `搜索：${debounced}`, onRemove: () => setSearch("") } : null,
    status !== "all"
      ? { id: "status", label: `状态：${providerStatus(status as never).label}`, onRemove: () => update({ status: null }) }
      : null,
    health !== "all"
      ? {
          id: "health",
          label: `健康：${healthState(health as never).label}`,
          onRemove: () => update({ health: null }),
        }
      : null,
  ].filter((item): item is NonNullable<typeof item> => item !== null);

  function update(patch: Record<string, string | null>) {
    const next = new URLSearchParams(params);
    for (const [key, value] of Object.entries(patch)) {
      if (value === null) next.delete(key);
      else next.set(key, value);
    }
    setParams(next, { replace: true });
  }

  const columns: Column<Provider>[] = [
    {
      id: "name",
      header: "渠道",
      cell: (provider) => (
        <div className="min-w-0">
          <Link to={`/channels/${provider.id}`} className="font-medium text-ink hover:text-brand">
            {provider.name}
          </Link>
          <p className="text-[11px] text-ink-3">
            {driversQuery.data?.find((driver) => driver.driver === provider.driver)?.display_name ?? provider.driver}
          </p>
        </div>
      ),
    },
    {
      id: "status",
      header: "状态",
      cell: (provider) => <StatusBadge status={providerStatus(provider.status)} />,
    },
    {
      id: "health",
      header: "健康",
      cell: (provider) => <StatusBadge status={healthState(channelsById.get(provider.id)?.health_state as never)} />,
    },
    {
      id: "success",
      header: "成功率",
      align: "right",
      cell: (provider) => {
        const channel = channelsById.get(provider.id);
        return channel?.samples ? (
          <span className="mono">{formatPercent(channel.success_rate ?? 0)}</span>
        ) : (
          <span className="text-ink-3">—</span>
        );
      },
    },
    {
      id: "models",
      header: "模型",
      align: "right",
      cell: (provider) =>
        provider.models_supported === "*" ? (
          <span className="text-ink-3">全部</span>
        ) : (
          <span className="mono">{provider.models_supported.split(/[,\s]+/).filter(Boolean).length}</span>
        ),
    },
    {
      id: "accounts",
      header: "账号",
      align: "right",
      cell: (provider) => {
        const accounts = channelsById.get(provider.id)?.accounts;
        if (!accounts) return <span className="text-ink-3">—</span>;
        return (
          <span className="mono">
            {accounts.ready}/{accounts.ready + accounts.cooldown + accounts.disabled}
          </span>
        );
      },
    },
    {
      id: "priority",
      header: "优先级 / 权重",
      align: "right",
      cell: (provider) => <span className="mono">P{provider.priority} · {provider.weight}</span>,
    },
    {
      id: "latency",
      header: "P95",
      align: "right",
      cell: (provider) => {
        const channel = channelsById.get(provider.id);
        return channel?.samples ? (
          <span className="mono">{formatDuration(channel.p95_ms ?? 0)}</span>
        ) : (
          <span className="mono text-ink-3">
            {provider.last_latency_ms ? formatDuration(provider.last_latency_ms) : "—"}
          </span>
        );
      },
    },
    {
      id: "probe",
      header: "最后探测",
      cell: (provider) => {
        const channel = channelsById.get(provider.id);
        return (
          <span className="mono text-[11px] text-ink-3">
            {channel?.last_probe_at ? formatAgo(channel.last_probe_at) : "—"}
          </span>
        );
      },
    },
    {
      id: "quota",
      header: "余额 / 窗口",
      align: "right",
      cell: (provider) => {
        const quota = channelsById.get(provider.id)?.quota ?? provider.quota;
        if (!quota) return <span className="text-ink-3">—</span>;
        const countdown = formatQuotaResetCountdown(quota.reset_at);
        return (
          <div className="text-right">
            <span className={quota.is_depleted ? "text-danger" : ""}>
              {formatQuotaAmount(quota)}
            </span>
            {countdown && <p className="mono text-[11px] text-ink-3">{countdown}</p>}
          </div>
        );
      },
    },
    {
      id: "actions",
      header: <span className="sr-only">操作</span>,
      align: "right",
      cell: (provider) => (
        <DropdownMenu
          items={[
            { id: "detail", label: "查看详情", onSelect: () => navigate(`/channels/${provider.id}`) },
            { id: "edit", label: "编辑配置", onSelect: () => navigate(`/channels/${provider.id}/edit`) },
            {
              id: "calibrate",
              label: "校准额度 / 窗口",
              disabled: !permissions.canWrite,
              onSelect: () => setCalibrateTarget(provider),
            },
            {
              id: "clone",
              label: "克隆渠道",
              onSelect: () => navigate(`/channels/new/edit?clone=${provider.id}`),
            },
            {
              id: "toggle",
              label: provider.status === "disabled" ? "启用渠道" : "停用渠道",
              tone: "warn",
              disabled: !permissions.canWrite,
              onSelect: () => toggleMutation.mutate(provider),
            },
            {
              id: "delete",
              label: "删除渠道",
              tone: "danger",
              disabled: !permissions.canWrite,
              onSelect: () => setDeleteTarget(provider),
            },
          ]}
        />
      ),
    },
  ];

  return (
    <div className="space-y-4">
      <DomainTabs items={CHANNELS_TABS} ariaLabel="渠道视图切换" />
      <PageHeader
        title="渠道管理"
        description="渠道的配置、账号、模型与健康状态在同一处处理；探活和余额同步按渠道返回结果。"
        meta={
          <>
            <FreshnessLabel updatedAt={workbenchQuery.dataUpdatedAt} refreshing={workbenchQuery.isFetching} />
            <span>{providers.length} 个渠道</span>
          </>
        }
        actions={
          <>
            <DropdownMenu
              label="更多渠道操作"
              trigger={
                <Button size="sm" icon={<RefreshCw className="h-3.5 w-3.5" />}>
                  批量操作
                </Button>
              }
              items={[
                { id: "ping", label: "探活全部渠道", icon: <Zap className="h-3.5 w-3.5" />, onSelect: () => void pingAll() },
                { id: "quota", label: "同步全部余额", onSelect: () => void syncQuotas() },
                { id: "export", label: "导出渠道配置", icon: <Download className="h-3.5 w-3.5" />, onSelect: () => exportMutation.mutate() },
                { id: "import", label: "导入渠道配置", icon: <Upload className="h-3.5 w-3.5" />, onSelect: () => setImportOpen(true) },
              ]}
            />
            <Link
              to="/channels/new/edit"
              aria-disabled={!permissions.canWrite}
              title={writeBlocked}
              onClick={(event) => {
                if (!permissions.canWrite) event.preventDefault();
              }}
              className={`inline-flex h-8 items-center gap-1.5 rounded-[var(--radius-control)] border border-brand bg-brand px-3 text-[12px] font-medium text-on-brand ${
                permissions.canWrite ? "" : "pointer-events-none opacity-50"
              }`}
            >
              <Plus className="h-3.5 w-3.5" />
              接入渠道
            </Link>
          </>
        }
      />

      {!permissions.canWrite && (
        <InlineAlert tone="warn" title="只读令牌">
          {writeBlocked}。可以查看、探活与导出，但不能修改渠道配置。
        </InlineAlert>
      )}

      {bulk.running && (
        <InlineAlert tone="info" title="正在探活渠道">
          已完成 {bulk.done}/{bulk.total}。探活结果会写入渠道健康记录。
        </InlineAlert>
      )}

      {bulk.failures.length > 0 && (
        <InlineAlert tone="warn" title={`${bulk.failures.length} 个渠道探活失败`}>
          <ul className="space-y-0.5">
            {bulk.failures.map((failure) => (
              <li key={failure}>{failure}</li>
            ))}
          </ul>
        </InlineAlert>
      )}

      {quotaFailures.length > 0 && (
        <InlineAlert tone="warn" title={`${quotaFailures.length} 个渠道余额同步失败`}>
          <ul className="space-y-0.5">
            {quotaFailures.map((failure) => (
              <li key={failure}>{failure}</li>
            ))}
          </ul>
        </InlineAlert>
      )}

      {statusProgress && (
        <InlineAlert tone="info" title="正在批量更新渠道状态">
          已完成 {statusProgress.done}/{statusProgress.total}
        </InlineAlert>
      )}

      {statusResult && (
        <InlineAlert
          tone={statusResult.some((item) => !item.ok) ? "warn" : "success"}
          title={`批量状态：成功 ${statusResult.filter((item) => item.ok).length} 个，失败 ${statusResult.filter((item) => !item.ok).length} 个`}
          action={
            statusResult.some((item) => !item.ok) ? (
              <Button
                size="sm"
                onClick={() =>
                  batchStatusMutation.mutate({
                    ids: statusResult.filter((item) => !item.ok).map((item) => item.id),
                    status: "active",
                  })
                }
              >
                重试失败项
              </Button>
            ) : undefined
          }
        >
          <ul className="space-y-0.5">
            {statusResult
              .filter((item) => !item.ok)
              .map((item) => (
                <li key={item.id}>
                  {channelsById.get(item.id)?.provider_name ?? item.id}：{item.error}
                </li>
              ))}
          </ul>
        </InlineAlert>
      )}

      <FilterBar
        actions={
          <Button size="sm" variant="ghost" onClick={() => setParams(new URLSearchParams(), { replace: true })}>
            清除筛选
          </Button>
        }
      >
        <div className="relative min-w-[220px] flex-1">
          <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-ink-3" />
          <Input
            value={search}
            onChange={(event) => setSearch(event.target.value)}
            placeholder="搜索渠道名称、类型或模型"
            aria-label="搜索渠道"
            data-search-input
            className="pl-8"
          />
        </div>
        <Select
          aria-label="渠道状态"
          value={status}
          onChange={(event) => update({ status: event.target.value === "all" ? null : event.target.value })}
          className="w-auto min-w-[130px]"
        >
          <option value="all">全部状态</option>
          <option value="active">启用</option>
          <option value="disabled">停用</option>
          <option value="circuit_broken">熔断</option>
        </Select>
        <Select
          aria-label="健康状态"
          value={health}
          onChange={(event) => update({ health: event.target.value === "all" ? null : event.target.value })}
          className="w-auto min-w-[130px]"
        >
          <option value="all">全部健康状态</option>
          <option value="healthy">健康</option>
          <option value="degraded">降级</option>
          <option value="unhealthy">不健康</option>
          <option value="unknown">未探测</option>
        </Select>
        <Button
          size="sm"
          variant={attentionFirst ? "primary" : "secondary"}
          aria-pressed={attentionFirst}
          onClick={() => update({ attention: attentionFirst ? null : "1" })}
        >
          异常优先
        </Button>
      </FilterBar>

      <ActiveFilters items={activeFilters} />

      {selectedKeys.size > 0 && (
        <div className="flex flex-wrap items-center justify-between gap-2 rounded-[var(--radius-panel)] border border-line bg-surface px-3 py-2">
          <span className="text-[12px] text-ink-2">已选择 {selectedKeys.size} 个渠道</span>
          <div className="flex items-center gap-2">
            <Button size="sm" variant="ghost" onClick={() => setSelectedKeys(new Set())}>
              清除选择
            </Button>
            <Button
              size="sm"
              variant="secondary"
              disabled={!permissions.canWrite || Boolean(statusProgress?.running)}
              title={writeBlocked}
              onClick={() => batchStatusMutation.mutate({ ids: [...selectedKeys], status: "active" })}
            >
              启用选中
            </Button>
            <Button
              size="sm"
              variant="warn"
              disabled={!permissions.canWrite || Boolean(statusProgress?.running)}
              title={writeBlocked}
              onClick={() => batchStatusMutation.mutate({ ids: [...selectedKeys], status: "disabled" })}
            >
              停用选中
            </Button>
            <Button
              size="sm"
              variant="danger"
              disabled={!permissions.canWrite}
              title={writeBlocked}
              onClick={() => setBatchConfirm(true)}
            >
              删除选中
            </Button>
          </div>
        </div>
      )}

      <section className="overflow-hidden rounded-[var(--radius-panel)] border border-line bg-surface">
        <DataTable
          columns={columns}
          rows={rows}
          rowKey={(provider) => provider.id}
          selectedKeys={selectedKeys}
          onSelectedChange={setSelectedKeys}
          loading={providersQuery.isPending}
          error={providersQuery.error}
          onRetry={() => void providersQuery.refetch()}
          onRowClick={(provider) => navigate(`/channels/${provider.id}`)}
          empty={
            <EmptyState
              title="还没有渠道"
              description="接入第一个上游渠道后，这里会显示健康、账号与余额。"
              filtered={providers.length > 0}
              action={
                <Link
                  to="/channels/new/edit"
                  className="inline-flex h-8 items-center gap-1.5 rounded-[var(--radius-control)] border border-brand bg-brand px-3 text-[12px] text-on-brand"
                >
                  <Plus className="h-3.5 w-3.5" />
                  接入渠道
                </Link>
              }
            />
          }
          renderMobileRow={(provider) => {
            const channel = channelsById.get(provider.id);
            return (
              <div className="flex items-start justify-between gap-3">
                <div className="min-w-0">
                  <p className="truncate text-[13px] font-medium text-ink">{provider.name}</p>
                  <p className="text-[12px] text-ink-3">{provider.driver}</p>
                  <p className="mono mt-1 text-[11px] text-ink-3">
                    P{provider.priority} · {provider.last_latency_ms ? formatDuration(provider.last_latency_ms) : "无延迟"}
                  </p>
                </div>
                <div className="flex shrink-0 flex-col items-end gap-1">
                  <StatusBadge status={providerStatus(provider.status)} />
                  <StatusBadge status={healthState(channel?.health_state as never)} />
                </div>
              </div>
            );
          }}
        />
      </section>

      {batchResult && (
        <InlineAlert
          tone={batchResult.some((item) => !item.ok) ? "warn" : "success"}
          title={`批量删除：成功 ${batchResult.filter((item) => item.ok).length} 个，失败 ${batchResult.filter((item) => !item.ok).length} 个`}
          action={
            batchResult.some((item) => !item.ok) ? (
              <Button
                size="sm"
                onClick={() => batchDeleteMutation.mutate(batchResult.filter((item) => !item.ok).map((item) => item.id))}
                loading={batchDeleteMutation.isPending}
              >
                重试失败项
              </Button>
            ) : undefined
          }
        >
          <ul className="space-y-0.5">
            {batchResult
              .filter((item) => !item.ok)
              .map((item) => (
                <li key={item.id}>
                  {channelsById.get(item.id)?.provider_name ?? item.id}：{item.error}
                </li>
              ))}
          </ul>
        </InlineAlert>
      )}

      <Dialog
        open={importOpen}
        onOpenChange={setImportOpen}
        title="导入渠道配置"
        description="粘贴导出的渠道 JSON，数组或带 providers 字段的对象都可以。"
        size="lg"
        footer={
          <>
            <Button onClick={() => setImportOpen(false)}>取消</Button>
            <Button
              variant="primary"
              onClick={async () => {
                try {
                  const parsed = JSON.parse(importText) as unknown;
                  const payload = Array.isArray(parsed)
                    ? { providers: parsed as Provider[] }
                    : (parsed as { providers?: Provider[]; raw_config?: string });
                  await api.importProviders(payload);
                  toast({ tone: "success", title: "渠道已导入" });
                  setImportOpen(false);
                  setImportText("");
                  await queryClient.invalidateQueries({ queryKey: queryKeys.providers });
                } catch (error) {
                  toast({
                    tone: "error",
                    title: "导入失败",
                    description: error instanceof Error ? error.message : "JSON 无法解析",
                  });
                }
              }}
              disabled={!importText.trim()}
            >
              导入
            </Button>
          </>
        }
      >
        <Textarea
          value={importText}
          onChange={(event) => setImportText(event.target.value)}
          rows={14}
          placeholder='[{"name": "渠道名", "driver": "deepseek", ...}]'
          className="mono"
        />
      </Dialog>

      <ConfirmDialog
        open={batchConfirm}
        onOpenChange={setBatchConfirm}
        title="批量删除渠道"
        message={`确定删除选中的 ${selectedKeys.size} 个渠道吗？`}
        impact={[
          "引用这些渠道的路由规则会失去目标",
          "历史请求与审计记录保留",
          "删除后无法恢复",
        ]}
        confirmLabel="确认删除"
        loading={batchDeleteMutation.isPending}
        onConfirm={() => batchDeleteMutation.mutate([...selectedKeys])}
      />

      <ConfirmDialog
        open={Boolean(deleteTarget)}
        onOpenChange={(open) => !open && setDeleteTarget(null)}
        title="删除渠道"
        message={`确定删除渠道「${deleteTarget?.name ?? ""}」吗？`}
        impact={[
          "引用它的路由规则仍然保留，但会失去这个目标渠道",
          "历史请求与审计记录不会被删除",
          "正在使用该渠道的请求会在下一次调度时改选其他渠道",
        ]}
        confirmLabel="确认删除"
        loading={deleteMutation.isPending}
        onConfirm={() => {
          if (deleteTarget) deleteMutation.mutate(deleteTarget.id);
        }}
      />

      <QuotaCalibrateDialog
        open={Boolean(calibrateTarget)}
        onOpenChange={(open) => !open && setCalibrateTarget(null)}
        providerId={calibrateTarget?.id ?? ""}
        providerName={calibrateTarget?.name ?? ""}
        quota={
          calibrateTarget
            ? (channelsById.get(calibrateTarget.id)?.quota ?? calibrateTarget.quota)
            : undefined
        }
      />
    </div>
  );
}
