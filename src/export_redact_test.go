package main

import (
	"strings"
	"testing"
)

func TestRedactExportTextLevels(t *testing.T) {
	raw := `login user=admin password=Secret123 token=abc123456 Authorization: Bearer eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.abcdef123456 mail bob@example.com phone 13800138000 id 11010519491231002X card 6222021234567890123 url https://u:p@example.com/x mac aa:bb:cc:dd:ee:ff ip 192.168.8.12 ip6 fdd4:e2df:f210::1`
	// level 0 原样
	if got := redactExportText(raw, 0, nil); got != raw {
		t.Fatalf("level0 changed: %q", got)
	}
	// level 1：仅凭据，联系方式与网络信息保留
	l1 := redactExportText(raw, 1, nil)
	for _, secret := range []string{"Secret123", "abc123456", "eyJhbGci", "u:p@"} {
		if strings.Contains(l1, secret) {
			t.Errorf("level1 leaked %q in %q", secret, l1)
		}
	}
	if !strings.Contains(l1, "password=[已脱敏]") || !strings.Contains(l1, "Authorization: [已脱敏]") {
		t.Errorf("level1 mask format wrong: %q", l1)
	}
	if strings.Contains(l1, "[已脱敏]") == false || !strings.Contains(l1, "bob@example.com") || !strings.Contains(l1, "13800138000") || !strings.Contains(l1, "192.168.8.12") {
		t.Errorf("level1 should keep contact/network info: %q", l1)
	}
	// level 2：加上邮箱/手机号/证件
	l2 := redactExportText(raw, 2, nil)
	for _, s := range []string{"Secret123", "bob@example.com", "13800138000", "11010519491231002X", "6222021234567890123"} {
		if strings.Contains(l2, s) {
			t.Errorf("level2 leaked %q in %q", s, l2)
		}
	}
	if !strings.Contains(l2, "192.168.8.12") || !strings.Contains(l2, "fdd4:e2df:f210::1") {
		t.Errorf("level2 should keep IP: %q", l2)
	}
	// level 3：IP / 压缩 IPv6 / MAC 全隐藏
	l3 := redactExportText(raw, 3, nil)
	for _, s := range []string{"192.168.8.12", "fdd4:e2df:f210::1", "aa:bb:cc:dd:ee:ff"} {
		if strings.Contains(l3, s) {
			t.Errorf("level3 leaked %q in %q", s, l3)
		}
	}
	// 时间戳不能被当成 IPv6 误伤
	if got := redactExportText("2026-12-31 22:43:01 host app: started", 3, nil); !strings.Contains(got, "22:43:01") {
		t.Errorf("timestamp wrongly masked: %q", got)
	}
	// 各种压缩 IPv6 写法
	for _, ip := range []string{"fe80::1", "::1", "[fd00::1]:8622", "fdd4:e2df:f210::1", "fd04:30f3:1b80::1", "fd67:450f:5129::1"} {
		got := redactExportText("addr "+ip+" end", 3, nil)
		if strings.Contains(got, "::1") || strings.Contains(got, "f210::1") || strings.Contains(got, "1b80::1") || strings.Contains(got, "5129::1") {
			t.Errorf("ipv6 %q leaked: %q", ip, got)
		}
	}
	// level 4：UUID / 长十六进制 / URL / 域名
	l4 := redactExportText("trace 929e0b0c47384d6e9b uuid 550e8400-e29b-41d4-a716-446655440000 url https://secret.example.com/path?token=xyz&a=1 host foo.example.com", 4, nil)
	for _, s := range []string{"929e0b0c47384d6e9b", "550e8400-e29b-41d4-a716-446655440000", "secret.example.com", "foo.example.com", "a=1"} {
		if strings.Contains(l4, s) {
			t.Errorf("level4 leaked %q in %q", s, l4)
		}
	}
	// 额外规则（设置里的脱敏规则）在各级叠加
	l5 := redactExportText("serial ABC-9988 password=x", 1, []string{`ABC-\d+`})
	if strings.Contains(l5, "ABC-9988") || !strings.Contains(l5, "password=[已脱敏]") {
		t.Errorf("extra rule not applied: %q", l5)
	}
}

