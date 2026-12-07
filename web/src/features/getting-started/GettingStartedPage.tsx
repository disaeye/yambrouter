import { useMemo, useState } from "react";
import { Link } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { CheckCircle2, Circle, Copy, ExternalLink, Key, Terminal } from "lucide-react";
import { api } from "../../lib/api";
import { queryKeys } from "../../lib/query";
import { PageHeader } from "../../components/data/page";
import { CodeBlock, CopyValue, DescriptionList, StatusBadge } from "../../components/data/display";
import { Button } from "../../components/ui/button";
import { Tabs, TabPanel } from "../../components/ui/tabs";
import { InlineAlert } from "../../components/ui/feedback";
import { useToast } from "../../components/ui/toast";
import { readonlyReason, usePermissions } from "../../hooks/permissions";
import type { ApiKey } from "../../types";

const CLIENTS = [
  { id: "claude", label: "Claude Code" },
  { id: "openai", label: "OpenAI SDK" },
  { id: "python", label: "Python" },
  { id: "curl", label: "curl" },
];

export default function GettingStartedPage() {
  const { toast } = useToast();
  const queryClient = useQueryClient();
  const permissions = usePermissions();
  const writeBlocked = readonlyReason(permissions);
  const [client, setClient] = useState("claude");
  const [sessionKey, setSessionKey] = useState<{ name: string; key: string } | null>(null);

  const providersQuery = useQuery({ queryKey: queryKeys.providers, queryFn: () => api.getProviders() });
  const keysQuery = useQuery({ queryKey: queryKeys.keys, queryFn: () => api.getKeys() });
  const routesQuery = useQuery({ queryKey: queryKeys.routes, queryFn: () => api.getRoutes() });
  const successQuery = useQuery({
    queryKey: queryKeys.logs({ limit: 1, status_class: 2 }),
    queryFn: () => api.getLogs({ limit: 1, status_class: 2 }),
  });

  const providers = useMemo(() => {
    const raw = providersQuery.data;
    return Array.isArray(raw) ? raw : (raw?.items ?? []);
  }, [providersQuery.data]);
  const keys: ApiKey[] = keysQuery.data?.items ?? [];
  const firstModel = useMemo(() => {
    for (const provider of providers) {
      const models = (provider.models_supported ?? "").split(/[,\s]+/).filter((model: string) => model && model !== "*");
      if (models[0]) return models[0];
    }
    return "claude-3-7-sonnet";
  }, [providers]);

  const createQuickKey = useMutation({
    mutationFn: () =>
      api.createKey({
        name: `quickstart-${new Date().toISOString().slice(11, 19).replace(/:/g, "")}`,
        role: "standard",
        models: "*",
      }),
    onSuccess: async (created) => {
      setSessionKey({ name: created.name, key: created.key });
      await queryClient.invalidateQueries({ queryKey: queryKeys.keys });
      toast({ tone: "success", title: "已创建并填入明文密钥", description: "示例命令已可直接复制运行。" });
    },
    onError: (error) =>
      toast({ tone: "error", title: "创建密钥失败", description: error instanceof Error ? error.message : "未知错误" }),
  });

  const origin = window.location.origin;
  const keyValue = sessionKey?.key ?? "YOUR_GATEWAY_KEY";
  const hasSuccess = (successQuery.data?.total ?? 0) > 0;
  const hasRoute = (routesQuery.data?.length ?? 0) > 0;

  const steps = [
    {
      id: "provider",
      label: "接入上游渠道",
      done: providers.length > 0,
      to: providers.length > 0 ? "/channels" : "/channels/new/edit",
      description: "填写上游地址与凭据，获取模型并保存。",
    },
    {
      id: "route",
      label: "配置路由规则（可选）",
      done: hasRoute,
      to: "/routes",
      description: "按模型匹配目标渠道；不配置时按渠道优先级与权重选择。",
    },
    {
      id: "key",
      label: "创建客户端密钥",
      done: keys.length > 0,
      to: "/access/api-keys?create=1",
      description: "客户端通过这把密钥访问网关；完整密钥只显示一次。",
    },
    {
      id: "request",
      label: "完成首次成功调用",
      done: hasSuccess,
      to: "/playground",
      description: "用调试台或下方客户端示例发出第一个请求。",
    },
  ];

  const snippets: Record<string, string> = {
    claude: `export ANTHROPIC_BASE_URL=${origin}
export ANTHROPIC_AUTH_TOKEN=${keyValue}

claude`,
    openai: `from openai import OpenAI

client = OpenAI(
    base_url="${origin}/v1",
    api_key="${keyValue}",
)

resp = client.chat.completions.create(
    model="${firstModel}",
    messages=[{"role": "user", "content": "你好"}],
)
print(resp.choices[0].message.content)`,
    python: `import requests

resp = requests.post(
    "${origin}/v1/messages",
    headers={
        "x-api-key": "${keyValue}",
        "anthropic-version": "2023-06-01",
    },
    json={
        "model": "${firstModel}",
        "max_tokens": 256,
        "messages": [{"role": "user", "content": "你好"}],
    },
)
print(resp.json())`,
    curl: `curl ${origin}/v1/chat/completions \\
  -H "Authorization: Bearer ${keyValue}" \\
  -H "Content-Type: application/json" \\
  -d '{
    "model": "${firstModel}",
    "messages": [{"role": "user", "content": "你好"}]
  }'`,
  };

  return (
    <div className="space-y-4">
      <PageHeader
        title="快速接入"
        description="四步把客户端接到网关：上游渠道、路由、密钥、首次调用。每一步都能从当前状态继续。"
        meta={<span className="mono">网关 {origin}</span>}
        actions={
          <Link
            to="/playground"
            className="inline-flex h-8 items-center gap-1.5 rounded-[var(--radius-control)] border border-brand bg-brand px-3 text-[12px] font-medium text-on-brand"
          >
            <Terminal className="h-3.5 w-3.5" />
            打开调试台
          </Link>
        }
      />

      <div className="grid gap-3 sm:grid-cols-2 xl:grid-cols-4">
        {steps.map((step, index) => (
          <Link
            key={step.id}
            to={step.to}
            className="rounded-[var(--radius-panel)] border border-line bg-surface p-4 transition-colors hover:border-line-2"
          >
            <div className="flex items-center justify-between gap-2">
              <span className="text-[12px] font-medium text-ink-3">第 {index + 1} 步</span>
              {step.done ? <CheckCircle2 className="h-4 w-4 text-ok" /> : <Circle className="h-4 w-4 text-ink-3" />}
            </div>
            <p className="mt-1.5 text-[14px] font-semibold text-ink">{step.label}</p>
            <p className="mt-1 text-[12px] leading-relaxed text-ink-2">{step.description}</p>
            <p className={`mt-2 text-[12px] font-medium ${step.done ? "text-ok" : "text-brand"}`}>
              {step.done ? "已完成" : "继续"}
            </p>
          </Link>
        ))}
      </div>

      {!hasSuccess && (
        <InlineAlert tone="info" title="还没有成功请求">
          完成接入后，在调试台或下方复制一条示例发出首次请求，即可验证鉴权、路由、上游调用与审计。
        </InlineAlert>
      )}

      <div className="grid gap-4 xl:grid-cols-[minmax(0,1fr)_360px]">
        <section className="rounded-[var(--radius-panel)] border border-line bg-surface p-4">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <h2 className="text-[16px] font-semibold text-ink">客户端配置</h2>
            <span className="text-[12px] text-ink-3">
              {sessionKey
                ? `已填入刚创建的密钥 ${sessionKey.name}`
                : keys.length > 0
                  ? `已有 ${keys.length} 把密钥（列表仅返回脱敏摘要）`
                  : "尚未创建密钥"}
            </span>
          </div>

          <Tabs
            className="mt-3"
            value={client}
            onValueChange={setClient}
            items={CLIENTS.map((item) => ({ id: item.id, label: item.label }))}
          >
            {CLIENTS.map((item) => (
              <TabPanel key={item.id} value={item.id}>
                <CodeBlock code={snippets[item.id]} maxHeight={360} />
              </TabPanel>
            ))}
          </Tabs>

          {sessionKey ? (
            <div className="mt-3 flex flex-wrap items-center justify-between gap-3 rounded-[var(--radius-control)] bg-ok/10 px-3.5 py-2.5 text-[12px] text-ok">
              <span>已填入刚创建的明文密钥（仅本次页面会话可见），可直接复制上方命令运行。</span>
              <CopyValue value={sessionKey.key} label="复制密钥" display="仅复制密钥" className="text-ink" />
            </div>
          ) : (
            <div className="mt-3 flex flex-wrap items-center justify-between gap-3 rounded-[var(--radius-control)] bg-surface-2 px-3.5 py-2.5 text-[12px]">
              <p className="text-ink-2">
                出于安全原因，已存在的密钥只保存摘要而不会再次返回明文；示例中的 <code className="mono text-ink">YOUR_GATEWAY_KEY</code> 需替换为真实密钥。
              </p>
              <Button
                size="sm"
                variant="primary"
                icon={<Key className="h-3.5 w-3.5" />}
                loading={createQuickKey.isPending}
                disabled={!permissions.canWrite}
                title={writeBlocked}
                onClick={() => createQuickKey.mutate()}
              >
                创建并填入一次性密钥
              </Button>
            </div>
          )}
        </section>

        <aside className="space-y-4">
          <section className="rounded-[var(--radius-panel)] border border-line bg-surface p-4">
            <h2 className="mb-3 text-[13px] font-medium text-ink">接入信息</h2>
            <DescriptionList
              columns={1}
              items={[
                { label: "网关地址", value: <CopyValue value={origin} /> },
                { label: "OpenAI 端点", value: <CopyValue value={`${origin}/v1/chat/completions`} /> },
                { label: "Anthropic 端点", value: <CopyValue value={`${origin}/v1/messages`} /> },
                { label: "Responses 端点", value: <CopyValue value={`${origin}/v1/responses`} /> },
                { label: "Gemini 端点", value: <CopyValue value={`${origin}/v1beta`} /> },
              ]}
            />
          </section>

          <section className="rounded-[var(--radius-panel)] border border-line bg-surface p-4">
            <h2 className="mb-3 text-[13px] font-medium text-ink">当前状态</h2>
            <ul className="space-y-2 text-[12px]">
              <li className="flex items-center justify-between gap-2">
                <span className="text-ink-2">上游渠道</span>
                <StatusBadge status={providers.length > 0 ? { label: `${providers.length} 个`, tone: "ok" } : { label: "未配置", tone: "warn" }} />
              </li>
              <li className="flex items-center justify-between gap-2">
                <span className="text-ink-2">客户端密钥</span>
                <StatusBadge status={keys.length > 0 ? { label: `${keys.length} 把`, tone: "ok" } : { label: "未创建", tone: "warn" }} />
              </li>
              <li className="flex items-center justify-between gap-2">
                <span className="text-ink-2">路由规则</span>
                <StatusBadge status={hasRoute ? { label: `${routesQuery.data?.length} 条`, tone: "ok" } : { label: "默认路由", tone: "neutral" }} />
              </li>
              <li className="flex items-center justify-between gap-2">
                <span className="text-ink-2">首次成功请求</span>
                <StatusBadge status={hasSuccess ? { label: "已完成", tone: "ok" } : { label: "等待调用", tone: "neutral" }} />
              </li>
            </ul>
          </section>

          <section className="rounded-[var(--radius-panel)] border border-line bg-surface p-4">
            <h2 className="mb-2 text-[13px] font-medium text-ink">下一步</h2>
            <div className="flex flex-col gap-2">
              <Link to="/requests" className="inline-flex items-center gap-1 text-[12px] text-brand hover:underline">
                查看请求中心
                <ExternalLink className="h-3 w-3" />
              </Link>
              <Link to="/cost" className="inline-flex items-center gap-1 text-[12px] text-brand hover:underline">
                查看费用
                <ExternalLink className="h-3 w-3" />
              </Link>
              <Button
                size="sm"
                variant="ghost"
                icon={<Copy className="h-3.5 w-3.5" />}
                onClick={() => {
                  void navigator.clipboard.writeText(origin);
                  toast({ tone: "success", title: "网关地址已复制" });
                }}
              >
                复制网关地址
              </Button>
            </div>
          </section>
        </aside>
      </div>
    </div>
  );
}
