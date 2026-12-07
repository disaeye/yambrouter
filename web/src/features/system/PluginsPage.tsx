import { useMemo, useState } from "react";
import { Link } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Download, Plus, RefreshCw, Trash2 } from "lucide-react";
import { api } from "../../lib/api";
import { queryKeys } from "../../lib/query";
import { PageHeader } from "../../components/data/page";
import { DomainTabs, SYSTEM_TABS } from "../../components/data/section-tabs";
import { StatusBadge } from "../../components/data/display";
import { DataTable } from "../../components/data/table";
import type { Column } from "../../components/data/table";
import { Button } from "../../components/ui/button";
import { ConfirmDialog } from "../../components/ui/dialog";
import { EmptyState, InlineAlert } from "../../components/ui/feedback";
import { useToast } from "../../components/ui/toast";
import { readonlyReason, usePermissions } from "../../hooks/permissions";
import type { PluginDetail } from "../../types";

export default function PluginsPage() {
  const queryClient = useQueryClient();
  const { toast } = useToast();
  const permissions = usePermissions();
  const writeBlocked = readonlyReason(permissions);
  const [deleteTarget, setDeleteTarget] = useState<PluginDetail | null>(null);

  const pluginsQuery = useQuery({ queryKey: queryKeys.plugins, queryFn: () => api.getPlugins() });
  const plugins = pluginsQuery.data?.items ?? [];
  const errors = pluginsQuery.data?.errors ?? [];

  const reload = useMutation({
    mutationFn: () => api.reloadPlugins(),
    onSuccess: async (result) => {
      toast({
        tone: result.errors?.length ? "info" : "success",
        title: "插件目录已重载",
        description: `${result.loaded} 个插件生效${result.errors?.length ? `，${result.errors.length} 个加载失败` : ""}`,
      });
      await queryClient.invalidateQueries({ queryKey: queryKeys.plugins });
      await queryClient.invalidateQueries({ queryKey: queryKeys.drivers });
    },
    onError: (error) =>
      toast({ tone: "error", title: "重载失败", description: error instanceof Error ? error.message : "未知错误" }),
  });

  const remove = useMutation({
    mutationFn: (plugin: PluginDetail) => api.deletePlugin(plugin.driver),
    onSuccess: async (result) => {
      toast({
        tone: "success",
        title: "插件已删除",
        description: result.warning ?? `${result.affected_channels ?? 0} 个渠道受影响`,
      });
      setDeleteTarget(null);
      await queryClient.invalidateQueries({ queryKey: queryKeys.plugins });
      await queryClient.invalidateQueries({ queryKey: queryKeys.drivers });
    },
    onError: (error) =>
      toast({ tone: "error", title: "删除失败", description: error instanceof Error ? error.message : "未知错误" }),
  });

  const exportPlugin = async (plugin: PluginDetail) => {
    try {
      const detail = await api.getPlugin(plugin.driver);
      const { editable: _editable, file: _file, overrides_builtin: _override, ...manifest } = detail;
      const blob = new Blob([JSON.stringify(manifest, null, 2)], { type: "application/json" });
      const url = URL.createObjectURL(blob);
      const anchor = document.createElement("a");
      anchor.href = url;
      anchor.download = `${plugin.driver}.json`;
      anchor.click();
      URL.revokeObjectURL(url);
    } catch (error) {
      toast({ tone: "error", title: "导出失败", description: error instanceof Error ? error.message : "未知错误" });
    }
  };

  const counts = useMemo(
    () => ({
      builtin: plugins.filter((plugin) => plugin.builtin).length,
      external: plugins.filter((plugin) => !plugin.builtin).length,
      overrides: plugins.filter((plugin) => plugin.overrides_builtin).length,
    }),
    [plugins],
  );

  const columns: Column<PluginDetail>[] = [
    {
      id: "name",
      header: "插件",
      cell: (plugin) => (
        <div className="min-w-0">
          <Link to={`/plugins/${plugin.driver}`} className="font-medium text-ink hover:text-brand">
            {plugin.display_name}
          </Link>
          <p className="mono text-[12px] text-ink-3">{plugin.driver}</p>
        </div>
      ),
    },
    {
      id: "source",
      header: "来源",
      cell: (plugin) => (
        <div className="flex flex-wrap gap-1">
          <StatusBadge status={plugin.builtin ? { label: "内置", tone: "neutral" } : { label: "外部", tone: "brand" }} />
          {plugin.overrides_builtin && <StatusBadge status={{ label: "覆盖内置", tone: "warn" }} />}
        </div>
      ),
    },
    { id: "protocol", header: "默认协议", cell: (plugin) => <span className="mono text-[12px]">{plugin.default_protocol}</span> },
    {
      id: "capabilities",
      header: "能力",
      cell: (plugin) => (
        <div className="flex flex-wrap gap-1 text-[12px] text-ink-2">
          {plugin.supports_quota && <span className="rounded-full border border-ok/30 bg-ok/10 px-1.5 text-ok">余额</span>}
          {plugin.resources?.map((resource) => (
            <span key={resource.id} className="rounded-full border border-line bg-surface-2 px-1.5">
              {resource.title || resource.id}
            </span>
          ))}
          {plugin.media?.kinds?.map((kind) => (
            <span key={kind} className="rounded-full border border-info/30 bg-info/10 px-1.5 text-info">
              {kind === "image" ? "图片" : "视频"}
            </span>
          ))}
          {!plugin.supports_quota && !plugin.resources?.length && !plugin.media?.kinds?.length && <span className="text-ink-3">—</span>}
        </div>
      ),
    },
    {
      id: "actions",
      header: <span className="sr-only">操作</span>,
      align: "right",
      cell: (plugin) => (
        <div className="flex justify-end gap-2" onClick={(event) => event.stopPropagation()}>
          <Link to={`/plugins/${plugin.driver}`} className="text-[12px] text-brand hover:underline">
            {plugin.builtin ? "覆盖" : "编辑"}
          </Link>
          <button type="button" className="text-[12px] text-ink-2 hover:text-ink" onClick={() => void exportPlugin(plugin)}>
            <Download className="mr-1 inline h-3 w-3" />
            导出
          </button>
          {!plugin.builtin && (
            <button type="button" className="text-[12px] text-danger hover:underline" onClick={() => setDeleteTarget(plugin)}>
              <Trash2 className="mr-1 inline h-3 w-3" />
              删除
            </button>
          )}
        </div>
      ),
    },
  ];

  return (
    <div className="space-y-4">
      <DomainTabs items={SYSTEM_TABS} ariaLabel="系统管理视图切换" />
      <PageHeader
        title="渠道插件"
        description="渠道类型由声明式清单定义。新增或覆盖插件不需要重新编译，保存后立即对新建渠道生效。"
        breadcrumbs={[{ label: "系统管理", to: "/cache" }, { label: "渠道插件" }]}
        meta={
          <>
            <span>内置 {counts.builtin}</span>
            <span>外部 {counts.external}</span>
            {counts.overrides > 0 && <span>覆盖 {counts.overrides}</span>}
            {pluginsQuery.data?.dir && <span className="mono">{pluginsQuery.data.dir}</span>}
          </>
        }
        actions={
          <>
            <Button
              size="sm"
              loading={reload.isPending}
              disabled={!permissions.canWrite}
              title={writeBlocked}
              icon={<RefreshCw className="h-3.5 w-3.5" />}
              onClick={() => reload.mutate()}
            >
              重载目录
            </Button>
            <Link
              to="/plugins/new"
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
              新增插件
            </Link>
          </>
        }
      />

      {!permissions.canWrite && (
        <InlineAlert tone="warn" title="只读令牌">
          {writeBlocked}。可以查看插件定义与校验结果，但不能保存或删除。
        </InlineAlert>
      )}

      {errors.length > 0 && (
        <InlineAlert tone="danger" title={`${errors.length} 个插件文件加载失败`}>
          <ul className="space-y-0.5">
            {errors.map((error) => (
              <li key={error} className="mono break-all text-[12px]">
                {error}
              </li>
            ))}
          </ul>
        </InlineAlert>
      )}

      <section className="overflow-hidden rounded-[var(--radius-panel)] border border-line bg-surface">
        <DataTable
          columns={columns}
          rows={plugins}
          rowKey={(plugin) => plugin.driver}
          loading={pluginsQuery.isPending}
          error={pluginsQuery.error}
          onRetry={() => void pluginsQuery.refetch()}
          empty={<EmptyState title="没有插件" description="内置插件应当随服务启动加载。可以点击“重载目录”重新读取。" />}
          renderMobileRow={(plugin) => (
            <div className="flex items-start justify-between gap-3">
              <div className="min-w-0">
                <p className="truncate text-[13px] font-medium text-ink">{plugin.display_name}</p>
                <p className="mono text-[12px] text-ink-3">{plugin.driver}</p>
              </div>
              <StatusBadge status={plugin.builtin ? { label: "内置", tone: "neutral" } : { label: "外部", tone: "brand" }} />
            </div>
          )}
        />
      </section>

      <InlineAlert tone="info" title="编辑内置插件的含义">
        编辑内置插件会在插件目录中创建一份本地覆盖清单。原始内置定义保留，删除覆盖后恢复内置行为。
      </InlineAlert>

      <ConfirmDialog
        open={Boolean(deleteTarget)}
        onOpenChange={(open) => !open && setDeleteTarget(null)}
        title="删除渠道插件"
        message={`确定删除插件「${deleteTarget?.display_name ?? ""}」吗？`}
        impact={["引用它的渠道不会被删除，但会回退为通用兼容逻辑", "覆盖内置的定义删除后恢复内置行为"]}
        confirmLabel="确认删除"
        loading={remove.isPending}
        onConfirm={() => {
          if (deleteTarget) remove.mutate(deleteTarget);
        }}
      />
    </div>
  );
}
