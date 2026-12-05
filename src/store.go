package main

import (
	"database/sql"
	"errors"
	"fmt"
	"log"
	"os"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	_ "modernc.org/sqlite"
)

// Store 负责 SQLite 落盘、检索和保留策略。
//
// 设计取舍（见 README「为什么不是 Elasticsearch」）：
//   - 落盘用单文件 SQLite，WAL 模式，写批量提交（250ms / 1024 条）
//   - 全文索引用 FTS5 trigram，兼顾英文单词与中日韩子串（>=3 字符）
//   - 概览统计不扫明细表，靠 hourly 小时桶聚合，百万级也秒开
type Store struct {
	db *sql.DB

	ch      chan Entry
	closed  atomic.Bool
	dropped atomic.Int64
	ingested atomic.Int64
	lastErr atomic.Value // string

	rateMu sync.Mutex
	rate   [60]int64 // 最近 60 秒每秒入库条数
	rateAt int64

	muted atomic.Value // map[string]bool，设备静音表（30 秒刷新）
	vacuuming atomic.Bool // 压缩进行中，防连点
}

type aggKey struct {
	bucket int64
	host   string
	sev    int
}

// devAgg 是设备聚合的键：同名不同 IP 必须分开统计
type devAgg struct {
	host string
	ip   string
}

type aggVal struct{ n, bytes int64 }

type devVal struct {
	ip      string
	first   int64
	last    int64
	n       int64
}

func OpenStore(path string) (*Store, error) {
	dsn := "file:" + path +
		"?_pragma=journal_mode(WAL)" +
		"&_pragma=synchronous(NORMAL)" +
		"&_pragma=busy_timeout(8000)" +
		"&_pragma=temp_store(MEMORY)" +
		"&_pragma=cache_size(-32000)" +
		"&_pragma=mmap_size(268435456)" +
		// WAL 默认不回收：VACUUM 把整库写进 WAL 后，文件会一直停在高水位（实测涨到 2.4GB）。
		// journal_size_limit 让每次 checkpoint 之后把 WAL 截断到这个上限。
		"&_pragma=journal_size_limit(67108864)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(8)
	db.SetMaxIdleConns(4)
	db.SetConnMaxLifetime(0)
	if err := db.Ping(); err != nil {
		return nil, err
	}
	s := &Store{db: db, ch: make(chan Entry, 65536)}
	if err := s.migrate(); err != nil {
		return nil, err
	}
	s.muted.Store(map[string]bool{})
	go s.writer()
	go s.refreshMutedLoop()
	return s, nil
}

// refreshMutedLoop 定期刷新静音设备表，采集侧据此丢弃整机日志。
func (s *Store) refreshMutedLoop() {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		if s.closed.Load() {
			return
		}
		s.RefreshMuted()
		<-t.C
	}
}

func (s *Store) RefreshMuted() {
	rows, err := s.db.Query(`SELECT host, ip FROM devices WHERE muted=1`)
	if err != nil {
		return
	}
	defer rows.Close()
	m := map[string]bool{}
	for rows.Next() {
		var h, ip string
		if err := rows.Scan(&h, &ip); err == nil {
			m[deviceKey(h, ip)] = true
		}
	}
	s.muted.Store(m)
}

func (s *Store) IsMuted(host, ip string) bool {
	m, _ := s.muted.Load().(map[string]bool)
	if len(m) == 0 {
		return false
	}
	return m[deviceKey(host, ip)]
}

