package main

import "testing"

func TestMatchRule(t *testing.T) {
	base := Rule{
		ID: 1, Enabled: true, Name: "wan",
		Host: "RT-*.lan", SevMax: 4, Keyword: "link down", Exclude: "keepalive",
		MergeSec: 60, Cooldown: 300, Channel: "webhook",
	}
	entry := func(host, ip, msg string, sev int) Entry {
		return Entry{Host: host, IP: ip, Msg: msg, Severity: sev}
	}
	cases := []struct {
		name string
		rule Rule
		e    Entry
		want bool
	}{
		{"match host glob + keyword and", base, entry("rt-main.lan", "192.168.8.1", "WAN LINK DOWN detected", 4), true},
		{"host mismatch", base, entry("nas-01", "192.168.8.10", "link down", 4), false},
		{"match by ip", base, entry("other", "192.168.8.2", "link down", 3), false},
		{"ip glob rule", Rule{Enabled: true, Host: "192.168.8.*", SevMax: 7}, entry("x", "192.168.8.9", "anything", 6), true},
		{"severity too high", base, entry("rt-main.lan", "", "link down", 5), false},
		{"keyword missing one word", base, entry("rt-main.lan", "", "link up", 4), false},
		{"excluded", base, entry("rt-main.lan", "", "link down keepalive", 4), false},
		{"disabled", Rule{Enabled: false, SevMax: 7}, entry("h", "1.2.3.4", "x", 0), false},
		{"empty rule matches any", Rule{Enabled: true, SevMax: 7}, entry("h", "", "x", 7), true},
		{"case-insensitive keyword", Rule{Enabled: true, SevMax: 7, Keyword: "CPU  High"}, entry("h", "", "cpu usage high 99%", 4), true},
		{"keyword order independent AND", Rule{Enabled: true, SevMax: 7, Keyword: "high cpu"}, entry("h", "", "cpu is high", 4), true},
	}
	for _, tc := range cases {
		if got := matchRule(tc.rule, tc.e); got != tc.want {
			t.Errorf("%s: matchRule = %v, want %v", tc.name, got, tc.want)
		}
	}
}
