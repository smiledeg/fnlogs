import json, urllib.request, urllib.error

B = 'http://127.0.0.1:8622'

def post(p, o):
    r = urllib.request.Request(B + p, data=json.dumps(o).encode(),
                               headers={'Content-Type': 'application/json'}, method='POST')
    try:
        return json.load(urllib.request.urlopen(r, timeout=30))
    except urllib.error.HTTPError as e:
        return {'http_status': e.code, 'body': e.read().decode()[:200]}

print('1) 未填地址:', post('/api/ai/models', {}))
print('2) 错误 Key:', post('/api/ai/models', {'base_url': 'http://127.0.0.1:18080/v1', 'api_key': 'sk-wrong'}))
print('3) 正确 Key:', post('/api/ai/models', {'base_url': 'http://127.0.0.1:18080/v1', 'api_key': 'sk-mock-1234567890'}))
print('4) 不带 /v1 且误填完整路径:', post('/api/ai/models', {'base_url': 'http://127.0.0.1:18080/v1/chat/completions', 'api_key': 'sk-mock-1234567890'}))
