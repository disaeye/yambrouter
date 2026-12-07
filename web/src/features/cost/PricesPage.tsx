import { useEffect, useMemo, useRef, useState } from "react";
import { Link, useSearchParams } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ArrowLeft, Pencil, Plus, Search, Trash2, Upload } from "lucide-react";
import { api } from "../../lib/api";
import { queryKeys } from "../../lib/query";
import { formatMoney } from "../../lib/format";
import { PageHeader } from "../../components/data/page";
import { COST_TABS, DomainTabs } from "../../components/data/section-tabs";
import { DataTable } from "../../components/data/table";
import type { Column } from "../../components/data/table";
import { Button } from "../../components/ui/button";
import { Input, FormField, Textarea } from "../../components/ui/field";
import { Dialog, ConfirmDialog } from "../../components/ui/dialog";
import { EmptyState, InlineAlert, PageError } from "../../components/ui/feedback";
import { Tabs, TabPanel } from "../../components/ui/tabs";
import { useToast } from "../../components/ui/toast";
import { useDebouncedValue } from "../../hooks";
import { readonlyReason, usePermissions } from "../../hooks/permissions";
import type { MediaRates, PriceRates } from "../../types";

interface PriceRow {
  model: string;
  rates: PriceRates;
}

interface MediaRow {
  kind: string;
  model: string;
  rates: MediaRates;
}

