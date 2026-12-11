#!/usr/bin/env bash
# 反向网络共享构建脚本。
#
#   ./build.sh desktop            编译电脑端桌面应用（产物 dist/rvt）
#   ./build.sh device             编译设备端独立程序（产物 dist/rvtdev-<abi>）
#   ./build.sh ui                 构建前端界面并同步到 internal/assets/dist
#   ./build.sh all                全部
#   OBFUSCATE=1 ./build.sh all    使用 garble 进行代码与字符串混淆构建
set -euo pipefail

ROOT="$(cd "$(dirname "$0")" && pwd)"
cd "$ROOT"

OUT="$ROOT/dist"
UI_DIST="$ROOT/internal/assets/dist"

die() { echo "错误: $*" >&2; exit 1; }
need() { command -v "$1" >/dev/null 2>&1 || die "找不到 $1，请先安装并加入 PATH"; }

# Windows 上常见的 Go 安装位置不在 PATH 里（zip 安装、用户级 sdk 目录）。
# 找不到 go 时挨个探一遍，找到就加进 PATH。
if ! command -v go >/dev/null 2>&1; then
  for cand in \
    "${HOME:-}/bin/gosdk/go/bin" \
    "${LOCALAPPDATA:-}/Programs/Go/bin" \
    "/c/Go/bin" \
    "/usr/local/go/bin" \
    "/usr/lib/go/bin"
  do
    if [ -x "$cand/go" ] || [ -x "$cand/go.exe" ]; then
      export PATH="$cand:$PATH"
      break
    fi
  done
fi

exe_suffix() {
  # 用 GOHOSTOS 而不是 GOOS：GOOS 会被 build_device 导出的 android 污染。
  case "$(go env GOHOSTOS)" in
    windows) echo ".exe" ;;
    *) echo "" ;;
  esac
}

# ndk_cc 定位 Android NDK 里针对指定架构的交叉编译器，找不到时返回空串。
#   arm   -> armeabi-v7a (armv7a-linux-androideabi21-clang)
#   amd64 -> x86_64 (x86_64-linux-android21-clang)
ndk_cc() {
  local arch="$1"
  local sdk="${ANDROID_HOME:-${ANDROID_SDK_ROOT:-$HOME/Android/Sdk}}"
  local name
  case "$arch" in
    arm)   name="armv7a-linux-androideabi21-clang" ;;
    amd64) name="x86_64-linux-android21-clang" ;;
    *)     return 0 ;;
  esac

  local candidate
  for candidate in \
    "$sdk"/ndk/*/toolchains/llvm/prebuilt/*/bin/"$name" \
    "$HOME"/android-sdk/ndk/*/toolchains/llvm/prebuilt/*/bin/"$name" \
    /c/Users/*/bin/android-sdk/ndk/*/toolchains/llvm/prebuilt/*/bin/"$name"; do
    if [ -x "$candidate" ]; then
      # 转换成 Windows 路径，Go 的 CC 需要能直接执行的路径。
      printf '%s' "$(printf '%s' "$candidate" | sed 's|^/c/|C:/|')"
      return 0
    fi
  done
  return 0
}

# build_ui 构建前端并同步到 embed 目录。
build_ui() {
  need node
  need npm
  echo "==> 构建前端界面"
  (cd "$ROOT/web" && npm install --no-audit --no-fund && npm run build)
  rm -rf "$UI_DIST"
  mkdir -p "$UI_DIST"
  cp -r "$ROOT/web/dist/." "$UI_DIST/"
  echo "    完成: $UI_DIST"
}

# go_build 统一封装普通构建与 garble 混淆构建。
go_build() {
  local ldflags="$1 -buildid="
  local out="$2"
  local pkg="$3"
  if [ "${OBFUSCATE:-0}" = "1" ]; then
    need garble
    echo "    [混淆] garble -literals -tiny -seed=random -> $out"
    garble -literals -tiny -seed=random build -trimpath -ldflags "$ldflags" -o "$out" "$pkg"
  else
    go build -trimpath -ldflags "$ldflags" -o "$out" "$pkg"
  fi
}

# build_desktop 编译电脑端桌面应用。
build_desktop() {
  need go
  mkdir -p "$OUT"
  echo "==> 编译电脑端桌面应用"
  # build_device 会导出 GOOS=android。同一 shell 里先跑 device 再跑 desktop 时，
  # 残留的 GOOS 会把桌面程序编成 Android 二进制。这里显式复位。
  unset GOOS GOARCH CC
  # Windows 上用 GUI 子系统编译，双击运行时不会弹出黑色控制台窗口。
  local ldflags="-s -w"
  if [ "$(go env GOHOSTOS)" = "windows" ]; then
    ldflags="$ldflags -H=windowsgui"
  fi
  CGO_ENABLED=0 go_build "$ldflags" "$OUT/rvt$(exe_suffix)" ./cmd/rvt
  echo "    完成: $OUT/rvt$(exe_suffix)"
}

# build_device 编译设备端独立程序（root 全隧道模式用）。
build_device() {
  need go
  mkdir -p "$OUT"
  echo "==> 编译设备端独立程序"
  # arm64 可以纯 Go 静态编译；arm 与 amd64 需要 Android NDK 的交叉工具链。
  for arch in arm64 arm amd64; do
    echo "    -> android/$arch"
    if [ "$arch" = "arm64" ]; then
      CGO_ENABLED=0 GOOS=android GOARCH="$arch" \
        go_build "-s -w" "$OUT/rvtdev-$arch" ./cmd/rvtdev
    else
      cc_bin="$(ndk_cc "$arch")"
      [ -n "$cc_bin" ] || {
        echo "    跳过 $arch：未找到 Android NDK 交叉编译器（$arch 需要 NDK 才能链接）" >&2
        continue
      }
      CGO_ENABLED=1 GOOS=android GOARCH="$arch" CC="$cc_bin" \
        go_build "-s -w" "$OUT/rvtdev-$arch" ./cmd/rvtdev
    fi
  done
  echo "    完成: $OUT/rvtdev-*"
}

case "${1:-all}" in
  desktop) build_desktop ;;
  device)  build_device ;;
  ui)      build_ui ;;
  all)     build_ui; build_desktop; build_device ;;
  *)       echo "用法: $0 [desktop|device|ui|all]"; exit 2 ;;
esac
