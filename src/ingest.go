package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Ingestor 管理所有采集通道：syslog UDP / syslog TCP / HTTP 写入 / 日志文件 tail。
// 配置变更时整体重建监听，失败不会影响其它通道。
type Ingestor struct {
	store *Store
	hub   *Hub
	dns   *dnsCache

	mu       sync.Mutex
	closers  []io.Closer
	status   map[string]string
	stopTail chan struct{}
	tailWG   sync.WaitGroup

	// 采集 goroutine 管理：优雅关机时先关监听、关掉活动 TCP 连接，再等所有 goroutine 退出
	wg     sync.WaitGroup
	connMu sync.Mutex
	conns  map[net.Conn]struct{}
	// TCP 并发连接上限：防止只连不发占满 goroutine 与 64KB 读缓冲
	tcpSem chan struct{}
	// 被来源白名单/连接上限拒绝的报文计数
	blocked atomic.Int64

	// 按来源（host+ip）令牌桶限速 + 各来源丢弃计数
	rateMu      sync.Mutex
	rateBuckets map[string]*sourceBucket
}

type sourceBucket struct {
	tokens  float64
	last    time.Time
	total   int64
	dropped int64
}

// SourceStat 单个来源的限速统计（供 /api/status、概览「谁在刷屏」展示）
type SourceStat struct {
	Source  string `json:"source"`
	Total   int64  `json:"total"`
	Dropped int64  `json:"dropped"`
}

func (in *Ingestor) allowSource(key string, limit int) bool {
	if limit <= 0 {
		return true
	}
	now := time.Now()
	in.rateMu.Lock()
	defer in.rateMu.Unlock()
	if in.rateBuckets == nil {
		in.rateBuckets = map[string]*sourceBucket{}
	}
	b := in.rateBuckets[key]
	if b == nil {
		if len(in.rateBuckets) >= 2048 {
			for k, v := range in.rateBuckets {
				if now.Sub(v.last) > 10*time.Minute {
					delete(in.rateBuckets, k)
				}
			}
			if len(in.rateBuckets) >= 4096 {
				in.rateBuckets = map[string]*sourceBucket{}
			}
		}
		b = &sourceBucket{tokens: float64(limit), last: now}
		in.rateBuckets[key] = b
	}
	if dt := now.Sub(b.last).Seconds(); dt > 0 {
		b.tokens = math.Min(float64(limit), b.tokens+dt*float64(limit))
		b.last = now
	}
	if b.tokens >= 1 {
		b.tokens--
		b.total++
		return true
	}
	b.dropped++
	in.blocked.Add(1)
	return false
}

// SourceDrops 返回各来源限速统计（按丢弃数降序）。
func (in *Ingestor) SourceDrops() []SourceStat {
	in.rateMu.Lock()
	defer in.rateMu.Unlock()
	out := make([]SourceStat, 0, len(in.rateBuckets))
	for k, b := range in.rateBuckets {
		if b.dropped == 0 && b.total == 0 {
			continue
		}
		out = append(out, SourceStat{Source: k, Total: b.total, Dropped: b.dropped})
	}
	sortStats(out)
	return out
}

func sortStats(out []SourceStat) {
	// 简单插入排序即可（来源数量很小）
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && (out[j].Dropped > out[j-1].Dropped || (out[j].Dropped == out[j-1].Dropped && out[j].Total > out[j-1].Total)); j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
}

// TCP 连接空闲超时与并发上限
const (
	tcpIdleTimeout = 5 * time.Minute
	maxTCPConns    = 256
)

func NewIngestor(s *Store, h *Hub) *Ingestor {
	return &Ingestor{
		store: s, hub: h, dns: newDNSCache(), status: map[string]string{},
		conns: map[net.Conn]struct{}{}, tcpSem: make(chan struct{}, maxTCPConns),
		rateBuckets: map[string]*sourceBucket{},
	}
}

// stopAllLocked 停掉当前全部监听与采集 goroutine（调用方需持有 in.mu）。
func (in *Ingestor) stopAllLocked() {
	for _, c := range in.closers {
		_ = c.Close()
	}
	in.closers = nil
	// 关掉活动中的 TCP 连接，让阻塞在读上的 handleTCPConn 尽快返回
	in.connMu.Lock()
	for c := range in.conns {
		_ = c.Close()
	}
	in.connMu.Unlock()
	if in.stopTail != nil {
		close(in.stopTail)
		in.stopTail = nil
	}
	in.wg.Wait()
	in.tailWG.Wait()
}

