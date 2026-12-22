import sqlite3, os, time
db = '/vol1/@appdata/fnlogs/logs.db'
con = sqlite3.connect('file:%s?mode=ro' % db, uri=True)
cols = [r[1] for r in con.execute('PRAGMA table_info(logs)')]
ts = con.execute("SELECT sql FROM sqlite_master WHERE name='logs_fts'").fetchone()
print('columns      :', ','.join(cols))
print('fts(带host?) :', 'host' in (ts[0] if ts else ''))
print('cat 索引     :', con.execute("SELECT COUNT(*) FROM sqlite_master WHERE name='idx_logs_cat_ts'").fetchone()[0])
print('raw 非空行数 :', con.execute("SELECT COUNT(*) FROM logs WHERE raw<>''").fetchone()[0])
print('总行数       :', con.execute('SELECT COUNT(*) FROM logs').fetchone()[0])
print('文件         : %.0f MB' % (os.path.getsize(db)/1048576))
