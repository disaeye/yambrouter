const http = require("http");
const fs = require("fs");
const os = require("os");
const path = require("path");
const { spawn } = require("child_process");
const { freePort } = require("./net");

const here = __dirname;
const root = path.join(here, "..", "..");
const workDir = fs.mkdtempSync(path.join(os.tmpdir(), "yamb-ui-"));
const pluginDir = path.join(workDir, "plugins");
const dbPath = path.join(workDir, "ui.db");

// The ports are chosen by the system, then the upstream and the gateway take
// them in turn.
//
// A fixed port is a trap: a leftover gateway from an earlier run still holds
// it, the new one cannot bind, and the readiness probe then talks to the
// stale process while the browser refuses the connection.
let port = 0;
let upstreamPort = 0;
// The gateway process is module-level so the shutdown handler can reach it.
let server = null;

function call(port, method, urlPath, body, headers = {}) {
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

async function waitFor(fn, timeoutMs, label) {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    try {
      if (await fn()) return true;
    } catch {
      // 还没起来，继续等。
    }
    await new Promise((r) => setTimeout(r, 200));
  }
  throw new Error(`timeout waiting for ${label}`);
}

// 上游：一个账号池与一个生图能力。
// The upstream is a module-level server so its request handler can read the
// port it ended up on.
const upstream = http.createServer((req, res) => {
  const send = (payload) => {
    res.writeHead(200, { "Content-Type": "application/json" });
    res.end(JSON.stringify(payload));
  };
  if (req.url === "/v0/management/auth-files") {
    send({
      files: [
        { auth_index: "a1", name: "alice@example.com", provider: "claude", status: "ready", success: 1204, failed: 0 },
        { auth_index: "a2", name: "bob@example.com", provider: "codex", status: "cooldown", quota_cooldown_until: "2026-11-09T14:32:00Z", success: 842, failed: 17 },
        { auth_index: "a3", name: "carol@example.com", provider: "gemini", status: "error", success: 541, failed: 32 },
      ],
    });
    return;
  }
  if (req.url === "/v0/management/balance") {
    send({ data: { limit: 100, spent: 30, left: 70, reset_at: "2026-11-10T00:00:00Z" } });
    return;
  }
  if (req.url === "/v1/images/generations") {
    send({ data: [{ url: `http://127.0.0.1:${upstreamPort}/artifact.png` }] });
    return;
  }
  if (req.url.startsWith("/v1/chat/completions")) {
    send({
      id: "chatcmpl-ui",
      object: "chat.completion",
      created: Math.floor(Date.now() / 1000),
      model: "gpt-4o",
      choices: [
        { index: 0, message: { role: "assistant", content: "pong" }, finish_reason: "stop" },
      ],
      usage: { prompt_tokens: 3, completion_tokens: 1, total_tokens: 4 },
    });
    return;
  }
  if (req.url === "/artifact.png") {
    res.writeHead(200, { "Content-Type": "image/png" });
    res.end(Buffer.from("89504e470d0a1a0a", "hex"));
    return;
  }
  res.writeHead(404, { "Content-Type": "application/json" });
  res.end(JSON.stringify({ error: "not found" }));
});

