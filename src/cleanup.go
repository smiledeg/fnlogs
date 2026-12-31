package main

import (
	"log"
	"strings"
	"time"
)

// CleanupRetentionExtras 清理过期的告警 / 报告 / AI 用量，并定期重算 devices.n、归档僵尸设备。
// 保留天数来自配置（0 = 不限）；僵尸设备移入 devices_archived 并保留别名 / 备注 / 图标 / 沉默阈值。
func (s *Store) CleanupRetentionExtras(cfg Config, now time.Time) (deleted int64) {
	nowMs := now.UnixMilli()
	day := int64(24 * time.Hour / time.Millisecond)
	if cfg.AlertKeepDays > 0 {
		if res, err := s.db.Exec(`DELETE FROM alerts WHERE ts < ?`, nowMs-int64(cfg.AlertKeepDays)*day); err == nil {
			if n, _ := res.RowsAffected(); n > 0 {
				deleted += n
				log.Printf("清理过期告警 %d 条（超过 %d 天）", n, cfg.AlertKeepDays)
			}
		}
	}
	if cfg.ReportKeepDays > 0 {
		if res, err := s.db.Exec(`DELETE FROM reports WHERE created < ?`, nowMs-int64(cfg.ReportKeepDays)*day); err == nil {
			if n, _ := res.RowsAffected(); n > 0 {
				deleted += n
				log.Printf("清理过期报告 %d 份（超过 %d 天）", n, cfg.ReportKeepDays)
			}
		}
	}
	if cfg.AIUsageKeepDays > 0 {
		if res, err := s.db.Exec(`DELETE FROM ai_usage WHERE ts < ?`, nowMs-int64(cfg.AIUsageKeepDays)*day); err == nil {
			if n, _ := res.RowsAffected(); n > 0 {
				deleted += n
				log.Printf("清理过期 AI 用量 %d 条（超过 %d 天）", n, cfg.AIUsageKeepDays)
			}
		}
	}
	// devices.n 是累加值，retention 删除旧日志后不会回退；每天按明细日志重算一次
	today := dayStart(now).UnixMilli()
	if s.metaInt("devices_recount_day") < today {
		if _, err := s.db.Exec(`UPDATE devices SET n=COALESCE((SELECT COUNT(*) FROM logs l WHERE l.host=devices.host AND l.ip=devices.ip),0)`); err == nil {
			s.setMetaInt("devices_recount_day", today)
		}
	}
	// 僵尸设备：超过 ZombieKeepDays 没有上报的设备从 devices 移到 devices_archived
	if cfg.ZombieKeepDays > 0 {
		cut := nowMs - int64(cfg.ZombieKeepDays)*day
		type arch struct{ host, ip, mac, alias, note, icon string; smin int; last int64 }
		rows, err := s.db.Query(`SELECT host,ip,mac,alias,note,icon,silence_min,last_ts FROM devices WHERE last_ts > 0 AND last_ts < ?`, cut)
		if err == nil {
			var list []arch
			for rows.Next() {
				var a arch
				if rows.Scan(&a.host, &a.ip, &a.mac, &a.alias, &a.note, &a.icon, &a.smin, &a.last) == nil {
					list = append(list, a)
				}
			}
			rows.Close()
			if len(list) > 0 {
				tx, err := s.db.Begin()
				if err == nil {
					for _, a := range list {
						_, _ = tx.Exec(`INSERT OR REPLACE INTO devices_archived(host,ip,mac,alias,note,icon,silence_min,last_ts,archived_ts)
							VALUES(?,?,?,?,?,?,?,?,?)`, a.host, a.ip, a.mac, a.alias, a.note, a.icon, a.smin, a.last, nowMs)
						_, _ = tx.Exec(`DELETE FROM devices WHERE host=? AND ip=?`, a.host, a.ip)
					}
					if err := tx.Commit(); err == nil {
						s.archivedN.Add(int64(len(list)))
						s.RefreshMuted()
						deleted += int64(len(list))
						log.Printf("归档僵尸设备 %d 台（超过 %d 天未上报，保留别名/图标，再次上报自动恢复）", len(list), cfg.ZombieKeepDays)
					}
				}
			}
		}
	}
	return deleted
}

