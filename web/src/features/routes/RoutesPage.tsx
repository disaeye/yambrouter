import { useEffect, useMemo, useState } from "react";
import { Link, useNavigate, useSearchParams } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Plus, RefreshCw, Search } from "lucide-react";
import { api } from "../../lib/api";
import { queryKeys } from "../../lib/query";
import { formatDateTime } from "../../lib/format";
import { PageHeader, FilterBar } from "../../components/data/page";
import { DataTable } from "../../components/data/table";
import type { Column } from "../../components/data/table";
import { StatusBadge, FreshnessLabel } from "../../components/data/display";
import { Button } from "../../components/ui/button";
import { Input } from "../../components/ui/field";
import { DropdownMenu } from "../../components/ui/menu";
import { ConfirmDialog } from "../../components/ui/dialog";
import { EmptyState } from "../../components/ui/feedback";
import { useToast } from "../../components/ui/toast";
import { readonlyReason, usePermissions } from "../../hooks/permissions";
import { useDebouncedValue } from "../../hooks";
import type { RouteRule } from "../../types";

const STRATEGY_LABELS: Record<string, string> = {
  weight: "默认权重",
  plan_first: "套餐优先",
  latency: "延迟优先",
  cost: "成本优先",
};

const KIND_LABELS: Record<string, string> = {
  chat: "对话",
  embedding: "向量",
  image: "图片",
  video: "视频",
};

