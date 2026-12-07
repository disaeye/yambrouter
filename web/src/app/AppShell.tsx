import { useEffect, useMemo, useRef, useState } from "react";
import { NavLink, Outlet, useLocation, useNavigate } from "react-router-dom";
import * as DialogPrimitive from "@radix-ui/react-dialog";
import {
  Activity,
  Blocks,
  ChevronDown,
  ChevronRight,
  ChevronsLeft,
  ChevronsRight,
  CircleHelp,
  Coins,
  Command,
  Cpu,
  Database,
  FileText,
  FolderTree,
  GitFork,
  Globe,
  History,
  Image,
  Key,
  LayoutDashboard,
  Menu,
  MessageSquare,
  Moon,
  Radio,
  Server,
  ShieldCheck,
  Sun,
  SunMoon,
  Tag,
  Terminal,
  Waypoints,
  X,
} from "lucide-react";
import { cn } from "../lib/cn";
import { usePersistentState } from "../hooks";
import { useGateway } from "./providers";
import { useTheme } from "./theme";
import { CommandPalette } from "./CommandPalette";
import { IconButton } from "../components/ui/button";
import { Tooltip } from "../components/ui/menu";

interface NavItem {
  to: string;
  label: string;
  icon: React.ComponentType<{ className?: string }>;
  end?: boolean;
  activePrefixes?: string[];
}

const CORE_NAV: NavItem[] = [
  { to: "/overview", label: "运行总览", icon: LayoutDashboard },
  { to: "/channels", label: "渠道管理", icon: Server, activePrefixes: ["/channels", "/models"] },
  { to: "/routes", label: "路由规则", icon: GitFork },
  { to: "/requests", label: "请求中心", icon: FileText, activePrefixes: ["/requests", "/tracing"] },
  { to: "/cost", label: "成本与配额", icon: Coins, activePrefixes: ["/cost", "/quotas"] },
  { to: "/access/api-keys", label: "访问控制", icon: Key, activePrefixes: ["/access/api-keys", "/access/admin-tokens"] },
  { to: "/playground", label: "对话调试", icon: MessageSquare },
];

const SYSTEM_NAV: NavItem[] = [
  { to: "/proxies", label: "代理配置", icon: Globe },
  { to: "/plugins", label: "渠道插件", icon: Blocks },
  { to: "/resilience", label: "容灾与重试", icon: Radio },
  { to: "/cache", label: "响应缓存", icon: Database },
  { to: "/access/actions", label: "上游动作日志", icon: History },
  { to: "/generations", label: "生成任务", icon: Image },
];

const ROUTE_META: { prefix: string; label: string; section: string; icon?: React.ComponentType<{ className?: string }> }[] = [
  { prefix: "/overview", label: "运行总览", section: "工作台", icon: LayoutDashboard },
  { prefix: "/channels", label: "渠道管理", section: "渠道与模型", icon: Server },
  { prefix: "/models", label: "模型可用性拨测", section: "渠道与模型", icon: Cpu },
  { prefix: "/routes", label: "路由规则", section: "路由规则", icon: GitFork },
  { prefix: "/requests", label: "请求中心", section: "请求中心", icon: FileText },
  { prefix: "/tracing", label: "请求追踪", section: "请求中心", icon: Activity },
  { prefix: "/cost/prices", label: "价格表", section: "成本与配额", icon: Tag },
  { prefix: "/cost", label: "成本分析", section: "成本与配额", icon: Coins },
  { prefix: "/quotas/projects", label: "项目与团队配额", section: "成本与配额", icon: FolderTree },
  { prefix: "/access/api-keys", label: "客户端 API 密钥", section: "访问控制", icon: Key },
  { prefix: "/access/admin-tokens", label: "控制台管理令牌", section: "访问控制", icon: ShieldCheck },
  { prefix: "/playground", label: "对话调试", section: "对话调试", icon: MessageSquare },
  { prefix: "/proxies", label: "代理配置", section: "系统管理", icon: Globe },
  { prefix: "/plugins", label: "渠道插件", section: "系统管理", icon: Blocks },
  { prefix: "/resilience", label: "容灾与重试", section: "系统管理", icon: Radio },
  { prefix: "/cache", label: "响应缓存", section: "系统管理", icon: Database },
  { prefix: "/access/actions", label: "上游动作日志", section: "系统管理", icon: History },
  { prefix: "/generations", label: "生成任务", section: "系统管理", icon: Image },
  { prefix: "/getting-started", label: "快速接入", section: "指南", icon: Terminal },
  { prefix: "/help", label: "快捷键与使用帮助", section: "帮助", icon: CircleHelp },
];

const SORTED_META = [...ROUTE_META].sort((a, b) => b.prefix.length - a.prefix.length);

