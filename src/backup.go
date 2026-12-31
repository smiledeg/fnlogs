package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"time"
)

// 整库备份：用 SQLite 的 VACUUM INTO 生成一致的完整快照（运行中也可执行，不需要停写），
// 生成后立即用 PRAGMA quick_check 校验快照，并按保留份数清理最旧的备份。
// 备份文件只包含数据库（日志 / 设备 / 规则 / 报告 / 用量），不含 config.json 与 secret.key。

const backupPrefix = "fnlogs-backup-"

type BackupFile struct {
	Name    string  `json:"name"`
	SizeMB  float64 `json:"size_mb"`
	ModTS   int64   `json:"mod_ts"`
	ModTime string  `json:"mod_time"`
}

type BackupResult struct {
	OK         bool    `json:"ok"`
	File       string  `json:"file"`
	SizeMB     float64 `json:"size_mb"`
	DBMB       float64 `json:"db_mb"`
	DurationMs int64   `json:"duration_ms"`
	Integrity  string  `json:"integrity"`
	Pruned     int     `json:"pruned"`
	TS         int64   `json:"ts"`
	Error      string  `json:"error,omitempty"`
}

var backingUp atomic.Bool

var errBackupBusy = errors.New("正在备份，请稍候")

func clampBackupHour(v int) int {
	if v < 0 || v > 23 {
		return 3
	}
	return v
}

func clampBackupKeep(v int) int {
	if v <= 0 {
		return 3
	}
	if v > 30 {
		return 30
	}
	return v
}

// BackupDir 整库备份目录：默认 <数据目录>/backups
func BackupDir(cfg Config) string {
	if d := strings.TrimSpace(cfg.BackupDir); d != "" {
		return filepath.Clean(d)
	}
	return filepath.Join(varDir, "backups")
}

// BackupNow 立即生成一份整库备份。并发调用返回 errBackupBusy。
func (s *Store) BackupNow(cfg Config, reason string) (*BackupResult, error) {
	if !backingUp.CompareAndSwap(false, true) {
		return nil, errBackupBusy
	}
	defer backingUp.Store(false)

	dir := BackupDir(cfg)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, fmt.Errorf("创建备份目录失败：%w", err)
	}
	// 磁盘余量检查：备份瞬间至少需要与当前主库相当的额外空间（VACUUM INTO 会写出一份完整库）
	dbMB := dbSizeMB(dbPath())
	if free := diskFreeForPath(dir); free >= 0 {
		need := int64(dbMB*1048576*1.15) + 32*1048576
		if free < need {
			return nil, fmt.Errorf("磁盘剩余空间不足：可用 %.0f MB，本次备份至少需要约 %.0f MB", float64(free)/1048576, float64(need)/1048576)
		}
	}

	now := time.Now()
	base := backupPrefix + now.Format("20060102-150405")
	name := base + ".db"
	full := filepath.Join(dir, name)
	// 同一秒内重复备份时加序号，避免 VACUUM INTO 因目标文件已存在而失败
	for i := 2; ; i++ {
		if _, err := os.Stat(full); os.IsNotExist(err) {
			break
		}
		name = fmt.Sprintf("%s-%d.db", base, i)
		full = filepath.Join(dir, name)
	}

	start := time.Now()
	_, _ = s.db.Exec(`PRAGMA wal_checkpoint(PASSIVE)`)
	quoted := strings.ReplaceAll(full, "'", "''")
	if _, err := s.db.Exec(`VACUUM INTO '` + quoted + `'`); err != nil {
		_ = os.Remove(full)
		s.setMetaStr("backup_last_error", err.Error())
		return nil, fmt.Errorf("VACUUM INTO 失败：%w", err)
	}
	_ = os.Chmod(full, 0o600)
	fi, err := os.Stat(full)
	if err != nil {
		_ = os.Remove(full)
		return nil, err
	}
	res := &BackupResult{
		OK:         true,
		File:       name,
		SizeMB:     float64(fi.Size()) / 1048576,
		DBMB:       dbMB,
		DurationMs: time.Since(start).Milliseconds(),
		TS:         now.UnixMilli(),
	}
	// 校验快照完整性：正常应返回 ok
	chk := quickCheckFile(full)
	res.Integrity = chk
	if chk != "ok" {
		res.OK = false
		res.Error = "备份校验未通过：" + chk
	}
	// 清理超出保留份数的旧备份（只动本应用生成的 fnlogs-backup-*.db）
	keep := clampBackupKeep(cfg.BackupKeep)
	if files, err := ListBackups(cfg); err == nil && len(files) > keep {
		for _, f := range files[keep:] {
			if err := os.Remove(filepath.Join(dir, f.Name)); err == nil {
				res.Pruned++
			}
		}
	}
	if res.OK {
		s.setMetaInt("backup_last_ts", res.TS)
		s.setMetaStr("backup_last_file", name)
		s.setMetaStr("backup_last_error", "")
		log.Printf("整库备份完成（%s）：%s，%.1f MB（主库 %.1f MB，耗时 %d ms，quick_check=%s，清理旧备份 %d 份）",
			reason, name, res.SizeMB, res.DBMB, res.DurationMs, chk, res.Pruned)
	} else {
		s.setMetaStr("backup_last_error", res.Error)
		log.Printf("整库备份校验失败（%s）：%s — %s", reason, name, res.Error)
	}
	return res, nil
}

