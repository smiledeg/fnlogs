#!/bin/bash
# 开发实例：从源码目录直接跑，前端用 FNL_WEB_DIR 免重编译
set -eu
export PATH="$HOME/go1.23/bin:$PATH"
export GOPATH="$HOME/go"
export GOPROXY="https://goproxy.cn,direct"
export GOTOOLCHAIN=local

cd "$HOME/fnl-src/src"
CGO_ENABLED=0 go build -trimpath -o "$HOME/fnl-src/bin/fnlogs-dev" .

pgrep -f 'fnl-src/bin/fnlogs-dev' | xargs -r kill 2>/dev/null || true
sleep 1

rm -rf ~/fnl-test
mkdir -p ~/fnl-test/etc ~/fnl-test/var
cat > ~/fnl-test/etc/config.json <<'JSON'
{
  "syslog_udp": true,
  "syslog_tcp": true,
  "syslog_port": 15514,
  "extra_ports": [15515],
  "http_ingest": true,
  "ingest_token": "devtoken123",
  "anon_ingest": false,
  "tail_paths": [],
  "tail_syslog_format": true,
  "retention_days": 30,
  "max_db_mb": 8192,
  "reverse_dns": false,
  "web_password": "",
  "theme": "auto"
}
JSON

cd ~/fnl-test
TRIM_PKGETC=$HOME/fnl-test/etc TRIM_PKGVAR=$HOME/fnl-test/var FNL_WEB_DIR=$HOME/fnl-src/src/web \
  setsid nohup "$HOME/fnl-src/bin/fnlogs-dev" --port 18622 --log "$HOME/fnl-test/run.log" \
  >/dev/null 2>&1 < /dev/null &
sleep 2
curl -s http://127.0.0.1:18622/api/status | head -c 300; echo
