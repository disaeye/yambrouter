import { useEffect, useMemo, useState } from "react";
import { Link, useBlocker, useNavigate, useParams, useSearchParams } from "react-router-dom";
import { useForm } from "react-hook-form";
import { zodResolver } from "@hookform/resolvers/zod";
import { z } from "zod";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { ArrowLeft, CheckCircle2, ChevronDown, PlugZap, Plus, Trash2 } from "lucide-react";
import { api, ApiError } from "../../lib/api";
import { queryKeys } from "../../lib/query";
import { PageHeader } from "../../components/data/page";
import { FormField, FormSection, Input, Select, Switch, Textarea } from "../../components/ui/field";
import { Button } from "../../components/ui/button";
import { ConfirmDialog } from "../../components/ui/dialog";
import { InlineAlert, Skeleton } from "../../components/ui/feedback";
import { useToast } from "../../components/ui/toast";
import { readonlyReason, usePermissions } from "../../hooks/permissions";
import { DirtyFormGuard } from "../../components/forms/dirty-form-guard";
import type { Provider, ProviderEndpoint, QuotaWindowConfig } from "../../types";

const FIELD_LABELS: Record<string, string> = {
  name: "渠道名称",
  driver: "渠道类型",
  base_url: "Base URL",
  api_key: "API Key",
  management_key: "管理密钥",
  protocol: "出口协议",
  models_supported: "支持的模型",
  priority: "优先级",
  weight: "权重",
  concurrency_limit: "并发上限",
  status: "状态",
  proxy_id: "代理池节点",
  proxy_url: "自定义代理地址",
  rate_limit_rpm: "限频 RPM",
  test_model: "探测模型",
  cost_multiplier: "成本倍率",
  quota_mode: "额度模式",
};

function mapProtocolFromDefault(raw?: string): "openai" | "anthropic" | "gemini" {
  if (!raw) return "openai";
  if (raw.startsWith("anthropic")) return "anthropic";
  if (raw.startsWith("gemini")) return "gemini";
  return "openai";
}

