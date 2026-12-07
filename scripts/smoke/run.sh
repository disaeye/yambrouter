#!/bin/sh
# 冒烟测试：真实二进制 + 真实 HTTP，覆盖三个平面与工作台接口。
#
# 与单元测试不同，这里跑的是编译出来的二进制、走真实端口、面对真实上游，
# 因此能发现只有进程级别才会暴露的问题（启动顺序、路由注册、静态资源、插件加载）。
set -e

root=$(cd "$(dirname "$0")/../.." && pwd)
binary=${1:-$root/bin/yambrouter}

if [ ! -x "$binary" ]; then
  echo "找不到可执行文件: $binary" >&2
  echo "先运行 make build" >&2
  exit 1
fi

echo "=== 冒烟测试（$binary）==="
node "$root/scripts/smoke/smoke.js" "$binary"

echo ""
echo "=== 就绪检查验证（$binary）==="
node "$root/scripts/smoke/ready-check.js" "$binary"

echo ""
echo "=== 重启恢复测试（$binary）==="
node "$root/scripts/smoke/restart.js" "$binary"

echo ""
echo "=== 独立核对（$binary）==="
node "$root/scripts/smoke/audit-check.js" "$binary"

echo ""
echo "=== 控制台验证（$binary）==="
if command -v agent-browser >/dev/null 2>&1; then
  node "$root/scripts/smoke/ui-check.js" "$binary"
else
  echo "跳过：找不到 agent-browser"
fi