// Close 停止全部采集监听并等待 goroutine 退出（关机顺序：先停采集，再关数据库）。
func (in *Ingestor) Close() {
	in.mu.Lock()
	defer in.mu.Unlock()
	in.stopAllLocked()
}

// Blocked 返回被来源白名单或 TCP 连接上限拒绝的次数。
func (in *Ingestor) Blocked() int64 { return in.blocked.Load() }

// Apply 按配置重建所有监听。
func (in *Ingestor) Apply(cfg Config) {
	in.mu.Lock()
	defer in.mu.Unlock()

	in.stopAllLocked()
	in.status = map[string]string{}

	ports := []int{}
	if cfg.SyslogPort > 0 {
		ports = append(ports, cfg.SyslogPort)
	}
	for _, p := range cfg.ExtraPorts {
		if p > 0 && p != cfg.SyslogPort {
			ports = append(ports, p)
		}
	}

	for _, port := range ports {
		if cfg.SyslogUDP {
			in.startUDP(port, cfg.ListenIPv6)
		}
		if cfg.SyslogTCP {
			in.startTCP(port, cfg.ListenIPv6)
		}
	}

	if len(cfg.TailPaths) > 0 {
		stop := make(chan struct{})
		in.stopTail = stop
		in.tailWG.Add(1)
		go in.tailLoop(cfg, stop)
		in.status["file"] = fmt.Sprintf("监视 %d 个路径", len(cfg.TailPaths))
	}
}

func (in *Ingestor) Status() map[string]string {
	in.mu.Lock()
	defer in.mu.Unlock()
	out := map[string]string{}
	for k, v := range in.status {
		out[k] = v
	}
	return out
}

// listenTarget 返回监听网络与地址。
// 默认（ipv6=false）强制用 tcp4/udp4 只监听 IPv4：Go 的 net.Listen("tcp", "0.0.0.0:port")
// 在支持 IPv4-mapped 的 Linux 上会创建 AF_INET6 双栈 socket（实际监听 [::]），
// 导致公网 IPv6 可直接访问；显式 "4" 后缀才能确保不绑定 IPv6。
// ipv6=true 时用 tcp/udp 通配地址，同时接受 IPv4 与 IPv6。
func listenTarget(base string, port int, ipv6 bool) (network, addr string) {
	if ipv6 {
		return base, fmt.Sprintf(":%d", port)
	}
	return base + "4", fmt.Sprintf("0.0.0.0:%d", port)
}

func (in *Ingestor) startUDP(port int, ipv6 bool) {
	network, addr := listenTarget("udp", port, ipv6)
	conn, err := net.ListenPacket(network, addr)
	if err != nil {
		in.status[fmt.Sprintf("udp/%d", port)] = "启动失败：" + err.Error()
		log.Printf("UDP %s (%s) 监听失败: %v", addr, network, err)
		return
	}
	in.closers = append(in.closers, conn)
	in.status[fmt.Sprintf("udp/%d", port)] = "监听中"

	in.wg.Add(1)
	go func() {
		defer in.wg.Done()
		buf := make([]byte, 65535)
		for {
			n, raddr, err := conn.ReadFrom(buf)
			if err != nil {
				return
			}
			in.handlePacket(buf[:n], raddr, "udp")
		}
	}()
}

func (in *Ingestor) startTCP(port int, ipv6 bool) {
	network, addr := listenTarget("tcp", port, ipv6)
	ln, err := net.Listen(network, addr)
	if err != nil {
		in.status[fmt.Sprintf("tcp/%d", port)] = "启动失败：" + err.Error()
		log.Printf("TCP %s (%s) 监听失败: %v", addr, network, err)
		return
	}
	in.closers = append(in.closers, ln)
	in.status[fmt.Sprintf("tcp/%d", port)] = "监听中"

	in.wg.Add(1)
	go func() {
		defer in.wg.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			// 来源 IP 白名单：不在名单内的连接直接拒绝
			if ip := remoteAddrIP(c.RemoteAddr()); ip != "" && !ipAllowed(ip, getCfg().IngestAllowIPs) {
				_ = c.Close()
				in.blocked.Add(1)
				continue
			}
			// 并发连接上限：满了直接关掉新连接，避免 goroutine/缓冲被耗尽
			select {
			case in.tcpSem <- struct{}{}:
			default:
				_ = c.Close()
				in.blocked.Add(1)
				continue
			}
			in.wg.Add(1)
			go func(c net.Conn) {
				defer in.wg.Done()
				defer func() { <-in.tcpSem }()
				in.handleTCPConn(c)
			}(c)
		}
	}()
}

