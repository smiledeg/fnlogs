package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/smtp"
	"regexp"
	"strings"
	"time"
)

func compileRegex(p string) (*regexp.Regexp, error) {
	if !strings.HasPrefix(p, "(?") {
		p = "(?i)" + p
	}
	return regexp.Compile(p)
}

// Rule 是一条告警规则：在 window_sec 秒内，满足 设备/级别/关键词 的条数达到
// threshold 就触发一次通知，cooldown 秒内不重复打扰。
type Rule struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Enabled   bool   `json:"enabled"`
	Host      string `json:"host"`
	SevMax    int    `json:"sev_max"`
	Keyword   string `json:"keyword"`
	WindowSec int    `json:"window_sec"`
	Threshold int    `json:"threshold"`
	Cooldown  int    `json:"cooldown"`
	Channel   string `json:"channel"`
	Target    string `json:"target"`
	LastFire  int64  `json:"last_fire"`
	LastCount int64  `json:"last_count"`
	Fired     int64  `json:"fired"`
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
	rows, err := s.db.Query(`SELECT id,name,enabled,host,sev_max,keyword,window_sec,threshold,cooldown,channel,target,last_fire,last_count,fired
		FROM rules ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Rule{}
	for rows.Next() {
		var r Rule
		var en int
		if err := rows.Scan(&r.ID, &r.Name, &en, &r.Host, &r.SevMax, &r.Keyword, &r.WindowSec, &r.Threshold,
			&r.Cooldown, &r.Channel, &r.Target, &r.LastFire, &r.LastCount, &r.Fired); err != nil {
			return nil, err
		}
		r.Enabled = en != 0
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) SaveRule(r Rule) (int64, error) {
	if r.Name == "" {
		r.Name = "未命名规则"
	}
	if r.WindowSec <= 0 {
		r.WindowSec = 300
	}
	if r.Threshold <= 0 {
		r.Threshold = 1
	}
	if r.Cooldown <= 0 {
		r.Cooldown = 900
	}
	if r.SevMax < 0 || r.SevMax > 7 {
		r.SevMax = 3
	}
	en := 0
	if r.Enabled {
		en = 1
	}
	if r.Channel == "" {
		r.Channel = "webhook"
	}
	if r.ID > 0 {
		_, err := s.db.Exec(`UPDATE rules SET name=?,enabled=?,host=?,sev_max=?,keyword=?,window_sec=?,threshold=?,
			cooldown=?,channel=?,target=? WHERE id=?`,
			r.Name, en, r.Host, r.SevMax, r.Keyword, r.WindowSec, r.Threshold, r.Cooldown, r.Channel, r.Target, r.ID)
		return r.ID, err
	}
	res, err := s.db.Exec(`INSERT INTO rules(name,enabled,host,sev_max,keyword,window_sec,threshold,cooldown,channel,target)
		VALUES(?,?,?,?,?,?,?,?,?,?)`,
		r.Name, en, r.Host, r.SevMax, r.Keyword, r.WindowSec, r.Threshold, r.Cooldown, r.Channel, r.Target)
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

// ---------- 告警引擎 ----------

type AlertEngine struct {
	store *Store
}

func (e *AlertEngine) Start(ctx context.Context) {
	go func() {
		t := time.NewTicker(15 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				e.tick()
			}
		}
	}()
}

func (e *AlertEngine) tick() {
	rules, err := e.store.Rules()
	if err != nil {
		return
	}
	now := time.Now()
	for _, r := range rules {
		if !r.Enabled {
			continue
		}
		if r.LastFire > 0 && now.UnixMilli()-r.LastFire < int64(r.Cooldown)*1000 {
			continue
		}
		count, sample, err := e.count(r, now)
		if err != nil {
			continue
		}
		if count < int64(r.Threshold) {
			continue
		}
		msg := fmt.Sprintf("规则「%s」在 %d 秒内命中 %d 条（阈值 %d）。最新一条：%s",
			r.Name, r.WindowSec, count, r.Threshold, truncate(sample, 200))
		ok := true
		if err := e.notify(r, count, msg); err != nil {
			ok = false
			msg += "\n通知失败：" + err.Error()
		}
		res, _ := e.store.db.Exec(`INSERT INTO alerts(rule_id,ts,name,count,message,ok) VALUES(?,?,?,?,?,?)`,
			r.ID, now.UnixMilli(), r.Name, count, msg, boolInt(ok))
		_, _ = e.store.db.Exec(`UPDATE rules SET last_fire=?, last_count=?, fired=fired+1 WHERE id=?`,
			now.UnixMilli(), count, r.ID)
		// 开了「新告警自动 AI 分析」就后台跑一次，不阻塞告警与通知
		if cfg := getCfg(); cfg.AIAutoAlert && aiConfigured(cfg) && res != nil {
			if aid, err := res.LastInsertId(); err == nil && aid > 0 {
				a := Alert{ID: aid, RuleID: r.ID, TS: now.UnixMilli(), Name: r.Name, Count: count, Message: msg, OK: ok}
				go func() {
					if _, err := AnalyzeAlert(e.store, a); err != nil {
						log.Printf("告警 AI 分析失败: %v", err)
					}
				}()
			}
		}
	}
}

func (e *AlertEngine) count(r Rule, now time.Time) (int64, string, error) {
	from := now.Add(-time.Duration(r.WindowSec) * time.Second).UnixMilli()
	q := `SELECT COUNT(*) FROM logs l WHERE l.ts>=? AND l.severity<=?`
	args := []any{from, r.SevMax}
	if r.Host != "" {
		q += ` AND (l.host GLOB ? OR l.ip GLOB ?)`
		args = append(args, r.Host, r.Host)
	}
	if r.Keyword != "" {
		for _, t := range splitTerms(r.Keyword) {
			if len([]rune(t)) >= 3 {
				q += ` AND l.id IN (SELECT rowid FROM logs_fts WHERE logs_fts MATCH ?)`
				args = append(args, quoteFTS(t))
			} else {
				q += ` AND l.msg LIKE ?`
				args = append(args, "%"+t+"%")
			}
		}
	}
	var n int64
	if err := e.store.db.QueryRow(q, args...).Scan(&n); err != nil {
		return 0, "", err
	}
	var sample string
	if n > 0 {
		sq := strings.Replace(q, "SELECT COUNT(*)", "SELECT l.msg", 1)
		sq += ` ORDER BY l.ts DESC LIMIT 1`
		_ = e.store.db.QueryRow(sq, args...).Scan(&sample)
	}
	return n, sample, nil
}

func (e *AlertEngine) notify(r Rule, count int64, msg string) error {
	cfg := getCfg()
	title := "飞牛日志中心 · " + r.Name
	switch r.Channel {
	case "email":
		return sendMail(cfg, r.Target, title, msg)
	case "wecom":
		return postJSON(r.Target, map[string]any{
			"msgtype": "text",
			"text":    map[string]string{"content": title + "\n" + msg},
		})
	case "dingtalk":
		return postJSON(r.Target, map[string]any{
			"msgtype": "text",
			"text":    map[string]string{"content": title + "\n" + msg},
		})
	case "feishu":
		return postJSON(r.Target, map[string]any{
			"msg_type": "text",
			"content":  map[string]string{"text": title + "\n" + msg},
		})
	default: // webhook
		return postJSON(r.Target, map[string]any{
			"app":     "fnlogs",
			"rule":    r.Name,
			"host":    r.Host,
			"count":   count,
			"window":  r.WindowSec,
			"ts":      time.Now().UnixMilli(),
			"message": msg,
		})
	}
}

func postJSON(url string, payload any) error {
	if url == "" {
		return fmt.Errorf("通知地址为空")
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: 8 * time.Second}
	resp, err := client.Post(url, "application/json", bytes.NewReader(b))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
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