export const channelSchema = z.object({
  name: z.string().trim().min(1, "渠道名称不能为空"),
  driver: z.string().min(1, "请选择渠道类型"),
  base_url: z.string().trim().min(1, "Base URL 不能为空").refine((value) => /^https?:\/\//.test(value), "Base URL 必须以 http:// 或 https:// 开头"),
  api_key: z.string(),
  management_key: z.string(),
  protocol: z.enum(["openai", "anthropic", "gemini"]),
  models_supported: z.string().trim().min(1, "至少填写一个模型或用通配符"),
  priority: z.number().int().min(1, "优先级从 1 开始"),
  weight: z.number().int().min(1, "权重至少为 1"),
  concurrency_limit: z.number().int().min(0, "并发上限不能为负数"),
  status: z.enum(["active", "disabled"]),
  proxy_id: z.string().optional(),
  proxy_url: z.string(),
  rate_limit_rpm: z.number().int().min(0),
  test_model: z.string(),
  cost_multiplier: z.number().min(0),
  quota_mode: z.enum(["payg", "plan", "unlimited"]),
  preserve_client_ip: z.boolean().optional(),
  disable_session_reuse: z.boolean().optional(),
});

type FormValues = z.infer<typeof channelSchema>;

const DEFAULT_VALUES: FormValues = {
  name: "",
  driver: "",
  base_url: "",
  api_key: "",
  management_key: "",
  protocol: "openai",
  models_supported: "",
  priority: 1,
  weight: 1,
  concurrency_limit: 0,
  status: "active",
  proxy_id: "",
  proxy_url: "",
  rate_limit_rpm: 0,
  test_model: "",
  cost_multiplier: 1,
  quota_mode: "payg",
  preserve_client_ip: false,
  disable_session_reuse: false,
};

export default function ChannelFormPage() {
  const { channelId = "new" } = useParams();
  const [params] = useSearchParams();
  const cloneId = params.get("clone");
  const cloning = !channelId.startsWith("new") ? false : Boolean(cloneId);
  const editing = channelId !== "new";
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const { toast } = useToast();
  const permissions = usePermissions();
  const writeBlocked = readonlyReason(permissions);
  const [endpoints, setEndpoints] = useState<ProviderEndpoint[]>([]);
  const [modelRedirects, setModelRedirects] = useState<{ source: string; target: string }[]>([]);
  const [modelProtocols, setModelProtocols] = useState<{ model: string; api_formats: string; enabled: boolean }[]>([]);
  const [customHeaders, setCustomHeaders] = useState<{ key: string; value: string }[]>([]);
  const [quotaWindow, setQuotaWindow] = useState<QuotaWindowConfig>({
    enabled: false,
    kind: "rolling_5h",
    metric: "requests",
    limit: 0,
    period_seconds: 18000,
  });
  const [fetchedModels, setFetchedModels] = useState<string[]>([]);
  const [selectedModels, setSelectedModels] = useState<Set<string>>(new Set());
  const [testResult, setTestResult] = useState<{ tone: "ok" | "error"; message: string } | null>(null);
  const [testing, setTesting] = useState(false);
  const [saving, setSaving] = useState(false);
  const [conflict, setConflict] = useState<string | null>(null);
  const [serverFields, setServerFields] = useState<Record<string, string> | null>(null);
  const [advancedOpen, setAdvancedOpen] = useState(false);

  const driversQuery = useQuery({
    queryKey: queryKeys.drivers,
    queryFn: () => api.getDrivers(),
    staleTime: 120_000,
  });
  const proxiesQuery = useQuery({
    queryKey: queryKeys.proxies,
    queryFn: () => api.getProxies(),
    staleTime: 60_000,
  });

  const providersQuery = useQuery({
    queryKey: queryKeys.providers,
    queryFn: () => api.getProviders(),
    enabled: editing || Boolean(cloneId),
  });

  const provider = useMemo<Provider | undefined>(() => {
    const raw = providersQuery.data;
    const list = Array.isArray(raw) ? raw : (raw?.items ?? []);
    return list.find((item) => item.id === (editing ? channelId : cloneId));
  }, [channelId, cloneId, editing, providersQuery.data]);

  const form = useForm<FormValues>({
    resolver: zodResolver(channelSchema),
    defaultValues: DEFAULT_VALUES,
    mode: "onBlur",
  });
  const { register, handleSubmit, formState, reset, setValue, setError, watch } = form;

  useEffect(() => {
    if (!provider) return;
    reset({
      name: provider.name,
      driver: provider.driver,
      base_url: provider.base_url,
      api_key: "",
      management_key: "",
      protocol: provider.protocol,
      models_supported: provider.models_supported,
      priority: provider.priority,
      weight: provider.weight,
      concurrency_limit: provider.concurrency_limit ?? 0,
      status: provider.status === "disabled" ? "disabled" : "active",
      proxy_id: provider.meta?.proxy_id ?? "",
      proxy_url: provider.meta?.proxy_url ?? "",
      rate_limit_rpm: provider.meta?.rate_limit_rpm ?? 0,
      test_model: provider.meta?.test_model ?? "",
      cost_multiplier: provider.meta?.cost_multiplier ?? 1,
      quota_mode: provider.meta?.quota_mode ?? "payg",
      preserve_client_ip: Boolean(provider.meta?.preserve_client_ip),
      disable_session_reuse: Boolean(provider.meta?.disable_session_reuse),
    });
    setEndpoints(provider.endpoints ?? []);
    setModelRedirects(
      Object.entries(provider.meta?.model_redirects ?? {}).map(([source, target]) => ({
        source,
        target,
      })),
    );
    setModelProtocols(
      (provider.model_protocols ?? []).map((entry) => ({
        model: entry.model,
        api_formats: entry.api_formats.join(", "),
        enabled: entry.enabled ?? true,
      })),
    );
    setCustomHeaders(
      Object.entries(provider.meta?.custom_headers ?? {}).map(([key, value]) => ({
        key,
        value,
      })),
    );
    if (provider.meta?.quota_window) {
      setQuotaWindow({
        enabled: Boolean(provider.meta.quota_window.enabled),
        kind: provider.meta.quota_window.kind || "rolling_5h",
        metric: provider.meta.quota_window.metric || "requests",
        limit: provider.meta.quota_window.limit ?? 0,
        period_seconds: provider.meta.quota_window.period_seconds ?? 18000,
        currency: provider.meta.quota_window.currency,
      });
    }
  }, [provider, reset]);

  const driverValue = watch("driver");
  const driver = driversQuery.data?.find((item) => item.driver === driverValue);

  const applyDriverDefaults = (nextDriver: string) => {
    const spec = driversQuery.data?.find((item) => item.driver === nextDriver);
    if (!spec) return;
    if (!form.getValues("base_url")) setValue("base_url", spec.default_base_url, { shouldDirty: true });
    if (!form.getValues("models_supported") && spec.default_models) {
      setValue("models_supported", spec.default_models, { shouldDirty: true });
    }
    if (spec.default_protocol) {
      setValue("protocol", mapProtocolFromDefault(spec.default_protocol), { shouldDirty: true });
    }
    if (spec.default_endpoints && spec.default_endpoints.length > 0) {
      setEndpoints(spec.default_endpoints.map((format) => ({ api_format: format })));
      setExtraDirty(true);
    }
  };

  const [extraDirty, setExtraDirty] = useState(false);
  const dirty = formState.isDirty || extraDirty;
  const blocker = useBlocker(dirty && !saving);

  const testConnection = async () => {
    setTesting(true);
    setTestResult(null);
    try {
      const result = await api.fetchProviderModels({
        provider_id: editing ? channelId : undefined,
        base_url: form.getValues("base_url"),
        api_key: form.getValues("api_key") || undefined,
        driver: form.getValues("driver"),
        protocol: form.getValues("protocol"),
        endpoints: endpoints.map((endpoint) => ({ api_format: endpoint.api_format, path: endpoint.path })),
        proxy_id: form.getValues("proxy_id") || undefined,
        proxy_url: form.getValues("proxy_url") || undefined,
      });
      setFetchedModels(result.items);
      setTestResult({ tone: "ok", message: `连接成功，上游返回 ${result.count} 个模型` });
    } catch (error) {
      setTestResult({
        tone: "error",
        message: error instanceof ApiError ? error.message : error instanceof Error ? error.message : "连接失败",
      });
    } finally {
      setTesting(false);
    }
  };

  const applySelectedModels = () => {
    const current = form
      .getValues("models_supported")
      .split(/[,\s]+/)
      .filter(Boolean);
    const merged = [...new Set([...current, ...selectedModels])];
    setValue("models_supported", merged.join(", "), { shouldDirty: true });
    setSelectedModels(new Set());
  };

  const onSubmit = handleSubmit(async (values) => {
    setSaving(true);
    setConflict(null);
    try {
      const redirectMap: Record<string, string> = {};
      for (const item of modelRedirects) {
        const src = item.source.trim();
        const dst = item.target.trim();
        if (src && dst) redirectMap[src] = dst;
      }
      const headerMap: Record<string, string> = {};
      for (const item of customHeaders) {
        const k = item.key.trim();
        const v = item.value;
        if (k) headerMap[k] = v;
      }
      const normalizedProtocols = modelProtocols
        .filter((item) => item.model.trim())
        .map((item) => ({
          model: item.model.trim(),
          api_formats: item.api_formats
            .split(/[,\s]+/)
            .map((s) => s.trim())
            .filter(Boolean),
          enabled: item.enabled,
        }));

      const payload: Partial<Provider> & { expected_updated_at?: string } = {
        ...(editing ? { id: channelId } : {}),
        name: values.name,
        driver: values.driver,
        base_url: values.base_url,
        protocol: values.protocol,
        models_supported: values.models_supported,
        priority: values.priority,
        weight: values.weight,
        concurrency_limit: values.concurrency_limit,
        status: values.status,
        endpoints,
        model_protocols: normalizedProtocols,
        meta: {
          ...(provider?.meta ?? {}),
          proxy_id: values.proxy_id || undefined,
          proxy_url: values.proxy_url || undefined,
          rate_limit_rpm: values.rate_limit_rpm || undefined,
          test_model: values.test_model || undefined,
          cost_multiplier: values.cost_multiplier || undefined,
          quota_mode: values.quota_mode,
          quota_window: quotaWindow.enabled ? quotaWindow : { ...quotaWindow, enabled: false },
          model_redirects: Object.keys(redirectMap).length > 0 ? redirectMap : undefined,
          custom_headers: Object.keys(headerMap).length > 0 ? headerMap : undefined,
          preserve_client_ip: values.preserve_client_ip || undefined,
          disable_session_reuse: values.disable_session_reuse || undefined,
        },
        session_sticky: provider?.session_sticky ?? false,
        target_provider_ids: provider?.target_provider_ids ?? [],
        api_key: values.api_key,
        management_key: values.management_key,
        expected_updated_at: provider?.updated_at,
      };
      const saved = await api.saveProvider(payload);
      setExtraDirty(false);
      toast({
        tone: "success",
        title: editing ? "渠道配置已保存" : "渠道已创建",
        description: "可以继续测试连接或创建调试请求。",
      });
      await queryClient.invalidateQueries({ queryKey: queryKeys.providers });
      await queryClient.invalidateQueries({ queryKey: queryKeys.workbench });
      await queryClient.invalidateQueries({ queryKey: queryKeys.proxies });
      navigate(`/channels/${saved.id ?? channelId}`);
    } catch (error) {
      if (error instanceof ApiError) {
        if (error.status === 409) setConflict(error.message);
        if (error.fields && Object.keys(error.fields).length > 0) {
          setServerFields(error.fields);
          for (const [field, message] of Object.entries(error.fields)) {
            setError(field as keyof FormValues, { type: "server", message });
          }
        }
        if (error.status !== 409 && (!error.fields || Object.keys(error.fields).length === 0)) {
          toast({ tone: "error", title: "保存失败", description: error.message });
        }
      } else {
        toast({
          tone: "error",
          title: "保存失败",
          description: error instanceof Error ? error.message : "未知错误",
        });
      }
    } finally {
      setSaving(false);
    }
  });

  if ((editing || cloning) && providersQuery.isPending) {
    return <Skeleton className="h-96" />;
  }

  return (
    <div className="space-y-4">
      <DirtyFormGuard dirty={dirty && !saving} />
      <PageHeader
        title={editing ? `编辑渠道 · ${provider?.name ?? channelId}` : cloning ? `克隆渠道 · ${provider?.name ?? cloneId}` : "接入新渠道"}
        breadcrumbs={[
          { label: "渠道管理", to: "/channels" },
          ...(editing ? [{ label: provider?.name ?? channelId, to: `/channels/${channelId}` }] : []),
          { label: editing ? "编辑" : cloning ? "克隆" : "接入" },
        ]}
        description={
          cloning
            ? "基于已有渠道预填配置；需要重新填写 API Key，保存会创建新渠道。"
            : "连接、模型、协议与高级设置分组完成。保存后进入渠道详情，可继续测试真实请求。"
        }
        actions={
          <>
            <Link
              to={editing ? `/channels/${channelId}` : "/channels"}
              className="inline-flex h-8 items-center gap-1.5 rounded-[var(--radius-control)] border border-line bg-surface px-3 text-[12px] text-ink-2 hover:text-ink"
            >
              <ArrowLeft className="h-3.5 w-3.5" />
              取消
            </Link>
            <Button
              variant="primary"
              size="sm"
              loading={saving}
              disabled={!permissions.canWrite}
              title={writeBlocked}
              onClick={() => void onSubmit()}
            >
              {editing ? "保存配置" : "创建渠道"}
            </Button>
          </>
        }
      />

      {!permissions.canWrite && (
        <InlineAlert tone="warn" title="只读令牌">
          {writeBlocked}。可以查看表单，但不能保存。
        </InlineAlert>
      )}

      {serverFields && (
        <InlineAlert tone="danger" title="服务端拒绝了部分字段">
          <ul className="space-y-0.5">
            {Object.entries(serverFields).map(([field, message]) => (
              <li key={field}>
                <span className="font-medium text-ink">{FIELD_LABELS[field] ?? field}</span>：{message}
              </li>
            ))}
          </ul>
        </InlineAlert>
      )}

      {conflict && (
        <InlineAlert tone="danger" title="配置已被其他操作修改">
          {conflict} 请重新加载最新配置后再保存，避免覆盖他人的修改。
        </InlineAlert>
      )}

      {Object.keys(formState.errors).length > 0 && (
        <InlineAlert tone="danger" title="表单还有需要修正的内容">
          <ul className="space-y-0.5">
            {Object.entries(formState.errors).map(([field, error]) => (
              <li key={field}>
                <span className="font-medium text-ink">{FIELD_LABELS[field] ?? field}</span>：
                {String((error as { message?: string } | undefined)?.message ?? "格式不正确")}
              </li>
            ))}
          </ul>
        </InlineAlert>
      )}

      <form onSubmit={onSubmit} className="space-y-4">
        <FormSection title="连接" description="选择渠道类型并填写上游地址与凭据。">
          <div className="grid gap-4 sm:grid-cols-2">
            <FormField label="渠道类型" required error={formState.errors.driver?.message}>
              <Select
                {...register("driver", {
                  onChange: (event) => applyDriverDefaults(event.target.value),
                })}
              >
                <option value="">选择渠道类型</option>
                {(driversQuery.data ?? []).map((spec) => (
                  <option key={spec.driver} value={spec.driver}>
                    {spec.display_name}
                  </option>
                ))}
              </Select>
            </FormField>

            <FormField label="渠道名称" required error={formState.errors.name?.message}>
              <Input {...register("name")} placeholder="如 DeepSeek 官方主力" />
            </FormField>

            <FormField
              label="Base URL"
              required
              error={formState.errors.base_url?.message}
              hint={driver?.default_base_url ? `默认地址：${driver.default_base_url}` : undefined}
            >
              <Input {...register("base_url")} placeholder="https://api.example.com" className="mono" />
            </FormField>

            <FormField
              label="API Key"
              required={!editing}
              hint={editing ? "留空表示保留现有凭据" : undefined}
            >
              <Input {...register("api_key")} type="password" placeholder={editing ? "留空保持不变" : "sk-..."} className="mono" />
            </FormField>

            {driver?.management_key_required && (
              <FormField label="管理密钥" hint={editing ? "留空表示保留现有凭据" : "用于查询余额与账号的资源接口"}>
                <Input {...register("management_key")} type="password" className="mono" />
              </FormField>
            )}

            <FormField label="出口协议" required>
              <Select {...register("protocol")}>
                <option value="openai">OpenAI</option>
                <option value="anthropic">Anthropic</option>
                <option value="gemini">Gemini</option>
              </Select>
            </FormField>
          </div>

          <div className="flex flex-wrap items-center gap-2">
            <Button size="sm" loading={testing} icon={<PlugZap className="h-3.5 w-3.5" />} onClick={() => void testConnection()}>
              测试连接并获取模型
            </Button>
            {testResult && (
              <span className={testResult.tone === "ok" ? "flex items-center gap-1 text-[12px] text-ok" : "flex items-center gap-1 text-[12px] text-danger"}>
                {testResult.tone === "ok" && <CheckCircle2 className="h-3.5 w-3.5" />}
                {testResult.message}
              </span>
            )}
          </div>
        </FormSection>

        <FormSection title="模型" description="自动获取、筛选或手动填写。通配符按规则匹配。">
          <FormField label="支持的模型" required error={formState.errors.models_supported?.message}>
            <Textarea {...register("models_supported")} rows={3} placeholder="deepseek-chat, deepseek-reasoner 或 *" className="mono" />
          </FormField>

          {fetchedModels.length > 0 && (
            <div className="space-y-2 rounded-[var(--radius-panel)] border border-line bg-surface-2/50 p-3">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <p className="text-[12px] text-ink-2">上游返回 {fetchedModels.length} 个模型</p>
                <div className="flex gap-2">
                  <button
                    type="button"
                    className="text-[12px] text-brand hover:underline"
                    onClick={() => setSelectedModels(new Set(fetchedModels))}
                  >
                    全选
                  </button>
                  <button
                    type="button"
                    className="text-[12px] text-ink-3 hover:text-ink"
                    onClick={() => setSelectedModels(new Set())}
                  >
                    清空选择
                  </button>
                </div>
              </div>
              <div className="flex max-h-48 flex-wrap gap-1.5 overflow-y-auto">
                {fetchedModels.map((model) => {
                  const checked = selectedModels.has(model);
                  return (
                    <label
                      key={model}
                      className={`mono cursor-pointer rounded-full border px-2 py-0.5 text-[12px] ${
                        checked ? "border-brand bg-brand/10 text-brand" : "border-line bg-surface text-ink-2"
                      }`}
                    >
                      <input
                        type="checkbox"
                        className="sr-only"
                        checked={checked}
                        onChange={() =>
                          setSelectedModels((current) => {
                            const next = new Set(current);
                            if (next.has(model)) next.delete(model);
                            else next.add(model);
                            return next;
                          })
                        }
                      />
                      {model}
                    </label>
                  );
                })}
              </div>
              <Button size="sm" onClick={applySelectedModels} disabled={selectedModels.size === 0}>
                加入已选模型
              </Button>
            </div>
          )}
        </FormSection>

        <div className="rounded-[var(--radius-panel)] border border-line bg-surface">
          <button
            type="button"
            aria-expanded={advancedOpen}
            onClick={() => setAdvancedOpen((open) => !open)}
            className="flex w-full items-center justify-between gap-3 px-5 py-3.5 text-left transition-colors hover:bg-surface-2/60"
          >
            <div>
              <span className="block text-[14px] font-semibold text-ink">高级设置（协议能力、调度策略、周期窗口与代理）</span>
              <span className="mt-0.5 block text-[12px] text-ink-3">
                优先级 P{watch("priority")} · 权重 {watch("weight")} · {endpoints.length} 项协议端点 · {modelRedirects.length + modelProtocols.length} 项模型覆盖
                {quotaWindow.enabled ? " · 周期窗口已启用" : ""}
              </span>
            </div>
            <ChevronDown className={`h-4 w-4 shrink-0 text-ink-3 transition-transform ${advancedOpen ? "rotate-180" : ""}`} />
          </button>
        </div>

        <datalist id="api-format-options">
          <option value="openai.chat" />
          <option value="openai.responses" />
          <option value="anthropic.messages" />
          <option value="gemini.contents" />
        </datalist>

        <div className={advancedOpen ? "space-y-4" : "hidden"}>
        <FormSection
          title="协议与能力"
          description="声明渠道接受的接口格式；留空表示按主协议推导。"
          actions={
            <Button
              size="sm"
              icon={<Plus className="h-3.5 w-3.5" />}
              onClick={() => {
                setEndpoints((current) => [...current, { api_format: "" }]);
                setExtraDirty(true);
              }}
            >
              添加接口
            </Button>
          }
        >
          {endpoints.length === 0 ? (
            <p className="text-[12px] text-ink-3">当前按主协议 {watch("protocol")} 推导能力面。</p>
          ) : (
            <div className="space-y-2">
              {endpoints.map((endpoint, index) => (
                <div key={index} className="flex flex-wrap items-end gap-2">
                  <FormField label={`接口 ${index + 1}`} className="min-w-[180px] flex-1">
                    <Input
                      list="api-format-options"
                      value={endpoint.api_format}
                      onChange={(event) => {
                        setEndpoints((current) =>
                          current.map((item, itemIndex) =>
                            itemIndex === index ? { ...item, api_format: event.target.value } : item,
                          ),
                        );
                        setExtraDirty(true);
                      }}
                      placeholder="openai.chat"
                      className="mono"
                    />
                  </FormField>
                  <FormField label="路径" className="min-w-[160px] flex-1">
                    <Input
                      value={endpoint.path ?? ""}
                      onChange={(event) => {
                        setEndpoints((current) =>
                          current.map((item, itemIndex) =>
                            itemIndex === index ? { ...item, path: event.target.value } : item,
                          ),
                        );
                        setExtraDirty(true);
                      }}
                      placeholder="/v1/chat/completions"
                      className="mono"
                    />
                  </FormField>
                  <Button
                    size="sm"
                    variant="ghost"
                    aria-label={`删除接口 ${index + 1}`}
                    icon={<Trash2 className="h-3.5 w-3.5" />}
                    onClick={() => {
                      setEndpoints((current) => current.filter((_, itemIndex) => itemIndex !== index));
                      setExtraDirty(true);
                    }}
                  />
                </div>
              ))}
            </div>
          )}

          <div className="border-t border-line pt-4">
            <div className="mb-2 flex items-center justify-between gap-2">
              <div>
                <h3 className="text-[13px] font-medium text-ink">模型别名重定向</h3>
                <p className="text-[12px] text-ink-3">将客户端请求的模型名自动改写为该上游渠道识别的实际模型名（如 claude-sonnet-4 → anthropic/claude-3.7-sonnet）。</p>
              </div>
              <Button
                size="sm"
                icon={<Plus className="h-3.5 w-3.5" />}
                onClick={() => {
                  setModelRedirects((curr) => [...curr, { source: "", target: "" }]);
                  setExtraDirty(true);
                }}
              >
                添加映射
              </Button>
            </div>
            {modelRedirects.length === 0 ? (
              <p className="text-[12px] text-ink-3">未配置模型重定向，按原模型名透传。</p>
            ) : (
              <div className="space-y-2">
                {modelRedirects.map((item, index) => (
                  <div key={index} className="flex flex-wrap items-end gap-2">
                    <FormField label="请求模型名" className="min-w-[180px] flex-1">
                      <Input
                        value={item.source}
                        onChange={(e) => {
                          setModelRedirects((curr) =>
                            curr.map((row, idx) => (idx === index ? { ...row, source: e.target.value } : row)),
                          );
                          setExtraDirty(true);
                        }}
                        placeholder="claude-sonnet-4"
                        className="mono"
                      />
                    </FormField>
                    <FormField label="上游实际模型名" className="min-w-[180px] flex-1">
                      <Input
                        value={item.target}
                        onChange={(e) => {
                          setModelRedirects((curr) =>
                            curr.map((row, idx) => (idx === index ? { ...row, target: e.target.value } : row)),
                          );
                          setExtraDirty(true);
                        }}
                        placeholder="anthropic/claude-3.7-sonnet"
                        className="mono"
                      />
                    </FormField>
                    <Button
                      size="sm"
                      variant="ghost"
                      aria-label={`删除映射 ${index + 1}`}
                      icon={<Trash2 className="h-3.5 w-3.5" />}
                      onClick={() => {
                        setModelRedirects((curr) => curr.filter((_, idx) => idx !== index));
                        setExtraDirty(true);
                      }}
                    />
                  </div>
                ))}
              </div>
            )}
          </div>

          <div className="border-t border-line pt-4">
            <div className="mb-2 flex items-center justify-between gap-2">
              <div>
                <h3 className="text-[13px] font-medium text-ink">单模型协议覆盖</h3>
                <p className="text-[12px] text-ink-3">为特定模型或通配符固定出口协议优先级（如 claude-* 强制走 anthropic.messages）。</p>
              </div>
              <Button
                size="sm"
                icon={<Plus className="h-3.5 w-3.5" />}
                onClick={() => {
                  setModelProtocols((curr) => [...curr, { model: "", api_formats: "anthropic.messages", enabled: true }]);
                  setExtraDirty(true);
                }}
              >
                添加覆盖
              </Button>
            </div>
            {modelProtocols.length === 0 ? (
              <p className="text-[12px] text-ink-3">未配置模型级协议覆盖。</p>
            ) : (
              <div className="space-y-2">
                {modelProtocols.map((item, index) => (
                  <div key={index} className="flex flex-wrap items-end gap-2">
                    <FormField label="模型 / 通配符" className="min-w-[160px] flex-1">
                      <Input
                        value={item.model}
                        onChange={(e) => {
                          setModelProtocols((curr) =>
                            curr.map((row, idx) => (idx === index ? { ...row, model: e.target.value } : row)),
                          );
                          setExtraDirty(true);
                        }}
                        placeholder="claude-*"
                        className="mono"
                      />
                    </FormField>
                    <FormField label="协议顺序（逗号分隔）" className="min-w-[220px] flex-1">
                      <Input
                        value={item.api_formats}
                        onChange={(e) => {
                          setModelProtocols((curr) =>
                            curr.map((row, idx) => (idx === index ? { ...row, api_formats: e.target.value } : row)),
                          );
                          setExtraDirty(true);
                        }}
                        placeholder="anthropic.messages, openai.chat"
                        className="mono"
                      />
                    </FormField>
                    <div className="pb-2">
                      <Switch
                        checked={item.enabled}
                        onCheckedChange={(checked) => {
                          setModelProtocols((curr) =>
                            curr.map((row, idx) => (idx === index ? { ...row, enabled: checked } : row)),
                          );
                          setExtraDirty(true);
                        }}
                        label="启用"
                      />
                    </div>
                    <Button
                      size="sm"
                      variant="ghost"
                      aria-label={`删除覆盖 ${index + 1}`}
                      icon={<Trash2 className="h-3.5 w-3.5" />}
                      onClick={() => {
                        setModelProtocols((curr) => curr.filter((_, idx) => idx !== index));
                        setExtraDirty(true);
                      }}
                    />
                  </div>
                ))}
              </div>
            )}
          </div>
        </FormSection>

        <FormSection title="调度与状态" description="优先级越小越先被选择；同一优先级内按权重分流。">
          <div className="grid gap-4 sm:grid-cols-3">
            <FormField label="优先级" error={formState.errors.priority?.message}>
              <Input type="number" min={1} {...register("priority", { valueAsNumber: true })} />
            </FormField>
            <FormField label="权重" error={formState.errors.weight?.message}>
              <Input type="number" min={1} {...register("weight", { valueAsNumber: true })} />
            </FormField>
            <FormField label="并发上限" hint="0 表示不限">
              <Input type="number" min={0} {...register("concurrency_limit", { valueAsNumber: true })} />
            </FormField>
            <FormField label="状态">
              <Select {...register("status")}>
                <option value="active">启用</option>
                <option value="disabled">停用</option>
              </Select>
            </FormField>
            <FormField label="额度模式">
              <Select {...register("quota_mode")}>
                <option value="payg">按量计费</option>
                <option value="plan">订阅套餐</option>
                <option value="unlimited">不限额度</option>
              </Select>
            </FormField>
            <FormField label="成本倍率" hint="用于成本报表的渠道系数">
              <Input type="number" step="0.01" min={0} {...register("cost_multiplier", { valueAsNumber: true })} />
            </FormField>
          </div>

          <div className="border-t border-line pt-4 space-y-3">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div>
                <h3 className="text-[13px] font-medium text-ink">周期用量窗口（本地自动扣减与周期重置）</h3>
                <p className="text-[12px] text-ink-3">适用于无公开余额接口的包月套餐（如 TokenPlan、Claude 5小时滚动窗口），耗尽自动切走、到点自动恢复。</p>
              </div>
              <Switch
                checked={quotaWindow.enabled}
                onCheckedChange={(checked) => {
                  setQuotaWindow((prev) => ({ ...prev, enabled: checked }));
                  setExtraDirty(true);
                }}
                label="启用周期窗口"
              />
            </div>
            {quotaWindow.enabled && (
              <div className="grid gap-4 sm:grid-cols-4">
                <FormField label="重置周期">
                  <Select
                    value={quotaWindow.kind}
                    onChange={(e) => {
                      setQuotaWindow((prev) => ({ ...prev, kind: e.target.value }));
                      setExtraDirty(true);
                    }}
                  >
                    <option value="rolling_5h">5 小时滚动窗口</option>
                    <option value="daily">每日重置 (00:00)</option>
                    <option value="weekly">每周重置 (周一)</option>
                    <option value="monthly">每月重置 (1 日)</option>
                    <option value="custom">自定义秒数</option>
                  </Select>
                </FormField>
                <FormField label="计量维度">
                  <Select
                    value={quotaWindow.metric}
                    onChange={(e) => {
                      setQuotaWindow((prev) => ({ ...prev, metric: e.target.value }));
                      setExtraDirty(true);
                    }}
                  >
                    <option value="requests">请求次数</option>
                    <option value="tokens">Token 总量</option>
                    <option value="cost_usd">金额 (USD)</option>
                    <option value="points">平台点数</option>
                  </Select>
                </FormField>
                <FormField label="窗口限额" hint="0 表示仅统计不熔断">
                  <Input
                    type="number"
                    step="any"
                    min={0}
                    value={quotaWindow.limit}
                    onChange={(e) => {
                      setQuotaWindow((prev) => ({ ...prev, limit: Number(e.target.value) || 0 }));
                      setExtraDirty(true);
                    }}
                    className="mono"
                  />
                </FormField>
                {quotaWindow.kind === "custom" && (
                  <FormField label="自定义周期（秒）" hint="至少 60 秒">
                    <Input
                      type="number"
                      min={60}
                      value={quotaWindow.period_seconds ?? 3600}
                      onChange={(e) => {
                        setQuotaWindow((prev) => ({ ...prev, period_seconds: Number(e.target.value) || 60 }));
                        setExtraDirty(true);
                      }}
                      className="mono"
                    />
                  </FormField>
                )}
              </div>
            )}
          </div>
        </FormSection>

        <FormSection title="网络代理与高级设置" description="代理池绑定、自定义请求头、限频与探测模型。">
          <div className="grid gap-4 sm:grid-cols-2">
            <FormField label="代理池节点" hint="优先于下方手动填写的代理地址；在「代理配置」页统一管理">
              <Select {...register("proxy_id")}>
                <option value="">不使用代理池（直连或下方地址）</option>
                {(proxiesQuery.data?.items ?? []).map((node) => (
                  <option key={node.id} value={node.id}>
                    {node.name} ({node.url}){node.status === "disabled" ? " [已停用]" : ""}
                  </option>
                ))}
              </Select>
            </FormField>
            <FormField label="自定义代理地址" hint="未选代理池时生效（HTTP、HTTPS 或 SOCKS5）">
              <Input {...register("proxy_url")} placeholder="socks5://127.0.0.1:1080" className="mono" />
            </FormField>
            <FormField label="限频 RPM" hint="0 表示不限">
              <Input type="number" min={0} {...register("rate_limit_rpm", { valueAsNumber: true })} />
            </FormField>
            <FormField label="探测模型" hint="探活时使用；留空使用默认值">
              <Input {...register("test_model")} className="mono" />
            </FormField>
          </div>

          <div className="flex flex-wrap gap-6 pt-1">
            <Switch
              checked={Boolean(watch("preserve_client_ip"))}
              onCheckedChange={(checked) => setValue("preserve_client_ip", checked, { shouldDirty: true })}
              label="透传客户端 IP（X-Forwarded-For / X-Real-IP）"
            />
            <Switch
              checked={Boolean(watch("disable_session_reuse"))}
              onCheckedChange={(checked) => setValue("disable_session_reuse", checked, { shouldDirty: true })}
              label="禁用会话亲和粘性"
            />
          </div>

          <div className="border-t border-line pt-4">
            <div className="mb-2 flex items-center justify-between gap-2">
              <div>
                <h3 className="text-[13px] font-medium text-ink">自定义请求头</h3>
                <p className="text-[12px] text-ink-3">向该上游渠道发请求时额外注入的 HTTP Header。</p>
              </div>
              <Button
                size="sm"
                icon={<Plus className="h-3.5 w-3.5" />}
                onClick={() => {
                  setCustomHeaders((curr) => [...curr, { key: "", value: "" }]);
                  setExtraDirty(true);
                }}
              >
                添加 Header
              </Button>
            </div>
            {customHeaders.length === 0 ? (
              <p className="text-[12px] text-ink-3">未配置额外请求头。</p>
            ) : (
              <div className="space-y-2">
                {customHeaders.map((item, index) => (
                  <div key={index} className="flex flex-wrap items-end gap-2">
                    <FormField label="Header 名" className="min-w-[160px] flex-1">
                      <Input
                        value={item.key}
                        onChange={(e) => {
                          setCustomHeaders((curr) =>
                            curr.map((row, idx) => (idx === index ? { ...row, key: e.target.value } : row)),
                          );
                          setExtraDirty(true);
                        }}
                        placeholder="HTTP-Referer"
                        className="mono"
                      />
                    </FormField>
                    <FormField label="值" className="min-w-[200px] flex-1">
                      <Input
                        value={item.value}
                        onChange={(e) => {
                          setCustomHeaders((curr) =>
                            curr.map((row, idx) => (idx === index ? { ...row, value: e.target.value } : row)),
                          );
                          setExtraDirty(true);
                        }}
                        placeholder="https://example.com"
                        className="mono"
                      />
                    </FormField>
                    <Button
                      size="sm"
                      variant="ghost"
                      aria-label={`删除 Header ${index + 1}`}
                      icon={<Trash2 className="h-3.5 w-3.5" />}
                      onClick={() => {
                        setCustomHeaders((curr) => curr.filter((_, idx) => idx !== index));
                        setExtraDirty(true);
                      }}
                    />
                  </div>
                ))}
              </div>
            )}
          </div>
        </FormSection>
        </div>

        <div className="flex justify-end gap-2">
          <Button
            onClick={() => {
              if (editing) navigate(`/channels/${channelId}`);
              else navigate("/channels");
            }}
          >
            取消
          </Button>
          <Button type="submit" variant="primary" loading={saving} disabled={!permissions.canWrite} title={writeBlocked}>
            {editing ? "保存配置" : "创建渠道"}
          </Button>
        </div>
      </form>

      <ConfirmDialog
        open={blocker.state === "blocked"}
        onOpenChange={(open) => {
          if (!open) blocker.reset?.();
        }}
        title="离开未保存的渠道配置"
        message="当前修改还没有保存，离开会丢失这些修改。"
        impact={["已填写的连接信息、模型与协议选择会被丢弃", "渠道本身不会被删除或修改"]}
        tone="warn"
        confirmLabel="离开页面"
        onConfirm={() => blocker.proceed?.()}
      />
    </div>
  );
}
