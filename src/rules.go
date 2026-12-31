package main

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/smtp"
	"path"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

func compileRegex(p string) (*regexp.Regexp, error) {
	if !strings.HasPrefix(p, "(?") {
		p = "(?i)" + p
	}
	return regexp.Compile(p)
}

var regexCache sync.Map // pattern -> *regexp.Regexp

func cachedRegex(p string) *regexp.Regexp {
	if v, ok := regexCache.Load(p); ok {
		return v.(*regexp.Regexp)
	}
	re, err := compileRegex(p)
	if err != nil {
		return nil
	}
	regexCache.Store(p, re)
	return re
}

// Rule 是一条日志推送规则：新日志入库时实时匹配，命中关键词即可进入合并窗口，
// 到点后推送一次；窗口内相同命中（同设备+同程序+同内容）合并成一条带计数的通知。
//   - Keyword：空格分隔的多个词按「且」匹配（同一条日志必须同时包含所有词）；留空=不过滤
//   - Exclude：空格分隔的排除词，命中任意一个就不推送
//   - MergeSec：合并窗口（秒，默认 60）
//   - Cooldown：同一命中推送后的重复提醒冷却（秒，默认 300）
// 旧的 WindowSec/Threshold 字段保留在库中兼容旧配置，但不再参与匹配。
type Rule struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Enabled   bool   `json:"enabled"`
	Host      string `json:"host"`
	SevMax    int    `json:"sev_max"`
	Facility  int    `json:"facility"` // -1=不限，0-23=指定 facility
	Regex     bool   `json:"regex"`    // 关键词/排除词按 Go RE2 正则匹配
	Keyword   string `json:"keyword"`
	Exclude   string `json:"exclude"`
	WindowSec int    `json:"window_sec,omitempty"`
	Threshold int    `json:"threshold,omitempty"`
	MergeSec  int    `json:"merge_sec"`
	Cooldown  int    `json:"cooldown"`
	Channel   string `json:"channel"`
	Target    string `json:"target"`
	LastFire  int64  `json:"last_fire"`
	LastCount int64  `json:"last_count"`
	Fired     int64  `json:"fired"`
}

// UnmarshalJSON 让未传 facility 的旧客户端/旧脚本默认不限设施（-1），
// 而显式传 0 仍表示过滤 kern 设施。
func (r *Rule) UnmarshalJSON(b []byte) error {
	type alias Rule
	var a alias
	a.Facility = -1
	if err := json.Unmarshal(b, &a); err != nil {
		return err
	}
	*r = Rule(a)
	return nil
}

type Alert struct {
	ID      int64  `json:"id"`
	RuleID  int64  `json:"rule_id"`
	TS      int64  `json:"ts"`
	Name    string `json:"name"`
	Count   int64  `json:"count"`
	Message string `json:"message"`
	OK      bool   `json:"ok"`
	Advice  string `json:"advice,omitempty"` // AI 分析建议（缓存）
}

