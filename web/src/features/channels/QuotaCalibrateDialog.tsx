import { useEffect, useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { RotateCcw } from "lucide-react";
import { api } from "../../lib/api";
import { queryKeys } from "../../lib/query";
import { toLocalInputValue } from "../../lib/format";
import { Dialog } from "../../components/ui/dialog";
import { Button } from "../../components/ui/button";
import { FormField, Input } from "../../components/ui/field";
import { useToast } from "../../components/ui/toast";
import type { ProviderQuota } from "../../types";

export function formatQuotaAmount(quota: ProviderQuota): string {
  if (quota.window_metric === "requests") {
    return `${Math.round(quota.remaining).toLocaleString("zh-CN")} 次`;
  }
  if (quota.window_metric === "tokens" || quota.type === "tokens") {
    return `${Math.round(quota.remaining).toLocaleString("zh-CN")} tok`;
  }
  const symbol = quota.currency === "CNY" ? "¥" : "$";
  return `${symbol}${quota.remaining.toFixed(2)}`;
}

export function formatQuotaResetCountdown(resetAt?: string): string {
  if (!resetAt) return "";
  const ms = new Date(resetAt).getTime() - Date.now();
  if (Number.isNaN(ms)) return "";
  if (ms <= 0) return "已到重置时间";
  const mins = Math.floor(ms / 60_000);
  if (mins < 60) return `${mins}m 后重置`;
  const hours = Math.floor(mins / 60);
  const remMins = mins % 60;
  if (hours < 24) return `${hours}h${remMins > 0 ? `${remMins}m` : ""} 后重置`;
  const days = Math.floor(hours / 24);
  return `${days}d${hours % 24 > 0 ? `${hours % 24}h` : ""} 后重置`;
}

export function QuotaCalibrateDialog({
  open,
  onOpenChange,
  providerId,
  providerName,
  quota,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  providerId: string;
  providerName: string;
  quota?: ProviderQuota;
}) {
  const queryClient = useQueryClient();
  const { toast } = useToast();
  const [remaining, setRemaining] = useState("");
  const [total, setTotal] = useState("");
  const [resetAt, setResetAt] = useState("");

  useEffect(() => {
    if (!open) return;
    setRemaining(quota ? String(quota.remaining) : "");
    setTotal(quota ? String(quota.total) : "");
    setResetAt(quota?.reset_at ? toLocalInputValue(quota.reset_at) : "");
  }, [open, quota]);

  const invalidate = async () => {
    await queryClient.invalidateQueries({ queryKey: queryKeys.channel(providerId) });
    await queryClient.invalidateQueries({ queryKey: queryKeys.workbench });
    await queryClient.invalidateQueries({ queryKey: queryKeys.providers });
  };

  const calibrate = useMutation({
    mutationFn: (resetWindow: boolean) => {
      const payload: {
        remaining?: number;
        total?: number;
        reset_at?: string;
        reset_window?: boolean;
      } = {};
      if (resetWindow) {
        payload.reset_window = true;
      } else {
        if (remaining.trim() !== "") payload.remaining = Number(remaining);
        if (total.trim() !== "") payload.total = Number(total);
        if (resetAt.trim() !== "") {
          const parsed = new Date(resetAt);
          if (!Number.isNaN(parsed.getTime())) {
            payload.reset_at = parsed.toISOString();
          }
        }
      }
      return api.calibrateProviderQuota(providerId, payload);
    },
    onSuccess: async (_, resetWindow) => {
      toast({
        tone: "success",
        title: resetWindow ? "用量窗口已重置" : "额度窗口已校准",
      });
      await invalidate();
      onOpenChange(false);
    },
    onError: (err) =>
      toast({
        tone: "error",
        title: "校准失败",
        description: err instanceof Error ? err.message : "未知错误",
      }),
  });

  const applyPreset = (hoursOffset?: number, midnight?: boolean) => {
    const now = new Date();
    let target: Date;
    if (midnight) {
      target = new Date(now.getFullYear(), now.getMonth(), now.getDate() + 1, 0, 0, 0);
    } else {
      target = new Date(now.getTime() + (hoursOffset ?? 5) * 3600_000);
    }
    setResetAt(toLocalInputValue(target.toISOString()));
  };

  return (
    <Dialog
      open={open}
      onOpenChange={onOpenChange}
      title={`校准额度与用量窗口 · ${providerName}`}
      description="手动同步平台剩余额度或重置周期，用于无公开余额 API 的订阅套餐或 5 小时窗口校准。"
      footer={
        <>
          <Button
            variant="warn"
            icon={<RotateCcw className="h-3.5 w-3.5" />}
            loading={calibrate.isPending}
            onClick={() => calibrate.mutate(true)}
          >
            立即重置本周期
          </Button>
          <div className="ml-auto flex gap-2">
            <Button onClick={() => onOpenChange(false)}>取消</Button>
            <Button variant="primary" loading={calibrate.isPending} onClick={() => calibrate.mutate(false)}>
              保存校准
            </Button>
          </div>
        </>
      }
    >
      <div className="space-y-3">
        <div className="grid gap-3 sm:grid-cols-2">
          <FormField label="当前剩余额度" hint="如剩余次数、Token 或金额">
            <Input
              type="number"
              step="any"
              min={0}
              value={remaining}
              onChange={(e) => setRemaining(e.target.value)}
              className="mono"
            />
          </FormField>
          <FormField label="周期总额度" hint="留空保持不变">
            <Input
              type="number"
              step="any"
              min={0}
              value={total}
              onChange={(e) => setTotal(e.target.value)}
              className="mono"
            />
          </FormField>
        </div>

        <FormField label="下次重置时间" hint="到达该时间后，套餐将自动解除耗尽冷却并开启新周期">
          <Input
            type="datetime-local"
            value={resetAt}
            onChange={(e) => setResetAt(e.target.value)}
            className="mono"
          />
        </FormField>

        <div className="flex flex-wrap gap-1.5">
          <span className="self-center text-[11px] text-ink-3">快捷时间：</span>
          <Button size="sm" variant="ghost" onClick={() => applyPreset(5, false)}>
            +5 小时
          </Button>
          <Button size="sm" variant="ghost" onClick={() => applyPreset(undefined, true)}>
            明日 00:00
          </Button>
          <Button size="sm" variant="ghost" onClick={() => applyPreset(24 * 7, false)}>
            +7 天
          </Button>
        </div>
      </div>
    </Dialog>
  );
}