// The ports are chosen by the system, then the upstream and the gateway take
// them in turn.
(async () => {
  port = await freePort();
  upstreamPort = await freePort();
  upstream.listen(upstreamPort, "127.0.0.1", () => {
  fs.mkdirSync(pluginDir, { recursive: true });
  const plugin = {
    driver: "ui_test",
    display_name: "UI Test",
    category: "selfhosted",
    default_protocol: "openai.chat",
    default_endpoints: ["openai.chat"],
    auth: { scheme: "none" },
    management_key_required: true,
    resources: [
      {
        id: "accounts",
        title: "账号池",
        type: "accounts",
        fetch: { path: "/v0/management/auth-files", items_path: "files" },
        mapping: {
          id: "auth_index",
          name: "name",
          provider: "provider",
          state: { path: "status", states: { ready: ["ready"], cooldown: ["cooldown"], error: ["error"] } },
          cooldown_until: "quota_cooldown_until",
          success: "success",
          failed: "failed",
        },
        actions: [
          { id: "reset-cooldown", label: "清除冷却", method: "POST", path: "/v0/management/reset-quota", body: { auth_index: "$id" } },
        ],
      },
      {
        id: "balance",
        title: "余额",
        type: "quota",
        fetch: { path: "/v0/management/balance" },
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
    media: {
      kinds: ["image"],
      image: { mode: "sync", path: "/v1/images/generations", artifacts: "data[].url" },
    },
  };
  fs.writeFileSync(path.join(pluginDir, "ui_test.json"), JSON.stringify(plugin, null, 2));

  const crypto = require("crypto");
  const config = {
    port,
    db_path: dbPath,
    plugin_dir: pluginDir,
    default_model: "gpt-4o",
    admin_tokens: [
      { name: "ui", hash: crypto.createHash("sha256").update("ui-token").digest("hex"), scope: "admin" },
      { name: "ro", hash: crypto.createHash("sha256").update("ro-token").digest("hex"), scope: "readonly" },
    ],
  };
  fs.writeFileSync(path.join(workDir, "config.json"), JSON.stringify(config, null, 2));

  const binary = process.argv[2] || path.join(root, "bin", "yambrouter");
  server = spawn(binary, ["-config", path.join(workDir, "config.json")], {
    stdio: ["ignore", "pipe", "pipe"],
  });
  let serverLog = "";
  server.stdout.on("data", (c) => {
    serverLog += c.toString();
  });
  server.stderr.on("data", (c) => {
    serverLog += c.toString();
  });

  (async () => {
    try {
      await waitFor(
        async () => (await call(port, "GET", "/api/v1/drivers", undefined, { "X-Admin-Token": "ui-token" })).status === 200,
        15000,
        "gateway",
      );

      const auth = { "X-Admin-Token": "ui-token" };
      const saved = await call(
        port,
        "POST",
        "/api/v1/providers",
        {
          name: "UI 渠道",
        	base_url: `http://127.0.0.1:${upstreamPort}`,
		  driver: "ui_test",
		  protocol: "openai",
		  api_key: "sk-inference",
		  management_key: "mgmt-secret",
		  priority: 1,
		  weight: 10,
		  status: "active",
		  models_supported: "gpt-4o,seedream-4.0,mystery-model",
        },
        auth,
      );
      if (saved.status !== 200) {
        throw new Error(`provider create failed: ${saved.raw}`);
      }

      // 触发一次拉取，让账号池快照有数据。
      await call(port, "POST", `/api/v1/providers/${saved.body.id}/resources/accounts/refresh`, {}, auth);

      // 提交一个生图任务，让最近生成有内容。
      await call(
        port,
        "POST",
        "/api/v1/media",
        { kind: "image", model: "seedream-4.0", prompt: "一只在雨中的橘猫" },
        auth,
      );

      console.log(`READY_URL=http://127.0.0.1:${port}/`);
      console.log(`WORKDIR=${workDir}`);
      // 保持进程存活，浏览器验证结束后由调用方终止。
      setInterval(() => {}, 1000);
    } catch (err) {
      console.log("BOOT_FAILED " + err.message);
      console.log(serverLog);
      server.kill("SIGTERM");
      upstream.kill("SIGTERM");
      process.exit(1);
    }
  })();
  });
})();

// 收到终止信号时把子进程收干净再退出。
//
// 网关与上游是这个进程的子进程；它们若还占着端口，下一次运行就会撞上
// EADDRINUSE，而那时的报错与真正的原因无关。
let shuttingDown = false;
function shutdown() {
  if (shuttingDown) return;
  shuttingDown = true;
  if (server) server.kill("SIGTERM");
  upstream.close(() => {
    setTimeout(() => process.exit(0), 200);
  });
  // 上游若没有活动连接，close 会立即回调；这里再兜一次底。
  setTimeout(() => process.exit(0), 2000);
}
process.on("SIGTERM", shutdown);
process.on("SIGINT", shutdown);
