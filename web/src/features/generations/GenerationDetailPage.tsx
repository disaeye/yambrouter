import { useState } from "react";
import { Link, useNavigate, useParams } from "react-router-dom";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { ArrowLeft, Download, ExternalLink, RefreshCw, RotateCw, XCircle } from "lucide-react";
import { api } from "../../lib/api";
import { queryKeys, useLiveQuery } from "../../lib/query";
import { formatAgo, formatDateTime, formatDuration, formatMoney } from "../../lib/format";
import { taskState } from "../../lib/status";
import { PageHeader } from "../../components/data/page";
import { CodeBlock, DescriptionList, ProgressMeter, StatusBadge, Timeline } from "../../components/data/display";
import { Button } from "../../components/ui/button";
import { ConfirmDialog } from "../../components/ui/dialog";
import { EmptyState, InlineAlert, PageError, Skeleton } from "../../components/ui/feedback";
import { useToast } from "../../components/ui/toast";
import { readonlyReason, usePermissions } from "../../hooks/permissions";

export default function GenerationDetailPage() {
  const { taskId = "" } = useParams();
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const { toast } = useToast();
  const permissions = usePermissions();
  const writeBlocked = readonlyReason(permissions);
  const [action, setAction] = useState<"retry" | "cancel" | null>(null);

  const taskQuery = useLiveQuery(
    {
      queryKey: queryKeys.generation(taskId),
      queryFn: () => api.getGenerationTask(taskId),
      enabled: Boolean(taskId),
      refetchInterval: false,
    },
    5000,
  );

  const task = taskQuery.data?.task;
  const events = taskQuery.data?.events ?? [];
  const running = task?.state === "submitted" || task?.state === "running";

  const refresh = useMutation({
    mutationFn: () => api.refreshGenerationTask(taskId),
    onSuccess: async () => {
      toast({ tone: "success", title: "已向上游查询任务" });
      await queryClient.invalidateQueries({ queryKey: queryKeys.generation(taskId) });
      await queryClient.invalidateQueries({ queryKey: ["generations"] });
    },
    onError: (error) =>
      toast({ tone: "error", title: "查询失败", description: error instanceof Error ? error.message : "未知错误" }),
  });

  const mutation = useMutation({
    mutationFn: async () => {
      if (!task || !action) return null;
      return action === "retry" ? api.retryGenerationTask(task.id) : api.cancelGenerationTask(task.id);
    },
    onSuccess: async () => {
      toast({
        tone: "success",
        title: action === "retry" ? "已创建重试任务" : "已取消任务",
        description: action === "retry" ? "重试会创建新任务并可能产生新费用。" : undefined,
      });
      setAction(null);
      await queryClient.invalidateQueries({ queryKey: queryKeys.generation(taskId) });
      await queryClient.invalidateQueries({ queryKey: ["generations"] });
    },
    onError: (error) =>
      toast({ tone: "error", title: "操作失败", description: error instanceof Error ? error.message : "未知错误" }),
  });

  if (taskQuery.isPending) return <Skeleton className="h-96" />;
  if (taskQuery.isError) return <PageError message={taskQuery.error.message} onRetry={() => void taskQuery.refetch()} />;
  if (!task) {
    return <EmptyState title="任务不存在" description="该任务可能已超过保留期。" action={<Button onClick={() => navigate("/generations")}>返回任务列表</Button>} />;
  }

  const state = taskState(task.state);

  return (
    <div className="space-y-4">
      <PageHeader
        title={
          <span className="flex flex-wrap items-center gap-2.5">
            生成任务
            <StatusBadge status={state} />
          </span>
        }
        breadcrumbs={[{ label: "生成任务", to: "/generations" }, { label: task.id }]}
        description={task.prompt || "（没有提示词）"}
        meta={
          <>
            <span className="mono">{task.id}</span>
            <span>创建于 {formatDateTime(task.created_at)}</span>
            <span>{task.kind === "image" ? "图片" : "视频"} · {task.mode}</span>
          </>
        }
        actions={
          <>
            <Link
              to="/generations"
              className="inline-flex h-8 items-center gap-1.5 rounded-[var(--radius-control)] border border-line bg-surface px-3 text-[12px] text-ink-2 hover:text-ink"
            >
              <ArrowLeft className="h-3.5 w-3.5" />
              返回任务列表
            </Link>
            {task.state === "expired" ? (
              <>
                <Button
                  size="sm"
                  icon={<RefreshCw className={refresh.isPending ? "h-3.5 w-3.5 animate-spin" : "h-3.5 w-3.5"} />}
                  loading={refresh.isPending}
                  onClick={() => refresh.mutate()}
                >
                  查询上游
                </Button>
                <Button
                  size="sm"
                  icon={<RotateCw className="h-3.5 w-3.5" />}
                  disabled={!permissions.canWrite}
                  title={writeBlocked}
                  onClick={() => setAction("retry")}
                >
                  重试
                </Button>
              </>
            ) : running ? (
              task.upstream.cancel_path ? (
                <Button
                  size="sm"
                  variant="warn"
                  icon={<XCircle className="h-3.5 w-3.5" />}
                  disabled={!permissions.canWrite}
                  title={writeBlocked}
                  onClick={() => setAction("cancel")}
                >
                  取消任务
                </Button>
              ) : (
                <span className="text-[12px] text-ink-3" title="上游未声明取消接口">
                  上游未声明取消接口
                </span>
              )
            ) : (
              <Button
                size="sm"
                icon={<RotateCw className="h-3.5 w-3.5" />}
                disabled={!permissions.canWrite}
                title={writeBlocked}
                onClick={() => setAction("retry")}
              >
                重试
              </Button>
            )}
          </>
        }
      />

      {task.state === "expired" && (
        <InlineAlert
          tone="warn"
          title="已停止跟踪"
          action={
            <Button size="sm" loading={refresh.isPending} onClick={() => refresh.mutate()}>
              查询上游
            </Button>
          }
        >
          任务超过跟踪时限，网关不再轮询上游。上游任务可能仍在执行；产物链接以页面显示为准。
        </InlineAlert>
      )}

      {task.error && (
        <InlineAlert tone="danger" title="任务失败">
          {task.error}
        </InlineAlert>
      )}

      <div className="grid gap-4 xl:grid-cols-[minmax(0,1fr)_380px]">
        <div className="space-y-4">
          <section className="rounded-[var(--radius-panel)] border border-line bg-surface p-4">
            <div className="flex items-center justify-between gap-2">
              <h2 className="text-[16px] font-semibold text-ink">产物</h2>
              <span className="text-[12px] text-ink-3">{task.artifacts.length} 个文件</span>
            </div>
            {task.artifacts.length === 0 ? (
              <p className="mt-3 text-[12px] text-ink-3">还没有产物。任务完成后会显示图片或视频。</p>
            ) : (
              <div className="mt-3 grid gap-3 sm:grid-cols-2">
                {task.artifacts.map((artifact) => (
                  <figure key={artifact.url} className="overflow-hidden rounded-[var(--radius-panel)] border border-line">
                    {artifact.type.startsWith("image") || artifact.mime?.startsWith("image") ? (
                      <img src={artifact.url} alt={task.prompt} className="w-full bg-surface-2 object-contain" />
                    ) : artifact.type.startsWith("video") || artifact.mime?.startsWith("video") ? (
                      <video src={artifact.url} controls className="w-full bg-surface-2" />
                    ) : (
                      <div className="p-6 text-center text-[12px] text-ink-3">未知产物类型 {artifact.type}</div>
                    )}
                    <figcaption className="flex items-center justify-between gap-2 border-t border-line px-2.5 py-1.5">
                      <span className="mono truncate text-[11px] text-ink-3">
                        {artifact.mime ?? artifact.type}
                        {artifact.bytes ? ` · ${artifact.bytes} B` : ""}
                      </span>
                      <a
                        href={artifact.url}
                        target="_blank"
                        rel="noreferrer"
                        className="inline-flex items-center gap-1 text-[11px] text-brand hover:underline"
                      >
                        {artifact.local_path ? <Download className="h-3 w-3" /> : <ExternalLink className="h-3 w-3" />}
                        打开
                      </a>
                    </figcaption>
                  </figure>
                ))}
              </div>
            )}
          </section>

          <section className="rounded-[var(--radius-panel)] border border-line bg-surface p-4">
            <h2 className="mb-3 text-[16px] font-semibold text-ink">状态变化</h2>
            {events.length === 0 ? (
              <p className="text-[12px] text-ink-3">还没有状态事件。</p>
            ) : (
              <Timeline
                items={events.map((event) => ({
                  id: `${event.created_at}-${event.to}`,
                  title: `${event.from} → ${event.to}`,
                  detail: event.message,
                  time: formatAgo(event.created_at),
                  tone: event.to === "succeeded" ? "ok" : event.to === "failed" ? "danger" : "info",
                }))}
              />
            )}
          </section>
        </div>

        <aside className="space-y-4">
          <section className="rounded-[var(--radius-panel)] border border-line bg-surface p-4">
            <h2 className="mb-3 text-[13px] font-medium text-ink">任务信息</h2>
            <DescriptionList
              columns={1}
              items={[
                { label: "模型", value: task.model, mono: true },
                { label: "渠道", value: <Link to={`/channels/${task.provider_id}`} className="text-brand hover:underline">{task.provider_name || task.provider_id}</Link> },
                { label: "请求 ID", value: <span className="mono">{task.request_id || "—"}</span> },
                { label: "费用", value: task.cost_known ? formatMoney(task.cost_usd) : "未定价", mono: task.cost_known },
                { label: "耗时", value: formatDuration(task.latency_ms), mono: true },
                { label: "轮询次数", value: task.poll_count, mono: true },
                { label: "下次轮询", value: task.next_poll_at ?? "—" },
                { label: "完成时间", value: task.finished_at ?? "—" },
              ]}
            />
            <ProgressMeter className="mt-3" value={task.progress} label="进度" />
          </section>

          <section className="rounded-[var(--radius-panel)] border border-line bg-surface p-4">
            <h2 className="mb-3 text-[13px] font-medium text-ink">上游</h2>
            <DescriptionList
              columns={1}
              items={[
                { label: "上游任务号", value: <span className="mono break-all">{task.upstream.task_id || "—"}</span> },
                { label: "轮询路径", value: <span className="mono break-all">{task.upstream.poll_path || "—"}</span> },
                { label: "上游请求 ID", value: <span className="mono break-all">{task.request_id || "—"}</span> },
              ]}
            />
          </section>

          <section className="rounded-[var(--radius-panel)] border border-line bg-surface p-4">
            <h2 className="mb-2 text-[13px] font-medium text-ink">原始记录</h2>
            <CodeBlock code={JSON.stringify(task, null, 2)} maxHeight={280} />
          </section>
        </aside>
      </div>

      <Link to={`/requests/${task.request_id}`} className="inline-flex items-center gap-1 text-[12px] text-brand hover:underline">
        查看关联请求审计
      </Link>

      <ConfirmDialog
        open={Boolean(action)}
        onOpenChange={(open) => !open && setAction(null)}
        title={action === "retry" ? "重试生成任务" : "取消生成任务"}
        message={
          action === "retry"
            ? "重试会创建新任务，并可能产生新的上游费用。"
            : "取消会请求上游停止任务；不支持取消时只停止跟踪。"
        }
        impact={action === "retry" ? ["按件计费的任务会再次计费"] : ["已产生费用不会退回"]}
        tone="warn"
        confirmLabel={action === "retry" ? "创建重试任务" : "确认取消"}
        loading={mutation.isPending}
        onConfirm={() => mutation.mutate()}
      />
    </div>
  );
}
