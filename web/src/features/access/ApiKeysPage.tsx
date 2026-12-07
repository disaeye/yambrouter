import { useEffect, useMemo, useState } from "react";
import { useSearchParams } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Copy, Plus } from "lucide-react";
import { api } from "../../lib/api";
import { queryKeys, useLiveQuery } from "../../lib/query";
import { formatAgo, formatDateTime, formatTokens, toLocalInputValue } from "../../lib/format";
import { PageHeader } from "../../components/data/page";
import { ACCESS_TABS, DomainTabs } from "../../components/data/section-tabs";
import { DataTable } from "../../components/data/table";
import type { Column } from "../../components/data/table";
import { Metric, ProgressMeter, StatusBadge } from "../../components/data/display";
import { Button } from "../../components/ui/button";
import { FormField, Input, Select } from "../../components/ui/field";
import { Dialog, ConfirmDialog } from "../../components/ui/dialog";
import { EmptyState, InlineAlert } from "../../components/ui/feedback";
import { useToast } from "../../components/ui/toast";
import { readonlyReason, usePermissions } from "../../hooks/permissions";
import type { ApiKey, ProjectUsage } from "../../types";

interface KeyForm {
  name: string;
  role: "admin" | "standard" | "readonly";
  models: string;
  token_quota: number;
  rate_limit_rpm: number;
  rate_limit_tpm: number;
  concurrency_limit: number;
  budget_tokens: number;
  expires_at: string;
  project_id: string;
}

const EMPTY: KeyForm = {
  name: "",
  role: "standard",
  models: "",
  token_quota: 0,
  rate_limit_rpm: 0,
  rate_limit_tpm: 0,
  concurrency_limit: 0,
  budget_tokens: 0,
  expires_at: "",
  project_id: "",
};

function formatExpiry(value?: string): string {
  if (!value) return "长期";
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return "长期";
  return formatDateTime(value);
}

