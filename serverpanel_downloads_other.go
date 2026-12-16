//go:build !windows

package main

// 非 Windows 平台在 spDefaultDownloadsDir 里回退到 ~/Downloads。
func spSystemDownloadsDir() string { return "" }
