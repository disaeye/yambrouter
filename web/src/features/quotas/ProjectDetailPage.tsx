import { useEffect, useMemo, useState } from "react";
import { Link, useNavigate, useParams } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ArrowLeft, Key, RotateCcw, Trash2 } from "lucide-react";
import { api } from "../../lib/api";
import { queryKeys } from "../../lib/query";
import { formatAgo, formatMoney, formatTokens } from "../../lib/format";
import { PageHeader } from "../../components/data/page";
import { TrendChart } from "../../components/data/charts";
import { DescriptionList, ProgressMeter, StatusBadge } from "../../components/data/display";
import { FormSection, Input, Textarea, FormField, Select, Checkbox } from "../../components/ui/field";
import { Button } from "../../components/ui/button";
import { ConfirmDialog, Dialog } from "../../components/ui/dialog";
import { InlineAlert, PageError, Skeleton } from "../../components/ui/feedback";
import { useToast } from "../../components/ui/toast";
import { DirtyFormGuard } from "../../components/forms/dirty-form-guard";
import { readonlyReason, usePermissions } from "../../hooks/permissions";
import type { ApiKey, Project } from "../../types";

const EMPTY: Project = {
  id: "",
  name: "",
  description: "",
  token_quota: 0,
  cost_quota_usd: 0,
  rate_limit_rpm: 0,
  concurrency_limit: 0,
  status: "active",
  expires_at: "",
};

