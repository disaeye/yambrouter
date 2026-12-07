import axe from "axe-core";

/**
 * 运行 axe 并只返回严重与致命问题。jsdom 没有真实布局，对比度规则在这里
 * 无法得出可信结果，因此关闭该规则；对比度由真实浏览器检查负责。
 */
export async function seriousA11yViolations(container: HTMLElement) {
  const results = await axe.run(container, {
    rules: {
      "color-contrast": { enabled: false },
      region: { enabled: false },
    },
  });
  return results.violations.filter(
    (violation) => violation.impact === "serious" || violation.impact === "critical",
  );
}
