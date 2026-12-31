//go:build !linux && !darwin

package main

// diskFreeBytes 在非 Unix 平台不做磁盘余量检查。
func diskFreeBytes(path string) int64 { return -1 }
