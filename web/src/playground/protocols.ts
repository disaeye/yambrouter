import type {
  FrameUpdate,
  ParsedResponse,
  ProtocolId,
  ToolCall,
  ToolDefinition,
  TurnConfig,
  TurnMessage,
  Usage,
} from "./types";

/** One inbound protocol the playground can drive. */
export interface ProtocolMeta {
  id: ProtocolId;
  label: string;
  short: string;
  path: string;
  description: string;
}

/** The protocols, in the order the console offers them. */
export const PROTOCOLS: ProtocolMeta[] = [
  {
    id: "anthropic.messages",
    label: "Claude Messages",
    short: "Anthropic",
    path: "/v1/messages",
    description: "Anthropic Messages 协议，Claude Code 与官方 SDK 使用",
  },
  {
    id: "openai.chat",
    label: "OpenAI Chat",
    short: "OpenAI",
    path: "/v1/chat/completions",
    description: "OpenAI Chat Completions 协议，兼容客户端最多",
  },
  {
    id: "openai.responses",
    label: "Codex Responses",
    short: "Responses",
    path: "/v1/responses",
    description: "OpenAI Responses 协议，Codex 使用",
  },
];

/** protocolMeta looks up one protocol descriptor. */
export function protocolMeta(id: ProtocolId): ProtocolMeta {
  return PROTOCOLS.find((p) => p.id === id) ?? PROTOCOLS[0];
}

/** dataURLPayload strips the "data:<mime>;base64," prefix. */
function dataURLPayload(dataUrl: string): string {
  const comma = dataUrl.indexOf(",");
  return comma >= 0 ? dataUrl.slice(comma + 1) : dataUrl;
}

/** toolInput parses a model-produced arguments string. */
function toolInput(args: string): unknown {
  try {
    const parsed = JSON.parse(args);
    return parsed ?? {};
  } catch {
    return {};
  }
}

function anthropicMessages(messages: TurnMessage[]): unknown[] {
  return messages.map((m) => {
    if (m.role === "user") {
      const content: unknown[] = [];
      if (m.image) {
        content.push({
          type: "image",
          source: { type: "base64", media_type: m.image.mime, data: dataURLPayload(m.image.dataUrl) },
        });
      }
      content.push({ type: "text", text: m.text });
      return { role: "user", content };
    }
    if (m.role === "assistant") {
      const content: unknown[] = [];
      if (m.text) content.push({ type: "text", text: m.text });
      for (const call of m.toolCalls ?? []) {
        content.push({ type: "tool_use", id: call.id, name: call.name, input: toolInput(call.args) });
      }
      if (content.length === 0) content.push({ type: "text", text: "" });
      return { role: "assistant", content };
    }
    return {
      role: "user",
      content: m.results.map((r) => ({ type: "tool_result", tool_use_id: r.callId, content: r.content })),
    };
  });
}

function openaiChatMessages(system: string, messages: TurnMessage[]): unknown[] {
  const out: unknown[] = [];
  if (system.trim()) out.push({ role: "system", content: system });
  for (const m of messages) {
    if (m.role === "user") {
      out.push({
        role: "user",
        content: m.image
          ? [
              { type: "text", text: m.text },
              { type: "image_url", image_url: { url: m.image.dataUrl } },
            ]
          : m.text,
      });
      continue;
    }
    if (m.role === "assistant") {
      const message: Record<string, unknown> = { role: "assistant", content: m.text || null };
      if (m.toolCalls?.length) {
        message.tool_calls = m.toolCalls.map((c) => ({
          id: c.id,
          type: "function",
          function: { name: c.name, arguments: c.args || "{}" },
        }));
      }
      out.push(message);
      continue;
    }
    for (const r of m.results) {
      out.push({ role: "tool", tool_call_id: r.callId, content: r.content });
    }
  }
  return out;
}

