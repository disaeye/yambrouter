import { useMemo, useState } from "react";
import { Link } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  CheckCircle2,
  Globe,
  Link2,
  Pencil,
  Plus,
  RefreshCw,
  Trash2,
  Zap,
} from "lucide-react";
import { api } from "../../lib/api";
import { queryKeys } from "../../lib/query";
import { formatAgo, formatDuration } from "../../lib/format";
import { PageHeader } from "../../components/data/page";
import { DomainTabs, SYSTEM_TABS } from "../../components/data/section-tabs";
import { DataTable } from "../../components/data/table";
import type { Column } from "../../components/data/table";
import { Metric, StatusBadge, FreshnessLabel } from "../../components/data/display";
import { Button } from "../../components/ui/button";
import { Checkbox, FormField, Input, Select } from "../../components/ui/field";
import { ConfirmDialog, Dialog } from "../../components/ui/dialog";
import { EmptyState, InlineAlert } from "../../components/ui/feedback";
import { useToast } from "../../components/ui/toast";
import { readonlyReason, usePermissions } from "../../hooks/permissions";
import type { Provider, ProxyNode, ProxyTestResult } from "../../types";

interface ProxyFormState {
  id?: string;
  name: string;
  url: string;
  no_proxy: string;
  remark: string;
  status: "active" | "disabled";
}

const EMPTY_FORM: ProxyFormState = {
  name: "",
  url: "",
  no_proxy: "",
  remark: "",
  status: "active",
};

