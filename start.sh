#!/usr/bin/env bash
# 反向网络共享一键启动（Linux / macOS）。
#
#   ./start.sh            启动桌面应用
#   ./start.sh -addr ...  指定界面端口
#   ./start.sh build      构建桌面应用、设备端程序与前端界面
set -uo pipefail

ROOT="$(cd "$(dirname "$0")" && pwd)"
cd "$ROOT"

EXE="$ROOT/dist/rvt"

case "${1:-}" in
  help|-h|--help)
    cat <<'EOF'

  ./start.sh                    启动桌面应用
  ./start.sh -addr 127.0.0.1:8787   指定界面端口
  ./start.sh -no-window         只启动后端，用浏览器打开界面
  ./start.sh build              构建桌面应用、设备端程序与前端界面

  其他参数原样传给 rvt。
EOF
    exit 0
    ;;
  build)
    exec "$ROOT/build.sh" all
    ;;
esac

if [ ! -x "$EXE" ]; then
  echo "[1/2] 未找到 $EXE，正在编译..."
  command -v go >/dev/null 2>&1 || {
    echo "错误: 需要 Go 1.27+ 才能自动编译；或放置已编译好的 dist/rvt" >&2
    exit 1
  }
  mkdir -p dist
  go build -trimpath -ldflags "-s -w" -o "$EXE" ./cmd/rvt || exit 1
  echo "      完成。"
fi

echo "[2/2] 启动反向网络共享..."
exec "$EXE" "$@"
