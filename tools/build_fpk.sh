#!/bin/bash
# 一键构建日志中心 fpk
#   构建仓库：NAS /vol1/1000/构建仓库/fnlogs（源码 / 编译 / 打包 / 签名 / 产物都在这里）
#   1) 同步源码到构建仓库
#   2) 在 NAS 上编译 linux/amd64 + linux/arm64（纯 Go，无需 CGO）
#   3) 用编译出的二进制补齐打包目录
#   4) 在 Linux 侧 /usr/local/bin/fnpack build（带开发者证书签名）
#   5) 产物落构建仓库 dist/，再回填本地 dist/fnlogs_<ver>_all.fpk
set -e
# 敏感信息不入库：NAS 地址、SSH 密码、主机指纹通过环境变量提供
HOST="${FNLOGS_NAS_HOST:?请先设置 FNLOGS_NAS_HOST（NAS 地址）}"
USER="${FNLOGS_NAS_USER:-admin}"
PW="${FNLOGS_NAS_PW:?请先设置 FNLOGS_NAS_PW（SSH 密码）}"
HK="${FNLOGS_NAS_HOSTKEY:-}"
HK_ARGS=()
if [ -n "$HK" ]; then HK_ARGS=(-hostkey "$HK"); fi
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
VER=$(grep -m1 '^version=' "$ROOT/fpk/manifest" | cut -d= -f2)
REPO='/vol1/1000/构建仓库/fnlogs'          # 远端构建仓库（中文路径只能走 shell，pscp 不认）
BUILD="$REPO/.build"

remote() { plink -ssh -batch "${HK_ARGS[@]}" -l "$USER" -pw "$PW" "$HOST" "$@"; }
send()   { pscp -batch "${HK_ARGS[@]}" -pw "$PW" "$1" "$USER@$HOST:$2" >/dev/null; }
pull()   { pscp -batch "${HK_ARGS[@]}" -pw "$PW" "$USER@$HOST:$1" "$2" >/dev/null; }

echo "[1/5] sync source -> $REPO"
tar -czf /tmp/fnl-src.tgz -C "$ROOT/src" .
send /tmp/fnl-src.tgz "/tmp/fnl-src.tgz"
send "$ROOT/tools/build_remote.sh" "/tmp/build_fnlogs.sh"
remote "mkdir -p '$REPO/src' '$BUILD/bin' && rm -rf '$REPO/src'/* && tar -xzf /tmp/fnl-src.tgz -C '$REPO/src' && rm -f /tmp/fnl-src.tgz" >/dev/null

echo "[2/5] build amd64 + arm64"
remote "SRC='$REPO/src' OUT='$BUILD/bin' bash /tmp/build_fnlogs.sh" | tail -8

echo "[3/5] pull binaries"
mkdir -p "$ROOT/fpk/app/bin"
# pscp 不认中文路径，先拷到 /tmp 再取
remote "cp -f '$BUILD/bin/fnlogs' /tmp/fnl-out-amd64 && cp -f '$BUILD/bin/fnlogs-arm64' /tmp/fnl-out-arm64"
pull "/tmp/fnl-out-amd64" "$ROOT/fpk/app/bin/fnlogs"
pull "/tmp/fnl-out-arm64" "$ROOT/fpk/app/bin/fnlogs-arm64"
remote "rm -f /tmp/fnl-out-amd64 /tmp/fnl-out-arm64"
chmod 755 "$ROOT/fpk/app/bin/fnlogs" "$ROOT/fpk/app/bin/fnlogs-arm64"

echo "[4/5] package + sign in repo"
rm -f "$ROOT/fpk/fnlogs.fpk"
tar -czf /tmp/fnl-pkg.tgz -C "$ROOT/fpk" --exclude=fnlogs.fpk .
send /tmp/fnl-pkg.tgz "/tmp/fnl-pkg.tgz"
remote "rm -rf '$BUILD/pkg' && mkdir -p '$BUILD/pkg' && tar -xzf /tmp/fnl-pkg.tgz -C '$BUILD/pkg' && rm -f /tmp/fnl-pkg.tgz && cd '$BUILD/pkg' && /usr/local/bin/fnpack build --key ~/.fnpack-sign/developer.key --cert ~/.fnpack-sign/developer.crt 2>&1 | tail -3"
remote "cd '$BUILD/pkg' && tar -tzvf fnlogs.fpk | grep -E 'cmd/main|bin/fnlogs' | head -4"

echo "[5/5] artifact -> repo dist + local dist"
remote "mkdir -p '$REPO/dist' && cp -f '$BUILD/pkg/fnlogs.fpk' '$REPO/dist/fnlogs_${VER}_all.fpk' && cp -f '$BUILD/pkg/fnlogs.fpk' /tmp/fnl-dist.fpk && ls -l '$REPO/dist/fnlogs_${VER}_all.fpk'"
mkdir -p "$ROOT/dist"
pull "/tmp/fnl-dist.fpk" "$ROOT/dist/fnlogs_${VER}_all.fpk"
remote "rm -f /tmp/fnl-dist.fpk"
ls -la "$ROOT/dist/fnlogs_${VER}_all.fpk"
