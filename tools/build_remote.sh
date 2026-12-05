#!/bin/bash
# 在飞牛 NAS（192.168.8.202）上编译 fnlogs：linux/amd64 + linux/arm64
# 纯 Go（modernc.org/sqlite 无需 CGO），可直接交叉编译
set -e
export PATH="$HOME/go1.23/bin:$PATH"
export GOPATH="$HOME/go"
export GOCACHE="$HOME/.cache/go-build"
export GOFLAGS="-mod=mod"
export GOPROXY="https://goproxy.cn,direct"
export GOTOOLCHAIN=local

cd "$HOME/fnl-src/src"

echo "=== go vet ==="
go vet ./... 2>&1 | head -30 || true

echo "=== build amd64 ==="
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o "$HOME/fnl-src/bin/fnlogs" .

echo "=== build arm64 ==="
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "-s -w" -o "$HOME/fnl-src/bin/fnlogs-arm64" .

ls -la "$HOME/fnl-src/bin"
