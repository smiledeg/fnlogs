import sqlite3, os, glob, sys

main = '/vol1/@appdata/fnlogs/logs.db'
arch_dir = sys.argv[1] if len(sys.argv) > 1 else '/vol1/1000/fnlogs-archive'
files = sorted(glob.glob(os.path.join(arch_dir, '*.db')))

c = sqlite3.connect(main, timeout=120)
print('恢复前主库行数:', c.execute('SELECT COUNT(*) FROM logs').fetchone()[0])

for f in files:
    c.execute('ATTACH DATABASE ? AS a', (f,))
    c.execute('DROP TRIGGER IF EXISTS logs_ai')
    c.execute('DROP TRIGGER IF EXISTS logs_ad')
    before = c.execute('SELECT COUNT(*) FROM logs').fetchone()[0]
    c.execute('INSERT OR IGNORE INTO logs(id,ts,recv_ts,host,ip,app,facility,severity,proto,msg,raw) '
              'SELECT id,ts,recv_ts,host,ip,app,facility,severity,proto,msg,raw FROM a.logs')
    c.commit()
    after = c.execute('SELECT COUNT(*) FROM logs').fetchone()[0]
    print('  导入 %-42s +%d 行' % (os.path.basename(f), after - before))
    c.execute('DETACH DATABASE a')

c.execute('CREATE TRIGGER IF NOT EXISTS logs_ai AFTER INSERT ON logs BEGIN '
          'INSERT INTO logs_fts(rowid, msg) VALUES (new.id, new.msg); END')
c.execute('CREATE TRIGGER IF NOT EXISTS logs_ad AFTER DELETE ON logs BEGIN '
          "INSERT INTO logs_fts(logs_fts, rowid, msg) VALUES ('delete', old.id, old.msg); END")
c.commit()

print('重建全文索引…')
c.execute("INSERT INTO logs_fts(logs_fts) VALUES('rebuild')")
c.commit()
c.execute("INSERT INTO logs_fts(logs_fts) VALUES('optimize')")
c.commit()
print('压缩数据库…')
c.execute('VACUUM')
c.commit()
print('恢复后行数:', c.execute('SELECT COUNT(*) FROM logs').fetchone()[0])
print('文件 %.0f MB' % (os.path.getsize(main)/1048576))
c.close()
