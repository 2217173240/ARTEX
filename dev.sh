#!/usr/bin/env bash
# 开发模式：后端(:8787) + 流量代理(:8788) 与 前端 next dev(:3000) 一起跑。
# 前端 /api 反代到后端；Ctrl-C 一并退出。
#
# 单二进制（前端内嵌）方式见 README「单二进制」一节，不走这个脚本。
set -euo pipefail
cd "$(dirname "$0")"

# 退出时结束本进程组内的所有子进程（后端 + 前端）。
# 先屏蔽 TERM/INT 再 kill 0，避免向自身广播信号引发递归 trap 崩溃。
cleanup() { trap '' TERM INT; kill 0 2>/dev/null || true; }
trap cleanup EXIT
trap 'exit 130' INT TERM

# 后端（普通 go run，不内嵌前端）；并发 work agent 数在「系统设置」里配置。
go run ./cmd/artex -addr :8787 -proxy 127.0.0.1:8788 &
backend=$!

# 前端热更新（Vite/Next dev server，/api 反代到 :8787）。
( cd web && npm run dev ) &
frontend=$!

echo "[dev] 后端 :8787 / 代理 :8788 / 前端 http://localhost:3000  (Ctrl-C 退出)"
# 兼容 macOS Bash 3.2：任一子进程退出即传播退出码并停掉栈。
status=0
while kill -0 "$backend" 2>/dev/null && kill -0 "$frontend" 2>/dev/null; do
  sleep 0.2
done
if ! kill -0 "$backend" 2>/dev/null; then
  wait "$backend" || status=$?
elif ! kill -0 "$frontend" 2>/dev/null; then
  wait "$frontend" || status=$?
fi
echo "[dev] 子进程已退出（status $status），停止服务栈"
exit "$status"
