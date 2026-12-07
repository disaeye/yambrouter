const http = require("http");

// 一次真实调用，记录方法、路径与请求体，供断言使用。
const calls = [];
const upstream = http.createServer((req, res) => {
  let body = "";
  req.on("data", (chunk) => {
    body += chunk;
  });
  req.on("end", () => {
    calls.push({ method: req.method, path: req.url, body });
    const send = (payload) => {
      res.writeHead(200, { "Content-Type": "application/json" });
      res.end(JSON.stringify(payload));
    };
    if (req.url === "/v1/chat/completions") {
      send({
        id: "c1", object: "chat.completion", created: 1700000000, model: "gpt-4o",
        choices: [{ index: 0, message: { role: "assistant", content: "pong" }, finish_reason: "stop" }],
        usage: { prompt_tokens: 3, completion_tokens: 1, total_tokens: 4 },
      });
      return;
    }
    if (req.url === "/v1/images/generations") {
      send({ data: [{ url: `http://127.0.0.1:${upstream.address().port}/artifact.png` }] });
      return;
    }
    if (req.url === "/v1/images/edits") {
      send({ data: [{ url: `http://127.0.0.1:${upstream.address().port}/artifact.png` }] });
      return;
    }
    if (req.url === "/v1/videos" && req.method === "POST") {
      send({ data: { task_id: "task-1" } });
      return;
    }
    if (req.url.startsWith("/v1/videos/")) {
      send({ data: { status: "completed", videos: [{ url: `http://127.0.0.1:${upstream.address().port}/artifact.mp4` }] } });
      return;
    }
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
    if (req.url === "/v0/management/reset-quota") {
      send({ status: "ok" });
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
});

upstream.listen(0, "127.0.0.1", () => {
  console.log(`UPSTREAM_PORT=${upstream.address().port}`);
  console.log("READY");
});

process.on("SIGTERM", () => {
  console.log("CALLS=" + JSON.stringify(calls));
  upstream.close();
  process.exit(0);
});
