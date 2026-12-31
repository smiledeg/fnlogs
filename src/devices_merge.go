package main

import (
	"bufio"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"sort"
	"strings"
	"time"
)

// 设备身份归并
//
// syslog 报文里只有主机名和源 IP，没有 MAC/序列号。同一台设备换 IP（DHCP 续租、重启）
// 就会被当成新设备；而两台同名设备（出厂默认名）又必须分开。判定顺序：
//
//  1. MAC 相同且主机名相同 → 一定是同一台，合并（最可靠，来自 NAS 的 ARP/邻居表）
//  2. MAC 都拿不到时，若同一主机名下只有两条记录、且活跃时间区间完全不相交、
//     间隔超过 merge_window_min → 判定为「换 IP」，合并（保留别名与历史 IP）
//  3. 其余情况一律分开，避免把两台同名设备误并
//
// 合并时保留别名/备注/静音，累计条数相加，时间取并集，并把旧 IP 记进 device_ips 历史。

const macProbeInterval = 90 * time.Second

// startDeviceWorker 周期性采集 MAC 并做归并
// startDeviceWorker 启动设备身份维护协程；返回的 channel 在协程退出时关闭（关机时等待用）。
func (s *Store) startDeviceWorker(stop <-chan struct{}) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		// 启动 10 秒后再跑第一轮，避免与首屏加载争抢数据库
		select {
		case <-stop:
			return
		case <-time.After(10 * time.Second):
		}
		t := time.NewTicker(macProbeInterval)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			default:
			}
			neigh := s.refreshMACs()
			s.consolidateDevices(neigh)
			select {
			case <-stop:
				return
			case <-t.C:
			}
		}
	}()
	return done
}

// refreshMACs 从内核邻居表读取「IP → MAC」，并给还没有 MAC 的活跃设备发一次 ARP 探测。
func (s *Store) refreshMACs() map[string]string {
	neigh := readNeighbors()

	// 对最近一天活跃、但没有 MAC 的设备做一次轻量探测，促使内核建立邻居表项
	rows, err := s.db.Query(`SELECT DISTINCT ip FROM devices
		WHERE mac='' AND ip <> '' AND last_ts > ? LIMIT 64`, time.Now().Add(-24*time.Hour).UnixMilli())
	if err == nil {
		var todo []string
		for rows.Next() {
			var ip string
			if err := rows.Scan(&ip); err == nil && isPrivateIP(ip) {
				todo = append(todo, ip)
			}
		}
		rows.Close()
		for _, ip := range todo {
			if _, ok := neigh[ip]; ok {
				continue
			}
			probeARP(ip)
		}
		neigh = readNeighbors()
	}

	for ip, mac := range neigh {
		if mac == "" {
			continue
		}
		// 只给「还没有 MAC」的记录补上；已有不同 MAC 的行绝不覆盖：
		// 同一 IP 可能被 DHCP 分给了另一台设备，覆盖会破坏旧设备（别名/备注）的身份，
		// 导致它换 IP 后无法按 MAC 归并回来。
		_, _ = s.db.Exec(`UPDATE devices SET mac=? WHERE ip=? AND mac=''`, mac, ip)
		_, _ = s.db.Exec(`UPDATE device_ips SET mac=? WHERE ip=? AND mac=''`, mac, ip)
	}
	return neigh
}

