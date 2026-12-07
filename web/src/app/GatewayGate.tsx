import { useEffect, useState } from "react";
import { Loader2, RefreshCw, ServerCrash, Waypoints } from "lucide-react";
import { useGateway } from "./providers";
import { Button } from "../components/ui/button";
import { Input } from "../components/ui/field";
import { Dialog } from "../components/ui/dialog";

/**
 * 控制台的所有动作都经过网关管理接口。网关不可达时渲染空表格与可点击按钮
 * 会让用户以为“没有数据”，所以这里给出连接状态、探测结果和恢复动作。
 */
export function GatewayGate({ children }: { children: React.ReactNode }) {
  const gateway = useGateway();
  const [retrying, setRetrying] = useState(false);

  if (gateway.status === "checking") {
    return (
      <div className="flex min-h-screen flex-col items-center justify-center gap-4 bg-canvas px-6">
        <div className="flex items-center gap-2.5">
          <span className="flex h-9 w-9 items-center justify-center rounded-[var(--radius-panel)] border border-brand/30 bg-brand/10 text-brand">
            <Waypoints className="h-[18px] w-[18px]" />
          </span>
          <span className="text-[15px] font-semibold tracking-tight text-ink">YamBRouter</span>
        </div>
        <div className="flex items-center gap-2.5 text-ink-2">
          <Loader2 className="h-4 w-4 animate-spin text-brand" />
          <span className="text-[13px]">正在连接网关…</span>
        </div>
        <span className="mono text-[12px] text-ink-3">{gateway.origin}</span>
      </div>
    );
  }

  if (gateway.status === "offline") {
    return (
      <div className="flex min-h-screen items-center justify-center bg-canvas px-4 py-12">
        <div className="w-full max-w-md rounded-[var(--radius-overlay)] border border-line bg-surface p-6 shadow-[var(--shadow-overlay)]">
          <div className="flex flex-col items-center text-center">
            <span className="flex h-12 w-12 items-center justify-center rounded-[var(--radius-panel)] border border-danger/30 bg-danger/10 text-danger">
              <ServerCrash className="h-6 w-6" />
            </span>
            <h1 className="mt-4 text-[18px] font-semibold text-ink">无法连接网关</h1>
            <p className="mt-1 text-[13px] text-ink-2">
              控制台的数据与动作都来自网关，连接恢复后会自动继续。
            </p>
          </div>

          <div className="mt-5 space-y-2">
            <div className="rounded-[var(--radius-panel)] border border-danger/25 bg-danger/5 px-3 py-2.5">
              <div className="text-[12px] font-medium text-danger">探测结果</div>
              <div className="mono mt-1 break-words text-[12px] text-ink">
                {gateway.probe?.message ?? "网关未响应"}
              </div>
            </div>
            <div className="rounded-[var(--radius-panel)] border border-line bg-surface-2/50 px-3 py-2.5">
              <div className="text-[12px] font-medium text-ink-3">探测地址</div>
              <div className="mono mt-1 break-all text-[12px] text-ink-2">
                {gateway.origin}/readyz
              </div>
            </div>
          </div>

          <div className="mt-6 flex flex-wrap items-center justify-center gap-2">
            <Button
              variant="primary"
              loading={retrying}
              icon={retrying ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <RefreshCw className="h-3.5 w-3.5" />}
              onClick={async () => {
                setRetrying(true);
                gateway.retry();
                setTimeout(() => setRetrying(false), 1200);
              }}
            >
              重新连接
            </Button>
            <Button onClick={gateway.openTokenDialog}>配置控制台令牌</Button>
          </div>
          <p className="mt-4 text-center text-[12px] text-ink-3">每 5 秒自动重试</p>
        </div>
        <TokenDialog />
      </div>
    );
  }

  return (
    <>
      {children}
      <TokenDialog />
    </>
  );
}

export function TokenDialog() {
  const gateway = useGateway();
  const [value, setValue] = useState("");

  useEffect(() => {
    if (gateway.tokenDialogOpen) setValue("");
  }, [gateway.tokenDialogOpen]);

  return (
    <Dialog
      open={gateway.tokenDialogOpen}
      onOpenChange={(open) => (open ? gateway.openTokenDialog() : gateway.closeTokenDialog())}
      title="控制台管理令牌"
      description="令牌只保存在本机浏览器，用于访问网关控制面管理接口。"
      size="sm"
      footer={
        <>
          <Button onClick={gateway.closeTokenDialog}>取消</Button>
          <Button
            variant="primary"
            onClick={() => gateway.saveToken(value)}
            disabled={!value.trim() && !gateway.token}
          >
            保存并重新连接
          </Button>
        </>
      }
    >
      <form
        className="space-y-3"
        onSubmit={(event) => {
          event.preventDefault();
          gateway.saveToken(value);
        }}
      >
        <label htmlFor="admin-token" className="block text-[12px] font-medium text-ink-2">
          X-Admin-Token
        </label>
        <Input
          id="admin-token"
          type="password"
          autoComplete="off"
          value={value}
          onChange={(event) => setValue(event.target.value)}
          placeholder={gateway.token ? "已保存令牌，留空保持不变" : "粘贴控制台管理令牌"}
          className="mono"
        />
        {gateway.unauthorized && (
          <p className="text-[12px] text-danger">当前令牌未通过验证，请重新输入。</p>
        )}
        {gateway.token && (
          <button
            type="button"
            className="text-[12px] text-ink-3 hover:text-danger"
            onClick={() => gateway.saveToken("")}
          >
            清除已保存的令牌
          </button>
        )}
      </form>
    </Dialog>
  );
}