// remoteAddrIP 取远端地址里的 IP（UDP/TCP 均适用）；解析失败返回空串。
func remoteAddrIP(addr net.Addr) string {
	if addr == nil {
		return ""
	}
	switch a := addr.(type) {
	case *net.UDPAddr:
		if a != nil && a.IP != nil {
			return a.IP.String()
		}
	case *net.TCPAddr:
		if a != nil && a.IP != nil {
			return a.IP.String()
		}
	}
	host, _, err := net.SplitHostPort(addr.String())
	if err != nil {
		return ""
	}
	host = strings.Trim(host, "[]")
	if net.ParseIP(host) == nil {
		return ""
	}
	return host
}

func (in *Ingestor) handlePacket(b []byte, raddr net.Addr, proto string) {
	now := time.Now()
	ip := ""
	if raddr != nil {
		if ap, ok := raddr.(*net.UDPAddr); ok && ap != nil {
			ip = ap.IP.String()
		}
	}
	// 来源 IP 白名单：UDP 无法“拒绝连接”，直接丢弃不在名单内的报文
	if ip != "" && !ipAllowed(ip, getCfg().IngestAllowIPs) {
		in.blocked.Add(1)
		return
	}
	// 一个 UDP 包可能塞了多条（换行分隔），逐行拆开
	for _, line := range bytes.Split(b, []byte("\n")) {
		line = bytes.TrimRight(line, "\r")
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		in.emit(ParseSyslog(line, now), ip, proto)
	}
}

func (in *Ingestor) emit(e Entry, ip, proto string) {
	if e.IP == "" {
		e.IP = ip
	}
	e.Proto = proto
	now := time.Now()
	if e.TS.IsZero() {
		e.TS = now
	}
	// 设备时钟明显超前（> 5 分钟）时把时间夹到接收时间，避免 retention 删不掉、
	// 小时桶落到未来导致趋势图/告警统计错位；原时间戳保留在 Raw 里。
	clampFutureTS(&e, now)
	e.TSMs = e.TS.UnixMilli()
	if e.Host == "" {
		e.Host = ip
	}
	if in.store.IsMuted(e.Host, e.IP) {
		return // 用户把这台设备（含 IP）设为静音：不落盘也不推送
	}
	cfg := getCfg()
	if cfg.ReverseDNS && ip != "" {
		if name := in.dns.lookup(ip); name != "" {
			e.Host = name
		}
	}
	// 入库前脱敏（实时页/告警/落库都使用脱敏后的内容）
	if len(cfg.RedactRules) > 0 {
		redactEntry(&e, cfg)
	}
	// 按来源限速：同一台设备每秒超过 source_rate_limit 条的部分直接丢弃并计数
	if cfg.SourceRateLimit > 0 {
		srcKey := e.Host
		if srcKey == "" {
			srcKey = e.IP
		}
		if e.IP != "" && e.IP != srcKey {
			srcKey += "|" + e.IP
		}
		if !in.allowSource(srcKey, cfg.SourceRateLimit) {
			return
		}
	}
	in.store.Add(e)
	in.hub.Publish(e)
}

// idleTimeoutConn 在每次读之前刷新读超时：空闲超过 timeout 的连接自动断开，
// 防止只连不发（slowloris 式）的连接长期占用 goroutine 与 64KB 缓冲。
type idleTimeoutConn struct {
	net.Conn
	timeout time.Duration
}

func (c *idleTimeoutConn) Read(p []byte) (int, error) {
	if c.timeout > 0 {
		_ = c.Conn.SetReadDeadline(time.Now().Add(c.timeout))
	}
	return c.Conn.Read(p)
}

func (in *Ingestor) handleTCPConn(c net.Conn) {
	in.connMu.Lock()
	in.conns[c] = struct{}{}
	in.connMu.Unlock()
	defer func() {
		in.connMu.Lock()
		delete(in.conns, c)
		in.connMu.Unlock()
		_ = c.Close()
	}()
	ip := ""
	if ap, ok := c.RemoteAddr().(*net.TCPAddr); ok && ap != nil {
		ip = ap.IP.String()
	}
	if tc, ok := c.(*net.TCPConn); ok {
		_ = tc.SetKeepAlive(true)
		_ = tc.SetKeepAlivePeriod(60 * time.Second)
	}
	dc := &idleTimeoutConn{Conn: c, timeout: tcpIdleTimeout}
	r := bufio.NewReaderSize(dc, 64*1024)
	emit := func(b []byte) {
		in.emit(ParseSyslog(b, time.Now()), ip, "tcp")
	}
	_ = readSyslogStream(r, emit)
}

