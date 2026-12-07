import { useEffect, useState } from "react";
import { Link, useBlocker, useNavigate, useParams } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ArrowLeft, FileJson } from "lucide-react";
import { api } from "../../lib/api";
import { queryKeys } from "../../lib/query";
import { PageHeader } from "../../components/data/page";
import { FormField, FormSection, Input, Select, Switch, Textarea, Checkbox } from "../../components/ui/field";
import { Button } from "../../components/ui/button";
import { ConfirmDialog } from "../../components/ui/dialog";
import { CodeBlock, DescriptionList, StatusBadge } from "../../components/data/display";
import { InlineAlert, PageError, Skeleton } from "../../components/ui/feedback";
import { Tabs, TabPanel } from "../../components/ui/tabs";
import { useToast } from "../../components/ui/toast";
import { readonlyReason, usePermissions } from "../../hooks/permissions";
import { DirtyFormGuard } from "../../components/forms/dirty-form-guard";
import type { DriverCategory, PluginDetail } from "../../types";

const EMPTY: PluginDetail = {
  driver: "",
  display_name: "",
  category: "aggregator",
  default_protocol: "openai.chat",
  default_base_url: "",
  default_models: "",
  description: "",
  supports_quota: false,
  editable: true,
  auth: { scheme: "bearer" },
  probe: { path: "/v1/models", method: "GET" },
  quota: { path: "", type: "currency", currency: "USD", remaining: "", total: "" },
  resources: [],
  media: { kinds: [] },
};

const CATEGORIES: { id: DriverCategory; label: string }[] = [
  { id: "official", label: "官方直连" },
  { id: "tokenplan", label: "官方套餐" },
  { id: "aggregator", label: "聚合平台" },
  { id: "selfhosted", label: "自建中转" },
  { id: "generic", label: "通用兼容" },
];

const SECTIONS = [
  { id: "plugin-basic", label: "基础" },
  { id: "plugin-auth", label: "认证与连接" },
  { id: "plugin-probe", label: "探测与额度" },
  { id: "plugin-resources", label: "管理资源" },
  { id: "plugin-media", label: "媒体生成" },
];

