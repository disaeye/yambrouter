import { buildRequestBody, emptyUsage, errorMessage, parseFrame, parseResponse, protocolMeta } from "./protocols";
import type { FrameUpdate, StreamFrame, ToolCall, TurnConfig, TurnResult } from "./types";

/** Callbacks a running turn can use to update the view while it streams. */
export interface RunHandlers {
  onFrame?: (frame: StreamFrame, update: FrameUpdate, snapshot: { text: string; reasoning: string }) => void;
}

/** Frames are kept for inspection, but a long stream must not grow unbounded. */
const MAX_FRAMES = 2000;
const MAX_RAW_CHARS = 512 * 1024;

/** maskKey keeps a credential recognizable without showing it. */
function maskKey(key: string): string {
  const trimmed = key.trim();
  if (trimmed.length <= 8) return "****";
  return `${trimmed.slice(0, 6)}…${trimmed.slice(-4)}`;
}

/** shorten bounds an error body for display. */
function shorten(text: string, limit: number): string {
  const clean = text.trim();
  if (!clean) return "上游返回了空响应";
  return clean.length <= limit ? clean : `${clean.slice(0, limit)}…`;
}

function parseSSEChunk(chunk: string): { event: string; data: string } {
  let event = "";
  const dataLines: string[] = [];
  for (const line of chunk.split("\n")) {
    if (!line || line.startsWith(":")) continue;
    const colon = line.indexOf(":");
    const field = colon === -1 ? line : line.slice(0, colon);
    let value = colon === -1 ? "" : line.slice(colon + 1);
    if (value.startsWith(" ")) value = value.slice(1);
    if (field === "event") event = value;
    if (field === "data") dataLines.push(value);
  }
  return { event, data: dataLines.join("\n") };
}

/**
 * runTurn issues one downstream call through the gateway.
 *
 * It is deliberately a normal fetch against the data plane: the gateway sees
 * a real client with a real key, so routing, rate limits, failover and audit
 * logging all execute exactly as they would for any other consumer.
 */
