package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

var (
	pushPlusSendURL = "https://www.pushplus.plus/send"
	barkPushURL     = "https://api.day.app/push"
)

// pushMessage 是一次通知的内容：标题与正文分开保存，
// PushPlus / Bark 等接口标题单独传，正文不再重复标题（修复标题重复显示）。
type pushMessage struct {
	Title   string
	Body    string
	Rule    Rule
	Entry   Entry
	Count   int
	Source  string
	Content string
	TimeStr string
}

func deviceSource(store *Store, host, ip string) string {
	label := ""
	if store != nil && host != "" {
		label = store.DeviceLabel(host)
	}
	name := strings.TrimSpace(label)
	if name == "" {
		name = strings.TrimSpace(host)
	}
	if name == "" {
		name = strings.TrimSpace(ip)
	}
	if name == "" {
		name = "未知设备"
	}
	var extra []string
	if host != "" && host != name && host != ip {
		extra = append(extra, host)
	}
	if ip != "" && ip != host && ip != name {
		extra = append(extra, ip)
	}
	if len(extra) > 0 {
		return name + "（" + strings.Join(extra, " · ") + "）"
	}
	return name
}

func formatPushTime(tsMs int64) string {
	if tsMs <= 0 {
		return time.Now().In(time.Local).Format("2006-01-02 15:04:05")
	}
	return time.UnixMilli(tsMs).In(time.Local).Format("2006-01-02 15:04:05")
}

func entryTimeMs(e Entry) int64 {
	if e.TSMs > 0 {
		return e.TSMs
	}
	if !e.TS.IsZero() {
		return e.TS.UnixMilli()
	}
	return time.Now().UnixMilli()
}

// buildPushMessage 组装标题 + 结构化字段正文（不含「级别」字段；CPU 告警附加 Top3 进程）。
// firstMs / lastMs 是本次合并窗口内最早与最新命中日志的时间；count 为命中条数。
func buildPushMessage(store *Store, r Rule, ent Entry, count int, firstMs, lastMs int64) *pushMessage {
	source := deviceSource(store, ent.Host, ent.IP)
	title := "飞牛日志中心 · " + r.Name
	if source != "" && source != "未知设备" {
		title += " · " + source
	}
	content, _ := humanizeDHCPMessage(ent.Msg)
	if strings.TrimSpace(content) == "" {
		content = ent.Msg
	}
	timeStr := formatPushTime(lastMs)
	if firstMs > 0 && lastMs > 0 && firstMs/1000 != lastMs/1000 {
		timeStr = formatPushTime(firstMs) + " ~ " + formatPushTime(lastMs)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "来源设备：%s\n", source)
	fmt.Fprintf(&b, "时间：%s\n", timeStr)
	if app := strings.TrimSpace(ent.App); app != "" {
		fmt.Fprintf(&b, "程序：%s\n", app)
	}
	fmt.Fprintf(&b, "内容：%s\n", content)
	if count > 1 {
		merge := r.MergeSec
		if merge <= 0 {
			merge = 60
		}
		fmt.Fprintf(&b, "合并：%d 秒内共命中 %d 条\n", merge, count)
	}
	if isCPUAlert(r, ent.Msg) {
		if lines := formatTopCPULines(sampleTopCPU(3)); lines != "" {
			b.WriteString(lines)
			b.WriteString("\n")
		}
	}
	body := strings.TrimRight(b.String(), "\n")
	return &pushMessage{
		Title: title, Body: body, Rule: r, Entry: ent, Count: count,
		Source: source, Content: content, TimeStr: timeStr,
	}
}

// pushHTML 把纯文本字段渲染成简单 HTML 卡片（PushPlus template=html 时使用）。
// 标题由平台 title 字段单独展示，正文不重复标题。
func pushHTML(m *pushMessage) string {
	var b strings.Builder
	b.WriteString(`<div style="font-family:-apple-system,Segoe UI,Roboto,sans-serif;font-size:14px;line-height:1.7;color:#222">`)
	lines := strings.Split(m.Body, "\n")
	inTop := false
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "当前占用 Top") {
			inTop = true
			b.WriteString(`<div style="margin-top:8px"><b>` + html.EscapeString(line) + `</b></div>`)
			continue
		}
		if inTop {
			b.WriteString(`<div>` + html.EscapeString(line) + `</div>`)
			continue
		}
		if i := strings.Index(line, "："); i > 0 && i <= 8 {
			b.WriteString(`<div><b>` + html.EscapeString(line[:i+1]) + `</b>` + html.EscapeString(line[i+3:]) + `</div>`)
			continue
		}
		b.WriteString(`<div>` + html.EscapeString(line) + `</div>`)
	}
	b.WriteString(`</div>`)
	return b.String()
}

