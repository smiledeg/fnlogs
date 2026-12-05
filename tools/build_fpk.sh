#!/bin/bash
# 一键构建日志中心 fpk
#   1) 源码打包上传到飞牛（192.168.8.195）
#   2) 在 NAS 上编译 linux/amd64 + linux/arm64（纯 Go，无需 CGO）
#   3) 取回二进制，补齐 fpk 打包目录
#   4) 在 Linux 侧 fnpack build（Windows 侧打包会丢可执行位）
#   5) 取回 dist/fnlogs_<ver>_all.fpk
set -e
HOST=192.168.8.195
USER=admin
PW=hkp20060620
HK="ssh-ed25519 255 SHA256:U9zdLEBMWhdQutsGpIk1p+xj+pEJteY37qf/eHpddqA"
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
VER=$(grep -m1 '^version=' "$ROOT/fpk/manifest" | cut -d= -f2)

remote() { plink -ssh -batch -hostkey "$HK" -l "$USER" -pw "$PW" "$HOST" "$@"; }
send()   { pscp -batch -hostkey "$HK" -pw "$PW" "$1" "$USER@$HOST:$2" >/dev/null; }
pull()   { pscp -batch -hostkey "$HK" -pw "$PW" "$USER@$HOST:$1" "$2" >/dev/null; }

echo "[1/5] 同步源码"
tar -czf /tmp/fnl-src.tgz -C "$ROOT/src" .
send /tmp/fnl-src.tgz "/home/admin/fnl-src.tgz"
send "$ROOT/tools/build_remote.sh" "/home/admin/build_fnlogs.sh"
remote "rm -rf ~/fnl-src/src && mkdir -p ~/fnl-src/src ~/fnl-src/bin && tar -xzf ~/fnl-src.tgz -C ~/fnl-src/src" >/dev/null

echo "[2/5] 编译 amd64 + arm64"
remote "bash ~/build_fnlogs.sh" | tail -4

echo "[3/5] 取回二进制"
mkdir -p "$ROOT/fpk/app/bin"
pull "/home/admin/fnl-src/bin/fnlogs" "$ROOT/fpk/app/bin/fnlogs"
pull "/home/admin/fnl-src/bin/fnlogs-arm64" "$ROOT/fpk/app/bin/fnlogs-arm64"
chmod 755 "$ROOT/fpk/app/bin/fnlogs" "$ROOT/fpk/app/bin/fnlogs-arm64"

echo "[4/5] 上传打包目录并在 Linux 侧 fnpack build"
rm -f "$ROOT/fpk/fnlogs.fpk"
tar -czf /tmp/fnl-pkg.tgz -C "$ROOT/fpk" --exclude=fnlogs.fpk .
send /tmp/fnl-pkg.tgz "/home/admin/fnl-pkg.tgz"
remote "rm -rf ~/fnl-pkg && mkdir -p ~/fnl-pkg && tar -xzf ~/fnl-pkg.tgz -C ~/fnl-pkg && cd ~/fnl-pkg && ~/fnpack build 2>&1 | tail -3"
remote "cd ~/fnl-pkg && tar -tzvf fnlogs.fpk | grep -E 'cmd/main|bin/fnlogs' | head -4"

echo "[5/5] 取回安装包"
mkdir -p "$ROOT/dist"
pull "/home/admin/fnl-pkg/fnlogs.fpk" "$ROOT/dist/fnlogs_${VER}_all.fpk"
ls -la "$ROOT/dist/fnlogs_${VER}_all.fpk"
