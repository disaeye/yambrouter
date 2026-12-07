// 控制台验证：真实浏览器打开控制台，核对 API 的结果确实被画了出来。
//
// 与 smoke 套件的分工：smoke 验 API，这个验界面。定位一律使用语义角色
// （heading / table / row / tab / link），样式类名变化不会让检查失效。
const { spawn } = require("child_process");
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
server.stdout.on("data", (chunk) => (serverOut += chunk.toString()));
server.stderr.on("data", (chunk) => (serverOut += chunk.toString()));

function waitForReady(timeoutMs) {
  const deadline = Date.now() + timeoutMs;
  return new Promise((resolve, reject) => {
    const tick = () => {
      const match = serverOut.match(/READY_URL=(\S+)/);
      if (match) return resolve(match[1]);
      if (serverOut.includes("BOOT_FAILED")) return reject(new Error(serverOut));
      if (Date.now() > deadline) return reject(new Error("timeout waiting for gateway: " + serverOut));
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

async function seedRequest(base) {
  const auth = { "X-Admin-Token": "ui-token", "Content-Type": "application/json" };
  const keyResponse = await fetch(base + "api/v1/keys", {
    method: "POST",
    headers: auth,
    body: JSON.stringify({ name: "界面验收", role: "standard", models: "*" }),
  });
  const key = await keyResponse.json();
  const response = await fetch(base + "v1/chat/completions", {
    method: "POST",
    headers: { Authorization: `Bearer ${key.key}`, "Content-Type": "application/json" },
    body: JSON.stringify({ model: "gpt-4o", messages: [{ role: "user", content: "ping" }] }),
  });
  if (!response.ok) throw new Error(`seed chat failed: ${response.status}`);
  for (let attempt = 0; attempt < 25; attempt += 1) {
    const logs = await fetch(base + "api/v1/logs?model=gpt-4o&limit=1", { headers: auth });
    if ((await logs.json()).total > 0) return;
    await new Promise((resolve) => setTimeout(resolve, 200));
  }
  throw new Error("audit log was not written");
}

async function main() {
  const base = await waitForReady(30000);
  await seedRequest(base);

  const browser = await chromium.launch({ executablePath: chromePath, args: ["--no-sandbox"] });
  const context = await browser.newContext({ viewport: { width: 1440, height: 900 } });
  await context.addInitScript(() => {
    try {
      localStorage.setItem("yamb_admin_token", "ui-token");
    } catch {
      // about:blank has no storage
    }
  });
  const page = await context.newPage();
  const errors = [];
  page.on("pageerror", (error) => errors.push(error.message));

  await page.goto(base + "overview", { waitUntil: "networkidle" });
  check("总览标题", await page.getByRole("heading", { name: "运行总览" }).isVisible());
  check("主导航渲染", await page.getByRole("navigation", { name: "主导航" }).isVisible());
  check(
    "总览渲染渠道数据",
    (await page.getByRole("row").filter({ hasText: "UI 渠道" }).count()) > 0,
  );

  await page.goto(base + "requests", { waitUntil: "networkidle" });
  check(
    "请求列表渲染审计记录",
    (await page.getByRole("row").filter({ hasText: "gpt-4o" }).count()) > 0,
  );
  await page.getByRole("row").filter({ hasText: "gpt-4o" }).first().click();
  await page.getByRole("heading", { name: /请求详情/ }).waitFor();
  check("请求详情渲染决策时间线", await page.getByText("处理时间线").isVisible());

  await page.goto(base + "channels", { waitUntil: "networkidle" });
  await page.getByRole("row").filter({ hasText: "UI 渠道" }).first().click();
  await page.getByRole("tab", { name: "健康与容灾" }).waitFor();
  check("渠道详情渲染健康页签", await page.getByRole("tab", { name: "健康与容灾" }).isVisible());

  await page.goto(base + "system/plugins", { waitUntil: "networkidle" });
  check(
    "插件列表渲染外部插件",
    (await page.getByRole("row").filter({ hasText: "UI Test" }).count()) > 0,
  );

  await page.goto(base + "generations", { waitUntil: "networkidle" });
  check(
    "生成任务渲染种子任务",
    (await page.getByText("一只在雨中的橘猫").count()) > 0,
  );

  await page.goto(base + "cost", { waitUntil: "networkidle" });
  check("成本页面渲染", await page.getByRole("heading", { name: "成本分析" }).isVisible());

  await page.goto(base + "access/api-keys", { waitUntil: "networkidle" });
  check(
    "API 令牌列表渲染",
    (await page.getByRole("row").filter({ hasText: "界面验收" }).count()) > 0,
  );

  check("没有页面脚本错误", errors.length === 0, errors.slice(0, 3).join(" | "));

  await browser.close();
  await stopServer();

  console.log("\n" + "=".repeat(50));
  if (failures.length === 0) {
    console.log("控制台验证全部通过");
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
