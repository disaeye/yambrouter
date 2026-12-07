// 重启恢复测试的上游：前两次轮询返回处理中，之后返回完成。
const http = require("http");
const fs = require("fs");
const logPath = process.argv[2] || "/tmp/upstream.log";

function log(line) {
  fs.appendFileSync(logPath, line + "\n");
  console.log(line);
}

// 重启恢复测试的上游：前两次轮询返回处理中，之后返回完成。
let pollCount = 0;
let port = 0;

const upstream = http.createServer((req, res) => {
  const send = (payload) => {
    res.writeHead(200, { "Content-Type": "application/json" });
    res.end(JSON.stringify(payload));
  };
  log(`REQ ${req.method} ${req.url} at ${Date.now()}`);
  if (req.url === "/v1/videos" && req.method === "POST") {
    send({ data: { task_id: "task-1" } });
    return;
  }
  if (req.url.startsWith("/v1/videos/")) {
    pollCount += 1;
    log(`POLL ${pollCount}`);
    if (pollCount <= 1) {
      log(`POLL ${pollCount} -> processing`);
      send({ data: { status: "processing", progress: 30 } });
      return;
    }
    log(`POLL ${pollCount} -> completed`);
    send({
      data: {
        status: "completed",
        videos: [{ url: `http://127.0.0.1:${port}/artifact.mp4` }],
      },
    });
    return;
  }
  res.writeHead(404, { "Content-Type": "application/json" });
  res.end(JSON.stringify({ error: "not found" }));
});

upstream.listen(0, "127.0.0.1", () => {
  port = upstream.address().port;
  console.log(`UPSTREAM_PORT=${port}`);
  console.log("READY");
});
