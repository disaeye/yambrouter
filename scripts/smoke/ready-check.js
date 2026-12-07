// 验证就绪检查不会被残留进程骗过。
//
// 场景：端口被另一个进程占着，它对任何请求都答 200。网关因此绑不上端口，
// 但 /healthz 的探测会得到 200。
//
// 只靠探测就绪的套件会在这里报通过——被测进程根本没服务过。
//
// 现在的规则是：探测带上本次运行独有的管理员令牌。残留进程的令牌不同，
// 因此会拒绝这个请求，套件如实报失败。
const http = require("http");
const fs = require("fs");
const os = require("os");
const path = require("path");
const { spawn } = require("child_process");
const { freePort } = require("./net");

const here = __dirname;
const root = path.join(here, "..", "..");
const binary = process.argv[2] || path.join(root, "bin", "yambrouter");
const workDir = fs.mkdtempSync(path.join(os.tmpdir(), "yamb-stale-"));

const failures = [];
function check(name, condition, detail) {
  if (condition) {
    console.log(`  PASS ${name}`);
  } else {
    failures.push(name);
    console.log(`  FAIL ${name} :: ${detail}`);
  }
}

function get(port, urlPath, token) {
  return new Promise((resolve) => {
    const req = http.request(
      {
        host: "127.0.0.1",
        port,
        path: urlPath,
        method: "GET",
        headers: token ? { "X-Admin-Token": token } : {},
      },
      (res) => {
        res.resume();
        resolve(res.statusCode);
      },
    );
    req.on("error", () => resolve(0));
    req.end();
  });
}

(async () => {
  const port = await freePort();
  const adminToken = `stale-${require("crypto").randomBytes(8).toString("hex")}`;

  // A leftover gateway holds the port. It answers the health probe and
  // rejects admin tokens it does not know, just like the real one.
  const stale = http.createServer((req, res) => {
    if (req.url === "/healthz") {
      res.writeHead(200, { "Content-Type": "application/json" });
      res.end(JSON.stringify({ status: "ok" }));
      return;
    }
    if (!req.headers["x-admin-token"]) {
      res.writeHead(401, { "Content-Type": "application/json" });
      res.end(JSON.stringify({ error: "admin token required" }));
      return;
    }
    res.writeHead(401, { "Content-Type": "application/json" });
    res.end(JSON.stringify({ error: "invalid admin token" }));
  });
  await new Promise((resolve) => stale.listen(port, "127.0.0.1", resolve));

  const config = {
    port,
    db_path: path.join(workDir, "stale.db"),
    plugin_dir: path.join(workDir, "plugins"),
    default_model: "gpt-4o",
    admin_tokens: [
      {
        name: "a",
        hash: require("crypto").createHash("sha256").update(adminToken).digest("hex"),
        scope: "admin",
      },
    ],
  };
  fs.mkdirSync(path.join(workDir, "plugins"), { recursive: true });
  const configPath = path.join(workDir, "config.json");
  fs.writeFileSync(configPath, JSON.stringify(config, null, 2));

  const server = spawn(binary, ["-config", configPath], {
    stdio: ["ignore", "pipe", "pipe"],
  });
  let log = "";
  server.stdout.on("data", (c) => {
    log += c.toString();
  });
  server.stderr.on("data", (c) => {
    log += c.toString();
  });

  // The plain probe succeeds against the stale server: this is the trap.
  const probed = await get(port, "/healthz");
  check("不带令牌的探测被残留进程应答", probed === 200, `status=${probed}`);

  await new Promise((r) => setTimeout(r, 1500));

  // The gateway could not bind, so it never started serving.
  check("网关没有绑定该端口", log.includes("address already in use"), log.slice(0, 300));

  // The token-carrying probe is rejected: the stale server does not know this
  // run's token, so the readiness rule says "not ready".
  const withToken = await get(port, "/api/v1/drivers", adminToken);
  check("带本次令牌的探测不被应答", withToken !== 200, `status=${withToken}`);
  check("就绪判定因此为否", !(probed === 200 && withToken === 200), `probed=${probed} withToken=${withToken}`);

  server.kill("SIGTERM");
  stale.close();
  await new Promise((r) => setTimeout(r, 300));
  fs.rmSync(workDir, { recursive: true, force: true });

  console.log(`\n${"=".repeat(50)}`);
  if (failures.length === 0) {
    console.log("就绪检查验证全部通过");
    process.exit(0);
  }
  console.log(`失败 ${failures.length} 项: ${failures.join(", ")}`);
  process.exit(1);
})();
