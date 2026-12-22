import json, sys, urllib.request, urllib.error

B = 'http://127.0.0.1:8622'

def get(p):
    return json.load(urllib.request.urlopen(B + p, timeout=60))

def post(p, o, timeout=400):
    r = urllib.request.Request(B + p, data=json.dumps(o).encode(),
                               headers={'Content-Type': 'application/json'}, method='POST')
    try:
        return json.load(urllib.request.urlopen(r, timeout=timeout))
    except urllib.error.HTTPError as e:
        return {'http_status': e.code, 'body': e.read().decode()[:180]}

mode = sys.argv[1]
cfg = get('/api/config')['config']
cfg['ai_enable'] = (mode == 'on')
post('/api/config', cfg)
print('switch ->', mode, 'api reports ai_enable:', get('/api/config')['config'].get('ai_enable'))

print('ai/test :', post('/api/ai/test', {}))
print('ai/models:', post('/api/ai/models', {}))
u0 = get('/api/ai/usage')['usage']['calls']
r = post('/api/reports', {'action': 'generate', 'kind': 'daily'}, 500)
rep = r.get('report') or {}
print('report  :', rep.get('id'), 'ai_ok=', rep.get('ai_ok'), 'has_disclaimer=', '内容由AI审查' in (rep.get('content') or ''),
      'has_off_note=', '总开关已关闭' in (rep.get('content') or ''))
u1 = get('/api/ai/usage')['usage']['calls']
print('usage calls: %d -> %d' % (u0, u1))
