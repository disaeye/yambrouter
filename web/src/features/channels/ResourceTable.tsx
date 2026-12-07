import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { RefreshCw } from "lucide-react";
import { api } from "../../lib/api";
import { queryKeys } from "../../lib/query";
import { accountState } from "../../lib/status";
import { formatAgo, formatDeadline, formatRemaining } from "../../lib/format";
import { StatusBadge, DescriptionList } from "../../components/data/display";
import { DataTable } from "../../components/data/table";
import type { Column } from "../../components/data/table";
import { Button } from "../../components/ui/button";
import { ConfirmDialog } from "../../components/ui/dialog";
import { EmptyState, InlineAlert } from "../../components/ui/feedback";
import { useToast } from "../../components/ui/toast";
import { readonlyReason, usePermissions } from "../../hooks/permissions";
import type { Account, ResourceSnapshot } from "../../types";

export function ResourceTable({
  providerId,
  resourceId,
  title,
}: {
  providerId: string;
  resourceId: string;
  title: string;
}) {
  const queryClient = useQueryClient();
  const { toast } = useToast();
  const permissions = usePermissions();
  const writeBlocked = readonlyReason(permissions);
  const [confirm, setConfirm] = useState<{ actionId: string; label: string; account: Account } | null>(null);

  const query = useQuery({
    queryKey: queryKeys.channelResources(providerId, resourceId),
    queryFn: () => api.getProviderResources(providerId, resourceId),
  });

  const refresh = useMutation({
    mutationFn: () => api.refreshProviderResource(providerId, resourceId),
    onSuccess: async () => {
      toast({ tone: "success", title: `${title}已刷新` });
      await queryClient.invalidateQueries({ queryKey: queryKeys.channelResources(providerId, resourceId) });
    },
    onError: (error) =>
      toast({ tone: "error", title: "刷新失败", description: error instanceof Error ? error.message : "未知错误" }),
  });

  const runAction = useMutation({
    mutationFn: (input: { actionId: string; account: Account }) =>
      api.runProviderAction(providerId, input.actionId, {
        resource_id: resourceId,
        entity_id: input.account.id,
        entity: input.account as unknown as Record<string, unknown>,
      }),
    onSuccess: async (result) => {
      if (result.error) {
        toast({ tone: "error", title: "动作未完成", description: result.error });
      } else {
        toast({ tone: "success", title: "动作已执行" });
      }
      setConfirm(null);
      await queryClient.invalidateQueries({ queryKey: queryKeys.channelResources(providerId, resourceId) });
    },
    onError: (error) =>
      toast({ tone: "error", title: "动作失败", description: error instanceof Error ? error.message : "未知错误" }),
  });

  const snapshot: ResourceSnapshot | undefined = query.data;
  const accounts = snapshot?.accounts ?? [];
  const actions = snapshot?.actions ?? [];

  const columns: Column<Account>[] = [
    {
      id: "name",
      header: "账号",
      cell: (account) => (
        <div className="min-w-0">
          <p className="truncate font-medium text-ink">{account.name}</p>
          <p className="mono truncate text-[11px] text-ink-3">{account.id}</p>
          {account.message && <p className="truncate text-[11px] text-warn">{account.message}</p>}
        </div>
      ),
    },
    {
      id: "state",
      header: "可用状态",
      cell: (account) => <StatusBadge status={accountState(account.availability.state)} />,
    },
    {
      id: "available",
      header: "可用时间",
      cell: (account) => {
        const deadline = account.availability.next_available_at;
        if (!deadline) return <span className="text-ink-3">—</span>;
        return (
          <div>
            <p className="mono text-[12px] text-ink-2">{formatDeadline(deadline)}</p>
            <p className="text-[11px] text-ink-3">{formatRemaining(deadline)}</p>
          </div>
        );
      },
    },
    {
      id: "success",
      header: "成功",
      align: "right",
      cell: (account) => <span className="mono">{account.success}</span>,
    },
    {
      id: "failed",
      header: "失败",
      align: "right",
      cell: (account) => <span className={account.failed > 0 ? "mono text-danger" : "mono"}>{account.failed}</span>,
    },
    {
      id: "actions",
      header: <span className="sr-only">动作</span>,
      align: "right",
      cell: (account) => (
        <div className="flex flex-wrap justify-end gap-2">
          {actions.map((action) => (
            <button
              key={action.id}
              type="button"
              disabled={!permissions.canWrite}
              title={writeBlocked}
              className={
                action.tone === "danger"
                  ? "text-[12px] text-danger hover:underline disabled:cursor-not-allowed disabled:opacity-45"
                  : "text-[12px] text-brand hover:underline disabled:cursor-not-allowed disabled:opacity-45"
              }
              onClick={() => {
                if (action.confirm) setConfirm({ actionId: action.id, label: action.label, account });
                else runAction.mutate({ actionId: action.id, account });
              }}
            >
              {action.label}
            </button>
          ))}
        </div>
      ),
    },
  ];

  return (
    <section className="space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <h2 className="text-[16px] font-semibold text-ink">{title}</h2>
          <p className="text-[12px] text-ink-3">
            {snapshot?.fetched_at ? `更新于 ${formatAgo(snapshot.fetched_at)}` : "尚未获取上游数据"}
          </p>
        </div>
        <Button
          size="sm"
          loading={refresh.isPending}
          icon={<RefreshCw className="h-3.5 w-3.5" />}
          onClick={() => refresh.mutate()}
        >
          刷新资源
        </Button>
      </div>

      {query.isError && (
        <InlineAlert tone="danger" title="资源加载失败">
          {query.error.message}
        </InlineAlert>
      )}

      {snapshot?.error && (
        <InlineAlert tone="warn" title="上游返回错误">
          {snapshot.error}
        </InlineAlert>
      )}

      {snapshot?.quota && (
        <div className="rounded-[var(--radius-panel)] border border-line bg-surface p-4">
          <DescriptionList
            columns={3}
            items={[
              { label: "总用量", value: snapshot.quota.total, mono: true },
              { label: "剩余", value: snapshot.quota.remaining, mono: true },
              { label: "已用", value: snapshot.quota.used, mono: true },
            ]}
          />
        </div>
      )}

      <div className="overflow-hidden rounded-[var(--radius-panel)] border border-line bg-surface">
        <DataTable
          columns={columns}
          rows={accounts}
          rowKey={(account) => account.id}
          loading={query.isPending}
          empty={<EmptyState title="没有账号记录" description="上游没有返回账号，或这个资源只提供余额。" />}
          renderMobileRow={(account) => (
            <div className="flex items-start justify-between gap-3">
              <div className="min-w-0">
                <p className="truncate text-[13px] font-medium text-ink">{account.name}</p>
                <p className="mono truncate text-[11px] text-ink-3">{account.id}</p>
              </div>
              <StatusBadge status={accountState(account.availability.state)} />
            </div>
          )}
        />
      </div>

      {snapshot?.buckets && snapshot.buckets.length > 0 && (
        <div className="rounded-[var(--radius-panel)] border border-line bg-surface p-4">
          <h3 className="mb-2 text-[13px] font-medium text-ink">用量桶</h3>
          <div className="space-y-1.5">
            {snapshot.buckets.map((bucket) => (
              <div key={`${bucket.start}-${bucket.end}`} className="flex items-center justify-between gap-3 text-[12px]">
                <span className="truncate text-ink-2">
                  {formatDeadline(bucket.start)} – {formatDeadline(bucket.end)}
                </span>
                <span className="mono text-ink-3">
                  {bucket.success} 成功 · {bucket.failed} 失败
                </span>
              </div>
            ))}
          </div>
        </div>
      )}

      {snapshot?.notices && snapshot.notices.length > 0 && (
        <div className="space-y-1.5">
          {snapshot.notices.map((notice, index) => (
            <InlineAlert key={index} tone="info" title={notice.title}>
              {notice.content}
            </InlineAlert>
          ))}
        </div>
      )}

      <ConfirmDialog
        open={Boolean(confirm)}
        onOpenChange={(open) => !open && setConfirm(null)}
        title={confirm?.label ?? "确认动作"}
        message={`对账号「${confirm?.account.name ?? ""}」执行「${confirm?.label ?? ""}」？`}
        impact={["动作会记录到审计日志", "上游账号状态可能立即改变"]}
        tone="warn"
        confirmLabel="执行"
        loading={runAction.isPending}
        onConfirm={() => {
          if (confirm) runAction.mutate({ actionId: confirm.actionId, account: confirm.account });
        }}
      />
    </section>
  );
}
