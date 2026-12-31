package main

import (
	"net"
	"regexp"
	"sort"
	"strings"
)

// 下载/导出时的日志脱敏（不修改库内数据，只影响导出的文件）。
//
//	level 0：不脱敏
//	level 1：轻度脱敏——密码/Token/密钥、Authorization/Bearer、JWT、URL 里的账号密码
//	level 2：标准脱敏——轻度 + 邮箱、手机号、证件/银行卡号
//	level 3：强脱敏——标准 + IPv4/IPv6/MAC、SSID、序列号、分享链接 ID、文件路径、DHCP 客户端主机名、
//	         设备主机名（稳定别名 [设备A]/[设备B]）
//	level 4：严格脱敏——强脱敏 + 长十六进制/哈希、UUID、URL 整段、域名、URL 查询参数值
//
// 另外叠加设置页里配置的脱敏规则 (redact_rules)。

const (
	redactMaxLevel = 4
)

var (
	// level 1
	reAuthHeader = regexp.MustCompile(`(?i)\b(Authorization)(\s*[:=]\s*)(?:Bearer\s+)?("[^"]*"|'[^']*'|[^\s,;]+)`)
	reBearer     = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]{6,}`)
	reJWT        = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{6,}\b`)
	reSecretKV   = regexp.MustCompile(`(?i)\b(password|passwd|pwd|passcode|token|secret|api[_-]?key|access[_-]?key|auth[_-]?token|session[_-]?id|cookie)\b(\s*[:=]\s*)("[^"]*"|'[^']*'|[^\s,;]+)`)
	reURLUser    = regexp.MustCompile(`://[^/\s:@]+:[^/\s@]+@`)

	// level 2
	reEmail      = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
	reCNID       = regexp.MustCompile(`\b\d{17}[\dXx]\b`)
	reLongDigits = regexp.MustCompile(`\b\d{15,19}\b`)
	reCNMobile   = regexp.MustCompile(`\b1[3-9]\d{9}\b`)

	// level 3（网络 / 设备 / 隐私上下文）
	reIPv4      = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b`)
	reMAC       = regexp.MustCompile(`(?i)\b(?:[0-9a-f]{2}[:-]){5}[0-9a-f]{2}\b`)
	reMACPlain  = regexp.MustCompile(`(?i)\b[0-9a-f]{12}\b`) // 无分隔 12 位
	reStrongKV  = regexp.MustCompile(`(?i)\b(ssid|essid|ap_ssid|mesh_ssid|link_id|link_name|share_id|share_code|share_url|share_name|serial(?:[\s_-]*(?:number|no|num))?|disk[\s_-]*serial|acct[-_]?session[-_]?id|radius[-_]?session[-_]?id|session-id|file_from|file_to|file_path|file_name|src_path|dst_path|hostname|client_hostname|host_name|dhcp_client|sysname|netserial)\b(\s*[:=]\s*)("[^"]*"|'[^']*'|[^\s,;]+)`)
	reSSIDQuoted = regexp.MustCompile(`(?i)\b(ssid|essid|ap_ssid|mesh_ssid)\s+["']([^"']+)["']`)
	reSSIDBare   = regexp.MustCompile(`(?i)\b(ssid|essid)\s*[:=]\s*("[^"]*"|'[^']*'|[^\s,;]+)`)
	reDHCPHost   = regexp.MustCompile(`(?i)(\bDHCP[A-Z]+(?:\([^)]*\))?(?:\s+\S+){0,3}\s+[0-9a-f]{2}(?::[0-9a-f]{2}){5}\s+)([^\s,;)]+)`)
	reHostCN     = regexp.MustCompile(`(主机名[：:\s]+)([^\s，,;]+)`)
	reDevPrefix  = regexp.MustCompile(`(?i)\b(?:Xiaomi|REDMI|Redmi|OPPO|vivo|HUAWEI|HONOR|OnePlus|realme|DESKTOP|LAPTOP|MiAiSoundbox|fn-nas|dalitaideng|GL-VB|GL-MT|GL-[A-Z]{2,}\d*|bh-)[A-Za-z0-9._-]*`)
	reFilePath   = regexp.MustCompile(`(?i)\b(?:/?vol(?:ume)?\d+)/(?:[^\s,;'"\)\]]+)`)
	reIPv6Cand   = regexp.MustCompile(`(?i)[0-9a-f]{0,4}(?::[0-9a-f]{0,4}){2,}`)

	// level 4（严格）
	reUUID      = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
	reLongHex   = regexp.MustCompile(`(?i)\b[0-9a-f]{12,}\b`)
	reURL       = regexp.MustCompile(`(?i)\bhttps?://[^\s"'<>]+`)
	reURLQuery  = regexp.MustCompile(`([?&][A-Za-z0-9_.\-]+)=([^&#\s]+)`)
	reDomainFQN = regexp.MustCompile(`(?i)\b(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+(?:com|net|org|cn|io|co|dev|app|cloud|info|biz|me|tv|cc|xyz|top|site|online|local|lan|localdomain|home|internal|arpa|link)\b`)
)

