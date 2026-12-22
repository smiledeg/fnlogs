import sqlite3, os
db = '/vol1/@appdata/fnlogs/logs.db'
con = sqlite3.connect('file:%s?mode=ro&immutable=1' % db, uri=True)
q = lambda s, a=(): con.execute(s, a).fetchall()

print('--- logs 列 ---')
print(' ', ', '.join(r[1] for r in q('PRAGMA table_info(logs)')))

print('\n--- 索引 ---')
for name, tbl, sql in q("SELECT name, tbl_name, COALESCE(sql,'(auto)') FROM sqlite_master WHERE type='index'"):
    print('  %-20s %s' % (name, sql.replace('\n',' ')[:110]))

print('\n--- 查询计划 ---')
tests = [
    ('设备+时间范围', "SELECT id FROM logs WHERE host=? AND ts>=? ORDER BY ts DESC LIMIT 50", ('a', 0)),
    ('级别+时间范围', "SELECT id FROM logs WHERE severity<=? AND ts>=? ORDER BY ts DESC LIMIT 50", (3, 0)),
    ('纯时间倒序',   "SELECT id FROM logs WHERE ts>=? ORDER BY ts DESC LIMIT 50", (0,)),
    ('全文匹配',     "SELECT rowid FROM logs_fts WHERE logs_fts MATCH ? LIMIT 50", ('"timeout"',)),
    ('按设备计数',   "SELECT COUNT(*) FROM logs WHERE host=? AND ts>=?", ('a', 0)),
]
for label, sql, args in tests:
    plan = ' | '.join(r[3] for r in q('EXPLAIN QUERY PLAN ' + sql, args))
    print('  %-12s %s' % (label, plan[:150]))

print('\n--- 时间分布（每小时行数）---')
for ts, n in q("SELECT (ts/3600000)*3600000 AS h, COUNT(*) FROM logs GROUP BY h ORDER BY h DESC LIMIT 5"):
    print('   %d  %d 行' % (ts, n))
