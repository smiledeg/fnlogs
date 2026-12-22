package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 飞牛系统日志同步：
// 只读本机 /usr/trim/var/eventlogger_service/logger_data.db3（root:root 0644，包用户可读、不可写），
// 按 log.id 增量拉取系统事件（登录审计、应用安装/启停/崩溃、UPS、温度告警、文件操作等）并写入日志库，
// 来源设备显示为 fnOS，协议标记 fnos。默认关闭，需用户在设置中显式开启。

const (
	defaultFnSyslogPath = "/usr/trim/var/eventlogger_service/logger_data.db3"
	fnSyslogHost        = "fnOS"
	fnSyslogBatch       = 500
	fnSyslogInterval    = 20 * time.Second
)

func fnSyslogPath(cfg Config) string {
	if p := strings.TrimSpace(cfg.FnSyslogPath); p != "" {
		return p
	}
	return defaultFnSyslogPath
}

// FnSyslogSyncer 负责增量同步飞牛系统日志库
type FnSyslogSyncer struct {
	store *Store
	mu    sync.Mutex

	muState   sync.Mutex
	lastRun   int64
	lastErr   string
	lastLogED string // 上次打过的错误，避免每 20 秒刷日志
}

type FnSyslogStatus struct {
	Enabled     bool   `json:"enabled"`
	DefaultPath string `json:"default_path"`
	Path        string `json:"path"`
	Exists      bool   `json:"exists"`
	Readable    bool   `json:"readable"`
	LastID      int64  `json:"last_id"`
	Imported    int64  `json:"imported"`
	LastRun     int64  `json:"last_run"`
	LastError   string `json:"last_error"`
}

func newFnSyslogSyncer(s *Store) *FnSyslogSyncer {
	return &FnSyslogSyncer{store: s}
}

func (y *FnSyslogSyncer) Status(cfg Config) FnSyslogStatus {
	path := fnSyslogPath(cfg)
	st := FnSyslogStatus{
		Enabled:     cfg.FnSyslogSync,
		DefaultPath: defaultFnSyslogPath,
		Path:        path,
		LastID:      y.store.metaInt("fn_syslog_last_id"),
		Imported:    y.store.metaInt("fn_syslog_total"),
		LastRun:     y.store.metaInt("fn_syslog_last_run"),
	}
	if fi, err := os.Stat(path); err == nil && !fi.IsDir() {
		st.Exists = true
		if f, err := os.Open(path); err == nil {
			st.Readable = true
			_ = f.Close()
		}
	}
	y.muState.Lock()
	st.LastError = y.lastErr
	y.muState.Unlock()
	return st
}

