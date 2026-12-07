#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/.."

echo "==> 重启 YamBRouter 进程..."
pkill -f "bin/yambrouter" || true
sleep 1

nohup ./bin/yambrouter -config ./config.json >/tmp/yambrouter.log 2>&1 &

for i in {1..30}; do
  if curl -sf http://localhost:8899/healthz >/dev/null 2>&1; then
    echo "✓ 服务启动成功 (pid $(pgrep -f 'bin/yambrouter' | head -1))"
    exit 0
  fi
  sleep 0.2
done

echo "✗ 启动超时，查看日志:"
tail -n 20 /tmp/yambrouter.log
exit 1
