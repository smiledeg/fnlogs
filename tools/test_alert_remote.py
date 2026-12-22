import json, sqlite3, sys, time, urllib.request

B = 'http://127.0.0.1:8622'
DB = '/vol1/@appdata/fnlogs/logs.db'

def post(p, o, timeout=300):
    r = urllib.request.Request(B + p, data=json.dumps(o).encode(),
                               headers={'Content-Type': 'application/json'}, method='POST')
    return json.load(urllib.request.urlopen(r, timeout=timeout))

def get(p):
    return json.load(urllib.request.urlopen(B + p, timeout=60))

step = sys.argv[1]

if step == 'make':
    c = sqlite3.connect(DB, timeout=30)
    cur = c.execute("INSERT INTO alerts(rule_id,ts,name,count,message,ok) VALUES(0,?,?,?,?,1)",
                    (int(time.time() * 1000), '测试告警：路由器反复重拨', 5,
                     '规则「测试告警：路由器反复重拨」在 300 秒内命中 5 条（阈值 3）。最新一条：wan6 (7713): Server returned IA_PD status No Binding'))
    c.commit()
    print('inserted alert id', cur.lastrowid)
    c.close()

elif step == 'analyze':
    aid = int(sys.argv[2])
    r = post('/api/ai/analyze', {'alert_id': aid})
    print('--- 单条告警建议 ---')
    print(r['advice'][:700])
    print('--- 解析最近告警 ---')
    r2 = post('/api/ai/analyze', {'limit': 15})
    rep = r2.get('report') or {}
    print('report:', rep.get('id'), rep.get('title'), 'ai_ok=', rep.get('ai_ok'))
    print((rep.get('content') or '')[:400])

elif step == 'cleanup_alert':
    c = sqlite3.connect(DB, timeout=30)
    c.execute("DELETE FROM alerts WHERE name LIKE '测试告警%'")
    c.commit()
    print('deleted test alerts')
    c.close()
