#!/bin/bash
set -e
export PATH="$HOME/go1.23/bin:$PATH"
export GOPROXY="https://goproxy.cn,direct"
export GOTOOLCHAIN=local
export GOBIN="$HOME/go/bin"
go install mvdan.cc/garble@v0.14.2 2>&1 | tail -2
"$GOBIN/garble" version 2>&1 | head -3