// diskFreeForPath 返回路径所在文件系统的可用空间；目录尚未创建时沿父目录向上找已存在的路径。
func diskFreeForPath(dir string) int64 {
	p := filepath.Clean(dir)
	for {
		if _, err := os.Stat(p); err == nil {
			return diskFreeBytes(p)
		}
		parent := filepath.Dir(p)
		if parent == p {
			return -1
		}
		p = parent
	}
}

// ListBackups 列出备份目录里的整库备份（按时间倒序）
func ListBackups(cfg Config) ([]BackupFile, error) {
	dir := BackupDir(cfg)
	ents, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return []BackupFile{}, nil
		}
		return nil, err
	}
	out := make([]BackupFile, 0, len(ents))
	for _, e := range ents {
		name := e.Name()
		if e.IsDir() || !strings.HasPrefix(name, backupPrefix) || !strings.HasSuffix(name, ".db") {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, BackupFile{
			Name:    name,
			SizeMB:  float64(fi.Size()) / 1048576,
			ModTS:   fi.ModTime().UnixMilli(),
			ModTime: fi.ModTime().Format("2006-01-02 15:04:05"),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ModTS != out[j].ModTS {
			return out[i].ModTS > out[j].ModTS
		}
		return out[i].Name > out[j].Name
	})
	return out, nil
}

func validBackupName(name string) bool {
	return name != "" && filepath.Base(name) == name && strings.HasPrefix(name, backupPrefix) && strings.HasSuffix(name, ".db")
}

// DeleteBackup 删除一份备份文件（只允许删除本应用生成的 fnlogs-backup-*.db）
func DeleteBackup(cfg Config, name string) error {
	if !validBackupName(name) {
		return errors.New("文件名不合法")
	}
	return os.Remove(filepath.Join(BackupDir(cfg), name))
}

// quickCheckDB 对指定连接执行 PRAGMA quick_check，返回 "ok" 或错误摘要。
func quickCheckDB(db *sql.DB) string {
	rows, err := db.Query(`PRAGMA quick_check`)
	if err != nil {
		return "quick_check: " + err.Error()
	}
	defer rows.Close()
	var msgs []string
	for rows.Next() {
		var line string
		if rows.Scan(&line) == nil {
			msgs = append(msgs, line)
			if len(msgs) >= 3 {
				break
			}
		}
	}
	if len(msgs) == 0 {
		return "no result"
	}
	return strings.Join(msgs, "; ")
}

// quickCheckFile 只读打开一个 SQLite 文件并做 quick_check（用于校验备份快照）。
func quickCheckFile(path string) string {
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		return "open: " + err.Error()
	}
	defer db.Close()
	return quickCheckDB(db)
}

// QuickCheckLive 检查主库完整性（后台异步调用，写 meta 并记录日志）。
func (s *Store) QuickCheckLive() string {
	res := quickCheckDB(s.db)
	s.setMetaInt("integrity_last_ts", time.Now().UnixMilli())
	s.setMetaStr("integrity_result", res)
	if res != "ok" {
		log.Printf("数据库完整性检查异常：%s", res)
	} else {
		log.Printf("数据库完整性检查通过（quick_check=ok）")
	}
	return res
}

// backupLoop 每日自动整库备份：启动 3 分钟后检查一次，之后每分钟检查一次；
// 到点且今天还没备份过就执行；失败 30 分钟后再试（不每分钟刷日志）。
func backupLoop(ctx context.Context, s *Store) {
	var retryAfter time.Time
	check := func() {
		cfg := getCfg()
		if !cfg.BackupEnable {
			return
		}
		now := time.Now()
		if now.Before(retryAfter) {
			return
		}
		today := dayStart(now)
		hourMs := int64(clampBackupHour(cfg.BackupHour)) * 3600000
		if now.UnixMilli() < today.UnixMilli()+hourMs {
			return
		}
		if s.metaInt("backup_done") >= today.UnixMilli() {
			return
		}
		if _, err := s.BackupNow(cfg, "每日自动备份"); err != nil {
			if err == errBackupBusy {
				return
			}
			log.Printf("每日自动备份失败: %v", err)
			retryAfter = now.Add(30 * time.Minute)
			return
		}
		s.setMetaInt("backup_done", today.UnixMilli())
	}
	// 首次检查真正等 3 分钟（之前同时起了 1 分钟 ticker，导致启动 1 分钟就触发备份）
	select {
	case <-ctx.Done():
		return
	case <-time.After(3 * time.Minute):
		check()
	}
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			check()
		}
	}
}
