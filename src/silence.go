package main

import (
	"context"
	"fmt"
	"log"
	"sync"
	"time"
)

// SilenceMonitor 定期检查设备沉默（心跳丢失）与磁盘空间水位：
//   - 设备沉默：曾上报过、未静音、非维护窗口内，超过阈值（全局 silence_minutes，可被设备级
//     devices.silence_min 覆盖：>0 覆盖阈值，<0 表示该设备不告警）没有新日志时触发一次；
//     设备恢复上报后再发一次「设备已恢复」。
//   - 磁盘水位：可用空间低于 disk_warn_mb 时每天记录/推送一次「磁盘空间不足」。
type SilenceMonitor struct {
	store  *Store
	mu     sync.Mutex
	silent map[string]bool
	done   bool
}

func NewSilenceMonitor(s *Store) *SilenceMonitor {
	return &SilenceMonitor{store: s, silent: map[string]bool{}}
}

// Start 启动后台检查（启动 30 秒后先查一次，之后每分钟一次）。
func (m *SilenceMonitor) Start(ctx context.Context) {
	go func() {
		first := time.NewTimer(30 * time.Second)
		defer first.Stop()
		tick := time.NewTicker(time.Minute)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-first.C:
				m.checkAt(time.Now(), getCfg())
			case <-tick.C:
				m.checkAt(time.Now(), getCfg())
			}
		}
	}()
}

func (m *SilenceMonitor) checkAt(now time.Time, cfg Config) {
	if inAlertMaintenance(cfg, now) {
		return // 维护窗口 / 临时静音期间不触发沉默与水位通知
	}
	nowMs := now.UnixMilli()
	m.checkSilence(nowMs, cfg)
	m.checkDisk(now, nowMs, cfg)
}

func (m *SilenceMonitor) checkSilence(nowMs int64, cfg Config) {
	type devRow struct {
		host, ip, alias string
		last            int64
		muted           bool
		smin            int
	}
	rows, err := m.store.db.Query(`SELECT host,ip,COALESCE(alias,''),last_ts,COALESCE(muted,0),COALESCE(silence_min,0) FROM devices WHERE last_ts > 0`)
	if err != nil {
		return
	}
	var list []devRow
	for rows.Next() {
		var d devRow
		var muted int
		if rows.Scan(&d.host, &d.ip, &d.alias, &d.last, &muted, &d.smin) == nil {
			d.muted = muted != 0
			list = append(list, d)
		}
	}
	rows.Close()

	m.mu.Lock()
	defer m.mu.Unlock()
	seen := make(map[string]bool, len(list))
	for _, d := range list {
		key := deviceKey(d.host, d.ip)
		seen[key] = true
		th := cfg.SilenceMinutes
		if d.smin < 0 {
			th = 0
		} else if d.smin > 0 {
			th = d.smin
		}
		if d.muted || th <= 0 {
			delete(m.silent, key)
			continue
		}
		silentNow := nowMs-d.last > int64(th)*60000
		was := m.silent[key]
		if silentNow && !was {
			m.silent[key] = true
			mins := (nowMs - d.last) / 60000
			msg := fmt.Sprintf("来源设备：%s\n最后上报：%s\n已沉默：约 %d 分钟（阈值 %d 分钟）\n设备可能离线，或日志采集/网络出现问题。",
				deviceSource(m.store, d.host, d.ip), formatPushTime(d.last), mins, th)
			systemNotify(m.store, cfg, "设备沉默告警", msg)
			log.Printf("设备沉默告警：%s@%s 已 %d 分钟未上报（阈值 %d 分钟）", d.host, d.ip, mins, th)
		} else if !silentNow && was {
			delete(m.silent, key)
			msg := fmt.Sprintf("来源设备：%s\n已恢复上报（%s）。", deviceSource(m.store, d.host, d.ip), formatPushTime(nowMs))
			systemNotify(m.store, cfg, "设备已恢复", msg)
			log.Printf("设备恢复上报：%s@%s", d.host, d.ip)
		}
	}
	// 设备被删除/合并后清掉状态
	for k := range m.silent {
		if !seen[k] {
			delete(m.silent, k)
		}
	}
}

func (m *SilenceMonitor) checkDisk(now time.Time, nowMs int64, cfg Config) {
	if cfg.DiskWarnMB <= 0 {
		return
	}
	free := DiskFreeMB()
	if free < 0 || free >= float64(cfg.DiskWarnMB) {
		return
	}
	day := dayStart(now).UnixMilli()
	if m.store.metaInt("disk_alert_day") >= day {
		return
	}
	msg := fmt.Sprintf("数据盘可用空间：%.0f MB（告警阈值 %d MB）\n已自动清理最旧日志以释放空间；请检查 NAS 存储空间或调低保留天数/容量上限。", free, cfg.DiskWarnMB)
	systemNotify(m.store, cfg, "磁盘空间不足", msg)
	m.store.setMetaInt("disk_alert_day", day)
	log.Printf("磁盘空间不足：可用 %.0f MB（阈值 %d MB）", free, cfg.DiskWarnMB)
	_ = nowMs
}
