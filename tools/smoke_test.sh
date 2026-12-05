#!/bin/bash
# 在 NAS 上冒烟测试采集链路
set -u
PORT=5514
WEB=http://127.0.0.1:18622

send() { printf "%b" "$1" >&3; sleep 0.05; }

echo "=== 1. UDP syslog (RFC3164 / RFC5424 / 无 PRI) ==="
exec 3<>/dev/udp/127.0.0.1/$PORT
send '<13>Nov  3 12:40:01 router01 kernel: eth0 link down\n'
send '<165>1 2026-11-03T12:40:02.123+08:00 sw-core app 1234 ID47 - 端口 GigabitEthernet0/1 状态变化\n'
send '<11>Nov  3 12:40:03 192.168.8.50 sshd[991]: Invalid user admin from 192.168.8.99 port 51514\n'
send '<30>Nov  3 12:40:04 nas-backup cron[2201]: job failed: rsync exit 23\n'
send 'raw text without any syslog header 中文测试\n'
exec 3>&-

echo "=== 2. TCP syslog（换行分帧 + octet-counting）==="
MSG='<14>Nov  3 12:40:05 tcp-device app1: tcp newline framed'
LEN=${#MSG}
{ printf '%s\n' "$MSG"; printf '%d %s' "$LEN" "$MSG"; } | timeout 3 bash -c "cat > /dev/tcp/127.0.0.1/$PORT" 2>/dev/null

echo "=== 3. HTTP 写入（token 鉴权）==="
TOKEN=$(python3 - <<'PY'
import json,urllib.request
c=json.load(urllib.request.urlopen('http://127.0.0.1:18622/api/config'))
print(c['config']['ingest_token'])
PY
)
echo "token=$TOKEN"
curl -s -X POST "$WEB/api/ingest?token=$TOKEN" -H 'Content-Type: application/json' \
  -d '{"host":"cam-01","severity":4,"msg":"门磁触发","app":"iot"}' ; echo
curl -s -X POST "$WEB/api/ingest?token=$TOKEN&host=cam-02" -d '纯文本一行一条 A
纯文本一行一条 B'; echo

echo "=== 4. 查询验证 ==="
sleep 1.2
curl -s "$WEB/api/overview" | head -c 700; echo
echo "--- 最近 10 条 ---"
curl -s "$WEB/api/logs?limit=10" | python3 -c "
import json,sys
d=json.load(sys.stdin)
for e in d['logs']:
    print(e['ts'], e.get('host'), e.get('proto'), e.get('severity'), e['msg'][:60])
print('has_more', d['has_more'])
"
echo "--- 全文检索「link down」 ---"
curl -s "$WEB/api/logs?q=link%20down" | python3 -c "
import json,sys
d=json.load(sys.stdin); print([e['msg'] for e in d['logs']])
"
echo "--- 中文子串检索「状态变化」 ---"
curl -s "$WEB/api/logs?q=%E7%8A%B6%E6%80%81%E5%8F%98%E5%8C%96" | python3 -c "
import json,sys
d=json.load(sys.stdin); print([e['msg'] for e in d['logs']])
"
echo "--- 正则检索 ---"
curl -s "$WEB/api/logs?q=sshd.*Invalid&regex=1" | python3 -c "
import json,sys
d=json.load(sys.stdin); print([e['msg'] for e in d['logs']])
"
echo "--- 设备列表 ---"
curl -s "$WEB/api/devices" | python3 -c "
import json,sys
for x in json.load(sys.stdin)['devices']: print(x['host'], x['ip'], x['n'])
"