function responsesInput(messages: TurnMessage[]): unknown[] {
  const items: unknown[] = [];
  for (const m of messages) {
    if (m.role === "user") {
      const content: unknown[] = [{ type: "input_text", text: m.text }];
      if (m.image) content.push({ type: "input_image", image_url: m.image.dataUrl });
      items.push({ type: "message", role: "user", content });
      continue;
    }
    if (m.role === "assistant") {
      if (m.text) {
        items.push({ type: "message", role: "assistant", content: [{ type: "output_text", text: m.text }] });
      }
      for (const c of m.toolCalls ?? []) {
        items.push({ type: "function_call", call_id: c.id, name: c.name, arguments: c.args || "{}" });
      }
      continue;
    }
    for (const r of m.results) {
      items.push({ type: "function_call_output", call_id: r.callId, output: r.content });
    }
  }
  return items;
}

function anthropicTools(tools: ToolDefinition[]): unknown[] {
  return tools.map((t) => ({ name: t.name, description: t.description, input_schema: t.parameters }));
}

function openaiTools(tools: ToolDefinition[]): unknown[] {
  return tools.map((t) => ({
    type: "function",
    function: { name: t.name, description: t.description, parameters: t.parameters },
  }));
}

function responsesTools(tools: ToolDefinition[]): unknown[] {
  return tools.map((t) => ({
    type: "function",
    name: t.name,
    description: t.description,
    parameters: t.parameters,
  }));
}

/**
 * buildRequestBody encodes the conversation for one inbound protocol.
 *
 * Each protocol gets its own shapes: tool calls, tool results and images are
 * expressed differently everywhere, which is exactly what a downstream client
 * has to get right.
 */
export function buildRequestBody(cfg: TurnConfig): string {
  const common: Record<string, unknown> = { model: cfg.model, stream: cfg.stream };
  if (cfg.temperature !== undefined) common.temperature = cfg.temperature;

  if (cfg.protocol === "anthropic.messages") {
    const body: Record<string, unknown> = {
      ...common,
      max_tokens: cfg.maxTokens,
      messages: anthropicMessages(cfg.messages),
    };
    if (cfg.system.trim()) body.system = cfg.system;
    if (cfg.tools.length) body.tools = anthropicTools(cfg.tools);
    return JSON.stringify(body, null, 2);
  }

  if (cfg.protocol === "openai.chat") {
    const body: Record<string, unknown> = {
      ...common,
      max_tokens: cfg.maxTokens,
      messages: openaiChatMessages(cfg.system, cfg.messages),
    };
    if (cfg.stream) body.stream_options = { include_usage: true };
    if (cfg.tools.length) body.tools = openaiTools(cfg.tools);
    return JSON.stringify(body, null, 2);
  }

  const body: Record<string, unknown> = {
    ...common,
    max_output_tokens: cfg.maxTokens,
    input: responsesInput(cfg.messages),
  };
  if (cfg.system.trim()) body.instructions = cfg.system;
  if (cfg.tools.length) body.tools = responsesTools(cfg.tools);
  return JSON.stringify(body, null, 2);
}

function num(value: unknown): number {
  return typeof value === "number" && Number.isFinite(value) ? value : 0;
}

function record(value: unknown): Record<string, any> | null {
  return value && typeof value === "object" ? (value as Record<string, any>) : null;
}

function anthropicFrame(payload: Record<string, any>): FrameUpdate {
  switch (payload.type) {
    case "message_start": {
      const usage = record(payload.message)?.usage ?? {};
      return {
        usage: { input: num(usage.input_tokens), cached: num(usage.cache_read_input_tokens) },
      };
    }
    case "content_block_start": {
      const block = record(payload.content_block);
      if (block?.type === "tool_use") {
        return { tools: [{ index: num(payload.index), id: String(block.id ?? ""), name: String(block.name ?? "") }] };
      }
      return {};
    }
    case "content_block_delta": {
      const delta = record(payload.delta);
      switch (delta?.type) {
        case "text_delta":
          return { text: String(delta.text ?? "") };
        case "thinking_delta":
          return { reasoning: String(delta.thinking ?? "") };
        case "input_json_delta":
          return { tools: [{ index: num(payload.index), argsDelta: String(delta.partial_json ?? "") }] };
        default:
          return {};
      }
    }
    case "message_delta":
      return {
        stopReason: payload.delta?.stop_reason,
        usage: { output: num(payload.usage?.output_tokens) },
      };
    case "error": {
      const err = record(payload.error);
      return { error: String(err?.message ?? "上游返回错误事件") };
    }
    default:
      return {};
  }
}

