import { useEffect, useMemo, useState } from "react";
import { Link, useNavigate, useSearchParams } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Image as ImageIcon, LayoutGrid, List, Plus, RefreshCw } from "lucide-react";
import { api } from "../../lib/api";
import { queryKeys, useLiveQuery } from "../../lib/query";
import { formatAgo, formatMoney, formatPercent } from "../../lib/format";
import { taskState } from "../../lib/status";
import { PageHeader, FilterBar, TimeRangePicker } from "../../components/data/page";
import { DomainTabs, SYSTEM_TABS } from "../../components/data/section-tabs";
import { Metric, StatusBadge, FreshnessLabel } from "../../components/data/display";
import { DataTable, Pagination } from "../../components/data/table";
import type { Column } from "../../components/data/table";
import { Button } from "../../components/ui/button";
import { Input, Select, Textarea } from "../../components/ui/field";
import { Dialog, ConfirmDialog } from "../../components/ui/dialog";
import { EmptyState, InlineAlert } from "../../components/ui/feedback";
import { useToast } from "../../components/ui/toast";
import { isTimeRangeId } from "../../lib/format";
import { readonlyReason, usePermissions } from "../../hooks/permissions";
import type { GenerationTask } from "../../types";

const STATES = ["submitted", "running", "succeeded", "failed", "expired", "cancelled"];
const KINDS = [
  { id: "image", label: "图片" },
  { id: "video", label: "视频" },
];

