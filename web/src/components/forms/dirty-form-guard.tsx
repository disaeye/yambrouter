import type { ReactNode } from "react";
import { useBeforeUnload } from "react-router-dom";

/**
 * 未保存修改保护。
 *
 * 浏览器关闭与刷新时触发原生确认；站内跳转由 link guard 处理，调用方在导航
 * 前展示自己的确认弹窗。两层保护分开，是因为原生事件无法自定义文案。
 */
export function DirtyFormGuard({
  dirty,
  children,
}: {
  dirty: boolean;
  children?: ReactNode;
}) {
  useBeforeUnload(
    (event) => {
      if (!dirty) return;
      event.preventDefault();
      event.returnValue = "";
    },
    { capture: true },
  );

  return children ? <>{children}</> : null;
}
