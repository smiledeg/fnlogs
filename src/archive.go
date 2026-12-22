package main

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"database/sql"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// 归档 = 把冷数据从生产库迁走，主库只留活跃数据。
//   - 时间触发（早于 N 天）：直接写 .log 文本，方便 grep / 导入别处
//   - 容量触发（超过 N MB）：写 .log 再打成 .tar.gz，省空间
// 两种格式都能在界面上检索，归档不等于"删掉就查不到"。

const archiveBatch = 5000

// manualThreshMB 手动「立即归档」的触发线：主库超过它就用压缩包搬老日志
const manualThreshMB = 100.0

type ArchiveFile struct {
	Name   string  `json:"name"`
	SizeMB float64 `json:"size_mb"`
	Rows   int64   `json:"rows"`
	From   int64   `json:"from_ts"`
	To     int64   `json:"to_ts"`
	Mtime  int64   `json:"mtime"`
	Format string  `json:"format"`
}

type ArchiveResult struct {
	Ran     bool    `json:"ran"`
	Reason  string  `json:"reason"`
	Rows    int64   `json:"rows"`
	File    string  `json:"file"`
	FreedMB float64 `json:"freed_mb"`
	FromTS  int64   `json:"from_ts"`
	ToTS    int64   `json:"to_ts"`
	Format  string  `json:"format"`
}

func ArchiveDir(cfg Config) string {
	if strings.TrimSpace(cfg.ArchiveDir) != "" {
		return filepath.Clean(cfg.ArchiveDir)
	}
	return filepath.Join(varDir, "archive")
}

func (s *Store) metaInt(k string) int64 {
	var v string
	if err := s.db.QueryRow(`SELECT v FROM meta WHERE k=?`, k).Scan(&v); err != nil {
		return 0
	}
	n, _ := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
	return n
}

// optimizeFTS 合并 FTS5 的段。
// FTS5 的删除是逻辑删除：不合并的话，被搬走的正文残骸会一直占着索引空间
// （实测 92 万条归档后仍占 372 MB，主库只剩 1.9 MB 数据）。
func (s *Store) optimizeFTS() {
	if _, err := s.db.Exec(`INSERT INTO logs_fts(logs_fts) VALUES('optimize')`); err != nil {
		log.Printf("合并全文索引失败（忽略）: %v", err)
	}
}

func (s *Store) ClearArchiveCooldown() {
	_, _ = s.db.Exec(`DELETE FROM meta WHERE k='archive_cooldown'`)
}

