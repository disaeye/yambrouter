// 真实浏览器体验验收：真实二进制、真实网关、真实数据。
//
// 覆盖单元测试看不到的部分：深链接、前进后退、主题切换、五种宽度的页面
// 布局、axe 可访问性、重复导航后的内存增长。
const { spawn } = require("child_process");
const fs = require("fs");
const path = require("path");
const { chromium } = require(path.join(__dirname, "..", "..", "web", "node_modules", "playwright-core"));

const here = __dirname;
const root = path.join(here, "..", "..");
const binary = process.argv[2] || path.join(root, "bin", "yambrouter");
const chromePath =
  process.env.YAMB_CHROME ||
  "/home/ubuntu/.cache/ms-playwright/chromium-1248/chrome-linux-arm64/chrome";

const failures = [];
function check(name, condition, detail) {
  if (condition) {
    console.log(`  PASS ${name}`);
  } else {
    failures.push(name);
    console.log(`  FAIL ${name} :: ${detail}`);
  }
}

const server = spawn(process.execPath, [path.join(here, "ui-server.js"), binary], {
  stdio: ["ignore", "pipe", "pipe"],
});
let serverOut = "";
server.stdout.on("data", (chunk) => {
  serverOut += chunk.toString();
});
server.stderr.on("data", (chunk) => {
  serverOut += chunk.toString();
});

function waitForReady(timeoutMs) {
  const deadline = Date.now() + timeoutMs;
  return new Promise((resolve, reject) => {
    const tick = () => {
      const match = serverOut.match(/READY_URL=(\S+)/);
      if (match) {
        resolve(match[1]);
        return;
      }
      if (serverOut.includes("BOOT_FAILED")) {
        reject(new Error(serverOut));
        return;
      }
      if (Date.now() > deadline) {
        reject(new Error("timeout waiting for the gateway: " + serverOut));
        return;
      }
      setTimeout(tick, 200);
    };
    tick();
  });
}

function stopServer() {
  return new Promise((resolve) => {
    server.kill("SIGTERM");
    server.once("exit", () => resolve());
  });
}

