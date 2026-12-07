import { useEffect, useMemo, useRef, useState } from "react";
import { useNavigate } from "react-router-dom";
import * as DialogPrimitive from "@radix-ui/react-dialog";
import {
  Activity,
  ArrowRight,
  Blocks,
  Coins,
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
  MessageSquare,
  Plus,
  Radio,
  Search,
  Server,
  ShieldCheck,
  Tag,
  Terminal,
  Waypoints,
} from "lucide-react";
import { useQuery } from "@tanstack/react-query";
import { api } from "../lib/api";
import { queryKeys } from "../lib/query";
import { useGateway } from "./providers";
import { cn } from "../lib/cn";
import { useTheme } from "./theme";

interface PaletteEntry {
  id: string;
  group: string;
  core?: boolean;
  title: string;
  hint?: string;
  icon: React.ComponentType<{ className?: string }>;
  keywords?: string;
  run: () => void;
}

const AREAS = [
  { id: "overview", group: "页面", core: true, title: "运行总览", to: "/overview", icon: LayoutDashboard },
  { id: "channels", group: "页面", core: true, title: "渠道管理", to: "/channels", icon: Server },
  { id: "routes", group: "页面", core: true, title: "路由规则", to: "/routes", icon: GitFork },
  { id: "requests", group: "页面", core: true, title: "请求中心", to: "/requests", icon: FileText },
  { id: "cost", group: "页面", core: true, title: "成本分析", to: "/cost", icon: Coins },
  { id: "keys", group: "页面", core: true, title: "访问控制 · 客户端密钥", to: "/access/api-keys", icon: Key },
  { id: "playground", group: "页面", core: true, title: "对话调试", to: "/playground", icon: MessageSquare },
  { id: "models", group: "页面", core: false, title: "渠道管理 · 模型拨测", to: "/models", icon: Cpu },
  { id: "prices", group: "页面", core: false, title: "成本与配额 · 价格表", to: "/cost/prices", icon: Tag },
  { id: "projects", group: "页面", core: false, title: "成本与配额 · 项目配额", to: "/quotas/projects", icon: FolderTree },
  { id: "tracing", group: "页面", core: false, title: "请求中心 · 请求追踪", to: "/tracing", icon: Activity },
  { id: "admin", group: "页面", core: false, title: "访问控制 · 控制台令牌", to: "/access/admin-tokens", icon: ShieldCheck },
  { id: "proxies", group: "页面", core: false, title: "系统管理 · 代理配置", to: "/proxies", icon: Globe },
  { id: "plugins", group: "页面", core: false, title: "系统管理 · 渠道插件", to: "/plugins", icon: Blocks },
  { id: "resilience", group: "页面", core: false, title: "系统管理 · 容灾与重试", to: "/resilience", icon: Radio },
  { id: "cache", group: "页面", core: false, title: "系统管理 · 响应缓存", to: "/cache", icon: Database },
  { id: "actions", group: "页面", core: false, title: "系统管理 · 上游动作日志", to: "/access/actions", icon: History },
  { id: "generations", group: "页面", core: false, title: "系统管理 · 生成任务", to: "/generations", icon: Image },
  { id: "start", group: "页面", core: false, title: "快速接入", to: "/getting-started", icon: Terminal },
];

