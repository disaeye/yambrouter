import { useQuery } from "@tanstack/react-query";
import { api } from "../lib/api";

export interface Permissions {
  actor: string;
  scope: string;
  /** A readonly token may read and export but must not mutate. */
  canWrite: boolean;
  loading: boolean;
}

/**
 * 读取当前控制面令牌的身份与作用域。只读用户看到同一份数据，但写操作会
 * 被禁用并说明原因，而不是提交后才收到 403。
 */
export function usePermissions(): Permissions {
  const query = useQuery({
    queryKey: ["actor"],
    queryFn: () => api.getActor(),
    staleTime: 60_000,
    retry: false,
  });

  const scope = query.data?.scope ?? "";
  return {
    actor: query.data?.actor ?? "",
    scope,
    canWrite: scope !== "readonly",
    loading: query.isPending,
  };
}

/** 只读时给出可展示的原因；可写时返回 undefined。 */
export function readonlyReason(permissions: Permissions): string | undefined {
  if (permissions.canWrite) return undefined;
  return permissions.actor
    ? `当前令牌 ${permissions.actor} 是只读作用域，不能修改配置`
    : "当前令牌是只读作用域，不能修改配置";
}