// DiskFreeMB 返回数据目录所在文件系统可用空间（MB）；无法获取返回 -1。
func DiskFreeMB() float64 {
	free := diskFreeForPath(varDir)
	if free < 0 {
		return -1
	}
	return float64(free) / 1048576
}

// EnforceDiskFloor 磁盘可用空间低于阈值时，从最旧的日志开始分批删除，直到回到阈值以上。
// 返回删除条数与清理后的可用空间（MB）。不做「停写」，避免误伤正在写日志的设备。
func (s *Store) EnforceDiskFloor(warnMB int) (int64, float64) {
	free := diskFreeForPath(varDir)
	if free < 0 || warnMB <= 0 {
		return 0, float64(free) / 1048576
	}
	target := int64(warnMB) * 1048576
	if free >= target {
		return 0, float64(free) / 1048576
	}
	var deleted int64
	for i := 0; i < 200 && free < target; i++ {
		res, err := s.db.Exec(`DELETE FROM logs WHERE id IN (SELECT id FROM logs ORDER BY ts ASC LIMIT 5000)`)
		if err != nil {
			break
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			break
		}
		deleted += n
		_, _ = s.db.Exec(`PRAGMA incremental_vacuum(8000)`)
		if i%5 == 4 {
			_, _ = s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
		}
		free = diskFreeForPath(varDir)
		if free < 0 {
			break
		}
	}
	if deleted > 0 {
		s.InvalidateRows()
		// 小时桶同步裁剪到剩余日志的最早时间，避免已删日志仍出现在趋势图
		var mn int64
		if err := s.db.QueryRow(`SELECT COALESCE(MIN(ts),0) FROM logs`).Scan(&mn); err == nil {
			if mn == 0 {
				_, _ = s.db.Exec(`DELETE FROM hourly`)
			} else {
				_, _ = s.db.Exec(`DELETE FROM hourly WHERE bucket < ?`, mn/3600000*3600000)
			}
		}
		_, _ = s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
		log.Printf("磁盘空间低于阈值 %d MB：已清理最旧日志 %d 条，当前可用 %.0f MB", warnMB, deleted, float64(free)/1048576)
	}
	return deleted, float64(free) / 1048576
}

// systemNotify 记录一条系统告警（alerts 表）并按配置的沉默通知通道（或第一条启用规则）尝试推送。
func systemNotify(s *Store, cfg Config, name, msg string) {
	ch, target := cfg.SilenceChannel, cfg.SilenceTarget
	if strings.TrimSpace(target) == "" {
		if rules, err := s.Rules(); err == nil {
			for _, r := range rules {
				if r.Enabled && strings.TrimSpace(r.Target) != "" {
					ch, target = r.Channel, r.Target
					break
				}
			}
		}
	}
	ok := true
	if strings.TrimSpace(target) != "" {
		nowMs := time.Now().UnixMilli()
		pm := &pushMessage{
			Title: "飞牛日志中心 · " + name,
			Body:  msg,
			Source: "fnlogs", Content: msg,
			TimeStr: formatPushTime(nowMs),
		}
		if err := sendPushNotification(cfg, ch, target, pm); err != nil {
			ok = false
			msg += "\n通知失败：" + err.Error()
			log.Printf("系统通知推送失败（%s）：%v", name, err)
		}
	}
	ts := time.Now().UnixMilli()
	_, _ = s.db.Exec(`INSERT INTO alerts(rule_id,ts,name,count,message,ok) VALUES(0,?,?,1,?,?)`, ts, name, msg, boolInt(ok))
}