function openaiFrame(payload: Record<string, any>): FrameUpdate {
  const update: FrameUpdate = {};
  const choice = record(payload.choices?.[0]);
  if (choice) {
    const delta = record(choice.delta);
    if (delta) {
      if (typeof delta.content === "string" && delta.content) update.text = delta.content;
      if (typeof delta.reasoning_content === "string" && delta.reasoning_content) {
        update.reasoning = delta.reasoning_content;
      }
      if (Array.isArray(delta.tool_calls)) {
        update.tools = delta.tool_calls.map((raw: unknown, fallbackIndex: number) => {
          const tc = record(raw) ?? {};
          const fn = record(tc.function) ?? {};
          return {
            index: typeof tc.index === "number" ? tc.index : fallbackIndex,
            id: typeof tc.id === "string" ? tc.id : undefined,
            name: typeof fn.name === "string" ? fn.name : undefined,
            argsDelta: typeof fn.arguments === "string" ? fn.arguments : undefined,
          };
        });
      }
    }
    if (choice.finish_reason) update.stopReason = String(choice.finish_reason);
  }
  const usage = record(payload.usage);
  if (usage) {
    update.usage = {
      input: num(usage.prompt_tokens),
      output: num(usage.completion_tokens),
      cached: num(record(usage.prompt_tokens_details)?.cached_tokens),
    };
  }
  const err = record(payload.error);
  if (err) update.error = String(err.message ?? "上游返回错误");
  return update;
}

function responsesFrame(payload: Record<string, any>): FrameUpdate {
  switch (payload.type) {
    case "response.output_text.delta":
      return { text: String(payload.delta ?? "") };
    case "response.reasoning_summary_text.delta":
      return { reasoning: String(payload.delta ?? "") };
    case "response.output_item.added": {
      const item = record(payload.item);
      if (item?.type === "function_call") {
        return {
          tools: [
            {
              index: num(payload.output_index),
              id: String(item.call_id ?? ""),
              name: String(item.name ?? ""),
            },
          ],
        };
      }
      return {};
    }
    case "response.function_call_arguments.delta":
      return { tools: [{ index: num(payload.output_index), argsDelta: String(payload.delta ?? "") }] };
    case "response.completed":
    case "response.incomplete": {
      const response = record(payload.response) ?? {};
      const usage = record(response.usage) ?? {};
      const incomplete = record(response.incomplete_details);
      return {
        stopReason: String(incomplete?.reason ?? response.status ?? ""),
        usage: {
          input: num(usage.input_tokens),
          output: num(usage.output_tokens),
          cached: num(record(usage.input_tokens_details)?.cached_tokens),
        },
      };
    }
    case "response.failed": {
      const response = record(payload.response) ?? {};
      const err = record(response.error);
      return { error: String(err?.message ?? "响应失败") };
    }
    case "error": {
      const err = record(payload.error);
      return { error: String(err?.message ?? payload.message ?? "上游返回错误事件") };
    }
    default:
      return {};
  }
}

/**
 * parseFrame normalizes one SSE payload.
 *
 * The frame carries both its `event:` name and the payload's own `type`; the
 * gateway keeps them consistent, so either can drive the switch. Vendors that
 * omit the event name still work because the payload type is checked.
 */
export function parseFrame(protocol: ProtocolId, data: string): FrameUpdate {
  let payload: unknown;
  try {
    payload = JSON.parse(data);
  } catch {
    return {};
  }
  const obj = record(payload);
  if (!obj) return {};
  if (protocol === "anthropic.messages") return anthropicFrame(obj);
  if (protocol === "openai.chat") return openaiFrame(obj);
  return responsesFrame(obj);
}

function anthropicResponse(body: Record<string, any>): ParsedResponse {
  const text: string[] = [];
  const reasoning: string[] = [];
  const toolCalls: ToolCall[] = [];
  for (const raw of Array.isArray(body.content) ? body.content : []) {
    const part = record(raw);
    if (!part) continue;
    if (part.type === "text") text.push(String(part.text ?? ""));
    if (part.type === "thinking") reasoning.push(String(part.thinking ?? ""));
    if (part.type === "tool_use") {
      toolCalls.push({
        id: String(part.id ?? ""),
        name: String(part.name ?? ""),
        args: JSON.stringify(part.input ?? {}),
      });
    }
  }
  const usage = record(body.usage) ?? {};
  return {
    text: text.join(""),
    reasoning: reasoning.join(""),
    toolCalls,
    usage: {
      input: num(usage.input_tokens),
      output: num(usage.output_tokens),
      cached: num(usage.cache_read_input_tokens),
    },
    stopReason: String(body.stop_reason ?? ""),
  };
}