func (s *Store) ArchiveNeeded(cfg Config, now time.Time) (bool, string) {
	if !cfg.ArchiveEnable {
		return false, ""
	}
	if cfg.ArchiveAfterDays > 0 {
		cut := now.Add(-time.Duration(cfg.ArchiveAfterDays) * 24 * time.Hour).UnixMilli()
		var n int64
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM logs WHERE ts < ? LIMIT 1`, cut).Scan(&n)
		if n > 0 {
			return true, fmt.Sprintf("存在早于 %d 天的日志", cfg.ArchiveAfterDays)
		}
	}
	if cfg.ArchiveAfterMB > 0 && s.metaInt("archive_cooldown") <= now.UnixMilli() {
		if usedMB, _ := s.UsedMB(); usedMB > float64(cfg.ArchiveAfterMB) {
			return true, fmt.Sprintf("主库 %.0f MB 超过阈值 %d MB", usedMB, cfg.ArchiveAfterMB)
		}
	}
	return false, ""
}

// ---------- 写归档文本 ----------

func archiveLine(ts int64, host, ip, app string, facility, severity int, proto, msg string) string {
	return strings.Join([]string{
		time.UnixMilli(ts).Format("2006-01-02T15:04:05.000-07:00"),
		host, ip, app,
		strconv.Itoa(facility), strconv.Itoa(severity), proto,
		strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(msg, "\r", " "), "\n", " "), "\t", " "),
	}, "\t")
}

func parseInt64(s string) int64 {
	n, _ := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	return n
}

// archivePass 把符合条件的日志写成 .log（可按需再压成 .tar.gz），边写边删。
type archivePass struct {
	dir       string
	compress  bool
	where     string
	limitRows int64
	db        *sql.DB
}

func (p *archivePass) run() (name string, rows int64, fromTS, toTS int64, err error) {
	if err := os.MkdirAll(p.dir, 0o750); err != nil {
		return "", 0, 0, 0, err
	}
	tmp := filepath.Join(p.dir, fmt.Sprintf(".building-%d.log", time.Now().UnixNano()))
	body := tmp + ".body"
	f, err := os.Create(body)
	if err != nil {
		return "", 0, 0, 0, err
	}
	bw := bufio.NewWriterSize(f, 1<<20)

	moved := int64(0)
	for i := 0; i < 400; i++ {
		want := archiveBatch
		if p.limitRows > 0 && p.limitRows-moved < int64(want) {
			want = int(p.limitRows - moved)
		}
		if want <= 0 {
			break
		}
		qrows, qerr := p.db.Query(`SELECT id,ts,host,ip,app,facility,severity,proto,msg FROM logs WHERE `+
			p.where+` ORDER BY ts ASC LIMIT ?`, want)
		if qerr != nil {
			f.Close()
			os.Remove(body)
			return "", 0, 0, 0, qerr
		}
		ids := make([]string, 0, want)
		batch := int64(0)
		for qrows.Next() {
			var id, ts int64
			var host, ip, app, proto, msg string
			var fac, sev int
			if err := qrows.Scan(&id, &ts, &host, &ip, &app, &fac, &sev, &proto, &msg); err != nil {
				continue
			}
			if fromTS == 0 || ts < fromTS {
				fromTS = ts
			}
			if ts > toTS {
				toTS = ts
			}
			bw.WriteString(archiveLine(ts, host, ip, app, fac, sev, proto, msg))
			bw.WriteByte('\n')
			ids = append(ids, strconv.FormatInt(id, 10))
			batch++
		}
		qrows.Close()
		if batch == 0 {
			break
		}
		if _, err := p.db.Exec(`DELETE FROM logs WHERE id IN (` + strings.Join(ids, ",") + `)`); err != nil {
			f.Close()
			os.Remove(body)
			return "", 0, 0, 0, err
		}
		moved += batch
		if p.limitRows > 0 && moved >= p.limitRows {
			break
		}
	}

	if err := bw.Flush(); err != nil {
		f.Close()
		os.Remove(body)
		return "", 0, 0, 0, err
	}
	f.Close()
	if moved == 0 {
		os.Remove(body)
		return "", 0, 0, 0, nil
	}

	// 加上文件头（行数与时间范围），写成最终的 .log
	if err := writeWithHeader(body, tmp, moved, fromTS, toTS); err != nil {
		os.Remove(body)
		return "", 0, 0, 0, err
	}
	os.Remove(body)

	base := fmt.Sprintf("fnlogs-%s_%s",
		time.UnixMilli(fromTS).Format("20060102-1504"),
		time.UnixMilli(toTS).Format("20060102-1504"))
	if p.compress {
		name = base + ".tar.gz"
		if err := compressLog(tmp, filepath.Join(p.dir, name), base+".log"); err != nil {
			os.Remove(tmp)
			return "", 0, 0, 0, err
		}
		os.Remove(tmp)
	} else {
		name = base + ".log"
		if err := os.Rename(tmp, filepath.Join(p.dir, name)); err != nil {
			os.Remove(tmp)
			return "", 0, 0, 0, err
		}
	}
	return name, moved, fromTS, toTS, nil
}

// writeWithHeader 把正文文件加上注释头，写到目标路径
func writeWithHeader(body, dst string, rows, fromTS, toTS int64) error {
	in, err := os.Open(body)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()
	fmt.Fprintf(out, "# fnlogs archive\n# rows: %d\n# from: %s\n# to: %s\n",
		rows, time.UnixMilli(fromTS).Format(time.RFC3339), time.UnixMilli(toTS).Format(time.RFC3339))
	_, err = io.Copy(out, in)
	return err
}

func compressLog(src, dst, entryName string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	fi, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	gz := gzip.NewWriter(out)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: entryName, Mode: 0o644, Size: fi.Size(), ModTime: fi.ModTime()}); err != nil {
		gz.Close()
		out.Close()
		return err
	}
	if _, err := io.Copy(tw, in); err != nil {
		gz.Close()
		out.Close()
		return err
	}
	if err := tw.Close(); err != nil {
		out.Close()
		return err
	}
	if err := gz.Close(); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// ArchiveRun 执行一次归档：
//  1. 早于 N 天的日志 → 纯 .log
//  2. 仍超容量 → 按行数定额搬最老的 → .tar.gz
// manual=true 表示用户点了「立即归档」：不看阈值，主库超过 manualThreshMB 就用压缩包归档到 100MB 以下
func (s *Store) ArchiveRun(cfg Config, now time.Time, manual bool) (ArchiveResult, error) {
	res := ArchiveResult{}
	reason := ""
	if manual {
		usedMB, _ := s.UsedMB()
		if usedMB <= manualThreshMB {
			res.Reason = fmt.Sprintf("当前占用 %.0f MB，未超过 %.0f MB，无需归档", usedMB, manualThreshMB)
			return res, nil
		}
		reason = fmt.Sprintf("手动归档（主库 %.0f MB）", usedMB)
	} else {
		var need bool
		need, reason = s.ArchiveNeeded(cfg, now)
		if !need {
			return res, nil
		}
	}
	dir := ArchiveDir(cfg)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return res, fmt.Errorf("创建归档目录失败: %w", err)
	}

	files := []string{}
	if !manual && cfg.ArchiveAfterDays > 0 {
		cut := now.Add(-time.Duration(cfg.ArchiveAfterDays) * 24 * time.Hour).UnixMilli()
		p := &archivePass{dir: dir, compress: false, where: fmt.Sprintf("ts < %d", cut), db: s.db}
		name, rows, lo, hi, err := p.run()
		if err != nil {
			return res, err
		}
		if rows > 0 {
			s.recordArchive(name, rows, lo, hi, "log")
			files = append(files, name)
			res.Rows += rows
			res.FromTS, res.ToTS = lo, hi
			res.Format = "log"
			log.Printf("归档(时间)：%d 条 → %s", rows, name)
		}
	}

	if res.Rows > 0 {
		s.optimizeFTS() // 先合并，否则 used 被残骸撑大，容量判断会失真
	}

	if manual || cfg.ArchiveAfterMB > 0 {
		target := float64(cfg.ArchiveAfterMB) * 0.9
		if manual {
			target = manualThreshMB * 0.9 // 手动归档统一压到 ~90MB
		}
		used, _ := s.UsedMB()
		var totalRows int64
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM logs`).Scan(&totalRows)
		needMB := used - target
		if needMB > 0 && totalRows > 1 {
			rowsToMove := int64(float64(totalRows) * (needMB / used))
			if maxRows := totalRows * 9 / 10; rowsToMove > maxRows {
				rowsToMove = maxRows
			}
			if rowsToMove < 1 {
				rowsToMove = 1
			}
			log.Printf("归档(容量)：used=%.0fMB target=%.0fMB rows=%d 计划搬 %d 行", used, target, totalRows, rowsToMove)
			p := &archivePass{dir: dir, compress: true, where: "1=1", limitRows: rowsToMove, db: s.db}
			name, rows, lo, hi, err := p.run()
			if err != nil {
				return res, err
			}
			if rows > 0 {
				s.recordArchive(name, rows, lo, hi, "tar.gz")
				files = append(files, name)
				res.Rows += rows
				if res.FromTS == 0 || (lo > 0 && lo < res.FromTS) {
					res.FromTS = lo
				}
				if hi > res.ToTS {
					res.ToTS = hi
				}
				res.Format = "tar.gz"
				log.Printf("归档(容量)：实际搬 %d 行 → %s", rows, name)
			}
			var left int64
			_ = s.db.QueryRow(`SELECT COUNT(*) FROM (SELECT 1 FROM logs LIMIT 500)`).Scan(&left)
			if left < 500 {
				_, _ = s.db.Exec(`INSERT OR REPLACE INTO meta(k,v) VALUES('archive_cooldown',?)`,
					fmt.Sprint(time.Now().Add(time.Hour).UnixMilli()))
			}
		}
	}

	if res.Rows == 0 {
		return res, nil
	}

	// 归档只是把行删了，页还在库里：先合并 FTS 段，再压缩才能真正腾出空间
	s.optimizeFTS()
	if _, _, err := s.Vacuum(); err != nil {
		log.Printf("归档后压缩失败（可稍后手动压缩）: %v", err)
	}
	s.InvalidateRows()
	_, _ = s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	res.Ran = true
	res.Reason = reason
	if len(files) > 0 {
		res.File = strings.Join(files, ", ")
		if fi, err := os.Stat(filepath.Join(dir, files[len(files)-1])); err == nil {
			res.FreedMB = float64(fi.Size()) / 1048576
		}
	}
	return res, nil
}

