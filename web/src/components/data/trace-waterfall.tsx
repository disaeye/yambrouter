import type { TraceSpan } from "../../types";
import { formatDuration, formatTime } from "../../lib/format";
import { cn } from "../../lib/cn";
import { CopyValue } from "./display";

const KIND_LABEL: Record<string, string> = {
  request: "请求",
  attempt: "上游尝试",
  convert: "协议转换",
};

const KIND_COLOR: Record<string, string> = {
  request: "bg-brand",
  attempt: "bg-info",
  convert: "bg-warn",
};

/**
 * 追踪瀑布图。以根请求的真实起止时间为比例基准，展示每个 span 的开始偏移、
 * 持续时间、渠道、状态与转换损失。时间刻度与数值同时存在，短跨度也保留最小
 * 可见宽度。
 */
export function TraceWaterfall({ spans }: { spans: TraceSpan[] }) {
  if (spans.length === 0) {
    return (
      <p className="rounded-[var(--radius-panel)] border border-dashed border-line px-3 py-6 text-center text-[12px] text-ink-3">
        这次请求没有追踪数据。追踪开关可能关闭，或记录已超过保留时间。
      </p>
    );
  }

  const starts = spans.map((span) => new Date(span.start).getTime());
  const ends = spans.map((span, index) => starts[index] + span.duration_ms);
  const base = Math.min(...starts);
  const total = Math.max(1, Math.max(...ends) - base);
  const root = spans.find((span) => span.kind === "request");

  const ticks = [0, 0.25, 0.5, 0.75, 1];

  return (
    <div className="space-y-2">
      <div className="flex flex-wrap items-center justify-between gap-2 text-[12px] text-ink-3">
        <span>共 {spans.length} 个 span，失败 {spans.filter((span) => (span.status_code ?? 0) >= 400 || span.error).length} 个。</span>
        <CopyValue value={JSON.stringify(spans, null, 2)} label="复制追踪 JSON" display="复制追踪 JSON" />
      </div>
      <div className="flex items-center gap-2 pl-[188px] pr-[166px] text-[12px] text-ink-3 sm:pl-[228px]">
        <div className="relative h-4 flex-1">
          {ticks.map((ratio) => (
            <span
              key={ratio}
              className="mono absolute -translate-x-1/2 whitespace-nowrap"
              style={{ left: `${ratio * 100}%` }}
            >
              {formatDuration(total * ratio)}
            </span>
          ))}
        </div>
      </div>

      <ol className="space-y-1.5">
        {spans.map((span) => {
          const start = new Date(span.start).getTime() - base;
          const left = (start / total) * 100;
          const width = Math.max(1.2, (span.duration_ms / total) * 100);
          const failed = (span.status_code ?? 0) >= 400 || Boolean(span.error);
          return (
            <li key={span.span_id} className="text-[12px]">
              <div className="flex items-center gap-2">
                <div className="w-[180px] shrink-0 sm:w-[220px]">
                  <p className="truncate font-medium text-ink" title={span.name}>
                    {span.name}
                  </p>
                  <p className="truncate text-[12px] text-ink-3">
                    {KIND_LABEL[span.kind] ?? span.kind}
                  </p>
                </div>
                <div
                  className="relative h-6 min-w-0 flex-1 overflow-hidden rounded-[5px] bg-surface-2"
                  aria-label={`${span.name} · ${formatDuration(span.duration_ms)}`}
                  title={`${span.name} · ${formatDuration(span.duration_ms)}`}
                >
                  <div
                    className={cn(
                      "absolute inset-y-0 rounded-[4px] opacity-90",
                      failed ? "bg-danger" : (KIND_COLOR[span.kind] ?? "bg-brand"),
                    )}
                    style={{ left: `${Math.min(98, left)}%`, width: `${Math.min(100 - left, width)}%` }}
                  />
                </div>
                <span className="mono w-16 shrink-0 text-right text-ink">{formatDuration(span.duration_ms)}</span>
                <span className="w-[50px] shrink-0 text-right">
                  {span.attempt ? <span className="mono text-[12px] text-ink-3">第 {span.attempt} 次</span> : null}
                </span>
                <span className="w-[56px] shrink-0 text-right">
                  {span.losses ? (
                    <span className="rounded-full border border-warn/30 bg-warn/10 px-1.5 text-[12px] text-warn">
                      丢 {span.losses}
                    </span>
                  ) : null}
                </span>
                <span className="w-[62px] shrink-0 text-right">
                  {failed ? (
                    <span className="rounded-full border border-danger/30 bg-danger/10 px-1.5 text-[12px] text-danger">
                      {span.status_code || "错误"}
                    </span>
                  ) : null}
                </span>
              </div>

              {failed && (
                <details className="ml-[188px] mt-1 rounded-[5px] border border-danger/30 bg-danger/5 px-2.5 py-1.5 sm:ml-[228px]">
                  <summary className="cursor-pointer text-[12px] font-medium text-danger">
                    查看错误与格式详情
                  </summary>
                  <div className="mt-1.5 space-y-1 text-[12px] text-ink-2">
                    <p>
                      状态码 <span className="mono">{span.status_code ?? "—"}</span>
                      {span.in_format ? ` · 入口 ${span.in_format}` : ""}
                      {span.out_format ? ` · 出口 ${span.out_format}` : ""}
                    </p>
                    {span.provider && <p>渠道：{span.provider}</p>}
                    {span.error && (
                      <div className="rounded border border-line bg-canvas px-2 py-1">
                        <p className="mono whitespace-pre-wrap break-all text-danger">{span.error}</p>
                        <CopyValue value={span.error} label="复制错误" display="复制错误" />
                      </div>
                    )}
                  </div>
                </details>
              )}
            </li>
          );
        })}
      </ol>

      <div className="flex flex-wrap items-center justify-between gap-2 border-t border-line pt-2 text-[12px] text-ink-3">
        <span>
          开始于 <span className="mono">{formatTime(spans[0].start)}</span>
        </span>
        <span>
          总耗时 <span className="mono text-ink">{formatDuration(root?.duration_ms ?? total)}</span>
          {root?.losses ? <span className="ml-2 text-warn">转换共丢失 {root.losses} 个字段</span> : null}
        </span>
      </div>
    </div>
  );
}
