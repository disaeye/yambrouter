import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Database, RefreshCw, Trash2 } from "lucide-react";
import { api } from "../../lib/api";
import { queryKeys } from "../../lib/query";
import { formatBytes, formatMoney, formatPercent, formatTokens } from "../../lib/format";
import { PageHeader } from "../../components/data/page";
import { DomainTabs, SYSTEM_TABS } from "../../components/data/section-tabs";
import { Metric, DescriptionList, FreshnessLabel, StatusBadge, ProgressMeter } from "../../components/data/display";
import { Button } from "../../components/ui/button";
import { ConfirmDialog } from "../../components/ui/dialog";
import { Switch } from "../../components/ui/field";
import { InlineAlert, PageError, SkeletonCards } from "../../components/ui/feedback";
import { useToast } from "../../components/ui/toast";
import { readonlyReason, usePermissions } from "../../hooks/permissions";

export default function CachePage() {
  const queryClient = useQueryClient();
  const { toast } = useToast();
  const permissions = usePermissions();
  const writeBlocked = readonlyReason(permissions);
  const [confirm, setConfirm] = useState<"purge" | "reset" | null>(null);

  const cacheQuery = useQuery({ queryKey: queryKeys.cache, queryFn: () => api.getCacheStats() });
  const cache = cacheQuery.data;

  const toggle = useMutation({
    mutationFn: (enabled: boolean) => api.setCacheEnabled(enabled),
    onSuccess: async (_result, enabled) => {
      toast({ tone: "success", title: enabled ? "响应缓存已开启" : "响应缓存已关闭" });
      await queryClient.invalidateQueries({ queryKey: queryKeys.cache });
    },
    onError: (error) =>
      toast({ tone: "error", title: "切换失败", description: error instanceof Error ? error.message : "未知错误" }),
  });

  const purge = useMutation({
    mutationFn: () => api.purgeCache(),
    onSuccess: async (result) => {
      toast({ tone: "success", title: "已清理过期条目", description: `释放 ${result.purged} 条缓存` });
      setConfirm(null);
      await queryClient.invalidateQueries({ queryKey: queryKeys.cache });
    },
    onError: (error) =>
      toast({ tone: "error", title: "清理失败", description: error instanceof Error ? error.message : "未知错误" }),
  });

  const reset = useMutation({
    mutationFn: () => api.resetCache(),
    onSuccess: async () => {
      toast({ tone: "success", title: "缓存统计已重置", description: "已有缓存条目保留。" });
      setConfirm(null);
      await queryClient.invalidateQueries({ queryKey: queryKeys.cache });
    },
    onError: (error) =>
      toast({ tone: "error", title: "重置失败", description: error instanceof Error ? error.message : "未知错误" }),
  });

  if (cacheQuery.isError) {
    return <PageError message={cacheQuery.error.message} onRetry={() => void cacheQuery.refetch()} />;
  }

  const stats = cache?.stats;
  const fill = stats && stats.max_entries > 0 ? (stats.entries / stats.max_entries) * 100 : 0;

  return (
    <div className="space-y-4">
      <DomainTabs items={SYSTEM_TABS} ariaLabel="系统管理视图切换" />
      <PageHeader
        title="响应缓存"
        description="相同请求直接命中，省下一次上游调用与费用。缓存只保存非流式、策略执行后的响应。"
        breadcrumbs={[{ label: "系统管理", to: "/cache" }, { label: "响应缓存" }]}
        meta={<FreshnessLabel updatedAt={cacheQuery.dataUpdatedAt} refreshing={cacheQuery.isFetching} />}
        actions={
          <Button
            size="sm"
            icon={<RefreshCw className={`h-3.5 w-3.5 ${cacheQuery.isFetching ? "animate-spin" : ""}`} />}
            onClick={() => void cacheQuery.refetch()}
          >
            刷新
          </Button>
        }
      />

      {!permissions.canWrite && (
        <InlineAlert tone="warn" title="只读令牌">
          {writeBlocked}。可以查看缓存统计，但不能开启缓存或清理条目。
        </InlineAlert>
      )}

      {cacheQuery.isPending ? (
        <SkeletonCards count={4} />
      ) : (
        <>
          <section className="rounded-[var(--radius-panel)] border border-line bg-surface p-4">
            <Switch
              checked={Boolean(cache?.enabled)}
              onCheckedChange={(enabled) => toggle.mutate(enabled)}
              disabled={!permissions.canWrite}
              label="启用精确匹配响应缓存"
              description={
                permissions.canWrite
                  ? "命中不计上游费用；关闭后新请求不再读写缓存，已有条目保留。"
                  : `${writeBlocked}。`
              }
            />
            <div className="mt-3 flex flex-wrap items-center gap-3 text-[12px] text-ink-3">
              <StatusBadge status={cache?.enabled ? { label: "已开启", tone: "ok" } : { label: "已关闭", tone: "neutral" }} />
              {cache?.mode && <span>匹配模式 {cache.mode}</span>}
              {cache?.ttl && <span>有效期 {cache.ttl}</span>}
            </div>
          </section>

          <div className="grid gap-4 sm:grid-cols-2 xl:grid-cols-5">
            <Metric label="命中率" value={cache?.hit_rate !== undefined ? formatPercent(cache.hit_rate * (cache.hit_rate <= 1 ? 100 : 1)) : "—"} tone="ok" hint={<span>{stats?.hits ?? 0} 命中 · {stats?.misses ?? 0} 未命中</span>} />
            <Metric label="缓存条目" value={stats?.entries ?? 0} hint={<span>上限 {stats?.max_entries ?? 0}</span>} />
            <Metric label="节省 Token" value={formatTokens((stats?.saved_prompt_tokens ?? 0) + (stats?.saved_completion_tokens ?? 0))} hint={<span>命中请求累计</span>} />
            <Metric label="节省费用" value={formatMoney(cache?.saved_usd ?? 0)} tone="ok" hint={<span>按近 30 天混合单价估算</span>} />
            <Metric label="占用空间" value={formatBytes(stats?.bytes ?? 0)} hint={<span>淘汰 {stats?.evictions ?? 0} 条</span>} />
          </div>

          <div className="grid gap-4 lg:grid-cols-2">
            <section className="rounded-[var(--radius-panel)] border border-line bg-surface p-4">
              <h2 className="mb-3 text-[16px] font-semibold text-ink">容量</h2>
              <ProgressMeter value={fill} label={`${stats?.entries ?? 0} / ${stats?.max_entries ?? 0} 条`} tone={fill > 85 ? "warn" : "brand"} />
              <DescriptionList
                className="mt-3"
                items={[
                  { label: "过期条目", value: stats?.expired ?? 0, mono: true },
                  { label: "淘汰条目", value: stats?.evictions ?? 0, mono: true },
                ]}
              />
            </section>

            <section className="rounded-[var(--radius-panel)] border border-line bg-surface p-4">
              <h2 className="mb-3 text-[16px] font-semibold text-ink">维护</h2>
              <p className="text-[12px] leading-relaxed text-ink-2">
                清理只移除已过期条目；重置统计不会删除缓存内容。两者都不影响历史请求与费用记录。
              </p>
              <div className="mt-3 flex flex-wrap gap-2">
                <Button size="sm" variant="warn" icon={<Trash2 className="h-3.5 w-3.5" />} disabled={!permissions.canWrite} title={writeBlocked} onClick={() => setConfirm("purge")}>
                  清理过期缓存
                </Button>
                <Button size="sm" variant="danger" icon={<Database className="h-3.5 w-3.5" />} disabled={!permissions.canWrite} title={writeBlocked} onClick={() => setConfirm("reset")}>
                  重置统计
                </Button>
              </div>
            </section>
          </div>

          <InlineAlert tone="info" title="缓存键包含什么">
            规范化后的请求参数与消息内容共同参与哈希，模型、温度、工具定义与图片都会影响命中。命中日志与普通请求一样计入审计。
          </InlineAlert>
        </>
      )}

      <ConfirmDialog
        open={Boolean(confirm)}
        onOpenChange={(open) => !open && setConfirm(null)}
        title={confirm === "purge" ? "清理过期缓存" : "重置缓存统计"}
        message={confirm === "purge" ? "移除所有已过期条目？" : "把命中、未命中与淘汰计数清零？"}
        impact={confirm === "purge" ? ["过期条目会立即释放", "仍然有效的缓存条目保留"] : ["缓存内容保留", "历史请求记录不受影响"]}
        tone="warn"
        confirmLabel={confirm === "purge" ? "确认清理" : "确认重置"}
        loading={purge.isPending || reset.isPending}
        onConfirm={() => (confirm === "purge" ? purge.mutate() : reset.mutate())}
      />
    </div>
  );
}
