import { useEffect, useMemo, useRef, useState } from "react";
import type { MouseEvent as ReactMouseEvent } from "react";
import { useSearchParams } from "react-router-dom";
import { useMutation, useQuery } from "@tanstack/react-query";
import {
  Bot,
  ImagePlus,
  KeyRound,
  Loader2,
  Send,
  Square,
  Trash2,
  Wrench,
} from "lucide-react";
import { api } from "../../lib/api";
import { queryKeys } from "../../lib/query";
import { formatDuration, formatTokens } from "../../lib/format";
import { PageHeader } from "../../components/data/page";
import { CopyValue, CodeBlock, DescriptionList, StatusBadge, ProgressMeter } from "../../components/data/display";
import { Button } from "../../components/ui/button";
import { Input, Select, Switch, Textarea } from "../../components/ui/field";
import { Drawer } from "../../components/ui/dialog";
import { InlineAlert } from "../../components/ui/feedback";
import { Tabs, TabPanel } from "../../components/ui/tabs";
import { useToast } from "../../components/ui/toast";
import { usePersistentState } from "../../hooks";
import { PROTOCOLS, protocolMeta } from "../../playground/protocols";
import { runTurn } from "../../playground/run";
import { runLocalTool } from "../../playground/tools";
import type { ProtocolId, TurnConfig, TurnMessage, TurnResult } from "../../playground/types";

function readImage(file: File): Promise<{ mime: string; dataUrl: string }> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => resolve({ mime: file.type, dataUrl: String(reader.result) });
    reader.onerror = () => reject(reader.error);
    reader.readAsDataURL(file);
  });
}

