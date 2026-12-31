package main

import (
	"strings"
	"testing"
)

func TestHumanizeDHCPMessage(t *testing.T) {
	cases := []struct {
		in   string
		ok   bool
		want []string
	}{
		{
			in: "DHCPACK(br-lan) 192.168.8.119 94:83:c4:f6:31:cd GL-VB3600BE",
			ok: true,
			want: []string{
				"DHCPACK（确认分配）", "接口 br-lan", "IP 192.168.8.119",
				"MAC 94:83:c4:f6:31:cd", "主机名 GL-VB3600BE",
			},
		},
		{
			in:   "dnsmasq-dhcp[123]: DHCPDISCOVER(br-lan) 192.168.8.50 00:11:22:33:44:55",
			ok:   true,
			want: []string{"DHCPDISCOVER（发现并请求地址）", "接口 br-lan", "IP 192.168.8.50", "MAC 00:11:22:33:44:55"},
		},
		{
			in:   "DHCPDISCOVER on br-lan to 255.255.255.255 port 67 interval 3",
			ok:   true,
			want: []string{"DHCPDISCOVER（发现并请求地址）"},
		},
		{
			in:   "DHCPREQUEST(br-lan) 192.168.8.10 aa:bb:cc:dd:ee:ff nas-01",
			ok:   true,
			want: []string{"DHCPREQUEST（请求地址）", "主机名 nas-01", "IP 192.168.8.10"},
		},
		{
			in: "systemd: Started Session 1 of user root",
			ok: false,
		},
		{
			in: "DHCPWHAT(br-lan) 1.2.3.4",
			ok: false,
		},
	}
	for _, tc := range cases {
		got, ok := humanizeDHCPMessage(tc.in)
		if ok != tc.ok {
			t.Errorf("humanize(%q) ok = %v, want %v (out=%q)", tc.in, ok, tc.ok, got)
			continue
		}
		if !tc.ok {
			if got != tc.in {
				t.Errorf("non-DHCP message should return original, got %q", got)
			}
			continue
		}
		for _, w := range tc.want {
			if !strings.Contains(got, w) {
				t.Errorf("humanize(%q) = %q, missing %q", tc.in, got, w)
			}
		}
	}
}
