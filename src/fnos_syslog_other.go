//go:build !linux

package main

import "os"

func fileIdentity(fi os.FileInfo) string { return "" }