func isCPUAlert(r Rule, msg string) bool {
	s := strings.ToLower(r.Name + " " + r.Keyword + " " + msg)
	if strings.Contains(s, "cpu") {
		return true
	}
	return strings.Contains(s, "处理器") && (strings.Contains(s, "使用率") || strings.Contains(s, "占用") || strings.Contains(s, "告警") || strings.Contains(s, "高"))
}

// ---------- DHCP 报文转写 ----------

var (
	dhcpMsgRe     = regexp.MustCompile(`(?i)^DHCP([A-Z]+)(?:\(([^)]*)\))?\s*(.*)$`)
	ipv4Re        = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b`)
	macRe         = regexp.MustCompile(`(?i)\b(?:[0-9a-f]{2}:){5}[0-9a-f]{2}\b`)
	trailingParen = regexp.MustCompile(`\(([^()]*)\)\s*$`)
)

var dhcpActions = map[string]string{
	"DISCOVER": "发现并请求地址",
	"OFFER":    "提供地址",
	"REQUEST":  "请求地址",
	"ACK":      "确认分配",
	"NAK":      "拒绝分配",
	"RELEASE":  "释放地址",
	"INFORM":   "查询配置",
	"DECLINE":  "拒绝地址",
	"EXPIRE":   "租约过期",
}

// humanizeDHCPMessage 把 dnsmasq / udhcp 的 DHCP syslog 转写成可读中文；
// 不是 DHCP 报文时返回 (原文, false)。
func humanizeDHCPMessage(msg string) (string, bool) {
	s := strings.TrimSpace(msg)
	// 有些链路把程序前缀留在正文里（dnsmasq-dhcp[123]: DHCPACK(...)）
	if i := strings.Index(s, "DHCP"); i > 0 && i <= 64 {
		prefix := s[:i]
		if !strings.ContainsAny(prefix, " :\t") || strings.HasSuffix(prefix, ": ") || strings.HasSuffix(prefix, " ") {
			s = s[i:]
		}
	}
	m := dhcpMsgRe.FindStringSubmatch(s)
	if m == nil {
		return msg, false
	}
	act := strings.ToUpper(m[1])
	cn, ok := dhcpActions[act]
	if !ok {
		return msg, false
	}
	iface := strings.TrimSpace(m[2])
	rest := strings.TrimSpace(m[3])

	ip, mac := ipv4Re.FindString(rest), macRe.FindString(rest)
	host := ""
	if pm := trailingParen.FindStringSubmatch(rest); pm != nil {
		cand := strings.TrimSpace(pm[1])
		if cand != "" {
			if host == "" {
				host = cand
			} else if iface == "" {
				iface = cand
			}
		}
		rest = strings.TrimSpace(trailingParen.ReplaceAllString(rest, ""))
	}
	// 去掉 IP/MAC 与常见连接词后剩余的通常是主机名
	left := ipv4Re.ReplaceAllString(rest, " ")
	left = macRe.ReplaceAllString(left, " ")
	for _, w := range []string{"on", "to", "from", "by", "via", "port", "interval", "for", "lease", "requested", "broadcast", "unicast"} {
		re := regexp.MustCompile(`(?i)\b` + w + `\b`)
		left = re.ReplaceAllString(left, " ")
	}
	left = strings.TrimSpace(strings.Join(strings.Fields(left), " "))
	if left != "" {
		if host == "" {
			host = left
		} else if !strings.Contains(host, left) {
			host = host + " " + left
		}
	}
	// 对 udhcpd 的 "DISCOVER on br-lan to 255.255.255.255" 这类广播请求，接口可能还在 rest 里
	if iface == "" && strings.Contains(strings.ToLower(rest), " on ") {
		fields := strings.Fields(rest)
		for i, f := range fields {
			if strings.EqualFold(f, "on") && i+1 < len(fields) {
				iface = fields[i+1]
				break
			}
		}
	}

	var parts []string
	if ip != "" && ip != "0.0.0.0" && ip != "255.255.255.255" {
		parts = append(parts, "IP "+ip)
	}
	if mac != "" {
		parts = append(parts, "MAC "+strings.ToLower(mac))
	}
	if host != "" {
		parts = append(parts, "主机名 "+host)
	}
	out := "DHCP" + act + "（" + cn + "）"
	if iface != "" {
		out += "，接口 " + iface
	}
	if len(parts) > 0 {
		out += "：" + strings.Join(parts, "，")
	}
	return out, true
}

// ---------- 通道发送 ----------

type httpResp struct {
	Status int
	Body   []byte
}

func postJSONResp(target string, payload any, timeout time.Duration) (*httpResp, error) {
	target = strings.TrimSpace(target)
	if target == "" {
		return nil, fmt.Errorf("通知目标为空")
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	client := &http.Client{Timeout: timeout}
	resp, err := client.Post(target, "application/json", bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	return &httpResp{Status: resp.StatusCode, Body: body}, nil
}

func parseJSONMap(b []byte) map[string]any {
	m := map[string]any{}
	_ = json.Unmarshal(b, &m)
	return m
}

func jsonInt(m map[string]any, keys ...string) (int64, bool) {
	for _, k := range keys {
		v, ok := m[k]
		if !ok || v == nil {
			continue
		}
		switch n := v.(type) {
		case float64:
			return int64(n), true
		case int64:
			return n, true
		case int:
			return int64(n), true
		case string:
			var x int64
			if _, err := fmt.Sscan(strings.TrimSpace(n), &x); err == nil {
				return x, true
			}
		}
	}
	return 0, false
}

func jsonStr(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				return s
			}
		}
	}
	return ""
}

func postTextChannel(target string, payload any) error {
	r, err := postJSONResp(target, payload, 10*time.Second)
	if err != nil {
		return err
	}
	if r.Status >= 300 {
		return fmt.Errorf("HTTP %d：%s", r.Status, truncate(strings.TrimSpace(string(r.Body)), 200))
	}
	return nil
}

// sendPushNotification 按通道发送。返回 nil 表示平台业务码也成功。
func sendPushNotification(cfg Config, channel, target string, msg *pushMessage) error {
	target = strings.TrimSpace(target)
	text := msg.Title
	if strings.TrimSpace(msg.Body) != "" {
		text += "\n" + msg.Body
	}
	switch strings.ToLower(strings.TrimSpace(channel)) {
	case "email", "mail":
		return sendMail(cfg, target, msg.Title, msg.Body)
	case "pushplus":
		if target == "" {
			return fmt.Errorf("PushPlus Token 为空")
		}
		payload := map[string]any{}
		token := target
		if strings.HasPrefix(target, "{") {
			if err := json.Unmarshal([]byte(target), &payload); err != nil {
				return fmt.Errorf("PushPlus 参数不是合法 JSON")
			}
			if s, _ := payload["token"].(string); strings.TrimSpace(s) == "" {
				return fmt.Errorf("PushPlus 参数缺少 token")
			}
			delete(payload, "content")
			delete(payload, "title")
		} else {
			if i := strings.IndexByte(token, '|'); i >= 0 {
				topic := strings.TrimSpace(token[i+1:])
				token = strings.TrimSpace(token[:i])
				if topic != "" {
					payload["topic"] = topic
				}
			}
			if token == "" {
				return fmt.Errorf("PushPlus Token 为空")
			}
			payload["token"] = token
			if _, ok := payload["template"]; !ok {
				payload["template"] = "txt"
			}
		}
		// 标题只通过 title 字段传，content 里不再拼标题，避免 PushPlus 标题重复显示
		payload["title"] = msg.Title
		if tpl, _ := payload["template"].(string); strings.EqualFold(strings.TrimSpace(tpl), "html") {
			payload["content"] = pushHTML(msg)
		} else {
			payload["content"] = msg.Body
		}
		if _, ok := payload["template"]; !ok {
			payload["template"] = "txt"
		}
		r, err := postJSONResp(pushPlusSendURL, payload, 12*time.Second)
		if err != nil {
			return err
		}
		m := parseJSONMap(r.Body)
		if code, ok := jsonInt(m, "code"); ok {
			if code != 200 {
				return fmt.Errorf("PushPlus code=%d %s", code, jsonStr(m, "msg", "message"))
			}
			return nil
		}
		if r.Status >= 300 {
			return fmt.Errorf("PushPlus HTTP %d：%s", r.Status, truncate(string(r.Body), 160))
		}
		return fmt.Errorf("PushPlus 返回无法解析：%s", truncate(string(r.Body), 160))
	case "bark":
		if target == "" {
			return fmt.Errorf("Bark 推送地址为空")
		}
		endpoint := target
		payload := map[string]any{"title": msg.Title, "body": msg.Body, "group": "日志中心"}
		// 只填 key 时走官方 /push 接口；填完整地址时直接向该地址 POST JSON（与 FNMessageBots 一致）
		if !strings.HasPrefix(target, "http://") && !strings.HasPrefix(target, "https://") {
			endpoint = barkPushURL
			payload["device_key"] = target
		}
		r, err := postJSONResp(endpoint, payload, 10*time.Second)
		if err != nil {
			return err
		}
		m := parseJSONMap(r.Body)
		if code, ok := jsonInt(m, "code"); ok {
			if code != 200 {
				return fmt.Errorf("Bark code=%d %s", code, jsonStr(m, "message", "msg"))
			}
			return nil
		}
		if r.Status >= 300 {
			return fmt.Errorf("Bark HTTP %d：%s", r.Status, truncate(string(r.Body), 160))
		}
		return nil
	case "wecom":
		r, err := postJSONResp(target, map[string]any{
			"msgtype": "text",
			"text":    map[string]string{"content": text},
		}, 10*time.Second)
		if err != nil {
			return err
		}
		m := parseJSONMap(r.Body)
		if code, ok := jsonInt(m, "errcode"); ok && code != 0 {
			return fmt.Errorf("企业微信 errcode=%d %s", code, jsonStr(m, "errmsg"))
		}
		if r.Status >= 300 {
			return fmt.Errorf("HTTP %d", r.Status)
		}
		return nil
	case "dingtalk":
		r, err := postJSONResp(target, map[string]any{
			"msgtype": "text",
			"text":    map[string]string{"content": text},
		}, 10*time.Second)
		if err != nil {
			return err
		}
		m := parseJSONMap(r.Body)
		if code, ok := jsonInt(m, "errcode"); ok && code != 0 {
			return fmt.Errorf("钉钉 errcode=%d %s", code, jsonStr(m, "errmsg"))
		}
		if r.Status >= 300 {
			return fmt.Errorf("HTTP %d", r.Status)
		}
		return nil
	case "feishu":
		r, err := postJSONResp(target, map[string]any{
			"msg_type": "text",
			"content":  map[string]string{"text": text},
		}, 10*time.Second)
		if err != nil {
			return err
		}
		m := parseJSONMap(r.Body)
		if code, ok := jsonInt(m, "code", "StatusCode"); ok && code != 0 {
			return fmt.Errorf("飞书 code=%d %s", code, jsonStr(m, "msg", "StatusMessage"))
		}
		if r.Status >= 300 {
			return fmt.Errorf("HTTP %d", r.Status)
		}
		return nil
	default: // webhook
		fields := []map[string]string{
			{"label": "来源设备", "value": msg.Source},
			{"label": "时间", "value": msg.TimeStr},
		}
		if msg.Entry.App != "" {
			fields = append(fields, map[string]string{"label": "程序", "value": msg.Entry.App})
		}
		fields = append(fields, map[string]string{"label": "内容", "value": msg.Content})
		if msg.Count > 1 {
			fields = append(fields, map[string]string{"label": "合并", "value": fmt.Sprintf("%d 秒内共命中 %d 条", msg.Rule.MergeSec, msg.Count)})
		}
		payload := map[string]any{
			"app":       "fnlogs",
			"rule":      msg.Rule.Name,
			"title":     msg.Title,
			"text":      msg.Body,
			"fields":    fields,
			"source":    msg.Source,
			"host":      msg.Entry.Host,
			"ip":        msg.Entry.IP,
			"app_name":  msg.Entry.App,
			"time":      msg.TimeStr,
			"time_ms":   entryTimeMs(msg.Entry),
			"count":     msg.Count,
			"merge_sec": msg.Rule.MergeSec,
			"content":   msg.Content,
			"message":   msg.Content,
			"raw_msg":   msg.Entry.Msg,
			"body":      msg.Body,
		}
		return postTextChannel(target, payload)
	}
}

func barkEndpoint(raw string) (endpoint, key string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return barkPushURL, ""
	}
	if strings.HasPrefix(raw, "http://") || strings.HasPrefix(raw, "https://") {
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" {
			return barkPushURL, raw
		}
		parts := strings.Split(strings.Trim(u.Path, "/"), "/")
		k := ""
		for i := len(parts) - 1; i >= 0; i-- {
			if p := strings.TrimSpace(parts[i]); p != "" {
				k = p
				break
			}
		}
		if k == "" {
			return barkPushURL, raw
		}
		return u.Scheme + "://" + u.Host + "/push", k
	}
	return barkPushURL, raw
}