func TestRedactStrongContexts(t *testing.T) {
	cases := []struct {
		in   string
		want string // 不能出现的内容
	}{
		{"SSID=GL-VB7200BE-b73 ssid='bh-K11jgH23qo'", "GL-VB7200BE"},
		{"SSID=GL-VB7200BE-b73", "b73"},
		{"ssid 'bh-K11jgH23qo'", "K11jgH23qo"},
		{"hostapd: station Xiaomi-18 associated", "Xiaomi-18"},
		{"device REDMI-K80-Ultra online", "REDMI-K80"},
		{"DHCPACK(br-lan) 192.168.8.119 94:83:c4:f6:31:cd GL-VB3600BE", "GL-VB3600BE"},
		{"DHCPACK(br-lan) 192.168.8.119 94:83:c4:f6:31:cd Xiaomi-18", "Xiaomi-18"},
		{"LINK_ID=929e0b0c47384d6e9b LINK_NAME=abc", "929e0b0c47384d6e9b"},
		{"serial=NA4Q75GA disk ok", "NA4Q75GA"},
		{"Serial Number: M661FGL35892J017246", "M661FGL35892"},
		{"filemanager: MoveFile user=admin FILE_FROM=/vol1/1000/movie/x.mkv FILE_TO=/vol2/1000/a/b.mp4", "/vol1/1000/movie"},
		{"Acct-Session-Id=deadbeef00112233 ok", "deadbeef00112233"},
		{"hostname=DESKTOP-7R3MILN login", "DESKTOP-7R3MILN"},
		{"fnOS 主机名 TestHost 已连接", "TestHost"},
	}
	for _, tc := range cases {
		got := redactExportText(tc.in, 3, nil)
		if strings.Contains(got, tc.want) {
			t.Errorf("level3 redact(%q) = %q, still contains %q", tc.in, got, tc.want)
		}
		if !strings.Contains(got, "[已脱敏]") {
			t.Errorf("level3 redact(%q) = %q, no mask", tc.in, got)
		}
	}
	// 标准/轻度级别不应过度脱敏普通内容
	if got := redactExportText("SSID=HomeWiFi serial=ABC123", 1, nil); !strings.Contains(got, "HomeWiFi") {
		t.Errorf("level1 should not mask ssid: %q", got)
	}
}

func TestExportRedactorAliasesAndHosts(t *testing.T) {
	r := newExportRedactor(3, nil)
	r.register("GL-VB7200BE", "192.168.8.1")
	r.register("fnOS", "192.168.8.195")
	r.register("GL-VB3600BE", "192.168.8.119")
	e1 := r.entry(Entry{Host: "GL-VB7200BE", IP: "192.168.8.1", Msg: "GL-VB7200BE kernel: link down from 192.168.8.1"})
	e2 := r.entry(Entry{Host: "fnOS", IP: "192.168.8.195", Msg: "connected to GL-VB7200BE.local"})
	e3 := r.entry(Entry{Host: "GL-VB7200BE", IP: "192.168.8.1", Msg: "GL-VB7200BE reboot"})
	if e1.Host != "[设备A]" || e2.Host != "[设备B]" || e3.Host != "[设备A]" {
		t.Fatalf("stable aliases wrong: %q %q %q", e1.Host, e2.Host, e3.Host)
	}
	if e1.IP != "[已脱敏]" || e2.IP != "[已脱敏]" {
		t.Fatalf("ips not masked: %q %q", e1.IP, e2.IP)
	}
	if !strings.Contains(e1.Msg, "[设备A]") || strings.Contains(e1.Msg, "GL-VB7200BE") {
		t.Fatalf("hostname in msg not replaced: %q", e1.Msg)
	}
	if !strings.Contains(e2.Msg, "[设备A]") || strings.Contains(e2.Msg, "GL-VB7200BE") || strings.Contains(e2.Msg, ".local") {
		t.Fatalf("hostname.local in msg not replaced: %q", e2.Msg)
	}
	// 标准级别不改主机列、不分配别名
	r2 := newExportRedactor(2, nil)
	e4 := r2.entry(Entry{Host: "RT-Main", IP: "192.168.8.1", Msg: "password=x GL-VB7200BE"})
	if e4.Host != "RT-Main" || e4.IP != "192.168.8.1" || !strings.Contains(e4.Msg, "GL-VB7200BE") {
		t.Fatalf("level2 should keep host/ip: %+v", e4)
	}
	if !strings.Contains(e4.Msg, "password=[已脱敏]") {
		t.Fatalf("level2 credentials not masked: %q", e4.Msg)
	}
	// 强脱敏不隐藏普通设备名（列里给别名）
	if h, ip := redactHostIP("RT-Main", "192.168.8.1", 3); h != "RT-Main" || ip != "[已脱敏]" {
		t.Fatalf("redactHostIP = %q %q", h, ip)
	}
}
