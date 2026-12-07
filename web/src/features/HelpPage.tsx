import { BookOpen } from "lucide-react";
import { PageHeader } from "../components/data/page";
import { CodeBlock } from "../components/data/display";
import { FormSection } from "../components/ui/field";

const SHORTCUTS: { keys: string; action: string }[] = [
  { keys: "Ctrl / ⌘ + K", action: "打开搜索与命令面板" },
  { keys: "/", action: "聚焦当前列表的搜索框" },
  { keys: "g o", action: "前往总览" },
  { keys: "g r", action: "前往请求中心" },
  { keys: "g c", action: "前往渠道管理" },
  { keys: "g p", action: "前往对话调试台" },
  { keys: "↑ / ↓", action: "在命令面板或表格行之间移动" },
  { keys: "Enter", action: "打开选中的命令或表格行" },
  { keys: "Esc", action: "关闭弹窗、抽屉或菜单" },
  { keys: "?", action: "打开本帮助页" },
  { keys: "Ctrl / ⌘ + Enter", action: "在对话调试台发送消息" },
];

export default function HelpPage() {
  return (
    <div className="space-y-4">
      <PageHeader
        title="快捷键与使用帮助"
        description="控制台的全部键盘操作。列表页支持方向键移动与 Enter 打开，焦点始终可见。"
        breadcrumbs={[{ label: "帮助" }]}
        meta={<span>按 ? 可随时回到这里</span>}
      />

      <div className="grid gap-4 lg:grid-cols-[minmax(0,1fr)_360px]">
        <FormSection title="键盘快捷键" description="在输入框内只触发带修饰键的组合，不会打断输入。">
          <dl className="divide-y divide-line">
            {SHORTCUTS.map((shortcut) => (
              <div key={shortcut.keys} className="flex flex-wrap items-center justify-between gap-2 py-2">
                <dt className="mono rounded border border-line bg-surface-2 px-2 py-0.5 text-[12px] text-ink">
                  {shortcut.keys}
                </dt>
                <dd className="text-[13px] text-ink-2">{shortcut.action}</dd>
              </div>
            ))}
          </dl>
        </FormSection>

        <div className="space-y-4">
          <FormSection title="命令面板">
            <p className="text-[12px] leading-relaxed text-ink-2">
              命令面板搜索页面、渠道、模型、项目与请求 ID。输入请求 ID 的前几位即可跳到对应审计记录。
            </p>
            <CodeBlock className="mt-2" code={"Ctrl/Cmd + K\n输入 “gpt-4o” → 模型\n输入 “req_” → 请求"} maxHeight={120} />
          </FormSection>

          <FormSection title="筛选与链接">
            <p className="text-[12px] leading-relaxed text-ink-2">
              页面、详情、筛选条件与页码都在 URL 中。复制地址即可把当前工作状态发给同事，刷新或前进后退会恢复同一视图。
            </p>
          </FormSection>

          <FormSection title="核心概念速览">
            <dl className="space-y-3 text-[12px] leading-relaxed">
              <div>
                <dt className="font-medium text-ink">客户端 API 密钥 vs 控制台管理令牌</dt>
                <dd className="text-ink-2">
                  客户端密钥仅用于调用模型推理端点（如 <code className="mono">/v1/chat/completions</code>）；控制台管理令牌仅用于登录本控制台与调用管理接口（<code className="mono">/api/v1/*</code>）。
                </dd>
              </div>
              <div>
                <dt className="font-medium text-ink">渠道 vs 路由规则</dt>
                <dd className="text-ink-2">
                  渠道定义上游地址、凭据与支持的协议；路由规则按模型名表达式决定命中哪些渠道及分流策略，无匹配规则时按渠道优先级与权重选择。
                </dd>
              </div>
              <div>
                <dt className="font-medium text-ink">连通探测 vs 对话调试</dt>
                <dd className="text-ink-2">
                  渠道探活与模型拨测用于检查上游连通性及可用模型；对话调试台通过真实数据面端点完整走一遍鉴权、路由、协议转换与审计。
                </dd>
              </div>
              <div>
                <dt className="font-medium text-ink">Token 配额 vs 周期预算 vs 项目配额</dt>
                <dd className="text-ink-2">
                  Token 配额为单把密钥的累计总上限；周期预算为单个滚动时间窗口内的限额；项目配额则是多把成员密钥共同遵守的团队总预算。
                </dd>
              </div>
            </dl>
          </FormSection>

          <FormSection title="只读令牌">
            <p className="flex items-start gap-2 text-[12px] leading-relaxed text-ink-2">
              <BookOpen className="mt-0.5 h-4 w-4 shrink-0 text-ink-3" />
              只读作用域可以查看与导出全部数据，写操作按钮会被禁用并说明原因，不会等到提交后才收到拒绝。
            </p>
          </FormSection>
        </div>
      </div>
    </div>
  );
}