export default function ProjectDetailPage() {
  const { projectId = "new" } = useParams();
  const creating = projectId === "new";
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const { toast } = useToast();
  const permissions = usePermissions();
  const writeBlocked = readonlyReason(permissions);
  const [form, setForm] = useState<Project>(EMPTY);
  const [baseline, setBaseline] = useState<Project>(EMPTY);
  const [assignOpen, setAssignOpen] = useState(false);
  const [confirm, setConfirm] = useState<"delete" | "reset" | null>(null);
  const [selectedKeys, setSelectedKeys] = useState<Set<string>>(new Set());

  const projectQuery = useQuery({
    queryKey: queryKeys.project(projectId),
    queryFn: () => api.getProject(projectId),
    enabled: !creating,
  });
  const projectsQuery = useQuery({ queryKey: queryKeys.projects, queryFn: () => api.getProjects() });
  const keysQuery = useQuery({ queryKey: queryKeys.keys, queryFn: () => api.getKeys() });
  const seriesQuery = useQuery({
    queryKey: ["project-series", projectId],
    queryFn: () => api.getProjectSeries(projectId, 24),
    enabled: !creating,
  });
  const recentLogsQuery = useQuery({
    queryKey: queryKeys.logs({ project_id: projectId, limit: 8 }),
    queryFn: () => api.getLogs({ project_id: projectId, limit: 8 }),
    enabled: !creating,
  });

  const usage = useMemo(
    () => (projectsQuery.data ?? []).find((item) => item.project_id === projectId),
    [projectId, projectsQuery.data],
  );
  const keys = keysQuery.data?.items ?? [];
  const projectKeys = keys.filter((key) => key.project_id === projectId);

  useEffect(() => {
    if (projectQuery.data) {
      setForm(projectQuery.data);
      setBaseline(projectQuery.data);
    }
  }, [projectQuery.data]);

  const dirty =
    JSON.stringify(form) !== JSON.stringify(baseline);

  const save = useMutation({
    mutationFn: () =>
      api.saveProject({
        ...form,
        token_quota: Number(form.token_quota) || 0,
        cost_quota_usd: Number(form.cost_quota_usd) || 0,
        rate_limit_rpm: Number(form.rate_limit_rpm) || 0,
        concurrency_limit: Number(form.concurrency_limit) || 0,
        expires_at: form.expires_at || undefined,
      }),
    onSuccess: async (saved) => {
      toast({ tone: "success", title: creating ? "项目已创建" : "项目已保存" });
      setBaseline(form);
      await queryClient.invalidateQueries({ queryKey: queryKeys.projects });
      await queryClient.invalidateQueries({ queryKey: queryKeys.project(saved.id) });
      if (creating) navigate(`/quotas/projects/${saved.id}`, { replace: true });
    },
    onError: (error) =>
      toast({ tone: "error", title: "保存失败", description: error instanceof Error ? error.message : "未知错误" }),
  });

  const remove = useMutation({
    mutationFn: () => api.deleteProject(projectId),
    onSuccess: async () => {
      toast({ tone: "success", title: "项目已删除", description: "关联密钥已解绑，密钥本身保留。" });
      await queryClient.invalidateQueries({ queryKey: queryKeys.projects });
      navigate("/quotas/projects");
    },
    onError: (error) =>
      toast({ tone: "error", title: "删除失败", description: error instanceof Error ? error.message : "未知错误" }),
  });

  const reset = useMutation({
    mutationFn: () => api.resetProjectUsage(projectId),
    onSuccess: async () => {
      toast({ tone: "success", title: "已用量已清零", description: "新的计费周期从现在开始。" });
      await queryClient.invalidateQueries({ queryKey: queryKeys.projects });
      setConfirm(null);
    },
    onError: (error) =>
      toast({ tone: "error", title: "重置失败", description: error instanceof Error ? error.message : "未知错误" }),
  });

  const assign = useMutation({
    mutationFn: () => api.assignProjectKeys(projectId, [...selectedKeys]),
    onSuccess: async () => {
      toast({ tone: "success", title: "密钥归属已更新" });
      await queryClient.invalidateQueries({ queryKey: queryKeys.keys });
      await queryClient.invalidateQueries({ queryKey: queryKeys.projects });
      setAssignOpen(false);
      setSelectedKeys(new Set());
    },
    onError: (error) =>
      toast({ tone: "error", title: "分配失败", description: error instanceof Error ? error.message : "未知错误" }),
  });

  if (!creating && projectQuery.isPending) return <Skeleton className="h-96" />;
  if (!creating && projectQuery.isError) {
    return <PageError message={projectQuery.error.message} onRetry={() => void projectQuery.refetch()} />;
  }

  return (
    <div className="space-y-4">
      <DirtyFormGuard dirty={dirty && !save.isPending} />
      <PageHeader
        title={creating ? "新建项目" : form.name || projectId}
        breadcrumbs={[{ label: "项目配额", to: "/quotas/projects" }, { label: creating ? "新建" : form.name || projectId }]}
        description="项目预算在请求发出前预扣、响应后结算；成员密钥无法绕过项目上限。"
        actions={
          <>
            <Link
              to="/quotas/projects"
              className="inline-flex h-8 items-center gap-1.5 rounded-[var(--radius-control)] border border-line bg-surface px-3 text-[12px] text-ink-2 hover:text-ink"
            >
              <ArrowLeft className="h-3.5 w-3.5" />
              返回项目列表
            </Link>
            <Button
              variant="primary"
              size="sm"
              loading={save.isPending}
              disabled={!permissions.canWrite}
              title={writeBlocked}
              onClick={() => save.mutate()}
            >
              {creating ? "创建项目" : "保存项目"}
            </Button>
          </>
        }
      />

      {!permissions.canWrite && (
        <InlineAlert tone="warn" title="只读令牌">
          {writeBlocked}。可以查看项目与用量，但不能修改配额或分配密钥。
        </InlineAlert>
      )}

      {!creating && usage?.is_depleted && (
        <InlineAlert tone="danger" title="项目额度已耗尽">
          成员密钥的请求会返回 project_quota_exceeded。可以提高预算、重置已用量或调整有效期。
        </InlineAlert>
      )}

      <div className="grid gap-4 xl:grid-cols-[minmax(0,1fr)_360px]">
        <form
          className="space-y-4"
          onSubmit={(event) => {
            event.preventDefault();
            save.mutate();
          }}
        >
          <FormSection title="基本信息">
            <div className="grid gap-4 sm:grid-cols-2">
              <FormField label="项目名称" required>
                <Input value={form.name} onChange={(event) => setForm({ ...form, name: event.target.value })} />
              </FormField>
              <FormField label="状态">
                <Select value={form.status ?? "active"} onChange={(event) => setForm({ ...form, status: event.target.value })}>
                  <option value="active">启用</option>
                  <option value="disabled">停用</option>
                </Select>
              </FormField>
              <FormField label="说明" className="sm:col-span-2">
                <Textarea rows={2} value={form.description ?? ""} onChange={(event) => setForm({ ...form, description: event.target.value })} />
              </FormField>
            </div>
          </FormSection>

          <FormSection title="用量上限" description="0 表示不限制；勾选不限量后会显式关闭预算判断。">
            <div className="grid gap-4 sm:grid-cols-2">
              <FormField label="Token 预算">
                <div className="space-y-1.5">
                  <Input
                    aria-label="Token 预算数值"
                    type="number"
                    min={0}
                    disabled={!form.token_quota}
                    value={form.token_quota}
                    onChange={(event) => setForm({ ...form, token_quota: Number(event.target.value) })}
                  />
                  <Checkbox
                    checked={!form.token_quota}
                    onCheckedChange={(checked) => setForm({ ...form, token_quota: checked ? 0 : 1_000_000 })}
                    label="不限量"
                  />
                </div>
              </FormField>
              <FormField label="金额预算（USD）">
                <div className="space-y-1.5">
                  <Input
                    aria-label="金额预算数值"
                    type="number"
                    min={0}
                    step="0.01"
                    disabled={!form.cost_quota_usd}
                    value={form.cost_quota_usd ?? 0}
                    onChange={(event) => setForm({ ...form, cost_quota_usd: Number(event.target.value) })}
                  />
                  <Checkbox
                    checked={!form.cost_quota_usd}
                    onCheckedChange={(checked) => setForm({ ...form, cost_quota_usd: checked ? 0 : 100 })}
                    label="不限量"
                  />
                </div>
              </FormField>
              <FormField label="速率上限 RPM">
                <Input
                  type="number"
                  min={0}
                  value={form.rate_limit_rpm ?? 0}
                  onChange={(event) => setForm({ ...form, rate_limit_rpm: Number(event.target.value) })}
                />
              </FormField>
              <FormField label="并发上限">
                <Input
                  type="number"
                  min={0}
                  value={form.concurrency_limit ?? 0}
                  onChange={(event) => setForm({ ...form, concurrency_limit: Number(event.target.value) })}
                />
              </FormField>
              <FormField label="有效期" hint="留空表示长期有效">
                <Input
                  type="datetime-local"
                  value={form.expires_at ? form.expires_at.slice(0, 16) : ""}
                  onChange={(event) => setForm({ ...form, expires_at: event.target.value })}
                />
              </FormField>
            </div>
          </FormSection>

          <div className="flex justify-end gap-2">
            <Button onClick={() => navigate("/quotas/projects")}>取消</Button>
            <Button type="submit" variant="primary" loading={save.isPending} disabled={!permissions.canWrite} title={writeBlocked}>
              保存项目
            </Button>
          </div>
        </form>

        <aside className="space-y-4">
          {!creating && usage && (
            <section className="rounded-[var(--radius-panel)] border border-line bg-surface p-4">
              <h2 className="mb-3 text-[13px] font-medium text-ink">当前用量</h2>
              <DescriptionList
                columns={1}
                items={[
                  { label: "Token", value: `${formatTokens(usage.tokens_used)} / ${usage.token_quota ? formatTokens(usage.token_quota) : "不限"}`, mono: true },
                  { label: "金额", value: `${formatMoney(usage.cost_used_usd)} / ${usage.cost_quota_usd ? formatMoney(usage.cost_quota_usd) : "不限"}`, mono: true },
                  { label: "关联密钥", value: usage.key_count, mono: true },
                  { label: "状态", value: <StatusBadge status={{ label: usage.is_depleted ? "额度耗尽" : "额度充足", tone: usage.is_depleted ? "danger" : "ok" }} /> },
                ]}
              />
              <ProgressMeter className="mt-3" value={usage.usage_percent} label="预算使用" tone={usage.is_depleted ? "danger" : usage.usage_percent > 80 ? "warn" : "ok"} />
              <div className="mt-3 flex flex-wrap gap-2">
                <Button size="sm" variant="warn" disabled={!permissions.canWrite} title={writeBlocked} icon={<RotateCcw className="h-3.5 w-3.5" />} onClick={() => setConfirm("reset")}>
                  重置已用量
                </Button>
                <Button size="sm" variant="danger" disabled={!permissions.canWrite} title={writeBlocked} icon={<Trash2 className="h-3.5 w-3.5" />} onClick={() => setConfirm("delete")}>
                  删除项目
                </Button>
              </div>
            </section>
          )}

          {!creating && (
            <section className="rounded-[var(--radius-panel)] border border-line bg-surface p-4">
              <h2 className="mb-2 text-[13px] font-medium text-ink">24 小时请求趋势</h2>
              <TrendChart
                title="项目请求量"
                points={(seriesQuery.data?.points ?? []).map((point) => ({
                  label: new Date(point.bucket).toLocaleTimeString("zh-CN", { hour: "2-digit", minute: "2-digit" }),
                  value: point.requests,
                  secondary: point.errors,
                }))}
                valueLabel="请求"
                secondaryLabel="错误"
                formatValue={(value) => formatTokens(value)}
                tone="brand"
              />
              <p className="mt-1 text-[11px] text-ink-3">按成员密钥关联的请求统计；样本来自审计日志。</p>
            </section>
          )}

          {!creating && (
            <section className="rounded-[var(--radius-panel)] border border-line bg-surface p-4">
              <div className="mb-2 flex items-center justify-between">
                <h2 className="text-[13px] font-medium text-ink">最近请求</h2>
                <Link to={`/requests?project_id=${encodeURIComponent(projectId)}`} className="text-[12px] text-brand hover:underline">
                  全部
                </Link>
              </div>
              {(recentLogsQuery.data?.items ?? []).length === 0 ? (
                <p className="text-[12px] text-ink-3">这个项目还没有请求。</p>
              ) : (
                <ul className="divide-y divide-line">
                  {(recentLogsQuery.data?.items ?? []).map((log) => (
                    <li key={log.id}>
                      <Link
                        to={`/requests/${log.request_id || log.id}`}
                        className="flex items-center justify-between gap-2 py-1.5 text-[12px] hover:text-brand"
                      >
                        <span className="min-w-0 truncate">{log.model_requested}</span>
                        <span className="mono shrink-0 text-ink-3">
                          {log.status_code} · {formatAgo(log.created_at)}
                        </span>
                      </Link>
                    </li>
                  ))}
                </ul>
              )}
            </section>
          )}

          {!creating && (
            <section className="rounded-[var(--radius-panel)] border border-line bg-surface p-4">
              <div className="flex items-center justify-between">
                <h2 className="text-[13px] font-medium text-ink">成员密钥</h2>
                <Button size="sm" icon={<Key className="h-3.5 w-3.5" />} disabled={!permissions.canWrite} title={writeBlocked} onClick={() => setAssignOpen(true)}>
                  分配密钥
                </Button>
              </div>
              {projectKeys.length === 0 ? (
                <p className="mt-2 text-[12px] text-ink-3">还没有密钥加入这个项目。</p>
              ) : (
                <ul className="mt-2 divide-y divide-line">
                  {projectKeys.map((key) => (
                    <li key={key.id} className="flex items-center justify-between gap-2 py-1.5">
                      <span className="truncate text-[13px] text-ink">{key.name}</span>
                      <span className="mono text-[11px] text-ink-3">{formatTokens(key.tokens_used)}</span>
                    </li>
                  ))}
                </ul>
              )}
            </section>
          )}
        </aside>
      </div>

      <Dialog
        open={assignOpen}
        onOpenChange={setAssignOpen}
        title="分配密钥到项目"
        description="勾选后会把这些密钥移入当前项目，原有项目归属会被替换。"
        size="md"
        footer={
          <>
            <Button onClick={() => setAssignOpen(false)}>取消</Button>
            <Button variant="primary" loading={assign.isPending} disabled={selectedKeys.size === 0} onClick={() => assign.mutate()}>
              分配 {selectedKeys.size} 把密钥
            </Button>
          </>
        }
      >
        <ul className="divide-y divide-line">
          {keys.map((key: ApiKey) => {
            const inProject = key.project_id === projectId;
            return (
              <li key={key.id} className="flex items-center gap-2 py-2">
                <input
                  type="checkbox"
                  checked={selectedKeys.has(key.id) || inProject}
                  disabled={inProject}
                  onChange={(event) =>
                    setSelectedKeys((current) => {
                      const next = new Set(current);
                      if (event.target.checked) next.add(key.id);
                      else next.delete(key.id);
                      return next;
                    })
                  }
                  aria-label={`选择密钥 ${key.name}`}
                  className="h-3.5 w-3.5 accent-[var(--brand)]"
                />
                <div className="min-w-0 flex-1">
                  <p className="truncate text-[13px] text-ink">{key.name}</p>
                  <p className="mono text-[11px] text-ink-3">{key.id}</p>
                </div>
                {inProject ? (
                  <span className="text-[11px] text-ok">已在本项目</span>
                ) : key.project_id ? (
                  <span className="text-[11px] text-warn">属于其他项目</span>
                ) : (
                  <span className="text-[11px] text-ink-3">未归属</span>
                )}
              </li>
            );
          })}
        </ul>
      </Dialog>

      <ConfirmDialog
        open={Boolean(confirm)}
        onOpenChange={(open) => !open && setConfirm(null)}
        title={confirm === "delete" ? "删除项目" : "重置项目已用量"}
        message={
          confirm === "delete"
            ? `确定删除项目「${form.name}」吗？`
            : `确定将「${form.name}」的已用量清零吗？`
        }
        impact={
          confirm === "delete"
            ? ["关联密钥不会被删除，但会脱离团队预算限制", "项目配置与用量记录会删除"]
            : ["用于开始新的计费周期", "密钥与项目配置不受影响"]
        }
        tone={confirm === "reset" ? "warn" : "danger"}
        confirmLabel={confirm === "delete" ? "确认删除" : "确认重置"}
        loading={remove.isPending || reset.isPending}
        onConfirm={() => (confirm === "delete" ? remove.mutate() : reset.mutate())}
      />
    </div>
  );
}
