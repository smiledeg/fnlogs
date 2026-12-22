import sqlite3, os, sys

db = '/vol1/@appdata/fnlogs/logs.db'
con = sqlite3.connect('file:%s?mode=ro&immutable=1' % db, uri=True)
q = lambda s: con.execute(s).fetchall()
one = lambda s: con.execute(s).fetchone()[0]

print('文件大小 %.1f MB' % (os.path.getsize(db)/1048576))
for k in ('page_size','page_count','freelist_count','auto_vacuum','encoding'):
    print('  PRAGMA %-14s = %s' % (k, one('PRAGMA %s' % k)))
print('  页数×页大小      = %.1f MB' % (one('PRAGMA page_count')*one('PRAGMA page_size')/1048576))

print('\n--- 表/索引占用（dbstat）---')
try:
    rows = q("SELECT name, SUM(pgsize), COUNT(*) FROM dbstat GROUP BY name ORDER BY 2 DESC LIMIT 12")
    for name, sz, pages in rows:
        print('  %-22s %8.1f MB  (%d 页)' % (name, sz/1048576, pages))
    total = one("SELECT SUM(pgsize) FROM dbstat")
    print('  %-22s %8.1f MB' % ('合计', total/1048576))
except Exception as e:
    print('  dbstat 不可用:', e)

print('\n--- 行数 ---')
for t in ('logs','logs_fts_data','hourly','devices','device_ips','alerts'):
    try:
        print('  %-12s %d' % (t, one('SELECT COUNT(*) FROM %s' % t)))
    except Exception as e:
        print('  %-12s n/a (%s)' % (t, e))

print('\n--- 字段长度 ---')
for col in ('msg','raw','host','app'):
    tot, avg, mx = con.execute('SELECT SUM(LENGTH(%s)), AVG(LENGTH(%s)), MAX(LENGTH(%s)) FROM logs' % (col,col,col)).fetchone()
    print('  %-6s 合计 %7.1f MB  平均 %5.1f  最长 %d' % (col, (tot or 0)/1048576, avg or 0, mx or 0))

print('\n--- 重复度 ---')
dup_rows = one('SELECT SUM(c) FROM (SELECT msg, COUNT(*) c FROM logs GROUP BY msg HAVING c>1)')
uniq = one('SELECT COUNT(DISTINCT msg) FROM logs')
tot = one('SELECT COUNT(*) FROM logs')
print('  总行数 %d，不同 msg %d（%.1f%% 是重复内容）' % (tot, uniq, 100*(tot-uniq)/tot))
print('  重复行数 %d（%.1f%%）' % (dup_rows, 100*dup_rows/tot))
top = q('SELECT COUNT(*) c, SUBSTR(msg,1,60) FROM logs GROUP BY msg ORDER BY c DESC LIMIT 5')
for c, m in top:
    print('    %6d × %s' % (c, m.replace('\n',' ')))

print('\n--- 设备/主机基数 ---')
print('  不同 host 数 %d，不同 (host,ip) 数 %d' % (
    one('SELECT COUNT(DISTINCT host) FROM logs'), one('SELECT COUNT(DISTINCT host||ip) FROM logs')))
