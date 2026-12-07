import { describe, expect, it } from "vitest";
import {
  accountState,
  circuitState,
  healthState,
  httpStatus,
  pricingState,
  providerStatus,
  taskState,
} from "../lib/status";

describe("status descriptors", () => {
  it("maps provider and circuit states to explicit tones", () => {
    expect(providerStatus("active")).toMatchObject({ label: "启用", tone: "ok" });
    expect(providerStatus("circuit_broken")).toMatchObject({ label: "熔断", tone: "danger" });
    expect(providerStatus(undefined).tone).toBe("neutral");
    expect(circuitState("open")).toMatchObject({ label: "熔断开路", tone: "danger" });
    expect(circuitState("half_open").tone).toBe("warn");
  });

  it("keeps unknown states readable instead of blank", () => {
    expect(healthState("unhealthy").tone).toBe("danger");
    expect(healthState(undefined).label).toBe("未探测");
    expect(accountState("cooldown").tone).toBe("warn");
    expect(taskState("expired")).toMatchObject({ label: "已过期", tone: "warn" });
  });

  it("separates request failures from successful responses", () => {
    expect(httpStatus(200).tone).toBe("ok");
    expect(httpStatus(404).tone).toBe("warn");
    expect(httpStatus(500).tone).toBe("danger");
    expect(httpStatus(200, true).tone).toBe("danger");
  });

  it("never presents an unknown price as zero", () => {
    expect(pricingState(false)).toMatchObject({ label: "未定价", tone: "warn" });
    expect(pricingState(true).tone).toBe("ok");
  });
});