// redactExportText 按脱敏等级处理一段文本（不含设备主机别名的替换，由 exportRedactor 处理）。
func redactExportText(s string, level int, extraRules []string) string {
	if s == "" || level <= 0 {
		return s
	}
	// level >= 1：凭据
	s = reAuthHeader.ReplaceAllString(s, "${1}${2}"+redactMask)
	s = reBearer.ReplaceAllString(s, "Bearer "+redactMask)
	s = reJWT.ReplaceAllString(s, redactMask)
	s = reURLUser.ReplaceAllString(s, "://"+redactMask+"@")
	s = reSecretKV.ReplaceAllString(s, "${1}${2}"+redactMask)
	if level >= 2 {
		// 联系方式 / 证件
		s = reEmail.ReplaceAllString(s, redactMask)
		s = reCNID.ReplaceAllString(s, redactMask)
		s = reLongDigits.ReplaceAllString(s, redactMask)
		s = reCNMobile.ReplaceAllString(s, redactMask)
	}
	if level >= 3 {
		// 网络 / 设备 / 隐私上下文（先在有 MAC 时处理 DHCP 行尾主机名）
		s = reDHCPHost.ReplaceAllString(s, "${1}"+redactMask)
		s = reStrongKV.ReplaceAllString(s, "${1}${2}"+redactMask)
		s = reSSIDQuoted.ReplaceAllString(s, "${1} "+redactMask)
		s = reSSIDBare.ReplaceAllString(s, "${1}="+redactMask)
		s = reHostCN.ReplaceAllString(s, "${1}"+redactMask)
		s = reDevPrefix.ReplaceAllString(s, redactMask)
		s = reFilePath.ReplaceAllString(s, redactMask)
		s = reMAC.ReplaceAllString(s, redactMask)
		s = reMACPlain.ReplaceAllString(s, redactMask)
		s = reIPv4.ReplaceAllString(s, redactMask)
		s = maskIPv6Tokens(s)
	}
	if level >= 4 {
		// 严格：UUID / 长十六进制（哈希、会话 ID 等）/ URL 整段 / 域名 / 查询参数
		s = reUUID.ReplaceAllString(s, redactMask)
		s = reLongHex.ReplaceAllString(s, redactMask)
		s = reURL.ReplaceAllString(s, redactMask)
		s = reURLQuery.ReplaceAllString(s, "${1}="+redactMask)
		s = reDomainFQN.ReplaceAllString(s, redactMask)
	}
	if len(extraRules) > 0 {
		for _, re := range redactRegexes(extraRules) {
			s = re.ReplaceAllString(s, redactMask)
		}
	}
	return s
}

func isHexByte(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')
}

