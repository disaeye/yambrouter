import { useEffect, useMemo, useRef, useState } from "react";
import { Link, useBlocker, useNavigate, useParams, useSearchParams } from "react-router-dom";
import { useForm } from "react-hook-form";
import { zodResolver } from "@hookform/resolvers/zod";
import { z } from "zod";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ArrowDown, ArrowLeft, ArrowUp, FlaskConical, Plus, Trash2 } from "lucide-react";
import { api } from "../../lib/api";
import { queryKeys } from "../../lib/query";
import { providerStatus } from "../../lib/status";
import { PageHeader } from "../../components/data/page";
import { FormField, FormSection, Input, Select } from "../../components/ui/field";
import { Checkbox } from "../../components/ui/field";
import { Button } from "../../components/ui/button";
import { ConfirmDialog } from "../../components/ui/dialog";
import { InlineAlert, Skeleton } from "../../components/ui/feedback";
import { StatusBadge } from "../../components/data/display";
import { useToast } from "../../components/ui/toast";
import { readonlyReason, usePermissions } from "../../hooks/permissions";
import { DirtyFormGuard } from "../../components/forms/dirty-form-guard";
import type { DraftSimulateResult, Provider, RouteRule } from "../../types";

const KINDS = [
  { id: "chat", label: "对话" },
  { id: "embedding", label: "向量" },
  { id: "image", label: "图片" },
  { id: "video", label: "视频" },
];

export const routeSchema = z.object({
  name: z.string().trim().min(1, "规则名称不能为空"),
  pattern: z.string().trim().min(1, "匹配表达式不能为空"),
  target_model: z.string(),
  session_sticky: z.boolean(),
  strategy: z.string().optional(),
  request_kinds: z.array(z.string()),
});

type FormValues = z.infer<typeof routeSchema>;