// readNeighbors 解析 /proc/net/arp（flags 0x2 表示有效表项）
func readNeighbors() map[string]string {
	out := map[string]string{}
	f, err := os.Open("/proc/net/arp")
	if err != nil {
		return out
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	first := true
	for sc.Scan() {
		if first { // 跳过表头
			first = false
			continue
		}
		fields := strings.Fields(sc.Text())
		if len(fields) < 4 {
			continue
		}
		ip, flags, mac := fields[0], fields[2], fields[3]
		if flags != "0x2" || mac == "00:00:00:00:00:00" {
			continue
		}
		out[ip] = strings.ToLower(mac)
	}
	return out
}

// probeARP 发一个 UDP 包触发 ARP（比 ICMP 更安静，也不需要 IMCP 权限）
func probeARP(ip string) {
	conn, err := net.DialTimeout("udp", net.JoinHostPort(ip, "9"), 300*time.Millisecond)
	if err != nil {
		return
	}
	_, _ = conn.Write([]byte{0})
	_ = conn.Close()
	// TCP 连接失败也会触发 ARP；再补一次 ping 覆盖不回 ARP 的设备
	if cmd := exec.Command("ping", "-c", "1", "-W", "1", ip); cmd != nil {
		done := make(chan struct{}, 1)
		if err := cmd.Start(); err == nil {
			go func() { _ = cmd.Wait(); done <- struct{}{} }()
			select {
			case <-done:
			case <-time.After(1500 * time.Millisecond):
				_ = cmd.Process.Kill()
			}
		}
	}
}

// gatewayMAC 返回默认网关的 MAC。同一台设备可能用不同主机名上报
// （GL 上见过 router / router.lan / router.localdomain 三种），
// 这些都要按 MAC 归并；但网关 MAC 是路由器代转来的，必须排除。
func (s *Store) gatewayMAC(neigh map[string]string) string {
	f, err := os.Open("/proc/net/route")
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	first := true
	for sc.Scan() {
		if first {
			first = false
			continue
		}
		fs := strings.Fields(sc.Text())
		if len(fs) < 3 || fs[1] != "00000000" {
			continue
		}
		// 网关是小端十六进制
		var b [4]byte
		if _, err := fmt.Sscanf(fs[2], "%02x%02x%02x%02x", &b[3], &b[2], &b[1], &b[0]); err != nil {
			continue
		}
		ip := net.IPv4(b[0], b[1], b[2], b[3]).String()
		if mac, ok := neigh[ip]; ok {
			return mac
		}
	}
	return ""
}

func isPrivateIP(ipStr string) bool {
	ip := net.ParseIP(ipStr)
	if ip == nil {
		return false
	}
	return ip.IsPrivate()
}

// devRow 是归并时用到的设备行
type devRow struct {
	host, ip, mac       string
	first, last, n      int64
	alias, note, icon   string
	muted               bool
}

// loadDevRows 读出全部设备行
func (s *Store) loadDevRows() []devRow {
	rows, err := s.db.Query(`SELECT host, ip, mac, first_ts, last_ts, n, alias, note, muted, icon
		FROM devices ORDER BY last_ts DESC`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []devRow
	for rows.Next() {
		var r devRow
		var m int
		if err := rows.Scan(&r.host, &r.ip, &r.mac, &r.first, &r.last, &r.n, &r.alias, &r.note, &m, &r.icon); err != nil {
			continue
		}
		r.muted = m != 0
		out = append(out, r)
	}
	return out
}

// consolidateDevices 合并「同一台设备」的多条记录，分三轮：
//  1. 同一个 IP、不同主机名 → 同一台（设备自己换了 hostname）
//  2. 同一个 MAC、不同主机名/不同 IP → 同一台（DHCP 换 IP），但排除默认网关 MAC
//  3. 同主机名、活跃区间不相交且间隔够长、两个 IP 不同时在线 → 换 IP
// reconcileDeviceMACs 用 device_ips 里记录过的历史 MAC 修正 devices.mac：
// 旧版本 refreshMACs 会在 IP 被别的设备占用后把 mac 覆盖掉（例如路由器换 IP、旧 IP 分给智能灯），
// 这里把它改回这台设备（同 host + 同 ip）原本的 MAC，之后第 2 轮就能按 MAC 把换 IP 的记录合并回来。
func (s *Store) reconcileDeviceMACs() {
	type row struct{ host, ip, mac string }
	rows, err := s.db.Query(`SELECT host, ip, mac FROM devices`)
	if err != nil {
		return
	}
	var list []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.host, &r.ip, &r.mac); err == nil && r.host != "" && r.ip != "" {
			list = append(list, r)
		}
	}
	rows.Close()
	for _, r := range list {
		var hist string
		if err := s.db.QueryRow(`SELECT mac FROM device_ips WHERE host=? AND ip=? AND mac<>'' LIMIT 1`, r.host, r.ip).Scan(&hist); err != nil || hist == "" {
			continue
		}
		if r.mac != hist {
			if _, err := s.db.Exec(`UPDATE devices SET mac=? WHERE host=? AND ip=?`, hist, r.host, r.ip); err == nil {
				log.Printf("设备 MAC 修正：%s@%s %q → %q（以历史记录为准）", r.host, r.ip, r.mac, hist)
			}
		}
	}
}

