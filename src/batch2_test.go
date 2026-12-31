package main

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMatchRuleFacilityAndRegex(t *testing.T) {
	base := Rule{ID: 1, Enabled: true, Name: "fac", SevMax: 7, Facility: 3, Regex: true, Keyword: `failed password for (root|admin)`, Exclude: `from 10\.0\.0\.1`, MergeSec: 60, Cooldown: 300, Channel: "webhook"}
	entry := func(fac int, msg string) Entry {
		return Entry{Host: "h", IP: "1.2.3.4", Facility: fac, Severity: 3, Msg: msg}
	}
	cases := []struct {
		name string
		e    Entry
		want bool
	}{
		{"facility match + regex match", entry(3, "Failed password for root from 192.168.1.9 port 22"), true},
		{"facility mismatch", entry(4, "Failed password for root from 192.168.1.9"), false},
		{"regex mismatch", entry(3, "Accepted password for root"), false},
		{"exclude regex matches", entry(3, "Failed password for admin from 10.0.0.1"), false},
		{"case insensitive", entry(3, "FAILED PASSWORD FOR ADMIN from 8.8.8.8"), true},
	}
	for _, tc := range cases {
		if got := matchRule(base, tc.e); got != tc.want {
			t.Errorf("%s: matchRule=%v want %v", tc.name, got, tc.want)
		}
	}
	// 非法正则不应匹配
	bad := base
	bad.Keyword = "(unclosed"
	if matchRule(bad, entry(3, "anything")) {
		t.Error("invalid regex must not match")
	}
	// 默认 Facility=-1 不限
	all := Rule{Enabled: true, SevMax: 7, Facility: -1}
	if !matchRule(all, entry(20, "anything")) {
		t.Error("facility=-1 should match any facility")
	}
}

func TestRuleThresholdSlidingWindow(t *testing.T) {
	e := NewAlertEngine(nil)
	e.rules = []Rule{{
		ID: 7, Enabled: true, Name: "burst", SevMax: 7, Facility: -1, Keyword: "error",
		WindowSec: 60, Threshold: 3, MergeSec: 60, Cooldown: 300, Channel: "webhook",
	}}
	now := time.Now()
	ent := Entry{Host: "h1", IP: "10.0.0.2", Msg: "error occurred", Severity: 3, Facility: 1, TS: now, TSMs: now.UnixMilli()}
	e.handleEntry(ent)
	e.handleEntry(ent)
	if len(e.pending) != 0 {
		t.Fatalf("should not trigger before threshold: pending=%d", len(e.pending))
	}
	// 另一台设备单独计数
	other := ent
	other.Host = "h2"
	e.handleEntry(other)
	if len(e.pending) != 0 {
		t.Fatalf("different source should not combine counts: pending=%d", len(e.pending))
	}
	e.handleEntry(ent)
	if len(e.pending) != 1 {
		t.Fatalf("threshold reached should create pending: pending=%d", len(e.pending))
	}
	b := e.pending["t:7|h1|10.0.0.2"]
	if b == nil || b.count != 3 {
		t.Fatalf("pending batch = %+v", b)
	}
	// 冷却期内相同规则/来源不再触发
	e.lastNotify[b.key] = time.Now().UnixMilli()
	e.handleEntry(ent)
	e.handleEntry(ent)
	e.handleEntry(ent)
	if b2 := e.pending[b.key]; b2 != nil && b2.count != 3 {
		t.Fatalf("cooldown should suppress new pending")
	}
}

func TestInAlertMaintenance(t *testing.T) {
	day := func(h, m int) time.Time { return time.Date(2026, 12, 31, h, m, 0, 0, time.Local) }
	cfg := Config{MaintEnable: true, MaintStart: "23:00", MaintEnd: "06:00"}
	for _, tc := range []struct {
		at   time.Time
		want bool
	}{
		{day(23, 30), true}, {day(0, 0), true}, {day(5, 59), true}, {day(6, 0), false}, {day(12, 0), false},
	} {
		if got := inAlertMaintenance(cfg, tc.at); got != tc.want {
			t.Errorf("maintenance at %v = %v, want %v", tc.at, got, tc.want)
		}
	}
	cfg2 := Config{MaintEnable: true, MaintStart: "02:00", MaintEnd: "04:00"}
	if !inAlertMaintenance(cfg2, day(3, 0)) || inAlertMaintenance(cfg2, day(4, 0)) {
		t.Error("same-day maintenance window wrong")
	}
	now := day(12, 0)
	if !inAlertMaintenance(Config{AlertMuteUntil: now.Add(time.Minute).UnixMilli()}, now) {
		t.Error("mute until future should be active")
	}
	if inAlertMaintenance(Config{AlertMuteUntil: now.Add(-time.Minute).UnixMilli()}, now) {
		t.Error("expired mute should be inactive")
	}
}

