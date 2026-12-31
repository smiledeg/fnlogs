package main

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func withTempVarDir(t *testing.T) string {
	t.Helper()
	old := varDir
	varDir = t.TempDir()
	t.Cleanup(func() { varDir = old })
	return varDir
}

func waitRows(t *testing.T, s *Store, want int64) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		var n int64
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM logs`).Scan(&n); err == nil && n >= want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %d rows", want)
		}
		time.Sleep(40 * time.Millisecond)
	}
}

func TestBackupNowPruneAndVerify(t *testing.T) {
	dir := withTempVarDir(t)
	st, err := OpenStore(filepath.Join(dir, "logs.db"))
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer st.Close()

	now := time.Now()
	for i := 0; i < 60; i++ {
		st.Add(Entry{
			TS: now, Host: "host-a", IP: "192.168.8.10", App: "test",
			Facility: 1, Severity: 6, Proto: "test",
			Msg: fmt.Sprintf("backup test message %d", i),
		})
	}
	// 被夹取未来时间的日志以 orig_ts= 开头，入库后 raw 列应保留原时间戳
	st.Add(Entry{TS: now, Host: "host-a", App: "test", Severity: 6, Proto: "test",
		Msg: "clamped message", Raw: "orig_ts=2026-01-01T00:00:00Z clamped message"})
	waitRows(t, st, 61)

	cfg := defaultCfg()
	cfg.BackupDir = filepath.Join(t.TempDir(), "backups")
	cfg.BackupKeep = 2

	var last *BackupResult
	for i := 0; i < 3; i++ {
		res, err := st.BackupNow(cfg, "unit-test")
		if err != nil {
			t.Fatalf("BackupNow #%d: %v", i+1, err)
		}
		if !res.OK || res.Integrity != "ok" {
			t.Fatalf("BackupNow #%d not ok: %+v", i+1, res)
		}
		if res.SizeMB <= 0 || res.File == "" {
			t.Fatalf("BackupNow #%d bad result: %+v", i+1, res)
		}
		last = res
		time.Sleep(30 * time.Millisecond)
	}
	if last.Pruned == 0 {
		// 第 3 次备份应清理掉 1 份旧备份
		t.Fatalf("expected pruning on 3rd backup, result=%+v", last)
	}

	files, err := ListBackups(cfg)
	if err != nil {
		t.Fatalf("ListBackups: %v", err)
	}
	if len(files) != 2 {
		t.Fatalf("kept %d backups, want 2: %+v", len(files), files)
	}
	// 备份文件本身应是可读的 SQLite 且包含日志
	bpath := filepath.Join(BackupDir(cfg), files[0].Name)
	db, err := sql.Open("sqlite", "file:"+bpath+"?mode=ro")
	if err != nil {
		t.Fatalf("open backup: %v", err)
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM logs`).Scan(&n); err != nil {
		t.Fatalf("count backup logs: %v", err)
	}
	if n < 61 {
		t.Fatalf("backup has %d logs, want >= 61", n)
	}
	var raw string
	if err := db.QueryRow(`SELECT raw FROM logs WHERE msg='clamped message' LIMIT 1`).Scan(&raw); err != nil || !strings.HasPrefix(raw, "orig_ts=") {
		t.Fatalf("orig_ts raw not preserved: raw=%q err=%v", raw, err)
	}
	db.Close()
	if got := quickCheckFile(bpath); got != "ok" {
		t.Fatalf("quick_check backup = %q", got)
	}
	if got := st.QuickCheckLive(); got != "ok" {
		t.Fatalf("quick_check live = %q", got)
	}

	// 删除校验：非法文件名拒绝，合法文件名可删
	if err := DeleteBackup(cfg, "../evil.db"); err == nil {
		t.Fatal("DeleteBackup should reject path traversal")
	}
	if err := DeleteBackup(cfg, "not-a-backup.db"); err == nil {
		t.Fatal("DeleteBackup should reject non-backup name")
	}
	if err := DeleteBackup(cfg, files[0].Name); err != nil {
		t.Fatalf("DeleteBackup: %v", err)
	}
	if left, _ := ListBackups(cfg); len(left) != 1 {
		t.Fatalf("after delete %d backups left, want 1", len(left))
	}
}


func TestStoreAddCloseRace(t *testing.T) {
	dir := withTempVarDir(t)
	st, err := OpenStore(filepath.Join(dir, "logs.db"))
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
					st.Add(Entry{TS: time.Now(), Host: "h", Msg: "race", Severity: 6, Proto: "test"})
				}
			}
		}()
	}
	time.Sleep(60 * time.Millisecond)
	st.Close() // 与并发 Add 同时发生也不应 panic / race
	close(stop)
	wg.Wait()
	// 关闭后 Add 必须安全返回 false
	if st.Add(Entry{Msg: "after close"}) {
		t.Fatal("Add after Close should return false")
	}
}