func (s *Store) consolidateDevices(neigh map[string]string) {
	s.reconcileDeviceMACs()
	cfg := getCfg()
	if !cfg.AutoMerge {
		return
	}

	// 第 1 轮：同 IP
	byIP := map[string][]devRow{}
	for _, r := range s.loadDevRows() {
		if r.ip == "" {
			continue
		}
		byIP[r.ip] = append(byIP[r.ip], r)
	}
	for _, group := range byIP {
		if len(group) < 2 || distinctHosts(group) < 2 {
			continue
		}
		s.mergeDevices(group)
	}

	// 第 2 轮：同 MAC（跨主机名 / 跨 IP）
	gw := s.gatewayMAC(neigh)
	byMAC := map[string][]devRow{}
	for _, r := range s.loadDevRows() {
		if r.mac == "" || (gw != "" && r.mac == gw) {
			continue
		}
		byMAC[r.mac] = append(byMAC[r.mac], r)
	}
	for _, group := range byMAC {
		if len(group) < 2 {
			continue
		}
		if distinctHosts(group) < 2 && len(group) < 2 {
			continue
		}
		// 同主机名的情况交给第 3 轮；这里只处理「跨主机名」或「同主机名多 IP」
		ips := map[string]bool{}
		for _, r := range group {
			ips[r.ip] = true
		}
		if distinctHosts(group) < 2 && len(ips) < 2 {
			continue
		}
		s.mergeDevices(group)
	}

	// 第 3 轮：同主机名的「换 IP」
	byHost := map[string][]devRow{}
	for _, r := range s.loadDevRows() {
		byHost[r.host] = append(byHost[r.host], r)
	}
	for _, list := range byHost {
		if len(list) != 2 {
			continue
		}
		a, b := list[0], list[1]
		if a.mac != "" || b.mac != "" {
			continue
		}
		if a.last > b.last {
			a, b = b, a
		}
		gap := a.first - b.last
		_, aAlive := neigh[a.ip]
		_, bAlive := neigh[b.ip]
		if gap > int64(cfg.MergeWindowMin)*60*1000 && !(aAlive && bAlive) {
			s.rebindDevice(b, a)
		}
	}
}

func distinctHosts(group []devRow) int {
	m := map[string]bool{}
	for _, r := range group {
		m[r.host] = true
	}
	return len(m)
}

