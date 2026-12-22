import os, sqlite3, sys

DB = '/usr/trim/var/eventlogger_service/logger_data.db3'
p = sys.argv[1] if len(sys.argv) > 1 else DB
print('path:', p)
print('mode:', oct(os.stat(p).st_mode & 0o777), 'size:', os.path.getsize(p))
print('readable:', os.access(p, os.R_OK), 'writable:', os.access(p, os.W_OK))
for suf in ('-wal', '-shm', '-journal'):
    f = p + suf
    print(' ', suf, 'exists' if os.path.exists(f) else 'no', (os.path.getsize(f) if os.path.exists(f) else ''))

con = sqlite3.connect('file:%s?mode=ro' % p, uri=True, timeout=5)
q = lambda s: con.execute(s).fetchall()
print('journal_mode:', q('PRAGMA journal_mode'))
print('user_version:', q('PRAGMA user_version'))
print('tables:')
for name, sql in q("SELECT name, sql FROM sqlite_master WHERE type IN ('table','index') ORDER BY type, name"):
    print('  ---', name)
    print('     ', (sql or '').replace('\n', ' ')[:300])
for (name,) in q("SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'"):
    try:
        n = q('SELECT COUNT(*) FROM "%s"' % name)[0][0]
        print('rows %-30s %d' % (name, n))
    except Exception as e:
        print('rows', name, 'ERR', e)
print('\n--- 各表前几行 ---')
for (name,) in q("SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'"):
    try:
        rows = con.execute('SELECT * FROM "%s" LIMIT 3' % name).fetchall()
        cols = [d[0] for d in con.execute('SELECT * FROM "%s" LIMIT 1' % name).description]
        print('== %s cols=%s' % (name, cols))
        for r in rows:
            print('   ', [str(x)[:120] if x is not None else None for x in r])
    except Exception as e:
        print('  ', name, 'ERR', e)
con.close()
