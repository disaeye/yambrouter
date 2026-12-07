// 验证异步视频任务在进程重启后仍被跟踪，并最终落到成功终态。
const http = require("http");
const fs = require("fs");
const os = require("os");
const path = require("path");
const { spawn } = require("child_process");

const here = __dirname;
const workDir = fs.mkdtempSync(path.join(os.tmpdir(), "yamb-restart-"));
const binary = process.argv[2] || path.join(here, "..", "..", "bin", "yambrouter");
const pluginDir = path.join(workDir, "plugins");
const dbPath = path.join(workDir, "restart.db");
const { freePort, waitForPortFree } = require("./net");

// The port comes from the system, so a leftover gateway from an earlier run
// cannot hold it and make this segment talk to the wrong server.
let port = 0;
// The admin token differs on every run: a request carrying it is answered
// only by this run's gateway, so the readiness probe cannot be fooled by a
// leftover process.
const adminToken = `restart-${require("crypto").randomBytes(8).toString("hex")}`;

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

async function waitForReady(token, timeoutMs = 15000) {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    try {
      // The probe carries this run's own token, so only this run's gateway
      // answers it. A leftover process from an earlier run would reject it.
      const res = await request("GET", "/api/v1/drivers", undefined, {
        "X-Admin-Token": token,
      });
      if (res.status === 200) return true;
    } catch {
      // 还没起来
    }
    await new Promise((r) => setTimeout(r, 100));
  }
  return false;
}

/**
 * startServer starts the gateway and waits until it serves.
 *
 * The banner in the log is printed before the listener binds, so it cannot be
 * used as the readiness signal. The token-authenticated probe is what proves
 * that the process answering is this run's gateway.
 */
async function startServer() {
  const server = spawn(binary, ["-config", path.join(workDir, "restart-config.json")], {
    stdio: ["ignore", "pipe", "pipe"],
  });
  let log = "";
  let exited = false;
  server.on("exit", () => {
    exited = true;
  });
  server.stdout.on("data", (c) => {
    log += c.toString();
  });
  server.stderr.on("data", (c) => {
    log += c.toString();
  });
  let ready = await waitForReady(adminToken);
  if (exited || !ready) {
    return { server, ready: false, log: () => log };
  }
  return { server, ready: true, log: () => log };
}