// clampFutureTS 把明显超前的时间戳夹到 now（保留原时间到 Raw，便于排查时钟问题）。
func clampFutureTS(e *Entry, now time.Time) bool {
	if e.TS.IsZero() || !e.TS.After(now.Add(maxFutureSkew)) {
		return false
	}
	orig := e.TS
	e.TS = now
	tag := "orig_ts=" + orig.Format(time.RFC3339) + " "
	if !strings.Contains(e.Raw, "orig_ts=") {
		if e.Raw == "" {
			e.Raw = tag + e.Msg
		} else {
			e.Raw = tag + e.Raw
		}
	}
	return true
}

const maxFutureSkew = 5 * time.Minute

// readSyslogStream 兼容两种 TCP 分帧：
//   - RFC 6587 octet-counting：`<长度> <报文>`
//   - 非透明分帧（换行）：`<报文>\n`
//
// 首个字节是数字时按 octet-counting 解析（与 rsyslog 的自动探测一致）。
func readSyslogStream(r *bufio.Reader, emit func([]byte)) error {
	head, err := r.Peek(1)
	if err != nil {
		return err
	}
	if head[0] >= '1' && head[0] <= '9' {
		for {
			prefix, err := r.Peek(11)
			if err != nil && len(prefix) == 0 {
				return err
			}
			sp := bytes.IndexByte(prefix, ' ')
			if sp <= 0 || sp > 10 {
				// 不是长度前缀，退化成按行读
				line, err := r.ReadBytes('\n')
				if trimmed := bytes.TrimRight(line, "\r\n"); len(trimmed) > 0 {
					emit(trimmed)
				}
				if err != nil {
					return err
				}
				continue
			}
			n, convErr := strconv.Atoi(string(prefix[:sp]))
			if convErr != nil || n <= 0 || n > 1<<20 {
				line, err := r.ReadBytes('\n')
				if trimmed := bytes.TrimRight(line, "\r\n"); len(trimmed) > 0 {
					emit(trimmed)
				}
				if err != nil {
					return err
				}
				continue
			}
			if _, err := r.Discard(sp + 1); err != nil {
				return err
			}
			msg := make([]byte, n)
			if _, err := io.ReadFull(r, msg); err != nil {
				return err
			}
			if trimmed := bytes.TrimRight(msg, "\n\r"); len(trimmed) > 0 {
				emit(trimmed)
			}
		}
	}
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 {
			trimmed := bytes.TrimRight(line, "\r\n")
			if len(trimmed) > 0 {
				emit(trimmed)
			}
		}
		if err != nil {
			return err
		}
	}
}

// ---------- HTTP 写入 ----------

type ingestPayload struct {
	TS       any    `json:"ts"`
	Host     string `json:"host"`
	App      string `json:"app"`
	Msg      string `json:"msg"`
	Severity any    `json:"severity"`
	Facility any    `json:"facility"`
}

