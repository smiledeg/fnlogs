import base64, json, urllib.request

B = 'http://127.0.0.1:8622'
AUTH = 'Basic ' + base64.b64encode(b'admin:testpw').decode()
HDR = {'Authorization': AUTH}

def get(path):
    req = urllib.request.Request(B + path, headers=HDR)
    return json.load(urllib.request.urlopen(req, timeout=5))

def post(path, obj):
    h = dict(HDR); h['Content-Type'] = 'application/json'
    req = urllib.request.Request(B + path, data=json.dumps(obj).encode(), headers=h, method='POST')
    return json.load(urllib.request.urlopen(req, timeout=10))

def secrets():
    d = get('/api/config')['secrets']
    return {k: d[k] for k in ('web_password_set', 'ingest_token_set', 'ingest_token_masked')}

c = get('/api/config')['config']
print('初始:', secrets())

print('原样回存 ->', post('/api/config', c) and secrets())

c2 = dict(c, web_password='testpw')
post('/api/config', c2)
print('设密码后 ->', secrets())

post('/api/config', c)            # 再提交空密码
print('空密码回存（应仍为 True）->', secrets())

c3 = dict(c, clear_web_password=True)
post('/api/config', c3)
print('显式清除后 ->', secrets())

print('明文检查: config.ingest_token=%r web_password=%r smtp_pass=%r' % (
    get('/api/config')['config'].get('ingest_token'),
    get('/api/config')['config'].get('web_password'),
    get('/api/config')['config'].get('smtp_pass')))
