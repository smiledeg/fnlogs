package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Ingestor 管理所有采集通道：syslog UDP / syslog TCP / HTTP 写入 / 日志文件 tail。
// 配置变更时整体重建监听，失败不会影响其它通道。
type Ingestor struct {
	store *Store
	hub   *Hub
	dns   *dnsCache

	mu      sync.Mutex
	closers []io.Closer
	status  map[string]string
	stopTail chan struct{}
	tailWG   sync.WaitGroup
}

func NewIngestor(s *Store, h *Hub) *Ingestor {
	return &Ingestor{store: s, hub: h, dns: newDNSCache(), status: map[string]string{}}
}

// Apply 按配置重建所有监听。
func (in *Ingestor) Apply(cfg Config) {
	in.mu.Lock()
	defer in.mu.Unlock()

	for _, c := range in.closers {
		_ = c.Close()
	}
	in.closers = nil
	in.status = map[string]string{}
	if in.stopTail != nil {
		close(in.stopTail)
		in.tailWG.Wait()
		in.stopTail = nil
	}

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

	go func() {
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

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go in.handleTCPConn(c)
		}
	}()
}

func (in *Ingestor) handlePacket(b []byte, raddr net.Addr, proto string) {
	now := time.Now()
	ip := ""
	if raddr != nil {
		if ap, ok := raddr.(*net.UDPAddr); ok && ap != nil {
			ip = ap.IP.String()
		}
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
	if e.TS.IsZero() {
		e.TS = time.Now()
	}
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
	in.store.Add(e)
	in.hub.Publish(e)
}

func (in *Ingestor) handleTCPConn(c net.Conn) {
	defer c.Close()
	ip := ""
	if ap, ok := c.RemoteAddr().(*net.TCPAddr); ok && ap != nil {
		ip = ap.IP.String()
	}
	r := bufio.NewReaderSize(c, 64*1024)
	emit := func(b []byte) {
		in.emit(ParseSyslog(b, time.Now()), ip, "tcp")
	}
	_ = readSyslogStream(r, emit)
}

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
				if len(line) > 0 {
					emit(bytes.TrimRight(line, "\r\n"))
				}
				if err != nil {
					return err
				}
				continue
			}
			n, convErr := strconv.Atoi(string(prefix[:sp]))
			if convErr != nil || n <= 0 || n > 1<<20 {
				line, err := r.ReadBytes('\n')
				if len(line) > 0 {
					emit(bytes.TrimRight(line, "\r\n"))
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
			emit(bytes.TrimRight(msg, "\n\r"))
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
	if !cfg.AnonIngest {
		token := r.Header.Get("X-Ingest-Token")
		if token == "" {
			token = r.URL.Query().Get("token")
		}
		if token != cfg.IngestToken {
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
			if trimmed := strings.TrimRight(string(line), "\r\n"); trimmed != "" {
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