func (s *Store) migrate() error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS logs (
			id       INTEGER PRIMARY KEY AUTOINCREMENT,
			ts       INTEGER NOT NULL,
			recv_ts  INTEGER NOT NULL,
			host     TEXT NOT NULL DEFAULT '',
			ip       TEXT NOT NULL DEFAULT '',
			app      TEXT NOT NULL DEFAULT '',
			facility INTEGER NOT NULL DEFAULT 1,
			severity INTEGER NOT NULL DEFAULT 6,
			proto    TEXT NOT NULL DEFAULT '',
			msg      TEXT NOT NULL,
			raw      TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE INDEX IF NOT EXISTS idx_logs_ts ON logs(ts)`,
		`CREATE INDEX IF NOT EXISTS idx_logs_host_ts ON logs(host, ts)`,
		`CREATE INDEX IF NOT EXISTS idx_logs_sev_ts ON logs(severity, ts)`,
		// trigram：支持任意子串检索（含中文），代价是索引比正文大 2~4 倍
		`CREATE VIRTUAL TABLE IF NOT EXISTS logs_fts USING fts5(
			msg, host, app,
			content='logs', content_rowid='id',
			tokenize='trigram'
		)`,
		`CREATE TRIGGER IF NOT EXISTS logs_ai AFTER INSERT ON logs BEGIN
			INSERT INTO logs_fts(rowid, msg, host, app) VALUES (new.id, new.msg, new.host, new.app);
		END`,
		`CREATE TRIGGER IF NOT EXISTS logs_ad AFTER DELETE ON logs BEGIN
			INSERT INTO logs_fts(logs_fts, rowid, msg, host, app)
			VALUES ('delete', old.id, old.msg, old.host, old.app);
		END`,
		`CREATE TABLE IF NOT EXISTS hourly (
			bucket   INTEGER NOT NULL,
			host     TEXT NOT NULL DEFAULT '',
			severity INTEGER NOT NULL DEFAULT 6,
			n        INTEGER NOT NULL DEFAULT 0,
			bytes    INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY(bucket, host, severity)
		) WITHOUT ROWID`,
		`CREATE TABLE IF NOT EXISTS devices (
			host     TEXT NOT NULL DEFAULT '',
			ip       TEXT NOT NULL DEFAULT '',
			mac      TEXT NOT NULL DEFAULT '',
			first_ts INTEGER NOT NULL DEFAULT 0,
			last_ts  INTEGER NOT NULL DEFAULT 0,
			n        INTEGER NOT NULL DEFAULT 0,
			alias    TEXT NOT NULL DEFAULT '',
			note     TEXT NOT NULL DEFAULT '',
			muted    INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY(host, ip)
		)`,
		`CREATE TABLE IF NOT EXISTS host_canon (
			host  TEXT PRIMARY KEY,
			canon TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE TABLE IF NOT EXISTS device_ips (
			host     TEXT NOT NULL DEFAULT '',
			ip       TEXT NOT NULL DEFAULT '',
			mac      TEXT NOT NULL DEFAULT '',
			first_ts INTEGER NOT NULL DEFAULT 0,
			last_ts  INTEGER NOT NULL DEFAULT 0,
			n        INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY(host, ip)
		)`,
		`CREATE TABLE IF NOT EXISTS rules (
			id         INTEGER PRIMARY KEY AUTOINCREMENT,
			name       TEXT NOT NULL,
			enabled    INTEGER NOT NULL DEFAULT 1,
			host       TEXT NOT NULL DEFAULT '',
			sev_max    INTEGER NOT NULL DEFAULT 3,
			keyword    TEXT NOT NULL DEFAULT '',
			window_sec INTEGER NOT NULL DEFAULT 300,
			threshold  INTEGER NOT NULL DEFAULT 1,
			cooldown   INTEGER NOT NULL DEFAULT 900,
			channel    TEXT NOT NULL DEFAULT 'webhook',
			target     TEXT NOT NULL DEFAULT '',
			last_fire  INTEGER NOT NULL DEFAULT 0,
			last_count INTEGER NOT NULL DEFAULT 0,
			fired      INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE TABLE IF NOT EXISTS alerts (
			id      INTEGER PRIMARY KEY AUTOINCREMENT,
			rule_id INTEGER NOT NULL DEFAULT 0,
			ts      INTEGER NOT NULL,
			name    TEXT NOT NULL DEFAULT '',
			count   INTEGER NOT NULL DEFAULT 0,
			message TEXT NOT NULL DEFAULT '',
			ok      INTEGER NOT NULL DEFAULT 1
		)`,
		`CREATE INDEX IF NOT EXISTS idx_alerts_ts ON alerts(ts)`,
		`CREATE TABLE IF NOT EXISTS tail_state (
			path   TEXT PRIMARY KEY,
			inode  TEXT NOT NULL DEFAULT '',
			offset INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE TABLE IF NOT EXISTS meta (k TEXT PRIMARY KEY, v TEXT NOT NULL DEFAULT '')`,
	}
	for _, q := range stmts {
		if _, err := s.db.Exec(q); err != nil {
			return fmt.Errorf("建表失败: %w\nSQL: %s", err, q)
		}
	}
	if err := s.migrateDeviceKey(); err != nil {
		return err
	}
	if err := s.ensureColumn("devices", "mac", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	return s.repairDevicesOnce()
}

// ensureColumn 给老库补列（SQLite 没有 ADD COLUMN IF NOT EXISTS）
func (s *Store) ensureColumn(table, column, def string) error {
	rows, err := s.db.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return err
	}
	found := false
	for rows.Next() {
		var cid, notnull, pk int
		var name, ctype string
		var dflt any
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			rows.Close()
			return err
		}
		if name == column {
			found = true
		}
	}
	rows.Close()
	if found {
		return nil
	}
	_, err = s.db.Exec(`ALTER TABLE ` + table + ` ADD COLUMN ` + column + ` ` + def)
	return err
}

// repairDevicesOnce 用明细日志重算一次 devices 表。
// 早期版本按 host 聚合，同名不同 IP 的计数被并到一行、另一台根本没记录；
// 这里按 (host, ip) 全量重算，并保留已有的别名 / 备注 / 静音设置。
func (s *Store) repairDevicesOnce() error {
	var v string
	if err := s.db.QueryRow(`SELECT v FROM meta WHERE k='devices_rebuilt_v2'`).Scan(&v); err == nil && v == "1" {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmts := []string{
		`DROP TABLE IF EXISTS dev_keep`,
		`CREATE TEMP TABLE dev_keep AS SELECT host, ip, alias, note, muted FROM devices`,
		`DELETE FROM devices`,
		`INSERT INTO devices(host,ip,first_ts,last_ts,n)
			SELECT host, ip, MIN(ts), MAX(ts), COUNT(*) FROM logs GROUP BY host, ip`,
		`UPDATE devices SET
			alias=COALESCE((SELECT k.alias FROM dev_keep k WHERE k.host=devices.host AND k.ip=devices.ip), ''),
			note=COALESCE((SELECT k.note  FROM dev_keep k WHERE k.host=devices.host AND k.ip=devices.ip), ''),
			muted=COALESCE((SELECT k.muted FROM dev_keep k WHERE k.host=devices.host AND k.ip=devices.ip), 0)
			WHERE EXISTS (SELECT 1 FROM dev_keep k WHERE k.host=devices.host AND k.ip=devices.ip)`,
		`DROP TABLE dev_keep`,
		`INSERT OR REPLACE INTO meta(k,v) VALUES('devices_rebuilt_v2','1')`,
	}
	for _, q := range stmts {
		if _, err := tx.Exec(q); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.RefreshMuted()
	log.Printf("devices 已按 (host, ip) 全量重算")
	return nil
}

// migrateDeviceKey 把老库的 devices（主键只有 host）重建为 (host, ip) 联合主键。
// 同名不同 IP 的设备原先会被合并成一行、IP 被最后上报的覆盖，这里一次性拆开。
func (s *Store) migrateDeviceKey() error {
	rows, err := s.db.Query(`PRAGMA table_info(devices)`)
	if err != nil {
		return err
	}
	pkCols := 0
	for rows.Next() {
		var cid, notnull, pk int
		var name, ctype string
		var dflt any
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			rows.Close()
			return err
		}
		if pk > 0 {
			pkCols++
		}
	}
	rows.Close()
	if pkCols >= 2 {
		return nil // 已经是联合主键
	}

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmts := []string{
		`DROP TABLE IF EXISTS devices_new`,
		`CREATE TABLE devices_new (
			host     TEXT NOT NULL DEFAULT '',
			ip       TEXT NOT NULL DEFAULT '',
			first_ts INTEGER NOT NULL DEFAULT 0,
			last_ts  INTEGER NOT NULL DEFAULT 0,
			n        INTEGER NOT NULL DEFAULT 0,
			alias    TEXT NOT NULL DEFAULT '',
			note     TEXT NOT NULL DEFAULT '',
			muted    INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY(host, ip)
		)`,
		`INSERT OR REPLACE INTO devices_new(host,ip,first_ts,last_ts,n,alias,note,muted)
			SELECT host, ip, first_ts, last_ts, n, alias, note, muted FROM devices`,
		`DROP TABLE devices`,
		`ALTER TABLE devices_new RENAME TO devices`,
	}
	for _, q := range stmts {
		if _, err := tx.Exec(q); err != nil {
			return fmt.Errorf("迁移 devices 主键失败: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	log.Printf("devices 已迁移为 (host, ip) 联合主键")
	return nil
}

// ---------- 写入 ----------

// Add 投递一条日志；通道满时丢弃并计数（宁可丢日志也不拖垮 NAS）。
func (s *Store) Add(e Entry) bool {
	if s.closed.Load() {
		return false
	}
	select {
	case s.ch <- e:
		return true
	default:
		s.dropped.Add(1)
		return false
	}
}

func (s *Store) writer() {
	batch := make([]Entry, 0, 1024)
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()

	flush := func() {
		if len(batch) == 0 {
			return
		}
		if err := s.insertBatch(batch); err != nil {
			s.lastErr.Store(err.Error())
			log.Printf("写入失败: %v", err)
		}
		batch = batch[:0]
	}

	for {
		select {
		case e, ok := <-s.ch:
			if !ok {
				flush()
				return
			}
			batch = append(batch, e)
			if len(batch) >= 1024 {
				flush()
			}
		case <-tick.C:
			flush()
		}
	}
}

func (s *Store) insertBatch(batch []Entry) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmt, err := tx.Prepare(`INSERT INTO logs(ts,recv_ts,host,ip,app,facility,severity,proto,msg,raw)
		VALUES(?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	nowMs := time.Now().UnixMilli()
	// 同一台设备可能用不同主机名上报（GL-VB3600BE / .lan / console.gl-inet.com），
	// 归并后把「别名主机名 → 规范主机名」记在 host_canon，写入时直接改写，
	// 否则合并掉的旧行会被后续日志重新建出来，陷入来回拉锯。
	canon := map[string]string{}
	if rows, err := tx.Query(`SELECT host, canon FROM host_canon WHERE canon<>''`); err == nil {
		for rows.Next() {
			var h, c string
			if err := rows.Scan(&h, &c); err == nil {
				canon[h] = c
			}
		}
		rows.Close()
	}
	aggs := make(map[aggKey]*aggVal, 64)
	// 注意：这里必须按 (host, ip) 聚合。早先按 host 聚合时，同批里两台同名设备
	// 会被并成一条，IP 取最后一条、计数相加，导致设备页只剩一行。
	devs := make(map[devAgg]*devVal, 16)

	for i := range batch {
		e := &batch[i]
		ts := e.TS.UnixMilli()
		if e.TS.IsZero() {
			ts = nowMs
		}
		host := e.Host
		if host == "" {
			host = e.IP
		}
		if c, ok := canon[host]; ok && c != "" {
			host = c
		}
		raw := e.Raw
		if raw == e.Msg {
			raw = ""
		}
		if _, err := stmt.Exec(ts, nowMs, host, e.IP, e.App, e.Facility, e.Severity, e.Proto, e.Msg, raw); err != nil {
			return err
		}

		bucket := ts / 3600000 * 3600000
		k := aggKey{bucket: bucket, host: host, sev: e.Severity}
		if a := aggs[k]; a != nil {
			a.n++
			a.bytes += int64(len(e.Msg))
		} else {
			aggs[k] = &aggVal{n: 1, bytes: int64(len(e.Msg))}
		}

		dk := devAgg{host: host, ip: e.IP}
		if d := devs[dk]; d != nil {
			d.n++
			if ts > d.last {
				d.last = ts
			}
			if ts < d.first {
				d.first = ts
			}
		} else {
			devs[dk] = &devVal{ip: e.IP, first: ts, last: ts, n: 1}
		}
	}

	aggStmt, err := tx.Prepare(`INSERT INTO hourly(bucket,host,severity,n,bytes) VALUES(?,?,?,?,?)
		ON CONFLICT(bucket,host,severity) DO UPDATE SET n=n+excluded.n, bytes=bytes+excluded.bytes`)
	if err != nil {
		return err
	}
	defer aggStmt.Close()
	for k, v := range aggs {
		if _, err := aggStmt.Exec(k.bucket, k.host, k.sev, v.n, v.bytes); err != nil {
			return err
		}
	}

	devStmt, err := tx.Prepare(`INSERT INTO devices(host,ip,first_ts,last_ts,n) VALUES(?,?,?,?,?)
		ON CONFLICT(host,ip) DO UPDATE SET
			last_ts=MAX(devices.last_ts, excluded.last_ts),
			first_ts=CASE WHEN devices.first_ts=0 THEN excluded.first_ts ELSE MIN(devices.first_ts, excluded.first_ts) END,
			n=devices.n+excluded.n`)
	if err != nil {
		return err
	}
	defer devStmt.Close()
	ipStmt, err := tx.Prepare(`INSERT INTO device_ips(host,ip,mac,first_ts,last_ts,n) VALUES(?,?,'',?,?,?)
		ON CONFLICT(host,ip) DO UPDATE SET
			first_ts=CASE WHEN device_ips.first_ts=0 THEN excluded.first_ts ELSE MIN(device_ips.first_ts, excluded.first_ts) END,
			last_ts=MAX(device_ips.last_ts, excluded.last_ts),
			n=device_ips.n+excluded.n`)
	if err != nil {
		return err
	}
	defer ipStmt.Close()
	for dk, d := range devs {
		if _, err := devStmt.Exec(dk.host, dk.ip, d.first, d.last, d.n); err != nil {
			return err
		}
		if _, err := ipStmt.Exec(dk.host, dk.ip, d.first, d.last, d.n); err != nil {
			return err
		}
	}

	if err := tx.Commit(); err != nil {
		return err
	}
	s.ingested.Add(int64(len(batch)))
	s.bumpRate(len(batch))
	return nil
}

func (s *Store) bumpRate(n int) {
	sec := time.Now().Unix()
	s.rateMu.Lock()
	if sec != s.rateAt {
		if s.rateAt == 0 || sec-s.rateAt >= 60 {
			for i := range s.rate {
				s.rate[i] = 0
			}
		} else {
			for t := s.rateAt + 1; t <= sec; t++ {
				s.rate[int(t%60)] = 0
			}
		}
		s.rateAt = sec
	}
	s.rate[int(sec%60)] += int64(n)
	s.rateMu.Unlock()
}

// RatePerSec 取最近 10 秒的平均入库速率，避免瞬时抖动
func (s *Store) RatePerSec() float64 {
	s.rateMu.Lock()
	defer s.rateMu.Unlock()
	now := time.Now().Unix()
	if s.rateAt == 0 || now-s.rateAt >= 60 {
		return 0
	}
	var sum int64
	for i := int64(0); i < 10; i++ {
		sum += s.rate[int((now-i)%60)]
	}
	return float64(sum) / 10.0
}

// ---------- 检索 ----------

type DevRef struct {
	Host string
	IP   string
}

type Filter struct {
	From, To   int64
	Hosts      []string
	Devs       []DevRef
	Severities []int
	Q         string
	Regex     bool
	Limit     int
	Offset    int
}

const (
	maxLimit  = 500
	regexScan = 20000
)

func escapeLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

func quoteFTS(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

// splitTerms 按空白切词，支持用双引号包住含空格的短语。
func splitTerms(q string) []string {
	var out []string
	var cur strings.Builder
	inQuote := false
	for _, r := range q {
		switch {
		case r == '"':
			inQuote = !inQuote
			if !inQuote && cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
		case (r == ' ' || r == '\t' || r == '\n') && !inQuote:
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteRune(r)
		}
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

func (f Filter) where(withKeyword bool) (string, []any) {
	var cond []string
	var args []any
	if f.From > 0 {
		cond = append(cond, "l.ts >= ?")
		args = append(args, f.From)
	}
	if f.To > 0 {
		cond = append(cond, "l.ts <= ?")
		args = append(args, f.To)
	}
	if len(f.Devs) > 0 {
		ors := make([]string, 0, len(f.Devs))
		for _, d := range f.Devs {
			if d.IP != "" {
				ors = append(ors, "(l.host=? AND l.ip=?)")
				args = append(args, d.Host, d.IP)
			} else {
				ors = append(ors, "l.host=?")
				args = append(args, d.Host)
			}
		}
		cond = append(cond, "("+strings.Join(ors, " OR ")+")")
	}
	if len(f.Hosts) > 0 {
		hs := make([]string, 0, len(f.Hosts))
		for _, h := range f.Hosts {
			if h != "" {
				hs = append(hs, h)
			}
		}
		if len(hs) > 0 {
			cond = append(cond, "(l.host IN ("+placeholders(len(hs))+") OR l.ip IN ("+placeholders(len(hs))+"))")
			for _, h := range hs {
				args = append(args, h)
			}
			for _, h := range hs {
				args = append(args, h)
			}
		}
	}
	if len(f.Severities) > 0 {
		ph := make([]string, len(f.Severities))
		for i, s := range f.Severities {
			ph[i] = "?"
			args = append(args, s)
		}
		cond = append(cond, "l.severity IN ("+strings.Join(ph, ",")+")")
	}
	if withKeyword && f.Q != "" && !f.Regex {
		for _, t := range splitTerms(f.Q) {
			if utf8.RuneCountInString(t) >= 3 {
				cond = append(cond, "l.id IN (SELECT rowid FROM logs_fts WHERE logs_fts MATCH ?)")
				args = append(args, quoteFTS(t))
			} else {
				cond = append(cond, `l.msg LIKE ? ESCAPE '\'`)
				args = append(args, "%"+escapeLike(t)+"%")
			}
		}
	}
	if len(cond) == 0 {
		return "", nil
	}
	return " WHERE " + strings.Join(cond, " AND "), args
}

func placeholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

// Search 返回最近 limit 条匹配记录，hasMore 表示后面还有。
func (s *Store) Search(f Filter) ([]Entry, bool, error) {
	if f.Limit <= 0 || f.Limit > maxLimit {
		f.Limit = 100
	}
	if f.Offset < 0 {
		f.Offset = 0
	}
	if f.Regex && f.Q != "" {
		return s.searchRegex(f)
	}
	where, args := f.where(true)
	q := `SELECT l.id,l.ts,l.host,l.ip,l.app,l.facility,l.severity,l.proto,l.msg
		FROM logs l` + where + ` ORDER BY l.ts DESC, l.id DESC LIMIT ? OFFSET ?`
	args = append(args, f.Limit+1, f.Offset)
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	out, err := scanEntries(rows, f.Limit+1)
	if err != nil {
		return nil, false, err
	}
	hasMore := len(out) > f.Limit
	if hasMore {
		out = out[:f.Limit]
	}
	return out, hasMore, nil
}

// Since 用于实时视图的轮询兜底：返回 id 大于 afterID 的新日志（按时间正序）。
func (s *Store) Since(afterID int64, f Filter, limit int) ([]Entry, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	f.Regex = false
	where, args := f.where(true)
	if afterID > 0 {
		if where == "" {
			where = " WHERE l.id > ?"
		} else {
			where += " AND l.id > ?"
		}
		args = append(args, afterID)
	}
	q := `SELECT l.id,l.ts,l.host,l.ip,l.app,l.facility,l.severity,l.proto,l.msg
		FROM logs l` + where + ` ORDER BY l.id ASC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanEntries(rows, limit)
}

func (s *Store) searchRegex(f Filter) ([]Entry, bool, error) {	re, err := compileRegex(f.Q)
	if err != nil {
		return nil, false, err
	}
	// 正则无法走索引：先用时间/设备/级别过滤，再在 Go 侧逐条匹配，扫描量设上限
	ff := f
	ff.Q = ""
	ff.Regex = false
	where, args := ff.where(false)
	q := `SELECT l.id,l.ts,l.host,l.ip,l.app,l.facility,l.severity,l.proto,l.msg
		FROM logs l` + where + ` ORDER BY l.ts DESC LIMIT ?`
	args = append(args, regexScan)
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	all, err := scanEntries(rows, regexScan)
	if err != nil {
		return nil, false, err
	}
	out := make([]Entry, 0, f.Limit)
	skipped := 0
	for _, e := range all {
		if !re.MatchString(e.Msg) {
			continue
		}
		if skipped < f.Offset {
			skipped++
			continue
		}
		out = append(out, e)
		if len(out) > f.Limit {
			break
		}
	}
	hasMore := len(out) > f.Limit
	if hasMore {
		out = out[:f.Limit]
	}
	return out, hasMore, nil
}

func scanEntries(rows *sql.Rows, capHint int) ([]Entry, error) {
	out := make([]Entry, 0, capHint)
	for rows.Next() {
		var (
			e                    Entry
			ts                   int64
			host, ip, app, proto string
			msg                  string
			fac, sev             int
		)
		if err := rows.Scan(&e.ID, &ts, &host, &ip, &app, &fac, &sev, &proto, &msg); err != nil {
			return nil, err
		}
		e.TS = time.UnixMilli(ts)
		e.TSMs = ts
		e.Host, e.IP, e.App, e.Proto = host, ip, app, proto
		e.Facility, e.Severity, e.Msg = fac, sev, msg
		out = append(out, e)
	}
	return out, rows.Err()
}

// StreamRows 把匹配的日志逐条回调出去，不设条数上限。
// 导出走这个接口：单条查询 + 顺序读，避免 OFFSET 深翻页。
func (s *Store) StreamRows(f Filter, re *regexp.Regexp, fn func(Entry) error) error {
	var where string
	var args []any
	if re != nil {
		ff := f
		ff.Q = ""
		ff.Regex = false
		where, args = ff.where(false)
	} else {
		where, args = f.where(true)
	}
	q := `SELECT l.id,l.ts,l.host,l.ip,l.app,l.facility,l.severity,l.proto,l.msg
		FROM logs l` + where + ` ORDER BY l.ts DESC, l.id DESC`
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			e                    Entry
			ts                   int64
			host, ip, app, proto string
			msg                  string
			fac, sev             int
		)
		if err := rows.Scan(&e.ID, &ts, &host, &ip, &app, &fac, &sev, &proto, &msg); err != nil {
			return err
		}
		e.TS, e.TSMs = time.UnixMilli(ts), ts
		e.Host, e.IP, e.App, e.Proto = host, ip, app, proto
		e.Facility, e.Severity, e.Msg = fac, sev, msg
		if re != nil && !re.MatchString(msg) {
			continue
		}
		if err := fn(e); err != nil {
			return err
		}
	}
	return rows.Err()
}

// QueryRange 返回某组筛选条件下最早/最晚一条日志的时间（用于导出文件名）
func (s *Store) QueryRange(f Filter) (int64, int64) {
	where, args := f.where(false)
	var mn, mx sql.NullInt64
	q := `SELECT MIN(l.ts), MAX(l.ts) FROM logs l` + where
	if err := s.db.QueryRow(q, args...).Scan(&mn, &mx); err != nil {
		return 0, 0
	}
	return mn.Int64, mx.Int64
}

// ---------- 统计 ----------

type Bucket struct {
	T int64 `json:"t"`
	N int64 `json:"n"`
}

type HostCount struct {
	Host string  `json:"host"`
	IP   string  `json:"ip"`
	N    int64   `json:"n"`
	Last int64   `json:"last"`
	Share float64 `json:"share"`
}

type Overview struct {
	Total     int64        `json:"total"`
	Today     int64        `json:"today"`
	Last24    int64        `json:"last24"`
	Hosts     int64        `json:"hosts"`
	DBSizeMB  float64      `json:"db_size_mb"`
	Rate      float64      `json:"rate"`
	Dropped   int64        `json:"dropped"`
	Buckets   []Bucket     `json:"buckets"`
	Severity  map[int]int64 `json:"severity"`
	TopHosts  []HostCount  `json:"top_hosts"`
	Recent    []Entry      `json:"recent"`
	Retention int          `json:"retention_days"`
	MaxDBMB   int          `json:"max_db_mb"`
}

func (s *Store) Overview() (*Overview, error) {
	now := time.Now()
	todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).UnixMilli()
	dayAgo := now.Add(-24 * time.Hour).UnixMilli()

	o := &Overview{Severity: map[int]int64{}, Retention: 30, MaxDBMB: 8192}

	if err := s.db.QueryRow(`SELECT COALESCE(SUM(n),0) FROM hourly`).Scan(&o.Total); err != nil {
		return nil, err
	}
	if err := s.db.QueryRow(`SELECT COALESCE(SUM(n),0) FROM hourly WHERE bucket>=?`, todayStart).Scan(&o.Today); err != nil {
		return nil, err
	}
	if err := s.db.QueryRow(`SELECT COALESCE(SUM(n),0) FROM hourly WHERE bucket>=?`, dayAgo).Scan(&o.Last24); err != nil {
		return nil, err
	}
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM devices`).Scan(&o.Hosts); err != nil {
		return nil, err
	}

	// 24 小时逐小时桶
	rows, err := s.db.Query(`SELECT bucket, SUM(n) FROM hourly WHERE bucket>=? GROUP BY bucket ORDER BY bucket`, dayAgo-3600000)
	if err != nil {
		return nil, err
	}
	byHour := map[int64]int64{}
	for rows.Next() {
		var b, n int64
		if err := rows.Scan(&b, &n); err != nil {
			rows.Close()
			return nil, err
		}
		byHour[b] = n
	}
	rows.Close()
	hourStart := time.Date(now.Year(), now.Month(), now.Day(), now.Hour(), 0, 0, 0, now.Location()).Add(-23 * time.Hour)
	for i := 0; i < 24; i++ {
		t := hourStart.Add(time.Duration(i) * time.Hour)
		o.Buckets = append(o.Buckets, Bucket{T: t.UnixMilli(), N: byHour[t.UnixMilli()]})
	}

	// 级别分布（24h）
	rows, err = s.db.Query(`SELECT severity, SUM(n) FROM hourly WHERE bucket>=? GROUP BY severity`, dayAgo)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var sev int
		var n int64
		if err := rows.Scan(&sev, &n); err != nil {
			rows.Close()
			return nil, err
		}
		o.Severity[sev] = n
	}
	rows.Close()

	// 设备 Top
	rows, err = s.db.Query(`SELECT host, ip, n, last_ts FROM devices ORDER BY n DESC LIMIT 8`)
	if err != nil {
		return nil, err
	}
	var topN int64
	for rows.Next() {
		var h HostCount
		if err := rows.Scan(&h.Host, &h.IP, &h.N, &h.Last); err != nil {
			rows.Close()
			return nil, err
		}
		if h.N > topN {
			topN = h.N
		}
		o.TopHosts = append(o.TopHosts, h)
	}
	rows.Close()
	for i := range o.TopHosts {
		if topN > 0 {
			o.TopHosts[i].Share = float64(o.TopHosts[i].N) / float64(topN)
		}
	}

	// 最近错误
	recent, _, err := s.Search(Filter{Limit: 12, Severities: []int{0, 1, 2, 3}})
	if err == nil {
		o.Recent = recent
	}

	o.Rate = s.RatePerSec()
	o.Dropped = s.dropped.Load()
	o.DBSizeMB = dbSizeMB(dbPath())
	cfg := getCfg()
	o.Retention = cfg.RetentionDays
	o.MaxDBMB = cfg.MaxDBMB
	return o, nil
}

func dbSizeMB(path string) float64 {
	var total int64
	for _, p := range []string{path, path + "-wal", path + "-shm"} {
		if fi, err := os.Stat(p); err == nil {
			total += fi.Size()
		}
	}
	return float64(total) / (1024 * 1024)
}

// ---------- 设备 ----------

// deviceKey 是设备在接口层与前端使用的唯一标识：
// 同名不同 IP 靠 "@ip" 区分，host 与 ip 相同（设备没报主机名）时退化成单个值。
func deviceKey(host, ip string) string {
	host = strings.TrimSpace(host)
	ip = strings.TrimSpace(ip)
	switch {
	case host == "":
		return ip
	case ip == "" || host == ip:
		return host
	}
	return host + "@" + ip
}

// parseDeviceKey 把 key 反解成 (host, ip)
func parseDeviceKey(key string) (string, string) {
	key = strings.TrimSpace(key)
	if i := strings.LastIndexByte(key, '@'); i > 0 {
		return key[:i], key[i+1:]
	}
	return key, ""
}

type Device struct {
	Key      string   `json:"key"`
	Host     string   `json:"host"`
	IP       string   `json:"ip"`
	MAC      string   `json:"mac"`
	First    int64    `json:"first_ts"`
	Last     int64    `json:"last_ts"`
	N        int64    `json:"n"`
	Alias    string   `json:"alias"`
	Note     string   `json:"note"`
	Muted    bool     `json:"muted"`
	IPs      []string `json:"ips,omitempty"` // 这台设备用过的 IP（含当前）
}

func (s *Store) Devices() ([]Device, error) {
	rows, err := s.db.Query(`SELECT host, ip, mac, first_ts, last_ts, n, alias, note, muted FROM devices ORDER BY last_ts DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Device{}
	for rows.Next() {
		var d Device
		var muted int
		if err := rows.Scan(&d.Host, &d.IP, &d.MAC, &d.First, &d.Last, &d.N, &d.Alias, &d.Note, &muted); err != nil {
			return nil, err
		}
		d.Muted = muted != 0
		d.Key = deviceKey(d.Host, d.IP)
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// 补上每台设备用过的 IP（换过 IP 的会在历史表里留下记录）
	for i := range out {
		hist, _ := s.deviceIPHistory(out[i].Host, out[i].MAC)
		if len(hist) > 0 {
			out[i].IPs = hist
		}
	}
	return out, nil
}



// CountDevices 返回筛选范围内涉及的设备数（用于决定「全部导出」要不要拆包）
func (s *Store) CountDevices(f Filter) int64 {
	if len(f.Devs) > 0 {
		return int64(len(f.Devs))
	}
	if len(f.Hosts) > 0 {
		ph := make([]string, len(f.Hosts))
		args := make([]any, len(f.Hosts))
		for i, h := range f.Hosts {
			ph[i] = "?"
			args[i] = h
		}
		var n int64
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM devices WHERE host IN (`+strings.Join(ph, ",")+`)`, args...).Scan(&n)
		return n
	}
	var n int64
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM devices`).Scan(&n)
	return n
}

// DeviceLabel 返回设备展示名（优先别名；同名时调用方自己加 IP 区分）
func (s *Store) DeviceLabel(host string) string {
	var alias string
	if err := s.db.QueryRow(`SELECT alias FROM devices WHERE host=? AND alias<>'' LIMIT 1`, host).Scan(&alias); err == nil && alias != "" {
		return alias
	}
	return host
}

func (s *Store) UpdateDevice(host, ip, alias, note string, muted bool) error {
	m := 0
	if muted {
		m = 1
	}
	_, err := s.db.Exec(`UPDATE devices SET alias=?, note=?, muted=? WHERE host=? AND ip=?`, alias, note, m, host, ip)
	s.RefreshMuted()
	return err
}

func (s *Store) DeleteDevice(host, ip string) error {
	if ip != "" {
		_, err := s.db.Exec(`DELETE FROM devices WHERE host=? AND ip=?`, host, ip)
		return err
	}
	_, err := s.db.Exec(`DELETE FROM devices WHERE host=?`, host)
	return err
}

// DeleteDeviceLogs 删除某台设备（host+ip）的全部日志与聚合记录，返回删除条数。
// ip 为空时按主机名删（兼容老调用）。
func (s *Store) DeleteDeviceLogs(host, ip string) (int64, error) {
	cond := `host=?`
	args := []any{host}
	if ip != "" {
		cond = `host=? AND ip=?`
		args = append(args, ip)
	}
	var total int64
	for i := 0; i < 400; i++ {
		res, err := s.db.Exec(`DELETE FROM logs WHERE id IN (SELECT id FROM logs WHERE `+cond+` LIMIT 2000)`, args...)
		if err != nil {
			return total, err
		}
		n, _ := res.RowsAffected()
		total += n
		if n == 0 {
			break
		}
	}
	// hourly 没有 ip 维度：删完日志后按该 host 剩余日志重算，避免误删同名另一台的统计
	if _, err := s.db.Exec(`DELETE FROM hourly WHERE host=?`, host); err != nil {
		return total, err
	}
	if _, err := s.db.Exec(`INSERT INTO hourly(bucket,host,severity,n,bytes)
		SELECT ts/3600000*3600000, host, severity, COUNT(*), SUM(LENGTH(msg)) FROM logs
		WHERE host=? GROUP BY 1,2`, host); err != nil {
		return total, err
	}
	if ip != "" {
		if _, err := s.db.Exec(`DELETE FROM devices WHERE host=? AND ip=?`, host, ip); err != nil {
			return total, err
		}
	} else {
		if _, err := s.db.Exec(`DELETE FROM devices WHERE host=?`, host); err != nil {
			return total, err
		}
	}
	return total, nil
}

// ---------- 维护 ----------

// EnforceRetention 按天数与容量双重上限裁剪数据。
func (s *Store) EnforceRetention(days, maxMB int) (int64, error) {
	if days <= 0 {
		days = 30
	}
	cutoff := time.Now().AddDate(0, 0, -days).UnixMilli()
	var total int64
	for i := 0; i < 200; i++ {
		res, err := s.db.Exec(`DELETE FROM logs WHERE id IN (SELECT id FROM logs WHERE ts < ? LIMIT 5000)`, cutoff)
		if err != nil {
			return total, err
		}
		n, _ := res.RowsAffected()
		total += n
		if n == 0 {
			break
		}
	}
	if _, err := s.db.Exec(`DELETE FROM hourly WHERE bucket < ?`, cutoff/3600000*3600000); err != nil {
		return total, err
	}

	// 容量上限：超了就继续删最旧的
	if maxMB > 0 {
		for i := 0; i < 200; i++ {
			if dbSizeMB(dbPath()) <= float64(maxMB) {
				break
			}
			res, err := s.db.Exec(`DELETE FROM logs WHERE id IN (SELECT id FROM logs WHERE id IN (SELECT id FROM logs ORDER BY ts ASC LIMIT 5000))`)
			if err != nil {
				return total, err
			}
			n, _ := res.RowsAffected()
			total += n
			if n == 0 {
				break
			}
		}
	}
	if total > 0 {
		_, _ = s.db.Exec(`PRAGMA incremental_vacuum(2000)`)
		_, _ = s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	}
	return total, nil
}

func (s *Store) ClearAll() error {
	for _, q := range []string{
		`DELETE FROM logs`, `DELETE FROM hourly`, `DELETE FROM devices`,
		`DELETE FROM alerts`, `DELETE FROM tail_state`,
	} {
		if _, err := s.db.Exec(q); err != nil {
			return err
		}
	}
	// 外部内容表不能直接 DELETE，用 rebuild 让索引与正文保持一致
	_, _ = s.db.Exec(`INSERT INTO logs_fts(logs_fts) VALUES('rebuild')`)
	_, _ = s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	_, _ = s.db.Exec(`VACUUM`)
	_, _ = s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	s.RefreshMuted()
	return nil
}

var errVacuumBusy = errors.New("正在压缩，请稍候")

// Vacuum 压缩数据库：先 checkpoint 收掉 WAL，再 VACUUM，最后再 checkpoint 截断 WAL。
// 必须防重入——VACUUM 会把整个库重写一遍，连点多次会把 WAL 越写越大。
func (s *Store) Vacuum() (before, after float64, err error) {
	if !s.vacuuming.CompareAndSwap(false, true) {
		return 0, 0, errVacuumBusy
	}
	defer s.vacuuming.Store(false)

	p := dbPath()
	before = dbSizeMB(p)
	_, _ = s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	if _, err = s.db.Exec(`VACUUM`); err != nil {
		return before, dbSizeMB(p), err
	}
	_, _ = s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	_, _ = s.db.Exec(`PRAGMA optimize`)
	after = dbSizeMB(p)
	return before, after, nil
}

// checkpointWAL 把 WAL 落盘并截断（后台定期调用，避免 WAL 无限增长）
func (s *Store) checkpointWAL() {
	_, _ = s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
}

// WALSizeMB 返回 -wal 文件当前大小
func (s *Store) WALSizeMB() float64 {
	fi, err := os.Stat(dbPath() + "-wal")
	if err != nil {
		return 0
	}
	return float64(fi.Size()) / (1024 * 1024)
}

func (s *Store) Stats() (map[string]any, error) {
	out := map[string]any{
		"db_size_mb": dbSizeMB(dbPath()),
		"ingested":   s.ingested.Load(),
		"dropped":    s.dropped.Load(),
		"rate":       s.RatePerSec(),
		"queue":      len(s.ch),
	}
	if v := s.lastErr.Load(); v != nil {
		out["last_error"] = v.(string)
	}
	var logs int64
	if err := s.db.QueryRow(`SELECT COALESCE(SUM(n),0) FROM hourly`).Scan(&logs); err == nil {
		out["rows"] = logs
	}
	var alerts int64
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM alerts`).Scan(&alerts)
	out["alerts"] = alerts
	return out, nil
}

func (s *Store) Close() error {
	if s.closed.Swap(true) {
		return nil
	}
	close(s.ch)
	time.Sleep(400 * time.Millisecond)
	_, _ = s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	return s.db.Close()
}

var errNotFound = errors.New("not found")