func (s *Store) recordArchive(name string, rows, from, to int64, format string) {
	_, _ = s.db.Exec(`INSERT OR REPLACE INTO archives(name,rows,from_ts,to_ts,format,created)
		VALUES(?,?,?,?,?,?)`, name, rows, from, to, format, time.Now().UnixMilli())
}

// ---------- 列目录 ----------

func ListArchives(cfg Config) ([]ArchiveFile, error) {
	dir := ArchiveDir(cfg)
	ents, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return []ArchiveFile{}, nil
		}
		return nil, err
	}
	out := make([]ArchiveFile, 0, len(ents))
	for _, e := range ents {
		if e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		name := e.Name()
		var format string
		switch {
		case strings.HasSuffix(name, ".tar.gz"):
			format = "tar.gz"
		case strings.HasSuffix(name, ".log"):
			format = "log"
		case strings.HasSuffix(name, ".db"):
			format = "db"
		default:
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		af := ArchiveFile{Name: name, SizeMB: float64(fi.Size()) / 1048576,
			Mtime: fi.ModTime().UnixMilli(), Format: format}
		af.Rows, af.From, af.To = archiveMetaBundled(dir, name)
		out = append(out, af)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Mtime > out[j].Mtime })
	return out, nil
}

// archiveMetaBundled 从文件头（或旧版 .db）读条数与时间范围
func archiveMetaBundled(dir, name string) (rows, from, to int64) {
	full := filepath.Join(dir, name)
	if strings.HasSuffix(name, ".db") {
		if db, err := sql.Open("sqlite", "file:"+full+"?mode=ro&immutable=1"); err == nil {
			_ = db.QueryRow(`SELECT COUNT(*), COALESCE(MIN(ts),0), COALESCE(MAX(ts),0) FROM logs`).Scan(&rows, &from, &to)
			db.Close()
		}
		return
	}
	rc, err := openTextArchive(full)
	if err != nil {
		return
	}
	defer rc.Close()
	sc := bufio.NewScanner(rc)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for i := 0; i < 8 && sc.Scan(); i++ {
		line := sc.Text()
		if v, ok := strings.CutPrefix(line, "# rows: "); ok {
			rows = parseInt64(v)
		}
		if v, ok := strings.CutPrefix(line, "# from: "); ok {
			if t, err := time.Parse(time.RFC3339, v); err == nil {
				from = t.UnixMilli()
			}
		}
		if v, ok := strings.CutPrefix(line, "# to: "); ok {
			if t, err := time.Parse(time.RFC3339, v); err == nil {
				to = t.UnixMilli()
			}
		}
	}
	return
}