function openaiResponse(body: Record<string, any>): ParsedResponse {
  const choice = record(body.choices?.[0]) ?? {};
  const message = record(choice.message) ?? {};
  const toolCalls: ToolCall[] = Array.isArray(message.tool_calls)
    ? message.tool_calls.map((raw: unknown) => {
        const tc = record(raw) ?? {};
        const fn = record(tc.function) ?? {};
        return {
          id: String(tc.id ?? ""),
          name: String(fn.name ?? ""),
          args: String(fn.arguments ?? "{}"),
        };
      })
    : [];
  const usage = record(body.usage) ?? {};
  const err = record(body.error);
  return {
    text: typeof message.content === "string" ? message.content : "",
    reasoning: typeof message.reasoning_content === "string" ? message.reasoning_content : "",
    toolCalls,
    usage: {
      input: num(usage.prompt_tokens),
      output: num(usage.completion_tokens),
      cached: num(record(usage.prompt_tokens_details)?.cached_tokens),
    },
    stopReason: String(choice.finish_reason ?? ""),
    error: err ? String(err.message ?? "上游返回错误") : undefined,
  };
}

function responsesResponse(body: Record<string, any>): ParsedResponse {
  const text: string[] = [];
  const reasoning: string[] = [];
  const toolCalls: ToolCall[] = [];
  for (const raw of Array.isArray(body.output) ? body.output : []) {
    const item = record(raw);
    if (!item) continue;
    if (item.type === "message") {
      for (const rawPart of Array.isArray(item.content) ? item.content : []) {
        const part = record(rawPart);
        if (part?.type === "output_text") text.push(String(part.text ?? ""));
        if (part?.type === "refusal") text.push(String(part.refusal ?? ""));
      }
    }
    if (item.type === "reasoning") {
      for (const rawSummary of Array.isArray(item.summary) ? item.summary : []) {
        const summary = record(rawSummary);
        if (summary?.text) reasoning.push(String(summary.text));
      }
    }
    if (item.type === "function_call") {
      toolCalls.push({
        id: String(item.call_id ?? ""),
        name: String(item.name ?? ""),
        args: String(item.arguments ?? "{}"),
      });
    }
  }
  const usage = record(body.usage) ?? {};
  const err = record(body.error);
  return {
    text: text.join(""),
    reasoning: reasoning.join(""),
    toolCalls,
    usage: {
      input: num(usage.input_tokens),
      output: num(usage.output_tokens),
      cached: num(record(usage.input_tokens_details)?.cached_tokens),
    },
    stopReason: String(record(body.incomplete_details)?.reason ?? body.status ?? ""),
    error: err ? String(err.message ?? "响应失败") : undefined,
  };
}

/** parseResponse normalizes a non-streaming response body. */
export function parseResponse(protocol: ProtocolId, body: unknown): ParsedResponse {
  const obj = record(body);
  if (!obj) {
    return { text: "", reasoning: "", toolCalls: [], usage: {}, stopReason: "" };
  }
  if (protocol === "anthropic.messages") return anthropicResponse(obj);
  if (protocol === "openai.chat") return openaiResponse(obj);
  return responsesResponse(obj);
}

/** errorMessage extracts the human-readable message from an error body. */
export function errorMessage(body: unknown, fallback: string): string {
  const obj = record(body);
  const err = record(obj?.error);
  if (typeof err?.message === "string" && err.message) return err.message;
  if (typeof obj?.message === "string" && obj.message) return obj.message;
  if (typeof obj?.error === "string" && obj.error) return obj.error;
  return fallback;
}

/** emptyUsage returns the zero accounting. */
export function emptyUsage(): Usage {
  return { input: 0, output: 0, cached: 0 };
}
