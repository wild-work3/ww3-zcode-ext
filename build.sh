#!/usr/bin/env bash
# zcode-ext 独立构建脚本：不依赖工作区根脚本，克隆本仓后 `bash build.sh` 即可产出二进制。
# 产物：本仓 dist/zcode-ext[.exe]
# 用法：bash build.sh [--target os/arch] [--clean] [--debug] [--zip]
#   --target 交叉编译目标（windows|linux|darwin / amd64|arm64），缺省 = 本机
#   --clean  只清本仓 dist/ 里的产物（不动运行数据目录）
#   --debug  保留符号表/DWARF 与本机路径，便于本地排障
#   --zip    额外产出发版资产 dist/<id>-<version>-<os>-<arch>[.exe] + .sha256（裸二进制）
#
# 文件名带平台后缀是强制约定：同一版本号要为 6 个平台各发一个文件，
# 注册文件的 versions[].file 靠它区分。单一可执行文件在各平台的形态：
#   Windows  <stem>.exe   PE/COFF
#   Linux    <stem>       ELF，无扩展名
#   macOS    <stem>       Mach-O，无扩展名
set -euo pipefail
SELF="$(cd "$(dirname "$0")" && pwd)/$(basename "$0")"   # --help 里读自己：cd 之后 $0 的相对路径就失效了
cd "$(dirname "$0")"

STEM="zcode-ext"              # 可执行文件词干；Windows 追加 .exe，其余平台无扩展名
PKG="."
OUT="$PWD/dist"
BUILD_FLAGS=(-trimpath "-ldflags=-s -w")   # -trimpath 见 README：不把本机路径烧进公开产物
DO_ZIP=0
TARGET=""                  # 空 = 本机

while [ $# -gt 0 ]; do
  case "$1" in
    --target)   [ $# -ge 2 ] || { echo "--target 需要 os/arch" >&2; exit 2; }; TARGET="$2"; shift 2 ;;
    --target=*) TARGET="${1#--target=}"; shift ;;
    --clean)
      # dist/ 是纯构建产物目录：清掉里面所有文件（不碰 .data/ 这类子目录）
      for f in "$OUT"/*; do
        [ -f "$f" ] || continue
        rm -f "$f" 2>/dev/null || echo "[clean] 进程占用，跳过：$(basename "$f")"
      done
      shift ;;
    --debug) BUILD_FLAGS=(); shift ;;
    --zip)   DO_ZIP=1; shift ;;
    -h|--help) sed -n '2,17p' "$SELF"; exit 0 ;;
    *) echo "未知参数: $1（可用 --target / --clean / --debug / --zip）" >&2; exit 2 ;;
  esac
done

# 目标平台：显式 --target 优先，否则取 go 的本机默认值
if [ -n "$TARGET" ]; then
  GOOS_T="${TARGET%%/*}"; GOARCH_T="${TARGET##*/}"
else
  GOOS_T=$(go env GOOS); GOARCH_T=$(go env GOARCH)
fi
case "$GOOS_T/$GOARCH_T" in
  */*) ;;
  *) echo "--target 格式应为 os/arch（如 linux/arm64）" >&2; exit 2 ;;
esac

EXE="$STEM"
[ "$GOOS_T" = "windows" ] && EXE="$STEM.exe"

mkdir -p "$OUT"
echo "[build] zcode-ext -> dist/$EXE  target=$GOOS_T/$GOARCH_T  flags=${BUILD_FLAGS[*]:-none}"
CGO_ENABLED=0 GOOS="$GOOS_T" GOARCH="$GOARCH_T" go build "${BUILD_FLAGS[@]}" -o "$OUT/$EXE" "$PKG"

# manifest 由刚产出的二进制自己吐：保证包内清单与二进制同源，不手抄、不在仓里另存一份。
# 交叉编译时目标二进制在本机跑不起来，另建一个本机 helper 出清单——manifest 是纯 JSON
# 描述（不含平台信息），谁吐都等价。
if [ "$DO_ZIP" = 1 ]; then
  HOST_OS=$(go env GOOS); HOST_ARCH=$(go env GOARCH)
  MF_BIN="$OUT/$EXE"
  CLEAN_MF=0
  if [ "$GOOS_T" != "$HOST_OS" ] || [ "$GOARCH_T" != "$HOST_ARCH" ]; then
    MF_BIN="$OUT/.mf-helper"
    [ "$HOST_OS" = "windows" ] && MF_BIN="$MF_BIN.exe"
    go build "${BUILD_FLAGS[@]}" -o "$MF_BIN" "$PKG"
    CLEAN_MF=1
  fi
  # 临时数据根：插件 `--data` 缺省是 exe 所在目录，不掺 WW3_DATA 会把 logs/ 落在 dist/ 里
  WW3_DATA="$OUT/.data" "$MF_BIN" manifest --out "$OUT/manifest.json"
  rm -rf "$OUT/.data"
  [ "$CLEAN_MF" = 1 ] && rm -f "$MF_BIN"
  id=$(sed -n 's/.*"id":[[:space:]]*"\([^"]*\)".*/\1/p' "$OUT/manifest.json" | head -1)
  ver=$(sed -n 's/.*"version":[[:space:]]*"\([^"]*\)".*/\1/p' "$OUT/manifest.json" | head -1)
  if [ -z "$id" ] || [ -z "$ver" ]; then
    echo "[pkg] manifest 缺 id/version" >&2; exit 1
  fi
  # 发版资产 = **裸二进制**，文件名带平台后缀（同名会互相覆盖，装错平台要到运行时才炸）。
  # 不再打 zip：安装树本身没有 manifest.json，包内只剩一个可执行文件，打包只是多一层解压。
  pkgname="$id-$ver-$GOOS_T-$GOARCH_T"
  [ "$GOOS_T" = "windows" ] && pkgname="$pkgname.exe"
  cp -f "$OUT/$EXE" "$OUT/$pkgname"
  chmod 0755 "$OUT/$pkgname" 2>/dev/null || true   # Windows 忽略，Linux/macOS 必须可执行
  if command -v sha256sum >/dev/null; then
    ( cd "$OUT" && sha256sum "$pkgname" | tee "$pkgname.sha256" )
  elif command -v shasum >/dev/null; then
    # macOS 自带 shasum，没有 sha256sum
    ( cd "$OUT" && shasum -a 256 "$pkgname" | tee "$pkgname.sha256" )
  fi
  # 发布资产必须带可执行位：CI 在 Linux runner 上交叉编 darwin/linux 包，权限位由本脚本决定，
  # 漏补就是一个「装得上但 spawn 不起来」的废包。
  # 只在**宿主是真 Unix** 时断言：Windows 的 NTFS 没有 POSIX x 位，MSYS 的 chmod 对无扩展名
  # 文件不生效（本地实测 644），在那里断言会得到必假的失败。
  if [ "${HOST_OS}" != "windows" ] && [ "$GOOS_T" != "windows" ] && [ ! -x "$OUT/$pkgname" ]; then
    echo "[pkg] $pkgname 缺少可执行位（chmod 没生效？）" >&2; exit 1
  fi
  echo "[pkg] dist/$pkgname"
fi

ls -l "$OUT" | awk 'NR>1 && ($NF ~ /[.](exe|sha256)$/ || $NF !~ /[.]/) {printf "  %-40s %8.2f MB\n", $NF, $5/1048576}'
