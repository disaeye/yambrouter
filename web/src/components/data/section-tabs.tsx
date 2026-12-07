import { NavLink } from "react-router-dom";
import { cn } from "../../lib/cn";

export interface DomainTabItem {
  to: string;
  label: string;
  end?: boolean;
}

export const CHANNELS_TABS: DomainTabItem[] = [
  { to: "/channels", label: "渠道列表", end: true },
  { to: "/models", label: "模型拨测" },
];

export const REQUESTS_TABS: DomainTabItem[] = [
  { to: "/requests", label: "请求日志", end: true },
  { to: "/tracing", label: "请求追踪" },
];

export const COST_TABS: DomainTabItem[] = [
  { to: "/cost", label: "成本分析", end: true },
  { to: "/cost/prices", label: "价格表" },
  { to: "/quotas/projects", label: "项目配额" },
];

export const ACCESS_TABS: DomainTabItem[] = [
  { to: "/access/api-keys", label: "客户端密钥" },
  { to: "/access/admin-tokens", label: "控制台令牌" },
];

export const SYSTEM_TABS: DomainTabItem[] = [
  { to: "/proxies", label: "代理配置" },
  { to: "/plugins", label: "渠道插件" },
  { to: "/resilience", label: "容灾与重试" },
  { to: "/cache", label: "响应缓存" },
  { to: "/access/actions", label: "上游动作日志" },
  { to: "/generations", label: "生成任务" },
];

export function DomainTabs({
  items,
  ariaLabel,
  className,
}: {
  items: DomainTabItem[];
  ariaLabel: string;
  className?: string;
}) {
  return (
    <nav
      aria-label={ariaLabel}
      className={cn("flex items-center gap-1 overflow-x-auto border-b border-line pb-2", className)}
    >
      {items.map((item) => (
        <NavLink
          key={item.to}
          to={item.to}
          end={item.end}
          className={({ isActive }) =>
            cn(
              "inline-flex h-8 shrink-0 items-center rounded-[var(--radius-control)] px-3 text-[12px] font-medium transition-colors",
              isActive ? "bg-brand/10 text-brand" : "text-ink-2 hover:bg-surface-2 hover:text-ink",
            )
          }
        >
          {item.label}
        </NavLink>
      ))}
    </nav>
  );
}
