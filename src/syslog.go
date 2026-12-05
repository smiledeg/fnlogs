package main

import (
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Entry 是一条归一化后的日志记录。
// 所有采集通道（syslog UDP/TCP、HTTP 写入、文件 tail）最终都产出 Entry。
type Entry struct {
	ID       int64     `json:"id,omitempty"`
	TS       time.Time `json:"-"`
	Host     string    `json:"host"`
	IP       string    `json:"ip"`
	App      string    `json:"app"`
	Facility int       `json:"facility"`
	Severity int       `json:"severity"`
	Proto    string    `json:"proto"`
	Msg      string    `json:"msg"`
	Raw      string    `json:"raw,omitempty"`
	// TSMs 便于前端直接使用，避免时区解析歧义
	TSMs int64 `json:"ts"`
}

var monthIdx = map[string]time.Month{
	"Jan": time.January, "Feb": time.February, "Mar": time.March,
	"Apr": time.April, "May": time.May, "Jun": time.June,
	"Jul": time.July, "Aug": time.August, "Sep": time.September,
	"Oct": time.October, "Nov": time.November, "Dec": time.December,
}

// 严重级别（RFC 5424 §6.2.1）
var severityNames = []string{"紧急", "警报", "严重", "错误", "警告", "通知", "信息", "调试"}
var severityShort = []string{"emerg", "alert", "crit", "err", "warning", "notice", "info", "debug"}

// 设施（RFC 5424 §6.2.1）
var facilityNames = []string{
	"kern", "user", "mail", "daemon", "auth", "syslog", "lpr", "news",
	"uucp", "cron", "authpriv", "ftp", "ntp", "audit", "alert", "clock",
	"local0", "local1", "local2", "local3", "local4", "local5", "local6", "local7",
}

func sevName(v int) string {
	if v >= 0 && v < len(severityShort) {
		return severityShort[v]
	}
	return "info"
}

func facName(v int) string {
	if v >= 0 && v < len(facilityNames) {
		return facilityNames[v]
	}
	return "user"
}

// ParseSyslog 解析一条原始报文，兼容 RFC 3164 / RFC 5424 / 无 PRI 的裸文本。
// 解析失败时不会丢数据：整段原文进 Msg，时间取接收时间，来源取 peer IP。
func ParseSyslog(raw []byte, now time.Time) Entry {
	e := Entry{TS: now, Facility: 1, Severity: 6, Proto: "syslog"}
	s := strings.TrimRight(string(raw), "\r\n\x00")
	s = strings.TrimPrefix(s, "\ufeff")
	if s == "" {
		e.Msg = ""
		e.Raw = string(raw)
		return e
	}

	// PRI：<0..191>
	if s[0] == '<' {
		if i := strings.IndexByte(s, '>'); i > 1 && i <= 4 {
			if p, err := strconv.Atoi(s[1:i]); err == nil && p >= 0 && p <= 191 {
				e.Facility = p / 8
				e.Severity = p % 8
				s = s[i+1:]
			}
		}
	}

	// RFC 5424：VERSION SP TIMESTAMP SP HOSTNAME SP APP-NAME SP PROCID SP MSGID SP SD [SP MSG]
	if len(s) > 2 && s[0] >= '1' && s[0] <= '9' && s[1] == ' ' {
		if ts, host, app, msg, ok := parse5424(s[2:], now); ok {
			e.TS, e.Host, e.App, e.Msg = ts, host, app, msg
			e.Raw = string(raw)
			return e
		}
	}

	// RFC 3164：MMM dd HH:MM:SS HOSTNAME TAG: MSG
	if len(s) >= 16 && s[3] == ' ' {
		if ts, host, app, msg, ok := parse3164(s, now); ok {
			e.TS, e.Host, e.App, e.Msg = ts, host, app, msg
			e.Raw = string(raw)
			return e
		}
	}

	e.Msg = s
	e.Raw = string(raw)
	if !utf8.ValidString(e.Msg) {
		e.Msg = strings.ToValidUTF8(e.Msg, "\uFFFD")
	}
	return e
}

func parse5424(b string, now time.Time) (ts time.Time, host, app, msg string, ok bool) {
	fields := make([]string, 0, 5)
	rest := b
	for i := 0; i < 5; i++ {
		sp := strings.IndexByte(rest, ' ')
		if sp < 0 {
			return now, "", "", "", false
		}
		fields = append(fields, rest[:sp])
		rest = rest[sp+1:]
	}
	ts = parseTimestamp(fields[0], now)
	host = nilDash(fields[1])
	app = nilDash(fields[2])
	// 跳过结构化数据
	if strings.HasPrefix(rest, "-") {
		rest = rest[1:]
	} else if strings.HasPrefix(rest, "[") {
		rest = rest[skipStructuredData(rest):]
	}
	msg = strings.TrimPrefix(rest, " ")
	return ts, host, app, msg, true
}

// skipStructuredData 返回结构化数据结束后的偏移（[id k="v"][id2 ...] 形式）。
func skipStructuredData(s string) int {
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '[':
			depth++
		case ']':
			depth--
			if depth == 0 {
				return i + 1
			}
		}
	}
	return len(s)
}

func parse3164(s string, now time.Time) (ts time.Time, host, app, msg string, ok bool) {
	mon, found := monthIdx[s[0:3]]
	if !found {
		return now, "", "", "", false
	}
	dayPart := strings.TrimSpace(s[4:6])
	day, err := strconv.Atoi(dayPart)
	if err != nil || day < 1 || day > 31 {
		return now, "", "", "", false
	}
	t, err := time.Parse("15:04:05", s[7:15])
	if err != nil {
		return now, "", "", "", false
	}
	ts = time.Date(now.Year(), mon, day, t.Hour(), t.Minute(), t.Second(), 0, now.Location())
	// 没有年份：如果比当前时间晚一天以上，说明是去年的日志
	if ts.After(now.Add(24 * time.Hour)) {
		ts = ts.AddDate(-1, 0, 0)
	}

	rest := strings.TrimPrefix(s[15:], " ")
	if rest == "" {
		return ts, "", "", "", true
	}
	// 有 hostname 时：host 后紧跟 tag；无 hostname 时直接是 tag
	sp := strings.IndexByte(rest, ' ')
	if sp < 0 {
		return ts, "", cleanTag(rest), "", true
	}
	host = rest[:sp]
	tail := rest[sp+1:]
	if !strings.Contains(host, ":") && strings.Contains(tail, ":") {
		app, msg = splitTag(tail)
		return ts, nilDash(host), app, msg, true
	}
	app, msg = splitTag(rest)
	return ts, "", app, msg, true
}

func splitTag(s string) (app, msg string) {
	i := strings.IndexByte(s, ':')
	if i > 0 && i < 48 && !strings.ContainsAny(s[:i], " \t") {
		return cleanTag(s[:i]), strings.TrimPrefix(s[i+1:], " ")
	}
	// 形如 "kernel: ..." 之外的少见格式，全部当正文
	return "", s
}

func cleanTag(t string) string {
	if i := strings.IndexByte(t, '['); i > 0 {
		t = t[:i]
	}
	return nilDash(t)
}

func nilDash(s string) string {
	if s == "-" || s == "" {
		return ""
	}
	return s
}

func parseTimestamp(s string, now time.Time) time.Time {
	if s == "-" || s == "" {
		return now
	}
	layouts := []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05.999999Z07:00",
		"2006-01-02 15:04:05",
	}
	for _, l := range layouts {
		if t, err := time.Parse(l, s); err == nil {
			return t
		}
	}
	return now
}
