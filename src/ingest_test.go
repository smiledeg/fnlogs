package main

import (
	"bufio"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestReadSyslogStreamNewline(t *testing.T) {
	r := bufio.NewReader(strings.NewReader("<134>Dec 27 22:43:01 host app: first\nsecond line\r\n\n"))
	var got []string
	_ = readSyslogStream(r, func(b []byte) { got = append(got, string(b)) })
	if len(got) != 2 {
		t.Fatalf("emitted %d lines, want 2: %q", len(got), got)
	}
	if got[0] != "<134>Dec 27 22:43:01 host app: first" || got[1] != "second line" {
		t.Fatalf("lines = %q", got)
	}
}

func TestReadSyslogStreamOctetCounting(t *testing.T) {
	// RFC 6587 octet-counting：`<长度> <报文>`，后面再接一条换行分帧的报文
	raw := "4 abcd\nnext\n"
	r := bufio.NewReader(strings.NewReader(raw))
	var got []string
	_ = readSyslogStream(r, func(b []byte) { got = append(got, string(b)) })
	if len(got) < 2 {
		t.Fatalf("emitted %d frames, want >=2: %q", len(got), got)
	}
	if got[0] != "abcd" {
		t.Fatalf("octet frame = %q, want abcd", got[0])
	}
	if got[1] != "next" {
		t.Fatalf("following newline frame = %q", got[1])
	}
}

func TestIngestTokenOK(t *testing.T) {
	want := "0123456789abcdef"
	mk := func(hdr, query string) *http.Request {
		req := httptest.NewRequest(http.MethodPost, "/api/ingest"+query, nil)
		if hdr != "" {
			req.Header.Set("X-Ingest-Token", hdr)
		}
		return req
	}
	if !ingestTokenOK(mk(want, ""), want) {
		t.Fatal("X-Ingest-Token should pass")
	}
	if !ingestTokenOK(mk("", "?token="+want), want) {
		t.Fatal("query token should pass (compat)")
	}
	req := httptest.NewRequest(http.MethodPost, "/api/ingest", nil)
	req.Header.Set("Authorization", "Bearer "+want)
	if !ingestTokenOK(req, want) {
		t.Fatal("Bearer token should pass")
	}
	if ingestTokenOK(mk("wrong", ""), want) {
		t.Fatal("wrong token must fail")
	}
	if ingestTokenOK(mk("", ""), want) {
		t.Fatal("missing token must fail")
	}
	if ingestTokenOK(mk(want, ""), "") {
		t.Fatal("empty configured token must never match")
	}
}

func TestIPAllowList(t *testing.T) {
	if !ipAllowed("10.0.0.1", nil) {
		t.Fatal("empty list allows all")
	}
	list := normalizeIPList([]string{" 192.168.8.0/24 ", "10.0.0.5", "10.0.0.5", "bad", "", "192.168.8.9"})
	if len(list) != 3 {
		t.Fatalf("normalized list = %q, want 3 entries", list)
	}
	if !ipAllowed("192.168.8.42", list) || !ipAllowed("192.168.8.42:5514", list) {
		t.Fatal("CIDR member should be allowed")
	}
	if !ipAllowed("10.0.0.5", list) {
		t.Fatal("exact IP should be allowed")
	}
	if ipAllowed("192.168.9.1", list) {
		t.Fatal("outside IP must be denied")
	}
	if ipAllowed("not-an-ip", list) {
		t.Fatal("invalid IP must be denied when list non-empty")
	}
	list6 := normalizeIPList([]string{"fd00::/8", "::1"})
	if !ipAllowed("[fd12::1]:5514", list6) || !ipAllowed("::1", list6) || ipAllowed("fe80::1", list6) {
		t.Fatal("IPv6 rules wrong")
	}
	if !ipAllowed("1.2.3.4", normalizeIPList([]string{"???", "300.1.1.1"})) {
		t.Fatal("all-invalid list should allow all")
	}
}

// recordingConn 实现 net.Conn 的最小测试替身，记录 SetReadDeadline 调用。
type recordingConn struct {
	deadlines []time.Time
}

func (r *recordingConn) Read(p []byte) (int, error)         { return 0, nil }
func (r *recordingConn) Write(p []byte) (int, error)        { return 0, nil }
func (r *recordingConn) Close() error                       { return nil }
func (r *recordingConn) LocalAddr() net.Addr                { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)} }
func (r *recordingConn) RemoteAddr() net.Addr               { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)} }
func (r *recordingConn) SetDeadline(t time.Time) error      { return nil }
func (r *recordingConn) SetReadDeadline(t time.Time) error  { r.deadlines = append(r.deadlines, t); return nil }
func (r *recordingConn) SetWriteDeadline(t time.Time) error { return nil }

// TestIdleTimeoutConnReadSetsDeadline 验证每次 Read 前都会刷新读超时
func TestIdleTimeoutConnReadSetsDeadline(t *testing.T) {
	base := &recordingConn{}
	c := &idleTimeoutConn{Conn: base, timeout: 5 * time.Minute}
	_, _ = c.Read(make([]byte, 8))
	_, _ = c.Read(make([]byte, 8))
	if len(base.deadlines) != 2 {
		t.Fatalf("deadline set %d times, want 2", len(base.deadlines))
	}
	if d := time.Until(base.deadlines[0]); d < 4*time.Minute || d > 6*time.Minute {
		t.Fatalf("deadline not ~5min: %v", d)
	}
}

func TestRemoteAddrIP(t *testing.T) {
	if got := remoteAddrIP(&net.TCPAddr{IP: net.IPv4(192, 168, 8, 5), Port: 1234}); got != "192.168.8.5" {
		t.Fatalf("tcp ip = %q", got)
	}
	if got := remoteAddrIP(&net.UDPAddr{IP: net.ParseIP("::1"), Port: 514}); got != "::1" {
		t.Fatalf("udp ip = %q", got)
	}
	if got := remoteAddrIP(nil); got != "" {
		t.Fatalf("nil addr = %q", got)
	}
}