export function CommandPalette({
  open,
  onOpenChange,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const navigate = useNavigate();
  const gateway = useGateway();
  const { choice, setChoice } = useTheme();
  const [query, setQuery] = useState("");
  const [index, setIndex] = useState(0);
  const listRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (open) {
      setQuery("");
      setIndex(0);
    }
  }, [open]);

  const channelsQuery = useQuery({
    queryKey: queryKeys.providers,
    queryFn: () => api.getProviders(),
    enabled: open,
    staleTime: 60_000,
  });
  const projectsQuery = useQuery({
    queryKey: queryKeys.projects,
    queryFn: () => api.getProjects(),
    enabled: open,
    staleTime: 60_000,
  });
  const requestQuery = useQuery({
    queryKey: ["palette-requests", query],
    queryFn: () => api.getLogs({ q: query.trim(), limit: 5 }),
    enabled: open && query.trim().length >= 2,
    staleTime: 10_000,
  });

  const entries = useMemo<PaletteEntry[]>(() => {
    const pages: PaletteEntry[] = AREAS.map((area) => ({
      id: `page-${area.id}`,
      group: area.group,
      core: area.core,
      title: area.title,
      icon: area.icon,
      keywords: area.to,
      run: () => {
        navigate(area.to);
        onOpenChange(false);
      },
    }));

    const commands: PaletteEntry[] = [
      {
        id: "cmd-new-channel",
        group: "操作",
        core: true,
        title: "接入新渠道",
        icon: Plus,
        keywords: "new channel provider create",
        run: () => {
          navigate("/channels/new/edit");
          onOpenChange(false);
        },
      },
      {
        id: "cmd-new-route",
        group: "操作",
        core: true,
        title: "新建路由规则",
        icon: Plus,
        keywords: "new route rule create",
        run: () => {
          navigate("/routes/new");
          onOpenChange(false);
        },
      },
      {
        id: "cmd-new-key",
        group: "操作",
        core: true,
        title: "新建客户端密钥",
        icon: Plus,
        keywords: "new api key token create",
        run: () => {
          navigate("/access/api-keys?create=1");
          onOpenChange(false);
        },
      },
      {
        id: "cmd-theme",
        group: "操作",
        core: true,
        title: `切换到${choice === "light" ? "深色" : choice === "dark" ? "跟随系统" : "浅色"}主题`,
        icon: Waypoints,
        run: () => {
          setChoice(choice === "light" ? "dark" : choice === "dark" ? "system" : "light");
          onOpenChange(false);
        },
      },
      {
        id: "cmd-token",
        group: "操作",
        core: true,
        title: "配置控制台管理令牌",
        icon: ShieldCheck,
        run: () => {
          gateway.openTokenDialog();
          onOpenChange(false);
        },
      },
      {
        id: "cmd-retry",
        group: "操作",
        title: "重新连接网关并刷新数据",
        icon: Activity,
        run: () => {
          gateway.retry();
          onOpenChange(false);
        },
      },
    ];

    const providerList = Array.isArray(channelsQuery.data)
      ? channelsQuery.data
      : (channelsQuery.data?.items ?? []);
    const channelEntries: PaletteEntry[] = providerList.map((channel) => ({
      id: `channel-${channel.id}`,
      group: "渠道",
      title: channel.name,
      hint: channel.status,
      icon: Server,
      keywords: `${channel.driver} ${channel.models_supported}`,
      run: () => {
        navigate(`/channels/${channel.id}`);
        onOpenChange(false);
      },
    }));

    const modelNames = new Set<string>();
    for (const provider of providerList) {
      for (const model of (provider.models_supported ?? "").split(/[,\s]+/)) {
        const name = model.trim();
        if (name && name !== "*") modelNames.add(name);
      }
    }
    const modelEntries: PaletteEntry[] = [...modelNames].map((model) => ({
      id: `model-${model}`,
      group: "模型",
      title: model,
      icon: Server,
      run: () => {
        navigate(`/requests?model=${encodeURIComponent(model)}`);
        onOpenChange(false);
      },
    }));

    const projectEntries: PaletteEntry[] = (projectsQuery.data ?? []).map((project) => ({
      id: `project-${project.project_id}`,
      group: "项目",
      title: project.project_name,
      hint: `${project.key_count} 把密钥`,
      icon: FolderTree,
      run: () => {
        navigate(`/quotas/projects/${project.project_id}`);
        onOpenChange(false);
      },
    }));

    const requestEntries: PaletteEntry[] = (requestQuery.data?.items ?? []).map((log) => ({
      id: `request-${log.id}`,
      group: "请求",
      title: log.request_id || log.id,
      hint: `${log.status_code} · ${log.model_requested}`,
      icon: FileText,
      keywords: `${log.model_requested} ${log.final_provider_name}`,
      run: () => {
        navigate(`/requests/${log.request_id || log.id}`);
        onOpenChange(false);
      },
    }));

    return [...pages, ...commands, ...channelEntries, ...modelEntries, ...projectEntries, ...requestEntries];
  }, [channelsQuery.data, choice, gateway, navigate, onOpenChange, projectsQuery.data, requestQuery.data, setChoice]);

  const filtered = useMemo(() => {
    const needle = query.trim().toLowerCase();
    if (!needle) return entries.filter((entry) => entry.core);
    return entries.filter((entry) =>
      `${entry.title} ${entry.group} ${entry.keywords ?? ""}`.toLowerCase().includes(needle),
    );
  }, [entries, query]);

  const grouped = useMemo(() => {
    const groups = new Map<string, PaletteEntry[]>();
    for (const entry of filtered) {
      const list = groups.get(entry.group) ?? [];
      list.push(entry);
      groups.set(entry.group, list);
    }
    return [...groups.entries()];
  }, [filtered]);

  const flat = grouped.flatMap(([, items]) => items);

  useEffect(() => {
    setIndex(0);
  }, [query]);

  useEffect(() => {
    if (index >= flat.length) setIndex(Math.max(0, flat.length - 1));
  }, [flat.length, index]);

  useEffect(() => {
    const element = listRef.current?.querySelector<HTMLElement>(`[data-index="${index}"]`);
    element?.scrollIntoView({ block: "nearest" });
  }, [index]);

  return (
    <DialogPrimitive.Root open={open} onOpenChange={onOpenChange}>
      <DialogPrimitive.Portal>
        <DialogPrimitive.Overlay className="overlay-backdrop fixed inset-0 z-50 bg-[var(--overlay)]" />
        <DialogPrimitive.Content
          className="overlay-panel fixed left-1/2 top-[12vh] z-50 w-[calc(100vw-2rem)] max-w-xl -translate-x-1/2 overflow-hidden rounded-[var(--radius-overlay)] border border-line bg-surface shadow-[var(--shadow-overlay)] focus:outline-none"
          aria-describedby={undefined}
        >
          <DialogPrimitive.Title className="sr-only">搜索与命令</DialogPrimitive.Title>
          <div className="flex items-center gap-2 border-b border-line px-3.5 py-3">
            <Search className="h-4 w-4 shrink-0 text-ink-3" />
            <input
              autoFocus
              value={query}
              onChange={(event) => setQuery(event.target.value)}
              onKeyDown={(event) => {
                if (event.key === "ArrowDown") {
                  event.preventDefault();
                  setIndex((current) => Math.min(flat.length - 1, current + 1));
                } else if (event.key === "ArrowUp") {
                  event.preventDefault();
                  setIndex((current) => Math.max(0, current - 1));
                } else if (event.key === "Enter") {
                  event.preventDefault();
                  flat[index]?.run();
                }
              }}
              placeholder="搜索页面、渠道或执行命令"
              aria-label="搜索页面、渠道或执行命令"
              className="h-8 w-full bg-transparent text-[14px] text-ink placeholder:text-ink-3 focus:outline-none"
            />
            <kbd className="mono rounded border border-line bg-surface-2 px-1.5 py-0.5 text-[12px] text-ink-3">Esc</kbd>
          </div>

          <div ref={listRef} className="max-h-[58vh] overflow-y-auto p-2" role="listbox" aria-label="命令结果">
            {flat.length === 0 && (
              <p className="px-3 py-8 text-center text-[13px] text-ink-3">没有匹配的页面或渠道</p>
            )}
            {grouped.map(([group, items]) => (
              <div key={group} className="mb-1.5">
                <div className="px-2.5 py-1 text-[12px] font-medium text-ink-3">{group}</div>
                {items.map((entry) => {
                  const itemIndex = flat.indexOf(entry);
                  const Icon = entry.icon;
                  return (
                    <button
                      key={entry.id}
                      type="button"
                      role="option"
                      aria-selected={index === itemIndex}
                      data-index={itemIndex}
                      onMouseMove={() => setIndex(itemIndex)}
                      onClick={entry.run}
                      className={cn(
                        "flex w-full items-center gap-2.5 rounded-[6px] px-2.5 py-2 text-left text-[13px]",
                        index === itemIndex ? "bg-surface-2 text-ink" : "text-ink-2",
                      )}
                    >
                      <Icon className="h-4 w-4 shrink-0 text-ink-3" />
                      <span className="min-w-0 flex-1 truncate">{entry.title}</span>
                      {entry.hint && <span className="mono text-[12px] text-ink-3">{entry.hint}</span>}
                      {index === itemIndex && <ArrowRight className="h-3.5 w-3.5 text-ink-3" />}
                    </button>
                  );
                })}
              </div>
            ))}
          </div>

          <div className="flex items-center gap-3 border-t border-line px-3.5 py-2 text-[12px] text-ink-3">
            <span className="mono">↑↓</span> 选择
            <span className="mono">↵</span> 打开
            <span className="mono">g o</span> 总览
            <span className="mono">g r</span> 请求
            <span className="mono">g c</span> 渠道
            <span className="mono">g p</span> 调试
            <button
              type="button"
              className="ml-auto text-brand hover:underline"
              onClick={() => {
                navigate("/help");
                onOpenChange(false);
              }}
            >
              全部快捷键
            </button>
          </div>
        </DialogPrimitive.Content>
      </DialogPrimitive.Portal>
    </DialogPrimitive.Root>
  );
}
