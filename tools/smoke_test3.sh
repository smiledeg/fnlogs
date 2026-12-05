#!/bin/bash
# 第三轮：保留策略、文件 tail、规则告警、CSV 导出、重启持久化
set -u
WEB=http://127.0.0.1:18622
TOKEN=devtoken123
export WEB TOKEN

py() { python3 - "$@"; }

echo "=== 1. 写入 10 天前的旧日志 ==="
OLD=$(( ($(date +%s) - 10*86400) * 1000 ))
curl -s -X POST "$WEB/api/ingest?token=$TOKEN" -H 'Content-Type: application/json' \
  -d "{\"ts\":$OLD,\"host\":\"old-device\",\"severity\":6,\"msg\":\"ten days ago\"}" ; echo

echo "=== 2. 配置文件监视 ==="
mkdir -p ~/fnl-test/tail
: > ~/fnl-test/tail/app.log
py <<'PY'
import json, os, urllib.request
WEB=os.environ['WEB']
cfg=json.load(urllib.request.urlopen(WEB+'/api/config'))['config']
cfg['tail_paths']=['/home/admin/fnl-test/tail/*.log']
req=urllib.request.Request(WEB+'/api/config', data=json.dumps(cfg).encode(),
    headers={'Content-Type':'application/json'}, method='POST')
print(json.load(urllib.request.urlopen(req))['status'])
PY
sleep 1
printf '<13>Nov  3 13:00:00 file-device app: line one from file\nplain text line two\n' >> ~/fnl-test/tail/app.log
sleep 3
curl -s "$WEB/api/logs?q=from%20file" | py -c "" 2>/dev/null || true
curl -s "$WEB/api/logs?q=from%20file" | python3 -c "
import json,sys
d=json.load(sys.stdin)
print('file 采集:', [(e['host'], e['proto'], e['msg']) for e in d['logs']])"

echo "=== 3. 保留策略（改成 1 天 + 立即执行） ==="
py <<'PY'
import json, os, urllib.request
WEB=os.environ['WEB']
cfg=json.load(urllib.request.urlopen(WEB+'/api/config'))['config']
cfg['retention_days']=1
req=urllib.request.Request(WEB+'/api/config', data=json.dumps(cfg).encode(),
    headers={'Content-Type':'application/json'}, method='POST')
urllib.request.urlopen(req).read()
req=urllib.request.Request(WEB+'/api/maintenance', data=b'{"action":"prune"}',
    headers={'Content-Type':'application/json'}, method='POST')
print(json.load(urllib.request.urlopen(req)))
PY
sleep 0.5
curl -s "$WEB/api/logs?q=ten%20days%20ago" | python3 -c "
import json,sys; print('旧日志剩余:', len(json.load(sys.stdin)['logs']))"

echo "=== 4. 告警规则（本地 webhook 接收器） ==="
cat > /tmp/hook.py <<'PY'
import http.server, json
class H(http.server.BaseHTTPRequestHandler):
    def do_POST(self):
        n=int(self.headers.get('Content-Length',0))
        body=self.rfile.read(n)
        open('/tmp/hook.out','ab').write(body+b'\n')
        self.send_response(200); self.end_headers(); self.wfile.write(b'ok')
    def log_message(self,*a): pass
http.server.HTTPServer(('127.0.0.1',18999),H).serve_forever()
PY
python3 /tmp/hook.py &
HOOK_PID=$!
sleep 0.8
curl -s -X POST "$WEB/api/rules" -H 'Content-Type: application/json' -d '{
  "name":"错误风暴","enabled":true,"host":"","sev_max":3,"keyword":"Failed password",
  "window_sec":300,"threshold":2,"cooldown":60,"channel":"webhook","target":"http://127.0.0.1:18999/hook"
}'; echo
for i in 1 2 3; do
  curl -s -X POST "$WEB/api/ingest?token=$TOKEN" -H 'Content-Type: application/json' \
    -d "{\"host\":\"brute-test\",\"severity\":3,\"msg\":\"Failed password attempt $i\"}" >/dev/null
done
echo "等待规则评估（15s 周期）..."
sleep 17
echo "--- webhook 收到 ---"
cat /tmp/hook.out 2>/dev/null | tail -2
echo "--- 告警记录 ---"
curl -s "$WEB/api/alerts" | python3 -c "
import json,sys
for a in json.load(sys.stdin)['alerts'][:3]: print(a['name'], a['count'], a['ok'], a['message'][:70])"
kill $HOOK_PID 2>/dev/null

echo "=== 5. CSV 导出 ==="
curl -s "$WEB/api/logs/export?range=24h&limit=5" -o /tmp/export.csv
head -3 /tmp/export.csv; wc -l /tmp/export.csv

echo "=== 6. 重启后数据是否还在 ==="
BEFORE=$(curl -s "$WEB/api/overview" | python3 -c "import json,sys;print(json.load(sys.stdin)['total'])")
pkill -f 'fnl-src/bin/fnlogs-dev'; sleep 1
cd ~/fnl-test && TRIM_PKGETC=$HOME/fnl-test/etc TRIM_PKGVAR=$HOME/fnl-test/var FNL_WEB_DIR=$HOME/fnl-src/src/web \
  setsid nohup "$HOME/fnl-src/bin/fnlogs-dev" --port 18622 --log "$HOME/fnl-test/run.log" >/dev/null 2>&1 < /dev/null &
sleep 3
AFTER=$(curl -s "$WEB/api/overview" | python3 -c "import json,sys;print(json.load(sys.stdin)['total'])")
echo "重启前 total=$BEFORE 重启后 total=$AFTER"
