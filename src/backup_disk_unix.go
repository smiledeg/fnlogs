//go:build linux || darwin

package main

import "syscall"

// diskFreeBytes 返回目录所在文件系统的非特权用户可用空间（字节）；失败返回 -1。
func diskFreeBytes(path string) int64 {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return -1
	}
	return int64(st.Bavail) * int64(st.Bsize)
}
