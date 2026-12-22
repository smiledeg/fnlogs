package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// cpuProc 是一次 /proc 实时采样得到的进程 CPU 占用（psutil 口径：单核占满约 100%）。
type cpuProc struct {
	PID     int
	Name    string
	Percent float64
}

// sampleTopCPU 读取 /proc/<pid>/stat 两次，按 CPU 时间增量算占用，返回最高的 limit 个进程。
// 仅 Linux 可用；读取失败或没有数据时返回 nil（调用方静默省略，不影响通知发送）。
func sampleTopCPU(limit int) []cpuProc {
	if limit <= 0 {
		limit = 3
	}
	readJiffies := func() map[int]uint64 {
		out := map[int]uint64{}
		ents, err := os.ReadDir("/proc")
		if err != nil {
			return out
		}
		for _, e := range ents {
			if !e.IsDir() {
				continue
			}
			pid, err := strconv.Atoi(e.Name())
			if err != nil || pid <= 0 {
				continue
			}
			b, err := os.ReadFile(filepath.Join("/proc", e.Name(), "stat"))
			if err != nil {
				continue
			}
			s := string(b)
			// comm 字段可能带空格/括号，取最后一个 ')' 之后的字段
			i := strings.LastIndex(s, ")")
			if i < 0 || i+2 >= len(s) {
				continue
			}
			f := strings.Fields(s[i+2:])
			// 第 14/15 字段 utime/stime：comm 之后从 state(第3字段) 开始，索引 11/12
			if len(f) < 13 {
				continue
			}
			u, _ := strconv.ParseUint(f[11], 10, 64)
			k, _ := strconv.ParseUint(f[12], 10, 64)
			out[pid] = u + k
		}
		return out
	}
	procName := func(pid int) string {
		if b, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "comm")); err == nil {
			if n := strings.TrimSpace(string(b)); n != "" {
				return n
			}
		}
		if b, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat")); err == nil {
			s := string(b)
			if a := strings.IndexByte(s, '('); a >= 0 {
				if z := strings.LastIndexByte(s, ')'); z > a {
					return s[a+1 : z]
				}
			}
		}
		return fmt.Sprintf("pid-%d", pid)
	}

	first := readJiffies()
	if len(first) == 0 {
		return nil
	}
	t0 := time.Now()
	time.Sleep(320 * time.Millisecond)
	second := readJiffies()
	elapsed := time.Since(t0).Seconds()
	if elapsed <= 0.05 {
		return nil
	}
	type entry struct {
		pid int
		n   uint64
	}
	list := make([]entry, 0, len(second))
	for pid, cur := range second {
		prev, ok := first[pid]
		if !ok || cur < prev {
			continue // 采样期间新建/退出的进程
		}
		if d := cur - prev; d > 0 {
			list = append(list, entry{pid: pid, n: d})
		}
	}
	if len(list) == 0 {
		return nil
	}
	// 后台内核线程不占实际 CPU 的情况也会算出很小值；按占用排序后取前 N
	sort.Slice(list, func(i, j int) bool { return list[i].n > list[j].n })
	// Linux 的 /proc/pid/stat 时间单位是 USER_HZ（x86/arm 上均为 100）
	const userHZ = 100.0
	out := make([]cpuProc, 0, limit)
	for _, it := range list {
		pct := float64(it.n) / (elapsed * userHZ) * 100
		if pct <= 0 {
			continue
		}
		name := procName(it.pid)
		out = append(out, cpuProc{PID: it.pid, Name: name, Percent: pct})
		if len(out) >= limit {
			break
		}
	}
	return out
}

// formatTopCPULines 渲染为通知正文里的多行文本（进程名 + CPU%）。
func formatTopCPULines(list []cpuProc) string {
	if len(list) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("当前占用 Top3 进程：\n")
	for i, p := range list {
		fmt.Fprintf(&b, "%d. %s  %.1f%%\n", i+1, p.Name, p.Percent)
	}
	return strings.TrimRight(b.String(), "\n")
}
