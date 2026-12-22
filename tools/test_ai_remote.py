import json, sys, urllib.request, urllib.parse

B = 'http://127.0.0.1:8622'

def get(p):
    return json.load(urllib.request.urlopen(B + p, timeout=60))

def post(p, o, timeout=300):
    r = urllib.request.Request(B + p, data=json.dumps(o).encode(),
                               headers={'Content-Type': 'application/json'}, method='POST')
    return json.load(urllib.request.urlopen(r, timeout=timeout))

step = sys.argv[1] if len(sys.argv) > 1 else 'config'

if step == 'config':
    c = get('/api/config')
    cfg = c['config']
    print('AI 字段:', {k: cfg.get(k) for k in ['ai_base_url', 'ai_model', 'ai_timeout_sec', 'ai_auto_alert', 'report_enable', 'report_hour', 'report_ai']})
    print('secrets:', c['secrets'])
    cfg.update({'ai_base_url': 'http://127.0.0.1:18080/v1', 'ai_model': 'mock-model',
                'ai_api_key': 'sk-mock-1234567890', 'ai_timeout_sec': 30,
                'report_enable': False, 'report_hour': 8, 'report_ai': True})
    post('/api/config', cfg)
    c2 = get('/api/config')
    print('保存后: base=%s model=%s key_in_config=%r key_masked=%s set=%s' % (
        c2['config']['ai_base_url'], c2['config']['ai_model'], c2['config']['ai_api_key'],
        c2['secrets'].get('ai_api_key_masked'), c2['secrets'].get('ai_api_key_set')))

elif step == 'test':
    r = post('/api/ai/test', {})
    print('ai/test:', json.dumps(r, ensure_ascii=False))

elif step == 'report':
    kind = sys.argv[2] if len(sys.argv) > 2 else 'daily'
    r = post('/api/reports', {'action': 'generate', 'kind': kind})
    rep = r['report']
    print('生成:', rep['id'], rep['kind'], rep['title'], 'ai_ok=%s model=%s' % (rep['ai_ok'], rep['model']))
    print('----- 内容前 1400 字 -----')
    print(rep['content'][:1400])
    print('...')
    lst = get('/api/reports')
    print('列表:', [(x['id'], x['kind'], x['title']) for x in lst['reports']])

elif step == 'alert':
    aid = int(sys.argv[2])
    r = post('/api/ai/analyze', {'alert_id': aid})
    print('单条告警分析:\n' + r['advice'][:600])

elif step == 'alerts':
    r = post('/api/ai/analyze', {'limit': 15})
    rep = r.get('report') or {}
    print('最近告警分析:', rep.get('id'), rep.get('title'), 'ai_ok=', rep.get('ai_ok'))
    print((rep.get('content') or '')[:800])
