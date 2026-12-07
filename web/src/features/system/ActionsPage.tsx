import { useMemo } from "react";
import { Link, useSearchParams } from "react-router-dom";
import { useQuery } from "@tanstack/react-query";
import { ShieldCheck } from "lucide-react";
import { api } from "../../lib/api";
import { queryKeys } from "../../lib/query";
import { formatDateTime } from "../../lib/format";
import { PageHeader } from "../../components/data/page";
import { DomainTabs, SYSTEM_TABS } from "../../components/data/section-tabs";
import { DataTable } from "../../components/data/table";
import type { Column } from "../../components/data/table";
import { StatusBadge } from "../../components/data/display";
import { Select } from "../../components/ui/field";
import { EmptyState } from "../../components/ui/feedback";
import type { ManagementAction, Provider } from "../../types";

export default function ActionsPage() {
  const [params, setParams] = useSearchParams();
  const providerId = params.get("provider_id") ?? "";

  const actionsQuery = useQuery({
    queryKey: ["management-actions", providerId],
    queryFn: () => api.getManagementActions(providerId || undefined),
  });
  const providersQuery = useQuery({ queryKey: queryKeys.providers, queryFn: () => api.getProviders() });
  const providers: Provider[] = useMemo(() => {
    const raw = providersQuery.data;
    return Array.isArray(raw) ? raw : (raw?.items ?? []);
  }, [providersQuery.data]);

  const names = useMemo(() => {
    const map = new Map<string, string>();
    for (const provider of providers) map.set(provider.id, provider.name);
    return map;
  }, [providers]);

  const columns: Column<ManagementAction>[] = [
    {
      id: "time",
      header: "时间",
      cell: (action) => <span className="mono text-[12px] text-ink-2">{formatDateTime(action.created_at)}</span>,
    },
    {
      id: "actor",
      header: "操作者",
      cell: (action) => <span className="text-[12px]">{action.actor || "unknown"}</span>,
    },
    {
      id: "provider",
      header: "渠道",
      cell: (action) =>
        action.provider_id ? (
          <Link to={`/channels/${action.provider_id}`} className="text-brand hover:underline">
            {names.get(action.provider_id) ?? action.provider_id}
          </Link>
        ) : (
          <span className="text-ink-3">—</span>
        ),
    },
    {
      id: "action",
      header: "动作",
      cell: (action) => <span className="mono text-[12px]">{action.action_id || "—"}</span>,
    },
    {
      id: "entity",
      header: "对象",
      cell: (action) => (
        <div className="min-w-0">
          <p className="truncate text-[12px] text-ink">{action.entity_name || action.entity_id || "—"}</p>
          {action.resource_id && <p className="mono text-[12px] text-ink-3">{action.resource_id}</p>}
        </div>
      ),
    },
    {
      id: "status",
      header: "结果",
      align: "right",
      cell: (action) => (
        <StatusBadge
          status={{
            label: action.status_code ? String(action.status_code) : "—",
            tone: action.status_code >= 400 ? "danger" : action.status_code ? "ok" : "neutral",
          }}
        />
      ),
    },
    {
      id: "error",
      header: "错误",
      cell: (action) => (
        <span className="block max-w-[280px] truncate text-[12px] text-danger" title={action.error}>
          {action.error || ""}
        </span>
      ),
    },
  ];

  return (
    <div className="space-y-4">
      <DomainTabs items={SYSTEM_TABS} ariaLabel="系统管理视图切换" />
      <PageHeader
        title="上游动作日志"
        description="仅记录控制台对上游渠道账号/资源执行的管理动作（如清除冷却、刷新资源）；控制台本地配置修改不在此列。"
        breadcrumbs={[{ label: "系统管理", to: "/cache" }, { label: "上游动作日志" }]}
        meta={<span>{actionsQuery.data?.total ?? 0} 条记录</span>}
        actions={
          <Select
            aria-label="按渠道筛选"
            value={providerId}
            onChange={(event) => {
              const next = new URLSearchParams(params);
              if (event.target.value) next.set("provider_id", event.target.value);
              else next.delete("provider_id");
              setParams(next, { replace: true });
            }}
            className="w-auto min-w-[180px]"
          >
            <option value="">全部渠道</option>
            {providers.map((provider) => (
              <option key={provider.id} value={provider.id}>
                {provider.name}
              </option>
            ))}
          </Select>
        }
      />

      <section className="overflow-hidden rounded-[var(--radius-panel)] border border-line bg-surface">
        <DataTable
          columns={columns}
          rows={actionsQuery.data?.items ?? []}
          rowKey={(action) => action.id}
          loading={actionsQuery.isPending}
          error={actionsQuery.error}
          onRetry={() => void actionsQuery.refetch()}
          empty={
            <EmptyState
              title="还没有管理动作"
              description="清除冷却、禁用账号、刷新资源等操作会记录在这里。"
            />
          }
        />
      </section>

      <p className="flex items-center gap-1.5 text-[12px] text-ink-3">
        <ShieldCheck className="h-3.5 w-3.5" />
        动作由控制面令牌发起，记录会保留在审计保留期内。
      </p>
    </div>
  );
}