export default function ApiKeysPage() {
  const [params, setParams] = useSearchParams();
  const queryClient = useQueryClient();
  const { toast } = useToast();
  const permissions = usePermissions();
  const writeBlocked = readonlyReason(permissions);
  const [form, setForm] = useState<KeyForm>(EMPTY);
  const [createOpen, setCreateOpen] = useState(false);
  const [editTarget, setEditTarget] = useState<ApiKey | null>(null);
  const [deleteTarget, setDeleteTarget] = useState<ApiKey | null>(null);
  const [createdKey, setCreatedKey] = useState<{ name: string; key: string } | null>(null);

  useEffect(() => {
    if (params.get("create") === "1") {
      if (permissions.canWrite) {
        setForm(EMPTY);
        setCreateOpen(true);
      }
      const next = new URLSearchParams(params);
      next.delete("create");
      setParams(next, { replace: true });
    }
  }, [params, permissions.canWrite, setParams]);

  const keysQuery = useQuery({ queryKey: queryKeys.keys, queryFn: () => api.getKeys() });
  const projectsQuery = useQuery({ queryKey: queryKeys.projects, queryFn: () => api.getProjects() });
  const limitsQuery = useLiveQuery(
    { queryKey: queryKeys.keyLimits, queryFn: () => api.getKeyLimits() },
    10_000,
  );

  const keys = keysQuery.data?.items ?? [];
  const projects: ProjectUsage[] = projectsQuery.data ?? [];
  const limits = useMemo(() => {
    const map = new Map<string, { inflight: number; requests_used: number; window_tokens: number }>();
    for (const item of limitsQuery.data?.items ?? []) map.set(item.api_key_id, item);
    return map;
  }, [limitsQuery.data?.items]);

  const metrics = useMemo(
    () => ({
      active: keys.filter((key) => key.status === "active").length,
      total: keys.length,
      quota: keys.reduce((sum, key) => sum + (key.token_quota ?? 0), 0),
      used: keys.reduce((sum, key) => sum + (key.tokens_used ?? 0), 0),
    }),
    [keys],
  );

  const create = useMutation({
    mutationFn: () =>
      api.createKey({
        name: form.name,
        role: form.role,
        models: form.models || undefined,
        project_id: form.project_id || undefined,
        token_quota: Number(form.token_quota) || 0,
        rate_limit_rpm: Number(form.rate_limit_rpm) || 0,
        rate_limit_tpm: Number(form.rate_limit_tpm) || 0,
        concurrency_limit: Number(form.concurrency_limit) || 0,
        budget_tokens: Number(form.budget_tokens) || 0,
        expires_at: form.expires_at ? new Date(form.expires_at).toISOString() : null,
      }),
    onSuccess: async (key) => {
      setCreatedKey({ name: key.name, key: key.key });
      setCreateOpen(false);
      setForm(EMPTY);
      await queryClient.invalidateQueries({ queryKey: queryKeys.keys });
      toast({ tone: "success", title: "客户端密钥已创建", description: "完整密钥只显示这一次，请立即复制。" });
    },
    onError: (error) =>
      toast({ tone: "error", title: "创建失败", description: error instanceof Error ? error.message : "未知错误" }),
  });

  const updateLimits = useMutation({
    mutationFn: async () => {
      if (!editTarget) throw new Error("没有选中密钥");
      const updated = await api.updateKey(editTarget.id, {
        name: form.name,
        models: form.models,
        token_quota: Number(form.token_quota) || 0,
        rate_limit_rpm: Number(form.rate_limit_rpm) || 0,
        rate_limit_tpm: Number(form.rate_limit_tpm) || 0,
        concurrency_limit: Number(form.concurrency_limit) || 0,
        budget_tokens: Number(form.budget_tokens) || 0,
        expires_at: form.expires_at ? new Date(form.expires_at).toISOString() : null,
      });
      if ((editTarget.project_id ?? "") !== form.project_id) {
        await api.assignProjectKeys(form.project_id, [editTarget.id]);
        await queryClient.invalidateQueries({ queryKey: queryKeys.projects });
      }
      return updated;
    },
    onSuccess: async () => {
      toast({ tone: "success", title: "密钥限制已保存" });
      setEditTarget(null);
      await queryClient.invalidateQueries({ queryKey: queryKeys.keys });
    },
    onError: (error) =>
      toast({ tone: "error", title: "保存失败", description: error instanceof Error ? error.message : "未知错误" }),
  });

  const toggle = useMutation({
    mutationFn: (key: ApiKey) => api.updateKeyStatus(key.id, key.status === "active" ? "disabled" : "active"),
    onSuccess: async () => {
      toast({ tone: "success", title: "密钥状态已更新" });
      await queryClient.invalidateQueries({ queryKey: queryKeys.keys });
    },
    onError: (error) =>
      toast({ tone: "error", title: "操作失败", description: error instanceof Error ? error.message : "未知错误" }),
  });

  const remove = useMutation({
    mutationFn: (key: ApiKey) => api.deleteKey(key.id),
    onSuccess: async () => {
      toast({ tone: "success", title: "密钥已撤销" });
      setDeleteTarget(null);
      await queryClient.invalidateQueries({ queryKey: queryKeys.keys });
    },
    onError: (error) =>
      toast({ tone: "error", title: "撤销失败", description: error instanceof Error ? error.message : "未知错误" }),
  });

  const projectName = (id?: string) => projects.find((project) => project.project_id === id)?.project_name ?? "未归属";

  const columns: Column<ApiKey>[] = [
    {
      id: "name",
      header: "密钥名称",
      cell: (key) => (
        <div className="min-w-0">
          <p className="truncate font-medium text-ink">{key.name}</p>
          <p className="mono truncate text-[12px] text-ink-3">{key.id}</p>
        </div>
      ),
    },
    {
      id: "key",
      header: "脱敏标识",
      cell: (key) => (
        <span className="mono block max-w-[160px] truncate text-[12px] text-ink-3" title="完整密钥只在创建时显示">
          {key.key || "—"}
        </span>
      ),
    },
    { id: "project", header: "项目", cell: (key) => (key.project_id ? projectName(key.project_id) : <span className="text-ink-3">未归属</span>) },
    {
      id: "last_used",
      header: "最后使用",
      cell: (key) => (
        <span className="text-[12px] text-ink-3">{key.last_used_at ? formatAgo(key.last_used_at) : "从未"}</span>
      ),
    },
    { id: "status", header: "状态", cell: (key) => <StatusBadge status={key.status === "active" ? { label: "启用", tone: "ok" } : { label: "停用", tone: "neutral" }} /> },
    {
      id: "usage",
      header: "Token 用量",
      align: "right",
      cell: (key) => (
        <div className="min-w-[130px]">
          <p className="mono text-[12px] text-ink">
            {formatTokens(key.tokens_used)} / {key.token_quota ? formatTokens(key.token_quota) : "不限"}
          </p>
          <ProgressMeter
            value={key.token_quota > 0 ? (key.tokens_used / key.token_quota) * 100 : 0}
            tone={key.token_quota > 0 && key.tokens_used / key.token_quota > 0.8 ? "warn" : "ok"}
            showValue={false}
          />
        </div>
      ),
    },
    {
      id: "rate",
      header: "实时",
      align: "right",
      cell: (key) => {
        const live = limits.get(key.id);
        if (!live) return <span className="text-ink-3">—</span>;
        return (
          <span className="mono text-[12px]">
            在途 {live.inflight}
            {key.rate_limit_rpm ? ` · RPM ${live.requests_used}/${key.rate_limit_rpm}` : ""}
          </span>
        );
      },
    },
    {
      id: "expiry",
      header: "有效期",
      cell: (key) => (
        <span className={key.expires_at && new Date(key.expires_at).getTime() < Date.now() ? "text-danger" : "text-ink-2"}>
          {formatExpiry(key.expires_at)}
        </span>
      ),
    },
    {
      id: "actions",
      header: <span className="sr-only">操作</span>,
      align: "right",
      cell: (key) => (
        <div className="flex justify-end gap-2">
          <button
            type="button"
            className="text-[12px] text-brand hover:underline disabled:cursor-not-allowed disabled:opacity-40"
            disabled={!permissions.canWrite}
            title={writeBlocked}
            onClick={() => {
              setEditTarget(key);
              setForm({
                name: key.name,
                role: key.role,
                models: key.models ?? "",
                token_quota: key.token_quota ?? 0,
                rate_limit_rpm: key.rate_limit_rpm ?? 0,
                rate_limit_tpm: key.rate_limit_tpm ?? 0,
                concurrency_limit: key.concurrency_limit ?? 0,
                budget_tokens: key.budget_tokens ?? 0,
                expires_at: key.expires_at ? toLocalInputValue(key.expires_at) : "",
                project_id: key.project_id ?? "",
              });
            }}
          >
            限制
          </button>
          <button type="button" className="text-[12px] text-ink-2 hover:text-warn disabled:cursor-not-allowed disabled:opacity-40" disabled={!permissions.canWrite} title={writeBlocked} onClick={() => toggle.mutate(key)}>
            {key.status === "active" ? "停用" : "启用"}
          </button>
          <button type="button" className="text-[12px] text-danger hover:underline disabled:cursor-not-allowed disabled:opacity-40" disabled={!permissions.canWrite} title={writeBlocked} onClick={() => setDeleteTarget(key)}>
            撤销
          </button>
        </div>
      ),
    },
  ];

  return (
    <div className="space-y-4">
      <DomainTabs items={ACCESS_TABS} ariaLabel="访问控制视图切换" />
      <PageHeader
        title="客户端 API 密钥"
        description="供下游应用与 SDK 调用网关数据面使用，与控制台管理令牌相互独立。停用可恢复，撤销不可恢复。"
        meta={<span>{keys.length} 把密钥</span>}
        actions={
          <Button
            size="sm"
            variant="primary"
            icon={<Plus className="h-3.5 w-3.5" />}
            disabled={!permissions.canWrite}
            title={writeBlocked}
            onClick={() => {
              setForm(EMPTY);
              setCreateOpen(true);
            }}
          >
            新建令牌
          </Button>
        }
      />

      {!permissions.canWrite && (
        <InlineAlert tone="warn" title="只读令牌">
          {writeBlocked}。仍然可以查看、导出与复制已有信息。
        </InlineAlert>
      )}

      <div className="grid gap-4 sm:grid-cols-2 xl:grid-cols-4">
        <Metric label="活跃密钥" value={`${metrics.active}`} unit={`/ ${metrics.total}`} hint={<span>停用的密钥不计数</span>} />
        <Metric label="额度上限合计" value={metrics.quota > 0 ? formatTokens(metrics.quota) : "不限"} hint={<span>所有密钥配额之和</span>} />
        <Metric label="已用 Token" value={formatTokens(metrics.used)} hint={<span>占比 {metrics.quota > 0 ? `${((metrics.used / metrics.quota) * 100).toFixed(1)}%` : "—"}</span>} />
        <Metric
          label="接近上限"
          value={keys.filter((key) => key.token_quota > 0 && key.tokens_used / key.token_quota >= 0.8).length}
          tone="warn"
          hint={<span>已用超过 80%</span>}
        />
      </div>

      {createdKey && (
        <InlineAlert
          tone="success"
          title="完整密钥只显示这一次"
          action={
            <button
              type="button"
              className="inline-flex h-8 items-center gap-1 rounded-[var(--radius-control)] border border-ok/40 bg-ok/10 px-3 text-[12px] text-ok"
              onClick={() => {
                void navigator.clipboard.writeText(createdKey.key);
                toast({ tone: "success", title: "已复制完整密钥" });
              }}
            >
              <Copy className="h-3.5 w-3.5" />
              复制密钥
            </button>
          }
        >
          <p className="text-[12px]">名称：{createdKey.name}</p>
          <p className="mono mt-1 break-all text-[12px] text-ink">{createdKey.key}</p>
          <p className="mt-1 text-[12px] text-ink-3">关闭后无法再次查看，只能重新创建。</p>
        </InlineAlert>
      )}

      <section className="overflow-hidden rounded-[var(--radius-panel)] border border-line bg-surface">
        <DataTable
          columns={columns}
          rows={keys}
          rowKey={(key) => key.id}
          loading={keysQuery.isPending}
          error={keysQuery.error}
          onRetry={() => void keysQuery.refetch()}
          empty={
            <EmptyState
              title="还没有客户端 API 密钥"
              description="创建一把密钥后，客户端就可以通过网关调用模型。"
              action={
                <Button
                  size="sm"
                  disabled={!permissions.canWrite}
                  title={writeBlocked}
                  onClick={() => {
                    setForm(EMPTY);
                    setCreateOpen(true);
                  }}
                >
                  新建令牌
                </Button>
              }
            />
          }
          renderMobileRow={(key) => (
            <div className="flex items-start justify-between gap-3">
              <div className="min-w-0">
                <p className="truncate text-[13px] font-medium text-ink">{key.name}</p>
                <p className="text-[12px] text-ink-3">{projectName(key.project_id)}</p>
                <p className="mono text-[12px] text-ink-3">
                  {formatTokens(key.tokens_used)} / {key.token_quota ? formatTokens(key.token_quota) : "不限"}
                </p>
              </div>
              <StatusBadge status={key.status === "active" ? { label: "启用", tone: "ok" } : { label: "停用", tone: "neutral" }} />
            </div>
          )}
        />
      </section>

      <Dialog
        open={createOpen || Boolean(editTarget)}
        onOpenChange={(open) => {
          if (open) return;
          setCreateOpen(false);
          setEditTarget(null);
        }}
        title={editTarget ? `编辑限制 · ${editTarget.name}` : "新建客户端 API 密钥"}
        description={editTarget ? "零值表示不限制；修改限制不会重新生成密钥。" : "创建后完整密钥只展示一次；配额与限速默认不限。"}
        size="lg"
        footer={
          editTarget ? (
            <>
              <Button
                onClick={() => {
                  setCreateOpen(false);
                  setEditTarget(null);
                }}
              >
                取消
              </Button>
              <Button
                variant="primary"
                loading={updateLimits.isPending}
                disabled={!form.name.trim() || !permissions.canWrite}
                title={writeBlocked}
                onClick={() => updateLimits.mutate()}
              >
                保存限制
              </Button>
            </>
          ) : (
            <>
              <Button onClick={() => setCreateOpen(false)}>取消</Button>
              <Button
                variant="primary"
                loading={create.isPending}
                disabled={!form.name.trim() || !permissions.canWrite}
                title={writeBlocked}
                onClick={() => create.mutate()}
              >
                创建密钥
              </Button>
            </>
          )
        }
      >
        {editTarget ? (
          <div className="space-y-3">
            <div className="grid gap-3 sm:grid-cols-2">
              <FormField label="名称" required>
                <Input value={form.name} onChange={(event) => setForm({ ...form, name: event.target.value })} />
              </FormField>
              <FormField label="项目">
                <Select
                  value={form.project_id}
                  onChange={(event) => setForm({ ...form, project_id: event.target.value })}
                >
                  <option value="">不归属项目</option>
                  {projects.map((project) => (
                    <option key={project.project_id} value={project.project_id}>
                      {project.project_name}
                    </option>
                  ))}
                </Select>
              </FormField>
              <FormField label="可用模型" className="sm:col-span-2" hint="逗号分隔或通配符；留空表示全部">
                <Input value={form.models} onChange={(event) => setForm({ ...form, models: event.target.value })} className="mono" />
              </FormField>
            </div>
            <div className="grid gap-3 sm:grid-cols-2">
              <FormField label="总 Token 配额" hint="累计总上限，0 表示不限">
                <Input type="number" min={0} value={form.token_quota} onChange={(event) => setForm({ ...form, token_quota: Number(event.target.value) })} />
              </FormField>
              <FormField label="周期窗口预算 Token" hint="单周期内滚动预算上限，0 表示不限">
                <Input type="number" min={0} value={form.budget_tokens} onChange={(event) => setForm({ ...form, budget_tokens: Number(event.target.value) })} />
              </FormField>
              <FormField label="速率 RPM">
                <Input type="number" min={0} value={form.rate_limit_rpm} onChange={(event) => setForm({ ...form, rate_limit_rpm: Number(event.target.value) })} />
              </FormField>
              <FormField label="速率 TPM">
                <Input type="number" min={0} value={form.rate_limit_tpm} onChange={(event) => setForm({ ...form, rate_limit_tpm: Number(event.target.value) })} />
              </FormField>
              <FormField label="并发上限">
                <Input type="number" min={0} value={form.concurrency_limit} onChange={(event) => setForm({ ...form, concurrency_limit: Number(event.target.value) })} />
              </FormField>
              <FormField label="有效期" hint="留空表示长期有效">
                <Input type="datetime-local" value={form.expires_at} onChange={(event) => setForm({ ...form, expires_at: event.target.value })} />
              </FormField>
            </div>
          </div>
        ) : (
          <div className="space-y-4">
            <div className="grid gap-3 sm:grid-cols-2">
              <FormField label="名称" required>
                <Input value={form.name} onChange={(event) => setForm({ ...form, name: event.target.value })} placeholder="如 claude-code-local" />
              </FormField>
              <FormField label="所属项目">
                <Select value={form.project_id} onChange={(event) => setForm({ ...form, project_id: event.target.value })}>
                  <option value="">不归属项目</option>
                  {projects.map((project) => (
                    <option key={project.project_id} value={project.project_id}>
                      {project.project_name}
                    </option>
                  ))}
                </Select>
              </FormField>
              <FormField label="可用模型" className="sm:col-span-2" hint="逗号分隔或通配符；留空表示允许全部模型">
                <Input value={form.models} onChange={(event) => setForm({ ...form, models: event.target.value })} placeholder="*" className="mono" />
              </FormField>
            </div>

            <details className="rounded-[var(--radius-panel)] border border-line bg-surface-2/40 p-3.5">
              <summary className="cursor-pointer text-[13px] font-medium text-ink">
                高级配额与限速（默认不限）
              </summary>
              <div className="mt-3 grid gap-3 sm:grid-cols-2">
                <FormField label="总 Token 配额" hint="累计总上限，0 表示不限">
                  <Input type="number" min={0} value={form.token_quota} onChange={(event) => setForm({ ...form, token_quota: Number(event.target.value) })} />
                </FormField>
                <FormField label="周期窗口预算 Token" hint="单周期内滚动预算上限，0 表示不限">
                  <Input type="number" min={0} value={form.budget_tokens} onChange={(event) => setForm({ ...form, budget_tokens: Number(event.target.value) })} />
                </FormField>
                <FormField label="速率 RPM">
                  <Input type="number" min={0} value={form.rate_limit_rpm} onChange={(event) => setForm({ ...form, rate_limit_rpm: Number(event.target.value) })} />
                </FormField>
                <FormField label="速率 TPM">
                  <Input type="number" min={0} value={form.rate_limit_tpm} onChange={(event) => setForm({ ...form, rate_limit_tpm: Number(event.target.value) })} />
                </FormField>
                <FormField label="并发上限">
                  <Input type="number" min={0} value={form.concurrency_limit} onChange={(event) => setForm({ ...form, concurrency_limit: Number(event.target.value) })} />
                </FormField>
                <FormField label="有效期" hint="留空表示长期有效">
                  <Input type="datetime-local" value={form.expires_at} onChange={(event) => setForm({ ...form, expires_at: event.target.value })} />
                </FormField>
                <FormField label="数据面角色" hint="仅用于标识用途，不授予控制台管理权限" className="sm:col-span-2">
                  <Select value={form.role} onChange={(event) => setForm({ ...form, role: event.target.value as KeyForm["role"] })}>
                    <option value="standard">标准</option>
                    <option value="readonly">只读标识</option>
                    <option value="admin">特权标识</option>
                  </Select>
                </FormField>
              </div>
            </details>
          </div>
        )}
      </Dialog>

      <ConfirmDialog
        open={Boolean(deleteTarget)}
        onOpenChange={(open) => !open && setDeleteTarget(null)}
        title="撤销客户端 API 密钥"
        message={`确定撤销「${deleteTarget?.name ?? ""}」吗？`}
        impact={["撤销后使用该密钥的客户端会立即被拒绝", "历史用量与审计记录保留", "此操作不可恢复"]}
        confirmLabel="确认撤销"
        loading={remove.isPending}
        onConfirm={() => {
          if (deleteTarget) remove.mutate(deleteTarget);
        }}
      />
    </div>
  );
}