export default function RoutesPage() {
  const [params, setParams] = useSearchParams();
  const [search, setSearch] = useState(params.get("q") ?? "");
  const debounced = useDebouncedValue(search, 300);
  const [deleteTarget, setDeleteTarget] = useState<RouteRule | null>(null);
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const { toast } = useToast();
  const permissions = usePermissions();
  const writeBlocked = readonlyReason(permissions);

  useEffect(() => {
    const next = new URLSearchParams(params);
    if (debounced) next.set("q", debounced);
    else next.delete("q");
    setParams(next, { replace: true });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [debounced]);

  const routesQuery = useQuery({ queryKey: queryKeys.routes, queryFn: () => api.getRoutes() });
  const providersQuery = useQuery({ queryKey: queryKeys.providers, queryFn: () => api.getProviders() });

  const providers = useMemo(() => {
    const raw = providersQuery.data;
    return Array.isArray(raw) ? raw : (raw?.items ?? []);
  }, [providersQuery.data]);

  const providerNames = useMemo(() => {
    const map = new Map<string, string>();
    for (const provider of providers) map.set(provider.id, provider.name);
    return map;
  }, [providers]);

  const routes = useMemo(() => {
    const needle = debounced.trim().toLowerCase();
    return (routesQuery.data ?? []).filter((route) => {
      if (!needle) return true;
      return `${route.name} ${route.pattern} ${route.target_model ?? ""}`.toLowerCase().includes(needle);
    });
  }, [debounced, routesQuery.data]);

  const deleteMutation = useMutation({
    mutationFn: (id: string) => api.deleteRoute(id),
    onSuccess: async () => {
      toast({ tone: "success", title: "路由规则已删除" });
      setDeleteTarget(null);
      await queryClient.invalidateQueries({ queryKey: queryKeys.routes });
    },
    onError: (error) =>
      toast({ tone: "error", title: "删除失败", description: error instanceof Error ? error.message : "未知错误" }),
  });

  const columns: Column<RouteRule>[] = [
    {
      id: "name",
      header: "规则",
      cell: (route) => (
        <div className="min-w-0">
          <Link to={`/routes/${route.id}`} className="font-medium text-ink hover:text-brand">
            {route.name}
          </Link>
          <p className="mono truncate text-[11px] text-ink-3">{route.id}</p>
        </div>
      ),
    },
    {
      id: "pattern",
      header: "匹配模型",
      cell: (route) => <span className="mono text-[12px] text-ink-2">{route.pattern}</span>,
    },
    {
      id: "target",
      header: "重写为",
      cell: (route) => (route.target_model ? <span className="mono text-[12px]">{route.target_model}</span> : <span className="text-ink-3">不重写</span>),
    },
    {
      id: "kinds",
      header: "请求类型",
      cell: (route) =>
        route.request_kinds && route.request_kinds.length > 0 ? (
          <div className="flex flex-wrap gap-1">
            {route.request_kinds.map((kind) => (
              <span key={kind} className="rounded-full border border-line bg-surface-2 px-1.5 text-[11px] text-ink-2">
                {KIND_LABELS[kind] ?? kind}
              </span>
            ))}
          </div>
        ) : (
          <span className="text-ink-3">全部</span>
        ),
    },
    {
      id: "targets",
      header: "目标渠道",
      cell: (route) => (
        <div className="flex max-w-[260px] flex-wrap gap-1">
          {route.target_provider_ids.length === 0 ? (
            <span className="text-ink-3">按全局优先级</span>
          ) : (
            route.target_provider_ids.map((id) => (
              <span key={id} className="truncate rounded-full border border-line bg-surface-2 px-1.5 text-[11px] text-ink-2">
                {providerNames.get(id) ?? id}
              </span>
            ))
          )}
        </div>
      ),
    },
    {
      id: "strategy",
      header: "调度策略",
      cell: (route) => (
        <span className="rounded-[5px] border border-line bg-surface-2 px-1.5 py-0.5 text-[11px] text-ink-2">
          {STRATEGY_LABELS[route.strategy || "weight"] ?? route.strategy}
        </span>
      ),
    },
    {
      id: "sticky",
      header: "会话粘性",
      cell: (route) => <StatusBadge status={{ label: route.session_sticky ? "开启" : "关闭", tone: route.session_sticky ? "ok" : "neutral" }} />,
    },
    {
      id: "actions",
      header: <span className="sr-only">操作</span>,
      align: "right",
      cell: (route) => (
        <DropdownMenu
          items={[
            { id: "edit", label: "编辑规则", onSelect: () => navigate(`/routes/${route.id}`) },
            {
              id: "delete",
              label: "删除规则",
              tone: "danger",
              disabled: !permissions.canWrite,
              onSelect: () => setDeleteTarget(route),
            },
          ]}
        />
      ),
    },
  ];

  return (
    <div className="space-y-4">
      <PageHeader
        title="路由规则"
        description="规则按匹配顺序生效。编辑规则时可以先用草稿模拟，确认命中与候选渠道后再保存。"
        meta={
          <>
            <FreshnessLabel updatedAt={routesQuery.dataUpdatedAt} refreshing={routesQuery.isFetching} />
            <span>{routesQuery.data?.length ?? 0} 条规则</span>
          </>
        }
        actions={
          <>
            <Button
              size="sm"
              icon={<RefreshCw className={`h-3.5 w-3.5 ${routesQuery.isFetching ? "animate-spin" : ""}`} />}
              onClick={() => void routesQuery.refetch()}
            >
              刷新
            </Button>
            <Link
              to="/routes/new"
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
              新建规则
            </Link>
          </>
        }
      />

      <FilterBar>
        <div className="relative min-w-[240px] flex-1">
          <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-ink-3" />
          <Input
            value={search}
            onChange={(event) => setSearch(event.target.value)}
            placeholder="搜索规则名称、匹配表达式或目标模型"
            aria-label="搜索路由规则"
            data-search-input
            className="pl-8"
          />
        </div>
      </FilterBar>

      <section className="overflow-hidden rounded-[var(--radius-panel)] border border-line bg-surface">
        <DataTable
          columns={columns}
          rows={routes}
          rowKey={(route) => route.id}
          loading={routesQuery.isPending}
          error={routesQuery.error}
          onRetry={() => void routesQuery.refetch()}
          onRowClick={(route) => navigate(`/routes/${route.id}`)}
          empty={
            <EmptyState
              title="还没有路由规则"
              description="没有规则时，请求按渠道的优先级与权重要求选择目标。"
              action={
                <Link
                  to="/routes/new"
                  className="inline-flex h-8 items-center gap-1.5 rounded-[var(--radius-control)] border border-brand bg-brand px-3 text-[12px] text-on-brand"
                >
                  新建规则
                </Link>
              }
            />
          }
          renderMobileRow={(route) => (
            <div className="min-w-0">
              <p className="truncate text-[13px] font-medium text-ink">{route.name}</p>
              <p className="mono truncate text-[12px] text-ink-2">{route.pattern}</p>
              <p className="mt-0.5 text-[11px] text-ink-3">
                {route.target_provider_ids.length} 个目标 · {route.session_sticky ? "会话粘性开启" : "会话粘性关闭"} ·{" "}
                {formatDateTime(route.updated_at)}
              </p>
            </div>
          )}
        />
      </section>

      <ConfirmDialog
        open={Boolean(deleteTarget)}
        onOpenChange={(open) => !open && setDeleteTarget(null)}
        title="删除路由规则"
        message={`确定删除规则「${deleteTarget?.name ?? ""}」吗？`}
        impact={["删除后该表达式不再按此规则重写或限定目标", "其他规则与渠道配置不受影响"]}
        confirmLabel="确认删除"
        loading={deleteMutation.isPending}
        onConfirm={() => {
          if (deleteTarget) deleteMutation.mutate(deleteTarget.id);
        }}
      />
    </div>
  );
}
