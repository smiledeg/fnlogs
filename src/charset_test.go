package main

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
)

func encodeGBK(t *testing.T, s string) []byte {
	t.Helper()
	b, err := simplifiedchinese.GBK.NewEncoder().Bytes([]byte(s))
	if err != nil {
		t.Fatalf("encode GBK: %v", err)
	}
	return b
}

func TestDecodeText(t *testing.T) {
	cases := []struct {
		name string
		in   []byte
		want string
	}{
		{"ascii", []byte("hello syslog 123"), "hello syslog 123"},
		{"utf8", []byte("设备温度过高，请检查风扇"), "设备温度过高，请检查风扇"},
		{"bom", append([]byte{0xEF, 0xBB, 0xBF}, []byte("带 BOM 的 UTF-8")...), "带 BOM 的 UTF-8"},
		{"empty", nil, ""},
		{"gbk", encodeGBK(t, "设备温度过高，请检查风扇"), "设备温度过高，请检查风扇"},
	}
	for _, tc := range cases {
		if got := decodeText(tc.in); got != tc.want {
			t.Errorf("%s: decodeText() = %q, want %q", tc.name, got, tc.want)
		}
	}
	// 非法字节不能让结果不是合法 UTF-8（不能原样把非法字节透传给入库/JSON）
	bad := []byte{0xff, 0xfe, 0xff}
	got := decodeText(bad)
	if !utf8.ValidString(got) {
		t.Fatalf("decodeText(invalid) = %q, not valid UTF-8", got)
	}
	if got == "" {
		t.Fatal("decodeText(invalid) should not be empty")
	}
}

func TestLooksLikeGBK(t *testing.T) {
	if !looksLikeGBK(encodeGBK(t, "中文日志")) {
		t.Fatal("GBK bytes should be detected")
	}
	if looksLikeGBK([]byte("中文日志")) {
		t.Fatal("valid UTF-8 should not be GBK")
	}
}

func TestParseSyslogGBK(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.Local)
	raw := encodeGBK(t, "<134>Dec 27 22:43:01 SW-Core kernel: 接口 GigabitEthernet0/1 状态变为 中文测试")
	e := ParseSyslog(raw, now)
	if e.Host != "SW-Core" {
		t.Fatalf("host = %q", e.Host)
	}
	if e.App != "kernel" {
		t.Fatalf("app = %q", e.App)
	}
	if e.Severity != 6 || e.Facility != 16 {
		t.Fatalf("pri = fac %d sev %d", e.Facility, e.Severity)
	}
	if !strings.Contains(e.Msg, "接口 GigabitEthernet0/1 状态变为 中文测试") {
		t.Fatalf("msg = %q", e.Msg)
	}
	if strings.Contains(e.Msg, "\uFFFD") || strings.Contains(e.Raw, "\uFFFD") {
		t.Fatalf("replacement char in decoded text: msg=%q raw=%q", e.Msg, e.Raw)
	}
}
