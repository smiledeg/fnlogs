#!/bin/bash
# 用线上数据库的副本跑一个开发实例（18622），验证类别迁移/筛选/导出命名
set -e
export PATH="$HOME/go1.23/bin:$PATH"
export GOPATH="$HOME/go"
export GOPROXY="https://goproxy.cn,direct"
export GOTOOLCHAIN=local

cd "$HOME/fnl-src/src"
CGO_ENABLED=0 go build -trimpath -o "$HOME/fnl-src/bin/fnlogs-dev" .

pgrep -f 'fnl-src/bin/fnlogs-dev' | xargs -r kill 2>/dev/null || true
sleep 1

rm -rf "$HOME/fnl-test"
mkdir -p "$HOME/fnl-test/etc" "$HOME/fnl-test/var"
cp /vol1/@appdata/fnlogs/logs.db "$HOME/fnl-test/var/logs.db" 2>/dev/null || true
chmod u+w "$HOME/fnl-test/var/logs.db" 2>/dev/null || true

cat > "$HOME/fnl-test/etc/config.json" <<'JSON'
{
  "syslog_udp": true, "syslog_tcp": true, "syslog_port": 15514, "extra_ports": [15515],
  "http_ingest": true, "ingest_token": "devtoken123", "anon_ingest": true,
  "tail_paths": [], "tail_syslog_format": true, "retention_days": 30, "max_db_mb": 8192,
  "reverse_dns": false, "web_password": "", "theme": "auto"
}
JSON

cd "$HOME/fnl-test"
TRIM_PKGETC="$HOME/fnl-test/etc" TRIM_PKGVAR="$HOME/fnl-test/var" FNL_WEB_DIR="$HOME/fnl-src/src/web" \
  setsid nohup "$HOME/fnl-src/bin/fnlogs-dev" --port 18622 --log "$HOME/fnl-test/run.log" >/dev/null 2>&1 < /dev/null &
sleep 4
curl -s http://127.0.0.1:18622/api/status | head -c 300
echo