func openTextArchive(full string) (io.ReadCloser, error) {
	f, err := os.Open(full)
	if err != nil {
		return nil, err
	}
	if strings.HasSuffix(full, ".tar.gz") {
		gz, err := gzip.NewReader(f)
		if err != nil {
			f.Close()
			return nil, err
		}
		tr := tar.NewReader(gz)
		if _, err := tr.Next(); err != nil {
			gz.Close()
			f.Close()
			return nil, err
		}
		return readCloser{tr, func() error { gz.Close(); return f.Close() }}, nil
	}
	return f, nil
}

type readCloser struct {
	r io.Reader
	c func() error
}

func (rc readCloser) Read(p []byte) (int, error) { return rc.r.Read(p) }
func (rc readCloser) Close() error               { return rc.c() }

// ---------- 检索 ----------

// SearchArchive 在归档文件里检索：.log 直接读，.tar.gz 解压读，旧版 .db 走 SQL
func SearchArchive(cfg Config, name, q string, limit int) ([]map[string]any, int64, error) {
	name = filepath.Base(name)
	full := filepath.Join(ArchiveDir(cfg), name)
	if _, err := os.Stat(full); err != nil {
		return nil, 0, fmt.Errorf("归档文件不存在")
	}
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	if strings.HasSuffix(name, ".db") {
		return searchArchiveDB(full, q, limit)
	}

	rc, err := openTextArchive(full)
	if err != nil {
		return nil, 0, err
	}
	defer rc.Close()

	kw := strings.ToLower(strings.TrimSpace(q))
	var total int64
	kept := make([]map[string]any, 0, limit)
	sc := bufio.NewScanner(rc)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := sc.Text()
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.SplitN(line, "\t", 8)
		if len(parts) < 8 {
			continue
		}
		if kw != "" && !strings.Contains(strings.ToLower(parts[7]), kw) {
			continue
		}
		total++
		ts, _ := time.Parse("2006-01-02T15:04:05.000-07:00", parts[0])
		kept = append(kept, map[string]any{
			"ts": ts.UnixMilli(), "host": parts[1], "ip": parts[2], "app": parts[3],
			"facility": parseInt64(parts[4]), "severity": parseInt64(parts[5]),
			"proto": parts[6], "msg": parts[7],
		})
		if len(kept) > limit {
			kept = kept[1:]
		}
	}
	for i, j := 0, len(kept)-1; i < j; i, j = i+1, j-1 {
		kept[i], kept[j] = kept[j], kept[i]
	}
	return kept, total, nil
}

func searchArchiveDB(full, q string, limit int) ([]map[string]any, int64, error) {
	db, err := sql.Open("sqlite", "file:"+full+"?mode=ro&immutable=1")
	if err != nil {
		return nil, 0, err
	}
	defer db.Close()
	where, args := "1=1", []any{}
	if q = strings.TrimSpace(q); q != "" {
		where += " AND msg LIKE ?"
		args = append(args, "%"+q+"%")
	}
	var total int64
	if err := db.QueryRow("SELECT COUNT(*) FROM logs WHERE "+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := db.Query(`SELECT ts,host,ip,app,severity,proto,msg FROM logs WHERE `+where+` ORDER BY ts DESC LIMIT ?`,
		append(args, limit)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := make([]map[string]any, 0, limit)
	for rows.Next() {
		var ts int64
		var host, ip, app, proto, msg string
		var sev int
		if err := rows.Scan(&ts, &host, &ip, &app, &sev, &proto, &msg); err != nil {
			continue
		}
		out = append(out, map[string]any{
			"ts": ts, "host": host, "ip": ip, "app": app,
			"severity": sev, "proto": proto, "msg": msg,
		})
	}
	return out, total, nil
}
