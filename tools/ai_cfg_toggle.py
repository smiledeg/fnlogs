#!/usr/bin/env python3
# 临时：设置/清理 AI 配置（测试用）
import json, sys, urllib.request

B = 'http://127.0.0.1:8622'
def get(p):
    return json.load(urllib.request.urlopen(B + p, timeout=30))
def post(p, o):
    r = urllib.request.Request(B + p, data=json.dumps(o).encode(),
                               headers={'Content-Type': 'application/json'}, method='POST')
    return json.load(urllib.request.urlopen(r, timeout=30))

mode = sys.argv[1]
cfg = get('/api/config')['config']
if mode == 'set':
    cfg['ai_base_url'] = 'http://127.0.0.1:18080/v1'
    cfg['ai_model'] = ''
    cfg['ai_api_key'] = 'sk-mock-1234567890'
    cfg.pop('clear_ai_api_key', None)
    post('/api/config', cfg)
else:
    cfg['ai_base_url'] = ''
    cfg['ai_model'] = ''
    cfg['ai_api_key'] = ''
    cfg['clear_ai_api_key'] = True
    post('/api/config', cfg)
d = get('/api/config')
print(mode, '-> base=%r model=%r key_masked=%r key_set=%s' % (
    d['config']['ai_base_url'], d['config']['ai_model'],
    d['secrets']['ai_api_key_masked'], d['secrets']['ai_api_key_set']))
