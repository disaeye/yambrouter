import { QueryClient, useQuery } from "@tanstack/react-query";
import type { UseQueryOptions } from "@tanstack/react-query";
import { useEffect, useState } from "react";

/**
 * 查询客户端。staleTime 让同一实体在多个页面之间复用，后台刷新由轮询和失效
 * 触发；retry 只对网络错误生效，服务端拒绝不会因为重试变得可恢复。
 */
export const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      staleTime: 15_000,
      gcTime: 5 * 60_000,
      refetchOnWindowFocus: true,
      retry: (failureCount, error) => {
        const kind = (error as { kind?: string } | null)?.kind;
        return kind === "network" && failureCount < 2;
      },
    },
    mutations: {
      retry: false,
    },
  },
});

export const queryKeys = {
  overview: ["overview"] as const,
  workbench: ["workbench"] as const,
  logs: (params: object) => ["logs", params] as const,
  log: (id: string) => ["log", id] as const,
  traces: (traceId: string) => ["traces", traceId] as const,
  traceSummary: (window: number) => ["trace-summary", window] as const,
  providers: ["providers"] as const,
  proxies: ["proxies"] as const,
  channel: (id: string) => ["channel", id] as const,
  channelResources: (id: string, resource: string) =>
    ["channel-resources", id, resource] as const,
  routes: ["routes"] as const,
  keys: ["keys"] as const,
  keyLimits: ["key-limits"] as const,
  projects: ["projects"] as const,
  project: (id: string) => ["project", id] as const,
  cost: (hours: number) => ["cost", hours] as const,
  prices: ["prices"] as const,
  mediaPrices: ["media-prices"] as const,
  generations: (filter: object) => ["generations", filter] as const,
  generation: (id: string) => ["generation", id] as const,
  generationStats: ["generation-stats"] as const,
  mediaModels: ["media-models"] as const,
  drivers: ["drivers"] as const,
  plugins: ["plugins"] as const,
  plugin: (id: string) => ["plugin", id] as const,
  cache: ["cache"] as const,
  adminTokens: ["admin-tokens"] as const,
  resilience: ["resilience"] as const,
  health: ["health"] as const,
  modelHealth: ["model-health"] as const,
  circuit: ["circuit"] as const,
};

/** 页面查询的统一入口，只补充项目默认值。 */
export function useGatewayQuery<T>(
  options: UseQueryOptions<T, Error, T, readonly unknown[]>,
) {
  return useQuery(options);
}

/**
 * 页面可见时才轮询。窗口隐藏后停止请求，恢复可见时立即刷新一次，
 * 避免后台标签持续消耗网关资源。
 */
export function useLiveQuery<T>(
  options: UseQueryOptions<T, Error, T, readonly unknown[]>,
  intervalMs: number,
) {
  const [visible, setVisible] = useState(() =>
    typeof document === "undefined" ? true : document.visibilityState === "visible",
  );

  useEffect(() => {
    const onChange = () => setVisible(document.visibilityState === "visible");
    document.addEventListener("visibilitychange", onChange);
    return () => document.removeEventListener("visibilitychange", onChange);
  }, []);

  return useQuery({
    ...options,
    refetchInterval: visible ? intervalMs : false,
    refetchIntervalInBackground: false,
  });
}
