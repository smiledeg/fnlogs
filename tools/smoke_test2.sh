#!/bin/bash
# 第二轮：正则、实时流(SSE)、octet-counting、并发写入
set -u
WEB=http://127.0.0.1:18622
PORT=5514

echo "=== 正则检索 ==="
curl -s "$WEB/api/logs?q=Invalid.*admin&regex=1" | python3 -c "
import json,sys
d=json.load(sys.stdin); print([e['msg'] for e in d['logs']])"

echo "=== SSE 实时流（3 秒窗口）==="
( sleep 0.6; exec 4<>/dev/udp/127.0.0.1/$PORT; printf '<131>Nov  3 12:45:00 sse-device test: SSE 推送测试\n' >&4 ) &
timeout 3 curl -sN "$WEB/api/tail" | head -5

echo "=== octet-counting 单独连接 ==="
MSG='<14>Nov  3 12:46:00 oct-dev app9: octet counted frame'
{ printf '%d %s' "${#MSG}" "$MSG"; sleep 0.3; } | timeout 2 bash -c "cat > /dev/tcp/127.0.0.1/$PORT" 2>/dev/null
sleep 0.5
curl -s "$WEB/api/logs?q=octet%20counted" | python3 -c "
import json,sys
d=json.load(sys.stdin); print([(e['host'],e['msg']) for e in d['logs']])"

echo "=== 并发写入 2000 条 ==="
python3 - <<'PY'
import socket, time
s=socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
t0=time.time()
for i in range(2000):
    s.sendto(('<%d>Nov  3 12:47:%02d burst-%d svc: message %d 中文内容' % (14, i%60, i%20, i)).encode(), ('127.0.0.1', 5514))
print('sent 2000 in %.2fs' % (time.time()-t0))
PY
sleep 2
curl -s "$WEB/api/overview" | python3 -c "
import json,sys; d=json.load(sys.stdin); print('total',d['total'],'rate',d['rate'],'size',round(d['db_size_mb'],2),'dropped',d['dropped'])"
curl -s "$WEB/api/status" | python3 -c "
import json,sys; d=json.load(sys.stdin); print('stats',d['stats'])"

echo "=== 带筛选的 SSE ==="
( sleep 0.5; exec 5<>/dev/udp/127.0.0.1/$PORT; printf '<11>Nov  3 12:48:00 filter-me svc: only errors\n' >&5; printf '<14>Nov  3 12:48:01 filter-me svc: info noise\n' >&5 ) &
timeout 3 curl -sN "$WEB/api/tail?sev=0,1,2,3" | head -3

echo "=== 设备别名 ==="
curl -s -X POST "$WEB/api/devices" -H 'Content-Type: application/json' -d '{"host":"router01","alias":"客厅路由","note":"","muted":false}'; echo
curl -s "$WEB/api/devices" | python3 -c "
import json,sys
for x in json.load(sys.stdin)['devices'][:3]: print(x['host'], x['alias'], x['muted'])"
