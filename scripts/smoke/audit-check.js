// 独立核对：模拟审计员的检查方式，验证两个曾被指出的缺陷。
//
// 1. 归一化后的 Quota 实体是否真的到达客户端
// 2. 生成价格表是否有内置条目
const http = require("http");
const fs = require("fs");
const os = require("os");
const path = require("path");
const { spawn } = require("child_process");
const { freePort } = require("./net");

const here = __dirname;
const root = path.join(here, "..", "..");
const workDir = fs.mkdtempSync(path.join(os.tmpdir(), "yamb-audit-"));
const pluginDir = path.join(workDir, "plugins");
const dbPath = path.join(workDir, "audit.db");

let port = 0;
let upstreamPort = 0;

function call(method, urlPath, body, headers = {}) {
  return new Promise((resolve, reject) => {
    const payload = body === undefined ? null : JSON.stringify(body);
    const req = http.request(
      {
        host: "127.0.0.1",
        port,
        path: urlPath,
        method,
        headers: {
          "Content-Type": "application/json",
          ...(payload ? { "Content-Length": Buffer.byteLength(payload) } : {}),
          ...headers,
        },
      },
      (res) => {
        let data = "";
        res.on("data", (c) => {
          data += c;
        });
        res.on("end", () => {
          let parsed = null;
          try {
            parsed = data ? JSON.parse(data) : null;
          } catch {
            parsed = data;
          }
          resolve({ status: res.statusCode, body: parsed, raw: data });
        });
      },
    );
    req.on("error", reject);
    if (payload) req.write(payload);
    req.end();
  });
}

const failures = [];
function check(name, condition, detail) {
  if (condition) {
    console.log(`  PASS ${name}`);
  } else {
    failures.push(name);
    console.log(`  FAIL ${name} :: ${detail}`);
  }
}

const upstream = http.createServer((_req, res) => {
  res.writeHead(200, { "Content-Type": "application/json" });
  res.end(
    JSON.stringify({
      data: { limit: 100, spent: 30, left: 70, reset_at: "2026-11-10T00:00:00Z" },
    }),
  );
});

(async () => {
  port = await freePort();
  upstreamPort = await freePort();
  fs.mkdirSync(pluginDir, { recursive: true });

  const plugin = {
    driver: "audit_test",
    display_name: "Audit",
    category: "selfhosted",
    default_protocol: "openai.chat",
    default_base_url: `http://127.0.0.1:${upstreamPort}`,
    default_endpoints: ["openai.chat"],
    auth: { scheme: "none" },
    resources: [
      {
        id: "balance",
        title: "余额",
        type: "quota",
        fetch: { path: "/balance" },
        mapping: {
          quota_kind: "currency",
          quota_currency: "USD",
          quota_total: "data.limit",
          quota_used: "data.spent",
          quota_remaining: "data.left",
          quota_reset_at: "data.reset_at",
          reset_policy_kind: "fixed_window",
          reset_policy_period_seconds: 3600,
        },
      },
    ],
  };
  fs.writeFileSync(path.join(pluginDir, "audit_test.json"), JSON.stringify(plugin, null, 2));

  const crypto = require("crypto");
  const config = {
    port,
    db_path: dbPath,
    plugin_dir: pluginDir,
    default_model: "gpt-4o",
    admin_tokens: [
      { name: "a", hash: crypto.createHash("sha256").update("audit-token").digest("hex"), scope: "admin" },
    ],
  };
  fs.writeFileSync(path.join(workDir, "config.json"), JSON.stringify(config, null, 2));

  const binary = process.argv[2] || path.join(root, "bin", "yambrouter");
  const server = spawn(binary, ["-config", path.join(workDir, "config.json")], {
    stdio: ["ignore", "pipe", "pipe"],
  });
  let serverLog = "";
  server.stdout.on("data", (c) => {
    serverLog += c.toString();
  });
  server.stderr.on("data", (c) => {
    serverLog += c.toString();
  });

  upstream.listen(upstreamPort, "127.0.0.1");
  const auth = { "X-Admin-Token": "audit-token" };

  const deadline = Date.now() + 15000;
  let ready = false;
  while (Date.now() < deadline) {
    try {
      if ((await call("GET", "/api/v1/drivers", undefined, auth)).status === 200) {
        ready = true;
        break;
      }
    } catch {
      // 还没起来。
    }
    await new Promise((r) => setTimeout(r, 200));
  }
  if (!ready) {
    console.log("FAILED: the gateway did not start\n" + serverLog);
    server.kill("SIGTERM");
    upstream.kill("SIGTERM");
    process.exit(1);
  }

  const saved = await call(
    "POST",
    "/api/v1/providers",
    {
      name: "审计渠道",
      base_url: `http://127.0.0.1:${upstreamPort}`,
      driver: "audit_test",
      protocol: "openai",
      api_key: "sk-x",
      status: "active",
      models_supported: "*",
    },
    auth,
  );
  const providerId = saved.body?.id;

  console.log("\n[缺陷 1] 归一化的余额是否到达客户端");
  const balance = await call("GET", `/api/v1/providers/${providerId}/resources/balance`, undefined, auth);
  check("余额资源可读", balance.status === 200, `status=${balance.status} ${balance.raw}`);
  check("响应含 quota 字段", balance.body?.quota !== undefined && balance.body?.quota !== null, balance.raw);
  check("余额数值正确", balance.body?.quota?.remaining === 70 && balance.body?.quota?.total === 100, balance.raw);
  check("余额币种正确", balance.body?.quota?.currency === "USD", balance.raw);
  check("余额含重置时间", typeof balance.body?.quota?.reset_at === "string", balance.raw);
  check("余额含重置策略", balance.body?.quota?.policy?.kind === "fixed_window", balance.raw);

  console.log("\n[缺陷 2] 生成价格表是否有内置条目");
  const prices = await call("GET", "/api/v1/media-prices", undefined, auth);
  check("价格表可读", prices.status === 200, `status=${prices.status} ${prices.raw}`);
  check("价格表非空", prices.body?.entries > 0, JSON.stringify(prices.body?.entries));
  check("价格表含版本日期", typeof prices.body?.as_of === "string" && prices.body.as_of.length > 0, JSON.stringify(prices.body?.as_of));
  const models = prices.body?.models || {};
  check("含生图条目", Object.keys(models).some((k) => k.startsWith("image:")), JSON.stringify(Object.keys(models).slice(0, 5)));
  check("含视频条目", Object.keys(models).some((k) => k.startsWith("video:")), JSON.stringify(Object.keys(models).slice(0, 5)));
  check("生图条目有价格", Object.entries(models).some(([k, v]) => k.startsWith("image:") && v.per_item > 0), "");
  check("视频条目有价格", Object.entries(models).some(([k, v]) => k.startsWith("video:") && v.per_second > 0), "");

  console.log("\n" + "=".repeat(50));
  server.kill("SIGTERM");
  upstream.close();
  await new Promise((r) => setTimeout(r, 500));
  if (failures.length === 0) {
    console.log("独立核对全部通过");
    fs.rmSync(workDir, { recursive: true, force: true });
    process.exit(0);
  }
  console.log(`失败 ${failures.length} 项: ${failures.join(", ")}`);
  process.exit(1);
})();