(async () => {
  fs.mkdirSync(pluginDir, { recursive: true });
  port = await freePort();

  const upstreamLogPath = path.join(workDir, "upstream.log");
  fs.writeFileSync(upstreamLogPath, "");
  const upstream = spawn(process.execPath, [path.join(here, "restart-upstream.js"), upstreamLogPath], {
    stdio: ["ignore", "pipe", "pipe"],
  });
  let upstreamPort = 0;
  let ready = false;
  let upstreamLog = "";
  upstream.stdout.on("data", (chunk) => {
    upstreamLog += chunk.toString();
    const match = chunk.toString().match(/UPSTREAM_PORT=(\d+)/);
    if (match) {
      upstreamPort = Number(match[1]);
      ready = true;
    }
  });
  upstream.stderr.on("data", (chunk) => {
    upstreamLog += chunk.toString();
  });
  for (let i = 0; i < 100 && !ready; i++) {
    await new Promise((r) => setTimeout(r, 100));
  }
  if (!ready) {
    console.log("FAIL: 上游未能启动");
    process.exit(1);
  }

  const plugin = {
    driver: "restart_test",
    display_name: "Restart 渠道",
    category: "selfhosted",
    default_protocol: "openai.chat",
    default_base_url: `http://127.0.0.1:${upstreamPort}`,
    default_endpoints: ["openai.chat"],
    auth: { scheme: "bearer" },
    media: {
      kinds: ["video"],
      video: {
        mode: "async", path: "/v1/videos", task_id: "data.task_id",
        poll: { path: "/v1/videos/{task_id}", status: "data.status", status_map: { succeeded: ["completed"] }, artifacts: "data.videos[*].url" },
      },
    },
  };
  fs.writeFileSync(path.join(pluginDir, "restart_test.json"), JSON.stringify(plugin, null, 2));

  // 配置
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
  fs.writeFileSync(path.join(workDir, "restart-config.json"), JSON.stringify(config, null, 2));

  const auth = { "X-Admin-Token": adminToken };
  let firstLog = "";
  // Declared out here so the finally block can stop the gateway: leaving it
  // behind holds the port, and the next run would talk to it instead of its
  // own server.
  let running = null;

  try {
    console.log("\n[1] 首次启动：建渠道");
    running = await startServer();
    if (!running.ready) {
      console.log("FAIL: 首次启动失败\n" + running.log());
      process.exit(1);
    }
    const saved = await request(
      "POST",
      "/api/v1/providers",
      {
        name: "Restart 渠道",
        base_url: `http://127.0.0.1:${upstreamPort}`,
        driver: "restart_test",
        protocol: "openai",
        api_key: "sk",
        priority: 1, weight: 10, status: "active", models_supported: "*",
      },
      auth,
    );
    check("渠道创建成功", saved.status === 200, saved.raw);

    console.log("\n[2] 提交异步视频任务");
    const video = await request(
      "POST",
      "/v1/videos",
      { model: "kling-v2", prompt: "a cat" },
      { Authorization: "Bearer smoke-token" },
    );
    check("视频提交返回 202", video.status === 202, `status=${video.status} ${video.raw}`);
    const taskId = video.body?.id;
    check("返回任务号", !!taskId, video.raw);

    // 任务此刻仍在 running：上游前两次轮询都返回处理中
    const before = await request("GET", `/api/v1/media/${taskId}`, undefined, auth);
    check("任务处于运行态", before.body?.task?.state === "running", JSON.stringify(before.body?.task?.state));

    console.log("\n[3] 杀掉进程，模拟崩溃");
    firstLog = running.log();
    running.server.kill("SIGKILL");
    await new Promise((r) => setTimeout(r, 800));

    console.log("\n[4] 重启：任务应被继续跟踪");
    running = await startServer();
    if (!running.ready) {
      console.log("FAIL: 重启失败\n" + running.log());
      process.exit(1);
    }
    const restored = await request("GET", `/api/v1/media/${taskId}`, undefined, auth);
    check("任务在重启后仍存在", restored.status === 200, `status=${restored.status}`);
    check("上游绑定未丢失", restored.body?.task?.upstream?.task_id === "task-1", JSON.stringify(restored.body?.task?.upstream));

    // 等待调度器轮询到成功。退避序列是 5s→10s→20s，因此要给足窗口。
    let final = null;
    for (let i = 0; i < 120; i++) {
      await new Promise((r) => setTimeout(r, 500));
      const res = await request("GET", `/api/v1/media/${taskId}`, undefined, auth);
      final = res.body?.task;
      if (final && final.state === "succeeded") break;
    }
    check("重启后任务最终成功", final?.state === "succeeded", `state=${final?.state}`);
    check("产物已记录", Array.isArray(final?.artifacts) && final.artifacts.length === 1, JSON.stringify(final?.artifacts));
    check("进度到 100", final?.progress === 100, `progress=${final?.progress}`);

    const events = await request("GET", `/api/v1/media/${taskId}`, undefined, auth);
    const states = (events.body?.events || []).map((e) => e.to);
    check("状态变迁完整记录", states.includes("running") && states.includes("succeeded"), JSON.stringify(states));
    console.log("\n--- 上游日志 ---");
    console.log(fs.readFileSync(upstreamLogPath, "utf8"));
    console.log("--- 网关日志（首次）---");
    console.log(firstLog);
    console.log("--- 网关日志（重启后）---");
    console.log(running.log());
  } finally {
    if (running && running.server) running.server.kill("SIGTERM");
    upstream.kill("SIGTERM");
    await waitForPortFree(port);
  }

  console.log("\n" + "=".repeat(50));
  if (failures.length === 0) {
    console.log("重启恢复测试全部通过");
    fs.rmSync(workDir, { recursive: true, force: true });
    process.exit(0);
  }
  console.log(`失败 ${failures.length} 项: ${failures.join(", ")}`);
  console.log(`工作目录保留在 ${workDir}`);
  process.exit(1);
})();
