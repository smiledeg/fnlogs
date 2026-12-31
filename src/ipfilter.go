package main

import (
	"net"
	"strings"
	"sync"
)

// 采集来源 IP 白名单：支持单个 IPv4/IPv6 地址与 CIDR（如 192.168.8.0/24）。
// 留空表示不限制；配置保存/加载时会规范化（去空白、去重、丢弃非法项）。
type ipRule struct {
	ip  net.IP
	net *net.IPNet
}

func parseIPRules(list []string) []ipRule {
	out := make([]ipRule, 0, len(list))
	for _, raw := range list {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		if strings.Contains(s, "/") {
			if _, n, err := net.ParseCIDR(s); err == nil {
				out = append(out, ipRule{net: n})
			}
			continue
		}
		if ip := net.ParseIP(s); ip != nil {
			out = append(out, ipRule{ip: ip})
		}
	}
	return out
}

// normalizeIPList 规范化白名单条目：去掉空白、非法项与重复项。
func normalizeIPList(list []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(list))
	for _, raw := range list {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		var key string
		if strings.Contains(s, "/") {
			if _, n, err := net.ParseCIDR(s); err == nil {
				key = n.String()
			} else {
				continue
			}
		} else {
			ip := net.ParseIP(s)
			if ip == nil {
				continue
			}
			if v4 := ip.To4(); v4 != nil {
				key = v4.String()
			} else {
				key = ip.String()
			}
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, key)
	}
	return out
}

var ipRuleCache struct {
	sync.Mutex
	key   string
	rules []ipRule
}

// allowRules 按白名单内容缓存解析结果，避免每条日志都重新解析 CIDR。
func allowRules(list []string) []ipRule {
	key := strings.Join(list, ",")
	ipRuleCache.Lock()
	defer ipRuleCache.Unlock()
	if ipRuleCache.key == key {
		return ipRuleCache.rules
	}
	r := parseIPRules(list)
	ipRuleCache.key = key
	ipRuleCache.rules = r
	return r
}

// ipAllowed 判断来源 IP 是否在白名单内。白名单为空（或没有任何合法条目）时不限制。
// raw 可以是纯 IP、带端口的 host:port 或 [ipv6]:port。
func ipAllowed(raw string, list []string) bool {
	if len(list) == 0 {
		return true
	}
	rules := allowRules(list)
	if len(rules) == 0 {
		return true
	}
	host := raw
	if h, _, err := net.SplitHostPort(raw); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	for _, r := range rules {
		if r.net != nil {
			if r.net.Contains(ip) {
				return true
			}
		} else if r.ip.Equal(ip) {
			return true
		}
	}
	return false
}