func (in *Ingestor) HandleHTTPIngest(w http.ResponseWriter, r *http.Request) {
	cfg := getCfg()
	if !cfg.HTTPIngest {
		http.Error(w, "HTTP 写入已关闭", http.StatusForbidden)
		return
	}
	// 来源 IP 白名单（仅针对有实际 TCP 来源地址的请求；统一网关 Unix socket 不限制）
	if host := r.RemoteAddr; host != "" {
		if h, _, err := net.SplitHostPort(host); err == nil && h != "" && !ipAllowed(h, cfg.IngestAllowIPs) {
			in.blocked.Add(1)
			http.Error(w, "来源 IP 不在白名单内", http.StatusForbidden)
			return
		}
	}
	if !cfg.AnonIngest {
		if !ingestTokenOK(r, cfg.IngestToken) {
			http.Error(w, "token 无效", http.StatusUnauthorized)
			return
		}
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		http.Error(w, "读取请求体失败", http.StatusBadRequest)
		return
	}
	q := r.URL.Query()
	now := time.Now()
	ip := clientIP(r)

	// 请求体统一转 UTF-8（GBK 设备直接用 curl --data-binary 发原始字节也能正确入库）
	body = []byte(decodeText(body))

	// 1) 纯文本 / GET：一行一条
	ctype := r.Header.Get("Content-Type")
	if r.Method == http.MethodGet || !strings.Contains(ctype, "json") {
		text := string(body)
		if text == "" {
			text = q.Get("msg")
		}
		if text == "" {
			http.Error(w, "缺少日志内容", http.StatusBadRequest)
			return
		}
		count := 0
		for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			e := Entry{TS: now, Host: q.Get("host"), App: q.Get("app"), Facility: 1, Severity: atoiDef(q.Get("severity"), 6), Msg: line}
			in.emit(e, ip, "http")
			count++
		}
		writeJSON(w, map[string]any{"ok": true, "count": count})
		return
	}

	// 2) JSON：对象或数组
	var raw json.RawMessage = body
	items := []json.RawMessage{}
	if len(bytes.TrimSpace(raw)) > 0 && bytes.TrimSpace(raw)[0] == '[' {
		if err := json.Unmarshal(raw, &items); err != nil {
			http.Error(w, "JSON 解析失败", http.StatusBadRequest)
			return
		}
	} else {
		items = append(items, raw)
	}

	count := 0
	for _, it := range items {
		var p ingestPayload
		if err := json.Unmarshal(it, &p); err != nil {
			continue
		}
		e := Entry{
			TS:       parseAnyTime(p.TS, now),
			Host:     firstNonEmpty(p.Host, q.Get("host")),
			IP:       ip,
			App:      firstNonEmpty(p.App, q.Get("app")),
			Facility: int(toFloat(p.Facility, 1)),
			Severity: int(toFloat(p.Severity, float64(atoiDef(q.Get("severity"), 6)))),
			Msg:      p.Msg,
		}
		if e.Msg == "" {
			continue
		}
		in.emit(e, ip, "http")
		count++
	}
	writeJSON(w, map[string]any{"ok": true, "count": count})
}

// ingestTokenOK 校验 HTTP 写入 Token：支持 X-Ingest-Token 头、Authorization: Bearer 与 ?token=，
// 用常量时间比较避免计时侧信道。
func ingestTokenOK(r *http.Request, want string) bool {
	if want == "" {
		return false
	}
	got := r.Header.Get("X-Ingest-Token")
	if got == "" {
		if auth := r.Header.Get("Authorization"); len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
			got = strings.TrimSpace(auth[7:])
		}
	}
	if got == "" {
		got = r.URL.Query().Get("token")
	}
	if got == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func toFloat(v any, def float64) float64 {
	switch t := v.(type) {
	case float64:
		return t
	case string:
		if f, err := strconv.ParseFloat(t, 64); err == nil {
			return f
		}
	case json.Number:
		if f, err := t.Float64(); err == nil {
			return f
		}
	}
	return def
}

func parseAnyTime(v any, def time.Time) time.Time {
	switch t := v.(type) {
	case float64:
		return unixToTime(int64(t))
	case string:
		if t == "" {
			return def
		}
		if f, err := strconv.ParseInt(t, 10, 64); err == nil {
			return unixToTime(f)
		}
		for _, l := range []string{time.RFC3339, "2006-01-02 15:04:05", "2006-01-02T15:04:05"} {
			if tt, err := time.ParseInLocation(l, t, time.Local); err == nil {
				return tt
			}
		}
	}
	return def
}

func unixToTime(v int64) time.Time {
	if v > 1e17 {
		return time.Unix(0, v)
	}
	if v > 1e14 {
		return time.UnixMicro(v)
	}
	if v > 1e11 {
		return time.UnixMilli(v)
	}
	return time.Unix(v, 0)
}

func atoiDef(s string, def int) int {
	if s == "" {
		return def
	}
	if v, err := strconv.Atoi(s); err == nil {
		return v
	}
	return def
}

// ---------- 文件 tail ----------

func (in *Ingestor) tailLoop(cfg Config, stop chan struct{}) {
	defer in.tailWG.Done()
	offsets := map[string]int64{}
	warned := map[string]bool{}
	for _, p := range cfg.TailPaths {
		if !pathAllowed(staticPrefix(p)) {
			log.Printf("文件监视：%s 不在授权目录内，已跳过（请在应用设置里授权目录）", p)
			warned[p] = true
			continue
		}
		if v, ok := in.loadOffset(p); ok {
			offsets[p] = v
		}
	}
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-stop:
			return
		case <-tick.C:
			for _, pattern := range cfg.TailPaths {
				if warned[pattern] || !pathAllowed(staticPrefix(pattern)) {
					continue
				}
				files := expandGlob(pattern)
				for _, f := range files {
					if !pathAllowed(f) {
						continue
					}
					in.tailFile(f, &offsets, cfg)
				}
			}
		}
	}
}

