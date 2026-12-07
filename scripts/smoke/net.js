// 进程级测试的共享工具。
const http = require("http");

/**
 * freePort asks the system for an unused port.
 *
 * A fixed port is a trap: a leftover gateway from an earlier run still holds
 * it, the new one cannot bind, and the readiness probe then talks to the
 * stale process while the browser refuses the connection. Worse, the suite
 * reports PASS even though the process under test never served a request.
 */
function freePort() {
  return new Promise((resolve, reject) => {
    const probe = http.createServer();
    probe.on("error", reject);
    probe.listen(0, "127.0.0.1", () => {
      const port = probe.address().port;
      probe.close(() => resolve(port));
    });
  });
}

/**
 * portIsFree reports whether nothing is listening on the port.
 *
 * The suites wait for this before declaring success, so a leftover process
 * from an earlier run cannot make a segment pass against the wrong server.
 */
function portIsFree(port) {
  return new Promise((resolve) => {
    const probe = http.createServer();
    probe.once("error", () => resolve(false));
    probe.once("listening", () => probe.close(() => resolve(true)));
    probe.listen(port, "127.0.0.1");
  });
}

/**
 * waitForPortFree waits until the port is released.
 *
 * A process that is still shutting down keeps the port for a moment; exiting
 * before it does makes the next run fail with an error that says nothing
 * about the real cause.
 */
async function waitForPortFree(port, timeoutMs = 8000) {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    if (await portIsFree(port)) return true;
    await new Promise((r) => setTimeout(r, 200));
  }
  return false;
}

module.exports = { freePort, portIsFree, waitForPortFree };