export default function PluginEditorPage() {
  const { pluginId = "new" } = useParams();
  const creating = pluginId === "new";
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const { toast } = useToast();
  const permissions = usePermissions();
  const writeBlocked = readonlyReason(permissions);
  const [spec, setSpec] = useState<PluginDetail>(EMPTY);
  const [mode, setMode] = useState<"form" | "json">("form");
  const [jsonText, setJsonText] = useState(JSON.stringify(EMPTY, null, 2));
  const [jsonError, setJsonError] = useState<string | null>(null);
  const [validation, setValidation] = useState<Awaited<ReturnType<typeof api.validatePlugin>> | null>(null);
  const [dirty, setDirty] = useState(false);

  const pluginQuery = useQuery({
    queryKey: queryKeys.plugin(pluginId),
    queryFn: () => api.getPlugin(pluginId),
    enabled: !creating,
  });
  const providersQuery = useQuery({ queryKey: queryKeys.providers, queryFn: () => api.getProviders() });
  const providers = Array.isArray(providersQuery.data) ? providersQuery.data : (providersQuery.data?.items ?? []);
  const linkedChannels = providers.filter((provider) => provider.driver === (creating ? spec.driver : pluginId));

  useEffect(() => {
    if (!pluginQuery.data) return;
    const { editable: _editable, file: _file, overrides_builtin: _override, ...rest } = pluginQuery.data;
    setSpec({ ...EMPTY, ...rest, editable: true });
    setJsonText(JSON.stringify(rest, null, 2));
  }, [pluginQuery.data]);

  const dirtyState = dirty || (mode === "json" && jsonText !== JSON.stringify(spec, null, 2));
  const blocker = useBlocker(dirtyState);

  const update = <K extends keyof PluginDetail>(key: K, value: PluginDetail[K]) => {
    setSpec((current) => ({ ...current, [key]: value }));
    setDirty(true);
  };

  const setAuth = (patch: Partial<NonNullable<PluginDetail["auth"]>>) => {
    update("auth", { scheme: spec.auth?.scheme ?? "bearer", ...spec.auth, ...patch });
  };

  const setQuota = (patch: Partial<NonNullable<PluginDetail["quota"]>>) => {
    update("quota", { path: spec.quota?.path ?? "", ...spec.quota, ...patch });
  };

  const validate = useMutation({
    mutationFn: (input: PluginDetail) => api.validatePlugin(input),
    onSuccess: (result) => setValidation(result),
    onError: (error) =>
      toast({ tone: "error", title: "校验失败", description: error instanceof Error ? error.message : "未知错误" }),
  });

  const save = useMutation({
    mutationFn: (input: PluginDetail) => api.savePlugin(input, creating ? undefined : pluginId),
    onSuccess: async (result) => {
      toast({
        tone: "success",
        title: creating ? "插件已创建" : "插件已保存",
        description: result.status === "overridden" ? "已创建本地覆盖，原始内置定义保留。" : result.path,
      });
      setDirty(false);
      await queryClient.invalidateQueries({ queryKey: queryKeys.plugins });
      await queryClient.invalidateQueries({ queryKey: queryKeys.drivers });
      navigate("/plugins");
    },
    onError: (error) =>
      toast({ tone: "error", title: "保存失败", description: error instanceof Error ? error.message : "未知错误" }),
  });

  const switchMode = (next: "form" | "json") => {
    if (next === mode) return;
    if (next === "json") {
      setJsonText(JSON.stringify(spec, null, 2));
      setJsonError(null);
    } else {
      try {
        const parsed = JSON.parse(jsonText) as PluginDetail;
        setSpec(parsed);
        setJsonError(null);
      } catch (error) {
        setJsonError(error instanceof Error ? error.message : "JSON 无法解析");
        return;
      }
    }
    setMode(next);
  };

  const saveFromJson = () => {
    try {
      const parsed = JSON.parse(jsonText) as PluginDetail;
      setSpec(parsed);
      setDirty(true);
      save.mutate(parsed);
    } catch (error) {
      setJsonError(error instanceof Error ? error.message : "JSON 无法解析");
    }
  };

  if (!creating && pluginQuery.isPending) return <Skeleton className="h-96" />;
  if (!creating && pluginQuery.isError) {
    return <PageError message={pluginQuery.error.message} onRetry={() => void pluginQuery.refetch()} />;
  }

  return (
    <div className="space-y-4">
      <DirtyFormGuard dirty={dirtyState} />
      <PageHeader
        title={creating ? "新增渠道插件" : `编辑插件 · ${spec.display_name || pluginId}`}
        breadcrumbs={[
          { label: "系统管理", to: "/cache" },
          { label: "渠道插件", to: "/plugins" },
          { label: creating ? "新增" : spec.display_name || pluginId },
        ]}
        description="插件声明鉴权、探测、余额映射、管理资源与生成能力。保存后新建渠道立即可选。"
        meta={
          <>
            {pluginQuery.data?.builtin && <StatusBadge status={{ label: "内置插件", tone: "neutral" }} />}
            {pluginQuery.data?.overrides_builtin && <StatusBadge status={{ label: "已有本地覆盖", tone: "warn" }} />}
            {pluginQuery.data?.file && <span className="mono">{pluginQuery.data.file}</span>}
          </>
        }
        actions={
          <>
            <Link
              to="/plugins"
              className="inline-flex h-8 items-center gap-1.5 rounded-[var(--radius-control)] border border-line bg-surface px-3 text-[12px] text-ink-2 hover:text-ink"
            >
              <ArrowLeft className="h-3.5 w-3.5" />
              返回插件列表
            </Link>
            <Button
              size="sm"
              onClick={() => {
                if (mode === "json") {
                  try {
                    const parsed = JSON.parse(jsonText) as PluginDetail;
                    setJsonError(null);
                    validate.mutate(parsed);
                  } catch (error) {
                    setJsonError(error instanceof Error ? error.message : "JSON 语法错误");
                  }
                } else {
                  validate.mutate(spec);
                }
              }}
            >
              校验
            </Button>
            <Button
              size="sm"
              variant="primary"
              loading={save.isPending}
              disabled={!permissions.canWrite}
              title={writeBlocked}
              onClick={() => {
                if (mode === "json") saveFromJson();
                else save.mutate(spec);
              }}
            >
              保存插件
            </Button>
          </>
        }
      />

      {validation && (
        <InlineAlert
          tone={validation.valid ? "success" : "danger"}
          title={validation.valid ? "校验通过" : "校验未通过"}
        >
          <div className="space-y-1">
            {validation.valid ? (
              <p>
                有效插件，生效协议 <span className="mono">{validation.effective_protocol}</span>
                {validation.ends_in_file ? `，写入 ${validation.ends_in_file}` : ""}
              </p>
            ) : (
              <p>{validation.error}</p>
            )}
            {validation.would_override && <p className="text-warn">保存会创建本地覆盖。</p>}
          </div>
        </InlineAlert>
      )}

      {jsonError && (
        <InlineAlert tone="danger" title="JSON 解析失败">
          {jsonError}
        </InlineAlert>
      )}

      <Tabs
        value={mode}
        onValueChange={(value) => switchMode(value as "form" | "json")}
        items={[
          { id: "form", label: "表单编辑" },
          { id: "json", label: "JSON 编辑" },
        ]}
      >
        <TabPanel value="form">
          <div className="grid gap-4 xl:grid-cols-[160px_minmax(0,1fr)_320px]">
            <nav aria-label="插件编辑区段" className="hidden xl:block">
              <div className="sticky top-20 space-y-1">
                {SECTIONS.map((section) => (
                  <button
                    key={section.id}
                    type="button"
                    onClick={() => document.getElementById(section.id)?.scrollIntoView({ behavior: "smooth", block: "start" })}
                    className="block w-full rounded-[5px] px-2.5 py-1.5 text-left text-[12px] text-ink-2 hover:bg-surface-2 hover:text-ink"
                  >
                    {section.label}
                  </button>
                ))}
              </div>
            </nav>
            <div className="space-y-4">
              <FormSection id="plugin-basic" title="基础">
                <div className="grid gap-3 sm:grid-cols-2">
                  <FormField label="插件 ID" required hint="渠道记录引用的 driver 名，保存后不可修改">
                    <Input value={spec.driver} onChange={(event) => update("driver", event.target.value)} className="mono" disabled={!creating} />
                  </FormField>
                  <FormField label="显示名称" required>
                    <Input value={spec.display_name} onChange={(event) => update("display_name", event.target.value)} />
                  </FormField>
                  <FormField label="分类">
                    <Select value={spec.category} onChange={(event) => update("category", event.target.value)}>
                      {CATEGORIES.map((category) => (
                        <option key={category.id} value={category.id}>
                          {category.label}
                        </option>
                      ))}
                    </Select>
                  </FormField>
                  <FormField label="默认协议">
                    <Input value={spec.default_protocol} onChange={(event) => update("default_protocol", event.target.value)} className="mono" />
                  </FormField>
                  <FormField label="默认 Base URL" className="sm:col-span-2">
                    <Input value={spec.default_base_url} onChange={(event) => update("default_base_url", event.target.value)} className="mono" />
                  </FormField>
                  <FormField label="默认模型" className="sm:col-span-2">
                    <Input value={spec.default_models ?? ""} onChange={(event) => update("default_models", event.target.value)} className="mono" />
                  </FormField>
                  <FormField label="说明" className="sm:col-span-2">
                    <Textarea value={spec.description ?? ""} onChange={(event) => update("description", event.target.value)} rows={2} />
                  </FormField>
                </div>
              </FormSection>

              <FormSection id="plugin-auth" title="认证与连接">
                <div className="grid gap-3 sm:grid-cols-2">
                  <FormField label="认证方式">
                    <Select
                      value={spec.auth?.scheme ?? "bearer"}
                      onChange={(event) => setAuth({ scheme: event.target.value as NonNullable<PluginDetail["auth"]>["scheme"] })}
                    >
                      <option value="bearer">Bearer</option>
                      <option value="x-api-key">X-API-Key</option>
                      <option value="header">自定义 Header</option>
                      <option value="query">查询参数</option>
                      <option value="none">无需认证</option>
                    </Select>
                  </FormField>
                  <FormField label="Header 名称">
                    <Input value={spec.auth?.header ?? ""} onChange={(event) => setAuth({ header: event.target.value })} className="mono" />
                  </FormField>
                  <FormField label="前缀">
                    <Input value={spec.auth?.prefix ?? ""} onChange={(event) => setAuth({ prefix: event.target.value })} className="mono" />
                  </FormField>
                  <FormField label="Query 参数名">
                    <Input value={spec.auth?.query_param ?? ""} onChange={(event) => setAuth({ query_param: event.target.value })} className="mono" />
                  </FormField>
                </div>
                <Switch
                  checked={Boolean(spec.management_key_required)}
                  onCheckedChange={(checked) => update("management_key_required", checked)}
                  label="需要单独的管理密钥"
                  description="查询余额或账号资源时使用另一份凭据。"
                />
              </FormSection>

              <FormSection id="plugin-probe" title="探测与额度">
                <div className="grid gap-3 sm:grid-cols-2">
                  <FormField label="探测路径">
                    <Input
                      value={spec.probe?.path ?? ""}
                      onChange={(event) => update("probe", { ...spec.probe, path: event.target.value })}
                      className="mono"
                    />
                  </FormField>
                  <FormField label="探测方法">
                    <Select value={spec.probe?.method ?? "GET"} onChange={(event) => update("probe", { ...spec.probe, method: event.target.value })}>
                      <option value="GET">GET</option>
                      <option value="POST">POST</option>
                    </Select>
                  </FormField>
                  <FormField label="额度接口路径">
                    <Input
                      value={spec.quota?.path ?? ""}
                      onChange={(event) => setQuota({ path: event.target.value })}
                      className="mono"
                    />
                  </FormField>
                  <FormField label="额度类型">
                    <Select value={spec.quota?.type ?? "currency"} onChange={(event) => setQuota({ type: event.target.value })}>
                      <option value="currency">货币</option>
                      <option value="tokens">Token</option>
                      <option value="points">点数</option>
                      <option value="unlimited">不限</option>
                    </Select>
                  </FormField>
                  <FormField label="剩余字段路径">
                    <Input
                      value={spec.quota?.remaining ?? ""}
                      onChange={(event) => setQuota({ remaining: event.target.value })}
                      className="mono"
                      placeholder="data.balance"
                    />
                  </FormField>
                  <FormField label="总额字段路径">
                    <Input
                      value={spec.quota?.total ?? ""}
                      onChange={(event) => setQuota({ total: event.target.value })}
                      className="mono"
                    />
                  </FormField>
                  <FormField label="除数 (scale)">
                    <Input
                      type="number"
                      value={spec.quota?.scale ?? ""}
                      onChange={(event) => setQuota({ scale: Number(event.target.value) || undefined })}
                      className="mono"
                    />
                  </FormField>
                  <FormField label="币种">
                    <Input
                      value={spec.quota?.currency ?? ""}
                      onChange={(event) => setQuota({ currency: event.target.value })}
                      className="mono"
                    />
                  </FormField>
                </div>
                <Switch
                  checked={spec.supports_quota}
                  onCheckedChange={(checked) => update("supports_quota", checked)}
                  label="支持查询余额"
                  description="控制台会在渠道卡片与详情中显示余额。"
                />
              </FormSection>

              <FormSection id="plugin-resources" title="管理资源" description="账号池、用量桶等资源使用 JSON 声明，字段映射由插件定义。">
                <Textarea
                  aria-label="资源声明 JSON"
                  rows={8}
                  className="mono"
                  value={JSON.stringify(spec.resources ?? [], null, 2)}
                  onChange={(event) => {
                    try {
                      update("resources", JSON.parse(event.target.value));
                    } catch {
                      // 编辑中的 JSON 不完整时保留上一次有效结构
                    }
                  }}
                />
              </FormSection>

              <FormSection id="plugin-media" title="媒体生成">
                <div className="flex flex-wrap gap-4">
                  {["image", "video"].map((kind) => (
                    <Checkbox
                      key={kind}
                      checked={Boolean(spec.media?.kinds?.includes(kind))}
                      onCheckedChange={(checked) =>
                        update("media", {
                          ...spec.media,
                          kinds: checked
                            ? [...(spec.media?.kinds ?? []), kind]
                            : (spec.media?.kinds ?? []).filter((item) => item !== kind),
                        })
                      }
                      label={kind === "image" ? "图片" : "视频"}
                    />
                  ))}
                </div>
                <FormField label="媒体能力 JSON" hint="同步模式、端点、产物字段映射">
                  <Textarea
                    aria-label="媒体能力 JSON"
                    rows={6}
                    className="mono"
                    value={JSON.stringify(spec.media ?? {}, null, 2)}
                    onChange={(event) => {
                      try {
                        update("media", JSON.parse(event.target.value));
                      } catch {
                        // 同上
                      }
                    }}
                  />
                </FormField>
              </FormSection>
            </div>

            <aside className="space-y-4">
              <FormSection title="关联渠道">
                {linkedChannels.length === 0 ? (
                  <p className="text-[12px] text-ink-3">还没有渠道使用这个插件。</p>
                ) : (
                  <ul className="divide-y divide-line">
                    {linkedChannels.map((channel) => (
                      <li key={channel.id}>
                        <Link to={`/channels/${channel.id}`} className="flex items-center justify-between gap-2 py-1.5 text-[12px] hover:text-brand">
                          <span className="truncate">{channel.name}</span>
                          <StatusBadge status={{ label: channel.status === "active" ? "启用" : channel.status, tone: channel.status === "active" ? "ok" : "neutral" }} />
                        </Link>
                      </li>
                    ))}
                  </ul>
                )}
              </FormSection>
              <FormSection title="能力预览">
                <DescriptionList
                  columns={1}
                  items={[
                    { label: "插件 ID", value: spec.driver || "—", mono: true },
                    { label: "默认协议", value: spec.default_protocol, mono: true },
                    { label: "余额查询", value: spec.supports_quota ? "支持" : "不支持" },
                    { label: "管理资源", value: `${spec.resources?.length ?? 0} 个`, mono: true },
                    { label: "生成能力", value: spec.media?.kinds?.join(" / ") || "无" },
                  ]}
                />
              </FormSection>
              <FormSection title="当前定义">
                <CodeBlock code={JSON.stringify(spec, null, 2)} maxHeight={420} />
              </FormSection>
            </aside>
          </div>
        </TabPanel>

        <TabPanel value="json">
          <div className="space-y-3">
            <div className="flex items-center gap-2 text-[12px] text-ink-3">
              <FileJson className="h-4 w-4" />
              直接编辑完整清单。切换回表单前会先解析，解析失败会保留当前内容。
            </div>
            <Textarea
              aria-label="插件清单 JSON"
              rows={28}
              className="mono"
              value={jsonText}
              onChange={(event) => {
                setJsonText(event.target.value);
                setDirty(true);
                setJsonError(null);
              }}
            />
          </div>
        </TabPanel>
      </Tabs>

      <div className="sticky bottom-0 z-10 -mx-4 border-t border-line bg-canvas/95 px-4 py-3 backdrop-blur lg:-mx-6">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="flex flex-wrap items-center gap-2 text-[12px] text-ink-2">
            <span>{dirtyState ? "有未保存的修改" : "没有未保存的修改"}</span>
            {validation && (
              <StatusBadge status={validation.valid ? { label: "校验通过", tone: "ok" } : { label: "校验未通过", tone: "danger" }} />
            )}
          </div>
          <div className="flex items-center gap-2">
            <Button onClick={() => navigate("/plugins")}>取消</Button>
            <Button onClick={() => validate.mutate(spec)} loading={validate.isPending}>
              校验
            </Button>
            <Button
              variant="primary"
              loading={save.isPending}
              disabled={!dirtyState || !permissions.canWrite}
              title={writeBlocked}
              onClick={() => (mode === "json" ? saveFromJson() : save.mutate(spec))}
            >
              保存插件
            </Button>
          </div>
        </div>
      </div>

      <ConfirmDialog
        open={blocker.state === "blocked"}
        onOpenChange={(open) => {
          if (!open) blocker.reset?.();
        }}
        title="离开未保存的插件定义"
        message="当前修改还没有保存，离开会丢失。"
        tone="warn"
        confirmLabel="离开页面"
        onConfirm={() => blocker.proceed?.()}
      />
    </div>
  );
}
