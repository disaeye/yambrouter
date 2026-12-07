import { describe, expect, it } from "vitest";
import { channelSchema } from "../features/channels/ChannelFormPage";
import { routeSchema } from "../features/routes/RouteEditorPage";

const validChannel = {
  name: "DeepSeek 主渠道",
  driver: "deepseek",
  base_url: "https://api.deepseek.com",
  api_key: "sk-test",
  management_key: "",
  protocol: "openai" as const,
  models_supported: "deepseek-chat",
  priority: 1,
  weight: 10,
  concurrency_limit: 0,
  status: "active" as const,
  proxy_url: "",
  rate_limit_rpm: 0,
  test_model: "",
  cost_multiplier: 1,
  quota_mode: "payg" as const,
};

describe("channelSchema", () => {
  it("accepts a complete channel form", () => {
    expect(channelSchema.safeParse(validChannel).success).toBe(true);
  });

  it("rejects an empty name and a non-http base URL", () => {
    expect(channelSchema.safeParse({ ...validChannel, name: "" }).success).toBe(false);
    expect(channelSchema.safeParse({ ...validChannel, base_url: "ftp://example.com" }).success).toBe(false);
  });

  it("rejects a priority below one and a negative weight", () => {
    expect(channelSchema.safeParse({ ...validChannel, priority: 0 }).success).toBe(false);
    expect(channelSchema.safeParse({ ...validChannel, weight: 0 }).success).toBe(false);
  });
});

describe("routeSchema", () => {
  const validRoute = {
    name: "Claude 规则",
    pattern: "claude-3-7-*",
    target_model: "",
    session_sticky: true,
    request_kinds: ["chat"],
  };

  it("accepts a valid rule", () => {
    expect(routeSchema.safeParse(validRoute).success).toBe(true);
  });

  it("requires a name and a pattern", () => {
    expect(routeSchema.safeParse({ ...validRoute, name: "" }).success).toBe(false);
    expect(routeSchema.safeParse({ ...validRoute, pattern: "" }).success).toBe(false);
  });
});