export default function RouteEditorPage() {
  const { routeId = "new" } = useParams();
  const editing = routeId !== "new";
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const { toast } = useToast();
  const permissions = usePermissions();
  const writeBlocked = readonlyReason(permissions);

  const [targets, setTargets] = useState<string[]>([]);
  const [params, setParams] = useSearchParams();
  const simModel = params.get("sim_model") ?? "";
  const simKind = params.get("sim_kind") ?? "chat";
  const simSession = params.get("sim_session") ?? "";
  const [simulation, setSimulation] = useState<DraftSimulateResult | null>(null);
  const [simulating, setSimulating] = useState(false);
  const [conflict, setConflict] = useState<string | null>(null);
  const lastSimulation = useRef("");

  const setSimParam = (key: "sim_model" | "sim_kind" | "sim_session", value: string) => {
    const next = new URLSearchParams(params);
    if (value) next.set(key, value);
    else next.delete(key);
    setParams(next, { replace: true });
  };

  const routesQuery = useQuery({ queryKey: queryKeys.routes, queryFn: () => api.getRoutes() });
  const providersQuery = useQuery({ queryKey: queryKeys.providers, queryFn: () => api.getProviders() });

  const providers = useMemo(() => {
    const raw = providersQuery.data;
    return Array.isArray(raw) ? raw : (raw?.items ?? []);
  }, [providersQuery.data]);

  const route = useMemo(
    () => (routesQuery.data ?? []).find((item) => item.id === routeId),
    [routeId, routesQuery.data],
  );

  const form = useForm<FormValues>({
    resolver: zodResolver(routeSchema),
    defaultValues: {
      name: "",
      pattern: "",
      target_model: "",
      session_sticky: false,
      strategy: "weight",
      request_kinds: [],
    },
    mode: "onBlur",
  });
  const { register, handleSubmit, reset, watch, setValue, formState } = form;
  const requestKinds = watch("request_kinds");
  const sticky = watch("session_sticky");

  useEffect(() => {
    if (!route) return;
    reset({
      name: route.name,
      pattern: route.pattern,
      target_model: route.target_model ?? "",
      session_sticky: route.session_sticky,
      strategy: route.strategy || "weight",
      request_kinds: route.request_kinds ?? [],
    });
    setTargets(route.target_provider_ids);
    if (!params.get("sim_model")) {
      const next = new URLSearchParams(params);
      next.set("sim_model", route.target_model || route.pattern.replace(/\*/g, ""));
      setParams(next, { replace: true });
    }
  }, [reset, route, params, setParams]);

  const values = watch();
  const changes = useMemo(() => {
    const list: string[] = [];
    if (!editing) {
      if (values.name?.trim() || values.pattern?.trim() || targets.length > 0) list.push("新规则内容");
      return list;
    }
    if (!route) return list;
    if (values.name !== route.name) list.push("名称");
    if (values.pattern !== route.pattern) list.push("匹配表达式");
    if ((values.target_model ?? "") !== (route.target_model ?? "")) list.push("重写模型");
    if ((values.strategy || "weight") !== (route.strategy || "weight")) list.push("调度策略");
    if (values.session_sticky !== route.session_sticky) list.push("会话粘性");
    const currentKinds = [...(values.request_kinds ?? [])].sort().join(",");
    const savedKinds = [...(route.request_kinds ?? [])].sort().join(",");
    if (currentKinds !== savedKinds) list.push("请求类型");
    if (targets.join(",") !== route.target_provider_ids.join(",")) list.push("目标渠道顺序");
    return list;
  }, [editing, route, targets, values]);

  const dirty = changes.length > 0;
  // Simulation inputs are mirrored into the URL. A query-only change must not
  // trip the unsaved-changes blocker, or every keystroke in the simulation
  // field would open a leave-confirmation dialog.
  const blocker = useBlocker(
    ({ currentLocation, nextLocation }) =>
      dirty && nextLocation.pathname !== currentLocation.pathname,
  );

  const discardChanges = () => {
    reset({
      name: route?.name ?? "",
      pattern: route?.pattern ?? "",
      target_model: route?.target_model ?? "",
      session_sticky: route?.session_sticky ?? false,
      strategy: route?.strategy || "weight",
      request_kinds: route?.request_kinds ?? [],
    });
    setTargets(route?.target_provider_ids ?? []);
    setSimulation(null);
    lastSimulation.current = "";
  };

  const providerById = useMemo(() => {
    const map = new Map<string, Provider>();
    for (const provider of providers) map.set(provider.id, provider);
    return map;
  }, [providers]);

  const buildDraftRules = (values: FormValues): RouteRule[] => {
    const draft: RouteRule = {
      id: editing ? routeId : "draft",
      name: values.name || "草稿规则",
      pattern: values.pattern,
      target_model: values.target_model || undefined,
      target_provider_ids: targets,
      session_sticky: values.session_sticky,
      strategy: values.strategy && values.strategy !== "weight" ? values.strategy : undefined,
      request_kinds: values.request_kinds,
    };
    const others = (routesQuery.data ?? []).filter((item) => item.id !== routeId);
    return editing ? [draft, ...others] : [draft, ...others];
  };

  const runSimulation = async () => {
    const values = form.getValues();
    if (!simModel.trim()) {
      toast({ tone: "error", title: "请填写要模拟的模型" });
      return;
    }
    setSimulating(true);
    try {
      const result = await api.simulateDraft({
        model: simModel.trim(),
        kind: simKind,
        session_id: simSession.trim() || undefined,
        rules: buildDraftRules(values),
      });
      setSimulation(result);
    } catch (error) {
      toast({
        tone: "error",
        title: "模拟失败",
        description: error instanceof Error ? error.message : "未知错误",
      });
    } finally {
      setSimulating(false);
    }
  };

  const saveMutation = useMutation({
    mutationFn: (values: FormValues) =>
      api.saveRoute({
        ...(editing ? { id: routeId } : {}),
        name: values.name,
        pattern: values.pattern,
        target_model: values.target_model || undefined,
        target_provider_ids: targets,
        session_sticky: values.session_sticky,
        strategy: values.strategy && values.strategy !== "weight" ? values.strategy : "",
        request_kinds: values.request_kinds,
        expected_updated_at: route?.updated_at,
      }),
    onSuccess: async (saved) => {
      toast({ tone: "success", title: editing ? "路由规则已保存" : "路由规则已创建" });
      await queryClient.invalidateQueries({ queryKey: queryKeys.routes });
      navigate(`/routes/${saved.id ?? routeId}`);
    },
    onError: (error) => {
      const message = error instanceof Error ? error.message : "未知错误";
      if (message.includes("conflict") || message.includes("修改")) setConflict(message);
      else toast({ tone: "error", title: "保存失败", description: message });
    },
  });

  const onSubmit = handleSubmit((values) => saveMutation.mutate(values));

  const simulationKey = `${simModel}|${simKind}|${simSession}|${routeId}|${routesQuery.dataUpdatedAt}`;
  useEffect(() => {
    if (!simModel.trim() || !routesQuery.isSuccess) return;
    if (lastSimulation.current === simulationKey) return;
    lastSimulation.current = simulationKey;
    void runSimulation();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [simulationKey, routesQuery.isSuccess]);

  const availableProviders = providers.filter((provider) => !targets.includes(provider.id));
  const selectedProviders = targets.map((id) => providerById.get(id)).filter((provider): provider is Provider => Boolean(provider));

  if (editing && routesQuery.isPending) return <Skeleton className="h-96" />;

  return (
    <div className="space-y-4 pb-24">
      <DirtyFormGuard dirty={dirty} />
      <PageHeader
        title={editing ? `编辑规则 · ${route?.name ?? routeId}` : "新建路由规则"}
        breadcrumbs={[
          { label: "路由规则", to: "/routes" },
          ...(editing ? [{ label: route?.name ?? routeId, to: `/routes/${routeId}` }] : []),
          { label: editing ? "编辑" : "新建" },
        ]}
        description="先编辑匹配条件与目标渠道，再用草稿模拟验证命中、排除原因和最终选择。"
        actions={
          <>
            <Link
              to="/routes"
              className="inline-flex h-8 items-center gap-1.5 rounded-[var(--radius-control)] border border-line bg-surface px-3 text-[12px] text-ink-2 hover:text-ink"
            >
              <ArrowLeft className="h-3.5 w-3.5" />
              返回列表
            </Link>
            <Button
              variant="primary"
              size="sm"
              loading={saveMutation.isPending}
              disabled={!permissions.canWrite}
              title={writeBlocked}
              onClick={() => void onSubmit()}
            >
              保存规则
            </Button>
          </>
        }
      />

      {!permissions.canWrite && (
        <InlineAlert tone="warn" title="只读令牌">
          {writeBlocked}。可以编辑草稿并运行模拟，但不能保存规则。
        </InlineAlert>
      )}

      {conflict && (
        <InlineAlert tone="danger" title="规则已被其他操作修改">
          {conflict} 请重新加载后再保存。
        </InlineAlert>
      )}

      <div className="grid gap-4 xl:grid-cols-[minmax(0,1fr)_400px]">
        <form onSubmit={onSubmit} className="space-y-4">
          <FormSection title="匹配条件">
            <div className="grid gap-4 sm:grid-cols-2">
              <FormField label="规则名称" required error={formState.errors.name?.message}>
                <Input {...register("name")} placeholder="如 Claude 长上下文" />
              </FormField>
              <FormField label="匹配表达式" required error={formState.errors.pattern?.message} hint="支持通配符，例如 claude-3-7-*">
                <Input {...register("pattern")} placeholder="claude-3-7-*" className="mono" />
              </FormField>
              <FormField label="重写模型名" hint="留空表示保持客户端模型名">
                <Input {...register("target_model")} className="mono" />
              </FormField>
              <FormField label="调度策略" hint="规则内多渠道的排序与优选方式">
                <Select {...register("strategy")}>
                  <option value="weight">默认主备顺序 / 权重</option>
                  <option value="plan_first">套餐窗口优先（先消耗包月余量）</option>
                  <option value="latency">最低延迟优先</option>
                  <option value="cost">最低成本优先</option>
                </Select>
              </FormField>
              <FormField label="会话粘性" hint="开启后同一 Session ID 优先复用上次成功的渠道">
                <label className="flex h-9 items-center gap-2 text-[13px] text-ink-2">
                  <input
                    type="checkbox"
                    checked={sticky}
                    onChange={(event) => setValue("session_sticky", event.target.checked, { shouldDirty: true })}
                    className="h-3.5 w-3.5 accent-[var(--brand)]"
                  />
                  保持会话粘性
                </label>
              </FormField>
            </div>

            <div>
              <p className="mb-2 text-[12px] font-medium text-ink-2">请求类型</p>
              <div className="flex flex-wrap gap-3">
                {KINDS.map((kind) => (
                  <Checkbox
                    key={kind.id}
                    checked={requestKinds.includes(kind.id)}
                    onCheckedChange={(checked) =>
                      setValue(
                        "request_kinds",
                        checked ? [...requestKinds, kind.id] : requestKinds.filter((item) => item !== kind.id),
                        { shouldDirty: true },
                      )
                    }
                    label={kind.label}
                  />
                ))}
              </div>
              <p className="mt-1 text-[12px] text-ink-3">不选择表示对全部请求类型生效。</p>
            </div>
          </FormSection>

          <FormSection title="目标渠道" description="按顺序形成主备链；同一优先级内仍按渠道权重分流。">
            {selectedProviders.length === 0 ? (
              <p className="text-[12px] text-ink-3">未选择目标渠道时，按全局优先级与权重选择。</p>
            ) : (
              <ol className="space-y-2">
                {selectedProviders.map((provider, index) => (
                  <li key={provider.id} className="flex items-center gap-2 rounded-[var(--radius-panel)] border border-line bg-surface-2/50 px-3 py-2">
                    <span className="mono flex h-5 w-5 items-center justify-center rounded-full bg-brand text-[11px] text-on-brand">
                      {index + 1}
                    </span>
                    <div className="min-w-0 flex-1">
                      <p className="truncate text-[13px] text-ink">{provider.name}</p>
                      <p className="text-[11px] text-ink-3">
                        P{provider.priority} · 权重 {provider.weight} · {providerStatus(provider.status).label}
                      </p>
                    </div>
                    <button
                      type="button"
                      aria-label={`上移 ${provider.name}`}
                      disabled={index === 0}
                      onClick={() =>
                        setTargets((current) => {
                          const next = [...current];
                          [next[index - 1], next[index]] = [next[index], next[index - 1]];
                          return next;
                        })
                      }
                      className="text-ink-3 hover:text-ink disabled:opacity-30"
                    >
                      <ArrowUp className="h-3.5 w-3.5" />
                    </button>
                    <button
                      type="button"
                      aria-label={`下移 ${provider.name}`}
                      disabled={index === targets.length - 1}
                      onClick={() =>
                        setTargets((current) => {
                          const next = [...current];
                          [next[index], next[index + 1]] = [next[index + 1], next[index]];
                          return next;
                        })
                      }
                      className="text-ink-3 hover:text-ink disabled:opacity-30"
                    >
                      <ArrowDown className="h-3.5 w-3.5" />
                    </button>
                    <button
                      type="button"
                      aria-label={`移除 ${provider.name}`}
                      onClick={() => setTargets((current) => current.filter((id) => id !== provider.id))}
                      className="text-ink-3 hover:text-danger"
                    >
                      <Trash2 className="h-3.5 w-3.5" />
                    </button>
                  </li>
                ))}
              </ol>
            )}

            {availableProviders.length > 0 && (
              <div className="flex flex-wrap gap-2">
                {availableProviders.map((provider) => (
                  <button
                    key={provider.id}
                    type="button"
                    onClick={() => setTargets((current) => [...current, provider.id])}
                    className="inline-flex items-center gap-1 rounded-full border border-line bg-surface px-2.5 py-1 text-[12px] text-ink-2 hover:border-line-2 hover:text-ink"
                  >
                    <Plus className="h-3 w-3" />
                    {provider.name}
                    {provider.status !== "active" && <span className="text-warn">（{providerStatus(provider.status).label}）</span>}
                  </button>
                ))}
              </div>
            )}
          </FormSection>
        </form>

        <aside className="space-y-4">
          <FormSection title="草稿模拟" description="模拟使用当前编辑内容，不会写入配置。">
            <FormField label="模型" required>
              <Input value={simModel} onChange={(event) => setSimParam("sim_model", event.target.value)} placeholder="claude-3-7-sonnet" className="mono" />
            </FormField>
            <FormField label="请求类型">
              <Select value={simKind} onChange={(event) => setSimParam("sim_kind", event.target.value)}>
                {KINDS.map((kind) => (
                  <option key={kind.id} value={kind.id}>
                    {kind.label}
                  </option>
                ))}
              </Select>
            </FormField>
            <FormField label="Session ID" hint="留空表示不启用会话粘性">
              <Input value={simSession} onChange={(event) => setSimParam("sim_session", event.target.value)} className="mono" />
            </FormField>
            <Button
              size="sm"
              variant="primary"
              loading={simulating}
              icon={<FlaskConical className="h-3.5 w-3.5" />}
              className="scroll-mb-24"
              onClick={() => void runSimulation()}
            >
              运行模拟
            </Button>

            {simulation && (
              <div className="space-y-3 border-t border-line pt-3">
                <div className="text-[12px] text-ink-2">
                  <p>
                    命中规则：
                    <span className="ml-1 text-ink">{simulation.matched_rule?.name ?? "无（按默认路由）"}</span>
                  </p>
                  <p>
                    解析模型：<span className="mono">{simulation.model_resolved}</span>
                  </p>
                  {simulation.from_session_affinity && <p className="text-info">使用了会话亲和绑定</p>}
                </div>

                <div>
                  <p className="mb-1.5 text-[12px] font-medium text-ink-2">候选渠道</p>
                  {simulation.candidates.length === 0 ? (
                    <p className="text-[12px] text-warn">没有可用候选。</p>
                  ) : (
                    <ul className="space-y-1.5">
                      {simulation.candidates.map((candidate) => (
                        <li
                          key={candidate.id}
                          className={`rounded-[var(--radius-panel)] border px-2.5 py-1.5 text-[12px] ${
                            candidate.selected ? "border-ok/40 bg-ok/5" : "border-line bg-surface-2/40"
                          }`}
                        >
                          <div className="flex items-center justify-between gap-2">
                            <span className="truncate text-ink">{candidate.name}</span>
                            {candidate.selected && <StatusBadge status={{ label: "最终选择", tone: "ok" }} />}
                          </div>
                          <p className="text-ink-3">
                            P{candidate.priority} · 权重 {candidate.weight}
                            {candidate.protocol ? ` · ${candidate.protocol}` : ""}
                          </p>
                        </li>
                      ))}
                    </ul>
                  )}
                </div>

                {simulation.exclusions.length > 0 && (
                  <div>
                    <p className="mb-1.5 text-[12px] font-medium text-ink-2">排除原因</p>
                    <ul className="space-y-1 text-[12px] text-ink-2">
                      {simulation.exclusions.map((exclusion) => (
                        <li key={exclusion.provider_id}>
                          {exclusion.provider_name}：{exclusion.reason}
                        </li>
                      ))}
                    </ul>
                  </div>
                )}
              </div>
            )}
          </FormSection>

          <FormSection title="草稿差异" description="当前编辑与已保存配置的差异。">
            {changes.length === 0 ? (
              <p className="text-[12px] text-ink-3">与已保存配置一致。</p>
            ) : (
              <ul className="space-y-1 text-[12px] text-ink-2">
                {changes.map((change) => (
                  <li key={change} className="flex items-center gap-1.5">
                    <span className="h-1.5 w-1.5 rounded-full bg-warn" aria-hidden />
                    {change}
                  </li>
                ))}
              </ul>
            )}
            {editing && route && (
              <div className="space-y-1 border-t border-line pt-2 text-[12px] text-ink-3">
                <p>已保存目标：{route.target_provider_ids.length > 0 ? route.target_provider_ids.map((id) => providerById.get(id)?.name ?? id).join(" → ") : "按全局优先级"}</p>
                <p>当前目标：{targets.length > 0 ? targets.map((id) => providerById.get(id)?.name ?? id).join(" → ") : "按全局优先级"}</p>
              </div>
            )}
          </FormSection>
        </aside>
      </div>

      <div className="sticky bottom-0 z-10 -mx-4 border-t border-line bg-canvas/95 px-4 py-3 backdrop-blur lg:-mx-6">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <p className="text-[12px] text-ink-2">
            {dirty ? `未保存的修改：${changes.join("、")}` : "没有未保存的修改"}
          </p>
          <div className="flex items-center gap-2">
            <Button onClick={discardChanges} disabled={!dirty}>
              放弃修改
            </Button>
            <Button
              variant="primary"
              loading={saveMutation.isPending}
              disabled={!dirty || !permissions.canWrite}
              title={writeBlocked}
              onClick={() => void onSubmit()}
            >
              保存规则
            </Button>
          </div>
        </div>
      </div>

      <ConfirmDialog
        open={blocker.state === "blocked"}
        onOpenChange={(open) => {
          if (!open) blocker.reset?.();
        }}
        title="离开未保存的规则"
        message="当前修改还没有保存，离开会丢失。"
        tone="warn"
        confirmLabel="离开页面"
        onConfirm={() => blocker.proceed?.()}
      />
    </div>
  );
}