export default function ProxiesPage() {
  const queryClient = useQueryClient();
  const { toast } = useToast();
  const permissions = usePermissions();
  const writeBlocked = readonlyReason(permissions);

  const [editorOpen, setEditorOpen] = useState(false);
  const [form, setForm] = useState<ProxyFormState>(EMPTY_FORM);
  const [targetUrl, setTargetUrl] = useState("");
  const [testResult, setTestResult] = useState<ProxyTestResult | null>(null);
  const [testingId, setTestingId] = useState<string | null>(null);
  const [deleteTarget, setDeleteTarget] = useState<ProxyNode | null>(null);
  const [bindTarget, setBindTarget] = useState<ProxyNode | null>(null);
  const [bindSelection, setBindSelection] = useState<Set<string>>(new Set());

  const proxiesQuery = useQuery({
    queryKey: queryKeys.proxies,
    queryFn: () => api.getProxies(),
  });
  const providersQuery = useQuery({
    queryKey: queryKeys.providers,
    queryFn: () => api.getProviders(),
  });

  const providers = useMemo<Provider[]>(() => {
    const raw = providersQuery.data;
    return Array.isArray(raw) ? raw : (raw?.items ?? []);
  }, [providersQuery.data]);

  const providerById = useMemo(() => {
    const map = new Map<string, Provider>();
    for (const p of providers) map.set(p.id, p);
    return map;
  }, [providers]);

  const proxies = proxiesQuery.data?.items ?? [];

  const legacyProviders = useMemo(
    () =>
      providers.filter(
        (p) => !p.meta?.proxy_id && Boolean(p.meta?.proxy_url?.trim()),
      ),
    [providers],
  );

  const openCreate = () => {
    setForm(EMPTY_FORM);
    setTestResult(null);
    setEditorOpen(true);
  };

  const openEdit = (node: ProxyNode) => {
    setForm({
      id: node.id,
      name: node.name,
      url: node.url,
      no_proxy: node.no_proxy ?? "",
      remark: node.remark ?? "",
      status: node.status,
    });
    setTestResult(null);
    setEditorOpen(true);
  };

  const openBind = (node: ProxyNode) => {
    setBindTarget(node);
    setBindSelection(new Set(node.bound_provider_ids));
  };

  const saveMutation = useMutation({
    mutationFn: () =>
      api.saveProxy({
        id: form.id,
        name: form.name,
        url: form.url,
        no_proxy: form.no_proxy || undefined,
        remark: form.remark || undefined,
        status: form.status,
      }),
    onSuccess: async () => {
      toast({ tone: "success", title: form.id ? "代理节点已更新" : "代理节点已创建" });
      setEditorOpen(false);
      await queryClient.invalidateQueries({ queryKey: queryKeys.proxies });
      await queryClient.invalidateQueries({ queryKey: queryKeys.providers });
    },
    onError: (err) =>
      toast({
        tone: "error",
        title: "保存失败",
        description: err instanceof Error ? err.message : "未知错误",
      }),
  });

  const testUrlMutation = useMutation({
    mutationFn: () =>
      api.testProxyUrl({
        id: form.id,
        url: form.url,
        target_url: targetUrl.trim() || undefined,
      }),
    onSuccess: (res) => setTestResult(res),
    onError: (err) =>
      setTestResult({
        ok: false,
        latency_ms: 0,
        status_code: 0,
        error: err instanceof Error ? err.message : "测速失败",
      }),
  });

  const testNodeMutation = useMutation({
    mutationFn: (id: string) => api.testProxy(id),
    onSuccess: async (res) => {
      setTestingId(null);
      await queryClient.invalidateQueries({ queryKey: queryKeys.proxies });
      toast({
        tone: res.ok ? "success" : "error",
        title: res.ok ? `代理可用 · ${formatDuration(res.latency_ms)}` : "代理连接失败",
        description: res.ok ? `HTTP ${res.status_code}` : res.error,
      });
    },
    onError: (err) => {
      setTestingId(null);
      toast({
        tone: "error",
        title: "测速失败",
        description: err instanceof Error ? err.message : "未知错误",
      });
    },
  });

  const deleteMutation = useMutation({
    mutationFn: (id: string) => api.deleteProxy(id),
    onSuccess: async (res) => {
      toast({
        tone: "success",
        title: "代理节点已删除",
        description: res.unbound_count > 0 ? `已自动解绑 ${res.unbound_count} 个渠道` : undefined,
      });
      setDeleteTarget(null);
      await queryClient.invalidateQueries({ queryKey: queryKeys.proxies });
      await queryClient.invalidateQueries({ queryKey: queryKeys.providers });
    },
    onError: (err) =>
      toast({
        tone: "error",
        title: "删除失败",
        description: err instanceof Error ? err.message : "未知错误",
      }),
  });

  const bindMutation = useMutation({
    mutationFn: () => {
      if (!bindTarget) throw new Error("未选择代理节点");
      return api.bindProxyProviders(bindTarget.id, [...bindSelection]);
    },
    onSuccess: async () => {
      toast({ tone: "success", title: "渠道代理绑定已更新" });
      setBindTarget(null);
      await queryClient.invalidateQueries({ queryKey: queryKeys.proxies });
      await queryClient.invalidateQueries({ queryKey: queryKeys.providers });
    },
    onError: (err) =>
      toast({
        tone: "error",
        title: "绑定失败",
        description: err instanceof Error ? err.message : "未知错误",
      }),
  });

  const boundTotal = proxies.reduce((sum, node) => sum + node.bound_count, 0);
  const healthyNodes = proxies.filter(
    (node) => node.status === "active" && node.last_check_at && !node.last_error,
  ).length;

  const columns: Column<ProxyNode>[] = [
    {
      id: "name",
      header: "节点名称",
      cell: (node) => (
        <div className="min-w-0">
          <div className="flex items-center gap-2">
            <Globe className="h-3.5 w-3.5 shrink-0 text-ink-3" />
            <span className="font-medium text-ink">{node.name}</span>
          </div>
          {node.remark && <p className="truncate text-[12px] text-ink-3">{node.remark}</p>}
        </div>
      ),
    },
    {
      id: "url",
      header: "代理地址",
      cell: (node) => <span className="mono text-[12px] text-ink-2">{node.url}</span>,
    },
    {
      id: "status",
      header: "状态",
      cell: (node) => (
        <StatusBadge
          status={
            node.status === "disabled"
              ? { label: "已停用", tone: "neutral" }
              : node.last_error
                ? { label: "异常", tone: "danger" }
                : node.last_check_at
                  ? { label: "可用", tone: "ok" }
                  : { label: "未测速", tone: "info" }
          }
        />
      ),
    },
    {
      id: "latency",
      header: "测速延迟",
      align: "right",
      cell: (node) =>
        node.last_check_at ? (
          <div className="text-right">
            <span className="mono text-[12px] text-ink">
              {node.last_error ? "失败" : formatDuration(node.last_latency_ms)}
            </span>
            <p className="mono text-[12px] text-ink-3">{formatAgo(node.last_check_at)}</p>
          </div>
        ) : (
          <span className="text-ink-3">—</span>
        ),
    },
    {
      id: "bound",
      header: "绑定渠道",
      cell: (node) =>
        node.bound_provider_ids.length === 0 ? (
          <span className="text-[12px] text-ink-3">未绑定</span>
        ) : (
          <div className="flex flex-wrap gap-1">
            {node.bound_provider_ids.map((id) => (
              <Link
                key={id}
                to={`/channels/${id}`}
                className="rounded-[5px] border border-line bg-surface-2 px-1.5 py-0.5 text-[12px] text-ink-2 hover:border-brand/40 hover:text-ink"
              >
                {providerById.get(id)?.name ?? id}
              </Link>
            ))}
          </div>
        ),
    },
    {
      id: "actions",
      header: <span className="sr-only">操作</span>,
      align: "right",
      cell: (node) => (
        <div className="flex justify-end gap-1">
          <Button
            size="sm"
            variant="ghost"
            loading={testingId === node.id && testNodeMutation.isPending}
            icon={<Zap className="h-3.5 w-3.5" />}
            onClick={() => {
              setTestingId(node.id);
              testNodeMutation.mutate(node.id);
            }}
          >
            测速
          </Button>
          <Button
            size="sm"
            variant="ghost"
            disabled={!permissions.canWrite}
            title={writeBlocked}
            icon={<Link2 className="h-3.5 w-3.5" />}
            onClick={() => openBind(node)}
          >
            绑定
          </Button>
          <Button
            size="sm"
            variant="ghost"
            disabled={!permissions.canWrite}
            title={writeBlocked}
            icon={<Pencil className="h-3.5 w-3.5" />}
            onClick={() => openEdit(node)}
          >
            编辑
          </Button>
          <Button
            size="sm"
            variant="ghost"
            disabled={!permissions.canWrite}
            title={writeBlocked}
            icon={<Trash2 className="h-3.5 w-3.5 text-danger" />}
            onClick={() => setDeleteTarget(node)}
          >
            删除
          </Button>
        </div>
      ),
    },
  ];

  return (
    <div className="space-y-4">
      <DomainTabs items={SYSTEM_TABS} ariaLabel="系统管理视图切换" />
      <PageHeader
        title="代理配置"
        description="统一管理 HTTP / HTTPS / SOCKS5 出站代理节点，支持连通性测速与渠道批量绑定。"
        breadcrumbs={[{ label: "系统管理", to: "/cache" }, { label: "代理配置" }]}
        meta={
          <>
            <FreshnessLabel updatedAt={proxiesQuery.dataUpdatedAt} refreshing={proxiesQuery.isFetching} />
            <span>{proxies.length} 个代理节点</span>
          </>
        }
        actions={
          <>
            <Button
              size="sm"
              icon={<RefreshCw className={`h-3.5 w-3.5 ${proxiesQuery.isFetching ? "animate-spin" : ""}`} />}
              onClick={() => void proxiesQuery.refetch()}
            >
              刷新
            </Button>
            <Button
              size="sm"
              variant="primary"
              disabled={!permissions.canWrite}
              title={writeBlocked}
              icon={<Plus className="h-3.5 w-3.5" />}
              onClick={openCreate}
            >
              新增代理节点
            </Button>
          </>
        }
      />

      {!permissions.canWrite && (
        <InlineAlert tone="warn" title="只读令牌">
          {writeBlocked}。可以查看与测速，但不能修改或绑定代理节点。
        </InlineAlert>
      )}

      <div className="grid gap-4 sm:grid-cols-2 xl:grid-cols-4">
        <Metric label="代理池节点" value={proxies.length} hint={<span>支持 HTTP/HTTPS/SOCKS5</span>} />
        <Metric label="已测可用" value={healthyNodes} tone={healthyNodes > 0 ? "ok" : undefined} hint={<span>最近探测通过</span>} />
        <Metric label="池化绑定渠道" value={boundTotal} hint={<span>引用代理池节点</span>} />
        <Metric label="直连 / 单配渠道" value={providers.length - boundTotal} hint={<span>含 {legacyProviders.length} 个独立 proxy_url</span>} />
      </div>

      <section className="overflow-hidden rounded-[var(--radius-panel)] border border-line bg-surface">
        <DataTable
          columns={columns}
          rows={proxies}
          rowKey={(node) => node.id}
          loading={proxiesQuery.isPending}
          error={proxiesQuery.error}
          onRetry={() => void proxiesQuery.refetch()}
          empty={
            <EmptyState
              title="还没有代理节点"
              description="新增代理节点后，可以将任意多个海外渠道统一绑定到同一出口，并一键测速切换。"
              action={
                <Button size="sm" variant="primary" disabled={!permissions.canWrite} icon={<Plus className="h-3.5 w-3.5" />} onClick={openCreate}>
                  新增代理节点
                </Button>
              }
            />
          }
          renderMobileRow={(node) => (
            <div className="space-y-1.5">
              <div className="flex items-center justify-between gap-2">
                <span className="text-[13px] font-medium text-ink">{node.name}</span>
                <span className="mono text-[12px] text-ink-3">{node.bound_count} 渠道</span>
              </div>
              <p className="mono truncate text-[12px] text-ink-3">{node.url}</p>
            </div>
          )}
        />
      </section>

      {legacyProviders.length > 0 && (
        <section className="rounded-[var(--radius-panel)] border border-line bg-surface p-4">
          <h2 className="text-[14px] font-semibold text-ink">渠道独立 Proxy URL（未归入代理池）</h2>
          <p className="mt-1 text-[12px] text-ink-3">以下渠道仍在渠道高级设置中单独填写了 proxy_url，可随时在渠道编辑页改选代理池节点。</p>
          <div className="mt-3 divide-y divide-line">
            {legacyProviders.map((p) => (
              <div key={p.id} className="flex flex-wrap items-center justify-between gap-2 py-2 text-[12px]">
                <Link to={`/channels/${p.id}/edit`} className="font-medium text-ink hover:text-brand">
                  {p.name}
                </Link>
                <span className="mono text-ink-2">{p.meta?.proxy_url}</span>
              </div>
            ))}
          </div>
        </section>
      )}

      <Dialog
        open={editorOpen}
        onOpenChange={setEditorOpen}
        title={form.id ? "编辑代理节点" : "新增代理节点"}
        description="支持 http://、https://、socks5://、socks5h://，修改后绑定的渠道会立即切换出站链路。"
        footer={
          <>
            <Button onClick={() => setEditorOpen(false)}>取消</Button>
            <Button
              variant="primary"
              loading={saveMutation.isPending}
              disabled={!form.name.trim() || !form.url.trim()}
              onClick={() => saveMutation.mutate()}
            >
              {form.id ? "保存节点" : "创建节点"}
            </Button>
          </>
        }
      >
        <div className="space-y-3">
          <div className="grid gap-3 sm:grid-cols-2">
            <FormField label="节点名称" required>
              <Input
                value={form.name}
                onChange={(e) => setForm((prev) => ({ ...prev, name: e.target.value }))}
                placeholder="如 日本东京出口"
              />
            </FormField>
            <FormField label="状态">
              <Select
                value={form.status}
                onChange={(e) => setForm((prev) => ({ ...prev, status: e.target.value as "active" | "disabled" }))}
              >
                <option value="active">启用</option>
                <option value="disabled">停用</option>
              </Select>
            </FormField>
          </div>
          <FormField label="代理地址" required hint="含密码时将自动脱敏展示，修改时保留 **** 即保持原密码">
            <Input
              value={form.url}
              onChange={(e) => setForm((prev) => ({ ...prev, url: e.target.value }))}
              placeholder="socks5://127.0.0.1:1080"
              className="mono"
            />
          </FormField>
          <FormField label="备注">
            <Input
              value={form.remark}
              onChange={(e) => setForm((prev) => ({ ...prev, remark: e.target.value }))}
              placeholder="可选，如 住宅 IP / 仅限 Anthropic"
            />
          </FormField>
          <div className="rounded-[var(--radius-panel)] border border-line bg-surface-2/50 p-3 space-y-2">
            <div className="flex items-end gap-2">
              <FormField label="测试目标地址（可选）" className="flex-1">
                <Input
                  value={targetUrl}
                  onChange={(e) => setTargetUrl(e.target.value)}
                  placeholder="https://cp.cloudflare.com/generate_204"
                  className="mono"
                />
              </FormField>
              <Button
                size="sm"
                loading={testUrlMutation.isPending}
                disabled={!form.url.trim()}
                icon={<Zap className="h-3.5 w-3.5" />}
                onClick={() => testUrlMutation.mutate()}
              >
                测试连通性
              </Button>
            </div>
            {testResult && (
              <p className={`flex items-center gap-1.5 text-[12px] ${testResult.ok ? "text-ok" : "text-danger"}`}>
                {testResult.ok && <CheckCircle2 className="h-3.5 w-3.5" />}
                {testResult.ok
                  ? `连通正常 · HTTP ${testResult.status_code} · 延迟 ${formatDuration(testResult.latency_ms)}`
                  : `连接失败：${testResult.error}`}
              </p>
            )}
          </div>
        </div>
      </Dialog>

      <Dialog
        open={Boolean(bindTarget)}
        onOpenChange={(open) => !open && setBindTarget(null)}
        title={`绑定渠道 · ${bindTarget?.name ?? ""}`}
        description="勾选需要通过该代理节点出站的渠道。未勾选但原绑定此节点的渠道将恢复直连或独立配置。"
        footer={
          <>
            <Button onClick={() => setBindTarget(null)}>取消</Button>
            <Button variant="primary" loading={bindMutation.isPending} onClick={() => bindMutation.mutate()}>
              保存绑定 ({bindSelection.size})
            </Button>
          </>
        }
      >
        {providers.length === 0 ? (
          <p className="text-[12px] text-ink-3">暂无可绑定的渠道。</p>
        ) : (
          <div className="max-h-72 space-y-1.5 overflow-y-auto pr-1">
            {providers.map((p) => (
              <div
                key={p.id}
                className="flex items-center justify-between rounded-[var(--radius-panel)] border border-line bg-surface-2/40 px-3 py-2"
              >
                <Checkbox
                  checked={bindSelection.has(p.id)}
                  onCheckedChange={(checked) =>
                    setBindSelection((curr) => {
                      const next = new Set(curr);
                      if (checked) next.add(p.id);
                      else next.delete(p.id);
                      return next;
                    })
                  }
                  label={p.name}
                />
                <span className="mono text-[12px] text-ink-3">
                  {p.meta?.proxy_id && p.meta.proxy_id !== bindTarget?.id
                    ? `当前绑定其他代理 (${p.meta.proxy_id})`
                    : p.meta?.proxy_url
                      ? `独立代理 ${p.meta.proxy_url}`
                      : "直连"}
                </span>
              </div>
            ))}
          </div>
        )}
      </Dialog>

      <ConfirmDialog
        open={Boolean(deleteTarget)}
        onOpenChange={(open) => !open && setDeleteTarget(null)}
        title="删除代理节点"
        message={`确定删除代理节点「${deleteTarget?.name ?? ""}」吗？`}
        impact={[
          `当前有 ${deleteTarget?.bound_count ?? 0} 个渠道绑定了该节点`,
          "删除后这些渠道会自动解绑并恢复直连（或原有独立 proxy_url）",
        ]}
        confirmLabel="确认删除"
        loading={deleteMutation.isPending}
        onConfirm={() => {
          if (deleteTarget) deleteMutation.mutate(deleteTarget.id);
        }}
      />
    </div>
  );
}
