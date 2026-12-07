import { useMemo, useState } from "react";
import { Link, useNavigate, useSearchParams } from "react-router-dom";
import { useQuery } from "@tanstack/react-query";
import { FolderTree, Plus, Search } from "lucide-react";
import { api } from "../../lib/api";
import { queryKeys } from "../../lib/query";
import { formatMoney, formatTokens, formatDateTime } from "../../lib/format";
import { PageHeader, FilterBar } from "../../components/data/page";
import { COST_TABS, DomainTabs } from "../../components/data/section-tabs";
import { DataTable } from "../../components/data/table";
import type { Column } from "../../components/data/table";
import { Metric, ProgressMeter, StatusBadge } from "../../components/data/display";
import { Button } from "../../components/ui/button";
import { Input } from "../../components/ui/field";
import { EmptyState, InlineAlert } from "../../components/ui/feedback";
import { useDebouncedValue } from "../../hooks";
import { readonlyReason, usePermissions } from "../../hooks/permissions";
import type { ProjectUsage } from "../../types";

export default function ProjectsPage() {
  const [params, setParams] = useSearchParams();
  const [search, setSearch] = useState(params.get("q") ?? "");
  const debounced = useDebouncedValue(search, 300);
  const navigate = useNavigate();
  const permissions = usePermissions();
  const writeBlocked = readonlyReason(permissions);

  const projectsQuery = useQuery({ queryKey: queryKeys.projects, queryFn: () => api.getProjects() });

  const rows = useMemo(() => {
    const needle = debounced.trim().toLowerCase();
    return (projectsQuery.data ?? []).filter((project) => !needle || project.project_name.toLowerCase().includes(needle));
  }, [debounced, projectsQuery.data]);

  const totals = useMemo(
    () => ({
      count: rows.length,
      depleted: rows.filter((project) => project.is_depleted).length,
      keys: rows.reduce((sum, project) => sum + project.key_count, 0),
      tokens: rows.reduce((sum, project) => sum + project.tokens_used, 0),
    }),
    [rows],
  );

  const columns: Column<ProjectUsage>[] = [
    {
      id: "name",
      header: "项目",
      cell: (project) => (
        <div className="min-w-0">
          <Link to={`/quotas/projects/${project.project_id}`} className="font-medium text-ink hover:text-brand">
            {project.project_name}
          </Link>
          <p className="mono text-[11px] text-ink-3">{project.project_id}</p>
        </div>
      ),
    },
    {
      id: "keys",
      header: "密钥",
      align: "right",
      cell: (project) => <span className="mono">{project.key_count}</span>,
    },
    {
      id: "tokens",
      header: "Token 用量",
      align: "right",
      cell: (project) => (
        <div className="min-w-[140px]">
          <p className="mono text-[12px] text-ink">
            {formatTokens(project.tokens_used)} / {project.token_quota ? formatTokens(project.token_quota) : "不限"}
          </p>
          <ProgressMeter
            value={project.token_quota > 0 ? (project.tokens_used / project.token_quota) * 100 : 0}
            tone={project.is_depleted ? "danger" : project.usage_percent > 80 ? "warn" : "ok"}
            showValue={false}
          />
        </div>
      ),
    },
    {
      id: "cost",
      header: "金额",
      align: "right",
      cell: (project) => (
        <span className="mono">
          {formatMoney(project.cost_used_usd)} / {project.cost_quota_usd ? formatMoney(project.cost_quota_usd) : "不限"}
        </span>
      ),
    },
    {
      id: "remaining",
      header: "剩余额度",
      align: "right",
      cell: (project) => (
        <span className="mono text-[12px]">
          {project.token_quota ? `${formatTokens(project.token_remaining ?? 0)} tokens` : "Token 不限"}
          <br />
          {project.cost_quota_usd ? `${formatMoney(project.cost_remaining ?? 0)}` : "金额不限"}
        </span>
      ),
    },
    {
      id: "limits",
      header: "速率 / 并发",
      align: "right",
      cell: (project) => (
        <span className="mono text-[12px]">
          {project.rate_limit_rpm ? `${project.rate_limit_rpm} RPM` : "不限速"}
          {" / "}
          {project.concurrency_limit ? `${project.concurrency_limit} 并发` : "不限并发"}
        </span>
      ),
    },
    {
      id: "expiry",
      header: "到期 / 状态",
      cell: (project) => (
        <span className={project.expires_at && new Date(project.expires_at).getTime() < Date.now() ? "text-danger" : "text-ink-2"}>
          {project.expires_at ? formatDateTime(project.expires_at) : project.status === "disabled" ? "已停用" : "长期"}
        </span>
      ),
    },
    {
      id: "state",
      header: "状态",
      cell: (project) => (
        <StatusBadge
          status={
            project.is_depleted
              ? { label: "额度耗尽", tone: "danger" }
              : { label: "额度充足", tone: "ok" }
          }
        />
      ),
    },
  ];

  return (
    <div className="space-y-4">
      <DomainTabs items={COST_TABS} ariaLabel="成本与配额视图切换" />
      <PageHeader
        title="项目与团队配额"
        description="项目为多个密钥设定共享的 Token、金额与速率上限。删除项目只解绑密钥，不删除密钥本身。"
        actions={
          <Button
            size="sm"
            variant="primary"
            icon={<Plus className="h-3.5 w-3.5" />}
            disabled={!permissions.canWrite}
            title={writeBlocked}
            onClick={() => navigate("/quotas/projects/new")}
          >
            新建项目
          </Button>
        }
      />

      {!permissions.canWrite && (
        <InlineAlert tone="warn" title="只读令牌">
          {writeBlocked}。可以查看项目与用量，但不能修改配额。
        </InlineAlert>
      )}

      <div className="grid gap-4 sm:grid-cols-2 xl:grid-cols-4">
        <Metric label="项目总数" value={totals.count} hint={<span>关联密钥 {totals.keys} 把</span>} />
        <Metric label="额度耗尽" value={totals.depleted} tone={totals.depleted > 0 ? "danger" : "ok"} hint={<span>耗尽后请求被拒</span>} />
        <Metric label="累计 Token" value={formatTokens(totals.tokens)} hint={<span>全部项目合计</span>} />
        <Metric label="项目平均密钥" value={totals.count > 0 ? (totals.keys / totals.count).toFixed(1) : "—"} />
      </div>

      <FilterBar>
        <div className="relative min-w-[240px] flex-1">
          <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-ink-3" />
          <Input
            value={search}
            onChange={(event) => {
              setSearch(event.target.value);
              const next = new URLSearchParams(params);
              if (event.target.value) next.set("q", event.target.value);
              else next.delete("q");
              setParams(next, { replace: true });
            }}
            placeholder="搜索项目名称"
            aria-label="搜索项目"
            data-search-input
            className="pl-8"
          />
        </div>
      </FilterBar>

      <section className="overflow-hidden rounded-[var(--radius-panel)] border border-line bg-surface">
        <DataTable
          columns={columns}
          rows={rows}
          rowKey={(project) => project.project_id}
          loading={projectsQuery.isPending}
          error={projectsQuery.error}
          onRetry={() => void projectsQuery.refetch()}
          onRowClick={(project) => navigate(`/quotas/projects/${project.project_id}`)}
          empty={
            <EmptyState
              title="还没有项目"
              description="项目把多个 API 密钥放进同一份预算，适合团队或客户分摊。"
              action={
                <Link to="/quotas/projects/new" className="inline-flex h-8 items-center gap-1.5 rounded-[var(--radius-control)] border border-brand bg-brand px-3 text-[12px] text-on-brand">
                  <FolderTree className="h-3.5 w-3.5" />
                  新建项目
                </Link>
              }
            />
          }
          renderMobileRow={(project) => (
            <div className="flex items-start justify-between gap-3">
              <div className="min-w-0">
                <p className="truncate text-[13px] font-medium text-ink">{project.project_name}</p>
                <p className="mono text-[12px] text-ink-3">{project.key_count} 把密钥</p>
                <p className="mono mt-0.5 text-[12px] text-ink-3">
                  {project.expires_at ? `到期 ${formatDateTime(project.expires_at)}` : "长期有效"}
                </p>
              </div>
              <StatusBadge status={{ label: project.is_depleted ? "额度耗尽" : "额度充足", tone: project.is_depleted ? "danger" : "ok" }} />
            </div>
          )}
        />
      </section>
    </div>
  );
}