func TestParseSyslogRFC5424Metadata(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.Local)
	raw := []byte(`<34>1 2003-10-11T22:14:15.003Z mymachine.example.com evntslog 1234 ID47 [exampleSDID@32473 iut="3"] An application event log entry`)
	e := ParseSyslog(raw, now)
	if e.ProcID != "1234" || e.MsgID != "ID47" {
		t.Fatalf("procid=%q msgid=%q", e.ProcID, e.MsgID)
	}
	if !strings.Contains(e.StructData, `exampleSDID@32473 iut="3"`) {
		t.Fatalf("sd=%q", e.StructData)
	}
	if !e.KeepRaw {
		t.Fatal("KeepRaw should be true for 5424 with metadata")
	}
	// nil 字段归一为空
	e2 := ParseSyslog([]byte(`<34>1 2003-10-11T22:14:15.003Z host app - - - hi`), now)
	if e2.ProcID != "" || e2.MsgID != "" || e2.StructData != "" || e2.KeepRaw {
		t.Fatalf("nil metadata should be empty: %+v", e2)
	}
}

func TestParseSyslogISOPrefix(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.Local)
	cases := []struct {
		in       string
		wantHost string
		wantApp  string
		wantMsg  string
	}{
		{"2026-12-27 22:43:01 rt-main kernel: WAN link down", "rt-main", "kernel", "WAN link down"},
		{"2026-12-27T22:43:01Z nas-01 app[42]: started ok", "nas-01", "app", "started ok"},
		{"2026-12-27 22:43:01.123 Error: something failed", "", "Error", "something failed"},
	}
	for _, tc := range cases {
		e := ParseSyslog([]byte(tc.in), now)
		if e.Host != tc.wantHost || e.App != tc.wantApp || e.Msg != tc.wantMsg {
			t.Errorf("ParseSyslog(%q) => host=%q app=%q msg=%q", tc.in, e.Host, e.App, e.Msg)
		}
		if e.TS.Year() != 2026 || e.TS.Month() != 12 || e.TS.Day() != 27 {
			t.Errorf("ParseSyslog(%q) ts=%v", tc.in, e.TS)
		}
	}
}

func TestRedactAndNormalizeRegex(t *testing.T) {
	cfg := Config{RedactRules: []string{`password=\S+`, `\b\d{16}\b`}}
	e := Entry{Msg: "login password=secret123 card 1234567890123456 ok", Raw: "2026-12-31 login password=secret123 card 1234567890123456 ok"}
	redactEntry(&e, cfg)
	if strings.Contains(e.Msg, "secret123") || strings.Contains(e.Msg, "1234567890123456") {
		t.Fatalf("msg not redacted: %q", e.Msg)
	}
	if strings.Contains(e.Raw, "secret123") || !strings.Contains(e.Raw, "[已脱敏]") {
		t.Fatalf("raw not redacted: %q", e.Raw)
	}
	if strings.Contains(e.Msg, "[已脱敏]") == false {
		t.Fatalf("mask missing: %q", e.Msg)
	}
	list := normalizeRegexList([]string{"(", "ok", " ok ", "", `\d+`})
	if len(list) != 2 || list[0] != "ok" || list[1] != `\d+` {
		t.Fatalf("normalizeRegexList = %q", list)
	}
	cfg2 := defaultCfg()
	cfg2.RedactRules = []string{"(", `token=\S+`}
	cfg2.MaintStart = "99:99"
	cfg2.DiskWarnMB = -5
	cfg2.SourceRateLimit = -1
	normalizeExtendedCfg(&cfg2)
	if len(cfg2.RedactRules) != 1 || cfg2.MaintStart != "00:00" || cfg2.DiskWarnMB != 500 || cfg2.SourceRateLimit != 0 {
		t.Fatalf("normalizeExtendedCfg = %+v", cfg2)
	}
}

