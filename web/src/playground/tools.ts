import type { ToolCall, ToolDefinition, ToolResult } from "./types";

/**
 * The tools the playground declares to the model, and the local code that
 * answers them.
 *
 * A tool call is a downstream responsibility: the model only names the call,
 * and the client executes it. Answering here — locally and deterministically —
 * is what makes the tool round-trip observable without reaching for a second
 * service.
 */
export const PLAYGROUND_TOOLS: ToolDefinition[] = [
  {
    name: "get_weather",
    description: "查询指定城市的当前天气。数据来自本地模拟服务，用于演示工具调用。",
    parameters: {
      type: "object",
      properties: {
        city: { type: "string", description: "城市名，例如 上海" },
      },
      required: ["city"],
    },
  },
  {
    name: "get_service_status",
    description: "查询一个内部服务的运行状态与近一小时错误数。数据来自本地模拟服务。",
    parameters: {
      type: "object",
      properties: {
        service: { type: "string", description: "服务名，例如 checkout-api" },
      },
      required: ["service"],
    },
  },
];

const WEATHER: Record<string, { temperature_c: number; condition: string; humidity: number }> = {
  上海: { temperature_c: 24, condition: "多云", humidity: 68 },
  北京: { temperature_c: 19, condition: "晴", humidity: 41 },
  深圳: { temperature_c: 28, condition: "阵雨", humidity: 82 },
  杭州: { temperature_c: 23, condition: "小雨", humidity: 75 },
  广州: { temperature_c: 29, condition: "多云", humidity: 78 },
  成都: { temperature_c: 21, condition: "阴", humidity: 71 },
};

/** stableHash gives deterministic mock data for unknown inputs. */
function stableHash(value: string): number {
  let hash = 0;
  for (let i = 0; i < value.length; i++) {
    hash = (hash * 31 + value.charCodeAt(i)) >>> 0;
  }
  return hash;
}

function weatherFor(city: string): Record<string, unknown> {
  const known = WEATHER[city];
  if (known) return { city, source: "local-mock", ...known };
  const hash = stableHash(city);
  const conditions = ["晴", "多云", "阴", "小雨"];
  return {
    city,
    source: "local-mock",
    temperature_c: 15 + (hash % 15),
    condition: conditions[hash % conditions.length],
    humidity: 40 + (hash % 50),
  };
}

function serviceStatus(service: string): Record<string, unknown> {
  const hash = stableHash(service);
  const healthy = hash % 5 !== 0;
  return {
    service,
    source: "local-mock",
    status: healthy ? "healthy" : "degraded",
    errors_last_hour: healthy ? hash % 3 : 12 + (hash % 40),
    p99_latency_ms: 40 + (hash % 260),
  };
}

/**
 * runLocalTool executes one model tool call.
 *
 * A malformed argument string is answered with a tool error rather than
 * thrown: the model needs to see what went wrong to recover, and a thrown
 * exception would abort a turn the gateway has already billed.
 */
export function runLocalTool(call: ToolCall): ToolResult {
  let args: Record<string, unknown>;
  try {
    const parsed = JSON.parse(call.args || "{}");
    args = parsed && typeof parsed === "object" ? (parsed as Record<string, unknown>) : {};
  } catch {
    return {
      callId: call.id,
      name: call.name,
      content: JSON.stringify({ error: `工具参数不是合法 JSON：${call.args.slice(0, 200)}` }),
    };
  }

  switch (call.name) {
    case "get_weather":
      return {
        callId: call.id,
        name: call.name,
        content: JSON.stringify(weatherFor(String(args.city ?? "未知城市"))),
      };
    case "get_service_status":
      return {
        callId: call.id,
        name: call.name,
        content: JSON.stringify(serviceStatus(String(args.service ?? "unknown-service"))),
      };
    default:
      return {
        callId: call.id,
        name: call.name,
        content: JSON.stringify({ error: `客户端未实现工具 ${call.name}` }),
      };
  }
}