async function checkCoreFlows(base, page) {
  const authHeaders = { "X-Admin-Token": "ui-token", "Content-Type": "application/json" };
  const keyResponse = await fetch(base + "api/v1/keys", {
    method: "POST",
    headers: authHeaders,
    body: JSON.stringify({ name: "体验验收", role: "standard", models: "*" }),
  });
  check("创建客户端令牌", keyResponse.ok, `status=${keyResponse.status}`);
  const key = await keyResponse.json();

  const chatResponse = await fetch(base + "v1/chat/completions", {
    method: "POST",
    headers: { Authorization: `Bearer ${key.key}`, "Content-Type": "application/json" },
    body: JSON.stringify({ model: "gpt-4o", messages: [{ role: "user", content: "ping" }] }),
  });
  const chatBody = await chatResponse.json();
  check(
    "真实数据面请求成功",
    chatResponse.ok && chatBody.choices?.[0]?.message?.content === "pong",
    JSON.stringify(chatBody).slice(0, 200),
  );

  // 未定价路径：价格表里没有 mystery-model，报表必须显式标出它。
  const unpricedResponse = await fetch(base + "v1/chat/completions", {
    method: "POST",
    headers: { Authorization: `Bearer ${key.key}`, "Content-Type": "application/json" },
    body: JSON.stringify({ model: "mystery-model", messages: [{ role: "user", content: "ping" }] }),
  });
  check("未定价模型请求成功", unpricedResponse.ok, `status=${unpricedResponse.status}`);
  let unpricedCount = 0;
  for (let attempt = 0; attempt < 30 && unpricedCount === 0; attempt += 1) {
    const cost = await fetch(base + "api/v1/cost?hours=24", { headers: authHeaders });
    const body = await cost.json();
    unpricedCount = body.report?.unpriced_requests ?? 0;
    if (unpricedCount === 0) await page.waitForTimeout(200);
  }
  check("成本报表标记未定价请求", unpricedCount > 0, `unpriced=${unpricedCount}`);

  const projectResponse = await fetch(base + "api/v1/projects", {
    method: "POST",
    headers: authHeaders,
    body: JSON.stringify({ name: "体验项目", token_quota: 10000 }),
  });
  check("创建项目", projectResponse.ok, `status=${projectResponse.status}`);
  const quotaProject = await (
    await fetch(base + "api/v1/projects", {
      method: "POST",
      headers: authHeaders,
      body: JSON.stringify({ name: "耗尽项目", token_quota: 8 }),
    })
  ).json();
  const quotaKey = await (
    await fetch(base + "api/v1/keys", {
      method: "POST",
      headers: authHeaders,
      body: JSON.stringify({ name: "配额验收", role: "standard", project_id: quotaProject.id, models: "*" }),
    })
  ).json();
  for (let i = 0; i < 2; i += 1) {
    await fetch(base + "v1/chat/completions", {
      method: "POST",
      headers: { Authorization: `Bearer ${quotaKey.key}`, "Content-Type": "application/json" },
      body: JSON.stringify({ model: "gpt-4o", messages: [{ role: "user", content: "ping" }], max_tokens: 1 }),
    });
  }
  let quotaDepleted = false;
  for (let attempt = 0; attempt < 30 && !quotaDepleted; attempt += 1) {
    const projects = await (await fetch(base + "api/v1/projects", { headers: authHeaders })).json();
    quotaDepleted = (projects.items ?? []).some(
      (item) => item.project_id === quotaProject.id && item.is_depleted,
    );
    if (!quotaDepleted) await page.waitForTimeout(200);
  }
  check("项目配额耗尽可被检测", quotaDepleted, `project=${quotaProject.id}`);

  // 审计写入是异步的，等它落库后再查询。
  let logTotal = 0;
  for (let attempt = 0; attempt < 30 && logTotal === 0; attempt += 1) {
    const response = await fetch(base + "api/v1/logs?model=gpt-4o&limit=5", { headers: authHeaders });
    logTotal = (await response.json()).total ?? 0;
    if (logTotal === 0) await page.waitForTimeout(200);
  }
  check("审计日志可搜索", logTotal > 0, `total=${logTotal}`);

  const sorted = await fetch(base + "api/v1/logs?sort=latency_ms&order=asc&limit=1", { headers: authHeaders });
  check("日志按延迟排序", sorted.ok, `status=${sorted.status}`);

  const exported = await fetch(base + "api/v1/logs/export?format=csv&q=gpt-4o", { headers: authHeaders });
  const csv = await exported.text();
  check("按筛选条件导出 CSV", exported.ok && csv.includes("gpt-4o"), csv.slice(0, 80));

  const series = await fetch(base + "api/v1/overview/series?hours=24", { headers: authHeaders });
  const seriesBody = await series.json();
  check(
    "总览趋势带样本数",
    series.ok && seriesBody.points?.length > 0 && seriesBody.window?.samples >= 1,
    JSON.stringify(seriesBody).slice(0, 200),
  );

  const providersResponse = await fetch(base + "api/v1/providers", { headers: authHeaders });
  const providers = (await providersResponse.json()).items ?? [];
  const providerID = providers[0]?.id;
  const detail = await fetch(base + `api/v1/providers/${providerID}/detail`, { headers: authHeaders });
  const detailBody = await detail.json();
  check(
    "渠道详情聚合",
    detail.ok && detailBody.provider?.id === providerID && Array.isArray(detailBody.resources),
    JSON.stringify(detailBody).slice(0, 200),
  );

  const media = await fetch(base + "api/v1/media/models", { headers: authHeaders });
  const mediaBody = await media.json();
  check(
    "生成模型能力查询",
    media.ok && mediaBody.items?.some((item) => item.kind === "image"),
    JSON.stringify(mediaBody).slice(0, 200),
  );

  const draft = await fetch(base + "api/v1/routes/simulate", {
    method: "POST",
    headers: authHeaders,
    body: JSON.stringify({
      model: "gpt-4o",
      kind: "chat",
      draft: true,
      rules: [
        {
          id: "draft",
          name: "体验规则",
          pattern: "gpt-4o",
          target_provider_ids: [providerID],
          session_sticky: false,
        },
      ],
    }),
  });
  const draftBody = await draft.json();
  check(
    "草稿路由模拟",
    draft.ok && draftBody.matched_rule?.name === "体验规则" && draftBody.selected_provider_id === providerID,
    JSON.stringify(draftBody).slice(0, 240),
  );

  const cacheOn = await fetch(base + "api/v1/response-cache/enabled?enabled=true", {
    method: "POST",
    headers: authHeaders,
  });
  const cacheOnBody = await cacheOn.json();
  const cacheOff = await fetch(base + "api/v1/response-cache/enabled?enabled=false", {
    method: "POST",
    headers: authHeaders,
  });
  check("缓存开关生效", cacheOn.ok && cacheOnBody.enabled === true && cacheOff.ok, JSON.stringify(cacheOnBody));

  // URL 驱动的组合筛选：结果、模型、转换损失、协议。
  await page.goto(base + "requests?outcome=timeout&model=mystery-model&losses=1&protocol=openai.chat", { waitUntil: "networkidle" });
  check("请求结果筛选生效", await page.getByRole("button", { name: "移除筛选 超时" }).isVisible());
  check("请求模型筛选生效", await page.getByRole("button", { name: "移除筛选 模型：mystery-model" }).isVisible());
  check("请求损失筛选生效", await page.getByRole("button", { name: "移除筛选 仅看转换损失" }).isVisible());
  check("请求协议筛选生效", await page.getByRole("button", { name: "移除筛选 协议：OpenAI Chat" }).isVisible());

  // 从请求列表下钻到请求详情，再进入渠道详情。
  await page.goto(base + "requests", { waitUntil: "networkidle" });
  await page.getByRole("row").filter({ hasText: "gpt-4o" }).first().click();
  await page.waitForURL(/\/requests\//);
  await page.getByRole("heading", { name: /请求详情/ }).waitFor();
  check("请求详情打开", await page.getByRole("heading", { name: /请求详情/ }).isVisible());
  await page.getByText("处理时间线").waitFor();
  check("请求详情展示处理时间线", await page.getByText("处理时间线").isVisible());
  await page.getByRole("link", { name: "UI 渠道" }).first().click();
  await page.waitForURL(/\/channels\//);
  await page.getByRole("heading", { name: /UI 渠道/ }).waitFor();
  check("从请求下钻到渠道详情", await page.getByRole("heading", { name: /UI 渠道/ }).isVisible());
  await page.getByRole("tab", { name: "健康与容灾" }).waitFor();
  check("渠道详情包含健康页签", await page.getByRole("tab", { name: "健康与容灾" }).isVisible());

  // 未保存修改保护。
  await page.goto(base + "channels/new/edit", { waitUntil: "networkidle" });
  await page.getByLabel("渠道名称").fill("未保存渠道");
  await page.getByRole("link", { name: "取消" }).click();
  await page.getByText("离开未保存的渠道配置").waitFor();
  check("未保存修改受到保护", await page.getByText("离开未保存的渠道配置").isVisible());
  await page.getByRole("button", { name: "离开页面" }).click();

  // 路由草稿模拟。
  await page.goto(base + "routes/new", { waitUntil: "networkidle" });
  await page.getByLabel("规则名称").fill("体验规则");
  await page.getByLabel("匹配表达式").fill("gpt-4o");
  await page.getByLabel(/^模型/).fill("gpt-4o");
  await page.getByRole("button", { name: "运行模拟" }).click();
  await page.getByText(/命中规则：/).first().waitFor();
  check("草稿模拟展示命中", await page.getByText(/命中规则：/).first().isVisible());
  await page.getByText("候选渠道").waitFor();
  check("草稿模拟展示候选", await page.getByText("候选渠道").isVisible());

  // 价格维护页面。
  await page.goto(base + "cost/prices", { waitUntil: "networkidle" });
  check("价格表页面", await page.getByRole("heading", { name: "价格表" }).isVisible());
  check("文本模型价格页签", await page.getByRole("tab", { name: /文本模型/ }).isVisible());

  // 未定价 → 带筛选进入价格维护 → 返回报表。
  await page.goto(base + "cost", { waitUntil: "networkidle" });
  await page.getByText(/未定价/).first().waitFor();
  await page.getByRole("link", { name: "补充价格" }).first().click();
  await page.waitForURL(/\/cost\/prices/);
  const priceDialog = page.getByRole("dialog");
  await priceDialog.waitFor();
  check(
    "未定价入口预填模型",
    (await priceDialog.getByLabel("模型").inputValue()) === "mystery-model",
    await priceDialog.getByLabel("模型").inputValue(),
  );
  await priceDialog.getByRole("button", { name: "取消" }).click();
  await page.getByRole("link", { name: "返回报表" }).click();
  await page.waitForURL(/\/cost(\?|$)/);
  check("价格页可返回报表", new URL(page.url()).pathname === "/cost");

  await page.goto(base + "cost?hours=24&dimension=project", { waitUntil: "networkidle" });
  check("成本趋势展示", await page.getByText("成本趋势（点击时间段过滤明细）").isVisible());
  check("成本项目维度", await page.getByRole("button", { name: "项目" }).isVisible());
  check("单请求均价指标", await page.getByText("单请求均价").isVisible());

  // 调试台真实调用。
  await page.goto(base + "playground", { waitUntil: "networkidle" });
  await page.getByRole("button", { name: /准备调试密钥/ }).click();
  await page.getByLabel("模型").fill("gpt-4o");
  await page.getByLabel("消息内容").fill("ping");
  const sendButton = page.getByRole("button", { name: "发送" });
  await sendButton.waitFor({ state: "visible" });
  await page.waitForFunction(() => {
    const button = [...document.querySelectorAll("button")].find((item) => item.textContent?.trim() === "发送");
    return button && !button.disabled;
  });
  await sendButton.click();
  await page.getByText("pong").first().waitFor({ timeout: 20000 });
  check("调试台收到真实响应", await page.getByText("pong").first().isVisible());

  // 生成任务与插件编辑器。
  await page.goto(base + "generations", { waitUntil: "networkidle" });
  check("生成任务显示产物卡片", (await page.getByText("一只在雨中的橘猫").count()) > 0);
  await page.getByText("一只在雨中的橘猫").first().click();
  await page.waitForURL(/\/generations\//);
  await page.getByRole("heading", { name: /生成任务/ }).waitFor();
  await page.getByRole("heading", { name: "状态变化" }).waitFor();
  check("生成任务详情打开", await page.getByRole("heading", { name: "状态变化" }).isVisible());
  await page.goto(base + "generations", { waitUntil: "networkidle" });
  check("生成任务渠道筛选", await page.getByRole("combobox", { name: "渠道筛选" }).isVisible());
  await page.goto(base + "system/plugins/ui_test", { waitUntil: "networkidle" });
  check("插件编辑器打开", await page.getByRole("heading", { name: /编辑插件 · UI Test/ }).isVisible());
  check("插件编辑器含基础区段", await page.getByRole("heading", { name: "基础" }).isVisible());
  check("插件区段导航", await page.getByRole("navigation", { name: "插件编辑区段" }).isVisible());
  check("插件关联渠道", await page.getByText("关联渠道").first().isVisible());

  // 缓存开关与快速接入。
  await page.goto(base + "system/cache", { waitUntil: "networkidle" });
  const cacheSwitch = page.getByRole("switch", { name: /启用精确匹配响应缓存/ });
  await cacheSwitch.click();
  await page.getByText("已开启").first().waitFor();
  check("缓存页面开关生效", await page.getByText("已开启").first().isVisible());
  await cacheSwitch.click();
  await page.getByText("已关闭").first().waitFor();
  check("缓存可以关闭", await page.getByText("已关闭").first().isVisible());
  await page.goto(base + "getting-started", { waitUntil: "networkidle" });
  check("快速接入页面", await page.getByRole("heading", { name: "快速接入" }).isVisible());
  check("快速接入步骤", (await page.getByText("第 1 步").count()) > 0);

  // 项目配额。
  await page.goto(base + "quotas/projects", { waitUntil: "networkidle" });
  check("项目列表渲染", (await page.getByRole("row").filter({ hasText: "体验项目" }).count()) > 0);
  await page.getByRole("link", { name: "体验项目" }).first().click();
  await page.getByRole("heading", { name: "体验项目" }).waitFor();
  check("项目详情打开", await page.getByText("当前用量").isVisible());
  await page.getByText("24 小时请求趋势").waitFor();
  check("项目用量趋势", await page.getByText("24 小时请求趋势").isVisible());
  check("项目不限量控件", (await page.getByRole("checkbox", { name: "不限量" }).count()) === 2);
  check("项目最近请求", await page.getByText("最近请求").isVisible());

  await page.goto(base + "overview", { waitUntil: "networkidle" });
  await page.getByText(/项目额度耗尽/).first().waitFor();
  check("总览显示项目额度耗尽", await page.getByText(/项目额度耗尽/).first().isVisible());

  // 渠道批量启停与逐项结果。
  await page.goto(base + "channels", { waitUntil: "networkidle" });
  const channelRow = page.getByRole("row").filter({ hasText: "UI 渠道" }).first();
  await page.getByRole("checkbox", { name: "选择该行" }).first().check();
  await page.getByRole("button", { name: "停用选中" }).click();
  await page.waitForTimeout(600);
  check("渠道批量停用", await channelRow.getByText("停用").isVisible());
  await page.getByRole("checkbox", { name: "选择该行" }).first().check();
  await page.getByRole("button", { name: "启用选中" }).click();
  await page.waitForTimeout(600);
  check("渠道批量启用", await channelRow.getByText("启用").isVisible());
}

async function main() {
  const base = await waitForReady(30000);
  const axeSource = fs.readFileSync(
    path.join(root, "web", "node_modules", "axe-core", "axe.min.js"),
    "utf8",
  );

  const browser = await chromium.launch({
    executablePath: chromePath,
    args: ["--no-sandbox", "--enable-precise-memory-info"],
  });

  const context = await browser.newContext({ viewport: { width: 1440, height: 900 } });
  await context.addInitScript(() => {
    try {
      if (!localStorage.getItem("yamb_admin_token")) {
        localStorage.setItem("yamb_admin_token", "ui-token");
      }
      if (!localStorage.getItem("yamb_theme")) {
        localStorage.setItem("yamb_theme", JSON.stringify("light"));
      }
    } catch {
      // 初始 about:blank 没有 storage，忽略即可。
    }
  });

  const page = await context.newPage();
  const pageErrors = [];
  page.on("pageerror", (error) => pageErrors.push(error.message));
  page.on("console", (message) => {
    if (message.type() === "error") pageErrors.push(message.text());
  });

  await page.goto(base + "overview", { waitUntil: "networkidle" });
  check("总览标题渲染", await page.getByRole("heading", { name: "运行总览" }).isVisible());
  check("侧栏七个业务分组", (await page.getByRole("navigation", { name: "主导航" }).getByText("系统管理").count()) > 0);
  check("命令面板快捷键提示", await page.getByRole("button", { name: /搜索与命令/ }).isVisible());

  // 主题切换：从浅色切到深色，并确认刷新后保持。
  await page.getByRole("button", { name: "切换主题" }).click();
  await page.waitForFunction(() => document.documentElement.dataset.theme === "dark");
  check("主题切到深色", (await page.evaluate(() => document.documentElement.dataset.theme)) === "dark");
  await page.reload({ waitUntil: "networkidle" });
  check("主题刷新后保持", (await page.evaluate(() => document.documentElement.dataset.theme)) === "dark");

  // 深链接与筛选状态。
  await page.goto(base + "requests?outcome=upstream_error&page=1", { waitUntil: "networkidle" });
  check(
    "请求中心保留筛选参数",
    await page.getByRole("button", { name: "移除筛选 上游错误" }).isVisible(),
  );
  const requestsUrl = page.url();
  await page.getByRole("link", { name: "渠道管理" }).click();
  await page.waitForURL("**/channels");
  await page.goBack();
  await page.waitForURL(requestsUrl);
  check("浏览器前进后退恢复筛选", page.url() === requestsUrl);

  // 命令面板键盘操作。
  await page.keyboard.press("Control+k");
  const palette = page.getByRole("dialog");
  check("命令面板打开", await palette.isVisible());
  await page.keyboard.type("渠道");
  await page.keyboard.press("Enter");
  await page.waitForURL("**/channels");
  check("命令面板跳转", page.url().endsWith("/channels"));

  await checkCoreFlows(base, page);

  // 五种宽度的布局回归。
  const widths = [360, 768, 1024, 1440, 1920];
  const routes = [
    "overview",
    "requests",
    "channels",
    "cost",
    "access/api-keys",
    "generations",
    "quotas/projects",
    "system/cache",
    "access/admin-tokens",
    "help",
  ];
  for (const width of widths) {
    await page.setViewportSize({ width, height: 900 });
    for (const route of routes) {
      await page.goto(`${base}${route}`, { waitUntil: "networkidle" });
      const overflow = await page.evaluate(() =>
        Math.max(
          document.documentElement.scrollWidth - window.innerWidth,
          document.body.scrollWidth - window.innerWidth,
        ),
      );
      check(`${width}px ${route} 无页面级横向滚动`, overflow <= 2, `overflow=${overflow} ` + await page.evaluate(() => {
        const offenders = [...document.querySelectorAll("body *")]
          .filter((element) => element.getBoundingClientRect().right > window.innerWidth + 2)
          .slice(0, 5)
          .map((element) => `${element.tagName.toLowerCase()}.${String(element.className).slice(0, 60)}`);
        return offenders.join(" | ");
      }));
      check(`${width}px ${route} 有可见标题`, await page.getByRole("heading", { level: 1 }).first().isVisible());
    }
  }

  // axe：真实布局与真实对比度。
  for (const route of [
    "overview",
    "requests",
    "channels",
    "cost",
    "access/api-keys",
    "routes/new",
    "system/plugins/ui_test",
    "generations",
    "quotas/projects",
    "system/cache",
    "access/admin-tokens",
    "help",
  ]) {
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.goto(base + route, { waitUntil: "networkidle" });
    await page.addScriptTag({ content: axeSource });
    const result = await page.evaluate(async () => {
      // eslint-disable-next-line no-undef
      const run = await axe.run(document, {
        runOnly: { type: "tag", values: ["wcag2a", "wcag2aa", "wcag21a", "wcag21aa"] },
      });
      return run.violations
        .filter((violation) => violation.impact === "serious" || violation.impact === "critical")
        .map((violation) => ({
          id: violation.id,
          impact: violation.impact,
          nodes: violation.nodes.slice(0, 3).map((node) => ({
            target: node.target.join(" "),
            html: node.html,
            summary: node.failureSummary,
          })),
        }));
    });
    check(`axe ${route} 无严重问题`, result.length === 0, JSON.stringify(result));
  }

  // 重复导航后的内存增长。
  const cdp = await context.newCDPSession(page);
  await cdp.send("Performance.enable");
  const readHeap = async () => {
    const metrics = await cdp.send("Performance.getMetrics");
    const entry = metrics.metrics.find((metric) => metric.name === "JSHeapUsedSize");
    return entry ? entry.value : 0;
  };
  await page.goto(base + "overview", { waitUntil: "networkidle" });
  const before = await readHeap();
  for (let i = 0; i < 12; i += 1) {
    await page.goto(base + (i % 2 === 0 ? "requests" : "channels"), { waitUntil: "networkidle" });
    await page.waitForTimeout(120);
  }
  await page.goto(base + "overview", { waitUntil: "networkidle" });
  await page.waitForTimeout(400);
  const after = await readHeap();
  const growthMb = (after - before) / (1024 * 1024);
  check("重复导航后内存增长受控", growthMb < 30, `growth=${growthMb.toFixed(1)}MB`);

  check("没有页面脚本错误", pageErrors.length === 0, pageErrors.slice(0, 5).join(" | "));

  // 只读作用域：控件被禁用并给出原因。
  const readonlyContext = await browser.newContext({ viewport: { width: 1440, height: 900 } });
  await readonlyContext.addInitScript(() => {
    try {
      localStorage.setItem("yamb_admin_token", "ro-token");
    } catch {
      // about:blank has no storage
    }
  });
  const readonlyPage = await readonlyContext.newPage();
  await readonlyPage.goto(base + "access/api-keys", { waitUntil: "networkidle" });
  await readonlyPage.getByText("只读令牌").waitFor();
  check("只读作用域提示", await readonlyPage.getByText("只读令牌").isVisible());
  check("只读禁用新建令牌", await readonlyPage.getByRole("button", { name: "新建令牌" }).isDisabled());
  await readonlyPage.goto(base + "channels", { waitUntil: "networkidle" });
  check(
    "只读禁用接入渠道",
    (await readonlyPage.getByRole("link", { name: "接入渠道" }).getAttribute("aria-disabled")) === "true",
  );
  await readonlyContext.close();

  await browser.close();
  await stopServer();

  console.log("\n" + "=".repeat(50));
  if (failures.length === 0) {
    console.log("体验验收全部通过");
    process.exit(0);
  }
  console.log(`失败 ${failures.length} 项: ${failures.join(", ")}`);
  process.exit(1);
}

main().catch(async (error) => {
  console.log("FAILED: " + error.message);
  await stopServer();
  process.exit(1);
});