function matchesPrefix(pathname: string, prefix: string) {
  return pathname === prefix || pathname.startsWith(`${prefix}/`);
}

function currentItem(pathname: string) {
  return (
    SORTED_META.find((item) => matchesPrefix(pathname, item.prefix)) ?? {
      prefix: "/overview",
      label: "运行总览",
      section: "工作台",
    }
  );
}

function ThemeControl() {
  const { choice, setChoice } = useTheme();
  const order: Array<typeof choice> = ["light", "dark", "system"];
  const next = order[(order.indexOf(choice) + 1) % order.length];
  const Icon = choice === "light" ? Sun : choice === "dark" ? Moon : SunMoon;

  return (
    <Tooltip content={`当前主题：${choice === "light" ? "浅色" : choice === "dark" ? "深色" : "跟随系统"}，点击切换`}>
      <IconButton
        label="切换主题"
        icon={<Icon className="h-4 w-4" />}
        onClick={() => setChoice(next)}
      />
    </Tooltip>
  );
}

export function AppShell() {
  const location = useLocation();
  const navigate = useNavigate();
  const gateway = useGateway();
  const [collapsed, setCollapsed] = usePersistentState("yamb_sidebar_collapsed", false);
  const [systemOpen, setSystemOpen] = usePersistentState("yamb_system_nav_open", false);
  const [mobileOpen, setMobileOpen] = useState(false);
  const [paletteOpen, setPaletteOpen] = useState(false);
  const searchButtonRef = useRef<HTMLButtonElement>(null);

  const active = currentItem(location.pathname);
  const isSystemRoute = SYSTEM_NAV.some((item) => matchesPrefix(location.pathname, item.to));

  useEffect(() => {
    if (isSystemRoute && !systemOpen) {
      setSystemOpen(true);
    }
  }, [isSystemRoute, setSystemOpen, systemOpen]);

  useEffect(() => {
    setMobileOpen(false);
  }, [location.pathname]);

  useEffect(() => {
    document.title = `${active.label} · YamBRouter`;
  }, [active.label]);

  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === "k") {
        event.preventDefault();
        setPaletteOpen((open) => !open);
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, []);

  // g 前缀导航：g o / g r / g c / g p
  useEffect(() => {
    let armed = false;
    let timer: ReturnType<typeof setTimeout>;
    const destinations: Record<string, string> = {
      o: "/overview",
      r: "/requests",
      c: "/channels",
      p: "/playground",
    };
    const onKeyDown = (event: KeyboardEvent) => {
      const target = event.target as HTMLElement | null;
      if (
        target &&
        (target.tagName === "INPUT" || target.tagName === "TEXTAREA" || target.isContentEditable)
      ) {
        return;
      }
      if (event.metaKey || event.ctrlKey || event.altKey) return;
      if (armed && destinations[event.key.toLowerCase()]) {
        event.preventDefault();
        navigate(destinations[event.key.toLowerCase()]);
        armed = false;
        clearTimeout(timer);
        return;
      }
      if (event.key.toLowerCase() === "g") {
        armed = true;
        clearTimeout(timer);
        timer = setTimeout(() => {
          armed = false;
        }, 900);
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => {
      window.removeEventListener("keydown", onKeyDown);
      clearTimeout(timer);
    };
  }, [navigate]);

  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      const target = event.target as HTMLElement | null;
      const editing =
        target &&
        (target.tagName === "INPUT" ||
          target.tagName === "TEXTAREA" ||
          target.tagName === "SELECT" ||
          target.isContentEditable);
      if (event.key === "?" && !editing && !event.metaKey && !event.ctrlKey && !event.altKey) {
        event.preventDefault();
        navigate("/help");
        return;
      }
      if (event.key !== "/" || event.metaKey || event.ctrlKey || event.altKey) return;
      if (editing) return;
      const input = document.querySelector<HTMLElement>("[data-search-input]");
      if (input) {
        event.preventDefault();
        input.focus();
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [navigate]);

  const statusText =
    gateway.status === "online"
      ? "数据面正常"
      : gateway.status === "unauthorized"
        ? "令牌未通过"
        : gateway.status === "checking"
          ? "正在连接"
          : "连接异常";

  const renderNavItem = (item: NavItem, sectionLabel: string) => {
    const Icon = item.icon;
    const prefixActive = item.activePrefixes?.some((prefix) => matchesPrefix(location.pathname, prefix));
    const link = (
      <NavLink
        key={item.to}
        to={item.to}
        end={item.end}
        className={({ isActive }) => {
          const activeNow = prefixActive ?? isActive;
          return cn(
            "flex h-9 items-center gap-2.5 rounded-[var(--radius-control)] px-2.5 text-[13px] font-medium transition-colors",
            collapsed && "justify-center px-0",
            activeNow
              ? "bg-brand/10 text-brand"
              : "text-ink-2 hover:bg-surface-2 hover:text-ink",
          );
        }}
      >
        <Icon className="h-4 w-4 shrink-0" />
        {!collapsed && <span className="truncate">{item.label}</span>}
      </NavLink>
    );
    return collapsed ? (
      <Tooltip key={item.to} content={`${sectionLabel} · ${item.label}`} side="right">
        {link}
      </Tooltip>
    ) : (
      link
    );
  };

  const sidebarBody = useMemo(
    () => (
      <div className="flex h-full min-h-0 flex-col">
        <div className={cn("flex h-14 items-center gap-2.5 border-b border-line px-3", collapsed && "justify-center px-0")}>
          <span className="flex h-8 w-8 shrink-0 items-center justify-center rounded-[var(--radius-panel)] border border-brand/30 bg-brand/10 text-brand">
            <Waypoints className="h-[17px] w-[17px]" />
          </span>
          {!collapsed && (
            <div className="min-w-0 flex-1">
              <div className="truncate text-[14px] font-semibold tracking-tight text-ink">YamBRouter</div>
              <div className="text-[12px] text-ink-3">大模型网关</div>
            </div>
          )}
          {!collapsed && (
            <IconButton
              label="收起侧栏"
              size="sm"
              icon={<ChevronsLeft className="h-4 w-4" />}
              onClick={() => setCollapsed(true)}
              className="hidden md:inline-flex"
            />
          )}
        </div>

        <nav className="min-h-0 flex-1 space-y-4 overflow-y-auto px-2 py-3" aria-label="主导航">
          <div className="space-y-0.5">
            {CORE_NAV.map((item) => renderNavItem(item, "核心"))}
          </div>

          <div className="border-t border-line pt-3">
            {collapsed ? (
              <div className="space-y-0.5">
                {SYSTEM_NAV.map((item) => renderNavItem(item, "系统管理"))}
              </div>
            ) : (
              <>
                <button
                  type="button"
                  aria-expanded={systemOpen}
                  onClick={() => setSystemOpen((prev) => !prev)}
                  className="flex h-8 w-full items-center justify-between rounded-[var(--radius-control)] px-2.5 text-[12px] font-medium text-ink-3 transition-colors hover:bg-surface-2 hover:text-ink"
                >
                  <span>系统管理</span>
                  {systemOpen ? <ChevronDown className="h-3.5 w-3.5" /> : <ChevronRight className="h-3.5 w-3.5" />}
                </button>
                {systemOpen && (
                  <div className="mt-1 space-y-0.5">
                    {SYSTEM_NAV.map((item) => renderNavItem(item, "系统管理"))}
                  </div>
                )}
              </>
            )}
          </div>
        </nav>

        <div className="border-t border-line p-2 space-y-1">
          {collapsed ? (
            <>
              <Tooltip content="快速接入" side="right">
                <NavLink
                  to="/getting-started"
                  className={({ isActive }) =>
                    cn(
                      "flex h-9 items-center justify-center rounded-[var(--radius-control)] text-[13px] font-medium transition-colors",
                      isActive ? "bg-brand/10 text-brand" : "text-ink-2 hover:bg-surface-2 hover:text-ink",
                    )
                  }
                >
                  <Terminal className="h-4 w-4 shrink-0" />
                </NavLink>
              </Tooltip>
              <IconButton
                label="展开侧栏"
                size="sm"
                icon={<ChevronsRight className="h-4 w-4" />}
                onClick={() => setCollapsed(false)}
                className="w-full"
              />
            </>
          ) : (
            <NavLink
              to="/getting-started"
              className={({ isActive }) =>
                cn(
                  "flex h-9 items-center gap-2.5 rounded-[var(--radius-control)] px-2.5 text-[13px] font-medium transition-colors",
                  isActive ? "bg-brand/10 text-brand" : "text-ink-2 hover:bg-surface-2 hover:text-ink",
                )
              }
            >
              <Terminal className="h-4 w-4 shrink-0" />
              <span>快速接入</span>
            </NavLink>
          )}
        </div>
      </div>
    ),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [collapsed, location.pathname, setCollapsed, setSystemOpen, systemOpen],
  );

  return (
    <div className="min-h-screen bg-canvas text-ink">
      <a
        href="#main-content"
        className="sr-only-focusable fixed left-3 top-3 z-[70] rounded-[var(--radius-control)] bg-brand px-3 py-2 text-[13px] text-on-brand"
      >
        跳到主要内容
      </a>

      <aside
        className={cn(
          "fixed inset-y-0 left-0 z-30 hidden shrink-0 border-r border-line bg-surface transition-[width] duration-200 md:block",
          collapsed ? "w-16" : "w-[232px]",
        )}
      >
        {sidebarBody}
      </aside>

      <DialogPrimitive.Root open={mobileOpen} onOpenChange={setMobileOpen}>
        <DialogPrimitive.Portal>
          <DialogPrimitive.Overlay className="overlay-backdrop fixed inset-0 z-40 bg-[var(--overlay)] md:hidden" />
          <DialogPrimitive.Content
            aria-describedby={undefined}
            className="fixed inset-y-0 left-0 z-40 w-[264px] border-r border-line bg-surface shadow-[var(--shadow-overlay)] focus:outline-none md:hidden"
          >
            <DialogPrimitive.Title className="sr-only">导航菜单</DialogPrimitive.Title>
            <div className="absolute right-2 top-3 z-10">
              <DialogPrimitive.Close asChild>
                <IconButton label="关闭导航" icon={<X className="h-4 w-4" />} />
              </DialogPrimitive.Close>
            </div>
            {sidebarBody}
          </DialogPrimitive.Content>
        </DialogPrimitive.Portal>
      </DialogPrimitive.Root>

      <div className={cn("min-w-0 transition-[padding] duration-200", collapsed ? "md:pl-16" : "md:pl-[232px]")}>
        <header className="sticky top-0 z-20 border-b border-line bg-canvas/95 backdrop-blur">
          <div className="flex h-14 items-center gap-2 px-4 lg:px-6">
            <IconButton
              label="打开导航"
              icon={<Menu className="h-4 w-4" />}
              onClick={() => setMobileOpen(true)}
              className="md:hidden"
            />

            <div className="min-w-0 flex-1">
              <div className="truncate text-[13px] font-medium text-ink-2">
                {active.section}
                <span className="mx-1.5 text-ink-3">/</span>
                <span className="text-ink">{active.label}</span>
              </div>
            </div>

            <button
              ref={searchButtonRef}
              type="button"
              onClick={() => setPaletteOpen(true)}
              className="inline-flex h-8 items-center gap-2 rounded-[var(--radius-control)] border border-line bg-surface px-2.5 text-[12px] text-ink-3 transition-colors hover:border-line-2 hover:text-ink-2"
              aria-label="搜索与命令 ⌘K"
            >
              <Command className="h-3.5 w-3.5" />
              <span className="hidden sm:inline">搜索与命令</span>
              <kbd className="mono hidden rounded border border-line bg-surface-2 px-1 text-[12px] sm:inline">
                ⌘K
              </kbd>
            </button>

            <span className="hidden items-center gap-1.5 rounded-full border border-line bg-surface px-2.5 py-1 text-[12px] text-ink-2 lg:inline-flex">
              <span
                className={cn(
                  "h-1.5 w-1.5 rounded-full",
                  gateway.status === "online"
                    ? "bg-ok"
                    : gateway.status === "unauthorized"
                      ? "bg-warn"
                      : "animate-pulse bg-danger",
                )}
                aria-hidden
              />
              {statusText}
            </span>

            <ThemeControl />
            <Tooltip content="快捷键与使用帮助 (?)">
              <IconButton
                label="快捷键与帮助"
                icon={<CircleHelp className="h-4 w-4" />}
                onClick={() => navigate("/help")}
              />
            </Tooltip>
            <Tooltip content="配置控制台管理令牌">
              <IconButton
                label="控制台管理令牌"
                icon={<ShieldCheck className="h-4 w-4" />}
                onClick={gateway.openTokenDialog}
              />
            </Tooltip>
            <NavLink
              to="/getting-started"
              className="hidden h-8 items-center gap-1.5 rounded-[var(--radius-control)] border border-line bg-surface px-3 text-[12px] font-medium text-ink-2 transition-colors hover:border-line-2 hover:text-ink sm:inline-flex"
            >
              <Terminal className="h-3.5 w-3.5" />
              快速接入
            </NavLink>
          </div>
        </header>

        {gateway.status === "unauthorized" && (
          <div className="border-b border-warn/30 bg-warn/8 px-4 py-2 text-[12px] text-warn lg:px-6">
            当前控制台管理令牌未通过验证，页面数据可能为空或操作被拒绝。
            <button type="button" className="ml-2 font-medium underline" onClick={gateway.openTokenDialog}>
              重新配置令牌
            </button>
          </div>
        )}

        <main id="main-content" className="mx-auto w-full max-w-[1600px] px-4 py-5 lg:px-6 lg:py-6">
          <Outlet />
        </main>
      </div>

      <CommandPalette open={paletteOpen} onOpenChange={setPaletteOpen} />
    </div>
  );
}
