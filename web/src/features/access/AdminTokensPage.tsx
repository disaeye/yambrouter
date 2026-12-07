import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Plus, Shield } from "lucide-react";
import { api } from "../../lib/api";
import { queryKeys } from "../../lib/query";
import { formatDateTime } from "../../lib/format";
import { PageHeader } from "../../components/data/page";
import { ACCESS_TABS, DomainTabs } from "../../components/data/section-tabs";
import { DataTable } from "../../components/data/table";
import type { Column } from "../../components/data/table";
import { CodeBlock, StatusBadge } from "../../components/data/display";
import { Button } from "../../components/ui/button";
import { FormField, Input, Select, Switch, Checkbox } from "../../components/ui/field";
import { Dialog, ConfirmDialog } from "../../components/ui/dialog";
import { EmptyState, InlineAlert, PageError } from "../../components/ui/feedback";
import { useToast } from "../../components/ui/toast";
import { readonlyReason, usePermissions } from "../../hooks/permissions";
import type { AdminToken } from "../../types";

export default function AdminTokensPage() {
  const queryClient = useQueryClient();
  const { toast } = useToast();
  const permissions = usePermissions();
  const writeBlocked = readonlyReason(permissions);
  const [createOpen, setCreateOpen] = useState(false);
  const [name, setName] = useState("");
  const [scope, setScope] = useState("admin");
  const [requireTotp, setRequireTotp] = useState(false);
  const [created, setCreated] = useState<Awaited<ReturnType<typeof api.createAdminToken>> | null>(null);
  const [savedConfirmed, setSavedConfirmed] = useState(false);
  const [revokeTarget, setRevokeTarget] = useState<AdminToken | null>(null);

  const tokensQuery = useQuery({ queryKey: queryKeys.adminTokens, queryFn: () => api.getAdminTokens() });
  const tokens = tokensQuery.data?.items ?? [];

  const create = useMutation({
    mutationFn: () => api.createAdminToken(name.trim(), scope, requireTotp),
    onSuccess: async (result) => {
      setCreated(result);
      setSavedConfirmed(false);
      setCreateOpen(false);
      setName("");
      await queryClient.invalidateQueries({ queryKey: queryKeys.adminTokens });
    },
    onError: (error) =>
      toast({ tone: "error", title: "创建失败", description: error instanceof Error ? error.message : "未知错误" }),
  });

  const revoke = useMutation({
    mutationFn: (token: AdminToken) => api.revokeAdminToken(token.name),
    onSuccess: async () => {
      toast({ tone: "success", title: "令牌已停用" });
      setRevokeTarget(null);
      await queryClient.invalidateQueries({ queryKey: queryKeys.adminTokens });
    },
    onError: (error) =>
      toast({ tone: "error", title: "停用失败", description: error instanceof Error ? error.message : "未知错误" }),
  });

  const columns: Column<AdminToken>[] = [
    {
      id: "name",
      header: "令牌",
      cell: (token) => (
        <div>
          <p className="font-medium text-ink">{token.name}</p>
          {token.created_at && <p className="text-[12px] text-ink-3">创建于 {formatDateTime(token.created_at)}</p>}
        </div>
      ),
    },
    {
      id: "scope",
      header: "作用域",
      cell: (token) => (
        <StatusBadge
          status={{
            label: token.scope === "admin" ? "管理员" : token.scope,
            tone: token.scope === "admin" ? "brand" : "neutral",
          }}
        />
      ),
    },
    {
      id: "totp",
      header: "二次验证",
      cell: (token) => (token.totp_secret ? <StatusBadge status={{ label: "已启用", tone: "ok" }} /> : <span className="text-ink-3">未启用</span>),
    },
    {
      id: "status",
      header: "状态",
      cell: (token) =>
        token.disabled ? (
          <StatusBadge status={{ label: "已停用", tone: "neutral" }} />
        ) : (
          <StatusBadge status={{ label: "启用", tone: "ok" }} />
        ),
    },
    {
      id: "expires",
      header: "有效期",
      cell: (token) => (token.expires_at ? formatDateTime(token.expires_at) : "长期"),
    },
    {
      id: "actions",
      header: <span className="sr-only">操作</span>,
      align: "right",
      cell: (token) =>
        token.disabled ? (
          <span className="text-[12px] text-ink-3">—</span>
        ) : (
          <button
            type="button"
            disabled={!permissions.canWrite}
            title={writeBlocked}
            className="text-[12px] text-danger hover:underline disabled:cursor-not-allowed disabled:opacity-45"
            onClick={() => setRevokeTarget(token)}
          >
            停用
          </button>
        ),
    },
  ];

  if (tokensQuery.isError) {
    return <PageError message={tokensQuery.error.message} onRetry={() => void tokensQuery.refetch()} />;
  }

  return (
    <div className="space-y-4">
      <DomainTabs items={ACCESS_TABS} ariaLabel="访问控制视图切换" />
      <PageHeader
        title="控制台管理令牌"
        description="用于登录本控制台与调用 /api/v1/* 管理接口，不用于模型推理请求。服务端只保存摘要。"
        actions={
          <Button size="sm" variant="primary" icon={<Plus className="h-3.5 w-3.5" />} disabled={!permissions.canWrite} title={writeBlocked} onClick={() => setCreateOpen(true)}>
            新建控制台令牌
          </Button>
        }
      />

      {!permissions.canWrite && (
        <InlineAlert tone="warn" title="只读令牌">
          {writeBlocked}。可以查看已有令牌列表，但不能新建或停用令牌。
        </InlineAlert>
      )}

      <InlineAlert tone="info" title="令牌只展示一次">
        创建后完整令牌与 TOTP 密钥只显示一次。恢复码用于二次验证设备丢失时登录，请与令牌分开保存。
      </InlineAlert>

      {created && (
        <section className="space-y-3 rounded-[var(--radius-panel)] border border-ok/30 bg-ok/5 p-4">
          <h2 className="flex items-center gap-2 text-[14px] font-semibold text-ok">
            <Shield className="h-4 w-4" />
            令牌已创建：{created.name}
          </h2>
          <div>
            <p className="mb-1 text-[12px] text-ink-2">管理员令牌</p>
            <CodeBlock code={created.secret} maxHeight={120} />
          </div>
          {created.totp_uri && (
            <div>
              <p className="mb-1 text-[12px] text-ink-2">TOTP 配对 URI</p>
              <CodeBlock code={created.totp_uri} maxHeight={120} />
            </div>
          )}
          {created.recovery_codes && created.recovery_codes.length > 0 && (
            <div>
              <p className="mb-1 text-[12px] text-ink-2">一次性恢复码</p>
              <div className="grid gap-1 rounded-[var(--radius-panel)] border border-line bg-surface p-3 sm:grid-cols-2">
                {created.recovery_codes.map((code) => (
                  <span key={code} className="mono text-[12px] text-ink">{code}</span>
                ))}
              </div>
            </div>
          )}
          <div className="space-y-2 border-t border-ok/20 pt-3">
            <div className="flex flex-wrap items-center gap-2 text-[12px]">
              <StatusBadge
                status={savedConfirmed ? { label: "已确认保存", tone: "ok" } : { label: "等待确认保存", tone: "warn" }}
              />
              <span className="text-ink-3">步骤 2 / 2：将凭据保存到安全位置</span>
            </div>
            <Checkbox
              checked={savedConfirmed}
              onCheckedChange={setSavedConfirmed}
              label="我已将令牌、TOTP 密钥与恢复码保存到安全位置"
              description="关闭后无法再次查看；恢复码用于认证器丢失时登录。"
            />
            <Button
              size="sm"
              disabled={!savedConfirmed}
              onClick={() => {
                setCreated(null);
                setSavedConfirmed(false);
              }}
            >
              完成并关闭
            </Button>
          </div>
        </section>
      )}

      <section className="overflow-hidden rounded-[var(--radius-panel)] border border-line bg-surface">
        <DataTable
          columns={columns}
          rows={tokens}
          rowKey={(token) => token.name}
          loading={tokensQuery.isPending}
          empty={<EmptyState title="还没有控制面令牌" description="创建后请立即保存，列表只显示名称与作用域。" />}
          renderMobileRow={(token) => (
            <div className="flex items-start justify-between gap-3">
              <div className="min-w-0">
                <p className="truncate text-[13px] font-medium text-ink">{token.name}</p>
                <p className="text-[12px] text-ink-3">{token.scope}</p>
              </div>
              <StatusBadge status={token.disabled ? { label: "已停用", tone: "neutral" } : { label: "启用", tone: "ok" }} />
            </div>
          )}
        />
      </section>

      <Dialog
        open={createOpen}
        onOpenChange={setCreateOpen}
        title="新建控制面令牌"
        description="作用域决定这把令牌能看什么、能改什么。"
        size="md"
        footer={
          <>
            <Button onClick={() => setCreateOpen(false)}>取消</Button>
            <Button variant="primary" loading={create.isPending} disabled={!name.trim()} onClick={() => create.mutate()}>
              创建令牌
            </Button>
          </>
        }
      >
        <div className="space-y-3">
          <FormField label="名称" required hint="用于审计归因，创建后不可修改">
            <Input value={name} onChange={(event) => setName(event.target.value)} placeholder="如 ops-laptop" className="mono" />
          </FormField>
          <FormField label="作用域">
            <Select value={scope} onChange={(event) => setScope(event.target.value)}>
              <option value="admin">管理员 · 可查看并修改配置</option>
              <option value="readonly">只读 · 只能查看与导出</option>
            </Select>
          </FormField>
          <Switch
            checked={requireTotp}
            onCheckedChange={setRequireTotp}
            label="要求 TOTP 二次验证"
            description="创建时会返回配对 URI 与一次性恢复码。"
          />
        </div>
      </Dialog>

      <ConfirmDialog
        open={Boolean(revokeTarget)}
        onOpenChange={(open) => !open && setRevokeTarget(null)}
        title="停用控制面令牌"
        message={`确定停用「${revokeTarget?.name ?? ""}」吗？`}
        impact={["使用该令牌的浏览器会立即失去管理权限", "其他令牌与数据不受影响"]}
        confirmLabel="确认停用"
        loading={revoke.isPending}
        onConfirm={() => {
          if (revokeTarget) revoke.mutate(revokeTarget);
        }}
      />
    </div>
  );
}