func (s *Store) Rules() ([]Rule, error) {
	rows, err := s.db.Query(`SELECT id,name,enabled,host,sev_max,COALESCE(facility,-1),COALESCE(regex,0),keyword,COALESCE(exclude,''),
		window_sec,threshold,COALESCE(merge_sec,60),cooldown,channel,target,last_fire,last_count,fired
		FROM rules ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Rule{}
	for rows.Next() {
		var r Rule
		var en, reg int
		if err := rows.Scan(&r.ID, &r.Name, &en, &r.Host, &r.SevMax, &r.Facility, &reg, &r.Keyword, &r.Exclude,
			&r.WindowSec, &r.Threshold, &r.MergeSec, &r.Cooldown, &r.Channel, &r.Target,
			&r.LastFire, &r.LastCount, &r.Fired); err != nil {
			return nil, err
		}
		r.Enabled = en != 0
		r.Regex = reg != 0
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) SaveRule(r Rule) (int64, error) {
	r.Name = strings.TrimSpace(r.Name)
	if r.Name == "" {
		r.Name = "未命名规则"
	}
	r.Keyword = strings.TrimSpace(r.Keyword)
	r.Exclude = strings.TrimSpace(r.Exclude)
	r.Host = strings.TrimSpace(r.Host)
	r.Target = strings.TrimSpace(r.Target)
	if r.WindowSec <= 0 {
		r.WindowSec = 60
	}
	if r.Threshold <= 0 {
		r.Threshold = 1
	}
	if r.MergeSec <= 0 {
		r.MergeSec = 60
	}
	if r.Cooldown <= 0 {
		r.Cooldown = 300
	}
	if r.SevMax < 0 || r.SevMax > 7 {
		r.SevMax = 7
	}
	if r.Facility < 0 || r.Facility > 23 {
		r.Facility = -1
	}
	if r.Regex {
		if r.Keyword != "" {
			if _, err := compileRegex(r.Keyword); err != nil {
				return 0, fmt.Errorf("关键词正则无效：%v", err)
			}
		}
		if r.Exclude != "" {
			if _, err := compileRegex(r.Exclude); err != nil {
				return 0, fmt.Errorf("排除词正则无效：%v", err)
			}
		}
	}
	en := 0
	if r.Enabled {
		en = 1
	}
	if r.Channel == "" {
		r.Channel = "webhook"
	}
	if r.ID > 0 {
		_, err := s.db.Exec(`UPDATE rules SET name=?,enabled=?,host=?,sev_max=?,facility=?,regex=?,keyword=?,exclude=?,
			window_sec=?,threshold=?,merge_sec=?,cooldown=?,channel=?,target=? WHERE id=?`,
			r.Name, en, r.Host, r.SevMax, r.Facility, boolInt(r.Regex), r.Keyword, r.Exclude, r.WindowSec, r.Threshold,
			r.MergeSec, r.Cooldown, r.Channel, r.Target, r.ID)
		return r.ID, err
	}
	res, err := s.db.Exec(`INSERT INTO rules(name,enabled,host,sev_max,facility,regex,keyword,exclude,window_sec,threshold,merge_sec,cooldown,channel,target)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		r.Name, en, r.Host, r.SevMax, r.Facility, boolInt(r.Regex), r.Keyword, r.Exclude, r.WindowSec, r.Threshold,
		r.MergeSec, r.Cooldown, r.Channel, r.Target)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Store) DeleteRule(id int64) error {
	_, err := s.db.Exec(`DELETE FROM rules WHERE id=?`, id)
	return err
}

