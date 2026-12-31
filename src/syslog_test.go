package main

import (
	"strings"
	"testing"
	"time"
)

func TestParseSyslogRFC3164(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.Local)
	raw := []byte("<34>Oct 11 22:14:15 mymachine su: 'su root' failed for lonvick on /dev/pts/8")
	e := ParseSyslog(raw, now)
	if e.Facility != 4 || e.Severity != 2 {
		t.Fatalf("facility/severity = %d/%d, want 4/2", e.Facility, e.Severity)
	}
	if e.Host != "mymachine" || e.App != "su" {
		t.Fatalf("host=%q app=%q", e.Host, e.App)
	}
	if !strings.Contains(e.Msg, "'su root' failed") {
		t.Fatalf("msg = %q", e.Msg)
	}
	want := time.Date(2026, 10, 11, 22, 14, 15, 0, time.Local)
	if !e.TS.Equal(want) {
		t.Fatalf("ts = %v, want %v", e.TS, want)
	}
}

func TestParseSyslogRFC5424(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.Local)
	raw := []byte(`<165>1 2003-10-11T22:14:15.003Z mymachine.example.com evntslog - ID47 [exampleSDID@32473 iut="3"] An application event log entry`)
	e := ParseSyslog(raw, now)
	if e.Facility != 20 || e.Severity != 5 {
		t.Fatalf("facility/severity = %d/%d, want 20/5", e.Facility, e.Severity)
	}
	if e.Host != "mymachine.example.com" || e.App != "evntslog" {
		t.Fatalf("host=%q app=%q", e.Host, e.App)
	}
	if e.Msg != "An application event log entry" {
		t.Fatalf("msg = %q", e.Msg)
	}
	if e.TS.IsZero() || e.TS.Year() != 2003 {
		t.Fatalf("ts = %v", e.TS)
	}
}

func TestParseSyslogBareText(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.Local)
	e := ParseSyslog([]byte("plain log line without header"), now)
	if e.Msg != "plain log line without header" {
		t.Fatalf("msg = %q", e.Msg)
	}
	if e.Host != "" || e.App != "" {
		t.Fatalf("host=%q app=%q", e.Host, e.App)
	}
	if !e.TS.Equal(now) || e.Severity != 6 {
		t.Fatalf("defaults wrong: ts=%v sev=%d", e.TS, e.Severity)
	}
}

func TestClampFutureTS(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.Local)
	// 明显超前：夹到 now，原时间戳记入 Raw
	future := now.Add(2 * time.Hour)
	e := Entry{TS: future, Msg: "hello", Raw: "<134>Jan  1 00:00:00 host app: hello"}
	if !clampFutureTS(&e, now) {
		t.Fatal("future ts should be clamped")
	}
	if !e.TS.Equal(now) {
		t.Fatalf("ts = %v, want %v", e.TS, now)
	}
	if !strings.Contains(e.Raw, "orig_ts=") {
		t.Fatalf("raw should keep original ts: %q", e.Raw)
	}
	// 容差内（5 分钟以内）不动
	ok := Entry{TS: now.Add(2 * time.Minute), Msg: "ok", Raw: "x"}
	if clampFutureTS(&ok, now) || !ok.TS.Equal(now.Add(2*time.Minute)) {
		t.Fatal("small skew should not be clamped")
	}
	// 过去时间不动
	past := Entry{TS: now.Add(-time.Hour), Msg: "old"}
	if clampFutureTS(&past, now) {
		t.Fatal("past ts should not be clamped")
	}
	// 空 Raw 时用 msg 拼
	empty := Entry{TS: future, Msg: "m"}
	clampFutureTS(&empty, now)
	if !strings.HasPrefix(empty.Raw, "orig_ts=") || !strings.HasSuffix(empty.Raw, " m") {
		t.Fatalf("raw = %q", empty.Raw)
	}
}