func TestCleanupRetentionExtrasAndZombieRestore(t *testing.T) {
	dir := withTempVarDir(t)
	st, err := OpenStore(filepath.Join(dir, "logs.db"))
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer st.Close()
	now := time.Now()
	old := now.AddDate(0, 0, -200)
	st.Add(Entry{TS: old, Host: "olddev", IP: "10.0.0.9", App: "app", Severity: 6, Proto: "test", Msg: "old log"})
	st.Add(Entry{TS: now, Host: "newdev", IP: "10.0.0.10", App: "app", Severity: 6, Proto: "test", Msg: "new log"})
	waitRows(t, st, 2)

	icon := "builtin:router"
	if _, err := st.UpdateDevice("olddev", "10.0.0.9", "老家路由器", "备注", &icon, false, nil); err != nil {
		t.Fatalf("UpdateDevice: %v", err)
	}
	// 过期告警 / 报告 / AI 用量（保留天数不同：90 / 180 / 365 天）
	oldAlert := now.AddDate(0, 0, -100).UnixMilli()
	oldReport := now.AddDate(0, 0, -200).UnixMilli()
	oldUsage := now.AddDate(0, 0, -400).UnixMilli()
	newMs := now.UnixMilli()
	_, _ = st.db.Exec(`INSERT INTO alerts(rule_id,ts,name,count,message,ok) VALUES(1,?,'老告警',1,'m',1)`, oldAlert)
	_, _ = st.db.Exec(`INSERT INTO alerts(rule_id,ts,name,count,message,ok) VALUES(1,?,'新告警',1,'m',1)`, newMs)
	_, _ = st.db.Exec(`INSERT INTO reports(kind,title,period_start,period_end,content,model,ai_ok,created) VALUES('daily','老报告',0,0,'c','',0,?)`, oldReport)
	_, _ = st.db.Exec(`INSERT INTO reports(kind,title,period_start,period_end,content,model,ai_ok,created) VALUES('daily','新报告',0,0,'c','',0,?)`, newMs)
	_, _ = st.db.Exec(`INSERT INTO ai_usage(ts,kind,model,ok) VALUES(?, 'chat','m',1)`, oldUsage)
	_, _ = st.db.Exec(`INSERT INTO ai_usage(ts,kind,model,ok) VALUES(?, 'chat','m',1)`, newMs)

	cfg := defaultCfg()
	cfg.AlertKeepDays = 90
	cfg.ReportKeepDays = 180
	cfg.AIUsageKeepDays = 365
	cfg.ZombieKeepDays = 30
	st.CleanupRetentionExtras(cfg, now)

	var cnt int
	_ = st.db.QueryRow(`SELECT COUNT(*) FROM alerts`).Scan(&cnt)
	if cnt != 1 {
		t.Fatalf("alerts left = %d, want 1", cnt)
	}
	_ = st.db.QueryRow(`SELECT COUNT(*) FROM reports`).Scan(&cnt)
	if cnt != 1 {
		t.Fatalf("reports left = %d, want 1", cnt)
	}
	_ = st.db.QueryRow(`SELECT COUNT(*) FROM ai_usage`).Scan(&cnt)
	if cnt != 1 {
		t.Fatalf("ai_usage left = %d, want 1", cnt)
	}
	// 老设备移入归档表且保留别名/图标
	_ = st.db.QueryRow(`SELECT COUNT(*) FROM devices WHERE host='olddev'`).Scan(&cnt)
	if cnt != 0 {
		t.Fatalf("zombie device still in devices")
	}
	var alias, ic string
	if err := st.db.QueryRow(`SELECT alias, icon FROM devices_archived WHERE host='olddev' AND ip='10.0.0.9'`).Scan(&alias, &ic); err != nil {
		t.Fatalf("archived device missing: %v", err)
	}
	if alias != "老家路由器" || ic != "builtin:router" {
		t.Fatalf("archived metadata alias=%q icon=%q", alias, ic)
	}
	// 再次上报时恢复别名 / 图标
	st.Add(Entry{TS: now, Host: "olddev", IP: "10.0.0.9", App: "app", Severity: 6, Proto: "test", Msg: "back online"})
	waitRows(t, st, 3)
	var gotAlias, gotIcon string
	if err := st.db.QueryRow(`SELECT alias, icon FROM devices WHERE host='olddev' AND ip='10.0.0.9'`).Scan(&gotAlias, &gotIcon); err != nil {
		t.Fatalf("restored device missing: %v", err)
	}
	if gotAlias != "老家路由器" || gotIcon != "builtin:router" {
		t.Fatalf("restored metadata alias=%q icon=%q", gotAlias, gotIcon)
	}
	// devices.n 按明细日志重算
	var n int64
	_ = st.db.QueryRow(`SELECT n FROM devices WHERE host='newdev'`).Scan(&n)
	if n != 1 {
		t.Fatalf("devices.n=%d want 1", n)
	}
}

