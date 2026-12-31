package main

import (
	"context"
	"log"
	"time"
)

// vacuumDue 判断定时压缩是否到点：已启用、今天还没压缩过、且已过设定的小时。
func vacuumDue(cfg Config, now time.Time, lastDoneDay int64) bool {
	if !cfg.VacuumEnable {
		return false
	}
	today := dayStart(now)
	if lastDoneDay >= today.UnixMilli() {
		return false
	}
	hour := clampInt(cfg.VacuumHour, 0, 23, 4)
	return now.UnixMilli() >= today.UnixMilli()+int64(hour)*3600000
}

// vacuumLoop 定时压缩数据库：启动 3 分钟后才开始检查（避免和首屏/备份争抢 IO），之后每分钟检查一次。
func vacuumLoop(ctx context.Context, s *Store) {
	check := func() {
		cfg := getCfg()
		now := time.Now()
		if !vacuumDue(cfg, now, s.metaInt("vacuum_done")) {
			return
		}
		before, after, err := s.Vacuum()
		if err != nil {
			if err == errVacuumBusy {
				return
			}
			log.Printf("定时压缩数据库失败: %v", err)
			return
		}
		s.setMetaInt("vacuum_done", dayStart(now).UnixMilli())
		log.Printf("定时压缩数据库完成：%.0f MB → %.0f MB", before, after)
	}
	select {
	case <-ctx.Done():
		return
	case <-time.After(3 * time.Minute):
		check()
	}
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			check()
		}
	}
}