export default function PlaygroundPage() {
  const { toast } = useToast();
  const [searchParams] = useSearchParams();
  const [protocol, setProtocol] = useState<ProtocolId>("anthropic.messages");
  const [model, setModel] = useState(() => searchParams.get("model") ?? "");
  const [sessionId, setSessionId] = useState("");
  const [strategy, setStrategy] = useState("weight");
  const [temperature, setTemperature] = useState("0.7");
  const [maxTokens, setMaxTokens] = useState("1024");
  const [stream, setStream] = useState(true);
  const [customBody, setCustomBody] = useState("");
  const [useCustomBody, setUseCustomBody] = useState(false);
  const [messages, setMessages] = useState<TurnMessage[]>([]);
  const [input, setInput] = useState("");
  const [running, setRunning] = useState(false);
  const [liveText, setLiveText] = useState("");
  const [result, setResult] = useState<TurnResult | null>(null);
  const [inspectorOpen, setInspectorOpen] = useState(false);
  const [inspectorTab, setInspectorTab] = useState("request");
  const [burst, setBurst] = useState("1");
  const [burstSummary, setBurstSummary] = useState<string | null>(null);
  const [burstProgress, setBurstProgress] = useState<{ done: number; total: number } | null>(null);
  const [attachment, setAttachment] = useState<{ mime: string; dataUrl: string } | null>(null);
  const [inspectorInline, setInspectorInline] = usePersistentState("yamb_playground_inspector_inline", true);
  const [inspectorWidth, setInspectorWidth] = usePersistentState("yamb_playground_inspector_width", 380);
  const [isWide, setIsWide] = useState(
    () => typeof window !== "undefined" && window.matchMedia("(min-width: 1280px)").matches,
  );
  const fileInputRef = useRef<HTMLInputElement | null>(null);
  const abortRef = useRef<AbortController | null>(null);
  const autoEnsuredRef = useRef(false);

  useEffect(() => {
    const media = window.matchMedia("(min-width: 1280px)");
    const onChange = () => setIsWide(media.matches);
    media.addEventListener("change", onChange);
    return () => media.removeEventListener("change", onChange);
  }, []);

  const keyMutation = useMutation({
    mutationFn: () => api.ensurePlaygroundKey(),
  });

  useEffect(() => {
    if (autoEnsuredRef.current) return;
    autoEnsuredRef.current = true;
    keyMutation.mutate();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const providersQuery = useQuery({ queryKey: queryKeys.providers, queryFn: () => api.getProviders() });
  const models = useMemo(() => {
    const raw = providersQuery.data;
    const list = Array.isArray(raw) ? raw : (raw?.items ?? []);
    const set = new Set<string>();
    for (const provider of list) {
      for (const name of (provider.models_supported ?? "").split(/[,\s]+/)) {
        const clean = name.trim();
        if (clean && clean !== "*") set.add(clean);
      }
    }
    return [...set].sort();
  }, [providersQuery.data]);

  const decisionQuery = useQuery({
    queryKey: queryKeys.logs({ request_id: result?.requestId ?? "", limit: 1 }),
    queryFn: () => api.getLogs({ request_id: result?.requestId ?? "", limit: 1 }),
    enabled: Boolean(result?.requestId) && inspectorTab === "decision",
  });

  const buildConfig = (
    text: string,
    history: TurnMessage[],
    image?: { mime: string; dataUrl: string },
    keyOverride?: string,
  ): TurnConfig => ({
    protocol,
    key: keyOverride ?? keyMutation.data?.key ?? "",
    model: model || models[0] || "",
    system: "",
    messages: [...history, { role: "user", text, image }],
    tools: [],
    stream,
    temperature: temperature.trim() ? Number(temperature) : undefined,
    maxTokens: Number(maxTokens) || 1024,
    sessionId,
    strategy,
    customBody: useCustomBody ? customBody : undefined,
  });

  const send = async () => {
    if (!input.trim() || running) return;
    let activeKey = keyMutation.data?.key;
    if (!activeKey) {
      try {
        const ensured = await keyMutation.mutateAsync();
        activeKey = ensured.key;
      } catch (err) {
        toast({
          tone: "error",
          title: "调试密钥准备失败",
          description: err instanceof Error ? err.message : "请确认已配置有效的控制台管理令牌",
        });
        return;
      }
    }
    const text = input.trim();
    const image = attachment ?? undefined;
    const burstCount = Math.max(1, Math.min(10, Number(burst) || 1));
    setRunning(true);
    setLiveText("");
    setResult(null);
    setBurstSummary(null);
    const controller = new AbortController();
    abortRef.current = controller;
    const history = messages;

    try {
      if (burstCount > 1) {
        const started = performance.now();
        setBurstProgress({ done: 0, total: burstCount });
        let done = 0;
        const results = await Promise.all(
          Array.from({ length: burstCount }, () =>
            runTurn(buildConfig(text, history, image, activeKey), {}, controller.signal).then((item) => {
              done += 1;
              setBurstProgress({ done, total: burstCount });
              return item;
            }),
          ),
        );
        const ok = results.filter((item) => !item.error).length;
        setBurstSummary(
          `${burstCount} 个并发请求：${ok} 成功，${burstCount - ok} 失败，总耗时 ${formatDuration(
            Math.round(performance.now() - started),
          )}`,
        );
        setBurstProgress(null);
        setResult(results[0] ?? null);
        setAttachment(null);
        return;
      }

      let currentMessages = [...history, { role: "user", text, image } as TurnMessage];
      let turnResult = await runTurn(
        buildConfig(text, history, image, activeKey),
        {
          onFrame: (_frame, update) => {
            setLiveText((current) => `${current}${update.text ?? ""}`);
          },
        },
        controller.signal,
      );

      // 工具调用回环：最多继续三轮，避免模型反复要求工具导致无限循环。
      for (let round = 0; round < 3 && turnResult.toolCalls.length > 0 && !turnResult.error; round += 1) {
        const toolResults = turnResult.toolCalls.map(runLocalTool);
        currentMessages = [
          ...currentMessages,
          {
            role: "assistant",
            text: turnResult.text,
            reasoning: turnResult.reasoning,
            toolCalls: turnResult.toolCalls,
          },
          { role: "tool", results: toolResults },
        ];
        turnResult = await runTurn(
          { ...buildConfig(text, currentMessages.slice(0, -1), undefined, activeKey), messages: currentMessages },
          {},
          controller.signal,
        );
      }

      setResult(turnResult);
      setMessages([
        ...currentMessages,
        { role: "assistant", text: turnResult.text, reasoning: turnResult.reasoning, result: turnResult },
      ]);
      setInput("");
      setAttachment(null);
      if (turnResult.error) {
        toast({ tone: "error", title: "请求失败", description: turnResult.error });
      }
    } catch (error) {
      toast({ tone: "error", title: "请求失败", description: error instanceof Error ? error.message : "未知错误" });
    } finally {
      setRunning(false);
      abortRef.current = null;
    }
  };

  const meta = protocolMeta(protocol);

  const beginResize = (event: ReactMouseEvent<HTMLDivElement>) => {
    event.preventDefault();
    const startX = event.clientX;
    const startWidth = inspectorWidth;
    const onMove = (move: MouseEvent) => {
      setInspectorWidth(Math.max(320, Math.min(680, startWidth - (move.clientX - startX))));
    };
    const onUp = () => {
      window.removeEventListener("mousemove", onMove);
      window.removeEventListener("mouseup", onUp);
    };
    window.addEventListener("mousemove", onMove);
    window.addEventListener("mouseup", onUp);
  };

  return (
    <div className="space-y-4">
      <PageHeader
        title="对话调试"
        description="真实下游客户端：请求经过网关的鉴权、路由、容灾、计费与审计，右侧同步显示请求体、事件流与决策。"
        meta={
          <>
            <span className="mono">{meta.path}</span>
            {keyMutation.data && <span>调试密钥 {keyMutation.data.name}</span>}
          </>
        }
        actions={
          <>
            <Button
              size="sm"
              icon={<KeyRound className="h-3.5 w-3.5" />}
              loading={keyMutation.isPending}
              onClick={() => keyMutation.mutate()}
            >
              {keyMutation.data ? "重新准备调试密钥" : "准备调试密钥"}
            </Button>
            <Button
              size="sm"
              icon={<Trash2 className="h-3.5 w-3.5" />}
              onClick={() => {
                setMessages([]);
                setResult(null);
                setLiveText("");
              }}
              disabled={messages.length === 0 && !liveText}
            >
              清空会话
            </Button>
          </>
        }
      />

      {keyMutation.isError && (
        <InlineAlert
          tone="danger"
          title="无法自动获取调试密钥"
          action={
            <Button size="sm" onClick={() => keyMutation.mutate()} loading={keyMutation.isPending}>
              重试准备调试密钥
            </Button>
          }
        >
          {keyMutation.error instanceof Error ? keyMutation.error.message : "请检查控制面管理令牌后重试"}
        </InlineAlert>
      )}

      <div
        className="grid gap-4"
        style={{
          gridTemplateColumns: isWide
            ? inspectorInline
              ? `280px minmax(0,1fr) ${inspectorWidth}px`
              : "280px minmax(0,1fr)"
            : "1fr",
        }}
      >
        <aside className="space-y-3">
          <section className="space-y-3 rounded-[var(--radius-panel)] border border-line bg-surface p-4">
            <h2 className="text-[13px] font-medium text-ink">连接</h2>
            <label className="block text-[12px] text-ink-2">
              入口协议
              <Select value={protocol} onChange={(event) => setProtocol(event.target.value as ProtocolId)} className="mt-1">
                {PROTOCOLS.map((item) => (
                  <option key={item.id} value={item.id}>
                    {item.label}
                  </option>
                ))}
              </Select>
            </label>
            <label className="block text-[12px] text-ink-2">
              模型
              <Input
                list="playground-models"
                value={model}
                onChange={(event) => setModel(event.target.value)}
                placeholder={models[0] ?? "claude-3-7-sonnet"}
                className="mono mt-1"
              />
              <datalist id="playground-models">
                {models.map((name) => (
                  <option key={name} value={name} />
                ))}
              </datalist>
            </label>
            <label className="block text-[12px] text-ink-2">
              Session ID
              <Input value={sessionId} onChange={(event) => setSessionId(event.target.value)} className="mono mt-1" />
            </label>
            <label className="block text-[12px] text-ink-2">
              路由策略
              <Select value={strategy} onChange={(event) => setStrategy(event.target.value)} className="mt-1">
                <option value="weight">默认权重</option>
                <option value="plan_first">套餐窗口优先</option>
                <option value="latency">延迟最低</option>
                <option value="cost">成本最低</option>
              </Select>
            </label>
          </section>

          <section className="space-y-3 rounded-[var(--radius-panel)] border border-line bg-surface p-4">
            <h2 className="text-[13px] font-medium text-ink">参数</h2>
            <div className="grid grid-cols-2 gap-2">
              <label className="block text-[12px] text-ink-2">
                温度
                <Input value={temperature} onChange={(event) => setTemperature(event.target.value)} inputMode="decimal" className="mono mt-1" />
              </label>
              <label className="block text-[12px] text-ink-2">
                最大 Token
                <Input value={maxTokens} onChange={(event) => setMaxTokens(event.target.value)} inputMode="numeric" className="mono mt-1" />
              </label>
            </div>
            <Switch checked={stream} onCheckedChange={setStream} label="流式输出" />
          </section>
        </aside>

        <section className="flex min-h-[560px] min-w-0 flex-col rounded-[var(--radius-panel)] border border-line bg-surface">
          <div className="flex items-center justify-between border-b border-line px-4 py-2.5">
            <div className="flex items-center gap-2 text-[12px] text-ink-2">
              <Bot className="h-4 w-4 text-brand" />
              {model || "未选择模型"}
              <span className="text-ink-3">· {meta.short}</span>
            </div>
            <Button
              size="sm"
              onClick={() => (isWide ? setInspectorInline((value) => !value) : setInspectorOpen(true))}
              icon={<Wrench className="h-3.5 w-3.5" />}
            >
              {isWide && inspectorInline ? "收起检查器" : "检查器"}
            </Button>
          </div>

          <div className="min-h-0 flex-1 space-y-3 overflow-y-auto px-4 py-3">
            {messages.length === 0 && !liveText && (
              <div className="flex h-40 flex-col items-center justify-center gap-2 text-center">
                <Bot className="h-6 w-6 text-ink-3" />
                <p className="text-[13px] text-ink-2">发送一条消息开始调试</p>
                <p className="max-w-sm text-[12px] text-ink-3">
                  请求会作为真实客户端经过网关，响应、工具调用、事件与路由决策都会保留在本次会话。
                </p>
              </div>
            )}

            {messages.map((message, index) => {
              if (message.role === "tool") {
                return (
                  <div key={index} className="rounded-[var(--radius-panel)] border border-warn/30 bg-warn/5 px-3 py-2">
                    <p className="text-[12px] font-medium text-warn">工具结果</p>
                    <CodeBlock code={JSON.stringify(message.results, null, 2)} maxHeight={180} />
                  </div>
                );
              }
              if (message.role === "user") {
                return (
                  <div key={index} className="flex justify-end">
                    <div className="max-w-[85%] rounded-[var(--radius-panel)] bg-brand px-3 py-2 text-[13px] text-on-brand">
                      {message.text}
                    </div>
                  </div>
                );
              }
              return (
                <div key={index} className="max-w-[92%] space-y-1.5">
                  {message.reasoning && (
                    <details className="rounded-[var(--radius-panel)] border border-line bg-surface-2/50 px-3 py-2">
                      <summary className="cursor-pointer text-[12px] text-ink-3">思考过程</summary>
                      <p className="mt-1 whitespace-pre-wrap text-[12px] text-ink-2">{message.reasoning}</p>
                    </details>
                  )}
                  <div className="rounded-[var(--radius-panel)] border border-line bg-surface-2/50 px-3 py-2 text-[13px] leading-relaxed text-ink whitespace-pre-wrap">
                    {message.text || "（空响应）"}
                  </div>
                  {message.result && (
                    <p className="mono text-[12px] text-ink-3">
                      {message.result.status} · {formatDuration(message.result.totalMs)} ·{" "}
                      {formatTokens(message.result.usage.input + message.result.usage.output)} tokens
                      {message.result.requestId ? ` · ${message.result.requestId}` : ""}
                    </p>
                  )}
                </div>
              );
            })}

            {running && liveText && (
              <div className="max-w-[92%] rounded-[var(--radius-panel)] border border-line bg-surface-2/50 px-3 py-2 text-[13px] leading-relaxed text-ink whitespace-pre-wrap">
                {liveText}
                <Loader2 className="ml-1 inline h-3 w-3 animate-spin text-brand" />
              </div>
            )}
          </div>

          <details className="border-t border-line px-4 py-2">
            <summary className="cursor-pointer text-[12px] font-medium text-ink-2">高级运行</summary>
            <div className="mt-2 space-y-2">
              <label className="block text-[12px] text-ink-2">
                并发数量
                <Input
                  value={burst}
                  onChange={(event) => setBurst(event.target.value)}
                  inputMode="numeric"
                  className="mt-1 w-24"
                />
              </label>
              {burstProgress && (
                <ProgressMeter
                  value={(burstProgress.done / Math.max(1, burstProgress.total)) * 100}
                  label={`并发进度 ${burstProgress.done}/${burstProgress.total}`}
                />
              )}
              {burstSummary && <p className="text-[12px] text-ink-2">{burstSummary}</p>}
              <Switch checked={useCustomBody} onCheckedChange={setUseCustomBody} label="自定义请求体" />
              {useCustomBody && (
                <Textarea
                  value={customBody}
                  onChange={(event) => setCustomBody(event.target.value)}
                  rows={6}
                  placeholder='{"model":"...","messages":[...]}'
                  className="mono"
                />
              )}
            </div>
          </details>

          <div className="border-t border-line p-3">
            {attachment && (
              <div className="mb-2 flex items-center gap-2 rounded-[5px] border border-line p-1.5">
                <img src={attachment.dataUrl} alt="待发送图片" className="h-10 w-10 rounded object-cover" />
                <span className="mono text-[12px] text-ink-3">{attachment.mime}</span>
                <button
                  type="button"
                  className="ml-auto text-[12px] text-danger hover:underline"
                  onClick={() => setAttachment(null)}
                >
                  移除
                </button>
              </div>
            )}
            <Textarea
              value={input}
              onChange={(event) => setInput(event.target.value)}
              onKeyDown={(event) => {
                if (event.key === "Enter" && (event.metaKey || event.ctrlKey)) {
                  event.preventDefault();
                  void send();
                }
              }}
              rows={3}
              placeholder="输入消息，Ctrl/⌘ + Enter 发送"
              aria-label="消息内容"
            />
            <div className="mt-2 flex items-center justify-between gap-2">
              <p className="text-[12px] text-ink-3">会话只在当前页面保留；密钥不会显示在请求体中。</p>
              <div className="flex gap-2">
                <input
                  ref={fileInputRef}
                  type="file"
                  accept="image/*"
                  className="hidden"
                  onChange={async (event) => {
                    const file = event.target.files?.[0];
                    if (!file) return;
                    try {
                      setAttachment(await readImage(file));
                    } catch {
                      toast({ tone: "error", title: "无法读取图片" });
                    }
                    event.target.value = "";
                  }}
                />
                <Button
                  size="sm"
                  icon={<ImagePlus className="h-3.5 w-3.5" />}
                  onClick={() => fileInputRef.current?.click()}
                  disabled={running}
                >
                  图片
                </Button>
                {running ? (
                  <Button size="sm" variant="danger" icon={<Square className="h-3.5 w-3.5" />} onClick={() => abortRef.current?.abort()}>
                    停止
                  </Button>
                ) : (
                  <Button
                    size="sm"
                    variant="primary"
                    icon={<Send className="h-3.5 w-3.5" />}
                    onClick={() => void send()}
                    disabled={!input.trim() || keyMutation.isPending}
                  >
                    发送
                  </Button>
                )}
              </div>
            </div>
          </div>
        </section>

        {isWide && inspectorInline && (
          <aside className="relative min-w-0">
            <div
              role="separator"
              aria-orientation="vertical"
              aria-label="调整检查器宽度"
              className="absolute -left-2 top-0 z-10 h-full w-1 cursor-col-resize rounded bg-transparent hover:bg-brand/40"
              onMouseDown={beginResize}
            />
            <div className="flex h-full max-h-[720px] flex-col overflow-hidden rounded-[var(--radius-panel)] border border-line bg-surface">
              <div className="flex items-center justify-between border-b border-line px-3 py-2">
                <span className="text-[12px] font-medium text-ink">检查器</span>
                <Button size="sm" variant="ghost" onClick={() => setInspectorInline(false)}>
                  关闭
                </Button>
              </div>
              <div className="min-h-0 flex-1 space-y-3 overflow-y-auto p-3">
                <div>
                  <p className="mb-1 text-[12px] text-ink-3">请求头</p>
                  <CodeBlock
                    code={
                      result
                        ? Object.entries(result.headers).map(([name, value]) => `${name}: ${value}`).join("\n")
                        : "发送后显示实际请求头"
                    }
                    maxHeight={120}
                  />
                </div>
                <div>
                  <p className="mb-1 text-[12px] text-ink-3">请求体</p>
                  <CodeBlock code={result?.requestBody ?? customBody ?? "（发送后显示）"} maxHeight={180} />
                </div>
                <div>
                  <p className="mb-1 text-[12px] text-ink-3">事件流</p>
                  <p className="text-[12px] text-ink-2">{result?.frames.length ?? 0} 个事件</p>
                </div>
                <div>
                  <p className="mb-1 text-[12px] text-ink-3">路由决策</p>
                  {decisionQuery.data?.items?.[0] ? (
                    <p className="text-[12px] text-ink-2">
                      {decisionQuery.data.items[0].final_provider_name || "未选择"} ·{" "}
                      {decisionQuery.data.items[0].decision_chain.length} 步
                    </p>
                  ) : (
                    <p className="text-[12px] text-ink-3">发送后显示</p>
                  )}
                </div>
              </div>
            </div>
          </aside>
        )}
      </div>

      {result && (
        <section className="rounded-[var(--radius-panel)] border border-line bg-surface p-4">
          <h2 className="text-[13px] font-medium text-ink">最近一次运行</h2>
          <DescriptionList
            className="mt-2"
            columns={3}
            items={[
              { label: "状态", value: <StatusBadge status={{ label: String(result.status), tone: result.error ? "danger" : "ok" }} /> },
              { label: "首 Token", value: result.firstTokenMs ? formatDuration(result.firstTokenMs) : "—", mono: true },
              { label: "总耗时", value: formatDuration(result.totalMs), mono: true },
              { label: "输入 Token", value: formatTokens(result.usage.input), mono: true },
              { label: "输出 Token", value: formatTokens(result.usage.output), mono: true },
              {
                label: "请求 ID",
                value: result.requestId ? <CopyValue value={result.requestId} /> : "—",
                fullWidth: true,
              },
            ]}
          />
          {result.error && <InlineAlert tone="danger" className="mt-3">{result.error}</InlineAlert>}
        </section>
      )}

      <Drawer
        open={inspectorOpen}
        onOpenChange={setInspectorOpen}
        title="运行检查器"
        description={result?.requestId ? `请求 ${result.requestId}` : "发送后显示实际请求与事件"}
        width="lg"
      >
        <Tabs
          value={inspectorTab}
          onValueChange={setInspectorTab}
          items={[
            { id: "request", label: "请求" },
            { id: "events", label: "事件流", count: result?.frames.length },
            { id: "decision", label: "路由决策" },
          ]}
        >
          <TabPanel value="request">
            <div className="space-y-3">
              <div>
                <p className="mb-1 text-[12px] font-medium text-ink-2">请求头</p>
                <CodeBlock
                  code={result ? Object.entries(result.headers).map(([name, value]) => `${name}: ${value}`).join("\n") : "发送后显示实际请求头"}
                  maxHeight={160}
                />
              </div>
              <div>
                <p className="mb-1 text-[12px] font-medium text-ink-2">请求体</p>
                <CodeBlock code={result?.requestBody ?? customBody ?? "（发送后显示）"} maxHeight={420} />
              </div>
            </div>
          </TabPanel>
          <TabPanel value="events">
            {result && result.frames.length > 0 ? (
              <div className="space-y-1.5">
                {result.frames.map((frame) => (
                  <div key={frame.index} className="rounded border border-line bg-surface-2/40 px-2 py-1.5">
                    <p className="mono text-[12px] text-ink-3">
                      #{frame.index} {frame.event || "message"} · {formatDuration(frame.atMs)}
                    </p>
                    <pre className="mono mt-1 whitespace-pre-wrap break-all text-[12px] text-ink-2">{frame.data}</pre>
                  </div>
                ))}
              </div>
            ) : (
              <p className="text-[12px] text-ink-3">这次运行没有事件流（非流式响应或请求失败）。</p>
            )}
          </TabPanel>
          <TabPanel value="decision">
            {decisionQuery.data?.items?.[0] ? (
              <div className="space-y-3">
                <DescriptionList
                  items={[
                    { label: "模型", value: decisionQuery.data.items[0].model_requested, mono: true },
                    { label: "最终渠道", value: decisionQuery.data.items[0].final_provider_name || "未选择" },
                    { label: "耗时", value: formatDuration(decisionQuery.data.items[0].latency_ms), mono: true },
                    {
                      label: "费用",
                      value: decisionQuery.data.items[0].cost_known ? `$${(decisionQuery.data.items[0].cost_usd ?? 0).toFixed(6)}` : "未定价",
                      mono: true,
                    },
                  ]}
                />
                <div className="space-y-1.5">
                  {decisionQuery.data.items[0].decision_chain.map((step) => (
                    <div key={step.step} className="rounded border border-line px-2 py-1.5 text-[12px]">
                      第 {step.step} 步 · {step.provider_name || step.provider_id} · {step.action} · {step.status_code}
                      {step.error && <p className="text-danger">{step.error}</p>}
                    </div>
                  ))}
                </div>
              </div>
            ) : (
              <p className="text-[12px] text-ink-3">审计记录在响应返回后写入，稍后再打开此页即可看到决策链。</p>
            )}
          </TabPanel>
        </Tabs>
      </Drawer>
    </div>
  );
}
