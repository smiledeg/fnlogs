#!/bin/bash
# 在飞牛 NAS 上编译 fnlogs：受保护构建（linux/amd64 + linux/arm64）
#  - garble 编译：混淆标识符/包路径/字符串常量（-literals），配合 -trimpath 隐藏本机路径
#  - -ldflags "-s -w -buildid=" 并 -buildvcs=false：剥离符号表/调试信息/构建号/版本库信息
#  - garble 不可用时自动退回普通 go build（仍是去符号的发布二进制）
# 前端资源按原样内嵌（不混淆）；配置密钥的加密在程序运行期完成（secret_store.go）
# 由 build_fpk.sh 调用，SRC / OUT 指向构建仓库内的源码与产物目录
set -e
export PATH="$HOME/go1.23/bin:$HOME/go/bin:$PATH"
export GOPATH="$HOME/go"
export GOCACHE="$HOME/.cache/go-build"
export GOFLAGS="-mod=mod"
export GOPROXY="https://goproxy.cn,direct"
export GOTOOLCHAIN=local

SRC="${SRC:-$HOME/fnl-src/src}"
OUT="${OUT:-$HOME/fnl-src/bin}"
mkdir -p "$OUT"

echo "=== go vet ==="
(cd "$SRC" && go vet ./... 2>&1 | head -30 || true)

GB=""
if [ -x "$HOME/go/bin/garble" ]; then
  GB="$HOME/go/bin/garble -literals -seed=random"
fi
echo "=== builder: ${GB:-go build（garble 不可用）} ==="

cd "$SRC"
echo "=== build amd64 ==="
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 $GB build -trimpath -buildvcs=false -ldflags "-s -w -buildid=" -o "$OUT/fnlogs" .

echo "=== build arm64 ==="
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 $GB build -trimpath -buildvcs=false -ldflags "-s -w -buildid=" -o "$OUT/fnlogs-arm64" .

ls -la "$OUT"