func expandGlob(pattern string) []string {
	if !strings.ContainsAny(pattern, "*?[") {
		if fi, err := os.Stat(pattern); err == nil && !fi.IsDir() {
			return []string{pattern}
		}
		if fi, err := os.Stat(pattern); err == nil && fi.IsDir() {
			matched, _ := filepath.Glob(filepath.Join(pattern, "*.log"))
			return matched
		}
		return nil
	}
	matched, _ := filepath.Glob(pattern)
	return matched
}

func (in *Ingestor) tailFile(path string, offsets *map[string]int64, cfg Config) {
	fi, err := os.Stat(path)
	if err != nil || fi.IsDir() {
		return
	}
	off := (*offsets)[path]
	if fi.Size() < off {
		off = 0 // 文件被截断/轮转
	}
	if fi.Size() == off {
		return
	}
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	if _, err := f.Seek(off, io.SeekStart); err != nil {
		return
	}
	r := bufio.NewReaderSize(f, 256*1024)
	consumed := off
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 && err == nil {
			// 文件可能是 GBK 编码（Windows / 国产设备导出），统一转成 UTF-8 再入库
			if trimmed := decodeText(bytes.TrimRight(line, "\r\n")); trimmed != "" {
				in.emitFileLine(trimmed, path, cfg)
			}
			consumed += int64(len(line))
		} else if err != nil {
			// 文件末尾没有换行：不推进偏移，等写完再读
			break
		}
	}
	if consumed != off {
		(*offsets)[path] = consumed
		in.saveOffset(path, consumed)
	}
}

func (in *Ingestor) emitFileLine(line, path string, cfg Config) {
	now := time.Now()
	var e Entry
	if cfg.TailSyslogFmt && strings.HasPrefix(line, "<") {
		e = ParseSyslog([]byte(line), now)
	} else {
		e = Entry{TS: now, Msg: line, Facility: 1, Severity: 6}
	}
	if e.Host == "" {
		base := filepath.Base(path)
		e.Host = strings.TrimSuffix(base, filepath.Ext(base))
	}
	if e.App == "" {
		e.App = "file"
	}
	e.IP = "file:" + path
	in.emit(e, "", "file")
}

func (in *Ingestor) loadOffset(path string) (int64, bool) {
	var off int64
	err := in.store.db.QueryRow(`SELECT offset FROM tail_state WHERE path=?`, path).Scan(&off)
	return off, err == nil
}

func (in *Ingestor) saveOffset(path string, off int64) {
	_, err := in.store.db.Exec(`INSERT INTO tail_state(path,inode,offset) VALUES(?,?,?)
		ON CONFLICT(path) DO UPDATE SET offset=excluded.offset`, path, "", off)
	if err != nil {
		log.Printf("保存 tail 偏移失败: %v", err)
	}
}

// ---------- 反查主机名 ----------

type dnsCache struct {
	mu   sync.Mutex
	m    map[string]dnsEntry
	busy map[string]bool
}

type dnsEntry struct {
	name string
	exp  time.Time
}

func newDNSCache() *dnsCache {
	return &dnsCache{m: map[string]dnsEntry{}, busy: map[string]bool{}}
}

func (d *dnsCache) lookup(ip string) string {
	d.mu.Lock()
	if e, ok := d.m[ip]; ok && time.Now().Before(e.exp) {
		d.mu.Unlock()
		return e.name
	}
	if d.busy[ip] {
		d.mu.Unlock()
		return ""
	}
	d.busy[ip] = true
	d.mu.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 800*time.Millisecond)
		defer cancel()
		names, err := net.DefaultResolver.LookupAddr(ctx, ip)
		name := ""
		if err == nil && len(names) > 0 {
			name = strings.TrimSuffix(names[0], ".")
		}
		d.mu.Lock()
		d.m[ip] = dnsEntry{name: name, exp: time.Now().Add(10 * time.Minute)}
		delete(d.busy, ip)
		d.mu.Unlock()
	}()
	return ""
}

func clientIP(r *http.Request) string {
	if v := r.Header.Get("X-Forwarded-For"); v != "" {
		if i := strings.IndexByte(v, ','); i > 0 {
			return strings.TrimSpace(v[:i])
		}
		return strings.TrimSpace(v)
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