func TestContextAroundAndGroupCounts(t *testing.T) {
	dir := withTempVarDir(t)
	st, err := OpenStore(filepath.Join(dir, "logs.db"))
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer st.Close()
	base := time.Date(2026, 12, 31, 12, 0, 0, 0, time.Local)
	entries := []Entry{
		{TS: base, Host: "h", IP: "1.1.1.1", App: "app1", Facility: 1, Severity: 6, Proto: "test", Msg: "a1"},
		{TS: base.Add(10 * time.Second), Host: "h", IP: "1.1.1.1", App: "app2", Facility: 3, Severity: 6, Proto: "test", Msg: "a2"},
		{TS: base.Add(20 * time.Second), Host: "h", IP: "1.1.1.1", App: "app1", Facility: 1, Severity: 4, Proto: "test", Msg: "a3"},
		{TS: base.Add(10 * time.Minute), Host: "h", IP: "1.1.1.1", App: "app3", Facility: 3, Severity: 3, Proto: "test", Msg: "far"},
	}
	for _, e := range entries {
		st.Add(e)
	}
	waitRows(t, st, 4)
	var midID int64
	if err := st.db.QueryRow(`SELECT id FROM logs WHERE msg='a2'`).Scan(&midID); err != nil {
		t.Fatal(err)
	}
	ctx, err := st.ContextAround(midID, 30)
	if err != nil || len(ctx) != 3 {
		t.Fatalf("ContextAround len=%d err=%v", len(ctx), err)
	}
	if ctx[0].Msg != "a1" || ctx[1].Msg != "a2" || ctx[2].Msg != "a3" {
		t.Fatalf("ContextAround order = %q", []string{ctx[0].Msg, ctx[1].Msg, ctx[2].Msg})
	}
	// 窗口限制
	if _, err := st.ContextAround(999999, 30); err != errNotFound {
		t.Fatalf("missing id err=%v", err)
	}
	g, err := st.GroupCounts(Filter{From: base.UnixMilli(), To: base.Add(time.Hour).UnixMilli()})
	if err != nil {
		t.Fatal(err)
	}
	apps := map[string]int64{}
	for _, a := range g.Apps {
		apps[a.Name] = a.N
	}
	if apps["app1"] != 2 || apps["app2"] != 1 || apps["app3"] != 1 {
		t.Fatalf("apps=%v", apps)
	}
	facs := map[string]int64{}
	for _, f := range g.Facilities {
		facs[fmt.Sprintf("%s", f.Name)] = f.N
	}
	if facs["user"] != 2 || facs["daemon"] != 2 {
		t.Fatalf("facilities=%v", facs)
	}
}

