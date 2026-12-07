import { describe, expect, it } from "vitest";
import {
  formatAgo,
  formatBytes,
  formatDuration,
  formatMoney,
  formatPercent,
  formatRate,
  formatTokens,
  isTimeRangeId,
  rangeStart,
  truncateMiddle,
} from "../lib/format";

describe("formatTokens", () => {
  it("scales with magnitude and keeps the column readable", () => {
    expect(formatTokens(999)).toBe("999");
    expect(formatTokens(1500)).toBe("1.5K");
    expect(formatTokens(2_500_000)).toBe("2.50M");
    expect(formatTokens(3_400_000_000)).toBe("3.40B");
  });
});

describe("formatMoney", () => {
  it("keeps sub-cent amounts distinguishable", () => {
    expect(formatMoney(0)).toBe("$0.00");
    expect(formatMoney(0.000123)).toBe("$0.000123");
    expect(formatMoney(1.2)).toBe("$1.20");
    expect(formatMoney(12, "CNY")).toBe("¥12.00");
    expect(formatMoney(12, "EUR")).toBe("12.00 EUR");
  });
});

describe("durations and rates", () => {
  it("formats milliseconds at human scales", () => {
    expect(formatDuration(35)).toBe("35ms");
    expect(formatDuration(1250)).toBe("1.25s");
    expect(formatDuration(90_000)).toBe("1.50min");
    expect(formatDuration(-1)).toBe("—");
  });

  it("accepts ratios and percentages", () => {
    expect(formatRate(0.985)).toBe("98.5%");
    expect(formatRate(98.5)).toBe("98.5%");
    expect(formatPercent(12.345)).toBe("12.3%");
  });
});

describe("time ranges", () => {
  it("validates range ids and resolves their start", () => {
    expect(isTimeRangeId("24h")).toBe(true);
    expect(isTimeRangeId("today")).toBe(false);
    const now = Date.parse("2026-01-02T03:04:05Z");
    expect(rangeStart("1h", now).toISOString()).toBe("2026-01-02T02:04:05.000Z");
  });

  it("formats relative times without going negative", () => {
    const now = Date.parse("2026-01-02T03:04:05Z");
    expect(formatAgo("2026-01-02T03:03:55Z", now)).toBe("刚刚");
    expect(formatAgo("2026-01-02T02:00:00Z", now)).toBe("1 小时前");
  });
});

describe("misc formatting", () => {
  it("formats bytes and long identifiers", () => {
    expect(formatBytes(0)).toBe("0 B");
    expect(formatBytes(1536)).toBe("1.5 KB");
    expect(truncateMiddle("abcdefghijklmnop", 4, 4)).toBe("abcd…mnop");
    expect(truncateMiddle("short", 4, 4)).toBe("short");
  });
});
