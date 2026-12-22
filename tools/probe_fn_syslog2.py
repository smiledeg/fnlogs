import sqlite3, time, json
p='/usr/trim/var/eventlogger_service/logger_data.db3'
con=sqlite3.connect('file:%s?mode=ro'%p, uri=True, timeout=5)
q=lambda s,a=(): con.execute(s,a).fetchall()
print('--- log 总览 ---')
print('rows', q('SELECT COUNT(*) FROM log')[0][0], 'ID 范围', q('SELECT MIN(id),MAX(id) FROM log')[0])
mn,mx=q('SELECT MIN(logtime),MAX(logtime) FROM log')[0]
print('时间范围', time.strftime('%Y-%m-%d %H:%M:%S', time.localtime(mn)), '~', time.strftime('%Y-%m-%d %H:%M:%S', time.localtime(mx)))
print('\n--- loglevel 分布 ---')
for r in q('SELECT loglevel, COUNT(*) FROM log GROUP BY loglevel ORDER BY 1'): print(' ', r)
print('\n--- category 分布 ---')
for r in q('SELECT category, COUNT(*) FROM log GROUP BY category ORDER BY 2 DESC'): print(' ', r)
print('\n--- top serviceId ---')
for r in q('SELECT serviceId, COUNT(*) c FROM log GROUP BY serviceId ORDER BY c DESC LIMIT 15'): print(' ', r)
print('\n--- top eventId ---')
for r in q('SELECT eventId, COUNT(*) c FROM log GROUP BY eventId ORDER BY c DESC LIMIT 15'): print(' ', r)
print('\n--- 不同 loglevel 的例子 ---')
for lv in [x[0] for x in q('SELECT DISTINCT loglevel FROM log ORDER BY 1')]:
    r=q('SELECT id,serviceId,logtime,loglevel,eventId,parameter FROM log WHERE loglevel=? ORDER BY id DESC LIMIT 1',(lv,))
    if r: print(' level', lv, r[0][0], r[0][1], time.strftime('%m-%d %H:%M:%S', time.localtime(r[0][2])), r[0][3-3+3], str(r[0][4])[:30], str(r[0][5])[:160].replace('\n',' '))
print('\n--- 最近 8 条 ---')
for r in q('SELECT id,serviceId,uid,uname,logtime,loglevel,eventId,parameter,category FROM log ORDER BY id DESC LIMIT 8'):
    print(' ', r[0], r[1], 'u=%s'%r[2], time.strftime('%m-%d %H:%M:%S', time.localtime(r[4])), 'lv=%s'%r[5], r[6], 'cat=%s'%r[8], str(r[7])[:120].replace('\n',' '))
print('\n--- 同文件 5 秒内是否持续写入（id 是否变化）---')
a=q('SELECT MAX(id), COUNT(*) FROM log')[0]
time.sleep(5)
b=q('SELECT MAX(id), COUNT(*) FROM log')[0]
print(' before', a, 'after', b)
con.close()