export async function runTurn(
  cfg: TurnConfig,
  handlers: RunHandlers = {},
  signal?: AbortSignal,
): Promise<TurnResult> {
  const meta = protocolMeta(cfg.protocol);
  const body = cfg.customBody && cfg.customBody.trim() ? cfg.customBody : buildRequestBody(cfg);
  const headers: Record<string, string> = {
    "Content-Type": "application/json",
    Authorization: `Bearer ${cfg.key.trim()}`,
  };
  if (cfg.protocol === "anthropic.messages") headers["anthropic-version"] = "2023-06-01";
  if (cfg.sessionId.trim()) headers["X-Session-ID"] = cfg.sessionId.trim();
  if (cfg.strategy && cfg.strategy !== "weight") headers["X-Yamb-Routing-Strategy"] = cfg.strategy;

  const startedAt = performance.now();
  const result: TurnResult = {
    protocol: cfg.protocol,
    path: meta.path,
    status: 0,
    requestId: "",
    requestBody: body,
    headers: { ...headers, Authorization: `Bearer ${maskKey(cfg.key)}` },
    text: "",
    reasoning: "",
    toolCalls: [],
    usage: emptyUsage(),
    stopReason: "",
    frames: [],
    framesTruncated: false,
    error: null,
    firstTokenMs: null,
    totalMs: 0,
    aborted: false,
    streamed: false,
  };
  const finish = () => {
    result.totalMs = Math.round(performance.now() - startedAt);
    return result;
  };

  let response: Response;
  try {
    response = await fetch(meta.path, { method: "POST", headers, body, signal });
  } catch (err) {
    result.aborted = signal?.aborted === true;
    result.error = result.aborted
      ? "请求已停止"
      : `无法连接网关：${err instanceof Error ? err.message : String(err)}`;
    return finish();
  }

  result.status = response.status;
  result.requestId = response.headers.get("X-Request-ID") ?? "";
  const contentType = response.headers.get("Content-Type") ?? "";

  // An HTTP failure is answered with a JSON error body, never with a stream to
  // interpret, so it is read whole and reported as-is.
  if (!response.ok) {
    const raw = await response.text();
    let parsed: unknown = null;
    try {
      parsed = JSON.parse(raw);
    } catch {
      parsed = null;
    }
    result.error = errorMessage(parsed, shorten(raw, 500));
    return finish();
  }

  if (!contentType.includes("text/event-stream")) {
    const raw = await response.text();
    let parsed: unknown = null;
    try {
      parsed = JSON.parse(raw);
    } catch {
      result.error = shorten(raw, 500);
      return finish();
    }
    const normalized = parseResponse(cfg.protocol, parsed);
    result.text = normalized.text;
    result.reasoning = normalized.reasoning;
    result.toolCalls = normalized.toolCalls.map((c, i) => ({ ...c, id: c.id || `call_${i + 1}` }));
    result.usage.input = normalized.usage.input ?? 0;
    result.usage.output = normalized.usage.output ?? 0;
    result.usage.cached = normalized.usage.cached ?? 0;
    result.stopReason = normalized.stopReason;
    result.error = normalized.error ?? null;
    if (!result.text && !result.reasoning && result.toolCalls.length === 0 && !result.error) {
      result.error = "网关返回了无法识别的响应体";
    }
    return finish();
  }

  const reader = response.body?.getReader();
  if (!reader) {
    result.error = "网关的流式响应没有可读取的内容";
    return finish();
  }

  result.streamed = true;
  const decoder = new TextDecoder();
  const toolAccumulator = new Map<number, ToolCall>();
  let buffer = "";
  let rawChars = 0;

  const markDelta = () => {
    if (result.firstTokenMs === null) {
      result.firstTokenMs = Math.round(performance.now() - startedAt);
    }
  };

  const apply = (update: FrameUpdate) => {
    if (update.error) {
      result.error ??= update.error;
    }
    if (update.text) {
      result.text += update.text;
      markDelta();
    }
    if (update.reasoning) {
      result.reasoning += update.reasoning;
      markDelta();
    }
    for (const delta of update.tools ?? []) {
      const current = toolAccumulator.get(delta.index) ?? { id: "", name: "", args: "" };
      if (delta.id) current.id = delta.id;
      if (delta.name) current.name = delta.name;
      if (delta.argsDelta) current.args += delta.argsDelta;
      toolAccumulator.set(delta.index, current);
      markDelta();
    }
    if (update.usage) {
      if (update.usage.input) result.usage.input = update.usage.input;
      if (update.usage.output) result.usage.output = update.usage.output;
      if (update.usage.cached) result.usage.cached = update.usage.cached;
    }
    if (update.stopReason) result.stopReason = update.stopReason;
  };

  const consume = (chunk: string) => {
    const { event, data } = parseSSEChunk(chunk);
    if (!data || data === "[DONE]") return;
    const frame: StreamFrame = {
      index: result.frames.length,
      event,
      data,
      atMs: Math.round(performance.now() - startedAt),
    };
    const record = result.frames.length < MAX_FRAMES && rawChars < MAX_RAW_CHARS;
    if (record) {
      result.frames.push(frame);
      rawChars += data.length;
    } else {
      result.framesTruncated = true;
    }
    const update = parseFrame(cfg.protocol, data);
    apply(update);
    if (record) handlers.onFrame?.(frame, update, { text: result.text, reasoning: result.reasoning });
  };

  try {
    for (;;) {
      const { done, value } = await reader.read();
      if (done) break;
      buffer += decoder.decode(value, { stream: true });
      buffer = buffer.replace(/\r\n/g, "\n");
      let boundary = buffer.indexOf("\n\n");
      while (boundary >= 0) {
        consume(buffer.slice(0, boundary));
        buffer = buffer.slice(boundary + 2);
        boundary = buffer.indexOf("\n\n");
      }
    }
    if (buffer.trim()) consume(buffer);
  } catch (err) {
    result.aborted = signal?.aborted === true;
    if (!result.aborted) {
      result.error = `读取流式响应失败：${err instanceof Error ? err.message : String(err)}`;
    }
  }

  result.toolCalls = [...toolAccumulator.entries()]
    .sort((a, b) => a[0] - b[0])
    .filter(([, call]) => call.name)
    .map(([index, call]) => ({
      id: call.id || `call_${index + 1}`,
      name: call.name,
      args: call.args || "{}",
    }));
  return finish();
}
