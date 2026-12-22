import base64, json, sys, urllib.request

B = 'http://127.0.0.1:18660'
AUTH = 'Basic ' + base64.b64encode(b'admin:x').decode()
HDR = {'Authorization': AUTH}

def get(p):
    return json.load(urllib.request.urlopen(urllib.request.Request(B + p, headers=HDR), timeout=30))

def post(p, obj):
    h = dict(HDR); h['Content-Type'] = 'application/json'
    req = urllib.request.Request(B + p, data=json.dumps(obj).encode(), headers=h, method='POST')
    return json.load(urllib.request.urlopen(req, timeout=600))

cfg = get('/api/config')['config']

print('== 1) 时间触发（早于 1 天）==')
cfg.update({'archive_enable': True, 'archive_after_days': 1, 'archive_after_mb': 0})
post('/api/config', cfg)
r = post('/api/archive', {'action': 'run'})['result']
print('   ran=%s rows=%d fmt=%s file=%s' % (r['ran'], r['rows'], r['format'], r['file']))
print('   主库:', get('/api/status')['stats']['rows'], 'rows')

print('== 2) 容量触发（>300MB）==')
cfg = get('/api/config')['config']
cfg.update({'archive_after_days': 0, 'archive_after_mb': 300})
post('/api/config', cfg)
r = post('/api/archive', {'action': 'run'})['result']
print('   ran=%s rows=%d fmt=%s file=%s' % (r['ran'], r['rows'], r['format'], r['file']))
st = get('/api/status')['stats']
print('   主库:', st['rows'], 'rows, %.0f MB' % st['db_size_mb'])

print('== 3) 归档列表 ==')
lst = get('/api/archive')
for f in lst['files']:
    print('   %-40s %-7s %8.1fMB %d 条' % (f['name'], f['format'], f['size_mb'], f['rows']))

print('== 4) 在归档里检索 ==')
for f in lst['files']:
    q = urllib.parse.quote('No Binding')
    res = get('/api/archive/search?name=%s&q=%s&limit=3' % (urllib.parse.quote(f['name']), q))
    print('   %-40s 命中 %d 条，返回 %d' % (f['name'], res['total'], len(res['logs'])))
    if res['logs']:
        print('      ', res['logs'][0]['msg'][:60])