// mergeDevices 把同一 MAC 的多行合成一行（保留最近活跃的那行）
func (s *Store) mergeDevices(group []devRow) {
	sort.Slice(group, func(i, j int) bool { return group[i].last > group[j].last })
	keep := group[0]
	first, last, total := keep.first, keep.last, keep.n
	for _, r := range group[1:] {
		if r.first < first {
			first = r.first
		}
		if r.last > last {
			last = r.last
		}
		total += r.n
		if keep.alias == "" {
			keep.alias = r.alias
		}
		if keep.note == "" {
			keep.note = r.note
		}
		if keep.icon == "" {
			keep.icon = r.icon
		}
		keep.muted = keep.muted || r.muted
		s.recordIPHistory(r.host, r.ip, r.mac, r.first, r.last, r.n)
		if r.host != keep.host {
			// 记住「旧主机名 → 规范主机名」，后续日志写入时直接改写
			_, _ = s.db.Exec(`INSERT INTO host_canon(host,canon) VALUES(?,?)
				ON CONFLICT(host) DO UPDATE SET canon=excluded.canon`, r.host, keep.host)
		}
		_, _ = s.db.Exec(`DELETE FROM devices WHERE host=? AND ip=?`, r.host, r.ip)
	}
	_, _ = s.db.Exec(`UPDATE devices SET first_ts=?, last_ts=?, n=?, alias=?, note=?, muted=?, icon=? WHERE host=? AND ip=?`,
		first, last, total, keep.alias, keep.note, boolInt(keep.muted), keep.icon, keep.host, keep.ip)
	log.Printf("设备归并：%s 的 %d 条同名记录合并为 %s（合计 %d 条）", keep.host, len(group), keep.ip, total)
}

// rebindDevice 把「旧 IP 的记录」合并进「新 IP 的记录」，用于无 MAC 时判断换 IP
func (s *Store) rebindDevice(oldRow, newRow devRow) {
	first := oldRow.first
	if newRow.first < first {
		first = newRow.first
	}
	last := newRow.last
	if oldRow.last > last {
		last = oldRow.last
	}
	total := oldRow.n + newRow.n
	alias := newRow.alias
	if alias == "" {
		alias = oldRow.alias
	}
	note := newRow.note
	if note == "" {
		note = oldRow.note
	}
	icon := newRow.icon
	if icon == "" {
		icon = oldRow.icon
	}
	muted := newRow.muted || oldRow.muted
	s.recordIPHistory(oldRow.host, oldRow.ip, oldRow.mac, oldRow.first, oldRow.last, oldRow.n)
	_, _ = s.db.Exec(`UPDATE devices SET first_ts=?, last_ts=?, n=?, alias=?, note=?, muted=?, icon=? WHERE host=? AND ip=?`,
		first, last, total, alias, note, boolInt(muted), icon, newRow.host, newRow.ip)
	_, _ = s.db.Exec(`DELETE FROM devices WHERE host=? AND ip=?`, oldRow.host, oldRow.ip)
	log.Printf("设备换 IP：%s 从 %s 归并到 %s（合计 %d 条）", oldRow.host, oldRow.ip, newRow.ip, total)
}

// recordIPHistory 记录设备用过的 IP
func (s *Store) recordIPHistory(host, ip, mac string, first, last, n int64) {
	if host == "" || ip == "" {
		return
	}
	_, _ = s.db.Exec(`INSERT INTO device_ips(host,ip,mac,first_ts,last_ts,n) VALUES(?,?,?,?,?,?)
		ON CONFLICT(host,ip) DO UPDATE SET
			mac=CASE WHEN excluded.mac<>'' THEN excluded.mac ELSE device_ips.mac END,
			first_ts=CASE WHEN device_ips.first_ts=0 THEN excluded.first_ts ELSE MIN(device_ips.first_ts, excluded.first_ts) END,
			last_ts=MAX(device_ips.last_ts, excluded.last_ts),
			n=device_ips.n+excluded.n`,
		host, ip, mac, first, last, n)
}

// deviceIPHistory 取某台设备（按主机名 + MAC）用过的 IP，最近在前
func (s *Store) deviceIPHistory(host, mac string) ([]string, error) {
	// 只有拿到 MAC 才敢认「同一台用过的 IP」；否则同名设备之间会互相串
	if mac == "" {
		return nil, nil
	}
	rows, err := s.db.Query(`SELECT ip FROM device_ips WHERE mac=? ORDER BY last_ts DESC LIMIT 12`, mac)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var ip string
		if err := rows.Scan(&ip); err == nil && ip != "" {
			out = append(out, ip)
		}
	}
	return out, rows.Err()
}