// SyncOnce 执行一次增量同步，返回新增入库条数
func (y *FnSyslogSyncer) SyncOnce(cfg Config) (int, error) {
	if !y.mu.TryLock() {
		return 0, fmt.Errorf("上一次同步还没结束")
	}
	defer y.mu.Unlock()

	path := fnSyslogPath(cfg)
	fi, err := os.Stat(path)
	if err != nil {
		err = fmt.Errorf("找不到飞牛系统日志库 %s（仅飞牛系统上可用，或在设置中填正确路径）", path)
		y.record(0, err)
		return 0, err
	}
	if fi.IsDir() {
		err = fmt.Errorf("系统日志库路径是一个目录：%s", path)
		y.record(0, err)
		return 0, err
	}

	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=busy_timeout(4000)")
	if err != nil {
		err = fmt.Errorf("打开系统日志库失败：%w", err)
		y.record(0, err)
		return 0, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	var tbl int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='log'`).Scan(&tbl); err != nil {
		err = fmt.Errorf("读取系统日志库失败：%w", err)
		y.record(0, err)
		return 0, err
	}
	if tbl == 0 {
		err = fmt.Errorf("系统日志库结构不符：缺少 log 表（系统升级后结构可能变化）")
		y.record(0, err)
		return 0, err
	}

	// 文件被替换（轮转/重装）或 id 回绕时，从头开始同步
	fid := fileIdentity(fi)
	if fid != "" && y.store.metaStr("fn_syslog_file_id") != fid {
		y.store.setMetaStr("fn_syslog_file_id", fid)
		y.store.setMetaInt("fn_syslog_last_id", 0)
	}
	lastID := y.store.metaInt("fn_syslog_last_id")
	var maxID int64
	if err := db.QueryRow(`SELECT COALESCE(MAX(id),0) FROM log`).Scan(&maxID); err == nil && maxID < lastID {
		lastID = 0
		y.store.setMetaInt("fn_syslog_last_id", 0)
	}

	imported := 0
	total := y.store.metaInt("fn_syslog_total")
	for {
		rows, err := db.Query(`SELECT id, COALESCE(serviceId,''), uid, uname, logtime, COALESCE(loglevel,0), COALESCE(eventId,''), COALESCE(parameter,''), COALESCE(category,0)
			FROM log WHERE id > ? ORDER BY id ASC LIMIT ?`, lastID, fnSyslogBatch)
		if err != nil {
			err = fmt.Errorf("读取系统日志失败：%w", err)
			y.record(imported, err)
			return imported, err
		}
		n, batchMaxID, added := 0, lastID, 0
		for rows.Next() {
			var id int64
			var serviceID, eventID, param string
			var uid sql.NullInt64
			var unameN sql.NullString
			var logtime int64
			var level, category int
			if err := rows.Scan(&id, &serviceID, &uid, &unameN, &logtime, &level, &eventID, &param, &category); err != nil {
				continue
			}
			_ = category
			e := fnSyslogEntry(serviceID, uid, unameN, logtime, level, eventID, param)
			if y.store.Add(e) {
				added++
			}
			batchMaxID = id
			n++
		}
		rows.Close()
		if n == 0 {
			break
		}
		imported += added
		total += int64(added)
		lastID = batchMaxID
		y.store.setMetaInt("fn_syslog_last_id", lastID)
		y.store.setMetaInt("fn_syslog_total", total)
		if n < fnSyslogBatch {
			break
		}
	}
	y.record(imported, nil)
	return imported, nil
}

func (y *FnSyslogSyncer) record(imported int, err error) {
	now := time.Now().UnixMilli()
	y.store.setMetaInt("fn_syslog_last_run", now)
	y.muState.Lock()
	y.lastRun = now
	if err != nil {
		y.lastErr = err.Error()
	} else {
		y.lastErr = ""
	}
	y.muState.Unlock()
}

// fnSyslogTime 取事件时间：eventlogger 的 logtime 列会比实际时间早 8 小时（实测恒差 28800 秒），
// parameter 里的 datetime 才是准确的秒级时间戳，优先用它。
func fnSyslogTime(param string, logtime int64) int64 {
	var m map[string]any
	if err := json.Unmarshal([]byte(param), &m); err == nil {
		switch v := m["datetime"].(type) {
		case float64:
			if v > 0 {
				return int64(v)
			}
		case string:
			if n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil && n > 0 {
				return n
			}
		}
	}
	return logtime
}

// fnSyslogEntry 把 eventlogger 的一行转成统一 Entry
func fnSyslogEntry(serviceID string, uid sql.NullInt64, uname sql.NullString, logtime int64, level int, eventID, param string) Entry {
	ts := time.Unix(fnSyslogTime(param, logtime), 0)
	sev := 6 // info
	switch {
	case level >= 2:
		sev = 3 // err
	case level == 1:
		sev = 4 // warning
	}
	msg := strings.TrimSpace(eventID)
	if msg == "" {
		msg = "(系统事件)"
	}
	detail := fnSyslogDetail(param)
	if uname.Valid && uname.String != "" && !strings.Contains(detail, "user=") {
		if detail != "" {
			detail = "user=" + uname.String + " " + detail
		} else {
			detail = "user=" + uname.String
		}
	}
	if detail != "" {
		msg += " " + detail
	}
	if uid.Valid && uid.Int64 > 0 && !strings.Contains(detail, "uid=") && !strings.Contains(detail, "user=") {
		msg += " uid=" + strconv.FormatInt(uid.Int64, 10)
	}
	if len([]rune(msg)) > 1000 {
		msg = truncate(msg, 1000)
	}
	return Entry{
		TS:       ts,
		TSMs:     ts.UnixMilli(),
		Host:     fnSyslogHost,
		App:      serviceID,
		Facility: 13, // log audit
		Severity: sev,
		Proto:    "fnos",
		Msg:      msg,
	}
}

// fnSyslogDetail 把 parameter JSON 里的关键字段展平成 k=v（优先 data 对象，跳过冗余字段）
func fnSyslogDetail(param string) string {
	param = strings.TrimSpace(param)
	if param == "" || param == "{}" {
		return ""
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(param), &m); err != nil {
		return truncate(oneLine(param), 400)
	}
	src := m
	if d, ok := m["data"].(map[string]any); ok {
		src = d
	}
	skip := map[string]bool{
		"eventId": true, "from": true, "datetime": true, "level": true, "uid": true,
		"cat": true, "template": true,
	}
	keys := make([]string, 0, len(src))
	for k := range src {
		if skip[k] {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		v := src[k]
		var s string
		switch vv := v.(type) {
		case string:
			s = vv
		case float64:
			s = strconv.FormatFloat(vv, 'f', -1, 64)
		case bool:
			s = strconv.FormatBool(vv)
		case nil:
			s = ""
		default:
			b, _ := json.Marshal(vv)
			s = string(b)
		}
		s = oneLine(s)
		if len([]rune(s)) > 120 {
			s = truncate(s, 120)
		}
		parts = append(parts, k+"="+s)
	}
	detail := strings.Join(parts, " ")
	if len([]rune(detail)) > 600 {
		detail = truncate(detail, 600)
	}
	return detail
}

func (s *Store) metaStr(k string) string {
	var v string
	if err := s.db.QueryRow(`SELECT v FROM meta WHERE k=?`, k).Scan(&v); err != nil {
		return ""
	}
	return v
}

func (s *Store) setMetaStr(k, v string) {
	_, _ = s.db.Exec(`INSERT OR REPLACE INTO meta(k,v) VALUES(?,?)`, k, v)
}

// autoTick 自动同步节拍：仅当开关开启才读取
func (y *FnSyslogSyncer) autoTick() {
	cfg := getCfg()
	if !cfg.FnSyslogSync {
		return
	}
	n, err := y.SyncOnce(cfg)
	es := ""
	if err != nil {
		es = err.Error()
	}
	y.muState.Lock()
	changed := y.lastLogED != es
	y.lastLogED = es
	y.muState.Unlock()
	if err != nil && changed {
		log.Printf("系统日志同步失败: %v", err)
	}
	if err == nil && n > 0 {
		log.Printf("系统日志同步：新增 %d 条（来源 fnOS，路径 %s）", n, fnSyslogPath(cfg))
	}
}

// fnSyslogLoop 后台定时同步（启动 8 秒后第一次，之后每 20 秒一次）
func fnSyslogLoop(ctx context.Context, y *FnSyslogSyncer) {
	first := time.NewTimer(8 * time.Second)
	defer first.Stop()
	t := time.NewTicker(fnSyslogInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-first.C:
			y.autoTick()
		case <-t.C:
			y.autoTick()
		}
	}
}