// maskIPv6Tokens 用 net.ParseIP 校验候选 token，兼容 `::` 压缩写法（如 fdd4:e2df:f210::1、
// fe80::1、[fd00::1]:8622），同时不会误伤 22:43:01 这类时间戳。
func maskIPv6Tokens(s string) string {
	locs := reIPv6Cand.FindAllStringIndex(s, -1)
	if len(locs) == 0 {
		return s
	}
	var b strings.Builder
	last := 0
	for _, loc := range locs {
		st, en := loc[0], loc[1]
		cand := s[st:en]
		if !strings.Contains(cand, ":") {
			continue
		}
		if st < last {
			continue
		}
		if st > last && isHexByte(s[st-1]) {
			continue
		}
		if en < len(s) && (isHexByte(s[en]) || s[en] == ':') {
			continue
		}
		if net.ParseIP(cand) == nil {
			continue
		}
		if st > last && s[st-1] == '[' {
			st--
		}
		if en < len(s) && s[en] == ']' {
			en++
		}
		b.WriteString(s[last:st])
		b.WriteString(redactMask)
		last = en
	}
	if last == 0 {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

// redactHostIP 强脱敏时隐藏导出里的来源 IP；主机名统一改由 exportRedactor 分配稳定别名。
func redactHostIP(host, ip string, level int) (string, string) {
	if level < 3 {
		return host, ip
	}
	if ip != "" {
		ip = redactMask
	}
	if host != "" && (strings.Contains(host, ".") || strings.Contains(host, ":")) {
		host = redactMask
	}
	return host, ip
}

// ---------- level >= 3：设备主机名稳定别名 ----------

type exportRedactor struct {
	level  int
	extra  []string
	next   int
	byKey  map[string]string // "host|ip" -> [设备A]
	byHost map[string]string // "host" -> 别名
	msgSub map[string]string // 消息文本里的 host 变体 -> 别名
	order  []string
}

func newExportRedactor(level int, extra []string) *exportRedactor {
	return &exportRedactor{
		level: level, extra: extra,
		byKey: map[string]string{}, byHost: map[string]string{},
		msgSub: map[string]string{},
	}
}

func aliasLabel(n int) string {
	s := ""
	for {
		s = string(rune('A'+n%26)) + s
		n = n/26 - 1
		if n < 0 {
			break
		}
	}
	return "[设备" + s + "]"
}

// register 给设备分配稳定别名（同一 host+ip 在本次导出里始终映射到同一个 [设备X]）。
func (r *exportRedactor) register(host, ip string) string {
	host = strings.TrimSpace(host)
	ip = strings.TrimSpace(ip)
	if host == "" && ip == "" {
		return ""
	}
	key := host + "|" + ip
	if a, ok := r.byKey[key]; ok {
		return a
	}
	a := aliasLabel(r.next)
	r.next++
	r.byKey[key] = a
	if host != "" && len(host) >= 3 {
		h := strings.ToLower(host)
		if _, exists := r.byHost[h]; !exists {
			r.byHost[h] = a
			for _, v := range []string{host, host + ".local", host + ".lan", host + ".localdomain"} {
				if _, exists := r.msgSub[v]; !exists {
					r.msgSub[v] = a
					r.order = append(r.order, v)
				}
			}
		}
	}
	return a
}

func (r *exportRedactor) aliasFor(host, ip string) string {
	key := strings.TrimSpace(host) + "|" + strings.TrimSpace(ip)
	if a, ok := r.byKey[key]; ok {
		return a
	}
	return r.register(host, ip)
}

// replaceHosts 把消息里出现的已知设备主机名替换成对应别名（最长优先，兼容 .local/.lan 后缀）。
func (r *exportRedactor) replaceHosts(msg string) string {
	if msg == "" || len(r.order) == 0 {
		return msg
	}
	// 每次调用前排序一次代价小（设备数很少），保证长变体优先
	sort.SliceStable(r.order, func(i, j int) bool { return len(r.order[i]) > len(r.order[j]) })
	for _, v := range r.order {
		if strings.Contains(msg, v) {
			msg = strings.ReplaceAll(msg, v, r.msgSub[v])
		}
	}
	return msg
}

// entry 返回用于导出的日志副本（不改原对象）。
func (r *exportRedactor) entry(e Entry) Entry {
	if r == nil || r.level <= 0 {
		return e
	}
	if r.level >= 3 {
		alias := r.aliasFor(e.Host, e.IP)
		e.Msg = r.replaceHosts(e.Msg)
		e.Msg = redactExportText(e.Msg, r.level, r.extra)
		if alias != "" {
			e.Host = alias
		} else {
			e.Host = redactMask
		}
		if e.IP != "" {
			e.IP = redactMask
		}
		return e
	}
	e.Msg = redactExportText(e.Msg, r.level, r.extra)
	return e
}
