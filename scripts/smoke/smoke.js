// 冒烟测试：真实二进制 + 真实 HTTP，验证三个平面与工作台接口。
const http = require("http");
const fs = require("fs");
const os = require("os");
const path = require("path");
const { spawn } = require("child_process");

const here = __dirname;
const workDir = fs.mkdtempSync(path.join(os.tmpdir(), "yamb-smoke-"));
const binary = process.argv[2] || path.join(here, "..", "..", "bin", "yambrouter");
const pluginDir = path.join(workDir, "plugins");
const dbPath = path.join(workDir, "smoke.db");
const { freePort, waitForPortFree } = require("./net");

// The port comes from the system, so a leftover gateway from an earlier run
// cannot hold it and make this segment talk to the wrong server.
let port = 0;

function request(method, urlPath, body, headers = {}) {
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

async function waitForReady(token) {
  for (let i = 0; i < 100; i++) {
    try {
      // The probe carries the run's own token, so only this run's gateway
      // answers it. A leftover process from an earlier run would reject it.
      const res = await request("GET", "/api/v1/drivers", undefined, {
        "X-Admin-Token": token,
      });
      if (res.status === 200) return true;
    } catch {
      // 服务还没起来
    }
    await new Promise((r) => setTimeout(r, 100));
  }
  return false;
}

(async () => {
  fs.mkdirSync(pluginDir, { recursive: true });
  port = await freePort();
  for (const file of fs.readdirSync(pluginDir)) {
    if (file.endsWith(".json")) fs.unlinkSync(path.join(pluginDir, file));
  }

  const upstream = spawn(process.execPath, [path.join(here, "upstream.js")], {
    stdio: ["ignore", "pipe", "pipe"],
  });
  let upstreamPort = 0;
  let upstreamReady = false;
  upstream.stdout.on("data", (chunk) => {
    const text = chunk.toString();
    const match = text.match(/UPSTREAM_PORT=(\d+)/);
    if (match) {
      upstreamPort = Number(match[1]);
      upstreamReady = true;
    }
  });

  for (let i = 0; i < 100 && !upstreamReady; i++) {
    await new Promise((r) => setTimeout(r, 100));
  }
  if (!upstreamReady) {
    console.log("FAIL: 上游未能启动");
    upstream.kill();
    process.exit(1);
  }

  // 写入插件声明
  const plugin = {
    driver: "smoke_test",
    display_name: "Smoke 渠道",
    category: "selfhosted",
    default_protocol: "openai.chat",
    default_base_url: `http://127.0.0.1:${upstreamPort}`,
    default_endpoints: ["openai.chat"],
    auth: { scheme: "bearer" },
    management_key_required: true,
    resources: [
      {
        id: "accounts", title: "账号池", type: "accounts",
        fetch: { path: "/v0/management/auth-files", auth: { scheme: "header", header: "X-Management-Key" }, items_path: "files" },
        mapping: {
          id: "auth_index", name: "name", provider: "provider",
          state: { path: "status", states: { ready: ["ready"], cooldown: ["cooldown"], error: ["error"] } },
          cooldown_until: "quota_cooldown_until", success: "success", failed: "failed",
        },
        actions: [
          { id: "reset-cooldown", label: "清除冷却", method: "POST", path: "/v0/management/reset-quota", body: { auth_index: "$id" }, confirm: true },
        ],
        interval: 5,
      },
    ],
    media: {
      kinds: ["image", "video"],
      image: { mode: "sync", path: "/v1/images/generations", edit_path: "/v1/images/edits", artifacts: "data[].url" },
      video: {
        mode: "async", path: "/v1/videos", task_id: "data.task_id",
        poll: { path: "/v1/videos/{task_id}", status: "data.status", status_map: { succeeded: ["completed"] }, artifacts: "data.videos[*].url" },
      },
    },
  };
  fs.writeFileSync(path.join(pluginDir, "smoke_test.json"), JSON.stringify(plugin, null, 2));

  // 配置
  //
  // 令牌每次运行都不同：带令牌的请求只有本次的网关会应答，因此就绪探测
  // 不会被上一轮遗留的进程骗过。
  const adminToken = `smoke-${require("crypto").randomBytes(8).toString("hex")}`;
  const config = {
    port,
    db_path: dbPath,
    plugin_dir: pluginDir,
    default_model: "gpt-4o",
    admin_tokens: [
      {
        name: "smoke",
        hash: require("crypto").createHash("sha256").update(adminToken).digest("hex"),
        scope: "admin",
      },
    ],
  };
  fs.writeFileSync(path.join(workDir, "config.json"), JSON.stringify(config, null, 2));

  const server = spawn(binary, ["-config", path.join(workDir, "config.json")], {
    stdio: ["ignore", "pipe", "pipe"],
  });
  let serverLog = "";
  let exited = false;
  server.on("exit", () => {
    exited = true;
  });
  server.stdout.on("data", (c) => {
    serverLog += c.toString();
  });
  server.stderr.on("data", (c) => {
    serverLog += c.toString();
  });

  let ready = await waitForReady(adminToken);
  // The probe carries this run's own token, so a leftover process from an
  // earlier run would reject it. The banner in the log is printed before the
  // listener binds, so it cannot be used as the readiness signal.
  if (exited || !ready) {
    console.log("FAIL: 网关未能启动\n" + serverLog);
    server.kill();
    upstream.kill();
    process.exit(1);
  }

  const auth = { "X-Admin-Token": adminToken };

  try {
    console.log("\n[1] 控制面：渠道注册与插件加载");
    const drivers = await request("GET", "/api/v1/drivers", undefined, auth);
    check("驱动清单可读", drivers.status === 200, `status=${drivers.status}`);
    const hasSmoke = (drivers.body.items || []).some((d) => d.driver === "smoke_test");
    check("插件从磁盘加载", hasSmoke, JSON.stringify(drivers.body).slice(0, 200));

    const plugins = await request("GET", "/api/v1/plugins", undefined, auth);
    const smokePlugin = (plugins.body.items || []).find((p) => p.driver === "smoke_test");
    check("插件声明了管理资源", smokePlugin && smokePlugin.resources && smokePlugin.resources.length === 1, JSON.stringify(smokePlugin).slice(0, 200));
    check("插件声明了生成能力", smokePlugin && smokePlugin.media && smokePlugin.media.kinds.length === 2, "");
    check("插件声明了独立管理密钥", smokePlugin && smokePlugin.management_key_required === true, "");

    console.log("\n[2] 渠道创建（含管理密钥）");
    const saved = await request(
      "POST",
      "/api/v1/providers",
      {
        name: "Smoke 渠道",
        base_url: `http://127.0.0.1:${upstreamPort}`,
        driver: "smoke_test",
        protocol: "openai",
        api_key: "sk-inference",
        management_key: "mgmt-secret",
        priority: 1,
        weight: 10,
        status: "active",
        models_supported: "*",
      },
      auth,
    );
    check("渠道创建成功", saved.status === 200, `status=${saved.status} ${saved.raw}`);
    const providerId = saved.body?.id;

    const listed = await request("GET", "/api/v1/providers", undefined, auth);
    const listedProvider = (listed.body.items || []).find((p) => p.id === providerId);
    check("管理密钥已脱敏", listedProvider && /^\*+/.test(listedProvider.management_key || ""), `got=${listedProvider?.management_key}`);
    check("推理密钥已脱敏", listedProvider && /^\*+/.test(listedProvider.api_key || ""), `got=${listedProvider?.api_key}`);

    console.log("\n[3] 数据面：文生文");
    const chat = await request(
      "POST",
      "/v1/chat/completions",
      { model: "gpt-4o", messages: [{ role: "user", content: "ping" }] },
      { Authorization: "Bearer smoke-token" },
    );
    check("文生文返回 200", chat.status === 200, `status=${chat.status} ${chat.raw}`);
    check("响应含内容", JSON.stringify(chat.body || {}).includes("pong"), chat.raw);

    console.log("\n[4] 任务面：文生图");
    const image = await request(
      "POST",
      "/v1/images/generations",
      { model: "seedream-4.0", prompt: "一只在雨中的橘猫" },
      { Authorization: "Bearer smoke-token" },
    );
    check("生图返回 200", image.status === 200, `status=${image.status} ${image.raw}`);
    check("生图返回产物", Array.isArray(image.body?.data) && image.body.data.length === 1, image.raw);

    console.log("\n[5] 任务面：图生图");
    const edit = await request(
      "POST",
      "/v1/images/edits",
      { model: "seedream-4.0", prompt: "把猫变成狗", image: "http://127.0.0.1:1/base.png" },
      { Authorization: "Bearer smoke-token" },
    );
    check("图生图返回 200", edit.status === 200, `status=${edit.status} ${edit.raw}`);
    check("图生图返回产物", Array.isArray(edit.body?.data) && edit.body.data.length === 1, edit.raw);

    console.log("\n[6] 任务面：文生视频（异步）");
    const video = await request(
      "POST",
      "/v1/videos",
      { model: "kling-v2", prompt: "a cat" },
      { Authorization: "Bearer smoke-token" },
    );
    check("视频提交返回 202", video.status === 202, `status=${video.status} ${video.raw}`);
    check("视频返回任务号", typeof video.body?.id === "string" && video.body.id.length > 0, video.raw);
    const taskId = video.body?.id;

    console.log("\n[7] 管理面：账号池归一化");
    const accounts = await request("GET", `/api/v1/providers/${providerId}/resources/accounts`, undefined, auth);
    check("账号池可读", accounts.status === 200, `status=${accounts.status} ${accounts.raw}`);
    check("账号数量正确", (accounts.body?.accounts || []).length === 3, JSON.stringify(accounts.body).slice(0, 200));
    const states = (accounts.body?.accounts || []).map((a) => a.availability?.state);
    check("状态已归一", JSON.stringify(states) === JSON.stringify(["ready", "cooldown", "error"]), JSON.stringify(states));
    const cooldown = (accounts.body?.accounts || []).find((a) => a.availability?.state === "cooldown");
    check("冷却截止时间为绝对时间", typeof cooldown?.availability?.next_available_at === "string" && cooldown.availability.next_available_at.includes("T"), JSON.stringify(cooldown?.availability));
    check("动作声明已下发", Array.isArray(accounts.body?.actions) && accounts.body.actions.length === 1, JSON.stringify(accounts.body?.actions));

    console.log("\n[8] 管理面：执行动作");
    const action = await request(
      "POST",
      `/api/v1/providers/${providerId}/actions/reset-cooldown`,
      { resource_id: "accounts", entity_id: "a2", entity: { name: "bob@example.com" } },
      auth,
    );
    check("动作执行成功", action.status === 200 && action.body?.status === "success", `status=${action.status} ${action.raw}`);

    const audit = await request("GET", "/api/v1/management/actions", undefined, auth);
    check("动作已审计", (audit.body?.items || []).length === 1, audit.raw);

    console.log("\n[9] 工作台聚合");
    const workbench = await request("GET", "/api/v1/workbench", undefined, auth);
    check("工作台可读", workbench.status === 200, `status=${workbench.status}`);
    const channel = (workbench.body?.channels || [])[0];
    check("渠道卡片含账号统计", channel?.accounts?.ready === 1 && channel?.accounts?.cooldown === 1 && channel?.accounts?.error === 1, JSON.stringify(channel?.accounts));
    check("渠道卡片含生成能力", Array.isArray(channel?.media_kinds) && channel.media_kinds.length === 2, JSON.stringify(channel?.media_kinds));
    check("工作台含今日请求数", typeof workbench.body?.today_requests === "number", JSON.stringify(workbench.body?.today_requests));
    check("渠道卡片含资源列表", Array.isArray(channel?.resources) && channel.resources.length === 1, JSON.stringify(channel?.resources));
    check("资源列表含标题", channel?.resources?.[0]?.title === "账号池", JSON.stringify(channel?.resources?.[0]));
    check("工作台含告警数组", Array.isArray(workbench.body?.alerts), JSON.stringify(workbench.body?.alerts));

    console.log("\n[10] 生成任务列表与统计");
    const media = await request("GET", "/api/v1/media", undefined, auth);
    check("任务列表可读", media.status === 200, `status=${media.status}`);
    check("记录了三个任务", media.body?.total === 3, `total=${media.body?.total}`);
    const kinds = (media.body?.items || []).map((t) => t.kind).sort();
    check("任务类型齐全", JSON.stringify(kinds) === JSON.stringify(["image", "image", "video"]), JSON.stringify(kinds));

    const stats = await request("GET", "/api/v1/media/stats", undefined, auth);
    check("统计可读", stats.status === 200, `status=${stats.status}`);
    check("图片计数正确", stats.body?.images === 2, JSON.stringify(stats.body));

    const detail = await request("GET", `/api/v1/media/${taskId}`, undefined, auth);
    check("任务详情含状态变迁", Array.isArray(detail.body?.events) && detail.body.events.length >= 1, JSON.stringify(detail.body?.events));

    console.log("\n[11] 生成价格表");
    const mediaPrices = await request("GET", "/api/v1/media-prices", undefined, auth);
    check("生成价格表可读", mediaPrices.status === 200, `status=${mediaPrices.status}`);
    check("生成价格表非空", mediaPrices.body?.entries > 0, JSON.stringify(mediaPrices.body?.entries));
    check("生成价格表含版本日期", typeof mediaPrices.body?.as_of === "string" && mediaPrices.body.as_of.length > 0, JSON.stringify(mediaPrices.body?.as_of));
    check("生成价格表含条目", Object.keys(mediaPrices.body?.models || {}).length > 0, "");
    const known = Object.entries(mediaPrices.body?.models || {}).find(([key]) => key.includes("seedream"));
    check("生图模型有内置价格", known && known[1]?.per_item > 0, JSON.stringify(known));

    const savedMediaPrice = await request(
      "POST",
      "/api/v1/media-prices",
      { kind: "image", model: "smoke-image-model", rates: { per_item: 0.5 } },
      auth,
    );
    check("生成价格可改", savedMediaPrice.status === 200 && savedMediaPrice.body?.status === "success", `status=${savedMediaPrice.status} ${savedMediaPrice.raw}`);

    console.log("\n[12] 控制台静态资源");
    const index = await request("GET", "/", undefined, auth);
    check("控制台首页可访问", index.status === 200 && String(index.raw).includes("<div id=\"root\""), `status=${index.status}`);
    const unknown = await request("GET", "/api/v1/does-not-exist", undefined, auth);
    check("未知 API 返回 404", unknown.status === 404, `status=${unknown.status}`);
  } finally {
    server.kill("SIGTERM");
    upstream.kill("SIGTERM");
    // Wait for the port to come back: a gateway that is still shutting down
    // holds it, and the next run would then talk to it instead of its own.
    await waitForPortFree(port);
  }

  console.log("\n" + "=".repeat(50));
  if (failures.length === 0) {
    console.log("冒烟测试全部通过");
    fs.rmSync(workDir, { recursive: true, force: true });
    process.exit(0);
  }
  console.log(`失败 ${failures.length} 项: ${failures.join(", ")}`);
  console.log(`工作目录保留在 ${workDir}`);
  process.exit(1);
})();
