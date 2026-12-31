package main

import (
	"regexp"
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
	// RFC 5424 元数据（PROCID / MSGID / 结构化数据）；原样保留在 Raw 中
	ProcID       string `json:"procid,omitempty"`
	MsgID        string `json:"msgid,omitempty"`
	StructData   string `json:"sd,omitempty"`
	KeepRaw      bool   `json:"-"`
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
	// 统一转成 UTF-8：合法 UTF-8 原样保留；GBK / GB18030 中文日志自动转码，避免乱码
	txt := decodeText(raw)
	s := strings.TrimRight(txt, "\r\n\x00")
	s = strings.TrimPrefix(s, "\ufeff")
	if s == "" {
		e.Msg = ""
		e.Raw = txt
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
		if m, ok := parse5424(s[2:], now); ok {
			e.TS, e.Host, e.App, e.Msg = m.ts, m.host, m.app, m.msg
			e.ProcID, e.MsgID, e.StructData = m.procid, m.msgid, m.sd
			e.Raw = txt
			e.KeepRaw = m.procid != "" || m.msgid != "" || m.sd != ""
			return e
		}
	}

	// RFC 3164：MMM dd HH:MM:SS HOSTNAME TAG: MSG
	if len(s) >= 16 && s[3] == ' ' {
		if ts, host, app, msg, ok := parse3164(s, now); ok {
			e.TS, e.Host, e.App, e.Msg = ts, host, app, msg
			e.Raw = txt
			return e
		}
	}

	// 非标准时间戳启发式：没有 PRI 的 ISO 前缀（2026-12-27 22:43:01 host app: msg
	// 或 2026-12-27T22:43:01Z ...），很多应用/容器日志长这样
	if ts, rest, ok := parseISOPrefix(s, now); ok {
		host, app, msg := parseRestHostTag(rest)
		e.TS, e.Host, e.App, e.Msg = ts, host, app, msg
		e.Raw = txt
		return e
	}

	e.Msg = s
	e.Raw = txt
	if !utf8.ValidString(e.Msg) {
		e.Msg = strings.ToValidUTF8(e.Msg, "\uFFFD")
	}
	return e
}

type syslog5424 struct {
	ts              time.Time
	host, app       string
	procid, msgid   string
	sd              string
	msg             string
}

func parse5424(b string, now time.Time) (syslog5424, bool) {
	var m syslog5424
	fields := make([]string, 0, 5)
	rest := b
	for i := 0; i < 5; i++ {
		sp := strings.IndexByte(rest, ' ')
		if sp < 0 {
			return m, false
		}
		fields = append(fields, rest[:sp])
		rest = rest[sp+1:]
	}
	m.ts = parseTimestamp(fields[0], now)
	m.host = nilDash(fields[1])
	m.app = nilDash(fields[2])
	m.procid = nilDash(fields[3])
	m.msgid = nilDash(fields[4])
	// 结构化数据：保留原文（"-" 表示无）
	if strings.HasPrefix(rest, "-") {
		rest = rest[1:]
	} else if strings.HasPrefix(rest, "[") {
		n := skipStructuredData(rest)
		m.sd = strings.TrimSpace(rest[:n])
		rest = rest[n:]
	}
	m.msg = strings.TrimPrefix(rest, " ")
	return m, true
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

var isoPrefixRe = regexp.MustCompile(`^(\d{4})[-/](\d{1,2})[-/](\d{1,2})[T ](\d{2}:\d{2}:\d{2})(?:[.,](\d{1,6}))?(Z|[+-]\d{2}:?\d{2})?\s*`)

// parseISOPrefix 解析没有 PRI 的 ISO 风格行首时间戳，返回时间与剩余文本。
func parseISOPrefix(s string, now time.Time) (time.Time, string, bool) {
	m := isoPrefixRe.FindStringSubmatch(s)
	if m == nil {
		return now, "", false
	}
	loc := now.Location()
	if z := m[6]; z != "" && z != "Z" && z != "z" {
		loc = time.FixedZone("", parseTZOffset(z))
	} else if z == "Z" || z == "z" {
		loc = time.UTC
	}
	hms := strings.Split(m[4], ":")
	hh, _ := strconv.Atoi(hms[0])
	mm, _ := strconv.Atoi(hms[1])
	ss, _ := strconv.Atoi(hms[2])
	ns := 0
	if frac := m[5]; frac != "" {
		for len(frac) < 9 {
			frac += "0"
		}
		ns, _ = strconv.Atoi(frac[:9])
	}
	y, _ := strconv.Atoi(m[1])
	mo, _ := strconv.Atoi(m[2])
	d, _ := strconv.Atoi(m[3])
	if mo < 1 || mo > 12 || d < 1 || d > 31 || hh > 23 || mm > 59 || ss > 59 {
		return now, "", false
	}
	ts := time.Date(y, time.Month(mo), d, hh, mm, ss, ns, loc)
	return ts, strings.TrimSpace(s[len(m[0]):]), true
}

func parseTZOffset(z string) int {
	sign := 1
	if strings.HasPrefix(z, "-") {
		sign = -1
	}
	z = strings.TrimLeft(z, "+-")
	z = strings.ReplaceAll(z, ":", "")
	h, m := 0, 0
	if len(z) >= 4 {
		h, _ = strconv.Atoi(z[:2])
		m, _ = strconv.Atoi(z[2:4])
	} else if len(z) == 2 {
		h, _ = strconv.Atoi(z)
	}
	return sign * (h*3600 + m*60)
}

// parseRestHostTag 解析时间戳后面的 [HOST] [TAG:] MSG 部分（容错为启发式）。
func parseRestHostTag(rest string) (host, app, msg string) {
	if rest == "" {
		return "", "", ""
	}
	sp := strings.IndexByte(rest, ' ')
	if sp < 0 {
		if a, mseg := splitTag(rest); a != "" {
			return "", a, mseg
		}
		return "", "", rest
	}
	first := rest[:sp]
	tail := rest[sp+1:]
	if !strings.Contains(first, ":") && len(first) <= 64 && looksLikeHost(first) && strings.Contains(tail, ":") {
		a, mseg := splitTag(tail)
		return nilDash(first), a, mseg
	}
	a, mseg := splitTag(rest)
	return "", a, mseg
}

func looksLikeHost(s string) bool {
	if s == "" || strings.HasPrefix(s, "-") {
		return false
	}
	for _, r := range s {
		if r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '.' || r == '-' || r == '_' || r == ':' || r == '(' || r == ')' || r > 127 {
			continue
		}
		return false
	}
	return true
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