func TestEnforceDiskFloorDeletesOldest(t *testing.T) {
	dir := withTempVarDir(t)
	st, err := OpenStore(filepath.Join(dir, "logs.db"))
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer st.Close()
	now := time.Now()
	for i := 0; i < 5; i++ {
		st.Add(Entry{TS: now.Add(-time.Duration(i) * time.Minute), Host: "h", IP: "1.1.1.1", App: "app", Severity: 6, Proto: "test", Msg: "x"})
	}
	waitRows(t, st, 5)
	// 目标超大 -> 应把日志清到 0 后停止
	deleted, freeMB := st.EnforceDiskFloor(99999999)
	if deleted < 5 {
		t.Fatalf("deleted=%d want >=5", deleted)
	}
	var n int64
	_ = st.db.QueryRow(`SELECT COUNT(*) FROM logs`).Scan(&n)
	if n != 0 {
		t.Fatalf("logs left=%d want 0", n)
	}
	if freeMB <= 0 {
		t.Fatalf("freeMB=%v", freeMB)
	}
}

func TestSilenceMonitorAlertsAndRecovers(t *testing.T) {
	dir := withTempVarDir(t)
	st, err := OpenStore(filepath.Join(dir, "logs.db"))
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer st.Close()
	now := time.Now()
	old := now.Add(-10 * time.Minute)
	st.Add(Entry{TS: old, Host: "cam-1", IP: "10.0.0.31", App: "cam", Severity: 6, Proto: "test", Msg: "hb"})
	waitRows(t, st, 1)
	// 调大 devices.last_ts 到 10 分钟前，避免受写入当前时间影响
	_, _ = st.db.Exec(`UPDATE devices SET last_ts=? WHERE host='cam-1'`, old.UnixMilli())

	cfg := defaultCfg()
	cfg.SilenceMinutes = 5
	m := NewSilenceMonitor(st)
	m.checkAt(now, cfg)
	var cnt int
	_ = st.db.QueryRow(`SELECT COUNT(*) FROM alerts WHERE name='设备沉默告警'`).Scan(&cnt)
	if cnt != 1 {
		t.Fatalf("silence alerts=%d want 1", cnt)
	}
	// 再次检查不应重复告警
	m.checkAt(now.Add(time.Minute), cfg)
	_ = st.db.QueryRow(`SELECT COUNT(*) FROM alerts WHERE name='设备沉默告警'`).Scan(&cnt)
	if cnt != 1 {
		t.Fatalf("silence alerts=%d want 1 after second check", cnt)
	}
	// 设备恢复上报 -> 发恢复通知并清状态
	st.Add(Entry{TS: now, Host: "cam-1", IP: "10.0.0.31", App: "cam", Severity: 6, Proto: "test", Msg: "hb2"})
	waitRows(t, st, 2)
	m.checkAt(now.Add(2*time.Minute), cfg)
	_ = st.db.QueryRow(`SELECT COUNT(*) FROM alerts WHERE name='设备已恢复'`).Scan(&cnt)
	if cnt != 1 {
		t.Fatalf("recovery alerts=%d want 1", cnt)
	}
	// 设备级 silence_min=-1 覆盖为不告警
	neg := -1
	if _, err := st.UpdateDevice("cam-1", "10.0.0.31", "", "", nil, false, &neg); err != nil {
		t.Fatal(err)
	}
	_, _ = st.db.Exec(`UPDATE devices SET last_ts=? WHERE host='cam-1'`, old.UnixMilli())
	m2 := NewSilenceMonitor(st)
	m2.checkAt(now.Add(20*time.Minute), cfg)
	_ = st.db.QueryRow(`SELECT COUNT(*) FROM alerts WHERE name='设备沉默告警'`).Scan(&cnt)
	if cnt != 1 {
		t.Fatalf("device with silence_min=-1 should not alert, count=%d", cnt)
	}
}

func TestVacuumDue(t *testing.T) {
	now := func(h, m int) time.Time { return time.Date(2026, 12, 31, h, m, 0, 0, time.Local) }
	cfg := Config{VacuumEnable: true, VacuumHour: 4}
	if vacuumDue(cfg, now(3, 59), 0) {
		t.Error("should not be due before hour")
	}
	if !vacuumDue(cfg, now(4, 0), 0) {
		t.Error("should be due at hour")
	}
	if vacuumDue(cfg, now(5, 0), dayStart(now(5, 0)).UnixMilli()) {
		t.Error("should not run twice same day")
	}
	if vacuumDue(Config{VacuumEnable: false, VacuumHour: 4}, now(12, 0), 0) {
		t.Error("disabled should never be due")
	}
}