export default function PricesPage() {
  const [params, setParams] = useSearchParams();
  const queryClient = useQueryClient();
  const { toast } = useToast();
  const permissions = usePermissions();
  const writeBlocked = readonlyReason(permissions);
  const [tab, setTab] = useState(params.get("tab") === "media" ? "media" : "text");
  const [search, setSearch] = useState(params.get("q") ?? params.get("model") ?? "");
  const [editingText, setEditingText] = useState<PriceRow | null>(null);
  const [editingMedia, setEditingMedia] = useState<MediaRow | null>(null);
  const [deleteTarget, setDeleteTarget] = useState<{ kind: "text" | "media"; model: string; mediaKind?: string } | null>(null);
  const [bulkOpen, setBulkOpen] = useState(false);
  const [bulkText, setBulkText] = useState("");
  const [bulkResult, setBulkResult] = useState<{ saved: number; failures: string[] } | null>(null);
  const [lastSaved, setLastSaved] = useState<{ kind: "text" | "media"; model: string; summary: string } | null>(null);

  const reportQuery = useQuery({
    queryKey: queryKeys.cost(168),
    queryFn: () => api.getCostReport(168, 50),
  });
  const mediaQuery = useQuery({
    queryKey: queryKeys.mediaPrices,
    queryFn: () => api.getMediaPrices(),
  });

  const priceTable = reportQuery.data?.price_table;
  const textRows: PriceRow[] = useMemo(
    () => Object.entries(priceTable?.models ?? {}).map(([model, rates]) => ({ model, rates })),
    [priceTable?.models],
  );
  const mediaRows: MediaRow[] = useMemo(
    () =>
      Object.entries(mediaQuery.data?.models ?? {}).flatMap(([kind, models]) =>
        Object.entries(models).map(([model, rates]) => ({ kind, model, rates })),
      ),
    [mediaQuery.data?.models],
  );

  const unpricedModels = reportQuery.data?.report.unpriced_models ?? [];

  const openedPreset = useRef(false);
  const lastPreset = useRef<string | null>(null);
  const debouncedSearch = useDebouncedValue(search, 300);

  useEffect(() => {
    const next = new URLSearchParams(params);
    if (debouncedSearch.trim()) next.set("q", debouncedSearch.trim());
    else next.delete("q");
    if (next.toString() !== params.toString()) {
      setParams(next, { replace: true });
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [debouncedSearch]);

  useEffect(() => {
    const preset = params.get("model");
    if (!preset) return;
    if (lastPreset.current !== preset) {
      lastPreset.current = preset;
      setTab("text");
      setSearch(preset);
    }
    // A model that has no price row yet should open the editor directly, not
    // leave the operator staring at a filtered empty table. This check waits
    // for the price table, so it must not be gated by the search ref above.
    if (openedPreset.current || reportQuery.isPending || !reportQuery.data) return;
    openedPreset.current = true;
    if (reportQuery.data.price_table.models?.[preset]) return;
    setEditingText({ model: preset, rates: { input_per_m: 0, output_per_m: 0 } });
  }, [params, reportQuery.data, reportQuery.isPending]);

  const invalidate = async () => {
    await queryClient.invalidateQueries({ queryKey: queryKeys.prices });
    await queryClient.invalidateQueries({ queryKey: ["cost"] });
    await queryClient.invalidateQueries({ queryKey: queryKeys.mediaPrices });
  };

  const saveText = useMutation({
    mutationFn: (input: PriceRow) => api.upsertPrice(input.model, input.rates),
    onSuccess: async (_result, variables) => {
      setLastSaved({
        kind: "text",
        model: variables.model,
        summary: `输入 ${formatMoney(variables.rates.input_per_m)}/M · 输出 ${formatMoney(variables.rates.output_per_m)}/M`,
      });
      toast({ tone: "success", title: "文本模型价格已保存" });
      setEditingText(null);
      await invalidate();
    },
    onError: (error) =>
      toast({ tone: "error", title: "保存失败", description: error instanceof Error ? error.message : "未知错误" }),
  });

  const saveMedia = useMutation({
    mutationFn: (input: MediaRow) => api.upsertMediaPrice(input.kind, input.model, input.rates),
    onSuccess: async (_result, variables) => {
      setLastSaved({
        kind: "media",
        model: variables.model,
        summary: `${variables.kind} · 按件 ${variables.rates.per_item ?? "—"} · 按秒 ${variables.rates.per_second ?? "—"}`,
      });
      toast({ tone: "success", title: "生成价格已保存" });
      setEditingMedia(null);
      await invalidate();
    },
    onError: (error) =>
      toast({ tone: "error", title: "保存失败", description: error instanceof Error ? error.message : "未知错误" }),
  });

  const remove = useMutation({
    mutationFn: async () => {
      if (!deleteTarget) return;
      if (deleteTarget.kind === "text") await api.deletePrice(deleteTarget.model);
      else await api.deleteMediaPrice(deleteTarget.mediaKind ?? "", deleteTarget.model);
    },
    onSuccess: async () => {
      toast({ tone: "success", title: "价格条目已删除" });
      setDeleteTarget(null);
      await invalidate();
    },
    onError: (error) =>
      toast({ tone: "error", title: "删除失败", description: error instanceof Error ? error.message : "未知错误" }),
  });

  const [bulkSaving, setBulkSaving] = useState(false);

  const importBulk = async () => {
    setBulkResult(null);
    setBulkSaving(true);
    try {
      const parsed = JSON.parse(bulkText) as Record<string, PriceRates> | { model: string; rates: PriceRates }[];
      const entries = Array.isArray(parsed)
        ? parsed
        : Object.entries(parsed).map(([model, rates]) => ({ model, rates }));
      const failures: string[] = [];
      let saved = 0;
      for (const entry of entries) {
        try {
          await api.upsertPrice(entry.model, entry.rates);
          saved += 1;
        } catch (error) {
          failures.push(`${entry.model}: ${error instanceof Error ? error.message : "未知错误"}`);
        }
      }
      setBulkResult({ saved, failures });
      await invalidate();
      toast({
        tone: failures.length > 0 ? "info" : "success",
        title: `已导入 ${saved} 条价格`,
        description: failures.length > 0 ? `${failures.length} 条失败，见导入结果` : undefined,
      });
    } catch (error) {
      setBulkResult({ saved: 0, failures: [error instanceof Error ? error.message : "JSON 无法解析"] });
    } finally {
      setBulkSaving(false);
    }
  };

  const textColumns: Column<PriceRow>[] = [
    {
      id: "model",
      header: "模型",
      cell: (row) => (
        <div className="flex items-center gap-2">
          <span className="mono text-[13px] text-ink">{row.model}</span>
          {unpricedModels.includes(row.model) && (
            <span className="rounded-full border border-warn/30 bg-warn/10 px-1.5 text-[11px] text-warn">未定价</span>
          )}
        </div>
      ),
    },
    { id: "input", header: "输入 / 百万", align: "right", cell: (row) => <span className="mono">{formatMoney(row.rates.input_per_m)}</span> },
    { id: "output", header: "输出 / 百万", align: "right", cell: (row) => <span className="mono">{formatMoney(row.rates.output_per_m)}</span> },
    {
      id: "cache",
      header: "缓存读 / 写",
      align: "right",
      cell: (row) => (
        <span className="mono">
          {row.rates.cache_read_per_m ? formatMoney(row.rates.cache_read_per_m) : "—"} /{" "}
          {row.rates.cache_write_per_m ? formatMoney(row.rates.cache_write_per_m) : "—"}
        </span>
      ),
    },
    {
      id: "scope",
      header: "币种 / 生效",
      cell: (row) => (
        <span className="mono text-[12px] text-ink-3">
          {row.rates.currency ?? "表默认"}
          {row.rates.effective_from ? ` · ${row.rates.effective_from}` : ""}
        </span>
      ),
    },
    {
      id: "actions",
      header: <span className="sr-only">操作</span>,
      align: "right",
      cell: (row) => (
        <div className="flex justify-end gap-2">
          <button type="button" className="text-[12px] text-brand hover:underline disabled:cursor-not-allowed disabled:opacity-40" disabled={!permissions.canWrite} title={writeBlocked} onClick={() => setEditingText(row)}>
            <Pencil className="mr-1 inline h-3 w-3" />
            编辑
          </button>
          <button
            type="button"
            className="text-[12px] text-danger hover:underline disabled:cursor-not-allowed disabled:opacity-40"
            disabled={!permissions.canWrite}
            title={writeBlocked}
            onClick={() => setDeleteTarget({ kind: "text", model: row.model })}
          >
            <Trash2 className="mr-1 inline h-3 w-3" />
            删除
          </button>
        </div>
      ),
    },
  ];

  const mediaColumns: Column<MediaRow>[] = [
    { id: "model", header: "模型", cell: (row) => <span className="mono text-ink">{row.model}</span> },
    { id: "kind", header: "类型", cell: (row) => row.kind },
    {
      id: "per_item",
      header: "按件",
      align: "right",
      cell: (row) => <span className="mono">{row.rates.per_item ? formatMoney(row.rates.per_item) : "—"}</span>,
    },
    {
      id: "per_second",
      header: "按秒",
      align: "right",
      cell: (row) => <span className="mono">{row.rates.per_second ? formatMoney(row.rates.per_second) : "—"}</span>,
    },
    {
      id: "per_token",
      header: "按千 Token",
      align: "right",
      cell: (row) => <span className="mono">{row.rates.per_kilo_token ? formatMoney(row.rates.per_kilo_token) : "—"}</span>,
    },
    {
      id: "actions",
      header: <span className="sr-only">操作</span>,
      align: "right",
      cell: (row) => (
        <div className="flex justify-end gap-2">
          <button type="button" className="text-[12px] text-brand hover:underline disabled:cursor-not-allowed disabled:opacity-40" disabled={!permissions.canWrite} title={writeBlocked} onClick={() => setEditingMedia(row)}>
            编辑
          </button>
          <button
            type="button"
            className="text-[12px] text-danger hover:underline disabled:cursor-not-allowed disabled:opacity-40"
            disabled={!permissions.canWrite}
            title={writeBlocked}
            onClick={() => setDeleteTarget({ kind: "media", model: row.model, mediaKind: row.kind })}
          >
            删除
          </button>
        </div>
      ),
    },
  ];

  if (reportQuery.isError) {
    return <PageError message={reportQuery.error.message} onRetry={() => void reportQuery.refetch()} />;
  }

  const filteredText = textRows.filter((row) => row.model.toLowerCase().includes(search.trim().toLowerCase()));
  const filteredMedia = mediaRows.filter((row) => row.model.toLowerCase().includes(search.trim().toLowerCase()));
  const backHours = params.get("hours") ?? "24";
  const backDimension = params.get("dimension") ?? "model";
  const backTo = `/cost?hours=${encodeURIComponent(backHours)}&dimension=${encodeURIComponent(backDimension)}`;

  return (
    <div className="space-y-4">
      <DomainTabs items={COST_TABS} ariaLabel="成本与配额视图切换" />
      <PageHeader
        title="价格表"
        description="文本模型按百万 Token 计价，生成任务按件或按秒计价。未命中的模型不会按零计算。"
        breadcrumbs={[{ label: "成本分析", to: "/cost" }, { label: "价格表" }]}
        meta={<span>修改后立即对新请求生效</span>}
        actions={
          <>
            <Link
              to={backTo}
              className="inline-flex h-8 items-center gap-1.5 rounded-[var(--radius-control)] border border-line bg-surface px-3 text-[12px] text-ink-2 hover:text-ink"
            >
              <ArrowLeft className="h-3.5 w-3.5" />
              返回报表
            </Link>
            <Button
              size="sm"
              icon={<Upload className="h-3.5 w-3.5" />}
              disabled={!permissions.canWrite}
              title={writeBlocked}
              onClick={() => setBulkOpen(true)}
            >
              批量导入
            </Button>
            <Button
              size="sm"
              variant="primary"
              icon={<Plus className="h-3.5 w-3.5" />}
              disabled={!permissions.canWrite}
              title={writeBlocked}
              onClick={() =>
                tab === "text"
                  ? setEditingText({ model: "", rates: { input_per_m: 0, output_per_m: 0 } })
                  : setEditingMedia({ kind: "image", model: "", rates: { per_item: 0 } })
              }
            >
              新增价格
            </Button>
          </>
        }
      />

      {!permissions.canWrite && (
        <InlineAlert tone="warn" title="只读令牌">
          {writeBlocked}。可以查看价格与未定价模型，但不能修改价格表。
        </InlineAlert>
      )}

      {lastSaved && (
        <InlineAlert
          tone="success"
          title={`已保存价格：${lastSaved.model}`}
          action={
            <Link
              to={backTo}
              className="inline-flex h-8 items-center gap-1 rounded-[var(--radius-control)] border border-ok/40 bg-ok/10 px-3 text-[12px] text-ok"
            >
              返回报表验证
            </Link>
          }
        >
          {lastSaved.summary}
        </InlineAlert>
      )}

      {unpricedModels.length > 0 && (
        <InlineAlert tone="warn" title={`${unpricedModels.length} 个模型还没有价格`}>
          这些模型的请求会标记为未定价，金额不参与合计。点击模型名可以快速补价。
        </InlineAlert>
      )}

      <Tabs
        value={tab}
        onValueChange={(value) => {
          setTab(value);
          const next = new URLSearchParams(params);
          next.set("tab", value);
          setParams(next, { replace: true });
        }}
        items={[
          { id: "text", label: "文本模型", count: textRows.length },
          { id: "media", label: "生成价格", count: mediaRows.length },
        ]}
      >
        <div className="mb-3 mt-3 max-w-sm">
          <div className="relative">
            <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-ink-3" />
            <Input value={search} onChange={(event) => setSearch(event.target.value)} placeholder="搜索模型" aria-label="搜索模型价格" className="pl-8" />
          </div>
        </div>

        <TabPanel value="text">
          <section className="overflow-hidden rounded-[var(--radius-panel)] border border-line bg-surface">
            <DataTable
              columns={textColumns}
              rows={filteredText}
              rowKey={(row) => row.model}
              loading={reportQuery.isPending}
              empty={<EmptyState title="价格表为空" description="新增一条价格后，新请求即可计价。" />}
            />
          </section>
        </TabPanel>

        <TabPanel value="media">
          <section className="overflow-hidden rounded-[var(--radius-panel)] border border-line bg-surface">
            <DataTable
              columns={mediaColumns}
              rows={filteredMedia}
              rowKey={(row) => `${row.kind}-${row.model}`}
              loading={mediaQuery.isPending}
              empty={<EmptyState title="还没有生成价格条目" description="新增图片或视频生成模型价格后即可估算任务费用。" />}
            />
          </section>
        </TabPanel>
      </Tabs>

      <TextPriceDialog
        value={editingText}
        onOpenChange={(open) => !open && setEditingText(null)}
        onSave={(row) => saveText.mutate(row)}
        saving={saveText.isPending}
        unpriced={unpricedModels}
      />

      <MediaPriceDialog
        value={editingMedia}
        onOpenChange={(open) => !open && setEditingMedia(null)}
        onSave={(row) => saveMedia.mutate(row)}
        saving={saveMedia.isPending}
      />

      <Dialog
        open={bulkOpen}
        onOpenChange={(open) => {
          setBulkOpen(open);
          if (!open) setBulkResult(null);
        }}
        title="批量导入文本价格"
        description="JSON 对象（模型 → 价格）或数组（model + rates）。逐条导入，失败项单独列出。"
        size="lg"
        footer={
          <>
            <Button onClick={() => setBulkOpen(false)}>关闭</Button>
            <Button
              variant="primary"
              loading={bulkSaving}
              disabled={!bulkText.trim()}
              onClick={() => void importBulk()}
            >
              导入
            </Button>
          </>
        }
      >
        <div className="space-y-3">
          <Textarea
            aria-label="批量价格 JSON"
            rows={12}
            className="mono"
            value={bulkText}
            onChange={(event) => setBulkText(event.target.value)}
            placeholder={'{\n  "claude-3-7-sonnet": {"input_per_m": 3, "output_per_m": 15},\n  "gpt-4o": {"input_per_m": 2.5, "output_per_m": 10}\n}'}
          />
          {bulkResult && (
            <InlineAlert
              tone={bulkResult.failures.length > 0 ? "warn" : "success"}
              title={`已导入 ${bulkResult.saved} 条，失败 ${bulkResult.failures.length} 条`}
            >
              {bulkResult.failures.length > 0 && (
                <ul className="space-y-0.5">
                  {bulkResult.failures.map((failure) => (
                    <li key={failure}>{failure}</li>
                  ))}
                </ul>
              )}
            </InlineAlert>
          )}
        </div>
      </Dialog>

      <ConfirmDialog
        open={Boolean(deleteTarget)}
        onOpenChange={(open) => !open && setDeleteTarget(null)}
        title="删除价格条目"
        message={`确定删除「${deleteTarget?.model ?? ""}」的价格吗？`}
        impact={["删除后该模型的新请求会被标记为未定价", "历史请求的费用记录不会改变"]}
        confirmLabel="确认删除"
        loading={remove.isPending}
        onConfirm={() => remove.mutate()}
      />
    </div>
  );
}

function TextPriceDialog({
  value,
  onOpenChange,
  onSave,
  saving,
  unpriced,
}: {
  value: PriceRow | null;
  onOpenChange: (open: boolean) => void;
  onSave: (row: PriceRow) => void;
  saving: boolean;
  unpriced: string[];
}) {
  const [model, setModel] = useState("");
  const [input, setInput] = useState("0");
  const [output, setOutput] = useState("0");
  const [cacheRead, setCacheRead] = useState("");
  const [cacheWrite, setCacheWrite] = useState("");
  const [reasoning, setReasoning] = useState("");
  const [currency, setCurrency] = useState("");
  const [effectiveFrom, setEffectiveFrom] = useState("");

  useEffect(() => {
    if (!value) return;
    setModel(value.model);
    setInput(String(value.rates.input_per_m ?? 0));
    setOutput(String(value.rates.output_per_m ?? 0));
    setCacheRead(value.rates.cache_read_per_m ? String(value.rates.cache_read_per_m) : "");
    setCacheWrite(value.rates.cache_write_per_m ? String(value.rates.cache_write_per_m) : "");
    setReasoning(value.rates.reasoning_per_m ? String(value.rates.reasoning_per_m) : "");
    setCurrency(value.rates.currency ?? "");
    setEffectiveFrom(value.rates.effective_from ?? "");
  }, [value]);

  return (
    <Dialog
      open={Boolean(value)}
      onOpenChange={onOpenChange}
      title={value?.model ? "编辑文本模型价格" : "新增文本模型价格"}
      description="单位：美元 / 百万 Token。留空的缓存与推理价格表示不支持该维度。"
      size="md"
      footer={
        <>
          <Button onClick={() => onOpenChange(false)}>取消</Button>
          <Button
            variant="primary"
            loading={saving}
            disabled={!model.trim()}
            onClick={() =>
              onSave({
                model: model.trim(),
                rates: {
                  input_per_m: Number(input) || 0,
                  output_per_m: Number(output) || 0,
                  cache_read_per_m: cacheRead.trim() ? Number(cacheRead) : undefined,
                  cache_write_per_m: cacheWrite.trim() ? Number(cacheWrite) : undefined,
                  reasoning_per_m: reasoning.trim() ? Number(reasoning) : undefined,
                  currency: currency.trim() ? currency.trim().toUpperCase() : undefined,
                  effective_from: effectiveFrom.trim() || undefined,
                },
              })
            }
          >
            保存价格
          </Button>
        </>
      }
    >
      <div className="space-y-3">
        <FormField label="模型" required hint={unpriced.length > 0 ? `未定价：${unpriced.slice(0, 5).join("、")}` : undefined}>
          <Input value={model} onChange={(event) => setModel(event.target.value)} className="mono" placeholder="claude-3-7-sonnet" />
        </FormField>
        <div className="grid grid-cols-2 gap-3">
          <FormField label="输入价格">
            <Input value={input} onChange={(event) => setInput(event.target.value)} inputMode="decimal" className="mono" />
          </FormField>
          <FormField label="输出价格">
            <Input value={output} onChange={(event) => setOutput(event.target.value)} inputMode="decimal" className="mono" />
          </FormField>
          <FormField label="缓存读取">
            <Input value={cacheRead} onChange={(event) => setCacheRead(event.target.value)} inputMode="decimal" className="mono" />
          </FormField>
          <FormField label="缓存写入">
            <Input value={cacheWrite} onChange={(event) => setCacheWrite(event.target.value)} inputMode="decimal" className="mono" />
          </FormField>
          <FormField label="推理 Token">
            <Input value={reasoning} onChange={(event) => setReasoning(event.target.value)} inputMode="decimal" className="mono" />
          </FormField>
          <FormField label="币种" hint="留空使用价格表默认币种；仅用于展示">
            <Input value={currency} onChange={(event) => setCurrency(event.target.value)} placeholder="USD" className="mono" />
          </FormField>
          <FormField label="生效日期" hint="记录价格开始适用的时间">
            <Input type="date" value={effectiveFrom} onChange={(event) => setEffectiveFrom(event.target.value)} className="mono" />
          </FormField>
        </div>
      </div>
    </Dialog>
  );
}

function MediaPriceDialog({
  value,
  onOpenChange,
  onSave,
  saving,
}: {
  value: MediaRow | null;
  onOpenChange: (open: boolean) => void;
  onSave: (row: MediaRow) => void;
  saving: boolean;
}) {
  const [kind, setKind] = useState("image");
  const [model, setModel] = useState("");
  const [perItem, setPerItem] = useState("0");
  const [perSecond, setPerSecond] = useState("");
  const [perKiloToken, setPerKiloToken] = useState("");

  useEffect(() => {
    if (!value) return;
    setKind(value.kind || "image");
    setModel(value.model);
    setPerItem(value.rates.per_item ? String(value.rates.per_item) : "");
    setPerSecond(value.rates.per_second ? String(value.rates.per_second) : "");
    setPerKiloToken(value.rates.per_kilo_token ? String(value.rates.per_kilo_token) : "");
  }, [value]);

  return (
    <Dialog
      open={Boolean(value)}
      onOpenChange={onOpenChange}
      title="生成价格"
      description="图片按件，视频按秒；计价单位与币种由价格表统一。"
      size="md"
      footer={
        <>
          <Button onClick={() => onOpenChange(false)}>取消</Button>
          <Button
            variant="primary"
            loading={saving}
            disabled={!model.trim()}
            onClick={() =>
              onSave({
                kind,
                model: model.trim(),
                rates: {
                  per_item: perItem.trim() ? Number(perItem) : undefined,
                  per_second: perSecond.trim() ? Number(perSecond) : undefined,
                  per_kilo_token: perKiloToken.trim() ? Number(perKiloToken) : undefined,
                },
              })
            }
          >
            保存价格
          </Button>
        </>
      }
    >
      <div className="space-y-3">
        <div className="grid grid-cols-2 gap-3">
          <FormField label="类型">
            <select
              value={kind}
              onChange={(event) => setKind(event.target.value)}
              className="h-9 w-full rounded-[var(--radius-control)] border border-line bg-surface px-2.5 text-[13px]"
            >
              <option value="image">图片</option>
              <option value="video">视频</option>
            </select>
          </FormField>
          <FormField label="模型" required>
            <Input value={model} onChange={(event) => setModel(event.target.value)} className="mono" />
          </FormField>
          <FormField label="按件">
            <Input value={perItem} onChange={(event) => setPerItem(event.target.value)} inputMode="decimal" className="mono" />
          </FormField>
          <FormField label="按秒">
            <Input value={perSecond} onChange={(event) => setPerSecond(event.target.value)} inputMode="decimal" className="mono" />
          </FormField>
          <FormField label="按千 Token">
            <Input value={perKiloToken} onChange={(event) => setPerKiloToken(event.target.value)} inputMode="decimal" className="mono" />
          </FormField>
        </div>
      </div>
    </Dialog>
  );
}