export default function GenerationsPage() {
  const [params, setParams] = useSearchParams();
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const { toast } = useToast();
  const permissions = usePermissions();
  const writeBlocked = readonlyReason(permissions);

  const kind = params.get("kind") ?? "";
  const state = params.get("state") ?? "";
  const model = params.get("model") ?? "";
  const providerId = params.get("provider_id") ?? "";
  const rangeParam = params.get("range") ?? "24h";
  const range = isTimeRangeId(rangeParam) ? rangeParam : "24h";
  const page = Math.max(1, Number(params.get("page") ?? 1));
  const pageSize = Math.max(10, Math.min(100, Number(params.get("page_size") ?? 24)));
  const view = params.get("view") === "list" ? "list" : "gallery";
  const [createOpen, setCreateOpen] = useState(false);
  const [target, setTarget] = useState<GenerationTask | null>(null);
  const [action, setAction] = useState<"retry" | "cancel" | null>(null);

  const tasksQuery = useLiveQuery(
    {
      queryKey: queryKeys.generations({ kind, state, model, providerId, range, page, pageSize }),
      queryFn: () =>
        api.getGenerationTasks({
          kind,
          state,
          model,
          provider_id: providerId,
          range,
          limit: pageSize,
          offset: (page - 1) * pageSize,
        }),
    },
    10_000,
  );
  const statsQuery = useLiveQuery(
    { queryKey: [...queryKeys.generationStats, range], queryFn: () => api.getGenerationStats(range) },
    30_000,
  );
  const workbenchQuery = useQuery({
    queryKey: queryKeys.workbench,
    queryFn: () => api.getWorkbench(),
    staleTime: 60_000,
  });
  const modelsQuery = useQuery({
    queryKey: queryKeys.mediaModels,
    queryFn: () => api.getMediaModels(),
    staleTime: 120_000,
  });

  const tasks = tasksQuery.data?.items ?? [];
  const total = tasksQuery.data?.total ?? 0;
  const stats = statsQuery.data;
  const providers = workbenchQuery.data?.channels ?? [];

  function update(patch: Record<string, string | null>) {
    const next = new URLSearchParams(params);
    for (const [key, value] of Object.entries(patch)) {
      if (!value) next.delete(key);
      else next.set(key, value);
    }
    setParams(next, { replace: true });
  }

  const actionMutation = useMutation({
    mutationFn: async (input: { task: GenerationTask; action: "retry" | "cancel" }) =>
      input.action === "retry"
        ? api.retryGenerationTask(input.task.id)
        : api.cancelGenerationTask(input.task.id),
    onSuccess: async (_result, variables) => {
      toast({
        tone: "success",
        title: variables.action === "retry" ? "已创建新的重试任务" : "任务已取消",
        description:
          variables.action === "retry"
            ? "重试会创建新任务，可能产生新的上游费用。"
            : "上游支持取消时任务会停止；否则只停止跟踪。",
      });
      setAction(null);
      setTarget(null);
      await queryClient.invalidateQueries({ queryKey: ["generations"] });
      await queryClient.invalidateQueries({ queryKey: queryKeys.generationStats });
    },
    onError: (error) =>
      toast({ tone: "error", title: "操作失败", description: error instanceof Error ? error.message : "未知错误" }),
  });

  const refreshMutation = useMutation({
    mutationFn: (task: GenerationTask) => api.refreshGenerationTask(task.id),
    onSuccess: async () => {
      toast({ tone: "success", title: "已向上游查询任务" });
      await queryClient.invalidateQueries({ queryKey: ["generations"] });
      await queryClient.invalidateQueries({ queryKey: queryKeys.generationStats });
    },
    onError: (error) =>
      toast({ tone: "error", title: "查询失败", description: error instanceof Error ? error.message : "未知错误" }),
  });

  const columns: Column<GenerationTask>[] = [
    {
      id: "model",
      header: "任务",
      cell: (task) => (
        <div className="min-w-0">
          <Link to={`/generations/${task.id}`} className="block max-w-[320px] truncate font-medium text-ink hover:text-brand">
            {task.prompt || task.id}
          </Link>
          <p className="mono truncate text-[12px] text-ink-3">{task.id}</p>
        </div>
      ),
    },
    { id: "kind", header: "类型", cell: (task) => task.kind },
    { id: "state", header: "状态", cell: (task) => <StatusBadge status={taskState(task.state)} /> },
    { id: "provider", header: "渠道", cell: (task) => task.provider_name || task.provider_id },
    {
      id: "cost",
      header: "费用",
      align: "right",
      cell: (task) =>
        task.cost_known ? <span className="mono">{formatMoney(task.cost_usd)}</span> : <span className="text-warn">未定价</span>,
    },
    {
      id: "created",
      header: "创建",
      cell: (task) => <span className="mono text-[12px] text-ink-3">{formatAgo(task.created_at)}</span>,
    },
    {
      id: "actions",
      header: <span className="sr-only">操作</span>,
      align: "right",
      cell: (task) => (
        <div className="flex justify-end gap-2" onClick={(event) => event.stopPropagation()}>
          {task.state === "expired" ? (
            <button
              type="button"
              className="text-[12px] text-brand hover:underline"
              disabled={refreshMutation.isPending}
              onClick={() => refreshMutation.mutate(task)}
            >
              查询上游
            </button>
          ) : task.state === "running" || task.state === "submitted" ? (
            task.upstream.cancel_path ? (
              <button
                type="button"
                disabled={!permissions.canWrite}
                title={writeBlocked}
                className="text-[12px] text-ink-2 hover:text-warn disabled:cursor-not-allowed disabled:opacity-45"
                onClick={() => {
                  setTarget(task);
                  setAction("cancel");
                }}
              >
                取消
              </button>
            ) : (
              <span className="text-[12px] text-ink-3" title="上游未声明取消接口">
                不可取消
              </span>
            )
          ) : (
            <button
              type="button"
              disabled={!permissions.canWrite}
              title={writeBlocked}
              className="text-[12px] text-ink-2 hover:text-brand disabled:cursor-not-allowed disabled:opacity-45"
              onClick={() => {
                setTarget(task);
                setAction("retry");
              }}
            >
              重试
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
        title="生成任务"
        description="同步与异步任务同一套实体：状态、轮询、产物与费用都在这里查看。失败重试会创建新任务。"
        breadcrumbs={[{ label: "系统管理", to: "/cache" }, { label: "生成任务" }]}
        meta={<FreshnessLabel updatedAt={tasksQuery.dataUpdatedAt} refreshing={tasksQuery.isFetching} />}
        actions={
          <>
            <Button
              size="sm"
              icon={view === "gallery" ? <List className="h-3.5 w-3.5" /> : <LayoutGrid className="h-3.5 w-3.5" />}
              onClick={() => update({ view: view === "gallery" ? "list" : "gallery" })}
            >
              {view === "gallery" ? "列表视图" : "画廊视图"}
            </Button>
            <Button
              size="sm"
              icon={<RefreshCw className={`h-3.5 w-3.5 ${tasksQuery.isFetching ? "animate-spin" : ""}`} />}
              onClick={() => void tasksQuery.refetch()}
            >
              刷新
            </Button>
            <Button
              size="sm"
              variant="primary"
              disabled={!permissions.canWrite}
              title={writeBlocked}
              icon={<Plus className="h-3.5 w-3.5" />}
              onClick={() => setCreateOpen(true)}
            >
              新建任务
            </Button>
          </>
        }
      />

      {!permissions.canWrite && (
        <InlineAlert tone="warn" title="只读令牌">
          {writeBlocked}。可以查看任务与产物，但不能新建、重试或取消任务。
        </InlineAlert>
      )}

      <div className="grid gap-4 sm:grid-cols-2 xl:grid-cols-4">
        <Metric label="图片任务" value={stats?.images ?? "—"} hint={<span>{stats?.videos ?? 0} 个视频任务</span>} />
        <Metric label="运行中" value={stats?.running ?? "—"} tone={stats?.running ? "info" : undefined} />
        <Metric
          label="成功率"
          value={stats ? formatPercent(stats.success_rate) : "—"}
          tone={stats && stats.success_rate < 80 ? "warn" : "ok"}
          hint={<span>{stats?.succeeded ?? 0} 成功 · {stats?.failed ?? 0} 失败</span>}
        />
        <Metric label="累计费用" value={stats ? formatMoney(stats.cost_usd) : "—"} hint={<span>未知价格不计入</span>} />
      </div>

      <p className="text-[12px] text-ink-3">
        以上统计按当前时间范围汇总；类型、状态、模型、渠道筛选只影响下方列表，不改变这些数字。
      </p>

      <FilterBar actions={<Button size="sm" variant="ghost" onClick={() => setParams(new URLSearchParams(), { replace: true })}>清除筛选</Button>}>
        <Select aria-label="任务类型" value={kind} onChange={(event) => update({ kind: event.target.value || null })} className="w-auto min-w-[120px]">
          <option value="">全部类型</option>
          {KINDS.map((item) => (
            <option key={item.id} value={item.id}>
              {item.label}
            </option>
          ))}
        </Select>
        <Select aria-label="任务状态" value={state} onChange={(event) => update({ state: event.target.value || null })} className="w-auto min-w-[130px]">
          <option value="">全部状态</option>
          {STATES.map((id) => (
            <option key={id} value={id}>
              {taskState(id as GenerationTask["state"]).label}
            </option>
          ))}
        </Select>
        <Select aria-label="生成模型" value={model} onChange={(event) => update({ model: event.target.value || null })} className="w-auto min-w-[160px]">
          <option value="">全部模型</option>
          {(modelsQuery.data?.items ?? []).map((item) => (
            <option key={`${item.provider_id}-${item.model}`} value={item.model}>
              {item.model} · {item.provider_name}
            </option>
          ))}
        </Select>
        <Select aria-label="渠道筛选" value={providerId} onChange={(event) => update({ provider_id: event.target.value || null, page: "1" })} className="w-auto min-w-[150px]">
          <option value="">全部渠道</option>
          {providers.map((provider) => (
            <option key={provider.provider_id} value={provider.provider_id}>
              {provider.provider_name}
            </option>
          ))}
        </Select>
        <TimeRangePicker value={range} onChange={(value) => update({ range: value, page: "1" })} />
      </FilterBar>

      {view === "gallery" ? (
        tasks.length === 0 && !tasksQuery.isPending ? (
          <EmptyState
            title="还没有生成任务"
            description="创建图片或视频任务后，产物与状态会显示在这里。"
            action={
              <Button
                size="sm"
                disabled={!permissions.canWrite}
                title={writeBlocked}
                onClick={() => setCreateOpen(true)}
              >
                新建任务
              </Button>
            }
          />
        ) : (
          <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3 xl:grid-cols-4">
            {tasks.map((task) => (
              <Link
                key={task.id}
                to={`/generations/${task.id}`}
                className="overflow-hidden rounded-[var(--radius-panel)] border border-line bg-surface transition-colors hover:border-line-2"
              >
                <div className="flex aspect-video items-center justify-center bg-surface-2">
                  {task.artifacts[0] ? (
                    task.artifacts[0].type.startsWith("image") ? (
                      <img src={task.artifacts[0].url} alt={task.prompt} className="h-full w-full object-cover" />
                    ) : (
                      <video src={task.artifacts[0].url} className="h-full w-full object-cover" muted />
                    )
                  ) : (
                    <ImageIcon className="h-6 w-6 text-ink-3" />
                  )}
                </div>
                <div className="space-y-1.5 p-3">
                  <div className="flex items-center justify-between gap-2">
                    <StatusBadge status={taskState(task.state)} />
                    <span className="mono text-[12px] text-ink-3">{formatAgo(task.created_at)}</span>
                  </div>
                  <p className="truncate text-[12px] text-ink-2">{task.prompt || task.id}</p>
                  <p className="mono truncate text-[12px] text-ink-3">
                    {task.model} · {task.provider_name}
                  </p>
                </div>
              </Link>
            ))}
          </div>
        )
      ) : (
        <section className="overflow-hidden rounded-[var(--radius-panel)] border border-line bg-surface">
          <DataTable
            columns={columns}
            rows={tasks}
            rowKey={(task) => task.id}
            loading={tasksQuery.isPending}
            error={tasksQuery.error}
            onRetry={() => void tasksQuery.refetch()}
            onRowClick={(task) => navigate(`/generations/${task.id}`)}
            empty={<EmptyState title="没有匹配的生成任务" filtered />}
            renderMobileRow={(task) => (
              <div className="flex items-start justify-between gap-3">
                <div className="min-w-0">
                  <p className="truncate text-[13px] font-medium text-ink">{task.model}</p>
                  <p className="truncate text-[12px] text-ink-2">{task.prompt || task.id}</p>
                  <p className="mono text-[12px] text-ink-3">{formatAgo(task.created_at)}</p>
                </div>
                <StatusBadge status={taskState(task.state)} />
              </div>
            )}
          />
        </section>
      )}

      <Pagination
        page={page}
        pageSize={pageSize}
        total={total}
        onPageChange={(next) => update({ page: String(next) })}
        onPageSizeChange={(next) => update({ page_size: String(next), page: "1" })}
      />

      <CreateGenerationDialog
        open={createOpen}
        onOpenChange={setCreateOpen}
        models={(modelsQuery.data?.items ?? []).filter((item) => !kind || item.kind === kind)}
        onCreated={async () => {
          await queryClient.invalidateQueries({ queryKey: ["generations"] });
          await queryClient.invalidateQueries({ queryKey: queryKeys.generationStats });
          toast({ tone: "success", title: "生成任务已提交", description: "任务页会自动轮询进度与产物。" });
        }}
      />

      <ConfirmDialog
        open={Boolean(target && action)}
        onOpenChange={(open) => {
          if (!open) {
            setTarget(null);
            setAction(null);
          }
        }}
        title={action === "retry" ? "重试生成任务" : "取消生成任务"}
        message={
          action === "retry"
            ? "重试会创建一个新任务，并可能产生新的上游费用。原任务记录保留。"
            : "取消会请求上游停止任务；上游不支持取消时只停止跟踪。"
        }
        impact={action === "retry" ? ["按件计费的任务会再次计费", "新任务有独立的跟踪与产物"] : ["已产生的费用不会退回", "任务状态会变为已取消或停止跟踪"]}
        tone={action === "retry" ? "warn" : "warn"}
        confirmLabel={action === "retry" ? "创建重试任务" : "确认取消"}
        loading={actionMutation.isPending}
        onConfirm={() => {
          if (target && action) actionMutation.mutate({ task: target, action });
        }}
      />
    </div>
  );
}

function CreateGenerationDialog({
  open,
  onOpenChange,
  models,
  onCreated,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  models: { model: string; kind: string; provider_name: string }[];
  onCreated: () => Promise<void>;
}) {
  const { toast } = useToast();
  const [kind, setKind] = useState<"image" | "video">("image");
  const [model, setModel] = useState("");
  const [prompt, setPrompt] = useState("");
  const [count, setCount] = useState("1");
  const [size, setSize] = useState("");
  const [duration, setDuration] = useState("5");
  const [submitting, setSubmitting] = useState(false);

  const options = useMemo(() => models.filter((item) => item.kind === kind), [kind, models]);

  useEffect(() => {
    if (!model && options[0]) setModel(options[0].model);
  }, [model, options]);

  return (
    <Dialog
      open={open}
      onOpenChange={onOpenChange}
      title="新建生成任务"
      description="任务按件或按秒计费；提交后进入状态机跟踪。"
      footer={
        <>
          <Button onClick={() => onOpenChange(false)}>取消</Button>
          <Button
            variant="primary"
            loading={submitting}
            disabled={!prompt.trim() || !model}
            onClick={async () => {
              setSubmitting(true);
              try {
                await api.submitGenerationTask({
                  kind,
                  model,
                  prompt,
                  count: Number(count) || 1,
                  size: size || undefined,
                  duration_seconds: kind === "video" ? Number(duration) || undefined : undefined,
                });
                await onCreated();
                onOpenChange(false);
                setPrompt("");
              } catch (error) {
                toast({ tone: "error", title: "提交失败", description: error instanceof Error ? error.message : "未知错误" });
              } finally {
                setSubmitting(false);
              }
            }}
          >
            提交任务
          </Button>
        </>
      }
    >
      <div className="space-y-3">
        <div className="grid grid-cols-2 gap-2">
          {KINDS.map((item) => (
            <button
              key={item.id}
              type="button"
              onClick={() => {
                setKind(item.id as "image" | "video");
                setModel("");
              }}
              className={`rounded-[var(--radius-control)] border px-3 py-2 text-[13px] ${
                kind === item.id ? "border-brand bg-brand/10 text-brand" : "border-line text-ink-2"
              }`}
            >
              {item.label}
            </button>
          ))}
        </div>
        <label className="block text-[12px] text-ink-2">
          模型
          <Select value={model} onChange={(event) => setModel(event.target.value)} className="mt-1">
            {options.map((item) => (
              <option key={`${item.provider_name}-${item.model}`} value={item.model}>
                {item.model} · {item.provider_name}
              </option>
            ))}
          </Select>
        </label>
        <label className="block text-[12px] text-ink-2">
          提示词
          <Textarea value={prompt} onChange={(event) => setPrompt(event.target.value)} rows={4} className="mt-1" />
        </label>
        <div className="grid grid-cols-2 gap-2">
          <label className="block text-[12px] text-ink-2">
            数量
            <Input value={count} onChange={(event) => setCount(event.target.value)} inputMode="numeric" className="mt-1" />
          </label>
          {kind === "video" ? (
            <label className="block text-[12px] text-ink-2">
              时长（秒）
              <Input value={duration} onChange={(event) => setDuration(event.target.value)} inputMode="numeric" className="mt-1" />
            </label>
          ) : (
            <label className="block text-[12px] text-ink-2">
              尺寸
              <Input value={size} onChange={(event) => setSize(event.target.value)} placeholder="1024x1024" className="mt-1" />
            </label>
          )}
        </div>
      </div>
    </Dialog>
  );
}
