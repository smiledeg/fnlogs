//go:build linux

package main

import (
	"fmt"
	"os"
	"syscall"
)

// fileIdentity 返回 (设备号:inode)，用于识别系统日志库文件是否被替换/轮转
func fileIdentity(fi os.FileInfo) string {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return fmt.Sprintf("%d:%d", st.Dev, st.Ino)
	}
	return ""
}
