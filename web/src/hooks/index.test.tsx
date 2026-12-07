import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { useDebouncedValue, usePersistentState, useUnsavedChanges } from "./index";

describe("useDebouncedValue", () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  it("emits the last value only after the delay", () => {
    const { result, rerender } = renderHook(({ value }) => useDebouncedValue(value, 300), {
      initialProps: { value: "a" },
    });
    expect(result.current).toBe("a");

    rerender({ value: "ab" });
    rerender({ value: "abc" });
    expect(result.current).toBe("a");

    act(() => {
      vi.advanceTimersByTime(299);
    });
    expect(result.current).toBe("a");

    act(() => {
      vi.advanceTimersByTime(1);
    });
    expect(result.current).toBe("abc");
  });
});

describe("usePersistentState", () => {
  it("restores a stored value and survives corrupt JSON", () => {
    localStorage.setItem("pref", JSON.stringify("dark"));
    const { result } = renderHook(() => usePersistentState("pref", "light"));
    expect(result.current[0]).toBe("dark");

    localStorage.setItem("broken", "{");
    const second = renderHook(() => usePersistentState("broken", 42));
    expect(second.result.current[0]).toBe(42);
  });

  it("persists updates", () => {
    const { result } = renderHook(() => usePersistentState("count", 1));
    act(() => result.current[1](2));
    expect(JSON.parse(localStorage.getItem("count") ?? "null")).toBe(2);
  });
});

describe("useUnsavedChanges", () => {
  it("blocks unload while dirty and releases it once clean", () => {
    const { rerender } = renderHook(({ dirty }) => useUnsavedChanges(dirty), {
      initialProps: { dirty: true },
    });

    const dirtyEvent = new Event("beforeunload", { cancelable: true });
    window.dispatchEvent(dirtyEvent);
    expect(dirtyEvent.defaultPrevented).toBe(true);

    rerender({ dirty: false });
    const cleanEvent = new Event("beforeunload", { cancelable: true });
    window.dispatchEvent(cleanEvent);
    expect(cleanEvent.defaultPrevented).toBe(false);
  });
});
