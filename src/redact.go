package main

import (
	"regexp"
	"strings"
	"sync"
)

// 脱敏：入库前对 msg / raw 同时做正则替换，防止密码、Token、门禁卡号等敏感信息落库。
// 规则来自配置 redact_rules（每行一个 Go 正则），命中内容统一替换为 [已脱敏]。

const redactMask = "[已脱敏]"

var redactCache struct {
	sync.Mutex
	key  string
	res  []*regexp.Regexp
}

func redactRegexes(list []string) []*regexp.Regexp {
	key := strings.Join(list, "\n")
	redactCache.Lock()
	defer redactCache.Unlock()
	if redactCache.key == key {
		return redactCache.res
	}
	res := make([]*regexp.Regexp, 0, len(list))
	for _, p := range list {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if re, err := regexp.Compile(p); err == nil {
			res = append(res, re)
		}
	}
	redactCache.key = key
	redactCache.res = res
	return res
}

// redactText 按规则替换敏感内容；没有规则时原样返回。
func redactText(s string, rules []string) string {
	if s == "" || len(rules) == 0 {
		return s
	}
	res := redactRegexes(rules)
	for _, re := range res {
		s = re.ReplaceAllString(s, redactMask)
	}
	return s
}

// redactEntry 对 msg 与 raw 同步脱敏（Host/App 不动，避免影响设备归并）。
func redactEntry(e *Entry, cfg Config) {
	if len(cfg.RedactRules) == 0 {
		return
	}
	e.Msg = redactText(e.Msg, cfg.RedactRules)
	if e.Raw != "" {
		e.Raw = redactText(e.Raw, cfg.RedactRules)
	}
}
