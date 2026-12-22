package main

import (
	"strings"
	"time"
)

// AI 用量记录：每次调模型都记一笔（含 token 与按官方价格估算的费用）。
// 当前只对 DeepSeek 系列内置价格（官方峰谷计价），其它模型只统计 token，不估费用。
type aiUsageRec struct {
	ID               int64  `json:"id"`
	TS               int64  `json:"ts"`
	Kind             string `json:"kind"`
	Model            string `json:"model"`
	PromptTokens     int64  `json:"prompt_tokens"`
	CompletionTokens int64  `json:"completion_tokens"`
	CachedTokens     int64  `json:"cached_tokens"`
	Priced           bool   `json:"priced"`
	CostCNY          float64 `json:"cost_cny"`
	OK               bool   `json:"ok"`
	Error            string `json:"error,omitempty"`
}

type aiUsageModel struct {
	Model            string  `json:"model"`
	Calls            int64   `json:"calls"`
	PromptTokens     int64   `json:"prompt_tokens"`
	CompletionTokens int64   `json:"completion_tokens"`
	CachedTokens     int64   `json:"cached_tokens"`
	CostCNY          float64 `json:"cost_cny"`
	Priced           bool    `json:"priced"`
}

type aiUsageSummary struct {
	Calls            int64          `json:"calls"`
	OKCalls          int64          `json:"ok_calls"`
	FailedCalls      int64          `json:"failed_calls"`
	PromptTokens     int64          `json:"prompt_tokens"`
	CompletionTokens int64          `json:"completion_tokens"`
	CachedTokens     int64          `json:"cached_tokens"`
	CostCNY          float64        `json:"cost_cny"`
	UnpricedCalls    int64          `json:"unpriced_calls"`
	PeakCalls        int64          `json:"peak_calls"`
	ByModel          []aiUsageModel `json:"by_model"`
	Recent           []aiUsageRec   `json:"recent"`
}

type dsPrice struct {
	Hit  float64 // 缓存命中输入，元/百万 token
	Miss float64 // 缓存未命中输入
	Out  float64 // 输出
}

// deepSeekPeak 北京时间周一至周五 9:00-12:00、14:00-18:00 为高峰；其余空闲。
// 法定节假日无法从系统时间直接判断，会用普通工作日规则估算（可能略高）。
func deepSeekPeak(t time.Time) bool {
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err == nil {
		t = t.In(loc)
	} else {
		t = t.Local()
	}
	wd := t.Weekday()
	if wd == time.Saturday || wd == time.Sunday {
		return false
	}
	h := t.Hour()
	return (h >= 9 && h < 12) || (h >= 14 && h < 18)
}

// deepSeekPrice 官方价格（2026-12，元/百万 token）。deepseek-flash 现为 V4.1-Flash-1214，
// 旧名 deepseek-v4-flash / deepseek-chat / deepseek-reasoner 均按对应档位计费。
func deepSeekPrice(model string, peak bool) (dsPrice, bool) {
	m := strings.ToLower(strings.TrimSpace(model))
	switch {
	case strings.Contains(m, "pro"), strings.Contains(m, "reasoner"):
		if peak {
			return dsPrice{Hit: 0.30, Miss: 9.0, Out: 27.0}, true
		}
		return dsPrice{Hit: 0.15, Miss: 4.5, Out: 13.5}, true
	case strings.HasPrefix(m, "deepseek"):
		if peak {
			return dsPrice{Hit: 0.04, Miss: 2.0, Out: 8.0}, true
		}
		return dsPrice{Hit: 0.02, Miss: 1.0, Out: 4.0}, true
	}
	return dsPrice{}, false
}

// estimateAICost 估算单次费用，返回 (元, 是否有可用价格)
func estimateAICost(model string, prompt, completion, cached int64, at time.Time) (float64, bool, bool) {
	p, ok := deepSeekPrice(model, deepSeekPeak(at))
	if !ok {
		return 0, false, false
	}
	if cached > prompt {
		cached = prompt
	}
	miss := prompt - cached
	cost := (float64(p.Hit)*float64(cached) + float64(p.Miss)*float64(miss) + float64(p.Out)*float64(completion)) / 1e6
	return cost, true, deepSeekPeak(at)
}

func (s *Store) recordAIUsage(kind, model string, prompt, completion, cached int64, failed bool, errMsg string) {
	at := time.Now()
	cost, priced, _ := estimateAICost(model, prompt, completion, cached, at)
	ok := 0
	if failed {
		ok = 1
	}
	p := 0
	if priced {
		p = 1
	}
	_, _ = s.db.Exec(`INSERT INTO ai_usage(ts,kind,model,prompt_tokens,completion_tokens,cached_tokens,priced,cost,ok,err)
		VALUES(?,?,?,?,?,?,?,?,?,?)`, at.UnixMilli(), kind, model, prompt, completion, cached, p, cost, ok, truncate(errMsg, 240))
}

// AIUsage 汇总当前全部用量
func (s *Store) AIUsage() (*aiUsageSummary, error) {
	out := &aiUsageSummary{ByModel: []aiUsageModel{}, Recent: []aiUsageRec{}}
	err := s.db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(ok),0), COALESCE(SUM(prompt_tokens),0),
		COALESCE(SUM(completion_tokens),0), COALESCE(SUM(cached_tokens),0), COALESCE(SUM(cost),0),
		COALESCE(SUM(CASE WHEN priced=0 THEN 1 ELSE 0 END),0)
		FROM ai_usage`).Scan(&out.Calls, &out.FailedCalls, &out.PromptTokens,
		&out.CompletionTokens, &out.CachedTokens, &out.CostCNY, &out.UnpricedCalls)
	if err != nil {
		return nil, err
	}
	out.OKCalls = out.Calls - out.FailedCalls
	rows, err := s.db.Query(`SELECT model,COUNT(*),COALESCE(SUM(prompt_tokens),0),COALESCE(SUM(completion_tokens),0),
		COALESCE(SUM(cached_tokens),0),COALESCE(SUM(cost),0),MAX(priced) FROM ai_usage GROUP BY model ORDER BY COUNT(*) DESC`)
	if err == nil {
		for rows.Next() {
			var m aiUsageModel
			var priced int
			if rows.Scan(&m.Model, &m.Calls, &m.PromptTokens, &m.CompletionTokens, &m.CachedTokens, &m.CostCNY, &priced) == nil {
				m.Priced = priced != 0
				out.ByModel = append(out.ByModel, m)
			}
		}
		rows.Close()
	}
	rows, err = s.db.Query(`SELECT id,ts,kind,model,prompt_tokens,completion_tokens,cached_tokens,priced,cost,ok,COALESCE(err,'')
		FROM ai_usage ORDER BY id DESC LIMIT 20`)
	if err == nil {
		for rows.Next() {
			var r aiUsageRec
			var priced, ok int
			if rows.Scan(&r.ID, &r.TS, &r.Kind, &r.Model, &r.PromptTokens, &r.CompletionTokens,
				&r.CachedTokens, &priced, &r.CostCNY, &ok, &r.Error) == nil {
				r.Priced = priced != 0
				r.OK = ok == 0
				out.Recent = append(out.Recent, r)
			}
		}
		rows.Close()
	}
	return out, nil
}

func (s *Store) clearAIUsage() error {
	_, err := s.db.Exec(`DELETE FROM ai_usage`)
	return err
}

