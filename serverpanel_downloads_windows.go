//go:build windows

package main

import "golang.org/x/sys/windows"

// spSystemDownloadsDir 读取 Windows 的“下载”已知文件夹，
// 这样用户把下载目录改到 D:\Downloads 或 OneDrive 时也能保存到正确位置。
func spSystemDownloadsDir() string {
	dir, err := windows.KnownFolderPath(windows.FOLDERID_Downloads, 0)
	if err != nil {
		return ""
	}
	return dir
}
