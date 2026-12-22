package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// ---------- AI（OpenAI 兼容接口） ----------
//
// 支持所有 OpenAI 兼容的 /chat/completions：
//   - 本地：Ollama（http://127.0.0.1:11434）、LM Studio（:1234）、vLLM、llama.cpp server 等
//   - 云端：DeepSeek、通义 DashScope compatible-mode、Moonshot、OpenAI、各种 one-api 网关等
// 不填写接口地址与模型名时，应用不会发起任何外部请求。

func aiConfigured(cfg Config) bool {
	return strings.TrimSpace(cfg.AIBaseURL) != "" && strings.TrimSpace(cfg.AIModel) != ""
}

// aiAPIBase 把用户填的 base URL 归一成 OpenAI 兼容的 API 根（通常以 /v1 结尾）。
// 常见填法都兼容：http://host:11434 → /v1、http://host:11434/v1、
// https://api.deepseek.com → /v1、带自定义前缀的 .../compatible-mode/v1，
// 以及误填成完整 .../chat/completions 或 .../models 的情况。
func aiAPIBase(base string) string {
	b := strings.TrimSpace(base)
	u, err := url.Parse(b)
	if err != nil || u.Host == "" {
		return strings.TrimRight(b, "/")
	}
	p := strings.TrimRight(u.Path, "/")
	switch {
	case strings.HasSuffix(p, "/chat/completions"):
		u.Path = strings.TrimSuffix(p, "/chat/completions")
	case strings.HasSuffix(p, "/models"):
		u.Path = strings.TrimSuffix(p, "/models")
	case p == "":
		u.Path = "/v1"
	}
	return strings.TrimRight(u.String(), "/")
}

// aiEndpoint 对话补全地址
func aiEndpoint(base string) string {
	return aiAPIBase(base) + "/chat/completions"
}

// aiModelsEndpoint 模型列表地址（GET {root}/models，OpenAI 兼容）
func aiModelsEndpoint(base string) string {
	return aiAPIBase(base) + "/models"
}

// aiListModels 从模型的 /models 接口拉可用模型。
// 兼容三种常见返回：OpenAI 的 {"data":[{"id":...}]}、Ollama 原生 {"models":[{"name":...}]}、
// 以及少数网关把列表放在顶层数组或 {"models":["a","b"]}。
func aiListModels(cfg Config) ([]string, string, error) {
	if !aiOn(cfg) {
		return nil, "", fmt.Errorf("AI 分析总开关已关闭（设置 → AI 分析 → 启用 AI 分析）")
	}
	if strings.TrimSpace(cfg.AIBaseURL) == "" {
		return nil, "", fmt.Errorf("请先填写接口地址（如 http://127.0.0.1:11434 或 https://api.deepseek.com）")
	}
	endpoint := aiModelsEndpoint(cfg.AIBaseURL)
	req, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, endpoint, fmt.Errorf("接口地址不合法：%w", err)
	}
	req.Header.Set("Accept", "application/json")
	if k := strings.TrimSpace(cfg.AIAPIKey); k != "" {
		req.Header.Set("Authorization", "Bearer "+k)
	}
	client := &http.Client{Timeout: 20 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, endpoint, fmt.Errorf("获取模型列表失败：%w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode >= 300 {
		return nil, endpoint, fmt.Errorf("获取模型列表失败：HTTP %d %s", resp.StatusCode, truncate(strings.TrimSpace(string(raw)), 200))
	}

	type entry struct {
		ID    string `json:"id"`
		Name  string `json:"name"`
		Model string `json:"model"`
	}
	collect := func(list []entry) []string {
		out := make([]string, 0, len(list))
		for _, e := range list {
			id := strings.TrimSpace(e.ID)
			if id == "" {
				id = strings.TrimSpace(e.Name)
			}
			if id == "" {
				id = strings.TrimSpace(e.Model)
			}
			if id != "" {
				out = append(out, id)
			}
		}
		return out
	}

	var obj struct {
		Data   []entry           `json:"data"`
		Models []json.RawMessage `json:"models"`
	}
	var arr []entry
	var ids []string
	switch {
	case json.Unmarshal(raw, &obj) == nil && (len(obj.Data) > 0 || len(obj.Models) > 0):
		ids = collect(obj.Data)
		for _, m := range obj.Models {
			var e entry
			if json.Unmarshal(m, &e) == nil {
				if e2 := collect([]entry{e}); len(e2) > 0 {
					ids = append(ids, e2...)
				}
				continue
			}
			var str string
			if json.Unmarshal(m, &str) == nil && strings.TrimSpace(str) != "" {
				ids = append(ids, strings.TrimSpace(str))
			}
		}
	case json.Unmarshal(raw, &arr) == nil:
		ids = collect(arr)
	case json.Unmarshal(raw, &ids) == nil:
	default:
		return nil, endpoint, fmt.Errorf("模型接口返回无法解析：%s", truncate(string(raw), 160))
	}

	seen := map[string]bool{}
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	sort.Strings(out)
	if len(out) == 0 {
		return nil, endpoint, fmt.Errorf("接口连通但没返回任何模型（%s），可改为手动填写模型名", endpoint)
	}
	return out, endpoint, nil
}

type aiMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// aiChat 调一次对话补全。timeout<=0 时用配置里的超时。
func aiChat(store *Store, cfg Config, kind, system, user string, timeout time.Duration) (reply string, err error) {
	if !aiOn(cfg) {
		return "", fmt.Errorf("AI 分析总开关已关闭（设置 → AI 分析 → 启用 AI 分析）")
	}
	if !aiConfigured(cfg) {
		return "", fmt.Errorf("未配置 AI 模型（设置 → AI 分析 里填接口地址与模型名）")
	}
	defer func() {
		if store == nil || err == nil {
			return
		}
		store.recordAIUsage(kind, cfg.AIModel, 0, 0, 0, true, err.Error())
	}()
	if timeout <= 0 {
		timeout = time.Duration(cfg.AITimeoutSec) * time.Second
		if timeout <= 0 {
			timeout = 90 * time.Second
		}
	}
	msgs := make([]aiMessage, 0, 2)
	if strings.TrimSpace(system) != "" {
		msgs = append(msgs, aiMessage{Role: "system", Content: system})
	}
	msgs = append(msgs, aiMessage{Role: "user", Content: user})
	payload := map[string]any{
		"model":       strings.TrimSpace(cfg.AIModel),
		"messages":    msgs,
		"temperature": 0.3,
		"stream":      false,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequest(http.MethodPost, aiEndpoint(cfg.AIBaseURL), bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("接口地址不合法：%w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if k := strings.TrimSpace(cfg.AIAPIKey); k != "" {
		req.Header.Set("Authorization", "Bearer "+k)
	}
	client := &http.Client{Timeout: timeout}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("请求模型失败：%w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("模型返回 HTTP %d：%s", resp.StatusCode, truncate(strings.TrimSpace(string(raw)), 240))
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Error json.RawMessage `json:"error"`
		Usage struct {
			PromptTokens     int64 `json:"prompt_tokens"`
			CompletionTokens int64 `json:"completion_tokens"`
			PromptCacheHitTokens int64 `json:"prompt_cache_hit_tokens"`
			PromptTokensDetails struct {
				CachedTokens int64 `json:"cached_tokens"`
			} `json:"prompt_tokens_details"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", fmt.Errorf("模型响应无法解析：%s", truncate(string(raw), 200))
	}
	if len(out.Choices) == 0 {
		if len(out.Error) > 0 {
			return "", fmt.Errorf("模型错误：%s", truncate(string(out.Error), 260))
		}
		return "", fmt.Errorf("模型没有返回内容")
	}
	txt := strings.TrimSpace(out.Choices[0].Message.Content)
	if txt == "" {
		return "", fmt.Errorf("模型返回了空内容")
	}
	cached := out.Usage.PromptTokensDetails.CachedTokens
	if out.Usage.PromptCacheHitTokens > cached {
		cached = out.Usage.PromptCacheHitTokens
	}
	if store != nil {
		store.recordAIUsage(kind, cfg.AIModel, out.Usage.PromptTokens, out.Usage.CompletionTokens, cached, false, "")
	}
	return txt, nil
}

const aiSystemPrompt = `你是资深网络与 Linux 运维工程师，负责分析 NAS 日志中心汇总的日志统计、告警与日志样本。
要求：
1. 只依据给出的数据推断，不要编造没出现的设备、错误或日志；数据不足时直说。
2. 用简体中文、Markdown 输出，简洁直接，不写客套话，不重复原始表格数字。
3. 每条判断尽量落到具体设备/程序/关键词/日志片段上。
4. 给的建议要是能实际执行的（检查什么、改什么配置/命令、怎么验证）。`

// ---------- 报告数据收集 ----------

type nameCount struct {
	Name string
	N    int64
}

type msgSample struct {
	Msg  string
	Host string
	App  string
	Sev  int
	N    int64
}

type periodStats struct {
	From, To  int64
	Total     int64
	PrevTotal int64
	Sev       map[int]int64
	TopHosts  []nameCount
	TopApps   []nameCount
	TopMsgs   []msgSample
	Severe    []msgSample
	Devices   []deviceStats
	Alerts    []Alert
}

// deviceStats 是单台设备在同一时间窗内的汇总（日报/周报按设备分析用）
type deviceStats struct {
	Host, IP string
	Label    string
	N        int64
	PrevN    int64
	Sev      map[int]int64
	TopApps  []nameCount
	TopMsgs  []msgSample
	Severe   []msgSample
}

func collectStats(s *Store, from, to int64, dev ...DevRef) (*periodStats, error) {
	st := &periodStats{From: from, To: to, Sev: map[int]int64{}}
	// 可选按设备（host+ip）过滤，支持多台；不传则统计全库
	where, args := "ts>=? AND ts<?", []any{from, to}
	wherePrev, argsPrev := "ts>=? AND ts<?", []any{from - (to - from), from}
	var devs []DevRef
	for _, d := range dev {
		if strings.TrimSpace(d.Host) != "" {
			devs = append(devs, d)
		}
	}
	if len(devs) > 0 {
		conds := make([]string, 0, len(devs))
		for _, d := range devs {
			if d.IP != "" {
				conds = append(conds, "(host=? AND ip=?)")
				args = append(args, d.Host, d.IP)
				argsPrev = append(argsPrev, d.Host, d.IP)
			} else {
				conds = append(conds, "host=?")
				args = append(args, d.Host)
				argsPrev = append(argsPrev, d.Host)
			}
		}
		cond := " AND (" + strings.Join(conds, " OR ") + ")"
		where += cond
		wherePrev += cond
	}
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM logs WHERE `+where, args...).Scan(&st.Total)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM logs WHERE `+wherePrev, argsPrev...).Scan(&st.PrevTotal)

	if rows, err := s.db.Query(`SELECT severity, COUNT(*) FROM logs WHERE `+where+` GROUP BY severity`, args...); err == nil {
		for rows.Next() {
			var sev int
			var n int64
			if rows.Scan(&sev, &n) == nil {
				st.Sev[sev] = n
			}
		}
		rows.Close()
	}
	readCounts := func(col string) []nameCount {
		out := []nameCount{}
		q := `SELECT ` + col + `, COUNT(*) c FROM logs WHERE ` + where + ` AND ` + col + `<>'' GROUP BY ` + col + ` ORDER BY c DESC LIMIT 8`
		if rows, err := s.db.Query(q, args...); err == nil {
			for rows.Next() {
				var n nameCount
				if rows.Scan(&n.Name, &n.N) == nil {
					out = append(out, n)
				}
			}
			rows.Close()
		}
		return out
	}
	st.TopHosts = readCounts("host")
	st.TopApps = readCounts("app")

	readMsgs := func(extra string, limit int) []msgSample {
		out := []msgSample{}
		q := `SELECT msg, COUNT(*) c, MAX(host), MAX(app), MIN(severity) FROM logs
			WHERE ` + where + ` ` + extra + ` GROUP BY msg ORDER BY c DESC LIMIT ?`
		rows, err := s.db.Query(q, append(args, limit)...)
		if err != nil {
			return out
		}
		defer rows.Close()
		for rows.Next() {
			var m msgSample
			var host, app *string
			var sev *int
			if rows.Scan(&m.Msg, &m.N, &host, &app, &sev) == nil {
				if host != nil {
					m.Host = *host
				}
				if app != nil {
					m.App = *app
				}
				if sev != nil {
					m.Sev = *sev
				}
				out = append(out, m)
			}
		}
		return out
	}
	st.TopMsgs = readMsgs("", 10)
	st.Severe = readMsgs("AND severity<=4", 15)
	// 告警记录没有设备字段，全库报告才带上；按设备分节：全局或多台设备范围都生成
	if len(devs) == 0 {
		st.Alerts, _ = s.AlertsBetween(from, to, 30)
	}
	if len(devs) != 1 {
		st.Devices = collectDeviceStats(s, from, to, devs)
	}
	return st, nil
}

// collectDeviceStats 汇总时间窗内每台设备的日志量、级别、高频程序、重复日志与异常样本。
// devs 非空时只统计这些设备；只取日志量最大的 10 台，避免报告和提示词过长；没有日志的设备不会出现。
func collectDeviceStats(s *Store, from, to int64, devs []DevRef) []deviceStats {
	type dk struct{ host, ip string }
	q := `SELECT host, ip, COUNT(*) c FROM logs WHERE ts>=? AND ts<?`
	qargs := []any{from, to}
	if len(devs) > 0 {
		conds := make([]string, 0, len(devs))
		for _, d := range devs {
			if d.IP != "" {
				conds = append(conds, "(host=? AND ip=?)")
				qargs = append(qargs, d.Host, d.IP)
			} else {
				conds = append(conds, "host=?")
				qargs = append(qargs, d.Host)
			}
		}
		q += ` AND (` + strings.Join(conds, " OR ") + `)`
	}
	q += ` GROUP BY host, ip ORDER BY c DESC LIMIT 10`
	rows, err := s.db.Query(q, qargs...)
	if err != nil {
		return nil
	}
	var keys []dk
	var counts []int64
	for rows.Next() {
		var k dk
		var n int64
		if rows.Scan(&k.host, &k.ip, &n) == nil {
			keys = append(keys, k)
			counts = append(counts, n)
		}
	}
	rows.Close()
	out := make([]deviceStats, 0, len(keys))
	base := `ts>=? AND ts<? AND host=? AND ip=?`
	for i, k := range keys {
		ds := deviceStats{Host: k.host, IP: k.ip, N: counts[i], Sev: map[int]int64{}}
		ds.Label = s.DeviceLabel(k.host)
		if ds.Label == "" {
			ds.Label = k.host
		}
		if ds.Label == "" {
			ds.Label = k.ip
		}
		bargs := []any{from, to, k.host, k.ip}
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM logs WHERE ts>=? AND ts<? AND host=? AND ip=?`,
			from-(to-from), from, k.host, k.ip).Scan(&ds.PrevN)
		if r, err := s.db.Query(`SELECT severity, COUNT(*) FROM logs WHERE `+base+` GROUP BY severity`, bargs...); err == nil {
			for r.Next() {
				var sev int
				var n int64
				if r.Scan(&sev, &n) == nil {
					ds.Sev[sev] = n
				}
			}
			r.Close()
		}
		if r, err := s.db.Query(`SELECT app, COUNT(*) c FROM logs WHERE `+base+` AND app<>''
			GROUP BY app ORDER BY c DESC LIMIT 5`, bargs...); err == nil {
			for r.Next() {
				var nc nameCount
				if r.Scan(&nc.Name, &nc.N) == nil {
					ds.TopApps = append(ds.TopApps, nc)
				}
			}
			r.Close()
		}
		readSamples := func(extra string, limit int) []msgSample {
			q := `SELECT msg, COUNT(*) c, MAX(host), MAX(app), MIN(severity) FROM logs
				WHERE ` + base + ` ` + extra + ` GROUP BY msg ORDER BY c DESC LIMIT ?`
			r, err := s.db.Query(q, append(append([]any{}, bargs...), limit)...)
			if err != nil {
				return nil
			}
			defer r.Close()
			var list []msgSample
			for r.Next() {
				var m msgSample
				var host, app *string
				var sev *int
				if r.Scan(&m.Msg, &m.N, &host, &app, &sev) == nil {
					if host != nil {
						m.Host = *host
					}
					if app != nil {
						m.App = *app
					}
					if sev != nil {
						m.Sev = *sev
					}
					list = append(list, m)
				}
			}
			return list
		}
		ds.TopMsgs = readSamples("", 4)
		ds.Severe = readSamples("AND severity<=4", 5)
		out = append(out, ds)
	}
	return out
}

// devDisplay 设备显示名（别名优先，带 IP 区分同名设备）
func devDisplay(ds deviceStats) string {
	label := ds.Label
	if label == "" {
		label = "未知设备"
	}
	if ds.IP != "" && ds.IP != label && ds.IP != ds.Host {
		return label + "（" + ds.IP + "）"
	}
	return label
}

func sevLabel(s int) string {
	if s >= 0 && s < len(severityNames) {
		return severityNames[s]
	}
	return fmt.Sprintf("%d", s)
}

// sevSummary 把级别分布压成一行（如「错误 3 · 警告 20 · 信息 300」），只列非零项
func sevSummary(sev map[int]int64) string {
	keys := make([]int, 0, len(sev))
	for s, n := range sev {
		if n > 0 {
			keys = append(keys, s)
		}
	}
	sort.Ints(keys)
	if len(keys) == 0 {
		return "—"
	}
	parts := make([]string, 0, len(keys))
	for _, s := range keys {
		parts = append(parts, fmt.Sprintf("%s %d", sevLabel(s), sev[s]))
	}
	return strings.Join(parts, " · ")
}

func pct(a, b int64) string {
	if b <= 0 {
		return "—"
	}
	return fmt.Sprintf("%.1f%%", 100*float64(a)/float64(b))
}

func trend(cur, prev int64) string {
	if prev <= 0 {
		if cur > 0 {
			return "（上期无数据）"
		}
		return ""
	}
	d := 100 * float64(cur-prev) / float64(prev)
	if d >= 0 {
		return fmt.Sprintf("（较上期 +%.1f%%）", d)
	}
	return fmt.Sprintf("（较上期 %.1f%%）", d)
}

// renderStatsMarkdown 本地统计段落：不依赖 AI，也是喂给 AI 的数据来源。
func renderStatsMarkdown(title string, st *periodStats, loc *time.Location) string {
	if loc == nil {
		loc = time.Local
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n", title)
	fmt.Fprintf(&b, "- 统计区间：%s ~ %s\n", time.UnixMilli(st.From).In(loc).Format("2006-01-02 15:04"),
		time.UnixMilli(st.To-1).In(loc).Format("2006-01-02 15:04"))
	fmt.Fprintf(&b, "- 新增日志：**%d 条** %s\n", st.Total, trend(st.Total, st.PrevTotal))
	b.WriteString("\n## 级别分布\n\n| 级别 | 条数 | 占比 |\n| --- | ---: | ---: |\n")
	sevs := make([]int, 0, len(st.Sev))
	for s := range st.Sev {
		sevs = append(sevs, s)
	}
	sort.Ints(sevs)
	for _, s := range sevs {
		if st.Sev[s] == 0 {
			continue
		}
		fmt.Fprintf(&b, "| %s | %d | %s |\n", sevLabel(s), st.Sev[s], pct(st.Sev[s], st.Total))
	}
	if len(st.Devices) > 0 {
		// 全局报告：按设备逐台给出结构化数据，AI 输出也按设备对齐
		b.WriteString("\n## 按设备分析\n")
		for i, d := range st.Devices {
			fmt.Fprintf(&b, "\n### %d. %s\n\n", i+1, devDisplay(d))
			fmt.Fprintf(&b, "- 日志量：%d 条 %s\n", d.N, strings.TrimSpace(trend(d.N, d.PrevN)))
			fmt.Fprintf(&b, "- 级别：%s\n", sevSummary(d.Sev))
			if len(d.TopApps) > 0 {
				parts := make([]string, 0, len(d.TopApps))
				for _, a := range d.TopApps {
					parts = append(parts, fmt.Sprintf("%s（%d）", a.Name, a.N))
				}
				fmt.Fprintf(&b, "- 高频程序：%s\n", strings.Join(parts, "、"))
			}
			if len(d.TopMsgs) > 0 {
				parts := make([]string, 0, len(d.TopMsgs))
				for _, m := range d.TopMsgs {
					parts = append(parts, fmt.Sprintf("×%d `%s`", m.N, truncate(oneLine(m.Msg), 110)))
				}
				fmt.Fprintf(&b, "- 重复日志：%s\n", strings.Join(parts, "；"))
			}
			if len(d.Severe) > 0 {
				parts := make([]string, 0, len(d.Severe))
				for _, m := range d.Severe {
					where := m.App
					if where == "" {
						where = "-"
					}
					parts = append(parts, fmt.Sprintf("[%s] %s：%s", sevLabel(m.Sev), where, truncate(oneLine(m.Msg), 140)))
				}
				fmt.Fprintf(&b, "- 异常样本：%s\n", strings.Join(parts, "；"))
			}
		}
	} else {
		if len(st.TopHosts) > 0 {
			b.WriteString("\n## 日志量 Top 设备\n\n")
			for _, h := range st.TopHosts {
				fmt.Fprintf(&b, "- %s：%d 条\n", h.Name, h.N)
			}
		}
		if len(st.TopApps) > 0 {
			b.WriteString("\n## 日志量 Top 程序\n\n")
			for _, h := range st.TopApps {
				fmt.Fprintf(&b, "- %s：%d 条\n", h.Name, h.N)
			}
		}
	}
	if len(st.TopMsgs) > 0 {
		b.WriteString("\n## 重复最多的日志\n\n")
		for _, m := range st.TopMsgs {
			where := m.Host
			if m.App != "" {
				where += "/" + m.App
			}
			fmt.Fprintf(&b, "- %d 次（%s）：`%s`\n", m.N, strings.TrimPrefix(where, "/"), truncate(oneLine(m.Msg), 160))
		}
	}
	if len(st.Alerts) > 0 {
		b.WriteString("\n## 触发的告警\n\n")
		for _, a := range st.Alerts {
			fmt.Fprintf(&b, "- %s 「%s」命中 %d 条：%s\n", time.UnixMilli(a.TS).In(loc).Format("01-02 15:04"),
				a.Name, a.Count, truncate(oneLine(a.Message), 200))
		}
	}
	return b.String()
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// buildAnalysisPrompt 把统计 + 异常样本拼成给模型的分析请求
func buildAnalysisPrompt(title string, statsMD string, st *periodStats, loc *time.Location) string {
	var b strings.Builder
	b.WriteString("以下是日志中心这一时期的数据，请做分析。\n\n")
	b.WriteString(statsMD)
	if len(st.Severe) > 0 {
		b.WriteString("\n## 异常日志样本（warning 及以上，按重复次数排序）\n\n")
		for _, m := range st.Severe {
			fmt.Fprintf(&b, "- [%s] %s %s: %s\n", sevLabel(m.Sev), m.Host, m.App, truncate(oneLine(m.Msg), 220))
		}
	}
	b.WriteString("\n请严格按下面结构输出 Markdown（不要复述原始统计表格）：\n")
	if len(st.Devices) > 0 {
		b.WriteString("## 总体判断\n2-3 句结论：整体是否正常，最值得优先处理的是什么。\n")
		b.WriteString("## 各设备分析\n")
		b.WriteString("按设备逐台分析，每台用三级标题 `### 设备名（IP）`，标题下固定三行：\n")
		b.WriteString("- **状态**：正常 / 需关注 / 异常\n")
		b.WriteString("- **依据**：引用该设备的具体程序、关键词、重复次数或异常样本；数字只挑关键的，不要复述统计表\n")
		b.WriteString("- **建议**：1-2 条针对这台设备可执行的建议；正常设备写「保持观察」即可\n")
		b.WriteString("有异常或日志量大的设备排在前面；完全正常且日志很少的设备可在末尾合并成一行带过，不要为凑结构重复套话。\n")
		b.WriteString("## 优先处理\n按优先级列 1-3 条接下来最该做的事项，注明涉及哪台设备。\n")
	} else {
		b.WriteString("## 总体判断\n2-3 句结论：有没有值得关注的问题，最值得先看什么。\n")
		b.WriteString("## 重点问题\n按影响从大到小列 2-4 条，每条写：**现象**（引用具体设备/程序/关键词或重复次数）→ **可能原因** → **建议动作**。若数据很平静，就写 1 条并说明整体正常。\n")
		b.WriteString("## 建议关注\n1-3 条可落地的后续观察或配置建议。\n")
	}
	return b.String()
}

// ---------- 报告存储 ----------

type Report struct {
	ID          int64  `json:"id"`
	Kind        string `json:"kind"` // daily / weekly / alert / manual
	Title       string `json:"title"`
	PeriodStart int64  `json:"period_start"`
	PeriodEnd   int64  `json:"period_end"`
	Content     string `json:"content,omitempty"`
	Model       string `json:"model"`
	AIOK        bool   `json:"ai_ok"`
	Created     int64  `json:"created"`
}

func (s *Store) SaveReport(r *Report) (int64, error) {
	ok := 0
	if r.AIOK {
		ok = 1
	}
	res, err := s.db.Exec(`INSERT INTO reports(kind,title,period_start,period_end,content,model,ai_ok,created)
		VALUES(?,?,?,?,?,?,?,?)`, r.Kind, r.Title, r.PeriodStart, r.PeriodEnd, r.Content, r.Model, ok, r.Created)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Store) Reports(limit int) ([]Report, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.db.Query(`SELECT id,kind,title,period_start,period_end,model,ai_ok,created
		FROM reports ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Report{}
	for rows.Next() {
		var r Report
		var aiOK int
		if err := rows.Scan(&r.ID, &r.Kind, &r.Title, &r.PeriodStart, &r.PeriodEnd, &r.Model, &aiOK, &r.Created); err != nil {
			return nil, err
		}
		r.AIOK = aiOK != 0
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) ReportByID(id int64) (*Report, error) {
	var r Report
	var aiOK int
	err := s.db.QueryRow(`SELECT id,kind,title,period_start,period_end,content,model,ai_ok,created
		FROM reports WHERE id=?`, id).Scan(&r.ID, &r.Kind, &r.Title, &r.PeriodStart, &r.PeriodEnd,
		&r.Content, &r.Model, &aiOK, &r.Created)
	if err != nil {
		return nil, err
	}
	r.AIOK = aiOK != 0
	return &r, nil
}

func (s *Store) DeleteReport(id int64) error {
	_, err := s.db.Exec(`DELETE FROM reports WHERE id=?`, id)
	return err
}

func (s *Store) setMetaInt(k string, v int64) {
	_, _ = s.db.Exec(`INSERT OR REPLACE INTO meta(k,v) VALUES(?,?)`, k, fmt.Sprint(v))
}

// ---------- 生成报告 ----------

func dayStart(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
}

// reportScope 解析「仅分析哪些设备」设置：返回仍然存在的设备列表和显示名；
// 未设置或设备都已不存在时返回 nil（全部设备）。
func reportScope(s *Store, cfg Config) ([]DevRef, string) {
	if len(cfg.ReportDevices) == 0 {
		return nil, ""
	}
	var devs []DevRef
	var names []string
	for _, key := range cfg.ReportDevices {
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		h, ip := parseDeviceKey(key)
		q := `SELECT COUNT(*) FROM devices WHERE host=?`
		args := []any{h}
		if ip != "" {
			q += ` AND ip=?`
			args = append(args, ip)
		}
		var cnt int
		if err := s.db.QueryRow(q, args...).Scan(&cnt); err != nil || cnt == 0 {
			continue
		}
		label := s.DeviceLabel(h)
		if label == "" {
			label = h
		}
		if ip != "" && ip != h {
			label += "（" + ip + "）"
		}
		devs = append(devs, DevRef{Host: h, IP: ip})
		names = append(names, label)
	}
	if len(devs) == 0 {
		return nil, ""
	}
	name := strings.Join(names, "、")
	if len(names) > 3 {
		name = strings.Join(names[:3], "、") + fmt.Sprintf(" 等 %d 台设备", len(names))
	}
	return devs, name
}

// GenerateReport 生成一份统计报告并保存。withAI=true 且已配置模型时，追加 AI 分析段落。
func GenerateReport(s *Store, kind string, from, to int64, withAI bool) (*Report, error) {
	cfg := getCfg()
	loc := time.Local
	scopeDevs, scopeName := reportScope(s, cfg)
	var st *periodStats
	var err error
	if len(scopeDevs) > 0 {
		st, err = collectStats(s, from, to, scopeDevs...)
	} else {
		st, err = collectStats(s, from, to)
	}
	if err != nil {
		return nil, err
	}
	if len(scopeDevs) == 1 {
		st.TopHosts = nil
	}
	var title string
	switch kind {
	case "weekly":
		title = fmt.Sprintf("日志周报 · %s ~ %s",
			time.UnixMilli(from).In(loc).Format("2006-01-02"),
			time.UnixMilli(to-1).In(loc).Format("01-02"))
	case "alert":
		title = "告警 AI 分析 · " + time.UnixMilli(to-1).In(loc).Format("01-02 15:04")
	default:
		title = "日志日报 · " + time.UnixMilli(from).In(loc).Format("2006-01-02")
	}
	if scopeName != "" {
		title += " · 仅 " + scopeName
	}
	md := renderStatsMarkdown(title, st, loc)
	model := ""
	aiOK := false
	if withAI {
		if !aiOn(cfg) {
			md += "\n## AI 分析\n\n> AI 分析总开关已关闭，本报告仅包含本地统计。\n"
		} else if aiConfigured(cfg) {
			reply, aerr := aiChat(s, cfg, "report", aiSystemPrompt, buildAnalysisPrompt(title, md, st, loc), 0)
			if aerr != nil {
				log.Printf("报告 AI 分析失败: %v", aerr)
				md += "\n## AI 分析\n\n> AI 调用失败：" + aerr.Error() + "\n\n（以上为基础统计，可稍后点「重新生成」重试）\n"
			} else {
				md += "\n" + reply + "\n"
				aiOK = true
				model = cfg.AIModel
			}
		} else {
			md += "\n## AI 分析\n\n> 尚未配置 AI 模型（设置 → AI 分析）。本报告仅包含本地统计。\n"
		}
	}
	if aiOK {
		md += "\n> 内容由AI审查，仅供参考。\n"
	}
	r := &Report{Kind: kind, Title: title, PeriodStart: from, PeriodEnd: to, Content: md,
		Model: model, AIOK: aiOK, Created: time.Now().UnixMilli()}
	id, err := s.SaveReport(r)
	if err != nil {
		return nil, err
	}
	r.ID = id
	return r, nil
}

// GenerateDeviceReport 针对单台设备近 days 天的 AI 报告（统计仅含该设备）
func GenerateDeviceReport(s *Store, d DevRef, days int) (*Report, error) {
	if days <= 0 || days > 90 {
		days = 7
	}
	cfg := getCfg()
	loc := time.Local
	now := time.Now()
	to := now.UnixMilli() + 1000
	from := now.AddDate(0, 0, -days).UnixMilli()
	st, err := collectStats(s, from, to, d)
	if err != nil {
		return nil, err
	}
	label := s.DeviceLabel(d.Host)
	if label == "" {
		label = d.Host
	}
	devName := label
	if d.IP != "" {
		devName = label + "（" + d.IP + "）"
	}
	title := fmt.Sprintf("设备 AI 报告 · %s · %s ~ %s", devName,
		time.UnixMilli(from).In(loc).Format("01-02"), time.UnixMilli(to-1).In(loc).Format("01-02"))
	st.TopHosts = nil // 单设备不需要"日志量 Top 设备"
	md := renderStatsMarkdown(title, st, loc)
	model := ""
	aiOK := false
	if !aiOn(cfg) {
		md += "\n## AI 分析\n\n> AI 分析总开关已关闭，本报告仅包含本地统计。\n"
	} else if !aiConfigured(cfg) {
		md += "\n## AI 分析\n\n> 尚未配置 AI 模型（设置 → AI 分析）。本报告仅包含本地统计。\n"
	} else {
		reply, aerr := aiChat(s, cfg, "device", aiSystemPrompt, buildDeviceAnalysisPrompt(devName, d, md, st, loc), 0)
		if aerr != nil {
			log.Printf("设备报告 AI 分析失败: %v", aerr)
			md += "\n## AI 分析\n\n> AI 调用失败：" + aerr.Error() + "\n"
		} else {
			md += "\n" + reply + "\n"
			aiOK = true
			model = cfg.AIModel
		}
	}
	if aiOK {
		md += "\n> 内容由AI审查，仅供参考。\n"
	}
	r := &Report{Kind: "device", Title: title, PeriodStart: from, PeriodEnd: to, Content: md,
		Model: model, AIOK: aiOK, Created: now.UnixMilli()}
	id, err := s.SaveReport(r)
	if err != nil {
		return nil, err
	}
	r.ID = id
	return r, nil
}

func buildDeviceAnalysisPrompt(devName string, d DevRef, statsMD string, st *periodStats, loc *time.Location) string {
	var b strings.Builder
	fmt.Fprintf(&b, "请针对单台设备做健康分析。设备：%s（主机名 %s，IP %s），统计区间：%s ~ %s。\n\n",
		devName, d.Host, d.IP, time.UnixMilli(st.From).In(loc).Format("2006-01-02 15:04"),
		time.UnixMilli(st.To-1).In(loc).Format("2006-01-02 15:04"))
	b.WriteString(statsMD)
	if len(st.Severe) > 0 {
		b.WriteString("\n## 异常日志样本（warning 及以上，按重复次数排序）\n\n")
		for _, m := range st.Severe {
			fmt.Fprintf(&b, "- [%s] %s %s: %s\n", sevLabel(m.Sev), m.Host, m.App, truncate(oneLine(m.Msg), 220))
		}
	}
	b.WriteString("\n---\n")
	b.WriteString("请只针对这台设备输出 Markdown，不要复述统计表格，结构如下：\n")
	b.WriteString("## 设备概况\n2-3 句：这台设备整体是否正常、日志量/级别是否异常。\n")
	b.WriteString("## 异常与风险\n按影响排序列 2-4 条，引用具体程序/关键词/次数；没有明显异常就说明判断依据。\n")
	b.WriteString("## 建议动作\n1-3 条针对这台设备可执行的排查或配置建议。\n")
	return b.String()
}

// GenerateReportNow 手动生成：日报=昨天，周报=近 7 天
func GenerateReportNow(s *Store, kind string) (*Report, error) {
	cfg := getCfg()
	today := dayStart(time.Now())
	if kind == "weekly" {
		return GenerateReport(s, "weekly", today.AddDate(0, 0, -7).UnixMilli(), today.UnixMilli(), cfg.ReportAI)
	}
	return GenerateReport(s, "daily", today.AddDate(0, 0, -1).UnixMilli(), today.UnixMilli(), cfg.ReportAI)
}

// scheduledReports 到点补生成日报/周报：NAS 关机错过的会在下次检查时补上。
func scheduledReports(s *Store) {
	cfg := getCfg()
	if !cfg.ReportEnable {
		return
	}
	now := time.Now()
	today := dayStart(now)
	hourMs := int64(cfg.ReportHour) * 3600000
	if now.UnixMilli() >= today.UnixMilli()+hourMs && s.metaInt("report_daily_done") < today.UnixMilli() {
		if _, err := GenerateReport(s, "daily", today.AddDate(0, 0, -1).UnixMilli(), today.UnixMilli(), cfg.ReportAI); err != nil {
			log.Printf("自动生成日报失败: %v", err)
		} else {
			s.setMetaInt("report_daily_done", today.UnixMilli())
			log.Printf("已生成日报")
		}
	}
	offset := (int(now.Weekday()) + 6) % 7 // 最近一个周一距今的天数
	monday := today.AddDate(0, 0, -offset)
	if now.UnixMilli() >= monday.UnixMilli()+hourMs && s.metaInt("report_weekly_done") < monday.UnixMilli() {
		if _, err := GenerateReport(s, "weekly", monday.AddDate(0, 0, -7).UnixMilli(), monday.UnixMilli(), cfg.ReportAI); err != nil {
			log.Printf("自动生成周报失败: %v", err)
		} else {
			s.setMetaInt("report_weekly_done", monday.UnixMilli())
			log.Printf("已生成周报")
		}
	}
}

// reportLoop 后台检查自动报告（启动 30 秒后检查一次，之后每分钟一次）
func reportLoop(ctx context.Context, s *Store) {
	first := time.NewTimer(30 * time.Second)
	defer first.Stop()
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-first.C:
			scheduledReports(s)
		case <-t.C:
			scheduledReports(s)
		}
	}
}

// ---------- 告警 AI 分析 ----------

// alertSamples 取告警时间窗内的异常日志样本（去重）
func alertSamples(s *Store, from, to int64, host string, sevMax int, limit int) []Entry {
	if sevMax < 0 || sevMax > 7 {
		sevMax = 4
	}
	q := `SELECT ts,host,ip,app,facility,severity,proto,msg FROM logs WHERE ts>=? AND ts<=? AND severity<=?`
	args := []any{from, to, sevMax}
	if host != "" {
		q += ` AND (host GLOB ? OR ip GLOB ?)`
		args = append(args, host, host)
	}
	q += ` ORDER BY ts DESC LIMIT 600`
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil
	}
	defer rows.Close()
	seen := map[string]bool{}
	out := make([]Entry, 0, limit)
	for rows.Next() {
		var e Entry
		var ts int64
		var fac, sev int
		if rows.Scan(&ts, &e.Host, &e.IP, &e.App, &fac, &sev, &e.Proto, &e.Msg) != nil {
			continue
		}
		e.TS = time.UnixMilli(ts)
		e.TSMs = ts
		e.Facility = fac
		e.Severity = sev
		key := e.Msg
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, e)
		if len(out) >= limit {
			break
		}
	}
	return out
}

func formatSamples(list []Entry) string {
	var b strings.Builder
	for i, e := range list {
		if i >= 25 {
			break
		}
		fmt.Fprintf(&b, "- %s [%s] %s %s: %s\n", time.UnixMilli(e.TSMs).Format("01-02 15:04:05"),
			sevLabel(e.Severity), e.Host, e.App, truncate(oneLine(e.Msg), 240))
	}
	return b.String()
}

// AnalyzeAlert 针对单条告警，把告警本身 + 同时间窗的日志样本喂给模型，返回分析建议。
func AnalyzeAlert(s *Store, a Alert) (string, error) {
	cfg := getCfg()
	if !aiConfigured(cfg) {
		return "", fmt.Errorf("未配置 AI 模型（设置 → AI 分析）")
	}
	var host, kw string
	var sevMax int
	err := s.db.QueryRow(`SELECT host, keyword, sev_max FROM rules WHERE id=?`, a.RuleID).Scan(&host, &kw, &sevMax)
	if err != nil {
		sevMax = 4
	}
	from := a.TS - 10*60*1000
	to := a.TS + 2*60*1000
	if nowMs := time.Now().UnixMilli(); to > nowMs {
		to = nowMs + 1000
	}
	samples := alertSamples(s, from, to, host, sevMax, 25)
	var b strings.Builder
	b.WriteString("【告警信息】\n")
	fmt.Fprintf(&b, "- 规则：%s\n- 触发时间：%s\n- 统计窗口内命中：%d 条（规则阈值 %d，窗口 %d 秒）\n",
		a.Name, time.UnixMilli(a.TS).Format("2006-01-02 15:04:05"), a.Count, 0, 0)
	if host != "" {
		fmt.Fprintf(&b, "- 规则限定设备：%s\n", host)
	}
	if kw != "" {
		fmt.Fprintf(&b, "- 规则关键词：%s\n", kw)
	}
	fmt.Fprintf(&b, "- 告警说明：%s\n", oneLine(a.Message))
	if len(samples) > 0 {
		b.WriteString("\n【告警时间窗（前 10 分钟）内的异常日志样本】\n")
		b.WriteString(formatSamples(samples))
	} else {
		b.WriteString("\n（时间窗内没有取到更多样本日志，仅根据告警说明分析）\n")
	}
	b.WriteString("\n请分析这条告警：\n## 快速判断\n1-2 句：这条告警大概是什么问题、有多严重。\n")
	b.WriteString("## 可能原因\n按可能性排序列 2-4 条，引用样本里的具体日志。\n")
	b.WriteString("## 处置建议\n编号列出 2-5 条可直接执行的排查/修复步骤（命令、配置或检查点）。\n")
	reply, err := aiChat(s, cfg, "alert", aiSystemPrompt, b.String(), 0)
	if err != nil {
		return "", err
	}
	_, _ = s.db.Exec(`UPDATE alerts SET advice=? WHERE id=?`, reply, a.ID)
	return reply, nil
}

// AnalyzeRecentAlerts 汇总最近告警 + 近 24 小时异常日志，生成一份「告警分析」报告。
func AnalyzeRecentAlerts(s *Store, limit int) (*Report, error) {
	cfg := getCfg()
	if !aiConfigured(cfg) {
		return nil, fmt.Errorf("未配置 AI 模型（设置 → AI 分析）")
	}
	if limit <= 0 || limit > 50 {
		limit = 15
	}
	alerts, err := s.Alerts(limit)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	to := now.UnixMilli() + 1000
	from := now.Add(-24 * time.Hour).UnixMilli()
	st, _ := collectStats(s, from, to)

	var b strings.Builder
	b.WriteString("# 告警 AI 分析 · " + now.Format("2006-01-02 15:04") + "\n\n")
	fmt.Fprintf(&b, "分析范围：最近 %d 条告警 + 近 24 小时日志。\n\n", len(alerts))
	if len(alerts) > 0 {
		b.WriteString("## 最近告警记录\n\n")
		for _, a := range alerts {
			fmt.Fprintf(&b, "- %s 「%s」命中 %d 条：%s\n", time.UnixMilli(a.TS).Format("01-02 15:04"),
				a.Name, a.Count, truncate(oneLine(a.Message), 220))
		}
		b.WriteString("\n")
	} else {
		b.WriteString("最近没有触发过告警记录，下面是近 24 小时的异常日志情况。\n\n")
	}
	statsMD := renderStatsMarkdown("近 24 小时统计", st, time.Local)
	// 去掉重复标题，只拼正文
	if i := strings.Index(statsMD, "\n"); i >= 0 {
		statsMD = statsMD[i+1:]
	}
	b.WriteString(statsMD)
	if len(st.Severe) > 0 {
		b.WriteString("\n## 异常日志样本（warning 及以上，去重）\n\n")
		for _, m := range st.Severe {
			fmt.Fprintf(&b, "- [%s] %s %s: %s\n", sevLabel(m.Sev), m.Host, m.App, truncate(oneLine(m.Msg), 220))
		}
	}
	b.WriteString("\n请分析：\n## 风险结论\n2-3 句：最近告警说明什么，是否需要立即处理。\n")
	b.WriteString("## 重点告警解读\n对最重要的 1-3 条告警/异常逐条说明：可能原因 + 建议动作。\n")
	b.WriteString("## 建议关注\n1-3 条后续观察或配置建议。\n")

	reply, aerr := aiChat(s, cfg, "alert", aiSystemPrompt, b.String(), 0)
	head := fmt.Sprintf("# 告警 AI 分析 · %s\n\n", now.Format("2006-01-02 15:04"))
	md := head
	if aerr != nil {
		md += "> AI 调用失败：" + aerr.Error() + "\n\n"
	} else {
		md += reply + "\n"
	}
	r := &Report{Kind: "alert", Title: "告警 AI 分析 · " + now.Format("01-02 15:04"),
		PeriodStart: from, PeriodEnd: to, Content: md, Created: now.UnixMilli()}
	if aerr == nil {
		r.AIOK = true
		r.Model = cfg.AIModel
		r.Content += "\n> 内容由AI审查，仅供参考。\n"
	}
	id, err := s.SaveReport(r)
	if err != nil {
		return nil, err
	}
	r.ID = id
	if aerr != nil {
		return r, aerr
	}
	return r, nil
}