func (s *Store) Alerts(limit int) ([]Alert, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.db.Query(`SELECT id,rule_id,ts,name,count,message,ok,COALESCE(advice,'') FROM alerts ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Alert{}
	for rows.Next() {
		var a Alert
		var ok int
		if err := rows.Scan(&a.ID, &a.RuleID, &a.TS, &a.Name, &a.Count, &a.Message, &ok, &a.Advice); err != nil {
			return nil, err
		}
		a.OK = ok != 0
		out = append(out, a)
	}
	return out, rows.Err()
}

// AlertsBetween 取某时间段内的告警（报告统计用）
func (s *Store) AlertsBetween(from, to int64, limit int) ([]Alert, error) {
	if limit <= 0 || limit > 200 {
		limit = 30
	}
	rows, err := s.db.Query(`SELECT id,rule_id,ts,name,count,message,ok,COALESCE(advice,'') FROM alerts
		WHERE ts>=? AND ts<? ORDER BY ts DESC LIMIT ?`, from, to, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Alert{}
	for rows.Next() {
		var a Alert
		var ok int
		if err := rows.Scan(&a.ID, &a.RuleID, &a.TS, &a.Name, &a.Count, &a.Message, &ok, &a.Advice); err != nil {
			return nil, err
		}
		a.OK = ok != 0
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) ClearAlerts() error {
	_, err := s.db.Exec(`DELETE FROM alerts`)
	return err
}

// ---------- 告警推送引擎（入库实时匹配 + 合并窗口 + 冷却 + 全局限速） ----------

type pushJob struct {
	key     string
	rule    Rule
	entry   Entry
	count   int
	firstMs int64
	lastMs  int64
}

type pendingBatch struct {
	key      string
	rule     Rule
	entry    Entry
	firstMs  int64
	lastMs   int64
	count    int
	deadline time.Time
}

type AlertEngine struct {
	store *Store
	in    chan Entry
	out   chan pushJob

	mu         sync.Mutex
	rules      []Rule
	rulesAt    time.Time
	pending    map[string]*pendingBatch
	lastNotify map[string]int64 // 指纹 -> 上次推送时间（冷却）
	lastGlobal int64            // 全局上次发送时间（全局限速）
	win        map[string][]int64 // 阈值规则命中时间窗口：key -> 命中毫秒时间戳列表
}

func NewAlertEngine(s *Store) *AlertEngine {
	return &AlertEngine{
		store:      s,
		in:         make(chan Entry, 8192),
		out:        make(chan pushJob, 2048),
		pending:    map[string]*pendingBatch{},
		lastNotify: map[string]int64{},
		win:        map[string][]int64{},
	}
}

// Start 注册入库钩子并启动匹配/发送协程。
func (e *AlertEngine) Start(ctx context.Context) {
	e.Reload()
	e.store.SetOnInsert(e.onInsert)
	go e.loop(ctx)
	go e.sender(ctx)
}

func (e *AlertEngine) onInsert(entries []Entry) {
	for _, en := range entries {
		select {
		case e.in <- en:
		default:
			// 极端洪峰下宁可丢匹配，也不阻塞数据库写入
		}
	}
}

func (e *AlertEngine) Reload() {
	if rules, err := e.store.Rules(); err == nil {
		e.mu.Lock()
		e.rules = rules
		e.rulesAt = time.Now()
		e.mu.Unlock()
	}
}

func (e *AlertEngine) getRules() []Rule {
	e.mu.Lock()
	defer e.mu.Unlock()
	snap := append([]Rule(nil), e.rules...)
	return snap
}

func (e *AlertEngine) loop(ctx context.Context) {
	tick := time.NewTicker(300 * time.Millisecond)
	defer tick.Stop()
	reload := time.NewTicker(3 * time.Second)
	defer reload.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case ent := <-e.in:
			e.handleEntry(ent)
		case <-tick.C:
			e.flushDue()
		case <-reload.C:
			e.Reload()
			e.flushDue()
		}
	}
}

// matchRule 判断一条日志是否命中规则：
// 设备通配符 + 级别上限 + 关键词（空格分词=全部包含）+ 排除词（任一包含即排除）。
func matchRule(r Rule, e Entry) bool {
	if !r.Enabled {
		return false
	}
	if e.Severity > r.SevMax {
		return false
	}
	if r.Facility >= 0 && e.Facility != r.Facility {
		return false
	}
	if r.Host != "" {
		okHost, _ := path.Match(strings.ToLower(r.Host), strings.ToLower(e.Host))
		okIP := false
		if e.IP != "" {
			okIP, _ = path.Match(strings.ToLower(r.Host), strings.ToLower(e.IP))
		}
		if !okHost && !okIP {
			return false
		}
	}
	if r.Regex {
		if r.Keyword != "" {
			re := cachedRegex(r.Keyword)
			if re == nil || !re.MatchString(e.Msg) {
				return false
			}
		}
		if r.Exclude != "" {
			if re := cachedRegex(r.Exclude); re != nil && re.MatchString(e.Msg) {
				return false
			}
		}
		return true
	}
	msg := strings.ToLower(e.Msg)
	if r.Keyword != "" {
		for _, kw := range strings.Fields(r.Keyword) {
			if kw != "" && !strings.Contains(msg, strings.ToLower(kw)) {
				return false
			}
		}
	}
	if r.Exclude != "" {
		for _, ex := range strings.Fields(r.Exclude) {
			if ex != "" && strings.Contains(msg, strings.ToLower(ex)) {
				return false
			}
		}
	}
	return true
}

// entryFingerprint 相同命中判定：同一规则 + 同一设备/IP/程序 + 相同日志内容（压缩空白）。
func entryFingerprint(ruleID int64, e Entry) string {
	msg := strings.ToLower(strings.Join(strings.Fields(e.Msg), " "))
	h := sha1.Sum([]byte(fmt.Sprintf("%d|%s|%s|%s|%s", ruleID, e.Host, e.IP, e.App, msg)))
	return hex.EncodeToString(h[:])
}

func (e *AlertEngine) handleEntry(ent Entry) {
	now := time.Now()
	nowMs := now.UnixMilli()
	if ent.TSMs <= 0 {
		if !ent.TS.IsZero() {
			ent.TSMs = ent.TS.UnixMilli()
		} else {
			ent.TS = now
			ent.TSMs = nowMs
		}
	}
	rules := e.getRules()
	if len(rules) == 0 {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, r := range rules {
		if !matchRule(r, ent) {
			continue
		}
		// 阈值规则：同一台设备在 WindowSec 内命中达到 Threshold 条才触发（滑动窗口）
		if r.Threshold > 1 {
			key := fmt.Sprintf("t:%d|%s|%s", r.ID, ent.Host, ent.IP)
			if last, ok := e.lastNotify[key]; ok && nowMs-last < int64(r.Cooldown)*1000 {
				continue
			}
			win := r.WindowSec
			if win <= 0 {
				win = 60
			}
			cut := nowMs - int64(win)*1000
			hits := e.win[key]
			kept := hits[:0]
			for _, t := range hits {
				if t > cut {
					kept = append(kept, t)
				}
			}
			kept = append(kept, nowMs)
			e.win[key] = kept
			if len(kept) < r.Threshold {
				continue
			}
			firstMs := kept[0]
			if b := e.pending[key]; b != nil {
				b.count = len(kept)
				b.entry = ent
				b.lastMs = nowMs
				if firstMs < b.firstMs || b.firstMs <= 0 {
					b.firstMs = firstMs
				}
			} else {
				merge := r.MergeSec
				if merge <= 0 {
					merge = 60
				}
				e.pending[key] = &pendingBatch{
					key: key, rule: r, entry: ent,
					firstMs: firstMs, lastMs: nowMs, count: len(kept),
					deadline: now.Add(time.Duration(merge) * time.Second),
				}
			}
			delete(e.win, key)
			continue
		}
		fp := entryFingerprint(r.ID, ent)
		if last, ok := e.lastNotify[fp]; ok && nowMs-last < int64(r.Cooldown)*1000 {
			continue // 重复提醒冷却期内：不重复推送
		}
		b := e.pending[fp]
		if b == nil {
			merge := r.MergeSec
			if merge <= 0 {
				merge = 60
			}
			e.pending[fp] = &pendingBatch{
				key: fp, rule: r, entry: ent,
				firstMs: ent.TSMs, lastMs: ent.TSMs, count: 1,
				deadline: now.Add(time.Duration(merge) * time.Second),
			}
			continue
		}
		// 合并窗口内的相同命中：累计条数、更新最新样本与时间范围
		b.count++
		b.entry = ent
		if ent.TSMs < b.firstMs || b.firstMs <= 0 {
			b.firstMs = ent.TSMs
		}
		if ent.TSMs > b.lastMs || b.lastMs <= 0 {
			b.lastMs = ent.TSMs
		}
	}
}

// pruneWindows 清理长时间没有新命中的滑动窗口，避免内存无限增长。
func (e *AlertEngine) pruneWindows(nowMs int64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.win) == 0 {
		return
	}
	cut := nowMs - 3600*1000
	for k, hits := range e.win {
		i := 0
		for i < len(hits) && hits[i] <= cut {
			i++
		}
		if i > 0 {
			if i >= len(hits) {
				delete(e.win, k)
			} else {
				e.win[k] = append([]int64(nil), hits[i:]...)
			}
		}
	}
}

func (e *AlertEngine) flushDue() {
	now := time.Now()
	e.pruneWindows(now.UnixMilli())
	e.mu.Lock()
	var jobs []pushJob
	for k, b := range e.pending {
		if !now.Before(b.deadline) {
			jobs = append(jobs, pushJob{key: b.key, rule: b.rule, entry: b.entry, count: b.count, firstMs: b.firstMs, lastMs: b.lastMs})
			delete(e.pending, k)
			// 进入冷却：后续相同命中不再入队（即使还在发送队列里等待全局限速）
			e.lastNotify[b.key] = now.UnixMilli()
		}
	}
	sort.Slice(jobs, func(i, j int) bool { return jobs[i].firstMs < jobs[j].firstMs })
	e.mu.Unlock()
	for _, job := range jobs {
		select {
		case e.out <- job:
		default:
			log.Printf("告警推送队列已满，丢弃一条通知（规则 %s）", job.rule.Name)
		}
	}
}

func (e *AlertEngine) sender(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case job := <-e.out:
			e.processJob(ctx, job)
		}
	}
}

// inAlertMaintenance 判断当前是否处于告警维护窗口或临时静音期。
// 支持跨天窗口（如 23:00-06:00）。
func inAlertMaintenance(cfg Config, now time.Time) bool {
	if cfg.AlertMuteUntil > now.UnixMilli() {
		return true
	}
	if !cfg.MaintEnable {
		return false
	}
	start, end := cfg.MaintStart, cfg.MaintEnd
	if start == "" || end == "" || start == end {
		return false
	}
	hm := now.Format("15:04")
	if start < end {
		return hm >= start && hm < end
	}
	return hm >= start || hm < end
}

func (e *AlertEngine) processJob(ctx context.Context, job pushJob) {
	cfg := getCfg()
	// 维护窗口 / 临时静音期间不发告警通知（也不写告警记录）
	if inAlertMaintenance(cfg, time.Now()) {
		log.Printf("告警处于维护窗口或临时静音，跳过推送（规则 %s）", job.rule.Name)
		return
	}
	// 全局最小发送间隔：所有规则/通道共用，防止推送平台限流
	gap := time.Duration(clampPushInterval(cfg.PushMinIntervalSec)) * time.Second
	e.mu.Lock()
	last := e.lastGlobal
	e.mu.Unlock()
	if last > 0 {
		if wait := gap - time.Since(time.UnixMilli(last)); wait > 0 {
			t := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				t.Stop()
				return
			case <-t.C:
			}
		}
	}
	msg := buildPushMessage(e.store, job.rule, job.entry, job.count, job.firstMs, job.lastMs)
	var err error
	// 推送失败有限重试：最多 3 次（失败后等 2s、4s），仍受上面的全局限速约束
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Duration(1<<uint(attempt)) * time.Second):
			}
			e.mu.Lock()
			e.lastGlobal = time.Now().UnixMilli()
			e.mu.Unlock()
		}
		err = sendPushNotification(cfg, job.rule.Channel, job.rule.Target, msg)
		if err == nil {
			break
		}
	}
	sentAt := time.Now().UnixMilli()
	e.mu.Lock()
	e.lastGlobal = sentAt
	if job.key != "" {
		e.lastNotify[job.key] = sentAt
	}
	e.mu.Unlock()

	alertMsg := msg.Body
	if err != nil {
		log.Printf("推送失败（规则 %s，通道 %s）：%v", job.rule.Name, job.rule.Channel, err)
		alertMsg += "\n通知失败：" + err.Error()
	}
	res, _ := e.store.db.Exec(`INSERT INTO alerts(rule_id,ts,name,count,message,ok) VALUES(?,?,?,?,?,?)`,
		job.rule.ID, sentAt, job.rule.Name, job.count, alertMsg, boolInt(err == nil))
	_, _ = e.store.db.Exec(`UPDATE rules SET last_fire=?, last_count=?, fired=fired+1 WHERE id=?`,
		sentAt, job.count, job.rule.ID)
	if cfg.AIAutoAlert && aiConfigured(cfg) && res != nil {
		if aid, err2 := res.LastInsertId(); err2 == nil && aid > 0 {
			a := Alert{ID: aid, RuleID: job.rule.ID, TS: sentAt, Name: job.rule.Name, Count: int64(job.count), Message: alertMsg, OK: err == nil}
			go func() {
				if _, err := AnalyzeAlert(e.store, a); err != nil {
					log.Printf("告警 AI 分析失败: %v", err)
				}
			}()
		}
	}
}

// TestRule 发送一条测试通知：优先取最近 24 小时内最新命中日志作为样例，否则使用测试样例。
// 不影响合并队列与冷却状态。
func (e *AlertEngine) TestRule(r Rule) (int64, string, error) {
	cfg := getCfg()
	if r.Channel == "" {
		r.Channel = "webhook"
	}
	now := time.Now()
	sample := Entry{
		TS: now, TSMs: now.UnixMilli(), Host: "测试设备", App: "fnlogs",
		Severity: 6, Proto: "test", Msg: "这是一条测试通知",
	}
	var count int64
	from := now.Add(-24 * time.Hour).UnixMilli()
	if rows, err := e.store.db.Query(`SELECT ts,host,ip,app,facility,severity,proto,msg FROM logs
		WHERE ts>=? ORDER BY ts DESC LIMIT 3000`, from); err == nil {
		for rows.Next() {
			var en Entry
			var ts int64
			var fac, sev int
			if rows.Scan(&ts, &en.Host, &en.IP, &en.App, &fac, &sev, &en.Proto, &en.Msg) != nil {
				continue
			}
			en.TSMs = ts
			en.TS = time.UnixMilli(ts)
			en.Facility = fac
			en.Severity = sev
			if matchRule(r, en) {
				if count == 0 {
					sample = en
				}
				count++
			}
		}
		rows.Close()
	}
	msg := buildPushMessage(e.store, r, sample, int(count), sample.TSMs, sample.TSMs)
	if err := sendPushNotification(cfg, r.Channel, r.Target, msg); err != nil {
		return count, sample.Msg, err
	}
	return count, sample.Msg, nil
}

func sendMail(cfg Config, to, subject, body string) error {
	if cfg.SMTPHost == "" || to == "" {
		return fmt.Errorf("未配置 SMTP 或收件人")
	}
	port := cfg.SMTPPort
	if port == 0 {
		port = 465
	}
	from := cfg.SMTPFrom
	if from == "" {
		from = cfg.SMTPUser
	}
	if from == "" {
		from = "fnlogs@localhost"
	}
	var auth smtp.Auth
	if cfg.SMTPUser != "" {
		auth = smtp.PlainAuth("", cfg.SMTPUser, cfg.SMTPPass, cfg.SMTPHost)
	}
	msg := []byte("To: " + to + "\r\nFrom: " + from + "\r\nSubject: " + mimeHeader(subject) +
		"\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\n\r\n" + body + "\r\n")
	addr := net.JoinHostPort(cfg.SMTPHost, fmt.Sprint(port))
	if port == 465 {
		return smtpSendTLS(addr, cfg.SMTPHost, auth, from, []string{to}, msg)
	}
	return smtp.SendMail(addr, auth, from, []string{to}, msg)
}

func mimeHeader(s string) string {
	return "=?UTF-8?B?" + base64Std(s) + "?="
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
